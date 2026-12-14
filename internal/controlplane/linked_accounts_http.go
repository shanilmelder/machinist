package controlplane

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/config"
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

// linkedAzureTokens returns the Azure DevOps token a member linked, or nil.
func linkedAzureTokens(store *tickets.Store, box *secretbox.Box) func(context.Context, string) (azdo.Credentials, error) {
	return func(ctx context.Context, userID string) (azdo.Credentials, error) {
		account, err := store.LinkedAccountOf(ctx, userID, tickets.ProviderAzureDevOps)
		if errors.Is(err, tickets.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		token, err := box.Open(account.Secret, sealedPlace(userID, tickets.ProviderAzureDevOps))
		if err != nil {
			return nil, fmt.Errorf("%w; was %s changed? The owner links their token again on My Account", err, config.SecretKeyEnv)
		}
		return azdo.PAT(token), nil
	}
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
	// Organization is the Azure DevOps organization a token must reach.
	Organization string `json:"organization,omitempty"`
}

// signedInMember is the member behind a browser session, or a failure written.
func signedInMember(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	p, ok := principalFromRequest(r)
	if !ok || p.UserID == "" {
		writeError(w, http.StatusForbidden, errors.New("linked accounts belong to members who sign in with GitHub or Microsoft"))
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
	cfg := s.state().config
	views := map[string]*linkedAccountView{
		"github":       {Available: cfg.Auth.GitHub.Enabled, SignIn: true},
		"microsoft":    {Available: cfg.Auth.Microsoft.Enabled, SignIn: true},
		"azure_devops": {Available: s.azure != nil && s.secrets != nil},
	}
	if !cfg.Auth.GitHub.Enabled {
		views["github"].Reason = "Signing in with GitHub is off on this Machinist."
	}
	if !cfg.Auth.Microsoft.Enabled {
		views["microsoft"].Reason = "Signing in with Microsoft is off on this Machinist."
	}
	switch {
	case s.azure == nil:
		views["azure_devops"].Reason = "Azure DevOps is not set up on this Machinist."
	case s.secrets == nil:
		views["azure_devops"].Reason = "An admin turns this on by setting " + config.SecretKeyEnv + " on the control plane."
	}
	if s.azure != nil {
		views["azure_devops"].Organization = s.azure.settings.Organization
	}
	if user.GitHubID != "" {
		views["github"].Linked, views["github"].Login = true, user.GitHubLogin
	}
	for _, account := range accounts {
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
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	token := strings.TrimSpace(req.Token)
	if token == "" || len(token) > 512 || strings.ContainsAny(token, " \t\r\n") {
		writeError(w, http.StatusBadRequest, errors.New("paste a personal access token from Azure DevOps"))
		return
	}
	organization := s.azure.settings.Organization
	client := azdo.New(azdo.PAT(token))
	client.BaseURL = s.azure.forge.Client.BaseURL
	identity, err := client.Identity(r.Context(), organization)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("%s did not accept that token: %w. Make one at https://dev.azure.com/%s/_usersSettings/tokens with Code (Read & write) and Work Items (Read & write)", organization, err, organization))
		return
	}
	sealed, err := s.secrets.Seal(token, sealedPlace(p.UserID, tickets.ProviderAzureDevOps))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	err = s.store.LinkAccount(r.Context(), tickets.LinkedAccount{
		UserID:   p.UserID,
		Provider: tickets.ProviderAzureDevOps,
		Subject:  identity.ID,
		Name:     identity.Name,
		Email:    identity.Email,
		Secret:   sealed,
	})
	if errors.Is(err, tickets.ErrAccountTaken) {
		writeError(w, http.StatusConflict, fmt.Errorf("that token signs in as %s, who is linked to another member", identity.Name))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.azure.forget()
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "account.linked", actorID, actorName, p.UserID, "succeeded", slog.String("provider", tickets.ProviderAzureDevOps), slog.String("account", identity.Email))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, linkedAccountView{Available: true, Linked: true, Name: identity.Name, Email: identity.Email, Organization: organization})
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
	case "microsoft":
		err = s.store.UnlinkAccount(r.Context(), p.UserID, tickets.ProviderMicrosoft)
	case "azure-devops":
		provider = tickets.ProviderAzureDevOps
		err = s.store.UnlinkAccount(r.Context(), p.UserID, provider)
		if err == nil && s.azure != nil {
			s.azure.forget()
		}
	default:
		writeError(w, http.StatusNotFound, errors.New("no such kind of account; use github, microsoft or azure-devops"))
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
