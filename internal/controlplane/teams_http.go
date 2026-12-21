package controlplane

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/owainlewis/machinist/internal/sources"
	"github.com/owainlewis/machinist/internal/tickets"
)

// Teams decide who plans and picks up which work, and who sees which jobs.
// They are off until an admin turns them on; while off, nothing here limits
// anyone.

// teamScope is which teams' jobs the caller sees: every job while teams are
// off or for an admin, and otherwise only the jobs of the caller's own teams.
// A token acts for the person who owns it; one nobody owns sees none.
func (s *Server) teamScope(r *http.Request) (tickets.TeamScope, error) {
	on, err := s.store.TeamsEnabled(r.Context())
	if err != nil || !on {
		return tickets.TeamScope{}, err
	}
	p, ok := principalFromRequest(r)
	if !ok {
		return tickets.TeamScope{Restricted: true}, nil
	}
	if p.Role == tickets.UserRoleAdmin {
		return tickets.TeamScope{}, nil
	}
	mine, err := s.store.UserTeams(r.Context(), s.requestOwner(r))
	if err != nil {
		return tickets.TeamScope{}, err
	}
	scope := tickets.TeamScope{Restricted: true, TeamIDs: make([]string, len(mine))}
	for i, team := range mine {
		scope.TeamIDs[i] = team.ID
	}
	return scope, nil
}

// visibleTicket loads a job the caller may see. A job of another team reads
// as not found, so nobody learns it is there.
func (s *Server) visibleTicket(r *http.Request, id string) (tickets.Ticket, error) {
	ticket, err := s.store.Ticket(r.Context(), id)
	if err != nil {
		return tickets.Ticket{}, err
	}
	scope, err := s.teamScope(r)
	if err != nil {
		return tickets.Ticket{}, err
	}
	if !scope.AllowsJob(ticket) {
		return tickets.Ticket{}, fmt.Errorf("job %s: %w", id, tickets.ErrNotFound)
	}
	return ticket, nil
}

// gateApprover is the caller as the approver of a gate: an admin, or while
// teams are off anyone who may see the job, approves for every team; anyone
// else for the teams they are in.
func (s *Server) gateApprover(r *http.Request, by string) (tickets.GateApprover, error) {
	approver := tickets.GateApprover{Name: by, UserID: s.requestOwner(r)}
	on, err := s.store.TeamsEnabled(r.Context())
	if err != nil {
		return approver, err
	}
	p, ok := principalFromRequest(r)
	if !on || (ok && p.Role == tickets.UserRoleAdmin) {
		approver.Admin = true
		return approver, nil
	}
	mine, err := s.store.UserTeams(r.Context(), approver.UserID)
	if err != nil {
		return approver, err
	}
	for _, team := range mine {
		approver.TeamIDs = append(approver.TeamIDs, team.ID)
	}
	return approver, nil
}

// visibleRun loads a run of a job the caller may see.
func (s *Server) visibleRun(r *http.Request, id string) (tickets.Run, error) {
	run, err := s.store.Run(r.Context(), id)
	if err != nil {
		return tickets.Run{}, err
	}
	if _, err := s.visibleTicket(r, run.TicketID); err != nil {
		return tickets.Run{}, fmt.Errorf("run %s: %w", id, tickets.ErrNotFound)
	}
	return run, nil
}

// errHiddenJob refuses a request to start a job that already has one the
// caller may not see.
var errHiddenJob = errors.New("this already has a job, which is not one of your teams'")

// checkReplay refuses to hand back a job a request to start one found instead
// of creating, for a repeated key, an issue or an automation that has one
// already, when the caller may not see it.
func (s *Server) checkReplay(r *http.Request, ticket tickets.Ticket, created bool) error {
	if created {
		return nil
	}
	_, err := s.visibleTicket(r, ticket.ID)
	if errors.Is(err, tickets.ErrNotFound) {
		return errHiddenJob
	}
	return err
}

// jobTeam is the team a job the caller starts belongs to: the team asked
// for, which must be one of the caller's own unless they are an admin, or
// the caller's only team. With teams off, a job belongs to no team.
func (s *Server) jobTeam(r *http.Request, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	ctx := r.Context()
	on, err := s.store.TeamsEnabled(ctx)
	if err != nil {
		return "", err
	}
	if !on {
		return "", nil
	}
	p, _ := principalFromRequest(r)
	if p.Role == tickets.UserRoleAdmin {
		if requested == "" {
			return "", nil
		}
		team, err := s.findTeam(ctx, requested)
		if err != nil {
			return "", err
		}
		return team.ID, nil
	}
	mine, err := s.store.UserTeams(ctx, s.requestOwner(r))
	if err != nil {
		return "", err
	}
	if requested == "" {
		switch len(mine) {
		case 0:
			return "", fmt.Errorf("%w: you are in no team, so you cannot start jobs; ask an admin to add you to one", sources.ErrInvalidRequest)
		case 1:
			return mine[0].ID, nil
		}
		return "", fmt.Errorf("%w: you are in more than one team; choose the team the job is for", sources.ErrInvalidRequest)
	}
	for _, team := range mine {
		if matchesTeam(team, requested) {
			return team.ID, nil
		}
	}
	return "", fmt.Errorf("%w: you are not in team %q", sources.ErrInvalidRequest, requested)
}

// findTeam finds a team by ID, name or label.
func (s *Server) findTeam(ctx context.Context, idOrName string) (tickets.Team, error) {
	all, err := s.store.Teams(ctx)
	if err != nil {
		return tickets.Team{}, err
	}
	for _, team := range all {
		if matchesTeam(team, idOrName) {
			return team, nil
		}
	}
	return tickets.Team{}, fmt.Errorf("%w: there is no team %q", sources.ErrInvalidRequest, idOrName)
}

func matchesTeam(team tickets.Team, idOrName string) bool {
	return team.ID == idOrName || strings.EqualFold(team.Name, idOrName) || strings.EqualFold(team.Label, idOrName)
}

// teamView is a team as the API shows it.
type teamView struct {
	tickets.Team
	ActiveJobs int `json:"active_jobs"`
}

func (s *Server) listTeams(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	on, err := s.store.TeamsEnabled(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	all, err := s.store.Teams(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	active, err := s.store.ActiveTicketsByTeam(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	views := make([]teamView, len(all))
	for i, team := range all {
		views[i] = teamView{Team: team, ActiveJobs: active[team.ID]}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"enabled": on, "teams": views, "members_managed": s.state().config.Auth.Auth0.TeamsReadOnly()})
}

// listMyTeams lists the teams the caller is in, which any member may read
// to choose the team a job is for.
func (s *Server) listMyTeams(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	on, err := s.store.TeamsEnabled(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	mine := []tickets.Team{}
	p, _ := principalFromRequest(r)
	admin := p.Role == tickets.UserRoleAdmin
	if on {
		if admin {
			mine, err = s.store.Teams(ctx)
		} else {
			mine, err = s.store.UserTeams(ctx, s.requestOwner(r))
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	// Only a team's name and label: who else is in it is for admins.
	type myTeam struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Label string `json:"label"`
	}
	views := make([]myTeam, len(mine))
	for i, team := range mine {
		views[i] = myTeam{ID: team.ID, Name: team.Name, Label: team.Label}
	}
	w.Header().Set("Cache-Control", "no-store")
	// admin says the caller may start a job for any team, or for none.
	writeJSON(w, http.StatusOK, map[string]any{"enabled": on, "admin": admin, "teams": views})
}

func (s *Server) setTeamsEnabled(w http.ResponseWriter, r *http.Request, tokenName string) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	if req.Enabled == nil {
		writeError(w, http.StatusBadRequest, errors.New("enabled is required"))
		return
	}
	if err := s.store.SetTeamsEnabled(r.Context(), *req.Enabled); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	event := "teams.disabled"
	if *req.Enabled {
		event = "teams.enabled"
	}
	s.audit(r, event, actorID, actorName, "", "succeeded")
	s.listTeams(w, r, tokenName)
}

func (s *Server) createTeam(w http.ResponseWriter, r *http.Request, tokenName string) {
	var req struct {
		Name  string `json:"name"`
		Label string `json:"label"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	team, err := s.store.CreateTeam(r.Context(), tickets.NewTeam{Name: req.Name, Label: req.Label, CreatedBy: actorName})
	if err != nil {
		writeTeamError(w, err)
		return
	}
	s.audit(r, "team.created", actorID, actorName, team.ID, "succeeded", slog.String("name", team.Name), slog.String("label", team.Label))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, teamView{Team: team})
}

func (s *Server) updateTeam(w http.ResponseWriter, r *http.Request, tokenName string) {
	var req struct {
		Name  *string `json:"name"`
		Label *string `json:"label"`
		// JobsPerHour is the team's own hourly cap on tracker jobs; 0 hands
		// it back to each tracker's max_jobs_per_hour.
		JobsPerHour *int `json:"jobs_per_hour"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	if req.Name == nil && req.Label == nil && req.JobsPerHour == nil {
		writeError(w, http.StatusBadRequest, errors.New("specify name, label or jobs_per_hour"))
		return
	}
	before, err := s.store.Team(r.Context(), r.PathValue("id"))
	if err != nil {
		writeTeamError(w, err)
		return
	}
	team, err := s.store.UpdateTeam(r.Context(), before.ID, tickets.TeamChange{Name: req.Name, Label: req.Label, JobsPerHour: req.JobsPerHour})
	if err != nil {
		writeTeamError(w, err)
		return
	}
	if team.Name != before.Name {
		// Auth0 knows each member's teams by name.
		if err := s.writeTeamsToAuth0(r.Context(), s.state().config, team.Members...); err != nil {
			if _, undoErr := s.store.UpdateTeam(r.Context(), team.ID, tickets.TeamChange{Name: &before.Name, Label: &before.Label}); undoErr != nil {
				err = errors.Join(err, undoErr)
			} else if undoErr := s.writeTeamsToAuth0(r.Context(), s.state().config, team.Members...); undoErr != nil {
				err = errors.Join(err, undoErr)
			}
			auth0Failed(w, err)
			return
		}
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "team.updated", actorID, actorName, team.ID, "succeeded", slog.String("name", team.Name), slog.String("label", team.Label), slog.Int("jobs_per_hour", team.JobsPerHour))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, teamView{Team: team})
}

func (s *Server) deleteTeam(w http.ResponseWriter, r *http.Request, tokenName string) {
	id := r.PathValue("id")
	team, err := s.store.Team(r.Context(), id)
	if err != nil {
		writeTeamError(w, err)
		return
	}
	if err := s.store.DeleteTeam(r.Context(), team.ID); err != nil {
		writeTeamError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "team.deleted", actorID, actorName, team.ID, "succeeded")
	if err := s.writeTeamsToAuth0(r.Context(), s.state().config, team.Members...); err != nil {
		// The team is gone either way; a name Auth0 still lists matches
		// no team, so the next sign-in skips it.
		s.audit(r, "team.auth0_update_failed", actorID, actorName, team.ID, "failed", slog.String("error", truncateForLog(err.Error())))
	}
	w.WriteHeader(http.StatusNoContent)
}

// teamsFromAuth0 refuses to change a team's members when Auth0 decides them.
func (s *Server) teamsFromAuth0(w http.ResponseWriter) bool {
	if !s.state().config.Auth.Auth0.TeamsReadOnly() {
		return false
	}
	writeError(w, http.StatusConflict, errors.New("team members come from Auth0 on this Machinist; change them there, and they apply at each person's next sign-in"))
	return true
}

func (s *Server) addTeamMember(w http.ResponseWriter, r *http.Request, tokenName string) {
	if s.teamsFromAuth0(w) {
		return
	}
	var req struct {
		UserID string `json:"user_id"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	if strings.TrimSpace(req.UserID) == "" {
		writeError(w, http.StatusBadRequest, errors.New("user_id is required"))
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	userID := strings.TrimSpace(req.UserID)
	team, err := s.store.AddTeamMember(r.Context(), r.PathValue("id"), userID, actorName)
	if err != nil {
		writeTeamError(w, err)
		return
	}
	if err := s.writeTeamsToAuth0(r.Context(), s.state().config, userID); err != nil {
		if _, undoErr := s.store.RemoveTeamMember(r.Context(), team.ID, userID); undoErr != nil {
			err = errors.Join(err, undoErr)
		}
		auth0Failed(w, err)
		return
	}
	s.audit(r, "team.member_added", actorID, actorName, team.ID, "succeeded", slog.String("user_id", req.UserID))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, teamView{Team: team})
}

func (s *Server) removeTeamMember(w http.ResponseWriter, r *http.Request, tokenName string) {
	if s.teamsFromAuth0(w) {
		return
	}
	userID := r.PathValue("user")
	team, err := s.store.RemoveTeamMember(r.Context(), r.PathValue("id"), userID)
	if err != nil {
		writeTeamError(w, err)
		return
	}
	if err := s.writeTeamsToAuth0(r.Context(), s.state().config, userID); err != nil {
		_, actorName := s.actorInfo(r, tokenName)
		if _, undoErr := s.store.AddTeamMember(r.Context(), team.ID, userID, actorName); undoErr != nil {
			err = errors.Join(err, undoErr)
		}
		auth0Failed(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "team.member_removed", actorID, actorName, team.ID, "succeeded", slog.String("user_id", userID))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, teamView{Team: team})
}

func writeTeamError(w http.ResponseWriter, err error) {
	var invalid tickets.InvalidTeamError
	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, err)
	case errors.Is(err, tickets.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, tickets.ErrTeamExists), errors.Is(err, tickets.ErrTeamBusy):
		writeError(w, http.StatusConflict, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

// teamJob lets the caller through to next only when they may see the job
// the path's {id} names; another team's job reads as not found.
func (s *Server) teamJob(next authenticatedHandler) authenticatedHandler {
	return func(w http.ResponseWriter, r *http.Request, tokenName string) {
		if _, err := s.visibleTicket(r, r.PathValue("id")); err != nil {
			writeTicketError(w, err)
			return
		}
		next(w, r, tokenName)
	}
}

// teamRun lets the caller through to next only when they may see the job of
// the run the path's {id} names.
func (s *Server) teamRun(next authenticatedHandler) authenticatedHandler {
	return func(w http.ResponseWriter, r *http.Request, tokenName string) {
		if _, err := s.visibleRun(r, r.PathValue("id")); err != nil {
			writeTicketError(w, err)
			return
		}
		next(w, r, tokenName)
	}
}

type teamScopeKey struct{}

// withTeamScope keeps the caller's team scope in ctx, for code that has no
// request to read it from.
func withTeamScope(ctx context.Context, scope tickets.TeamScope) context.Context {
	return context.WithValue(ctx, teamScopeKey{}, scope)
}

// teamScopeFrom reads the scope withTeamScope kept. Only MCP tools, which
// keep one before they run, call it.
func teamScopeFrom(ctx context.Context) tickets.TeamScope {
	scope, _ := ctx.Value(teamScopeKey{}).(tickets.TeamScope)
	return scope
}

// mcpTargetJob is the job an MCP tool's arguments name, as id or job_id, or
// empty.
func mcpTargetJob(raw []byte) string {
	var args struct {
		ID    string `json:"id"`
		JobID string `json:"job_id"`
	}
	if json.Unmarshal(raw, &args) != nil {
		return ""
	}
	return strings.TrimSpace(cmp.Or(args.ID, args.JobID))
}
