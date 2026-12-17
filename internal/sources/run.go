package sources

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

const (
	maxTitleRunes = 80
	// repoVar is the built-in repository variable required on every run request.
	repoVar = "repo"
)

// ResolvePipelineAlias resolves a primary pipeline name against its legacy
// preset alias, returning an error if both are non-empty and disagree.
func ResolvePipelineAlias(pipeline, preset string) (string, error) {
	p := strings.TrimSpace(pipeline)
	leg := strings.TrimSpace(preset)
	if p != "" && leg != "" && p != leg {
		return "", fmt.Errorf("conflicting pipeline %q and preset %q; specify only pipeline", p, leg)
	}
	if p != "" {
		return p, nil
	}
	return leg, nil
}

// RunRequest starts a job. Any system can send one: a tracker, a schedule or curl.
type RunRequest struct {
	Key string `json:"key"`
	// Project is the project the job belongs to. Without it, the project is
	// the one that works on vars.repo.
	Project    string            `json:"project,omitempty"`
	Pipeline   string            `json:"pipeline,omitempty"`
	Preset     string            `json:"preset,omitempty"`
	BaseBranch string            `json:"base_branch,omitempty"`
	Vars       map[string]string `json:"vars"`
	Prompt     string            `json:"prompt"`
	Harness    string            `json:"harness,omitempty"`
	Model      string            `json:"model,omitempty"`
	RunsOn     []string          `json:"runs_on,omitempty"`
	// Kind is feature (the default) or bug. It names the job's branch:
	// feature/<title>-<id> or bug-fix/<title>-<id>.
	Kind string `json:"kind,omitempty"`
	// Origin is where the request came from: tickets.OriginWeb for the web
	// app, and tickets.OriginAPI otherwise. The caller sets it, not the body.
	Origin string `json:"-"`
	// OwnerUserID is the person the job belongs to, whose runner runs it. The
	// caller sets it from who is signed in, not the body.
	OwnerUserID string `json:"-"`
	// Team names the team the job is for, by ID, name or label, when teams
	// are on. TeamID is the team the caller checked it to be.
	Team   string `json:"team,omitempty"`
	TeamID string `json:"-"`
}

// Run returns the job for a request. A repeated key returns the first job, so
// a caller can retry safely. The bool reports whether this call created it.
func (i *Intake) Run(ctx context.Context, request RunRequest, by string) (tickets.Ticket, bool, error) {
	if request.Key == "" || len(request.Key) > maxRequestIDBytes {
		return tickets.Ticket{}, false, invalid("key is required and at most %d bytes", maxRequestIDBytes)
	}
	if err := protocol.ValidateBaseBranch(request.BaseBranch); err != nil {
		return tickets.Ticket{}, false, invalid("%v", err)
	}
	pipeline, err := ResolvePipelineAlias(request.Pipeline, request.Preset)
	if err != nil {
		return tickets.Ticket{}, false, invalid("%v", err)
	}
	harnessName := strings.TrimSpace(request.Harness)
	if err := factory.ValidateHarnessOverride(harnessName); err != nil {
		return tickets.Ticket{}, false, invalid("%v", err)
	}
	model := strings.TrimSpace(request.Model)
	runsOn, err := config.NormalizeLabels(request.RunsOn)
	if err != nil {
		return tickets.Ticket{}, false, invalid("runs_on: %v", err)
	}
	kind, err := tickets.NormalizeKind(request.Kind)
	if err != nil {
		return tickets.Ticket{}, false, invalid("%v", err)
	}
	origin := request.Origin
	if origin == "" {
		origin = tickets.OriginAPI
	}
	return i.start(ctx, start{
		kind:       kind,
		source:     "run",
		origin:     origin,
		key:        "run:" + request.Key,
		preset:     pipeline,
		project:    request.Project,
		repo:       request.Vars[repoVar],
		baseBranch: request.BaseBranch,
		vars:       request.Vars,
		prompt:     request.Prompt,
		harness:    harnessName,
		model:      model,
		runsOn:     runsOn,
		by:         by,
		owner:      request.OwnerUserID,
		team:       request.TeamID,
	})
}

// TriggerRequest starts a linked child job from a parent job's trigger step or
// on_merge rule. Key makes it idempotent across retries.
type TriggerRequest struct {
	Key            string
	Preset         string
	Repo           string
	Prompt         string
	Vars           map[string]string
	ParentTicketID string
	MergeSHA       string
	SourceURL      string
	By             string
}

// Trigger creates a linked child job idempotently with Source "trigger" and
// Origin tickets.OriginTrigger. The bool reports whether this call created it.
func (i *Intake) Trigger(ctx context.Context, request TriggerRequest) (tickets.Ticket, bool, error) {
	if request.Key == "" {
		return tickets.Ticket{}, false, invalid("key is required")
	}
	if request.Preset == "" {
		return tickets.Ticket{}, false, invalid("pipeline is required")
	}
	by := strings.TrimSpace(request.By)
	if by == "" {
		by = tickets.OriginTrigger
	}
	// A child job belongs to whoever, and whichever team, its parent job
	// belongs to.
	owner, team := "", ""
	if request.ParentTicketID != "" {
		parent, err := i.Store.Ticket(ctx, request.ParentTicketID)
		if err != nil && !errors.Is(err, tickets.ErrNotFound) {
			return tickets.Ticket{}, false, err
		}
		owner, team = parent.OwnerUserID, parent.TeamID
	}
	return i.start(ctx, start{
		source:         tickets.OriginTrigger,
		origin:         tickets.OriginTrigger,
		link:           request.SourceURL,
		key:            request.Key,
		preset:         request.Preset,
		repo:           request.Repo,
		prompt:         request.Prompt,
		vars:           request.Vars,
		parentTicketID: request.ParentTicketID,
		mergeSHA:       request.MergeSHA,
		by:             by,
		owner:          owner,
		team:           team,
	})
}

// start is a job from any source that names its preset, repository and prompt.
// origin is where it came from, such as web or linear, and link is the URL
// of the original issue or message, if there is one.
type start struct {
	source, origin, link, key, preset, project, repo, baseBranch, prompt, harness, model, by string
	// owner is the user whose runner runs the job; empty for no one.
	owner string
	// team is the team the job belongs to; empty for none.
	team string
	// kind is feature or bug; empty is a feature.
	kind string
	// issueRef is the tracker's ID for the issue the job came from, if any.
	issueRef                 string
	parentTicketID, mergeSHA string
	vars                     map[string]string
	runsOn                   []string
	// preResolved skips re-looking up the preset and resolving its vars when
	// the caller (such as Poller) has already validated against Intake.
	preResolved  bool
	resolvedVars map[string]string
}

func (i *Intake) start(ctx context.Context, job start) (tickets.Ticket, bool, error) {
	if existing, err := i.Store.TicketBySourceKey(ctx, job.key); err == nil {
		return existing, false, nil
	} else if !errors.Is(err, tickets.ErrNotFound) {
		return tickets.Ticket{}, false, err
	}
	var preset factory.Preset
	if !job.preResolved {
		// A one-off job names no preset and gets the default one.
		defaultPreset, presets := i.presetConfig()
		if job.preset == "" {
			job.preset = defaultPreset
		}
		if presets == nil {
			return tickets.Ticket{}, false, invalid("pipeline %q does not exist", job.preset)
		}
		var ok bool
		preset, ok = presets(job.preset)
		if !ok {
			return tickets.Ticket{}, false, invalid("pipeline %q does not exist", job.preset)
		}
	}
	project, repository, err := i.project(ctx, job.project, job.repo)
	if err != nil {
		return tickets.Ticket{}, false, err
	}
	resolvedVars := job.resolvedVars
	if !job.preResolved {
		var inputVars map[string]string
		for name, value := range job.vars {
			if name == repoVar {
				continue
			}
			if inputVars == nil {
				inputVars = make(map[string]string, len(job.vars))
			}
			inputVars[name] = value
		}
		resolvedVars, err = preset.ResolveVars(inputVars)
		if err != nil {
			return tickets.Ticket{}, false, invalid("%v", err)
		}
	}
	prompt := strings.TrimSpace(job.prompt)
	if prompt == "" {
		return tickets.Ticket{}, false, invalid("prompt is required")
	}
	return i.Store.CreateTicket(ctx, tickets.NewTicket{
		ProjectID:      project.ID,
		Source:         job.source,
		Origin:         job.origin,
		SourceURL:      job.link,
		Repo:           repository,
		BaseBranch:     job.baseBranch,
		Title:          title(prompt),
		Body:           prompt,
		Agent:          job.preset,
		Harness:        job.harness,
		Model:          job.model,
		RunsOn:         job.runsOn,
		Vars:           resolvedVars,
		ParentTicketID: job.parentTicketID,
		MergeSHA:       job.mergeSHA,
		Kind:           job.kind,
		IssueRef:       job.issueRef,
		CreatedBy:      job.by,
		OwnerUserID:    job.owner,
		TeamID:         job.team,
		SourceKey:      job.key,
	})
}

// title is the prompt's first line, cut to a length a list can show.
func title(prompt string) string {
	line, _, _ := strings.Cut(prompt, "\n")
	line = strings.TrimSpace(line)
	if utf8.RuneCountInString(line) <= maxTitleRunes {
		return line
	}
	runes := []rune(line)
	return strings.TrimSpace(string(runes[:maxTitleRunes-1])) + "…"
}
