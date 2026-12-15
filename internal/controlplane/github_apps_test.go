package controlplane

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/engine"
	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/githubapp"
	"github.com/owainlewis/machinist/internal/tickets"
)

// installedApp is a GitHub App, installed on the repositories in installed, that
// hands out tokens named after itself.
func installedApp(t *testing.T, name string, installed ...string) *githubapp.App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/"):
			repository := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/repos/"), "/installation")
			for _, listed := range installed {
				if listed == repository {
					_ = json.NewEncoder(w).Encode(map[string]int64{"id": 1})
					return
				}
			}
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/access_tokens"):
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "ghs_" + name, "expires_at": time.Now().Add(time.Hour)})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return githubapp.New(1, key).WithBaseURL(server.URL, server.Client())
}

func appsFor(shared *githubapp.App, people ...*userApp) *githubApps {
	apps := newGitHubApps(shared, people, nil, nil)
	if apps != nil {
		apps.login = func(_ context.Context, userID string) (string, error) {
			logins := map[string]string{"user-alice": "alice", "user-bob": "bob", "user-email": ""}
			login, ok := logins[userID]
			if !ok {
				return "", tickets.ErrNotFound
			}
			return login, nil
		}
	}
	return apps
}

func TestAJobOfSomeoneWithTheirOwnAppUsesIt(t *testing.T) {
	apps := appsFor(installedApp(t, "shared", "org/repo", "alice/repo"), &userApp{login: "Alice", app: installedApp(t, "alice", "alice/repo", "org/repo")})
	for _, test := range []struct{ owner, repository, want string }{
		{"user-alice", "alice/repo", "ghs_alice"},
		{"user-alice", "org/repo", "ghs_alice"},
		{"user-bob", "org/repo", "ghs_shared"},
		{"", "org/repo", "ghs_shared"},
		{"user-email", "org/repo", "ghs_shared"},
		{"user-gone", "org/repo", "ghs_shared"},
	} {
		token, err := apps.token(t.Context(), test.owner, test.repository)
		if err != nil || token != test.want {
			t.Fatalf("%s on %s: token = %q, err = %v, want %q", test.owner, test.repository, token, err, test.want)
		}
		cached, err := apps.cachedToken(ghclient.ForOwner(t.Context(), test.owner), test.repository)
		if err != nil || cached != test.want {
			t.Fatalf("%s on %s: control plane token = %q, err = %v, want %q", test.owner, test.repository, cached, err, test.want)
		}
	}
}

// Someone's own app is the only one that acts for their jobs: where it is not
// installed, the job fails rather than act as the shared app.
func TestAJobFailsWhereItsOwnersAppIsNotInstalled(t *testing.T) {
	apps := appsFor(installedApp(t, "shared", "org/repo"), &userApp{login: "alice", app: installedApp(t, "alice", "alice/repo")})
	token, err := apps.token(t.Context(), "user-alice", "org/repo")
	if err == nil || token != "" || !strings.Contains(err.Error(), "alice's GitHub App (github.user_apps.alice)") || !strings.Contains(err.Error(), "not installed on org/repo") {
		t.Fatalf("token = %q, err = %v", token, err)
	}
	if _, err := apps.cachedToken(ghclient.ForOwner(t.Context(), "user-alice"), "org/repo"); err == nil {
		t.Fatal("the control plane acted for alice's job as the shared app")
	}
}

func TestAJobNoAppServesUsesTheRunnersToken(t *testing.T) {
	apps := appsFor(nil, &userApp{login: "alice", app: installedApp(t, "alice", "alice/repo")})
	if _, err := apps.token(t.Context(), "user-bob", "org/repo"); !errors.Is(err, engine.ErrNoGitHubApp) {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := apps.identity(t.Context(), "user-bob", "org/repo"); !errors.Is(err, engine.ErrNoGitHubApp) {
		t.Fatalf("identity err = %v", err)
	}
	if token, err := apps.cachedToken(t.Context(), "org/repo"); token != "" || err != nil {
		t.Fatalf("control plane token = %q, err = %v", token, err)
	}
	if token, err := apps.token(t.Context(), "user-alice", "alice/repo"); token != "ghs_alice" || err != nil {
		t.Fatalf("alice's token = %q, err = %v", token, err)
	}
}

func TestNoAppsMeansNothingToPickFrom(t *testing.T) {
	if apps := newGitHubApps(nil, nil, nil, nil); apps != nil {
		t.Fatalf("apps = %+v", apps)
	}
}

func TestDiffUserAppsNamesWhoseAppChanged(t *testing.T) {
	prev := []*userApp{{login: "alice", id: 1}, {login: "bob", id: 2}, {login: "carol", id: 3}}
	next := []*userApp{{login: "Alice", id: 1}, {login: "bob", id: 2, keyHash: [32]byte{1}}, {login: "dave", id: 4}}
	if got := diffUserApps(prev, next); got != "github.user_apps: bob updated, dave added, carol removed" {
		t.Fatalf("diff = %q", got)
	}
	if got := diffUserApps(prev, prev); got != "" {
		t.Fatalf("diff = %q", got)
	}
}

func TestNewLoadsUserAppsWithoutASharedApp(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "config.yaml")
	body := "github:\n  handle: machinist-bot\n  user_apps:\n    alice:\n      id: 9\n      private_key_file: " + writeAppKey(t) + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	server, err := New(loaded, nil, testFactory(), "v", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if server.engine.GitHubToken == nil || server.engine.Identity == nil {
		t.Fatal("alice's jobs get no token from her app")
	}
	if len(server.userApps) != 1 || server.userApps[0].login != "alice" || server.userApps[0].id != 9 {
		t.Fatalf("user apps = %+v", server.userApps)
	}
	if token, err := server.engine.GitHubToken(t.Context(), "", "org/repo"); !errors.Is(err, engine.ErrNoGitHubApp) || token != "" {
		t.Fatalf("a job of no one's: token = %q, err = %v", token, err)
	}
}

func TestNewRejectsAUserAppItCannotUse(t *testing.T) {
	directory := t.TempDir()
	key := filepath.Join(directory, "alice.pem")
	if err := os.WriteFile(key, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "config.yaml")
	if err := os.WriteFile(path, []byte("github:\n  handle: machinist-bot\n  user_apps:\n    alice:\n      id: 9\n      private_key_file: alice.pem\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(loaded, nil, testFactory(), "v", io.Discard); err == nil || !strings.Contains(err.Error(), "github.user_apps.alice") {
		t.Fatalf("error = %v", err)
	}
}
