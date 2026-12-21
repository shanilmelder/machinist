package controlplane

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/secretbox"
	"github.com/owainlewis/machinist/internal/tickets"
)

// loadSecretBox opens MACHINIST_SECRET_KEY, or returns nil when it is not
// set. azure_devops.own_tokens_only with no user_pats needs it, since then the
// tokens people link are the only ones there are.
func loadSecretBox(cfg config.Config) (*secretbox.Box, error) {
	if cfg.Auth.SecretKey == "" {
		azure := cfg.AzureDevOps
		if azure.Enabled() && azure.OwnTokensOnly && len(azure.UserTokens) == 0 {
			return nil, fmt.Errorf("azure_devops.own_tokens_only: set %s, so people can link their own Azure DevOps tokens on My Account", config.SecretKeyEnv)
		}
		return nil, nil
	}
	box, err := secretbox.New(cfg.Auth.SecretKey)
	if err != nil {
		return nil, err
	}
	return box, nil
}

// sealedPlace is where a member's token of provider is kept, which a sealed
// token is bound to.
func sealedPlace(userID, provider string) string { return userID + "/" + provider }

// azurePlace is where a member's Azure DevOps token for an organization is
// kept, which the sealed token is bound to.
func azurePlace(userID, organization string) string {
	return sealedPlace(userID, tickets.ProviderAzureDevOps) + "/" + strings.ToLower(organization)
}

// linkedAzureTokens returns the Azure DevOps token a member linked for an
// organization, or nil.
func linkedAzureTokens(store *tickets.Store, box *secretbox.Box) func(context.Context, string, string) (azdo.Credentials, error) {
	return func(ctx context.Context, userID, organization string) (azdo.Credentials, error) {
		account, err := store.LinkedAzureDevOps(ctx, userID, organization)
		if errors.Is(err, tickets.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		token, err := box.Open(account.Secret, azurePlace(userID, account.Organization))
		if err != nil {
			// Tokens linked before they were kept by organization are bound
			// to the member alone.
			token, err = box.Open(account.Secret, sealedPlace(userID, tickets.ProviderAzureDevOps))
		}
		if err != nil {
			return nil, fmt.Errorf("%w; was %s changed? The owner links their token for %s again on My Account", err, config.SecretKeyEnv, account.Organization)
		}
		return azdo.PAT(token), nil
	}
}

// azureOrganizations are the Azure DevOps organizations a member may link a
// token for that Machinist knows of: azure_devops.organization first, then
// those in azure_devops.organizations and of the connected repositories, by
// name.
func (s *Server) azureOrganizations(ctx context.Context) []string {
	if s.azure == nil {
		return nil
	}
	organizations := []string{s.azure.settings.Organization}
	var others []string
	add := func(organization string) {
		if !slices.ContainsFunc(append(organizations, others...), func(seen string) bool { return strings.EqualFold(seen, organization) }) {
			others = append(others, organization)
		}
	}
	for _, name := range s.azure.names {
		add(name)
	}
	if s.intake != nil {
		connected, _ := s.intake.Connected(ctx)
		for _, repository := range connected {
			if repo, err := forge.ParseRepo(repository); err == nil && repo.Provider == forge.AzureDevOps {
				add(repo.Owner)
			}
		}
	}
	slices.SortFunc(others, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return append(organizations, others...)
}

// azureOrganization reads the organization a member links a token for: the
// one Machinist knows by that name spelled its way, any other as typed, or
// azure_devops.organization when none is given. ok is false, with the failure
// written, when it is not an organization name.
func (s *Server) azureOrganization(w http.ResponseWriter, r *http.Request, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return s.azure.settings.Organization, true
	}
	if !config.ValidAzureOrganization(raw) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("%q is not an Azure DevOps organization: give its name, as in https://dev.azure.com/<organization>", raw))
		return "", false
	}
	for _, known := range s.azureOrganizations(r.Context()) {
		if strings.EqualFold(known, raw) {
			return known, true
		}
	}
	return raw, true
}

// linkedGitHubTokens returns the GitHub token a member linked, or nil.
func linkedGitHubTokens(store *tickets.Store, box *secretbox.Box) linkedGitHubToken {
	return func(ctx context.Context, userID string) (*personalToken, error) {
		account, err := store.LinkedAccountOf(ctx, userID, tickets.ProviderGitHub)
		if errors.Is(err, tickets.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		token, err := box.Open(account.Secret, sealedPlace(userID, tickets.ProviderGitHub))
		if err != nil {
			return nil, fmt.Errorf("%w; was %s changed? The owner links their token again on My Account", err, config.SecretKeyEnv)
		}
		return &personalToken{value: token, login: account.Name, id: account.Subject}, nil
	}
}

// githubTokens is linkedGitHubTokens for this server, or nil when linking
// tokens is off.
func (s *Server) githubTokens() linkedGitHubToken {
	if s.secrets == nil || s.store == nil {
		return nil
	}
	return linkedGitHubTokens(s.store, s.secrets)
}

// linkedAccountView is one kind of account on My Account.
type linkedAccountView struct {
	// Available is whether this Machinist lets people link one; Reason says
	// why not.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	Linked    bool   `json:"linked"`
	// SignIn is whether the account signs the member in.
	SignIn   bool       `json:"sign_in"`
	Login    string     `json:"login,omitempty"`
	Name     string     `json:"name,omitempty"`
	Email    string     `json:"email,omitempty"`
	LinkedAt *time.Time `json:"linked_at,omitempty"`
	// Organization is azure_devops.organization, the Azure DevOps
	// organization Machinist signs in to for itself.
	Organization string `json:"organization,omitempty"`
	// Organizations are the Azure DevOps organizations a member linked a
	// token for, and KnownOrganizations those Machinist knows of: its own
	// first, then those of the connected repositories.
	Organizations      []azureOrganizationView `json:"organizations,omitempty"`
	KnownOrganizations []string                `json:"known_organizations,omitempty"`
	// TokenAvailable is whether a GitHub token can be linked; Token whether
	// one is, and TokenEmail the account email it was checked against.
	TokenAvailable bool       `json:"token_available,omitempty"`
	Token          bool       `json:"token,omitempty"`
	TokenEmail     string     `json:"token_email,omitempty"`
	TokenLinkedAt  *time.Time `json:"token_linked_at,omitempty"`
}

// azureOrganizationView is the Azure DevOps account a member linked a token
// for, in one organization.
type azureOrganizationView struct {
	Organization string    `json:"organization"`
	Name         string    `json:"name"`
	Email        string    `json:"email"`
	LinkedAt     time.Time `json:"linked_at"`
}

// signedInMember is the member behind a browser session, or a failure written.
func signedInMember(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	p, ok := principalFromRequest(r)
	if !ok || p.UserID == "" {
		writeError(w, http.StatusForbidden, errors.New("linked accounts belong to members who sign in with an account of their own, not a token"))
		return Principal{}, false
	}
	return p, true
}

func (s *Server) listLinkedAccounts(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := signedInMember(w, r)
	if !ok {
		return
	}
	user, err := s.store.FindUserByIDOrLogin(r.Context(), p.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	accounts, err := s.store.LinkedAccounts(r.Context(), p.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	password, err := s.store.PasswordOf(r.Context(), p.UserID)
	if err != nil && !errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	cfg := s.state().config
	views := map[string]*linkedAccountView{
		"github":       {Available: cfg.Auth.GitHub.Enabled || s.secrets != nil, SignIn: cfg.Auth.GitHub.Enabled, TokenAvailable: s.secrets != nil},
		"microsoft":    {Available: cfg.Auth.Microsoft.Enabled, SignIn: true},
		"auth0":        {Available: cfg.Auth.Auth0.Enabled, SignIn: true},
		"azure_devops": {Available: s.azure != nil && s.secrets != nil},
		"password":     passwordView(password, cfg.Auth.Password.Enabled),
	}
	if !views["github"].Available {
		views["github"].Reason = "Signing in with GitHub is off on this Machinist, and so is linking tokens: an admin sets " + config.SecretKeyEnv + " on the control plane."
	}
	if !cfg.Auth.Microsoft.Enabled {
		views["microsoft"].Reason = "Signing in with Microsoft is off on this Machinist."
	}
	if !cfg.Auth.Auth0.Enabled {
		views["auth0"].Reason = "Signing in with Auth0 is off on this Machinist."
	}
	switch {
	case s.azure == nil:
		views["azure_devops"].Reason = "Azure DevOps is not set up on this Machinist."
	case s.secrets == nil:
		views["azure_devops"].Reason = "An admin turns this on by setting " + config.SecretKeyEnv + " on the control plane."
	}
	if s.azure != nil {
		views["azure_devops"].Organization = s.azure.settings.Organization
		views["azure_devops"].KnownOrganizations = s.azureOrganizations(r.Context())
	}
	if user.GitHubID != "" {
		views["github"].Linked, views["github"].Login = true, user.GitHubLogin
	}
	for _, account := range accounts {
		if account.Provider == tickets.ProviderGitHub {
			linkedAt := account.UpdatedAt
			views["github"].Token, views["github"].TokenEmail, views["github"].TokenLinkedAt = true, account.Email, &linkedAt
			continue
		}
		if account.Provider == tickets.ProviderAzureDevOps {
			view := views["azure_devops"]
			linked := azureOrganizationView{Organization: account.Organization, Name: account.Name, Email: account.Email, LinkedAt: account.UpdatedAt}
			// Machinist's own organization leads, as on the setup page.
			if s.azure != nil && s.azure.home(account.Organization) {
				view.Organizations = append([]azureOrganizationView{linked}, view.Organizations...)
				view.Name, view.Email, view.LinkedAt = account.Name, account.Email, &linked.LinkedAt
			} else {
				view.Organizations = append(view.Organizations, linked)
			}
			view.Linked = true
			continue
		}
		view := views[account.Provider]
		if view == nil {
			continue
		}
		linkedAt := account.CreatedAt
		view.Linked, view.Name, view.Email, view.LinkedAt = true, account.Name, account.Email, &linkedAt
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, views)
}

// linkAzureDevOps links the Azure DevOps identity a member's token signs in
// as, after Azure DevOps accepts the token, and keeps the token sealed for the
// member's jobs.
func (s *Server) linkAzureDevOps(w http.ResponseWriter, r *http.Request, tokenName string) {
	p, ok := signedInMember(w, r)
	if !ok {
		return
	}
	if s.azure == nil {
		writeError(w, http.StatusNotFound, errors.New("azure DevOps is not set up on this Machinist"))
		return
	}
	if s.secrets == nil {
		writeError(w, http.StatusConflict, fmt.Errorf("linking tokens is off: an admin sets %s on the control plane", config.SecretKeyEnv))
		return
	}
	var req struct {
		Token string `json:"token"`
		// Email, when given, is the Azure DevOps account's email address,
		// which the token must sign in as.
		Email string `json:"email"`
		// Organization is the organization the token is for; empty for
		// azure_devops.organization.
		Organization string `json:"organization"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	organization, ok := s.azureOrganization(w, r, req.Organization)
	if !ok {
		return
	}
	token := strings.TrimSpace(req.Token)
	if !validToken(token) {
		writeError(w, http.StatusBadRequest, errors.New("paste a personal access token from Azure DevOps"))
		return
	}
	email, ok := accountEmail(w, req.Email)
	if !ok {
		return
	}
	client := azdo.New(azdo.PAT(token))
	client.BaseURL = s.azure.forge.Client.BaseURL
	identity, err := client.Identity(r.Context(), organization)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("the Azure DevOps organization %s did not accept that token: %w. Make it at https://dev.azure.com/%s/_usersSettings/tokens, signed in as the account you use in %s, with the organization set to %s (or All accessible organizations) and Code (Read & write) and Work Items (Read & write)", organization, err, organization, organization, organization))
		return
	}
	if email != "" && !strings.EqualFold(strings.TrimSpace(identity.Email), email) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("that token signs in to %s as %s, not %s; check you copied the token of the right account", organization, identity.Email, email))
		return
	}
	sealed, err := s.secrets.Seal(token, azurePlace(p.UserID, organization))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	err = s.store.LinkAccount(r.Context(), tickets.LinkedAccount{
		UserID:       p.UserID,
		Provider:     tickets.ProviderAzureDevOps,
		Organization: organization,
		Subject:      identity.ID,
		Name:         identity.Name,
		Email:        identity.Email,
		Secret:       sealed,
	})
	if errors.Is(err, tickets.ErrAccountTaken) {
		writeError(w, http.StatusConflict, fmt.Errorf("that token signs in to %s as %s, who is linked to another member", organization, identity.Name))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.azure.forget()
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "account.linked", actorID, actorName, p.UserID, "succeeded", slog.String("provider", tickets.ProviderAzureDevOps), slog.String("organization", organization), slog.String("account", identity.Email))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, azureOrganizationView{Organization: organization, Name: identity.Name, Email: identity.Email, LinkedAt: s.now()})
}

// validToken reports whether token looks like a pasted access token.
func validToken(token string) bool {
	return token != "" && len(token) <= 512 && !strings.ContainsAny(token, " \t\r\n")
}

// accountEmail reads the optional email address a member says the account
// they link has, or writes why it is not one.
func accountEmail(w http.ResponseWriter, raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", true
	}
	email := tickets.NormalizeEmail(raw)
	if email == "" {
		writeError(w, http.StatusBadRequest, errors.New("that is not an email address; leave it empty to link the token's own account"))
		return "", false
	}
	return email, true
}

// linkGitHubToken keeps a member's GitHub personal access token sealed for
// their jobs, after GitHub says whose it is. A member who has no GitHub
// account linked gets that one linked too.
func (s *Server) linkGitHubToken(w http.ResponseWriter, r *http.Request, tokenName string) {
	p, ok := signedInMember(w, r)
	if !ok {
		return
	}
	if s.secrets == nil {
		writeError(w, http.StatusConflict, fmt.Errorf("linking tokens is off: an admin sets %s on the control plane", config.SecretKeyEnv))
		return
	}
	var req struct {
		Token string `json:"token"`
		// Email, when given, is one of the GitHub account's verified email
		// addresses, which the token must be for.
		Email string `json:"email"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	token := strings.TrimSpace(req.Token)
	if !validToken(token) {
		writeError(w, http.StatusBadRequest, errors.New("paste a personal access token from GitHub"))
		return
	}
	email, ok := accountEmail(w, req.Email)
	if !ok {
		return
	}
	profile, emailsRead, err := s.githubProfile(r.Context(), token)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("GitHub did not accept that token (%w); make one at https://github.com/settings/personal-access-tokens", err))
		return
	}
	if email != "" {
		if !emailsRead {
			writeError(w, http.StatusBadRequest, fmt.Errorf("that token is for @%s, but it may not read the account's email addresses, so Machinist cannot check %s: give it the Email addresses (read) permission, or leave the email empty", profile.Login, email))
			return
		}
		if !slices.Contains(profile.VerifiedEmails, email) {
			writeError(w, http.StatusBadRequest, fmt.Errorf("that token is for @%s, whose verified email addresses on GitHub do not include %s; check you copied the token of the right account", profile.Login, email))
			return
		}
		profile.PrimaryEmail = email
	}
	sealed, err := s.secrets.Seal(token, sealedPlace(p.UserID, tickets.ProviderGitHub))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	_, err = s.store.LinkGitHubToken(r.Context(), p.UserID, profile, sealed)
	switch {
	case errors.Is(err, tickets.ErrAccountTaken):
		writeError(w, http.StatusConflict, fmt.Errorf("that token is for @%s, who is linked to another member", profile.Login))
		return
	case errors.Is(err, tickets.ErrOtherGitHubAccount):
		writeError(w, http.StatusConflict, fmt.Errorf("that token is for @%s: %w", profile.Login, err))
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "account.linked", actorID, actorName, p.UserID, "succeeded", slog.String("provider", tickets.ProviderGitHub), slog.String("account", profile.Login))
	cfg := s.state().config
	now := s.now()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, linkedAccountView{
		Available: true, Linked: true, SignIn: cfg.Auth.GitHub.Enabled, Login: profile.Login, Name: profile.Name,
		TokenAvailable: true, Token: true, TokenEmail: profile.PrimaryEmail, TokenLinkedAt: &now,
	})
}

// unlinkAccount takes one of a member's linked accounts off theirs.
func (s *Server) unlinkAccount(w http.ResponseWriter, r *http.Request, tokenName string) {
	p, ok := signedInMember(w, r)
	if !ok {
		return
	}
	var err error
	provider := r.PathValue("provider")
	switch provider {
	case "github":
		err = s.store.UnlinkGitHub(r.Context(), p.UserID)
	case "github-token":
		provider = "github_token"
		err = s.store.UnlinkAccount(r.Context(), p.UserID, tickets.ProviderGitHub)
	case "password":
		err = s.store.RemovePassword(r.Context(), p.UserID)
	case "microsoft":
		err = s.store.UnlinkAccount(r.Context(), p.UserID, tickets.ProviderMicrosoft)
	case "auth0":
		err = s.store.UnlinkAccount(r.Context(), p.UserID, tickets.ProviderAuth0)
	case "azure-devops":
		// ?organization= unlinks one organization's token; without it, all.
		provider = tickets.ProviderAzureDevOps
		if organization := strings.TrimSpace(r.URL.Query().Get("organization")); organization != "" {
			err = s.store.UnlinkAzureDevOps(r.Context(), p.UserID, organization)
		} else {
			err = s.store.UnlinkAccount(r.Context(), p.UserID, provider)
		}
		if err == nil && s.azure != nil {
			s.azure.forget()
		}
	default:
		writeError(w, http.StatusNotFound, errors.New("no such kind of account; use github, github-token, password, microsoft, auth0 or azure-devops"))
		return
	}
	switch {
	case errors.Is(err, tickets.ErrNotFound):
		writeError(w, http.StatusNotFound, errors.New("no account of that kind is linked"))
		return
	case errors.Is(err, tickets.ErrLastSignIn):
		writeError(w, http.StatusConflict, err)
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "account.unlinked", actorID, actorName, p.UserID, "succeeded", slog.String("provider", provider))
	w.WriteHeader(http.StatusNoContent)
}

// linkTarget is the member a sign-in handshake links an account to: the
// signed-in member, when the request asks to link. ok is false, with the
// browser sent on, when it asks to link but no member is signed in.
func (s *Server) linkTarget(w http.ResponseWriter, r *http.Request) (userID string, ok bool) {
	if r.URL.Query().Get("link") != "1" {
		return "", true
	}
	p, _, err := s.authenticateRequest(r)
	if err != nil || p.UserID == "" {
		http.Redirect(w, r, "/#/sign-in", http.StatusFound)
		return "", false
	}
	return p.UserID, true
}

// linkedBy reports whether the browser finishing a linking handshake is still
// signed in as the member who started it.
func (s *Server) linkedBy(r *http.Request, userID string) bool {
	p, _, err := s.authenticateRequest(r)
	return err == nil && p.UserID == userID
}

// finishLink sends the browser back to My Account after linking an account.
func (s *Server) finishLink(w http.ResponseWriter, r *http.Request, provider, userID string, err error) {
	if err != nil {
		reason := "link_failed"
		switch {
		case errors.Is(err, tickets.ErrAccountTaken):
			reason = "account_taken"
		case errors.Is(err, tickets.ErrAlreadyLinked):
			reason = "already_linked"
		}
		s.audit(r, "account.link_denied", userID, "", userID, "denied", slog.String("provider", provider), slog.String("reason", reason))
		http.Redirect(w, r, "/#/settings/account?error="+reason, http.StatusFound)
		return
	}
	s.audit(r, "account.linked", userID, "", userID, "succeeded", slog.String("provider", provider))
	http.Redirect(w, r, "/#/settings/account?linked="+provider, http.StatusFound)
}
