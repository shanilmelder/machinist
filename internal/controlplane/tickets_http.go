package controlplane

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/engine"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/sources"
	"github.com/owainlewis/machinist/internal/tickets"
	"github.com/owainlewis/machinist/internal/triggers"
)

const maxGateReasonBytes = 1024

var errGateUnresumable = errors.New("gate cannot be resumed")

func (s *Server) writeTicket(w http.ResponseWriter, r *http.Request, status int, ticket tickets.Ticket) {
	writeJSON(w, status, s.withWaitsOnState(r, s.withGateTeams(r, ticket)))
}

// withWaitsOnState fills in how far along each issue a job waits on is, as
// far as Machinist knows from the plans that filed them.
func (s *Server) withWaitsOnState(r *http.Request, ticket tickets.Ticket) tickets.Ticket {
	if r == nil || len(ticket.WaitsOn) == 0 {
		return ticket
	}
	states, err := s.store.BlockerStates(r.Context(), ticket.Repo, ticket.WaitsOn)
	if err != nil {
		slog.Warn("read what a job waits on", "job", ticket.ID, "err", err)
		return ticket
	}
	ticket.WaitsOnState = states
	return ticket
}

// withGateTeams fills in which teams a waiting job's gate needs, and who has
// approved for each so far.
func (s *Server) withGateTeams(r *http.Request, ticket tickets.Ticket) tickets.Ticket {
	if r == nil || ticket.Gate == nil || len(ticket.Gate.Teams) == 0 {
		return ticket
	}
	status, err := s.store.GateTeams(r.Context(), ticket)
	if err != nil {
		slog.Warn("read a gate's teams", "job", ticket.ID, "err", err)
		return ticket
	}
	gate := *ticket.Gate
	gate.TeamStatus = status
	ticket.Gate = &gate
	return ticket
}

func writeTicketError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sources.ErrInvalidRequest), errors.Is(err, tickets.ErrNoCheckpoint), errors.Is(err, tickets.ErrInvalidResumeStep), errors.Is(err, tickets.ErrInvalidWaitsOn):
		writeError(w, http.StatusBadRequest, err)
	case errors.Is(err, tickets.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	case errors.As(err, new(tickets.NotGateTeamError)):
		writeError(w, http.StatusForbidden, err)
	case errors.Is(err, tickets.ErrTicketEnded), errors.Is(err, tickets.ErrStillWorking), errors.Is(err, tickets.ErrNotWaiting),
		errors.Is(err, tickets.ErrNoLongerBlocked), errors.Is(err, tickets.ErrNotWorking), errors.Is(err, tickets.ErrNotPaused), errors.Is(err, errGateUnresumable), errors.Is(err, errHiddenJob):
		writeError(w, http.StatusConflict, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

func (s *Server) createTicket(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request sources.AssignRequest
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	request.OwnerUserID = s.requestOwner(r)
	team, err := s.jobTeam(r, request.Team)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	request.TeamID = team
	ticket, created, err := s.intake.Assign(r.Context(), request, tokenName)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	if err := s.checkReplay(r, ticket, created); err != nil {
		writeTicketError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		actorID, actorName := s.actorInfo(r, tokenName)
		s.audit(r, "job.started", actorID, actorName, ticket.ID, "succeeded")
	}
	s.writeTicket(w, r, status, ticket)
}

func (s *Server) listTickets(w http.ResponseWriter, r *http.Request, _ string) {
	query := r.URL.Query()
	filter := tickets.TicketFilter{
		Repo:      query.Get("repo"),
		ProjectID: query.Get("project"),
		Source:    query.Get("source"),
	}
	scope, err := s.teamScope(r)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	filter.Teams = scope
	if raw := strings.TrimSpace(query.Get("exclude_source")); raw != "" {
		filter.ExcludeSources = strings.Split(raw, ",")
	}
	if rawState := strings.TrimSpace(query.Get("state")); rawState != "" {
		for _, part := range strings.Split(rawState, ",") {
			if state := strings.TrimSpace(part); state != "" {
				filter.States = append(filter.States, state)
			}
		}
	}
	if sortBy := strings.TrimSpace(query.Get("sort")); sortBy != "" {
		if sortBy != "created" && sortBy != "updated" {
			writeError(w, http.StatusBadRequest, errors.New("sort must be created or updated"))
			return
		}
		filter.Sort = sortBy
	}

	view := strings.TrimSpace(query.Get("view"))
	if view != "" && view != "board" && view != "list" {
		writeError(w, http.StatusBadRequest, errors.New("view must be board or list"))
		return
	}

	if view == "board" {
		doneLimit := tickets.DefaultBoardDoneLimit
		if raw := strings.TrimSpace(query.Get("done_limit")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 1 || parsed > tickets.MaxTicketLimit {
				writeError(w, http.StatusBadRequest, fmt.Errorf("done_limit must be a whole number from 1 to %d", tickets.MaxTicketLimit))
				return
			}
			doneLimit = parsed
		}
		page, err := s.store.ListBoardTickets(r.Context(), filter, doneLimit)
		if err != nil {
			writeTicketError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, page)
		return
	}

	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > tickets.MaxTicketLimit {
			writeError(w, http.StatusBadRequest, fmt.Errorf("limit must be a whole number from 1 to %d", tickets.MaxTicketLimit))
			return
		}
		filter.Limit = parsed
	}
	if raw := strings.TrimSpace(query.Get("offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, errors.New("offset must be a non-negative whole number"))
			return
		}
		filter.Offset = parsed
	}

	page, err := s.store.ListTicketsPage(r.Context(), filter)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) getTicket(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	ticket, err := s.store.Ticket(r.Context(), id)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	entries, err := s.store.Entries(r.Context(), id)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	runs, err := s.store.Runs(r.Context(), id)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	figures, err := s.store.TicketFigures(r.Context(), id)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	scope, err := s.teamScope(r)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	children, err := s.childJobViews(r.Context(), id, scope, mcpJobState)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	loaded := s.factoryForTicket(ticket)
	detail := map[string]any{"ticket": s.withWaitsOnState(r, ticket), "entries": entries, "runs": runs, "figures": figures, "steps": presetStepsFrom(loaded, ticket.Agent, ticket.Harness, ticket.Model)}
	if ticket.ParentTicketID != "" {
		detail["parent_id"] = ticket.ParentTicketID
	}
	if len(children) > 0 {
		detail["children"] = children
	}
	if runsOn := effectiveRunsOnFrom(loaded, ticket); len(runsOn) > 0 {
		detail["runs_on"] = runsOn
	}
	// acting names the people runs acted as: the owners of teammates' runners
	// that took the job.
	if slices.ContainsFunc(runs, func(run tickets.Run) bool { return run.ActingUserID != "" }) {
		names, err := s.personNames(r.Context())
		if err != nil {
			writeTicketError(w, err)
			return
		}
		acting := map[string]string{}
		for _, run := range runs {
			if run.ActingUserID != "" {
				acting[run.ActingUserID] = cmp.Or(names[run.ActingUserID], run.ActingUserID)
			}
		}
		detail["acting"] = acting
	}
	if len(runs) > 0 && runs[len(runs)-1].Status == tickets.RunQueued {
		runners, _, err := s.store.Fleet(r.Context())
		if err != nil {
			writeTicketError(w, err)
			return
		}
		online := s.onlineRunners(runners)
		// waiting_for_runner says the job waits for a runner it may run on:
		// its owner's own, or a shared one. no_accounts names the teammates
		// whose runners would take it but whom Machinist cannot run it as.
		if len(online) > 0 {
			rules, err := s.newClaimRules(r.Context())
			if err != nil {
				writeTicketError(w, err)
				return
			}
			allowed, unable, err := rules.allowed(r.Context(), online, ticket.OwnerUserID, ticket.TeamID, ticket.Repo)
			if err != nil {
				writeTicketError(w, err)
				return
			}
			if len(allowed) == 0 {
				names, err := s.personNames(r.Context())
				if err != nil {
					writeTicketError(w, err)
					return
				}
				wait := runnerWait{NoAccounts: []string{}}
				if rules.withRunners[ticket.OwnerUserID] {
					wait.Owner = cmp.Or(names[ticket.OwnerUserID], ticket.OwnerUserID)
				} else {
					wait.Shared = true
				}
				for _, id := range unable {
					wait.NoAccounts = append(wait.NoAccounts, cmp.Or(names[id], id))
				}
				slices.Sort(wait.NoAccounts)
				detail["waiting_for_runner"] = wait
			}
			online = allowed
		}
		// waiting_for_images names the images, from the project and the
		// pipeline, that keep every online runner from taking the job.
		projectImage := ""
		if project, err := s.store.Project(r.Context(), ticket.ProjectID); err == nil {
			projectImage = project.Image
		}
		online, missingImages := allowingImages(online, jobImages(loaded, ticket.Agent, projectImage))
		if len(missingImages) > 0 {
			detail["waiting_for_images"] = missingImages
		}
		// waiting_for names the harnesses and waiting_for_labels names the
		// runs_on labels no online runner has, which keep the queued run from
		// starting.
		missingH, missingL := waitingForFrom(loaded, online, ticket.Agent, ticket.Harness, ticket.Model, ticket.RunsOn)
		if len(missingH) > 0 {
			detail["waiting_for"] = missingH
		}
		if len(missingL) > 0 {
			detail["waiting_for_labels"] = missingL
		}
	}
	writeJSON(w, http.StatusOK, detail)
}

// runnerWait says which runner a queued job waits for, when no online runner
// may take it.
type runnerWait struct {
	// Owner names the job's owner, whose own runner it waits for.
	Owner string `json:"owner,omitempty"`
	// Shared is set when it waits for a shared or shareable runner.
	Shared bool `json:"shared,omitempty"`
	// NoAccounts names the people whose runners, shared with the job's team,
	// would take it, but whom Machinist has no accounts to run it as.
	NoAccounts []string `json:"no_accounts"`
}

// childStepView is one step in a triggered child job's current/latest pipeline.
type childStepView struct {
	Name           string `json:"name"`
	State          string `json:"state"`
	DurationMillis int64  `json:"duration_millis,omitempty"`
	Error          string `json:"error,omitempty"`
}

// childJobView is one direct child job triggered by a parent job.
type childJobView struct {
	ID            string          `json:"id"`
	Pipeline      string          `json:"pipeline"`
	Preset        string          `json:"preset"`
	State         string          `json:"state"`
	Title         string          `json:"title"`
	Runner        string          `json:"runner,omitempty"`
	TriggerOrigin string          `json:"trigger_origin,omitempty"`
	Summary       string          `json:"summary,omitempty"`
	GateStep      string          `json:"gate_step,omitempty"`
	GateMessage   string          `json:"gate_message,omitempty"`
	Steps         []childStepView `json:"steps,omitempty"`
}

func childTriggerOrigin(child tickets.Ticket, requestKey string) string {
	if rest, ok := strings.CutPrefix(requestKey, "trigger:"); ok {
		if _, step, ok := strings.Cut(rest, ":"); ok && step != "" {
			return step
		}
	}
	if strings.HasPrefix(requestKey, "on_merge:") || child.MergeSHA != "" {
		return "on_merge"
	}
	return ""
}

func buildChildSteps(preset []stepView, child tickets.Ticket, runs []tickets.Run, started []string, state string) []childStepView {
	if len(runs) == 0 {
		if len(preset) == 0 {
			return nil
		}
		steps := make([]childStepView, 0, len(preset))
		for _, step := range preset {
			steps = append(steps, childStepView{Name: step.Name, State: "pending"})
		}
		return steps
	}

	// Stitch gate-resumed runs into the latest logical execution.
	start := len(runs) - 1
	for start > 0 && runs[start].ResumeFromStep != "" && runs[start-1].Status == tickets.RunWaiting {
		start--
	}
	group := runs[start:]

	order := make([]string, 0)
	seen := make(map[string]childStepView)
	put := func(step childStepView) {
		if _, ok := seen[step.Name]; !ok {
			order = append(order, step.Name)
		}
		seen[step.Name] = step
	}

	for idx, run := range group {
		isContinuation := idx > 0 && run.ResumeFromStep != ""
		isLast := idx == len(group)-1
		going := run.Status == tickets.RunRunning || run.Status == tickets.RunQueued
		if isContinuation {
			for name, existing := range seen {
				if existing.State == protocol.StageWaiting {
					existing.State = tickets.GateDecisionApproved
					seen[name] = existing
				}
			}
		}

		if len(run.Stages) > 0 {
			for _, stage := range run.Stages {
				if isContinuation {
					if stage.Name == "checkout" && seen["checkout"].State == "succeeded" {
						continue
					}
					if stage.State == protocol.StageSkipped && stage.Outcome == protocol.StageOutcomeResumed {
						continue
					}
					if stage.State == protocol.StageSkipped {
						if prev, ok := seen[stage.Name]; ok && (prev.State == "succeeded" || prev.State == tickets.GateDecisionApproved) {
							continue
						}
					}
				}
				put(childStepView{
					Name:           stage.Name,
					State:          stage.State,
					DurationMillis: stage.DurationMillis,
					Error:          stage.Error,
				})
			}
		} else if isLast && len(started) > 0 {
			for sIdx, name := range started {
				if isContinuation && name == "checkout" && seen["checkout"].State == "succeeded" {
					continue
				}
				stepState := "unknown"
				if going {
					if sIdx == len(started)-1 {
						stepState = "running"
					} else {
						stepState = "succeeded"
					}
				}
				put(childStepView{Name: name, State: stepState})
			}
		}

		if isContinuation && isLast && going && len(run.Stages) == 0 {
			for name, existing := range seen {
				if existing.State == protocol.StageSkipped {
					existing.State = "pending"
					seen[name] = existing
				}
			}
		}
	}

	latestRun := group[len(group)-1]
	going := latestRun.Status == tickets.RunRunning || latestRun.Status == tickets.RunQueued
	resumingAfterGate := child.State == tickets.StateWorking && child.Gate != nil && child.Gate.Decision == tickets.GateDecisionApproved

	gateResolved := false
	for _, name := range order {
		existing := seen[name]
		if existing.State == protocol.StageWaiting {
			if child.State == tickets.StateWaiting {
				gateResolved = true
				continue
			}
			switch {
			case child.Gate != nil && child.Gate.Decision == tickets.GateDecisionApproved:
				existing.State = tickets.GateDecisionApproved
				if resumingAfterGate {
					gateResolved = true
				}
			case child.Gate != nil && child.Gate.Decision == tickets.GateDecisionDenied:
				existing.State = tickets.GateDecisionDenied
			case child.Gate != nil && child.Gate.Decision == tickets.GateDecisionTimedOut:
				existing.State = tickets.GateDecisionTimedOut
			default:
				existing.State = "cancelled"
			}
			seen[name] = existing
		} else if gateResolved && existing.State == protocol.StageSkipped {
			existing.State = "pending"
			seen[name] = existing
		}
	}

	if state == mcpJobNeedsYou {
		if mergeStep, ok := seen["merge"]; ok && mergeStep.State == "succeeded" {
			mergeStep.State = "held"
			seen["merge"] = mergeStep
		}
	}

	planned := make(map[string]bool, len(preset))
	for _, step := range preset {
		planned[step.Name] = true
	}
	allInPreset := true
	for _, name := range order {
		if !planned[name] {
			allInPreset = false
			break
		}
	}

	if len(preset) == 0 || (len(order) > 0 && !allInPreset) {
		steps := make([]childStepView, 0, len(order))
		for _, name := range order {
			steps = append(steps, seen[name])
		}
		return steps
	}

	unreached := protocol.StageSkipped
	if going || child.State == tickets.StateWaiting || child.State == tickets.StatePaused || resumingAfterGate {
		unreached = "pending"
	}
	steps := make([]childStepView, 0, len(preset))
	for _, step := range preset {
		if existing, ok := seen[step.Name]; ok {
			steps = append(steps, existing)
		} else {
			steps = append(steps, childStepView{Name: step.Name, State: unreached})
		}
	}
	return steps
}

func (s *Server) childJobViews(ctx context.Context, parentID string, scope tickets.TeamScope, stateOf func(tickets.Ticket, []tickets.Run) string) ([]childJobView, error) {
	children, err := s.store.ChildTickets(ctx, parentID)
	if err != nil {
		return nil, err
	}
	children = slices.DeleteFunc(children, func(child tickets.Ticket) bool { return !scope.AllowsJob(child) })
	if len(children) == 0 {
		return nil, nil
	}
	views := make([]childJobView, 0, len(children))
	for _, child := range children {
		runs, err := s.store.Runs(ctx, child.ID)
		if err != nil {
			return nil, err
		}
		state := stateOf(child, runs)
		requestKey, err := s.store.RequestKey(ctx, child.ID)
		if err != nil {
			return nil, err
		}
		var runnerName, summary, gateStep, gateMessage string
		var startedSteps []string
		if len(runs) > 0 {
			latestRun := &runs[len(runs)-1]
			runnerName = latestRun.Runner
			if latestRun.Report != nil {
				summary = strings.TrimSpace(latestRun.Report.Summary)
			}
			if len(latestRun.Stages) == 0 && (latestRun.Status == tickets.RunRunning || latestRun.Status == tickets.RunQueued) {
				startedSteps, err = s.store.RunStartedSteps(ctx, latestRun.ID)
				if err != nil {
					return nil, err
				}
			}
		}
		if summary == "" && (child.State == tickets.StateFailed || child.State == tickets.StateCancelled) {
			msg, err := s.store.LatestMessage(ctx, child.ID)
			if err != nil {
				return nil, err
			}
			summary = strings.TrimSpace(msg)
		}
		if child.State == tickets.StateWaiting && child.Gate != nil {
			gateStep = child.Gate.Step
			gateMessage = strings.TrimSpace(child.Gate.Message)
		}
		views = append(views, childJobView{
			ID:            child.ID,
			Pipeline:      child.Agent,
			Preset:        child.Agent,
			State:         state,
			Title:         child.Title,
			Runner:        runnerName,
			TriggerOrigin: childTriggerOrigin(child, requestKey),
			Summary:       summary,
			GateStep:      gateStep,
			GateMessage:   gateMessage,
			Steps:         buildChildSteps(s.presetStepsForTicket(child), child, runs, startedSteps, state),
		})
	}
	return views, nil
}

func effectiveRunsOnFrom(loaded *factory.Factory, ticket tickets.Ticket) []string {
	if len(ticket.RunsOn) > 0 {
		return ticket.RunsOn
	}
	if loaded == nil {
		return nil
	}
	preset, ok := loaded.Preset(ticket.Agent)
	if !ok {
		return nil
	}
	return engine.EffectiveRunsOn(preset, ticket.RunsOn)
}

// factoryForTicket returns the factory that governs ticket: its pinned
// pre-reload factory while it is still working in that generation, or the
// server's current factory otherwise.
func (s *Server) factoryForTicket(ticket tickets.Ticket) *factory.Factory {
	if s.engine != nil && ticket.State == tickets.StateWorking {
		if pinned := s.engine.PinnedFactory(ticket.ID, ticket.UpdatedAt); pinned != nil {
			return pinned
		}
	}
	return s.state().factory
}

// presetStepsForTicket lists the steps of a preset, in order, with the agents
// each runs, so the UI can draw a job's pipeline before its first run starts.
// A queued ticket pinned before a reload uses the factory it started with. A
// preset that is gone has none.
func (s *Server) presetStepsForTicket(ticket tickets.Ticket) []stepView {
	return presetStepsFrom(s.factoryForTicket(ticket), ticket.Agent, ticket.Harness, ticket.Model)
}

func presetStepsFrom(loaded *factory.Factory, name, harnessName, model string) []stepView {
	if loaded == nil {
		return []stepView{}
	}
	preset, ok := loaded.Preset(name)
	if !ok {
		return []stepView{}
	}
	return stepViews(loaded, preset.WithOverride(harnessName, model))
}

// stepAfterGate is the step a run resumes from once a person approves the
// gate step gate: the step after it, at the top of the pipeline or among the
// steps of the loop that holds it.
func stepAfterGate(preset factory.Preset, gate string) (string, error) {
	steps := preset.Steps
	index := presetStepIndex(preset, gate)
	if index < 0 {
		if top := runner.TopStep(preset.Steps, gate); top >= 0 && preset.Steps[top].Loop != nil {
			steps = preset.Steps[top].Loop.Steps
			index = slices.IndexFunc(steps, func(step runner.Step) bool { return step.Name == gate })
		}
	}
	switch {
	case index < 0:
		return "", fmt.Errorf("gate step %q is no longer in pipeline %q", gate, preset.Name)
	case steps[index].Gate == nil:
		return "", fmt.Errorf("step %q in pipeline %q is no longer a gate", gate, preset.Name)
	case index+1 >= len(steps):
		return "", fmt.Errorf("gate step %q has no following step in pipeline %q", gate, preset.Name)
	}
	return steps[index+1].Name, nil
}

func presetStepIndex(preset factory.Preset, name string) int {
	for index, step := range preset.Steps {
		if step.Name == name {
			return index
		}
	}
	return -1
}

// checkResumeStep reports why a job of pipeline name cannot be retried from
// step fromStep, given the step its saved checkpoint stopped at, failedStep
// (empty before the checkpoint is read). A retry starts at a step after
// checkout and no later than the one that failed. It may start at one of a
// loop's steps only when the job stopped in that loop: the run goes on the
// time round the loop stopped in, which the checkpoint saved.
func checkResumeStep(preset factory.Preset, name, fromStep, failedStep string) error {
	resumeIdx := runner.TopStep(preset.Steps, fromStep)
	if resumeIdx < 0 {
		return fmt.Errorf("step %q is not in pipeline %q", fromStep, name)
	}
	top := preset.Steps[resumeIdx]
	inLoop := top.Name != fromStep
	if inLoop && top.Loop == nil {
		return fmt.Errorf("step %q is a branch of group %q; retry from %q instead", fromStep, top.Name, top.Name)
	}
	checkoutIdx := presetStepIndex(preset, "checkout")
	if resumeIdx == 0 || (checkoutIdx >= 0 && resumeIdx <= checkoutIdx) {
		return fmt.Errorf("cannot resume from step %q; use a full rerun instead", fromStep)
	}
	if failedStep == "" {
		return nil
	}
	failedIdx := runner.TopStep(preset.Steps, failedStep)
	if failedIdx >= 0 && resumeIdx > failedIdx {
		return fmt.Errorf("cannot resume from step %q after failed step %q", fromStep, failedStep)
	}
	if inLoop && failedIdx != resumeIdx {
		return fmt.Errorf("cannot resume from step %q: the job did not stop in loop %q; retry from %q instead", fromStep, top.Name, top.Name)
	}
	return nil
}

func (s *Server) rerunTicketWithBody(w http.ResponseWriter, r *http.Request, id, tokenName string) (tickets.Ticket, bool) {
	var request struct {
		FromStep string `json:"from_step"`
		// Message is a person's reply, such as the answer to what the job
		// asked. The new run sees it in the job's log.
		Message string `json:"message"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
		err := json.NewDecoder(r.Body).Decode(&request)
		if err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
			return tickets.Ticket{}, false
		}
	}
	fromStep := strings.TrimSpace(request.FromStep)
	message := strings.TrimSpace(request.Message)
	if message != "" && fromStep != "" {
		writeError(w, http.StatusBadRequest, errors.New("a reply runs the whole job again; send message or from_step, not both"))
		return tickets.Ticket{}, false
	}
	if message != "" {
		ticket, err := s.store.Reply(r.Context(), id, tokenName, []tickets.Comment{{Body: message}})
		if err != nil {
			writeTicketError(w, err)
			return tickets.Ticket{}, false
		}
		return ticket, true
	}
	if fromStep == "" {
		ticket, err := s.store.Rerun(r.Context(), id, tokenName)
		if err != nil {
			writeTicketError(w, err)
			return tickets.Ticket{}, false
		}
		return ticket, true
	}
	existing, err := s.store.Ticket(r.Context(), id)
	if err != nil {
		writeTicketError(w, err)
		return tickets.Ticket{}, false
	}
	if existing.State == tickets.StateWorking || existing.State == tickets.StateWaiting || existing.State == tickets.StatePaused {
		writeTicketError(w, tickets.ErrStillWorking)
		return tickets.Ticket{}, false
	}
	if loaded := s.factoryForTicket(existing); loaded != nil {
		if preset, ok := loaded.Preset(existing.Agent); ok {
			if err := checkResumeStep(preset, existing.Agent, fromStep, ""); err != nil {
				writeError(w, http.StatusBadRequest, err)
				return tickets.Ticket{}, false
			}
			_, cp, err := s.store.LatestCheckpoint(r.Context(), id)
			if err != nil {
				writeTicketError(w, err)
				return tickets.Ticket{}, false
			}
			if err := checkResumeStep(preset, existing.Agent, fromStep, cp.FailedStep); err != nil {
				writeError(w, http.StatusBadRequest, err)
				return tickets.Ticket{}, false
			}
		}
	}
	ticket, err := s.store.RerunFromStep(r.Context(), id, tokenName, fromStep)
	if err != nil {
		writeTicketError(w, err)
		return tickets.Ticket{}, false
	}
	return ticket, true
}

func (s *Server) rerunTicket(w http.ResponseWriter, r *http.Request, tokenName string) {
	ticket, ok := s.rerunTicketWithBody(w, r, r.PathValue("id"), tokenName)
	if !ok {
		return
	}
	if s.engine != nil {
		s.engine.UnpinBefore(ticket.ID, ticket.UpdatedAt)
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "job.rerun", actorID, actorName, ticket.ID, "succeeded")
	writeJSON(w, http.StatusOK, ticket)
}

// setTicketWaitsOn sets the issues or work items, by number, that a job that
// needs input waits on: Machinist runs it again once they are all done. An
// empty list stops it waiting, so it waits for a person's answer.
func (s *Server) setTicketWaitsOn(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request struct {
		WaitsOn []int `json:"waits_on"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	ticket, err := s.store.SetWaitsOn(r.Context(), r.PathValue("id"), tokenName, request.WaitsOn)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "job.waits_on_changed", actorID, actorName, ticket.ID, "succeeded")
	s.writeTicket(w, r, http.StatusOK, ticket)
}

func (s *Server) cancelTicket(w http.ResponseWriter, r *http.Request, tokenName string) {
	ticket, err := s.store.Cancel(r.Context(), r.PathValue("id"), tokenName)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	if s.engine != nil {
		s.engine.UnpinThrough(ticket.ID, ticket.UpdatedAt)
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "job.cancelled", actorID, actorName, ticket.ID, "succeeded")
	s.writeTicket(w, r, http.StatusOK, ticket)
}

func normalizeGateReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if !utf8.ValidString(reason) {
		reason = strings.TrimSpace(strings.ToValidUTF8(reason, ""))
	}
	reason = strings.ReplaceAll(reason, "\x00", "")
	return strings.TrimSpace(truncateUTF8(reason, maxGateReasonBytes))
}

func decodeGateReason(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.Body == nil {
		return "", true
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return "", false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return "", true
	}
	if !hasBearerHeader(r) {
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, errors.New("Content-Type must be application/json"))
			return "", false
		}
	}
	var request struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return "", false
	}
	return normalizeGateReason(request.Reason), true
}

func (s *Server) approveGate(r *http.Request, id, by, reason string) (tickets.Ticket, error) {
	ctx := r.Context()
	existing, err := s.store.Ticket(ctx, id)
	if err != nil {
		return tickets.Ticket{}, err
	}
	if existing.State != tickets.StateWaiting {
		return tickets.Ticket{}, tickets.ErrNotWaiting
	}
	gateStep := ""
	if existing.Gate != nil {
		gateStep = existing.Gate.Step
	}
	if gateStep == "" {
		return tickets.Ticket{}, fmt.Errorf("%w: ticket %q has no active gate step", errGateUnresumable, existing.ID)
	}
	loaded := s.state().factory
	if loaded == nil {
		return tickets.Ticket{}, fmt.Errorf("%w: pipeline %q is no longer in the factory; cancel this job instead", errGateUnresumable, existing.Agent)
	}
	preset, ok := loaded.Preset(existing.Agent)
	if !ok {
		return tickets.Ticket{}, fmt.Errorf("%w: pipeline %q is no longer in the factory; cancel this job instead", errGateUnresumable, existing.Agent)
	}
	nextStep, err := stepAfterGate(preset, gateStep)
	if err != nil {
		return tickets.Ticket{}, fmt.Errorf("%w: %w; cancel this job instead", errGateUnresumable, err)
	}
	approver, err := s.gateApprover(r, by)
	if err != nil {
		return tickets.Ticket{}, err
	}
	ticket, err := s.store.ApproveGateFor(ctx, id, approver, reason, nextStep)
	if err != nil {
		return tickets.Ticket{}, err
	}
	if ticket.State == tickets.StateWaiting {
		// Other teams have still to approve.
		return ticket, nil
	}
	if s.engine != nil {
		s.engine.UnpinBefore(ticket.ID, ticket.UpdatedAt)
	}
	return ticket, nil
}

func (s *Server) denyGate(ctx context.Context, id, by, reason string) (tickets.Ticket, error) {
	ticket, err := s.store.DenyGate(ctx, id, by, reason)
	if err != nil {
		return tickets.Ticket{}, err
	}
	if s.engine != nil {
		s.engine.UnpinThrough(ticket.ID, ticket.UpdatedAt)
	}
	return ticket, nil
}

func (s *Server) approveTicket(w http.ResponseWriter, r *http.Request, tokenName string) {
	reason, ok := decodeGateReason(w, r)
	if !ok {
		return
	}
	ticket, err := s.approveGate(r, r.PathValue("id"), tokenName, reason)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "gate.approved", actorID, actorName, ticket.ID, "succeeded")
	s.writeTicket(w, r, http.StatusOK, ticket)
}

func (s *Server) denyTicket(w http.ResponseWriter, r *http.Request, tokenName string) {
	reason, ok := decodeGateReason(w, r)
	if !ok {
		return
	}
	ticket, err := s.denyGate(r.Context(), r.PathValue("id"), tokenName, reason)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "gate.denied", actorID, actorName, ticket.ID, "succeeded")
	s.writeTicket(w, r, http.StatusOK, ticket)
}

func (s *Server) deleteTicket(w http.ResponseWriter, r *http.Request, tokenName string) {
	id := r.PathValue("id")
	if err := s.store.DeleteTicket(r.Context(), id); err != nil {
		writeTicketError(w, err)
		return
	}
	if s.engine != nil {
		s.engine.Unpin(id)
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "job.deleted", actorID, actorName, id, "succeeded")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runEvents(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	if _, err := s.store.Run(r.Context(), id); err != nil {
		writeTicketError(w, err)
		return
	}
	var after int64
	if value := r.URL.Query().Get("after"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, errors.New("after must be a non-negative number"))
			return
		}
		after = parsed
	}
	page, err := s.store.RunEvents(r.Context(), id, after)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// runPatch downloads the change a run saved as a patch because it could not
// push it, for git am.
func (s *Server) runPatch(w http.ResponseWriter, r *http.Request, _ string) {
	run, err := s.store.Run(r.Context(), r.PathValue("id"))
	if err != nil {
		writeTicketError(w, err)
		return
	}
	body, err := s.store.RunPatch(r.Context(), run.ID)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/x-diff; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+patchName(run.TicketID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// patchName names a job's patch file after the job, keeping only characters
// that are safe in a header and a file name.
func patchName(ticketID string) string {
	safe := strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, ticketID)
	if safe == "" {
		safe = "change"
	}
	return safe + ".patch"
}

func (s *Server) ledger(w http.ResponseWriter, r *http.Request, _ string) {
	var since time.Time
	if value := r.URL.Query().Get("since"); value != "" {
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("since must be an RFC 3339 time"))
			return
		}
		since = parsed
	}
	scope, err := s.teamScope(r)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	ledger, err := s.store.Ledger(r.Context(), r.URL.Query().Get("repo"), since, scope)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ledger)
}

// usageDays is how far back the usage charts on Home look.
const usageDays = 14

func (s *Server) usage(w http.ResponseWriter, r *http.Request, _ string) {
	scope, err := s.teamScope(r)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	usage, err := s.store.Usage(r.Context(), usageDays, scope)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

// maxStatsDays is the longest window the dashboard can ask for.
const maxStatsDays = 90

func (s *Server) stats(w http.ResponseWriter, r *http.Request, _ string) {
	days := usageDays
	if value := r.URL.Query().Get("days"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > maxStatsDays {
			writeError(w, http.StatusBadRequest, errors.New("days must be a whole number from 1 to 90"))
			return
		}
		days = parsed
	}
	repo := strings.TrimSpace(r.URL.Query().Get("repo"))
	scope, err := s.teamScope(r)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	stats, err := s.store.Stats(r.Context(), days, repo, scope)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) listRepositories(w http.ResponseWriter, r *http.Request, tokenName string) {
	repositories, err := s.intake.Connected(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if repositories == nil {
		repositories = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"repositories": repositories, "name": tokenName})
}

func (s *Server) listAutomations(w http.ResponseWriter, r *http.Request, _ string) {
	automations, err := s.schedule.Status(r.Context())
	if err != nil {
		writeTicketError(w, err)
		return
	}
	scope, err := s.teamScope(r)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	for index := range automations {
		automations[index].HideLast(scope)
	}
	writeJSON(w, http.StatusOK, map[string]any{"automations": automations})
}

type automationRequest struct {
	Name       string            `json:"name"`
	Repo       string            `json:"repo"`
	BaseBranch string            `json:"base_branch,omitempty"`
	Pipeline   string            `json:"pipeline"`
	Preset     string            `json:"preset"`
	Prompt     string            `json:"prompt"`
	Schedule   string            `json:"schedule"`
	Timezone   string            `json:"timezone"`
	Harness    string            `json:"harness"`
	Model      string            `json:"model"`
	RunsOn     []string          `json:"runs_on,omitempty"`
	Vars       map[string]string `json:"vars,omitempty"`
}

func (s *Server) resolveConnectedRepo(r *http.Request, repo string) (string, error) {
	connected, err := s.intake.Connected(r.Context())
	if err != nil {
		return "", err
	}
	for _, candidate := range connected {
		if strings.EqualFold(candidate, repo) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("repository %q is not connected", repo)
}

func (s *Server) validateAutomationInput(r *http.Request, name string, req automationRequest) (tickets.Automation, int, error) {
	name = strings.TrimSpace(name)
	if !factory.ValidName(name) {
		return tickets.Automation{}, http.StatusBadRequest, fmt.Errorf("name must start with a letter or digit and contain only letters, digits, hyphens and underscores")
	}
	repo := strings.TrimSpace(req.Repo)
	if repo == "" {
		return tickets.Automation{}, http.StatusBadRequest, errors.New("repo is required")
	}
	canonicalRepo, err := s.resolveConnectedRepo(r, repo)
	if err != nil {
		return tickets.Automation{}, http.StatusBadRequest, err
	}
	// An automation's jobs belong to the project that works on its repository.
	if _, err := s.store.ProjectForRepo(r.Context(), canonicalRepo); errors.Is(err, tickets.ErrNotFound) {
		return tickets.Automation{}, http.StatusBadRequest, fmt.Errorf("%s has no project; create one for it first", canonicalRepo)
	} else if err != nil {
		return tickets.Automation{}, http.StatusInternalServerError, err
	}
	if err := protocol.ValidateBaseBranch(req.BaseBranch); err != nil {
		return tickets.Automation{}, http.StatusBadRequest, err
	}
	preset, err := sources.ResolvePipelineAlias(req.Pipeline, req.Preset)
	if err != nil {
		return tickets.Automation{}, http.StatusBadRequest, err
	}
	if preset == "" {
		return tickets.Automation{}, http.StatusBadRequest, errors.New("pipeline is required")
	}
	loaded := s.state().factory
	if loaded == nil {
		return tickets.Automation{}, http.StatusBadRequest, fmt.Errorf("pipeline %q does not exist", preset)
	}
	loadedPreset, ok := loaded.Preset(preset)
	if !ok {
		return tickets.Automation{}, http.StatusBadRequest, fmt.Errorf("pipeline %q does not exist", preset)
	}
	if _, err := loadedPreset.ResolveVars(req.Vars); err != nil {
		return tickets.Automation{}, http.StatusBadRequest, err
	}
	var vars map[string]string
	if len(req.Vars) > 0 {
		vars = maps.Clone(req.Vars)
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return tickets.Automation{}, http.StatusBadRequest, errors.New("prompt is required")
	}
	harnessName := strings.TrimSpace(req.Harness)
	if err := factory.ValidateHarnessOverride(harnessName); err != nil {
		return tickets.Automation{}, http.StatusBadRequest, err
	}
	model := strings.TrimSpace(req.Model)
	runsOn, err := config.NormalizeLabels(req.RunsOn)
	if err != nil {
		return tickets.Automation{}, http.StatusBadRequest, fmt.Errorf("runs_on: %w", err)
	}
	schedule := strings.TrimSpace(req.Schedule)
	timezone := strings.TrimSpace(req.Timezone)
	if schedule != "" {
		if timezone == "" {
			timezone = "UTC"
		}
		if _, err := triggers.ParseCron(schedule, timezone); err != nil {
			return tickets.Automation{}, http.StatusBadRequest, err
		}
	} else if timezone != "" {
		return tickets.Automation{}, http.StatusBadRequest, errors.New("timezone requires schedule")
	}
	return tickets.Automation{
		Name:       name,
		Repo:       canonicalRepo,
		BaseBranch: req.BaseBranch,
		Pipeline:   preset,
		Preset:     preset,
		Prompt:     prompt,
		Schedule:   schedule,
		Timezone:   timezone,
		Harness:    harnessName,
		Model:      model,
		RunsOn:     runsOn,
		Vars:       vars,
	}, http.StatusOK, nil
}

func (s *Server) createAutomation(w http.ResponseWriter, r *http.Request, tokenName string) {
	var req automationRequest
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	automation, status, err := s.validateAutomationInput(r, req.Name, req)
	if err != nil {
		writeError(w, status, err)
		return
	}
	if s.schedule.HasFileAutomation(automation.Name) {
		writeError(w, http.StatusConflict, fmt.Errorf("an automation named %q already exists in factory/automations/", automation.Name))
		return
	}
	automation.CreatedBy = tokenName
	automation.OwnerUserID = s.requestOwner(r)
	created, err := s.store.CreateAutomation(r.Context(), automation)
	if err != nil {
		if errors.Is(err, tickets.ErrAutomationExists) {
			writeError(w, http.StatusConflict, err)
			return
		}
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "automation.created", actorID, actorName, created.Name, "succeeded")
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) updateAutomation(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	if s.schedule.HasFileAutomation(name) {
		writeError(w, http.StatusConflict, errors.New("automations defined in factory/automations/ cannot be edited here"))
		return
	}
	var req automationRequest
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	automation, status, err := s.validateAutomationInput(r, name, req)
	if err != nil {
		writeError(w, status, err)
		return
	}
	updated, err := s.store.UpdateAutomation(r.Context(), automation)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "automation.updated", actorID, actorName, updated.Name, "succeeded")
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteAutomation(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	if s.schedule.HasFileAutomation(name) {
		writeError(w, http.StatusConflict, errors.New("automations defined in factory/automations/ cannot be deleted here"))
		return
	}
	removed, err := s.store.DeleteAutomation(r.Context(), name)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, tickets.ErrNotFound)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "automation.deleted", actorID, actorName, name, "succeeded")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runAutomation(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request struct {
		Prompt     *string            `json:"prompt"`
		Repo       *string            `json:"repo"`
		BaseBranch *string            `json:"base_branch"`
		Pipeline   *string            `json:"pipeline"`
		Preset     *string            `json:"preset"`
		Harness    *string            `json:"harness"`
		Model      *string            `json:"model"`
		RunsOn     *[]string          `json:"runs_on"`
		Vars       *map[string]string `json:"vars"`
		Team       string             `json:"team"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
		err := json.NewDecoder(r.Body).Decode(&request)
		if err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
			return
		}
	}
	var overrides sources.RunOverrides
	if request.Prompt != nil {
		overrides.Prompt = strings.TrimSpace(*request.Prompt)
		if overrides.Prompt == "" {
			writeError(w, http.StatusBadRequest, errors.New("prompt cannot be empty"))
			return
		}
	}
	if request.Repo != nil {
		repo := strings.TrimSpace(*request.Repo)
		if repo == "" {
			writeError(w, http.StatusBadRequest, errors.New("repo cannot be empty"))
			return
		}
		canonicalRepo, err := s.resolveConnectedRepo(r, repo)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		overrides.Repo = canonicalRepo
	}
	if request.BaseBranch != nil {
		if err := protocol.ValidateBaseBranch(*request.BaseBranch); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		overrides.BaseBranch = *request.BaseBranch
		overrides.OverrideBaseBranch = true
	}
	if request.Pipeline != nil || request.Preset != nil {
		var p, leg string
		if request.Pipeline != nil {
			p = strings.TrimSpace(*request.Pipeline)
		}
		if request.Preset != nil {
			leg = strings.TrimSpace(*request.Preset)
		}
		if request.Pipeline != nil && request.Preset != nil && p != leg {
			writeError(w, http.StatusBadRequest, fmt.Errorf("conflicting pipeline %q and preset %q; specify only pipeline", p, leg))
			return
		}
		preset := p
		if preset == "" {
			preset = leg
		}
		if preset == "" {
			writeError(w, http.StatusBadRequest, errors.New("pipeline cannot be empty"))
			return
		}
		loaded := s.state().factory
		if loaded == nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("pipeline %q does not exist", preset))
			return
		}
		if _, ok := loaded.Preset(preset); !ok {
			writeError(w, http.StatusBadRequest, fmt.Errorf("pipeline %q does not exist", preset))
			return
		}
		overrides.Preset = preset
	}
	if request.Harness != nil {
		harnessName := strings.TrimSpace(*request.Harness)
		if err := factory.ValidateHarnessOverride(harnessName); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		overrides.Harness = harnessName
		overrides.OverrideHarness = true
	}
	if request.Model != nil {
		overrides.Model = strings.TrimSpace(*request.Model)
		overrides.OverrideModel = true
	}
	if request.RunsOn != nil {
		runsOn, err := config.NormalizeLabels(*request.RunsOn)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("runs_on: %w", err))
			return
		}
		overrides.RunsOn = runsOn
		overrides.OverrideRunsOn = true
	}
	if request.Vars != nil {
		overrides.Vars = maps.Clone(*request.Vars)
		overrides.OverrideVars = true
	}
	overrides.OwnerUserID = s.requestOwner(r)
	team, err := s.jobTeam(r, request.Team)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	overrides.TeamID = team
	ticket, created, err := s.schedule.RunNow(r.Context(), r.PathValue("name"), tokenName, overrides)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	if err := s.checkReplay(r, ticket, created); err != nil {
		writeTicketError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		actorID, actorName := s.actorInfo(r, tokenName)
		s.audit(r, "job.started", actorID, actorName, ticket.ID, "succeeded")
	}
	s.writeTicket(w, r, status, ticket)
}

// triggerView describes a downstream pipeline trigger on /api/v1/pipelines and /api/v1/presets.
type triggerView struct {
	Pipeline string            `json:"pipeline"`
	Preset   string            `json:"preset"`
	Vars     map[string]string `json:"vars,omitempty"`
}

// presetView is what the New job form and Settings show of a pipeline: its name,
// what it does, any inheritance or model overrides, and its steps in order.
type presetView struct {
	Name          string                   `json:"name"`
	Description   string                   `json:"description"`
	Extends       string                   `json:"extends,omitempty"`
	Harness       string                   `json:"harness,omitempty"`
	Model         string                   `json:"model,omitempty"`
	RunsOn        []string                 `json:"runs_on,omitempty"`
	TimeoutMillis int64                    `json:"timeout_millis,omitempty"`
	Inputs        map[string]factory.Input `json:"inputs,omitempty"`
	OnMerge       []triggerView            `json:"on_merge,omitempty"`
	Budget        *runner.Budget           `json:"budget,omitempty"`
	Keep          []string                 `json:"keep,omitempty"`
	Image         string                   `json:"image,omitempty"`
	Steps         []presetStepView         `json:"steps"`
	// Definition is the pipeline as it is edited, when it is in the database.
	Definition *pipelineDefinition `json:"definition,omitempty"`
}

// presetStepView is one step on /api/v1/pipelines and /api/v1/presets: its command, any referenced
// factory scripts, timeouts, and the resolved agents it runs.
type presetStepView struct {
	Name              string               `json:"name"`
	Run               string               `json:"run,omitempty"`
	Gate              *runner.Gate         `json:"gate,omitempty"`
	Trigger           *triggerView         `json:"trigger,omitempty"`
	Scripts           []factory.StepScript `json:"scripts,omitempty"`
	TimeoutMillis     int64                `json:"timeout_millis,omitempty"`
	IdleTimeoutMillis int64                `json:"idle_timeout_millis,omitempty"`
	If                string               `json:"if,omitempty"`
	ContinueOnError   bool                 `json:"continue_on_error,omitempty"`
	Task              string               `json:"task,omitempty"`
	Prompt            string               `json:"prompt,omitempty"`
	Hide              []string             `json:"hide,omitempty"`
	Image             string               `json:"image,omitempty"`
	Services          []serviceView        `json:"services,omitempty"`
	Agents            []protocol.Agent     `json:"agents"`
	// Parallel is a group's branches.
	Parallel []presetStepView `json:"parallel,omitempty"`
	// Loop is a loop's limit, condition and steps.
	Loop *loopView `json:"loop,omitempty"`
}

// serviceView is a step's service. Its env is left out: it is the
// pipeline's to show, in the pipeline's definition.
type serviceView struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	Port  int    `json:"port,omitempty"`
}

type loopView struct {
	Max   int              `json:"max"`
	Until string           `json:"until"`
	Steps []presetStepView `json:"steps"`
}

// stepView is one step and the agents it runs, with their harness and model.
// A group's branches follow it, each naming the group.
type stepView struct {
	Name  string `json:"name"`
	Group string `json:"group,omitempty"`
	// Kind is set on a step that holds others: protocol.StageKindGroup or
	// protocol.StageKindLoop.
	Kind   string           `json:"kind,omitempty"`
	Agents []protocol.Agent `json:"agents"`
}

func stepViews(loaded *factory.Factory, preset factory.Preset) []stepView {
	steps := make([]stepView, 0, len(preset.Steps))
	for _, step := range preset.Steps {
		effective := preset.EffectiveStep(step)
		view := stepView{Name: step.Name, Agents: loaded.StepAgents(effective)}
		switch {
		case effective.Loop != nil:
			view.Kind = protocol.StageKindLoop
		case len(effective.Parallel) > 0:
			view.Kind = protocol.StageKindGroup
		}
		steps = append(steps, view)
		for _, branch := range effective.Body() {
			steps = append(steps, stepView{Name: branch.Name, Group: step.Name, Agents: loaded.StepAgents(branch)})
		}
	}
	return steps
}

func presetStepViews(loaded *factory.Factory, preset factory.Preset) []presetStepView {
	steps := make([]presetStepView, 0, len(preset.Steps))
	for _, step := range preset.Steps {
		steps = append(steps, presetStepViewOf(loaded, preset.EffectiveStep(step)))
	}
	return steps
}

// presetStepViewOf is one step, already effective, and a group's branches.
func presetStepViewOf(loaded *factory.Factory, step runner.Step) presetStepView {
	var trigger *triggerView
	if step.Trigger != nil {
		trigger = &triggerView{
			Pipeline: step.Trigger.Preset,
			Preset:   step.Trigger.Preset,
			Vars:     maps.Clone(step.Trigger.Vars),
		}
	}
	view := presetStepView{
		Name:              step.Name,
		Run:               strings.TrimRight(step.Run, "\n"),
		Gate:              step.Gate,
		Trigger:           trigger,
		Scripts:           loaded.StepScripts(step),
		TimeoutMillis:     step.TimeoutMillis,
		IdleTimeoutMillis: step.IdleTimeoutMillis,
		If:                step.If,
		ContinueOnError:   step.ContinueOnError,
		Task:              step.Task,
		Prompt:            step.Prompt,
		Hide:              slices.Clone(step.Hide),
		Image:             step.Image,
		Agents:            loaded.StepAgents(step),
	}
	for _, service := range step.Services {
		view.Services = append(view.Services, serviceView{Name: service.Name, Image: service.Image, Port: service.Port})
	}
	for _, branch := range step.Parallel {
		view.Parallel = append(view.Parallel, presetStepViewOf(loaded, branch))
	}
	if step.Loop != nil {
		view.Loop = &loopView{Max: step.Loop.Max, Until: step.Loop.Until, Steps: []presetStepView{}}
		for _, inner := range step.Loop.Steps {
			view.Loop.Steps = append(view.Loop.Steps, presetStepViewOf(loaded, inner))
		}
	}
	return view
}

func presetViews(loaded *factory.Factory) []presetView {
	views := make([]presetView, 0, len(loaded.Presets))
	for name, preset := range loaded.Presets {
		var inputs map[string]factory.Input
		if len(preset.Inputs) > 0 {
			inputs = make(map[string]factory.Input, len(preset.Inputs))
			for inputName, spec := range preset.Inputs {
				copied := factory.Input{Description: spec.Description}
				if spec.Default != nil {
					val := *spec.Default
					copied.Default = &val
				}
				inputs[inputName] = copied
			}
		}
		var onMerge []triggerView
		if len(preset.OnMerge) > 0 {
			onMerge = make([]triggerView, len(preset.OnMerge))
			for i, spec := range preset.OnMerge {
				copied := triggerView{Pipeline: spec.Preset, Preset: spec.Preset}
				if len(spec.Vars) > 0 {
					copied.Vars = maps.Clone(spec.Vars)
				}
				onMerge[i] = copied
			}
		}
		views = append(views, presetView{
			Name:          name,
			Description:   preset.Description,
			Extends:       preset.Extends,
			Harness:       preset.Harness,
			Model:         preset.Model,
			RunsOn:        slices.Clone(preset.RunsOn),
			TimeoutMillis: preset.Timeout.Milliseconds(),
			Inputs:        inputs,
			OnMerge:       onMerge,
			Budget:        preset.Budget,
			Keep:          slices.Clone(preset.Keep),
			Image:         preset.Image,
			Steps:         presetStepViews(loaded, preset),
		})
	}
	sort.Slice(views, func(a, b int) bool { return views[a].Name < views[b].Name })
	return views
}

func (s *Server) listPresets(w http.ResponseWriter, r *http.Request, _ string) {
	st := s.state()
	views := slices.Clone(st.presets)
	definitions := s.pipelineDefinitions(r.Context())
	for i := range views {
		if definition, ok := definitions[views[i].Name]; ok {
			views[i].Definition = &definition
		}
	}
	if views == nil {
		views = []presetView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pipelines": views,
		"presets":   views,
		"default":   st.config.Server.EffectiveDefaultPipeline(),
	})
}
