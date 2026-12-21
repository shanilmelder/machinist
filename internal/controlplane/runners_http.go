package controlplane

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/engine"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/tickets"
)

func (s *Server) poll(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request protocol.PollRequest
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	labels, err := config.NormalizeLabels(request.Labels)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("labels: %w", err))
		return
	}
	images, err := config.NormalizeImagePatterns(request.Images)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("images: %w", err))
		return
	}
	if err := s.store.RecordRunner(r.Context(), tokenName, request.Kind, request.Harnesses, labels, request.Slots, request.Probed, images); err != nil {
		writeRunError(w, err)
		return
	}
	owner, err := s.store.RunnerOwnership(r.Context(), tokenName)
	if err != nil && !errors.Is(err, tickets.ErrNotFound) {
		writeRunError(w, err)
		return
	}
	run, err := s.engine.Assign(r.Context(), tokenName, owner, request.Harnesses, labels, request.Probed, request.Features, images)
	if err != nil {
		writeRunError(w, err)
		return
	}
	if run == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

// runnerStopped marks the runner stopped when it says it is shutting down, so
// it is offline at once rather than when its last contact ages. Its next poll
// or heartbeat starts it again.
func (s *Server) runnerStopped(w http.ResponseWriter, r *http.Request, tokenName string) {
	err := s.store.StopRunner(r.Context(), tokenName)
	if err != nil && !errors.Is(err, tickets.ErrNotFound) {
		writeRunError(w, err)
		return
	}
	if err == nil {
		fmt.Fprintf(s.log, "machinist: runner %q stopped\n", tokenName)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listRunners(w http.ResponseWriter, r *http.Request, _ string) {
	runners, queue, err := s.store.Fleet(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	scope, err := s.teamScope(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	for index := range runners {
		for jobIndex := range runners[index].Jobs {
			job := &runners[index].Jobs[jobIndex]
			if !scope.Allows(job.TeamID) {
				*job = tickets.RunnerJob{StartedAt: job.StartedAt, Hidden: true}
				continue
			}
			job.Agents = s.currentAgents(job.Preset, job.Step, job.Harness, job.Model)
		}
	}
	if queue.Waiting > 0 {
		specs, err := s.store.QueuedSpecs(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if queue.Blocked, err = s.blocked(r.Context(), runners, specs); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runners": runners, "queue": queue})
}

// blocked groups the queued runs that no online runner can take by what they
// wait for: a person's own runner, a shared one, a runner that allows their
// project's image, or the harnesses and host labels they need. specs counts
// the queued runs by preset, ticket-level overrides, project image, owner,
// team and repository.
func (s *Server) blocked(ctx context.Context, runners []tickets.Runner, specs []tickets.QueuedSpec) ([]tickets.HarnessWait, error) {
	online := s.onlineRunners(runners)
	if len(online) == 0 {
		// With no runner online at all, the page already says so.
		return []tickets.HarnessWait{}, nil
	}
	rules, err := s.newClaimRules(ctx)
	if err != nil {
		return nil, err
	}
	logins, err := s.userLogins(ctx)
	if err != nil {
		return nil, err
	}
	names, err := s.personNames(ctx)
	if err != nil {
		return nil, err
	}
	byMissing := map[string]*tickets.HarnessWait{}
	add := func(key string, wait tickets.HarnessWait, count int) {
		if byMissing[key] == nil {
			byMissing[key] = &wait
		}
		byMissing[key].Waiting += count
	}
	for _, spec := range specs {
		allowed, unable, err := rules.allowed(ctx, online, spec.Owner, spec.Team, spec.Repo)
		if err != nil {
			return nil, err
		}
		if len(allowed) == 0 {
			unableNames := make([]string, len(unable))
			for i, id := range unable {
				unableNames[i] = cmp.Or(names[id], id)
			}
			slices.Sort(unableNames)
			key := "|" + strings.Join(unableNames, ",")
			if rules.withRunners[spec.Owner] {
				wait := tickets.HarnessWait{Owner: logins[spec.Owner], OwnerName: names[spec.Owner], NoAccounts: unableNames}
				if wait.Owner == "" && wait.OwnerName == "" {
					wait.Owner = spec.Owner
				}
				add("owner|"+spec.Owner+key, wait, spec.Waiting)
			} else {
				add("shared"+key, tickets.HarnessWait{Shared: true, NoAccounts: unableNames}, spec.Waiting)
			}
			continue
		}
		allowed, missingImages := allowingImages(allowed, jobImages(s.state().factory, spec.Preset, spec.Image))
		if len(missingImages) > 0 {
			add("image|"+strings.Join(missingImages, ","), tickets.HarnessWait{Images: missingImages}, spec.Waiting)
			continue
		}
		missingH, missingL := waitingForFrom(s.state().factory, allowed, spec.Preset, spec.Harness, spec.Model, spec.RunsOn)
		if len(missingH) == 0 && len(missingL) == 0 {
			continue
		}
		add(strings.Join(missingH, ",")+"|"+strings.Join(missingL, ","), tickets.HarnessWait{Harnesses: missingH, Labels: missingL}, spec.Waiting)
	}
	keys := make([]string, 0, len(byMissing))
	for key := range byMissing {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	waits := make([]tickets.HarnessWait, 0, len(keys))
	for _, key := range keys {
		waits = append(waits, *byMissing[key])
	}
	return waits, nil
}

// jobImages is what a job of preset, in a project with projectImage, needs a
// runner to allow.
func jobImages(loaded *factory.Factory, preset, projectImage string) []string {
	if loaded != nil {
		if found, ok := loaded.Preset(preset); ok {
			return found.Images(projectImage)
		}
	}
	if projectImage != "" {
		return []string{projectImage}
	}
	return nil
}

// allowingImages keeps the runners that allow every one of images. When it
// keeps none, missing names the images no runner allows, or, when each is
// allowed by some runner but none allows them all, every image.
func allowingImages(runners []tickets.Runner, images []string) (kept []tickets.Runner, missing []string) {
	if len(images) == 0 {
		return runners, nil
	}
	kept = slices.DeleteFunc(slices.Clone(runners), func(runner tickets.Runner) bool { return !engine.AllowsAll(runner.Images, images) })
	if len(kept) > 0 || len(runners) == 0 {
		return kept, nil
	}
	for _, image := range images {
		if !slices.ContainsFunc(runners, func(runner tickets.Runner) bool { return config.ImageAllowed(runner.Images, image) }) {
			missing = append(missing, image)
		}
	}
	if len(missing) == 0 {
		missing = slices.Clone(images)
	}
	return nil, missing
}

// runnerOnline reports whether a runner made contact recently and has not
// said it stopped since.
func (s *Server) runnerOnline(runner tickets.Runner) bool {
	return runner.StoppedAt == nil && s.now().Sub(runner.LastContact) < runnerWindow
}

// onlineRunners keeps the runners that are online.
func (s *Server) onlineRunners(runners []tickets.Runner) []tickets.Runner {
	var online []tickets.Runner
	for _, runner := range runners {
		if s.runnerOnline(runner) {
			online = append(online, runner)
		}
	}
	return online
}

// waitingForFrom names the harnesses and runs_on labels that keep every online
// runner from taking a job of this preset and ticket-level overrides. Both are
// empty when an online runner can take one, when no runner is online, or when
// the preset is gone, since such a job is claimed only to fail.
func waitingForFrom(loaded *factory.Factory, online []tickets.Runner, presetName, harnessName, model string, ticketRunsOn []string) (missingH, missingL []string) {
	if loaded == nil {
		return nil, nil
	}
	preset, ok := loaded.Preset(presetName)
	if !ok {
		return nil, nil
	}
	needsHarnesses := loaded.Needs(preset.WithOverride(harnessName, model))
	needsLabels := engine.EffectiveRunsOn(preset, ticketRunsOn)
	return missingRequirements(online, needsHarnesses, needsLabels)
}

// missingHarnesses names the harnesses in needs that the closest online runner
// lacks.
func missingHarnesses(online []tickets.Runner, needs []string) []string {
	missingH, _ := missingRequirements(online, needs, nil)
	return missingH
}

// missingRequirements names the harnesses and host labels that the closest
// online runner lacks, the fewest total missing items (preferring runners with
// fewer missing labels on a tie). Both are nil when an online runner satisfies
// every requirement, or when no runner is online. A runner that did not report
// its harnesses, such as a Kubernetes runner, may have any harness, but must
// still advertise every required runs_on label.
func missingRequirements(online []tickets.Runner, needsHarnesses, needsLabels []string) (fewestH, fewestL []string) {
	bestTotal := -1
	for _, runner := range online {
		var missingL []string
		for _, label := range needsLabels {
			if !slices.Contains(runner.Labels, label) {
				missingL = append(missingL, label)
			}
		}
		var missingH []string
		if runner.Probed {
			for _, name := range needsHarnesses {
				if !slices.Contains(runner.Harnesses, name) {
					missingH = append(missingH, name)
				}
			}
		}
		total := len(missingH) + len(missingL)
		if total == 0 {
			return nil, nil
		}
		if bestTotal < 0 || total < bestTotal || (total == bestTotal && len(missingL) < len(fewestL)) {
			bestTotal = total
			fewestH = missingH
			fewestL = missingL
		}
	}
	return fewestH, fewestL
}

// removeRunner forgets a runner that is offline and holds no running job, so
// a machine taken out of service stops counting in the fleet.
func (s *Server) removeRunner(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	err := s.store.RemoveRunner(r.Context(), name, s.now().Add(-runnerWindow))
	switch {
	case errors.Is(err, tickets.ErrNotFound):
		writeError(w, http.StatusNotFound, fmt.Errorf("no runner is named %q", name))
	case errors.Is(err, tickets.ErrRunnerBusy):
		writeError(w, http.StatusConflict, fmt.Errorf("runner %q has running jobs, so it cannot be removed until they end", name))
	case errors.Is(err, tickets.ErrRunnerOnline):
		writeError(w, http.StatusConflict, fmt.Errorf("runner %q is online, so it cannot be removed; stop it first", name))
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
	default:
		fmt.Fprintf(s.log, "machinist: %s removed runner %q\n", tokenName, name)
		s.listRunners(w, r, tokenName)
	}
}

// ownsRun checks that the run was given to this runner, so one runner cannot
// report on, or stop, another's work.
func (s *Server) ownsRun(w http.ResponseWriter, r *http.Request, tokenName string) bool {
	run, err := s.store.Run(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRunError(w, err)
		return false
	}
	if run.Runner != tokenName {
		writeError(w, http.StatusForbidden, fmt.Errorf("run %s belongs to another runner", run.ID))
		return false
	}
	return true
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request, tokenName string) {
	if !s.ownsRun(w, r, tokenName) {
		return
	}
	if err := s.store.TouchRunner(r.Context(), tokenName); err != nil {
		writeRunError(w, err)
		return
	}
	signal, err := s.engine.Heartbeat(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRunError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.HeartbeatResponse{Cancel: signal.Cancel, Pause: signal.Pause})
}

// runToken gives a runner a new GitHub token for one of its own active runs.
func (s *Server) runToken(w http.ResponseWriter, r *http.Request, tokenName string) {
	if !s.ownsRun(w, r, tokenName) {
		return
	}
	token, err := s.engine.RunToken(r.Context(), r.PathValue("id"))
	if errors.Is(err, engine.ErrNoGitHubApp) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeRunError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.GitHubToken{Token: token})
}

func (s *Server) ingestEvents(w http.ResponseWriter, r *http.Request, tokenName string) {
	if !s.ownsRun(w, r, tokenName) {
		return
	}
	var batch protocol.RunEventBatch
	if !decodeJSON(w, r, protocol.MaxRunEventBatchBytes, &batch) {
		return
	}
	cursor, err := s.store.IngestRunEvents(r.Context(), r.PathValue("id"), batch.Events)
	if err != nil {
		if errors.Is(err, tickets.ErrRunNotActive) || errors.Is(err, tickets.ErrNotFound) {
			writeRunError(w, err)
			return
		}
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.RunEventPage{Cursor: cursor})
}

func (s *Server) complete(w http.ResponseWriter, r *http.Request, tokenName string) {
	if !s.ownsRun(w, r, tokenName) {
		return
	}
	var completion protocol.Completion
	// A completion can carry a saved patch and failure checkpoint, base64 in JSON.
	if !decodeJSON(w, r, maxRequestBytes+3*protocol.MaxPatchBytes, &completion) {
		return
	}
	if err := s.engine.Complete(r.Context(), r.PathValue("id"), completion); err != nil {
		// The runner retries a failed completion until it succeeds, so the job
		// shows as running meanwhile. Say why here, where someone can fix it.
		if status := runErrorStatus(err); status >= http.StatusInternalServerError {
			fmt.Fprintf(s.log, "machinist: run %s finished, but recording it failed and the runner will retry: %v\n", r.PathValue("id"), err)
		}
		writeRunError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// currentAgents names the agents a running job's current step runs.
func (s *Server) currentAgents(presetName, step, harnessName, model string) []protocol.Agent {
	loaded := s.state().factory
	if loaded == nil {
		return nil
	}
	preset, ok := loaded.Preset(presetName)
	if !ok {
		return nil
	}
	preset = preset.WithOverride(harnessName, model)
	if candidate, ok := runner.FindStep(preset.Steps, step); ok {
		return loaded.StepAgents(preset.EffectiveStep(candidate))
	}
	return nil
}

func writeRunError(w http.ResponseWriter, err error) {
	writeError(w, runErrorStatus(err), err)
}

func runErrorStatus(err error) int {
	switch {
	case errors.Is(err, tickets.ErrRunNotActive):
		return http.StatusConflict
	case errors.Is(err, tickets.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, engine.ErrInvalidCompletion):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}
