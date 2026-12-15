package engine

import (
	"slices"
	"testing"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/tickets"
)

// A job whose project names an image goes only to a runner that allows that
// image, and the run carries it. Other projects' jobs go anywhere, in the
// runner's own image.
func TestAProjectsImageGoesOnlyToARunnerThatAllowsIt(t *testing.T) {
	e := newEngine(t)
	project, err := e.Store.CreateProject(t.Context(), tickets.NewProject{Name: "Engine", Repo: "owner/engine", Image: "registry.example.com/team/rust:1.92"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{
		Source: "api", Repo: "owner/engine", ProjectID: project.ID, Title: "rust", Body: "Do it", Agent: "default", CreatedBy: "alice", SourceKey: "rust",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	harnesses := []string{protocol.StepsHarness, "claude"}
	for name, images := range map[string][]string{
		"local":         nil,
		"other-team":    {"registry.example.com/other/*"},
		"exact-but-tag": {"registry.example.com/team/rust:1.91"},
	} {
		if request, err := e.Assign(t.Context(), name, tickets.RunnerOwner{}, harnesses, nil, true, protocol.Features, images); err != nil || request != nil {
			t.Fatalf("runner %s allowing %v got %+v, err %v, want nothing", name, images, request, err)
		}
	}
	request, err := e.Assign(t.Context(), "docker", tickets.RunnerOwner{}, harnesses, nil, true, protocol.Features, []string{"registry.example.com/team/*"})
	if err != nil || request == nil {
		t.Fatalf("a runner that allows the image got %+v, err %v", request, err)
	}
	if request.Image != "registry.example.com/team/rust:1.92" {
		t.Fatalf("request image = %q", request.Image)
	}

	plain := newTicket(t, e, "api")
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	request, err = e.Assign(t.Context(), "local", tickets.RunnerOwner{}, harnesses, nil, true, protocol.Features, nil)
	if err != nil || request == nil || request.TicketID != plain.ID {
		t.Fatalf("a job with no image got %+v, err %v", request, err)
	}
	if request.Image != "" {
		t.Fatalf("a job with no image runs in %q", request.Image)
	}
}

// A job goes only to a runner that allows every image it needs: its
// pipeline's, which takes the place of its project's, and those its steps and
// their services name.
func TestAJobGoesOnlyToARunnerThatAllowsEveryImageItNeeds(t *testing.T) {
	e := newEngine(t)
	preset := factory.Preset{Name: "default", Image: "registry.example.com/team/node:22", Steps: []runner.Step{
		{Name: "backend", Run: "dotnet test", Image: "registry.example.com/team/dotnet:9"},
		{Name: "e2e", Run: "npm run e2e", Services: []runner.Service{{Name: "db", Image: "postgres:17"}}},
	}}
	e.Factory = &factory.Factory{Presets: map[string]factory.Preset{"default": preset}}
	project, err := e.Store.CreateProject(t.Context(), tickets.NewProject{Name: "Shop", Repo: "owner/shop", Image: "registry.example.com/team/rust:1.92"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{
		Source: "api", Repo: "owner/shop", ProjectID: project.ID, Title: "shop", Body: "Do it", Agent: "default", CreatedBy: "alice", SourceKey: "shop",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	harnesses := []string{protocol.StepsHarness}
	for name, images := range map[string][]string{
		"team-only":    {"registry.example.com/team/*"},
		"no-node":      {"registry.example.com/team/dotnet:*", "postgres:*"},
		"local-runner": nil,
	} {
		if request, err := e.Assign(t.Context(), name, tickets.RunnerOwner{}, harnesses, nil, true, protocol.Features, images); err != nil || request != nil {
			t.Fatalf("runner %s allowing %v got %+v, err %v, want nothing", name, images, request, err)
		}
	}
	withoutServices := slices.DeleteFunc(slices.Clone(protocol.Features), func(feature string) bool { return feature == protocol.FeatureServices })
	all := []string{"registry.example.com/team/*", "postgres:*"}
	if request, err := e.Assign(t.Context(), "old-runner", tickets.RunnerOwner{}, harnesses, nil, true, withoutServices, all); err != nil || request != nil {
		t.Fatalf("a runner that cannot start services got %+v, err %v", request, err)
	}
	request, err := e.Assign(t.Context(), "docker", tickets.RunnerOwner{}, harnesses, nil, true, protocol.Features, all)
	if err != nil || request == nil {
		t.Fatalf("a runner that allows every image got %+v, err %v", request, err)
	}
	if request.Image != "registry.example.com/team/node:22" {
		t.Fatalf("request image = %q, want the pipeline's", request.Image)
	}
}
