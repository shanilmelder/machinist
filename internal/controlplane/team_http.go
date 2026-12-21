package controlplane

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/owainlewis/machinist/internal/tickets"
)

func (s *Server) actorInfo(r *http.Request, fallbackName string) (id, name string) {
	if p, ok := principalFromRequest(r); ok {
		if p.UserID != "" {
			return p.UserID, p.Name
		}
		return p.TokenID, p.Name
	}
	return "", fallbackName
}

func (s *Server) buildInviteURL(secret string) string {
	path := "/#/invite#" + secret
	if pub := strings.TrimRight(s.state().config.Server.PublicURL, "/"); pub != "" {
		return pub + path
	}
	return path
}

func (s *Server) listTeamMembers(w http.ResponseWriter, r *http.Request, _ string) {
	members, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	settings := s.state().config.Auth.Auth0
	reply := map[string]any{
		"members":       members,
		"roles_managed": settings.ManagesRoles(),
		// Auth0 signs people in by email address, never a GitHub login.
		"email_only": settings.Enabled,
	}
	if settings.KeepsUsers() {
		without, err := s.membersWithoutAuth0(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		ids := make([]string, 0, len(without))
		for _, member := range without {
			ids = append(ids, member.ID)
		}
		reply["keeps_users"] = true
		reply["without_auth0"] = ids
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, reply)
}

// errRolesFromAuth0 refuses a change Auth0 owns.
var errRolesFromAuth0 = errors.New("roles come from Auth0 on this Machinist; change the person's roles in Auth0, and the new role applies at their next sign-in")

func (s *Server) updateTeamMember(w http.ResponseWriter, r *http.Request, tokenName string) {
	id := r.PathValue("id")
	var req struct {
		Role     *string `json:"role"`
		Disabled *bool   `json:"disabled"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	if req.Role == nil && req.Disabled == nil {
		writeError(w, http.StatusBadRequest, errors.New("specify role or disabled"))
		return
	}
	if req.Role != nil && !tickets.ValidUserRole(*req.Role) {
		writeError(w, http.StatusBadRequest, errors.New("role must be admin, member, or viewer"))
		return
	}
	if req.Role != nil && s.state().config.Auth.Auth0.ManagesRoles() {
		writeError(w, http.StatusConflict, errRolesFromAuth0)
		return
	}

	cfg := s.state().config
	var before tickets.User
	if cfg.Auth.Auth0.KeepsUsers() {
		var err error
		if before, err = s.store.FindUserByIDOrLogin(r.Context(), id); errors.Is(err, tickets.ErrNotFound) {
			writeError(w, http.StatusNotFound, errors.New("member not found"))
			return
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		id = before.ID
	}
	updated, err := s.store.UpdateUser(r.Context(), id, req.Role, req.Disabled)
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, errors.New("member not found"))
		return
	}
	if errors.Is(err, tickets.ErrLastAdmin) {
		writeError(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	if cfg.Auth.Auth0.KeepsUsers() {
		// Machinist checked the change (the last admin stays); Auth0 now
		// takes it, or it is undone.
		if err := s.writeMemberToAuth0(r.Context(), cfg, updated, req.Role, req.Disabled); err != nil {
			wasDisabled := before.DisabledAt != nil
			if _, undoErr := s.store.UpdateUser(r.Context(), id, &before.Role, &wasDisabled); undoErr != nil {
				err = errors.Join(err, undoErr)
			}
			auth0Failed(w, err)
			return
		}
	}

	actorID, actorName := s.actorInfo(r, tokenName)
	if req.Role != nil {
		s.audit(r, "member.role_changed", actorID, actorName, updated.ID, "succeeded", slog.String("role", updated.Role))
	}
	if req.Disabled != nil {
		if *req.Disabled {
			s.audit(r, "member.disabled", actorID, actorName, updated.ID, "succeeded")
		} else {
			s.audit(r, "member.enabled", actorID, actorName, updated.ID, "succeeded")
		}
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) listTeamInvites(w http.ResponseWriter, r *http.Request, _ string) {
	invites, err := s.store.ListPendingInvites(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
}

func (s *Server) createTeamInvite(w http.ResponseWriter, r *http.Request, tokenName string) {
	var req struct {
		Role        string `json:"role"`
		GitHubLogin string `json:"github_login"`
		Email       string `json:"email"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	createdBy := actorID
	if createdBy == "" {
		createdBy = actorName
	}
	if auth0 := s.state().config.Auth.Auth0; auth0.Enabled {
		if strings.TrimSpace(req.GitHubLogin) != "" {
			writeError(w, http.StatusBadRequest, errors.New("people sign in through Auth0 here; invite them by email address"))
			return
		}
		// The role is Auth0's to give at sign-in; until then the invite
		// promises the least.
		if auth0.ManagesRoles() {
			req.Role = tickets.UserRoleViewer
		}
	}

	inv, secret, err := s.store.CreateInvite(r.Context(), strings.TrimSpace(req.Role), req.GitHubLogin, req.Email, createdBy)
	if errors.Is(err, tickets.ErrInviteConflict) {
		writeError(w, http.StatusConflict, errors.New("a member matching this target already exists; update or re-enable them in Settings → Team"))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	link, how := s.buildInviteURL(secret), s.signInChoices()
	if cfg := s.state().config; cfg.Auth.Auth0.KeepsUsers() {
		if link, how, err = s.auth0InviteLink(r.Context(), cfg, inv, link); err != nil {
			if revokeErr := s.store.RevokeInvite(r.Context(), inv.ID); revokeErr != nil {
				err = errors.Join(err, revokeErr)
			}
			auth0Failed(w, err)
			return
		}
	}

	target := "github:" + inv.GitHubLogin
	if inv.GitHubLogin == "" {
		target = inv.Email
	}
	s.audit(r, "invite.created", actorID, actorName, inv.ID, "succeeded", slog.String("role", inv.Role), slog.String("invite_target", target))

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, s.inviteReply(r, inv, link, how, actorID, actorName))
}

// inviteReply is the answer to making an invite link: the invite and its link,
// and, for an email invite when Machinist sends mail, whether the link went
// out by email. A link that could not be sent is still good to copy. how
// says, for the email, what the person does with the link.
func (s *Server) inviteReply(r *http.Request, inv tickets.Invite, link, how, actorID, actorName string) map[string]any {
	reply := map[string]any{"invite": inv, "invite_url": link}
	if inv.Email == "" {
		return reply
	}
	sender, err := s.currentMailer(r.Context())
	if err != nil {
		reply["emailed"] = false
		reply["email_error"] = "The invite was made, but email is not working: " + err.Error() + ". Copy the link and send it yourself."
		return reply
	}
	if sender == nil {
		// Settings → Team asks an admin for a mail server, then sends a
		// fresh link.
		reply["emailed"] = false
		reply["email_setup_needed"] = true
		return reply
	}
	instance := instanceName(s.state().config)
	role := inv.Role
	if s.state().config.Auth.Auth0.ManagesRoles() {
		role = ""
	}
	subject, body := inviteEmail(instance, role, how, link, inv.ExpiresAt)
	if err := sender.Send(r.Context(), inv.Email, subject, body); err != nil {
		s.audit(r, "invite.email_failed", actorID, actorName, inv.ID, "failed", slog.String("error", err.Error()))
		reply["emailed"] = false
		reply["email_error"] = "The invite was made, but its email could not be sent: " + err.Error() + ". Copy the link and send it yourself."
		return reply
	}
	s.audit(r, "invite.emailed", actorID, actorName, inv.ID, "succeeded")
	reply["emailed"] = true
	return reply
}

func (s *Server) regenerateTeamInvite(w http.ResponseWriter, r *http.Request, tokenName string) {
	id := r.PathValue("id")
	inv, secret, err := s.store.RegenerateInvite(r.Context(), id)
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, errors.New("invite not found"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	link, how := s.buildInviteURL(secret), s.signInChoices()
	if cfg := s.state().config; cfg.Auth.Auth0.KeepsUsers() && inv.Email != "" {
		if link, how, err = s.auth0InviteLink(r.Context(), cfg, inv, link); err != nil {
			auth0Failed(w, err)
			return
		}
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "invite.regenerated", actorID, actorName, inv.ID, "succeeded")

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.inviteReply(r, inv, link, how, actorID, actorName))
}

func (s *Server) revokeTeamInvite(w http.ResponseWriter, r *http.Request, tokenName string) {
	id := r.PathValue("id")
	if cfg := s.state().config; cfg.Auth.Auth0.KeepsUsers() {
		// Take back in Auth0 what the invite gave first, so a refusal
		// leaves the invite to try again.
		pending, err := s.store.ListPendingInvites(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		for _, inv := range pending {
			if inv.ID != id || inv.Email == "" {
				continue
			}
			if err := s.forgetAuth0Invitee(r.Context(), cfg, inv.Email); err != nil {
				auth0Failed(w, err)
				return
			}
		}
	}
	if err := s.store.RevokeInvite(r.Context(), id); errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, errors.New("invite not found"))
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "invite.revoked", actorID, actorName, id, "succeeded")
	w.WriteHeader(http.StatusNoContent)
}
