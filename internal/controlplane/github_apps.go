package controlplane

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/engine"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/githubapp"
	"github.com/owainlewis/machinist/internal/tickets"
)

// userApp is a GitHub App a person brought for their own jobs, from
// github.user_apps.
type userApp struct {
	// login is the GitHub login as config.yaml spells it.
	login   string
	id      int64
	app     *githubapp.App
	keyHash [32]byte
}

// loadUserApps loads every app in github.user_apps, sorted by login.
func loadUserApps(machinistConfig config.Config) ([]*userApp, error) {
	logins := slices.SortedFunc(maps.Keys(machinistConfig.GitHub.UserApps), func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	apps := make([]*userApp, 0, len(logins))
	for _, login := range logins {
		settings := machinistConfig.GitHub.UserApps[login]
		body, err := os.ReadFile(settings.PrivateKeyFile)
		if err != nil {
			return nil, fmt.Errorf("github.user_apps.%s: read the GitHub App private key: %w", login, err)
		}
		app, err := githubapp.Load(settings.ID, settings.PrivateKeyFile)
		if err != nil {
			return nil, fmt.Errorf("github.user_apps.%s: %w", login, err)
		}
		apps = append(apps, &userApp{login: login, id: settings.ID, app: app, keyHash: sha256.Sum256(body)})
	}
	return apps, nil
}

// checkTokenLifetime refuses a factory with a step that could outlast a
// GitHub App token, when any app makes the tokens.
func checkTokenLifetime(machinistConfig config.Config, loaded *factory.Factory) error {
	if machinistConfig.GitHub.App == nil && len(machinistConfig.GitHub.UserApps) == 0 {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(loaded.Presets)) {
		if err := stepsFitInAToken(name, loaded.Presets[name], machinistConfig.Server.RunDeadline()); err != nil {
			return err
		}
	}
	return nil
}

// githubActor is what acts on GitHub for a job: a GitHub App, or a member's
// own token.
type githubActor interface {
	Token(ctx context.Context, repository string) (string, error)
	CachedToken(ctx context.Context, repository string) (string, error)
	Identity(ctx context.Context) (githubapp.Identity, error)
}

// personalToken is a personal access token a member linked on My Account. It
// acts as their own GitHub account, on every repository it reaches.
type personalToken struct {
	value string
	login string
	// id is the account's numeric GitHub ID.
	id string
}

func (p personalToken) Token(context.Context, string) (string, error)       { return p.value, nil }
func (p personalToken) CachedToken(context.Context, string) (string, error) { return p.value, nil }

// Identity is the account's own: GitHub ties commits to it by its noreply
// address.
func (p personalToken) Identity(context.Context) (githubapp.Identity, error) {
	return githubapp.Identity{Slug: p.login, Name: p.login, Email: p.id + "+" + p.login + "@users.noreply.github.com"}, nil
}

// linkedGitHubToken returns the GitHub token a member linked, or nil.
type linkedGitHubToken func(ctx context.Context, userID string) (*personalToken, error)

// githubApps picks what acts on GitHub for a job. A job whose owner linked a
// token of their own on My Account uses it; else one whose owner brought an
// app of their own uses that app alone, and fails where it is not installed.
// Every other job uses the shared github.app, if there is one.
type githubApps struct {
	shared *githubapp.App
	// people are the apps in github.user_apps, by lower-case login.
	people map[string]*userApp
	// login returns the GitHub login of a Machinist user.
	login func(ctx context.Context, userID string) (string, error)
	// linked returns the token a member linked; nil when linking tokens is
	// off.
	linked linkedGitHubToken
}

func newGitHubApps(shared *githubapp.App, people []*userApp, store *tickets.Store, linked linkedGitHubToken) *githubApps {
	if shared == nil && len(people) == 0 && linked == nil {
		return nil
	}
	apps := &githubApps{shared: shared, people: make(map[string]*userApp, len(people)), linked: linked}
	for _, person := range people {
		apps.people[strings.ToLower(person.login)] = person
	}
	if store != nil {
		apps.login = store.UserLogin
	}
	return apps
}

// forOwner returns what acts for a job owned by owner (empty for no one), and
// says whose it is for errors: "" for the shared app. It returns nil when
// nothing acts for the job.
func (a *githubApps) forOwner(ctx context.Context, owner string) (githubActor, string, error) {
	if owner != "" && a.linked != nil {
		token, err := a.linked(ctx, owner)
		if err != nil {
			return nil, "", fmt.Errorf("read the job owner's linked GitHub token: %w", err)
		}
		if token != nil {
			return *token, "@" + token.login + "'s linked GitHub token", nil
		}
	}
	if owner != "" && len(a.people) > 0 && a.login != nil {
		login, err := a.login(ctx, owner)
		if err != nil && !errors.Is(err, tickets.ErrNotFound) {
			return nil, "", fmt.Errorf("look up the job owner's GitHub login: %w", err)
		}
		if person, ok := a.people[strings.ToLower(login)]; ok && login != "" {
			return person.app, fmt.Sprintf("%s's GitHub App (github.user_apps.%s)", person.login, person.login), nil
		}
	}
	if a.shared == nil {
		return nil, "", nil
	}
	return a.shared, "", nil
}

// token makes a new token for a run, as engine.TokenMinter.
func (a *githubApps) token(ctx context.Context, owner, repository string) (string, error) {
	actor, whose, err := a.forOwner(ctx, owner)
	if err != nil {
		return "", err
	}
	if actor == nil {
		return "", engine.ErrNoGitHubApp
	}
	token, err := actor.Token(ctx, repository)
	if err != nil && whose != "" {
		return "", fmt.Errorf("%s: %w", whose, err)
	}
	return token, err
}

// identity is the account a job's runs commit as, as engine.IdentityFinder.
func (a *githubApps) identity(ctx context.Context, owner, _ string) (string, string, error) {
	actor, whose, err := a.forOwner(ctx, owner)
	if err != nil {
		return "", "", err
	}
	if actor == nil {
		return "", "", engine.ErrNoGitHubApp
	}
	found, err := actor.Identity(ctx)
	if err != nil && whose != "" {
		return "", "", fmt.Errorf("%s: %w", whose, err)
	}
	return found.Name, found.Email, err
}

// cachedToken is the token for the control plane's own GitHub calls, made for
// the job owner ghclient.ForOwner put in ctx. It is "" when nothing acts for
// the call, and the control plane then uses its own GH_TOKEN.
func (a *githubApps) cachedToken(ctx context.Context, repository string) (string, error) {
	actor, whose, err := a.forOwner(ctx, ghclient.OwnerOf(ctx))
	if err != nil || actor == nil {
		return "", err
	}
	token, err := actor.CachedToken(ctx, repository)
	if err != nil && whose != "" {
		return "", fmt.Errorf("%s: %w", whose, err)
	}
	return token, err
}

// diffUserApps names the people whose apps were added, changed or removed.
func diffUserApps(prev, next []*userApp) string {
	before := map[string]*userApp{}
	for _, person := range prev {
		before[strings.ToLower(person.login)] = person
	}
	var parts []string
	for _, person := range next {
		key := strings.ToLower(person.login)
		old, ok := before[key]
		delete(before, key)
		switch {
		case !ok:
			parts = append(parts, person.login+" added")
		case old.id != person.id || old.keyHash != person.keyHash:
			parts = append(parts, person.login+" updated")
		}
	}
	for _, key := range slices.Sorted(maps.Keys(before)) {
		parts = append(parts, before[key].login+" removed")
	}
	if len(parts) == 0 {
		return ""
	}
	return "github.user_apps: " + strings.Join(parts, ", ")
}
