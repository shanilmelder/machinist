package controlplane

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/auth0"
	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/tickets"
)

// With auth.auth0.manage_users on, Machinist keeps its people in Auth0:
// Settings → Members stays where an admin invites people and sets their
// roles, teams and access, and each change is written to Auth0, which
// signs them in and puts their role and teams in the ID token. Machinist's
// own row for a person is only what its jobs, runners and tokens hang on.

// auth0PasswordTTL is how long a link to choose an Auth0 password works.
const auth0PasswordTTL = tickets.InviteTTL

// auth0Users is the Management API client, or nil when Machinist does not
// keep its people in Auth0.
func (s *Server) auth0Users(cfg config.Config) *auth0.Management {
	settings := cfg.Auth.Auth0
	if !settings.KeepsUsers() {
		return nil
	}
	base := "https://" + settings.ManagementDomain
	if s.auth0BaseOverride != "" {
		base = strings.TrimRight(s.auth0BaseOverride, "/")
	}
	key := base + "\x00" + settings.ClientID + "\x00" + settings.ClientSecret
	s.auth0MgmtMu.Lock()
	defer s.auth0MgmtMu.Unlock()
	if s.auth0Mgmt == nil || s.auth0MgmtKey != key {
		s.auth0Mgmt = &auth0.Management{Base: base, ClientID: settings.ClientID, ClientSecret: settings.ClientSecret, HTTP: s.oauthHTTPClient, Now: s.now}
		s.auth0MgmtKey = key
	}
	return s.auth0Mgmt
}

// auth0Failed answers a change Auth0 refused; Machinist made none.
func auth0Failed(w http.ResponseWriter, err error) {
	writeError(w, http.StatusBadGateway, fmt.Errorf("Auth0 refused the change, so Machinist made none: %w", err))
}

// auth0Role is the Auth0 role that gives role, or an error naming the
// config.yaml line that is missing.
func auth0Role(cfg config.Config, role string) (string, error) {
	name := cfg.Auth.Auth0.AuthRole(role)
	if name == "" {
		return "", fmt.Errorf("no Auth0 role gives %s; add one to auth.auth0.roles", role)
	}
	return name, nil
}

// memberAuth0ID is the Auth0 user a member signs in as, or "" before they
// have one.
func (s *Server) memberAuth0ID(ctx context.Context, userID string) (string, error) {
	accounts, err := s.store.LinkedAccounts(ctx, userID)
	if err != nil {
		return "", err
	}
	for _, account := range accounts {
		if account.Provider == tickets.ProviderAuth0 {
			return account.Subject, nil
		}
	}
	return "", nil
}

// pickAuth0User chooses, from the Auth0 users with an email, the one an
// invite is for: one in the database connection Machinist makes people in,
// else one whose email Auth0 has verified.
func pickAuth0User(users []auth0.User, connection string) (auth0.User, bool) {
	for _, user := range users {
		if user.In(connection) {
			return user, true
		}
	}
	for _, user := range users {
		if user.EmailVerified {
			return user, true
		}
	}
	return auth0.User{}, false
}

// auth0Invitee finds, or makes, the Auth0 user for an email address and
// gives them role. fresh says they have yet to choose a password.
func (s *Server) auth0Invitee(ctx context.Context, cfg config.Config, m *auth0.Management, email, name, role string, forInvite bool) (user auth0.User, made bool, err error) {
	roleName, err := auth0Role(cfg, role)
	if err != nil {
		return auth0.User{}, false, err
	}
	existing, err := m.UsersByEmail(ctx, email)
	if err != nil {
		return auth0.User{}, false, err
	}
	user, found := pickAuth0User(existing, cfg.Auth.Auth0.Connection)
	if !found {
		if user, err = m.CreateUser(ctx, cfg.Auth.Auth0.Connection, email, name, forInvite); err != nil {
			return auth0.User{}, false, err
		}
		made = true
	}
	if err := m.SetRole(ctx, user.ID, roleName, cfg.Auth.Auth0.AuthRoles()); err != nil {
		return auth0.User{}, made, err
	}
	return user, made, nil
}

// needsPassword reports whether the user has still to choose the password
// of the database connection Machinist made them in.
func needsPassword(cfg config.Config, user auth0.User) bool {
	return user.In(cfg.Auth.Auth0.Connection) && user.LoginsCount == 0
}

// auth0InviteLink makes the Auth0 user an email invite is for and gives
// them its role. Someone with an Auth0 password to choose gets a link to
// choose it, which then opens the invite; anyone else opens the invite.
func (s *Server) auth0InviteLink(ctx context.Context, cfg config.Config, inv tickets.Invite, inviteURL string) (link, how string, err error) {
	m := s.auth0Users(cfg)
	user, _, err := s.auth0Invitee(ctx, cfg, m, inv.Email, "", inv.Role, true)
	if err != nil {
		return "", "", err
	}
	if !needsPassword(cfg, user) {
		return inviteURL, "sign in with your organization's sign-in", nil
	}
	ticket, err := m.PasswordTicket(ctx, user.ID, inviteURL, auth0PasswordTTL)
	if err != nil {
		return "", "", err
	}
	return ticket, "choose your password", nil
}

// forgetAuth0Invitee undoes what an invite did in Auth0 when it is revoked:
// it removes a user Machinist made who never signed in, and takes the
// Machinist role from anyone else who is not a member.
func (s *Server) forgetAuth0Invitee(ctx context.Context, cfg config.Config, email string) error {
	m := s.auth0Users(cfg)
	users, err := m.UsersByEmail(ctx, email)
	if err != nil {
		return err
	}
	members, err := s.store.AccountSubjects(ctx, tickets.ProviderAuth0)
	if err != nil {
		return err
	}
	linked := map[string]bool{}
	for _, subject := range members {
		linked[subject] = true
	}
	for _, user := range users {
		switch {
		case linked[user.ID]:
		case user.MadeForInvite():
			if err := m.DeleteUser(ctx, user.ID); err != nil && !auth0.IsNotFound(err) {
				return err
			}
		default:
			if err := m.SetRole(ctx, user.ID, "", cfg.Auth.Auth0.AuthRoles()); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeMemberToAuth0 gives a member's Auth0 user the role and access they
// now have in Machinist. A member with no Auth0 user yet gets theirs when
// they are moved to Auth0.
func (s *Server) writeMemberToAuth0(ctx context.Context, cfg config.Config, member tickets.User, role *string, disabled *bool) error {
	m := s.auth0Users(cfg)
	id, err := s.memberAuth0ID(ctx, member.ID)
	if err != nil || id == "" {
		return err
	}
	if role != nil {
		name, err := auth0Role(cfg, *role)
		if err != nil {
			return err
		}
		if err := m.SetRole(ctx, id, name, cfg.Auth.Auth0.AuthRoles()); err != nil {
			return err
		}
	}
	if disabled != nil {
		return m.SetBlocked(ctx, id, *disabled)
	}
	return nil
}

// writeTeamsToAuth0 writes the names of the teams each member is in to
// their Auth0 user, for the teams claim.
func (s *Server) writeTeamsToAuth0(ctx context.Context, cfg config.Config, userIDs ...string) error {
	if !cfg.Auth.Auth0.KeepsUsers() || !cfg.Auth.Auth0.ManagesTeams() {
		return nil
	}
	m := s.auth0Users(cfg)
	for _, userID := range userIDs {
		id, err := s.memberAuth0ID(ctx, userID)
		if err != nil {
			return err
		}
		if id == "" {
			continue
		}
		teams, err := s.store.UserTeams(ctx, userID)
		if err != nil {
			return err
		}
		names := make([]string, 0, len(teams))
		for _, team := range teams {
			names = append(names, team.Name)
		}
		if err := m.SetTeams(ctx, id, names); err != nil {
			return err
		}
	}
	return nil
}

// auth0Move is what moving one member to Auth0 did.
type auth0Move struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Email  string `json:"email,omitempty"`
	// Outcome is made (a new Auth0 user), found (an Auth0 user they already
	// had), skipped or failed.
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Emailed bool   `json:"emailed,omitempty"`
	// Link is where they choose their password, for an admin to send when
	// Machinist could not email it.
	Link string `json:"link,omitempty"`
}

// membersWithoutAuth0 lists the members who have no Auth0 user yet.
func (s *Server) membersWithoutAuth0(ctx context.Context) ([]tickets.User, error) {
	members, err := s.store.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	linked, err := s.store.AccountSubjects(ctx, tickets.ProviderAuth0)
	if err != nil {
		return nil, err
	}
	var left []tickets.User
	for _, member := range members {
		if linked[member.ID] == "" {
			left = append(left, member)
		}
	}
	return left, nil
}

// moveMembersToAuth0 gives every member who has no Auth0 user one, with
// their role and teams, and links it to them so they keep their history.
// Someone Machinist made a user for is emailed a link to choose a password.
// A member with no email address, or who is disabled, is left as they are.
func (s *Server) moveMembersToAuth0(w http.ResponseWriter, r *http.Request, tokenName string) {
	cfg := s.state().config
	m := s.auth0Users(cfg)
	if m == nil {
		writeError(w, http.StatusConflict, errors.New("Machinist keeps its people in Auth0 only with auth.auth0.manage_users on"))
		return
	}
	ctx := r.Context()
	members, err := s.membersWithoutAuth0(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	sender, mailErr := s.currentMailer(ctx)
	moves := make([]auth0Move, 0, len(members))
	for _, member := range members {
		move := auth0Move{UserID: member.ID, Name: memberName(member), Email: member.Email}
		switch {
		case member.DisabledAt != nil:
			move.Outcome, move.Reason = "skipped", "disabled"
		case strings.TrimSpace(member.Email) == "":
			move.Outcome, move.Reason = "skipped", "no email address"
		default:
			s.moveMemberToAuth0(ctx, cfg, m, member, &move, sender, mailErr)
		}
		attrs := []slog.Attr{slog.String("outcome", move.Outcome)}
		if move.Reason != "" {
			attrs = append(attrs, slog.String("reason", truncateForLog(move.Reason)))
		}
		result := "succeeded"
		if move.Outcome == "failed" {
			result = "failed"
		}
		if move.Outcome != "skipped" {
			s.audit(r, "member.moved_to_auth0", actorID, actorName, member.ID, result, attrs...)
		}
		moves = append(moves, move)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"moves": moves})
}

func (s *Server) moveMemberToAuth0(ctx context.Context, cfg config.Config, m *auth0.Management, member tickets.User, move *auth0Move, sender mailer, mailErr error) {
	fail := func(err error) {
		move.Outcome, move.Reason = "failed", err.Error()
	}
	user, made, err := s.auth0Invitee(ctx, cfg, m, member.Email, member.Name, member.Role, false)
	if err != nil {
		fail(err)
		return
	}
	move.Outcome = "found"
	if made {
		move.Outcome = "made"
	}
	if err := s.store.LinkAccount(ctx, tickets.LinkedAccount{UserID: member.ID, Provider: tickets.ProviderAuth0, Subject: user.ID, Name: member.Name, Email: member.Email}); err != nil {
		if errors.Is(err, tickets.ErrAccountTaken) {
			err = fmt.Errorf("Auth0 user %s is already another member's", user.ID)
		}
		fail(err)
		return
	}
	if err := s.writeTeamsToAuth0(ctx, cfg, member.ID); err != nil {
		fail(err)
		return
	}
	if !needsPassword(cfg, user) {
		return
	}
	home := strings.TrimRight(cfg.Server.PublicURL, "/") + "/"
	link, err := m.PasswordTicket(ctx, user.ID, home, auth0PasswordTTL)
	if err != nil {
		fail(err)
		return
	}
	move.Link = link
	if mailErr != nil || sender == nil {
		return
	}
	subject, body := movedToAuth0Email(instanceName(cfg), link, s.now().Add(auth0PasswordTTL))
	if err := sender.Send(ctx, member.Email, subject, body); err == nil {
		move.Emailed, move.Link = true, ""
	}
}

// instanceName is the host Machinist is reached at, for emails.
func instanceName(cfg config.Config) string {
	if parsed, err := url.Parse(cfg.Server.PublicURL); err == nil {
		return parsed.Host
	}
	return ""
}

// movedToAuth0Email tells a member Machinist now signs them in through
// Auth0, with the link to choose their password there.
func movedToAuth0Email(instance, link string, expires time.Time) (subject, body string) {
	subject = "Choose your new Machinist password"
	where := "Machinist"
	if instance != "" {
		where += " at " + instance
		subject += " for " + instance
	}
	body = fmt.Sprintf(`%s now signs you in through your organization's sign-in. Your jobs, runners and settings stay as they are.

Open this link to choose your password, then sign in with your email address:

%s

The link works until %s.
`, where, link, expires.UTC().Format("2 January 2006 15:04 MST"))
	return subject, body
}
