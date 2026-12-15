package controlplane

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/tickets"
)

func TestAProjectsImageIsSetKeptAndCleared(t *testing.T) {
	f := newFixture(t)
	f.connectBare("owner/engine")
	response, body := f.call(t, http.MethodPost, "/api/v1/projects", f.token, map[string]string{"name": "Engine", "repo": "owner/engine", "image": " registry.example.com/team/rust:1.92 "})
	project := decodeProject(t, body)
	if response.StatusCode != http.StatusCreated || project.Image != "registry.example.com/team/rust:1.92" {
		t.Fatalf("status = %d, project = %+v", response.StatusCode, project)
	}
	path := "/api/v1/projects/" + project.ID

	// A PATCH that leaves the image out keeps it, as older clients send.
	response, body = f.call(t, http.MethodPatch, path, f.token, map[string]string{"name": "Renamed"})
	if kept := decodeProject(t, body); response.StatusCode != http.StatusOK || kept.Image != project.Image {
		t.Fatalf("status = %d, project = %+v", response.StatusCode, kept)
	}
	response, body = f.call(t, http.MethodPatch, path, f.token, map[string]string{"name": "Renamed", "image": "registry.example.com/team/rust:1.93"})
	if changed := decodeProject(t, body); response.StatusCode != http.StatusOK || changed.Image != "registry.example.com/team/rust:1.93" {
		t.Fatalf("status = %d, project = %+v", response.StatusCode, changed)
	}
	for _, bad := range []string{"--privileged", "rust 1.92", "rust;id"} {
		response, body = f.call(t, http.MethodPatch, path, f.token, map[string]string{"name": "Renamed", "image": bad})
		if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "invalid image") {
			t.Fatalf("image %q: status = %d: %s", bad, response.StatusCode, body)
		}
	}
	response, body = f.call(t, http.MethodPatch, path, f.token, map[string]string{"name": "Renamed", "image": ""})
	if cleared := decodeProject(t, body); response.StatusCode != http.StatusOK || cleared.Image != "" {
		t.Fatalf("status = %d, project = %+v", response.StatusCode, cleared)
	}
}

// A job in a project with an image waits, and says so, until a runner that
// allows the image asks for work; that runner gets it with the image.
func TestAJobWaitsForARunnerThatAllowsItsProjectsImage(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	project := f.project(t, "owner/repo")
	const image = "registry.example.com/team/rust:1.92"
	if _, err := f.store.UpdateProject(t.Context(), project.ID, project.Name, "", image); err != nil {
		t.Fatal(err)
	}
	ticket, _, err := f.store.CreateTicket(t.Context(), tickets.NewTicket{Source: "api", Repo: "owner/repo", ProjectID: project.ID, Title: "T", Body: "Do it", Agent: "default", CreatedBy: "alice", SourceKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.server.engine.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}

	poll := func(images []string) (*http.Response, []byte) {
		t.Helper()
		return f.call(t, http.MethodPost, "/api/v1/runners/poll", f.token, protocol.PollRequest{Harnesses: []string{protocol.StepsHarness}, Images: images})
	}
	if response, body := poll(nil); response.StatusCode != http.StatusNoContent {
		t.Fatalf("a runner that allows no image: %d: %s", response.StatusCode, body)
	}

	response, body := f.call(t, http.MethodGet, "/api/v1/runners", f.token, nil)
	var fleet struct {
		Queue tickets.Queue `json:"queue"`
	}
	if response.StatusCode != http.StatusOK || json.Unmarshal(body, &fleet) != nil {
		t.Fatalf("%d: %s", response.StatusCode, body)
	}
	if len(fleet.Queue.Blocked) != 1 || !slices.Equal(fleet.Queue.Blocked[0].Images, []string{image}) || fleet.Queue.Blocked[0].Waiting != 1 {
		t.Fatalf("blocked = %+v", fleet.Queue.Blocked)
	}
	response, body = f.call(t, http.MethodGet, "/api/v1/tickets/"+ticket.ID, f.token, nil)
	var detail struct {
		WaitingForImages []string `json:"waiting_for_images"`
	}
	if response.StatusCode != http.StatusOK || json.Unmarshal(body, &detail) != nil || !slices.Equal(detail.WaitingForImages, []string{image}) {
		t.Fatalf("%d: %s", response.StatusCode, body)
	}

	if response, body := poll([]string{"bad pattern"}); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("an invalid pattern: %d: %s", response.StatusCode, body)
	}
	response, body = poll([]string{"registry.example.com/team/*"})
	var run runner.RunRequest
	if response.StatusCode != http.StatusOK || json.Unmarshal(body, &run) != nil || run.TicketID != ticket.ID || run.Image != image {
		t.Fatalf("%d: %s", response.StatusCode, body)
	}
	runners, _, err := f.store.Fleet(t.Context())
	if err != nil || len(runners) != 1 || !slices.Equal(runners[0].Images, []string{"registry.example.com/team/*"}) {
		t.Fatalf("runners = %+v, err %v", runners, err)
	}
}
