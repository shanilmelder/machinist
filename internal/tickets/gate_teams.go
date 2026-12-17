package tickets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/owainlewis/machinist/internal/protocol"
)

// A plan's tasks may be for several teams. Its gate then waits for a person
// of each of those teams, or an admin, and the job shows to all of them.

// AdminApproval is the team of an approval an admin gave for every team, or
// one given at a gate that needed no team's.
const AdminApproval = "*"

// GateApprover is who approves a gate: by name, as the timeline shows it,
// with their user, whether they are an admin, and the teams they are in.
type GateApprover struct {
	Name    string
	UserID  string
	Admin   bool
	TeamIDs []string
}

// GateApproval is one team's approval of a job's open gate.
type GateApproval struct {
	TeamID     string
	UserID     string
	ApprovedBy string
	ApprovedAt string
}

// NotGateTeamError is a person's approval of a gate that needs teams they
// are not in.
type NotGateTeamError struct {
	Teams []string
}

func (e NotGateTeamError) Error() string {
	return fmt.Sprintf("this gate needs a person of %s, or an admin, and you are in none of them", strings.Join(e.Teams, ", "))
}

// joinIDs keeps ids in a column as ",a,b,", so a team's jobs are found with
// LIKE '%,a,%'.
func joinIDs(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return "," + strings.Join(ids, ",") + ","
}

func splitIDs(value string) []string {
	var ids []string
	for _, id := range strings.Split(value, ",") {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// teamIDsOfLabels are the IDs of the teams labels name, in any case, in the
// order the labels come. A label no team has is left out.
func teamIDsOfLabels(ctx context.Context, q querier, labels []string) ([]string, error) {
	if len(labels) == 0 {
		return nil, nil
	}
	all, err := teams(ctx, q, "")
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, label := range labels {
		at := slices.IndexFunc(all, func(team Team) bool { return strings.EqualFold(team.Label, strings.TrimSpace(label)) })
		if at >= 0 && !slices.Contains(ids, all[at].ID) {
			ids = append(ids, all[at].ID)
		}
	}
	return ids, nil
}

// setGateTeams keeps the teams that must approve the gate a run stopped at:
// those of the plan_teams output of a step of the run that ran no agent, the
// last such, so text anyone wrote decides nothing. The job shows to those
// teams from now on.
func setGateTeams(ctx context.Context, q querier, ticket Ticket, stages []protocol.StageResult) error {
	var labels []string
	found := false
	for _, stage := range stages {
		value, ok := stage.Outputs[protocol.PlanTeamsOutput]
		if !ok || stage.State != RunSucceeded || len(stage.Agents) > 0 {
			continue
		}
		labels, found = protocol.ParsePlanTeams(value), true
	}
	if !found {
		_, err := q.ExecContext(ctx, `UPDATE tickets SET gate_teams='' WHERE id=?`, ticket.ID)
		return err
	}
	ids, err := teamIDsOfLabels(ctx, q, labels)
	if err != nil {
		return err
	}
	plan := slices.Clone(ticket.PlanTeamIDs)
	for _, id := range ids {
		if id != ticket.TeamID && !slices.Contains(plan, id) {
			plan = append(plan, id)
		}
	}
	_, err = q.ExecContext(ctx, `UPDATE tickets SET gate_teams=?,plan_teams=? WHERE id=?`, joinIDs(ids), joinIDs(plan), ticket.ID)
	return err
}

// gateRound names one opening of a job's gate: when it began waiting. The
// approvals of a gate are those of its round.
func gateRound(ticket Ticket) string {
	if ticket.Gate == nil || ticket.Gate.WaitingSince == nil {
		return ""
	}
	return stamp(*ticket.Gate.WaitingSince)
}

// ApproveGateFor approves a job's gate for approver. A gate that needs no
// team's approval, or an admin's approval, opens it as ApproveGate does.
// Otherwise the approval counts for each team the gate needs that approver
// is in, and the gate opens once every one of them has approved; until then
// the job keeps waiting. It returns NotGateTeamError when approver is in
// none of the teams the gate needs, and else what ApproveGate returns.
func (s *Store) ApproveGateFor(ctx context.Context, ticketID string, approver GateApprover, reason, nextStep string) (Ticket, error) {
	nextStep = strings.TrimSpace(nextStep)
	if nextStep == "" {
		return Ticket{}, ErrInvalidResumeStep
	}
	approver.Name = strings.TrimSpace(approver.Name)
	reason = strings.TrimSpace(reason)
	var updated Ticket
	err := s.inTx(ctx, func(tx querier) error {
		ticket, err := s.loadTicketForUpdate(ctx, tx, ticketID)
		if err != nil {
			return err
		}
		if ticket.State != StateWaiting {
			return ErrNotWaiting
		}
		required := []string{}
		if ticket.Gate != nil {
			required = ticket.Gate.Teams
		}
		round, now := gateRound(ticket), s.now()
		var covered []string
		if !approver.Admin {
			for _, id := range required {
				if slices.Contains(approver.TeamIDs, id) {
					covered = append(covered, id)
				}
			}
		}
		if len(required) > 0 && !approver.Admin && len(covered) == 0 {
			names, err := teamNames(ctx, tx, required)
			if err != nil {
				return err
			}
			return NotGateTeamError{Teams: names}
		}
		if len(covered) == 0 {
			covered = []string{AdminApproval}
		}
		for _, id := range covered {
			if _, err := tx.ExecContext(ctx, `INSERT INTO gate_approvals(ticket_id,gate_round,team_id,user_id,approved_by,created_at) VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
				ticket.ID, round, id, approver.UserID, approver.Name, stamp(now)); err != nil {
				return err
			}
		}
		pending, err := pendingGateTeams(ctx, tx, ticket.ID, round, required)
		if err != nil {
			return err
		}
		if len(pending) > 0 && covered[0] != AdminApproval {
			done, err := teamNames(ctx, tx, covered)
			if err != nil {
				return err
			}
			waiting, err := teamNames(ctx, tx, pending)
			if err != nil {
				return err
			}
			comment := fmt.Sprintf("Approved gate %q for %s; it waits for %s.", ticket.Gate.Step, strings.Join(done, ", "), strings.Join(waiting, ", "))
			if reason != "" {
				comment += " " + reason
			}
			if err := insertEntry(ctx, tx, ticket.ID, EntryComment, approver.Name, comment, nil, now); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE tickets SET updated_at=? WHERE id=?`, stamp(now), ticket.ID); err != nil {
				return err
			}
			updated, err = loadTicket(ctx, tx, ticket.ID)
			return err
		}
		updated, err = s.approveGateTx(ctx, tx, ticket, approver.Name, reason, nextStep)
		return err
	})
	return updated, err
}

// pendingGateTeams are the teams of required that have not approved round.
func pendingGateTeams(ctx context.Context, q querier, ticketID, round string, required []string) ([]string, error) {
	approvals, err := gateApprovals(ctx, q, ticketID, round)
	if err != nil {
		return nil, err
	}
	var pending []string
	for _, id := range required {
		if !slices.ContainsFunc(approvals, func(approval GateApproval) bool {
			return approval.TeamID == id || approval.TeamID == AdminApproval
		}) {
			pending = append(pending, id)
		}
	}
	return pending, nil
}

func gateApprovals(ctx context.Context, q querier, ticketID, round string) ([]GateApproval, error) {
	rows, err := q.QueryContext(ctx, `SELECT team_id,user_id,approved_by,created_at FROM gate_approvals WHERE ticket_id=? AND gate_round=? ORDER BY created_at, team_id`, ticketID, round)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	approvals := []GateApproval{}
	for rows.Next() {
		var approval GateApproval
		if err := rows.Scan(&approval.TeamID, &approval.UserID, &approval.ApprovedBy, &approval.ApprovedAt); err != nil {
			return nil, err
		}
		approvals = append(approvals, approval)
	}
	return approvals, rows.Err()
}

// teamNames are the names of the teams of ids, in their order; a team since
// deleted is named by its ID.
func teamNames(ctx context.Context, q querier, ids []string) ([]string, error) {
	all, err := teams(ctx, q, "")
	if err != nil {
		return nil, err
	}
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = id
		if at := slices.IndexFunc(all, func(team Team) bool { return team.ID == id }); at >= 0 {
			names[i] = all[at].Name
		}
	}
	return names, nil
}

// plannedOwner is who owns the job of an issue a plan filed for team: the
// person of that team who approved the plan's last gate, or else, when an
// admin approved it or it needed no team, the plan's owner.
func plannedOwner(ctx context.Context, q querier, plan Ticket, teamID string) (string, error) {
	var round string
	err := q.QueryRowContext(ctx, `SELECT gate_round FROM gate_approvals WHERE ticket_id=? ORDER BY created_at DESC LIMIT 1`, plan.ID).Scan(&round)
	if errors.Is(err, sql.ErrNoRows) {
		return plan.OwnerUserID, nil
	}
	if err != nil {
		return "", err
	}
	var user string
	err = q.QueryRowContext(ctx, `SELECT user_id FROM gate_approvals WHERE ticket_id=? AND gate_round=? AND team_id=?`, plan.ID, round, teamID).Scan(&user)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && user == "") {
		return plan.OwnerUserID, nil
	}
	return user, err
}

// jobTeamScopeClause is teamScopeClause for a list of jobs: it also keeps
// the plans a scope's teams approve.
func jobTeamScopeClause(scope TeamScope) (string, []any) {
	clause, args := teamScopeClause(scope)
	if clause == "" || len(scope.TeamIDs) == 0 {
		return clause, args
	}
	var planned []string
	for _, id := range scope.TeamIDs {
		planned = append(planned, `plan_teams LIKE ? ESCAPE '\'`)
		args = append(args, "%,"+likeEscape(id)+",%")
	}
	return "(" + clause + " OR " + strings.Join(planned, " OR ") + ")", args
}

func likeEscape(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

// AllowsJob says whether the scope shows ticket: one of its team's, or a
// plan one of its teams approves.
func (s TeamScope) AllowsJob(ticket Ticket) bool {
	if s.Allows(ticket.TeamID) {
		return true
	}
	return slices.ContainsFunc(ticket.PlanTeamIDs, func(id string) bool { return s.Allows(id) })
}

// GateTeam is one team an open gate needs, and its approval so far.
type GateTeam struct {
	TeamID     string `json:"team_id"`
	Name       string `json:"name"`
	ApprovedBy string `json:"approved_by,omitempty"`
	ApprovedAt string `json:"approved_at,omitempty"`
}

// GateTeams are the teams a job's open gate needs, each with who approved
// for it so far, in the order the plan names them.
func (s *Store) GateTeams(ctx context.Context, ticket Ticket) ([]GateTeam, error) {
	if ticket.State != StateWaiting || ticket.Gate == nil || len(ticket.Gate.Teams) == 0 {
		return nil, nil
	}
	names, err := teamNames(ctx, s.q(), ticket.Gate.Teams)
	if err != nil {
		return nil, err
	}
	approvals, err := gateApprovals(ctx, s.q(), ticket.ID, gateRound(ticket))
	if err != nil {
		return nil, err
	}
	status := make([]GateTeam, len(ticket.Gate.Teams))
	for i, id := range ticket.Gate.Teams {
		status[i] = GateTeam{TeamID: id, Name: names[i]}
		if at := slices.IndexFunc(approvals, func(approval GateApproval) bool { return approval.TeamID == id }); at >= 0 {
			status[i].ApprovedBy, status[i].ApprovedAt = approvals[at].ApprovedBy, approvals[at].ApprovedAt
		}
	}
	return status, nil
}
