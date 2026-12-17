package tickets

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/owainlewis/machinist/internal/protocol"
)

// The states of an issue a plan filed: it waits for the issues it is blocked
// by to close, its job has started, it is closed, or its plan was not
// approved by a person and it is never started.
const (
	PlannedWaiting = "waiting"
	PlannedStarted = "started"
	PlannedDone    = "done"
)

// PlannedIssue is a GitHub issue that an approved plan filed, which Machinist
// starts once the issues it is blocked by are closed.
type PlannedIssue struct {
	Repo   string
	Number int
	// PlanTicket is the job whose plan filed the issue. Its owner owns the
	// issue's job too.
	PlanTicket string
	BlockedBy  []int
	State      string
	// TicketID is the issue's job, once it has started.
	TicketID string
	// TeamID is the team the issue's task is for, which its job is, or
	// empty: then the plan's team's.
	TeamID string
	// OwnerUserID owns the issue's job: the person of its team who
	// approved the plan, or empty: then the plan's owner.
	OwnerUserID string
}

// recordFiledIssues keeps the issues a run's step filed, when a person
// approved the job's plan at a gate and the step ran no agent: an agent reads
// text anyone may have written, so its outputs never start jobs. An issue an
// earlier plan filed keeps that plan.
func recordFiledIssues(ctx context.Context, tx querier, ticket Ticket, stages []protocol.StageResult, now string) error {
	if ticket.Gate == nil || ticket.Gate.Decision != GateDecisionApproved {
		return nil
	}
	for _, stage := range stages {
		value, ok := protocol.JoinFiledIssues(stage.Outputs)
		if !ok || stage.State != RunSucceeded || len(stage.Agents) > 0 {
			continue
		}
		issues, err := protocol.ParseFiledIssues(value)
		if err != nil {
			// A step's output is not the store's to refuse; a bad list
			// starts nothing.
			continue
		}
		labels := protocol.ParseFiledIssueTeams(stage.Outputs)
		for _, issue := range issues {
			teamID, owner, err := plannedTeam(ctx, tx, ticket, labels[issue.Number])
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO planned_issues(repo,number,plan_ticket,blocked_by,state,ticket_id,team_id,owner_user_id,created_at,updated_at) VALUES(?,?,?,?,?,'',?,?,?,?) ON CONFLICT DO NOTHING`,
				ticket.Repo, issue.Number, ticket.ID, joinNumbers(issue.BlockedBy), PlannedWaiting, teamID, owner, now, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// plannedTeam is the team an issue the plan filed with label is for, and who
// owns its job: the plan's team and owner when label is no team's, or names
// a team whose approval of the plan was not asked.
func plannedTeam(ctx context.Context, q querier, plan Ticket, label string) (string, string, error) {
	if label == "" {
		return "", "", nil
	}
	ids, err := teamIDsOfLabels(ctx, q, []string{label})
	if err != nil || len(ids) == 0 {
		return "", "", err
	}
	if ids[0] != plan.TeamID && !slices.Contains(plan.PlanTeamIDs, ids[0]) {
		return "", "", nil
	}
	owner, err := plannedOwner(ctx, q, plan, ids[0])
	return ids[0], owner, err
}

// OpenPlannedIssues lists the issues plans filed that have not closed: those
// waiting and those started, oldest plan first, in the order each plan filed
// them.
func (s *Store) OpenPlannedIssues(ctx context.Context) ([]PlannedIssue, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT repo,number,plan_ticket,blocked_by,state,ticket_id,team_id,owner_user_id FROM planned_issues WHERE state IN (?,?) ORDER BY created_at, plan_ticket, number`,
		PlannedWaiting, PlannedStarted)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var issues []PlannedIssue
	for rows.Next() {
		var issue PlannedIssue
		var blockedBy string
		if err := rows.Scan(&issue.Repo, &issue.Number, &issue.PlanTicket, &blockedBy, &issue.State, &issue.TicketID, &issue.TeamID, &issue.OwnerUserID); err != nil {
			return nil, err
		}
		issue.BlockedBy = splitNumbers(blockedBy)
		issues = append(issues, issue)
	}
	return issues, rows.Err()
}

// PlannedIssueState reads the state of an issue a plan filed, so a caller can
// tell what blocks it. found is false for an issue no plan filed.
func (s *Store) PlannedIssueState(ctx context.Context, repo string, number int) (string, bool, error) {
	var state string
	err := s.q().QueryRowContext(ctx, `SELECT state FROM planned_issues WHERE LOWER(repo)=LOWER(?) AND number=?`, repo, number).Scan(&state)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return state, err == nil, err
}

// PlannedIssueTeam reads the team the task of an issue a plan filed is
// for, or empty when it is the plan's team's or no plan filed it.
func (s *Store) PlannedIssueTeam(ctx context.Context, repo string, number int) (string, error) {
	var team string
	err := s.q().QueryRowContext(ctx, `SELECT team_id FROM planned_issues WHERE LOWER(repo)=LOWER(?) AND number=?`, repo, number).Scan(&team)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return team, err
}

// PlannedIssuePlan is the job whose plan filed an issue. found is false for
// an issue no plan filed.
func (s *Store) PlannedIssuePlan(ctx context.Context, repo string, number int) (string, bool, error) {
	var plan string
	err := s.q().QueryRowContext(ctx, `SELECT plan_ticket FROM planned_issues WHERE LOWER(repo)=LOWER(?) AND number=?`, repo, number).Scan(&plan)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return plan, err == nil, err
}

// SetPlannedIssue moves an issue a plan filed to state, with the job it
// started, if any.
func (s *Store) SetPlannedIssue(ctx context.Context, repo string, number int, state, ticketID string) error {
	_, err := s.q().ExecContext(ctx, `UPDATE planned_issues SET state=?,ticket_id=?,updated_at=? WHERE LOWER(repo)=LOWER(?) AND number=?`,
		state, ticketID, stamp(s.now()), repo, number)
	return err
}

func joinNumbers(numbers []int) string {
	parts := make([]string, len(numbers))
	for i, number := range numbers {
		parts[i] = strconv.Itoa(number)
	}
	return strings.Join(parts, ",")
}

func splitNumbers(text string) []int {
	var numbers []int
	for _, part := range strings.Split(text, ",") {
		if number, err := strconv.Atoi(strings.TrimSpace(part)); err == nil {
			numbers = append(numbers, number)
		}
	}
	return numbers
}
