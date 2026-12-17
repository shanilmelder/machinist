package sources

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/tickets"
)

// ErrLongLabelHistory means an issue's label history is longer than
// Machinist reads, so who put its labels on it cannot be told for sure.
var ErrLongLabelHistory = errors.New("the issue's label history is too long to read")

// LabelEvent is a label put on, or taken off, an issue, and who did it, as
// the tracker names them.
type LabelEvent struct {
	Label string
	Added bool
	Actor string
	At    time.Time
}

// labelHistory is a tracker that can tell who put each label on an issue and
// took it off, so a team's label counts only when the team put it there.
type labelHistory interface {
	LabelHistory(ctx context.Context, issue string) ([]LabelEvent, error)
}

// teamCursor prefixes the cursor that records when Machinist last told an
// issue why its team keeps it from starting.
const teamCursor = "#team:"

// teamOf is the team an assignment's job belongs to when teams are on, or
// the reason no job may start for it. With teams off, it is no team and no
// reason.
//
// A job belongs to the one team whose label the issue carries. The person
// who handed the issue to Machinist must be in that team, or an admin. And
// every time a team's label was put on or taken off the issue, it was by a
// member of that team or an admin, so nobody moves another team's work into
// their own. An issue an approved plan filed belongs to the plan's team.
func (p *Poller) teamOf(ctx context.Context, assignment Assignment) (string, string, error) {
	on, err := p.Store.TeamsEnabled(ctx)
	if err != nil || !on {
		return "", "", err
	}
	teams, err := p.Store.Teams(ctx)
	if err != nil {
		return "", "", err
	}
	if plan, found, err := p.planOf(ctx, assignment); err != nil || found {
		if err != nil {
			return "", "", err
		}
		teamID, err := p.plannedTeamID(ctx, assignment, plan)
		if err != nil {
			return "", "", err
		}
		if reason := plannedTeamReason(teams, teamID, plan, assignment.Labels); reason != "" {
			return "", reason, nil
		}
		if team, found := findTeamByID(teams, teamID); found {
			if actor, known := p.user(ctx, assignment.Actor); !known || !inTeam(actor, team) {
				return "", fmt.Sprintf("%s, who handed it to Machinist, is not in team %s, whose task it is", assignment.Actor, team.Name), nil
			}
		}
		return teamID, "", nil
	}
	team, found, err := tickets.TeamOfLabels(teams, assignment.Labels)
	if err != nil {
		return "", err.Error(), nil
	}
	if !found {
		return "", "it carries no team's label, such as " + teamLabels(teams), nil
	}
	actor, known := p.user(ctx, assignment.Actor)
	if !known {
		return "", fmt.Sprintf("%s, who handed it to Machinist, has no Machinist account linked to this tracker", assignment.Actor), nil
	}
	if !inTeam(actor, team) {
		return "", fmt.Sprintf("%s, who handed it to Machinist, is not in team %s", assignment.Actor, team.Name), nil
	}
	reason, err := p.checkLabelHistory(ctx, assignment, teams)
	if err != nil || reason != "" {
		return "", reason, err
	}
	return team.ID, "", nil
}

// checkLabelHistory is why an issue's team labels cannot be trusted, or
// empty when each was put on and taken off by a member of its team or an
// admin.
func (p *Poller) checkLabelHistory(ctx context.Context, assignment Assignment, teams []tickets.Team) (string, error) {
	tracker, ok := p.Tracker.(labelHistory)
	if !ok {
		return "", nil
	}
	events, err := tracker.LabelHistory(ctx, assignment.Issue)
	if errors.Is(err, ErrLongLabelHistory) {
		return "its label history is too long to check who set its team", nil
	}
	if err != nil {
		return "", err
	}
	for _, event := range events {
		team, found, _ := tickets.TeamOfLabels(teams, []string{event.Label})
		if !found {
			continue
		}
		if actor, known := p.user(ctx, event.Actor); known && inTeam(actor, team) {
			continue
		}
		verb := "took off"
		if event.Added {
			verb = "put on"
		}
		who := event.Actor
		if who == "" {
			who = "someone Machinist cannot name"
		}
		return fmt.Sprintf("%s %s the label %s but is not in team %s", who, verb, team.Label, team.Name), nil
	}
	return "", nil
}

// planOf is the job whose approved plan filed an assignment's issue.
func (p *Poller) planOf(ctx context.Context, assignment Assignment) (tickets.Ticket, bool, error) {
	number, err := strconv.Atoi(assignment.Ref)
	if err != nil || assignment.Repo == "" {
		return tickets.Ticket{}, false, nil
	}
	id, found, err := p.Store.PlannedIssuePlan(ctx, assignment.Repo, number)
	if err != nil || !found {
		return tickets.Ticket{}, false, err
	}
	plan, err := p.Store.Ticket(ctx, id)
	if errors.Is(err, tickets.ErrNotFound) {
		return tickets.Ticket{}, false, nil
	}
	return plan, err == nil, err
}

// plannedTeamID is the team of an issue a plan filed: the one its task is
// for, or else the plan's.
func (p *Poller) plannedTeamID(ctx context.Context, assignment Assignment, plan tickets.Ticket) (string, error) {
	number, err := strconv.Atoi(assignment.Ref)
	if err != nil {
		return plan.TeamID, nil
	}
	team, err := p.Store.PlannedIssueTeam(ctx, assignment.Repo, number)
	if err != nil || team == "" {
		return plan.TeamID, err
	}
	return team, nil
}

// plannedTeamReason is why an issue a plan filed may not start for teamID,
// the team its task is for: it carries another team's label, or several.
// Machinist put that team's label on it, so only a change to another team's
// keeps it.
func plannedTeamReason(teams []tickets.Team, teamID string, plan tickets.Ticket, labels []string) string {
	if teamID == "" {
		// A plan from before teams, or an admin's for no team: its issues
		// belong to no team either.
		return ""
	}
	team, found, err := tickets.TeamOfLabels(teams, labels)
	if err != nil {
		return err.Error()
	}
	if found && team.ID != teamID {
		return fmt.Sprintf("it carries team %s's label, %s, but its task in the plan of job %s is another team's", team.Name, team.Label, plan.ID)
	}
	return ""
}

func findTeamByID(teams []tickets.Team, id string) (tickets.Team, bool) {
	for _, team := range teams {
		if team.ID == id {
			return team, true
		}
	}
	return tickets.Team{}, false
}

func inTeam(user tickets.User, team tickets.Team) bool {
	return user.Role == tickets.UserRoleAdmin || team.HasMember(user.ID)
}

func teamLabels(teams []tickets.Team) string {
	labels := make([]string, len(teams))
	for i, team := range teams {
		labels[i] = team.Label
	}
	if len(labels) == 0 {
		return "a team's label (no team has been made yet)"
	}
	return strings.Join(labels, " or ")
}

// teamRefused comments on an issue that its team keeps from starting, once
// each time it is handed to Machinist. Like unrouted, it tells only an
// allowed person, so nobody else learns how Machinist is set up.
func (p *Poller) teamRefused(ctx context.Context, assignment Assignment, reason string) error {
	if !p.Rules.isAllowed(assignment.Actor) {
		return nil
	}
	name := p.Tracker.Name()
	told, found, err := p.Store.Cursor(ctx, name, teamCursor+assignment.Issue)
	if err != nil {
		return err
	}
	if found && !assignment.GivenAt.After(told) {
		return nil
	}
	comment := "Machinist cannot start a job for this issue: " + reason + ".\n\n" +
		"With teams on, an issue needs one team's label, put on by a member of that team, and a member of that team to hand it to Machinist. Fix that, then hand the issue to Machinist again."
	if err := p.Tracker.Comment(ctx, assignment.Issue, comment); err != nil {
		fmt.Fprintf(p.log(), "machinist: %s issue %s: comment failed: %v\n", name, assignment.Identifier, err)
		return nil
	}
	return p.Store.SetCursor(ctx, name, teamCursor+assignment.Issue, assignment.GivenAt)
}
