package sources

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/owainlewis/machinist/internal/tickets"
)

// issueReader is a tracker that can read one issue of a repository, so
// Machinist can start the issues an approved plan filed there.
type issueReader interface {
	ReadIssue(ctx context.Context, repo string, number int) (Assignment, bool, error)
}

// plans starts the issues approved plans filed, each once the issues it is
// blocked by have closed, and notes those that closed. A person approved the
// plan at its gate, so these jobs need no label from an allowed user; Start
// still labels each issue, so the issue shows Machinist has it. A closed
// issue counts as done, whoever closed it.
func (p *Poller) plans(ctx context.Context) error {
	reader, ok := p.Tracker.(issueReader)
	if !ok {
		return nil
	}
	issues, err := p.Store.OpenPlannedIssues(ctx)
	if err != nil {
		return err
	}
	// state holds what each issue is now, so an issue that closes in this
	// poll releases the ones waiting on it in the same poll.
	state := map[string]string{}
	key := func(repo string, number int) string { return fmt.Sprintf("%s#%d", repo, number) }
	for _, issue := range issues {
		state[key(issue.Repo, issue.Number)] = issue.State
	}
	var failures []error
	// Each tracker follows the plans of the repositories it serves: GitHub
	// Issues reads none of Azure Boards' work items, nor Azure Boards any
	// GitHub issue.
	issues = slices.DeleteFunc(issues, func(issue tickets.PlannedIssue) bool {
		_, reason := p.Rules.Route(Assignment{Repo: issue.Repo})
		return reason != ""
	})
	for _, issue := range issues {
		if issue.State != tickets.PlannedStarted {
			continue
		}
		closed, err := p.plannedIssueClosed(ctx, reader, issue)
		if err != nil {
			failures = append(failures, fmt.Errorf("issue %s: %w", key(issue.Repo, issue.Number), err))
			continue
		}
		if closed {
			if err := p.Store.SetPlannedIssue(ctx, issue.Repo, issue.Number, tickets.PlannedDone, issue.TicketID); err != nil {
				return err
			}
			state[key(issue.Repo, issue.Number)] = tickets.PlannedDone
		}
	}
	for _, issue := range issues {
		if issue.State != tickets.PlannedWaiting {
			continue
		}
		blocked, err := p.plannedBlocked(ctx, reader, issue, func(number int) (string, bool) {
			now, known := state[key(issue.Repo, number)]
			return now, known
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("issue %s: %w", key(issue.Repo, issue.Number), err))
			continue
		}
		if blocked {
			continue
		}
		outcome, err := p.startPlanned(ctx, reader, issue)
		if err != nil {
			failures = append(failures, fmt.Errorf("issue %s: %w", key(issue.Repo, issue.Number), err))
			continue
		}
		if outcome == plannedCapped {
			// Only this issue's team is at its cap; other teams' issues
			// still start.
			continue
		}
		if outcome == plannedClosed {
			state[key(issue.Repo, issue.Number)] = tickets.PlannedDone
		}
	}
	return errors.Join(failures...)
}

// plannedBlocked says whether any issue that issue waits on is still open.
// open answers for the issues still open at the start of the poll; any other
// is read from the store, and one no plan filed, such as an issue that was
// there before the plan, from the tracker.
func (p *Poller) plannedBlocked(ctx context.Context, reader issueReader, issue tickets.PlannedIssue, open func(int) (string, bool)) (bool, error) {
	for _, blocker := range issue.BlockedBy {
		if now, known := open(blocker); known {
			if now != tickets.PlannedDone {
				return true, nil
			}
			continue
		}
		done, err := p.issueDone(ctx, reader, issue.Repo, blocker)
		if err != nil || !done {
			return true, err
		}
	}
	return false, nil
}

// issueDone says whether an issue of repo is done: closed, or, for one a
// plan filed, noted done when it closed. Whoever closed it, a closed issue
// counts as done.
func (p *Poller) issueDone(ctx context.Context, reader issueReader, repo string, number int) (bool, error) {
	state, planned, err := p.Store.PlannedIssueState(ctx, repo, number)
	if err != nil {
		return false, err
	}
	if planned {
		return state == tickets.PlannedDone, nil
	}
	_, open, err := reader.ReadIssue(ctx, repo, number)
	if err != nil {
		return false, err
	}
	return !open, nil
}

// plannedIssueClosed says whether a started issue is closed. An issue whose
// job merged its pull request was closed by Machinist, and one whose job is
// still going is open; any other is read.
func (p *Poller) plannedIssueClosed(ctx context.Context, reader issueReader, issue tickets.PlannedIssue) (bool, error) {
	if issue.TicketID != "" {
		ticket, err := p.Store.Ticket(ctx, issue.TicketID)
		if err != nil && !errors.Is(err, tickets.ErrNotFound) {
			return false, err
		}
		if err == nil {
			if ticket.PRState == tickets.PRMerged {
				return true, nil
			}
			if ticket.State == tickets.StateWorking || ticket.State == tickets.StateWaiting || ticket.State == tickets.StatePaused {
				return false, nil
			}
		}
	}
	_, open, err := reader.ReadIssue(ctx, issue.Repo, issue.Number)
	return !open, err
}

// plannedOutcome is what starting a planned issue came to.
type plannedOutcome int

const (
	// plannedStarted: its job started, or it already had one.
	plannedStarted plannedOutcome = iota
	// plannedWaits: its pipeline cannot run yet, so it waits for a later poll.
	plannedWaits
	// plannedClosed: the issue is closed, so it no longer waits.
	plannedClosed
	// plannedCapped: the hourly cap of the issue's team is reached.
	plannedCapped
)

// startPlanned starts an issue's job, on the pipeline its labels name or the
// source's default, for the person whose plan filed it.
func (p *Poller) startPlanned(ctx context.Context, reader issueReader, issue tickets.PlannedIssue) (plannedOutcome, error) {
	name := p.Tracker.Name()
	assignment, open, err := reader.ReadIssue(ctx, issue.Repo, issue.Number)
	if err != nil {
		return plannedWaits, err
	}
	if !open {
		fmt.Fprintf(p.log(), "machinist: %s issue %s#%d of plan %s is closed; not starting it\n", name, issue.Repo, issue.Number, issue.PlanTicket)
		return plannedClosed, p.Store.SetPlannedIssue(ctx, issue.Repo, issue.Number, tickets.PlannedDone, "")
	}
	// An issue someone handed to Machinist already has its job.
	if existing, err := p.Store.TicketBySourceKey(ctx, assignment.Key); err == nil {
		return plannedStarted, p.Store.SetPlannedIssue(ctx, issue.Repo, issue.Number, tickets.PlannedStarted, existing.ID)
	} else if !errors.Is(err, tickets.ErrNotFound) {
		return plannedWaits, err
	}
	plan, err := p.Store.Ticket(ctx, issue.PlanTicket)
	if err != nil && !errors.Is(err, tickets.ErrNotFound) {
		return plannedWaits, err
	}
	// The issue is the plan's team's, unless someone gave it another team's
	// label since.
	if on, err := p.Store.TeamsEnabled(ctx); err != nil {
		return plannedWaits, err
	} else if on {
		teams, err := p.Store.Teams(ctx)
		if err != nil {
			return plannedWaits, err
		}
		if reason := plannedTeamReason(teams, plannedTeam(issue, plan), plan, assignment.Labels); reason != "" {
			fmt.Fprintf(p.log(), "machinist: %s issue %s waits: %s\n", name, assignment.Identifier, reason)
			return plannedWaits, nil
		}
	}
	repository, _ := p.Rules.Route(assignment)
	preset, _, reason := p.Rules.Pipeline(assignment)
	var vars map[string]string
	if reason == "" {
		preset, vars, reason = p.validatePipeline(preset)
	}
	if reason != "" {
		// Fixing the label or the pipeline starts it.
		fmt.Fprintf(p.log(), "machinist: %s issue %s waits: %s\n", name, assignment.Identifier, reason)
		return plannedWaits, nil
	}
	team := plannedTeam(issue, plan)
	if ok, why := p.allow(ctx, team); !ok {
		fmt.Fprintf(p.log(), "machinist: %s issue %s waits: %s\n", name, assignment.Identifier, why)
		return plannedCapped, nil
	}
	ticket, created, err := p.Intake.start(ctx, start{
		source:         name,
		origin:         name,
		by:             name,
		key:            assignment.Key,
		link:           assignment.URL,
		preset:         preset,
		repo:           repository,
		prompt:         trackerPrompt(assignment),
		kind:           tickets.KindFromLabels(assignment.Labels),
		issueRef:       assignment.Ref,
		parentTicketID: issue.PlanTicket,
		preResolved:    true,
		resolvedVars:   vars,
		owner:          plannedOwner(issue, plan),
		team:           team,
	})
	if err != nil {
		p.unallow(team)
		if errors.Is(err, ErrInvalidRequest) {
			fmt.Fprintf(p.log(), "machinist: %s issue %s waits: %v\n", name, assignment.Identifier, err)
			return plannedWaits, nil
		}
		return plannedWaits, err
	}
	fmt.Fprintf(p.log(), "machinist: %s issue %s of plan %s started job %s\n", name, assignment.Identifier, issue.PlanTicket, ticket.ID)
	if err := p.Store.SetPlannedIssue(ctx, issue.Repo, issue.Number, tickets.PlannedStarted, ticket.ID); err != nil {
		return plannedStarted, err
	}
	if created {
		p.reportStarted(ctx, ticket.ID, ticket.OwnerUserID, assignment.Key)
	}
	return plannedStarted, nil
}

// plannedTeam is the team an issue a plan filed starts for: its task's, or
// else the plan's.
func plannedTeam(issue tickets.PlannedIssue, plan tickets.Ticket) string {
	if issue.TeamID != "" {
		return issue.TeamID
	}
	return plan.TeamID
}

// plannedOwner owns the job of an issue a plan filed: the person of its
// team who approved the plan, or else the plan's owner, who started it.
func plannedOwner(issue tickets.PlannedIssue, plan tickets.Ticket) string {
	if issue.OwnerUserID != "" {
		return issue.OwnerUserID
	}
	return plan.OwnerUserID
}

// reportStarted moves a planned issue to In Progress as its job starts. This
// poll has already told the tracker about its jobs, so without it the issue
// would show nothing until the next poll. A tracker that does not answer is
// left to that poll, which tries again: the job has started either way.
func (p *Poller) reportStarted(ctx context.Context, ticketID, owner, sourceKey string) {
	name := p.Tracker.Name()
	issue, ok := strings.CutPrefix(sourceKey, name+":")
	if !ok {
		return
	}
	if err := p.Tracker.Start(ctx, issue, owner); err != nil {
		fmt.Fprintf(p.log(), "machinist: %s: %s: move to In Progress: %v; the next poll tries again\n", name, sourceKey, err)
		return
	}
	if err := p.Store.MarkReported(ctx, ticketID, tickets.ReportStarted); err != nil {
		fmt.Fprintf(p.log(), "machinist: %s: %s: note the move to In Progress: %v\n", name, sourceKey, err)
	}
}
