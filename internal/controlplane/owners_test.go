package controlplane

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

func TestPeopleMakeAndManageTheirOwnRunners(t *testing.T) {
	of := newOAuthFixture(t, "github:boss")
	dev, devCookie := of.createUserWithSession(t, 2, "dev", "dev@team.example", tickets.UserRoleMember)
	_, otherCookie := of.createUserWithSession(t, 3, "other", "other@team.example", tickets.UserRoleMember)
	_, viewerCookie := of.createUserWithSession(t, 4, "obs", "obs@team.example", tickets.UserRoleViewer)

	rec := of.doReq(http.MethodPost, "/api/v1/me/runners", devCookie, "", map[string]any{"name": "dev-laptop", "shareable": true})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: status %d: %s", rec.Code, rec.Body)
	}
	var created CreatedRunner
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Token == "" || created.Name != "dev-laptop" || created.ControlPlane == "" || len(created.Runners) != 1 || !created.Runners[0].Shareable {
		t.Fatalf("created = %+v", created)
	}
	if created.RunnerImage != "" {
		t.Fatalf("runner image = %q with no server.runner_image", created.RunnerImage)
	}
	if owner, err := of.store.RunnerOwnership(t.Context(), "dev-laptop"); err != nil || owner != (tickets.RunnerOwner{UserID: dev.ID, Shareable: true}) {
		t.Fatalf("ownership = %+v, %v", owner, err)
	}
	// The token works as a runner token.
	if auth, err := of.store.Authenticate(t.Context(), created.Token); err != nil || auth.Role != tickets.RoleRunner {
		t.Fatalf("authenticate = %+v, %v", auth, err)
	}

	// Names are unique, and must be safe.
	if rec := of.doReq(http.MethodPost, "/api/v1/me/runners", otherCookie, "", map[string]any{"name": "dev-laptop"}); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name: status %d", rec.Code)
	}
	if rec := of.doReq(http.MethodPost, "/api/v1/me/runners", devCookie, "", map[string]any{"name": "../etc"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad name: status %d", rec.Code)
	}

	// A viewer cannot make a runner, and nor can a token: runners are people's.
	if rec := of.doReq(http.MethodPost, "/api/v1/me/runners", viewerCookie, "", map[string]any{"name": "obs-pc"}); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer: status %d", rec.Code)
	}
	runTok, err := of.store.CreateScopedToken(t.Context(), "ci-run", tickets.RoleOperator, tickets.ScopeRun)
	if err != nil {
		t.Fatal(err)
	}
	if rec := of.doReq(http.MethodPost, "/api/v1/me/runners", nil, runTok, map[string]any{"name": "ci-pc"}); rec.Code != http.StatusForbidden {
		t.Fatalf("token: status %d", rec.Code)
	}

	// Someone else's runner looks like no runner at all.
	if rec := of.doReq(http.MethodPatch, "/api/v1/me/runners/dev-laptop", otherCookie, "", map[string]any{"shareable": false}); rec.Code != http.StatusNotFound {
		t.Fatalf("other's patch: status %d", rec.Code)
	}
	if rec := of.doReq(http.MethodDelete, "/api/v1/me/runners/dev-laptop", otherCookie, "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("other's delete: status %d", rec.Code)
	}
	if rec := of.doReq(http.MethodGet, "/api/v1/me/runners", otherCookie, "", nil); rec.Code != http.StatusOK || rec.Body.String() != "{\"runners\":[]}\n" {
		t.Fatalf("other's list: status %d: %s", rec.Code, rec.Body)
	}

	// The owner turns sharing off, then removes the runner.
	if rec := of.doReq(http.MethodPatch, "/api/v1/me/runners/dev-laptop", devCookie, "", map[string]any{"shareable": false}); rec.Code != http.StatusOK {
		t.Fatalf("patch: status %d: %s", rec.Code, rec.Body)
	}
	if owner, _ := of.store.RunnerOwnership(t.Context(), "dev-laptop"); owner.Shareable {
		t.Fatal("still shareable")
	}
	if rec := of.doReq(http.MethodDelete, "/api/v1/me/runners/dev-laptop", devCookie, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("delete: status %d: %s", rec.Code, rec.Body)
	}
	if _, err := of.store.Authenticate(t.Context(), created.Token); err == nil {
		t.Fatal("the removed runner's token still works")
	}
}

func TestJobsBelongToWhoeverStartedThem(t *testing.T) {
	of := newOAuthFixture(t, "github:boss")
	if err := of.store.AddRepository(t.Context(), "owner/repo", "boss"); err != nil {
		t.Fatal(err)
	}
	giveProject(t, of.store, "owner/repo")
	dev, devCookie := of.createUserWithSession(t, 2, "dev", "dev@team.example", tickets.UserRoleMember)
	of.gh.setIdentity(1, "boss", "Boss", "https://avatars.githubusercontent.com/u/1", []map[string]any{{"email": "boss@team.example", "primary": true, "verified": true}})
	_, adminCookie := of.doOAuthLogin(t, "/", nil)
	boss, err := of.store.FindUserByIDOrLogin(t.Context(), "boss")
	if err != nil {
		t.Fatal(err)
	}

	run := func(cookie *http.Cookie, bearer, key string) tickets.Ticket {
		t.Helper()
		rec := of.doReq(http.MethodPost, "/machinist/run", cookie, bearer, map[string]any{"key": key, "preset": "default", "vars": map[string]string{"repo": "owner/repo"}, "prompt": "hi"})
		if rec.Code != http.StatusCreated {
			t.Fatalf("run %s: status %d: %s", key, rec.Code, rec.Body)
		}
		ticket, err := of.store.TicketBySourceKey(t.Context(), "run:"+key)
		if err != nil {
			t.Fatal(err)
		}
		return ticket
	}
	if got := run(devCookie, "", "dev-job").OwnerUserID; got != dev.ID {
		t.Fatalf("dev's job owner = %q, want %q", got, dev.ID)
	}

	// An API token the admin makes in the web app acts for the admin.
	rec := of.doReq(http.MethodPost, "/api/v1/tokens", adminCookie, "", map[string]any{"name": "boss-api", "role": "operator", "scope": "run"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create token: status %d: %s", rec.Code, rec.Body)
	}
	var token CreatedToken
	if err := json.Unmarshal(rec.Body.Bytes(), &token); err != nil {
		t.Fatal(err)
	}
	if got := run(nil, token.Token, "api-job").OwnerUserID; got != boss.ID {
		t.Fatalf("api job owner = %q, want %q", got, boss.ID)
	}

	// A token made with the CLI belongs to no one.
	cliTok, err := of.store.CreateScopedToken(t.Context(), "cli-run", tickets.RoleOperator, tickets.ScopeRun)
	if err != nil {
		t.Fatal(err)
	}
	if got := run(nil, cliTok, "cli-job").OwnerUserID; got != "" {
		t.Fatalf("cli job owner = %q, want none", got)
	}
}

// Queued runs that only a particular person's runner, or a shared one, may
// take say so on the Runners page.
func TestQueuedRunsSayWhoseRunnerTheyWaitFor(t *testing.T) {
	setup := func(t *testing.T, online ...string) *fixture {
		t.Helper()
		f := newFixture(t)
		if _, err := f.store.CreateOwnedToken(t.Context(), tickets.NewToken{Name: "alice-pc", Role: tickets.RoleRunner, OwnerUserID: "usr_alice"}); err != nil {
			t.Fatal(err)
		}
		for index, owner := range []string{"usr_alice", "usr_carol", ""} {
			if _, _, err := f.store.CreateTicket(t.Context(), tickets.NewTicket{Source: "api", Repo: "owner/repo", Title: "job", Body: "Do it", Agent: "default", CreatedBy: "someone", OwnerUserID: owner, SourceKey: "job-" + string(rune('a'+index))}); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.server.engine.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, name := range online {
			if err := f.store.RecordRunner(t.Context(), name, "local", []string{protocol.StepsHarness}, nil, 1, true, nil); err != nil {
				t.Fatal(err)
			}
		}
		return f
	}
	blocked := func(t *testing.T, f *fixture) []tickets.HarnessWait {
		t.Helper()
		response, body := f.call(t, http.MethodGet, "/api/v1/runners", f.token, nil)
		var fleet struct {
			Queue tickets.Queue `json:"queue"`
		}
		if response.StatusCode != http.StatusOK || json.Unmarshal(body, &fleet) != nil {
			t.Fatalf("%d: %s", response.StatusCode, body)
		}
		return fleet.Queue.Blocked
	}

	// Only a shared runner is online: Alice's job waits for her own runner.
	// Alice has no account here, so her ID stands in for a login.
	got := blocked(t, setup(t, "laptop"))
	if len(got) != 1 || got[0].Owner != "usr_alice" || got[0].Waiting != 1 {
		t.Fatalf("blocked = %+v, want 1 waiting for usr_alice's runner", got)
	}

	// Only Alice's private runner is online: Carol's job and the job no one
	// started wait for a shared runner.
	got = blocked(t, setup(t, "alice-pc"))
	if len(got) != 1 || !got[0].Shared || got[0].Waiting != 2 {
		t.Fatalf("blocked = %+v, want 2 waiting for a shared runner", got)
	}
}
