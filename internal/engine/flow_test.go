package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/tickets"
)

// An older runner ignores if and continue_on_error and would run every step,
// so a pipeline that uses them goes only to a runner that says it supports
// them.
func TestAControlFlowPipelineGoesOnlyToARunnerThatSupportsIt(t *testing.T) {
	e := newEngine(t)
	e.Factory = &factory.Factory{
		Presets: map[string]factory.Preset{
			"flow": {Name: "flow", Steps: []runner.Step{
				{Name: "plan", Run: "plan.sh"},
				{Name: "spec", If: "steps.plan.outputs.mode == 'full'", Run: "spec.sh"},
			}},
			"tolerant": {Name: "tolerant", Steps: []runner.Step{{Name: "test", Run: "make test", ContinueOnError: true}}},
		},
	}
	for _, pipeline := range []string{"flow", "tolerant"} {
		if _, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{
			Source: "api", Repo: "owner/repo", Title: pipeline, Body: "Do it", Agent: pipeline, CreatedBy: "alice", SourceKey: pipeline,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}

	if request, err := e.Assign(t.Context(), "old-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, true, nil, nil); err != nil || request != nil {
		t.Fatalf("old runner got %+v, err %v, want nothing", request, err)
	}
	claimed := map[string]bool{}
	for range 2 {
		request, err := e.Assign(t.Context(), "new-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, true, []string{protocol.FeatureControlFlow}, nil)
		if err != nil || request == nil {
			t.Fatalf("new runner got %+v, err %v", request, err)
		}
		claimed[request.Preset] = true
		for _, step := range request.Steps {
			if step.Name == "spec" && step.If == "" {
				t.Fatalf("the run lost its condition: %+v", request.Steps)
			}
			if step.Name == "test" && !step.ContinueOnError {
				t.Fatalf("the run lost continue_on_error: %+v", request.Steps)
			}
		}
	}
	if !claimed["flow"] || !claimed["tolerant"] {
		t.Fatalf("claimed = %v", claimed)
	}
}

func TestAPlainPipelineStillGoesToAnOlderRunner(t *testing.T) {
	e := newEngine(t)
	newTicket(t, e, "api")
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if request, err := e.Assign(t.Context(), "old-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, false, nil, nil); err != nil || request == nil {
		t.Fatalf("old runner got %+v, err %v", request, err)
	}
}

// A runner from before task and hide would give the agent the whole job and
// hide nothing, so a pipeline that uses them needs a runner that lists them,
// even one that has control flow.
func TestATaskAndHidePipelineNeedsARunnerWithThatFeature(t *testing.T) {
	e := newEngine(t)
	e.Factory = &factory.Factory{
		Presets: map[string]factory.Preset{
			"briefed": {Name: "briefed", Steps: []runner.Step{
				{Name: "implement", Run: `machinist agent implement --task-file "$MACHINIST_DIR/brief.md"`, Task: "brief.md", Hide: []string{"notes"}},
			}},
		},
	}
	if _, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{
		Source: "api", Repo: "owner/repo", Title: "briefed", Body: "Do it", Agent: "briefed", CreatedBy: "alice", SourceKey: "briefed",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if request, err := e.Assign(t.Context(), "stage-1-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, true, []string{protocol.FeatureControlFlow}, nil); err != nil || request != nil {
		t.Fatalf("stage 1 runner got %+v, err %v, want nothing", request, err)
	}
	request, err := e.Assign(t.Context(), "new-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, true, protocol.Features, nil)
	if err != nil || request == nil {
		t.Fatalf("new runner got %+v, err %v", request, err)
	}
	if step := request.Steps[0]; step.Task != "brief.md" || len(step.Hide) != 1 {
		t.Fatalf("the run lost its task or hide: %+v", step)
	}
}

// A runner from before parallel groups would run a group as a step with no
// command, so a pipeline with one goes only to a runner that lists them.
func TestAPipelineWithAGroupNeedsARunnerThatRunsGroups(t *testing.T) {
	e := newEngine(t)
	e.Factory = &factory.Factory{
		Presets: map[string]factory.Preset{
			"review": {Name: "review", Steps: []runner.Step{
				{Name: "checkout", Run: "checkout.sh"},
				{Name: "review", Parallel: []runner.Step{{Name: "blind", Run: "blind.sh"}, {Name: "edge", Run: "edge.sh"}}},
			}},
		},
	}
	if _, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{
		Source: "api", Repo: "owner/repo", Title: "review", Body: "Do it", Agent: "review", CreatedBy: "alice", SourceKey: "review",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	stage2 := []string{protocol.FeatureControlFlow, protocol.FeatureTaskAndHide}
	if request, err := e.Assign(t.Context(), "stage-2-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, true, stage2, nil); err != nil || request != nil {
		t.Fatalf("stage 2 runner got %+v, err %v, want nothing", request, err)
	}
	request, err := e.Assign(t.Context(), "new-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, true, protocol.Features, nil)
	if err != nil || request == nil {
		t.Fatalf("new runner got %+v, err %v", request, err)
	}
	if group := request.Steps[1]; len(group.Parallel) != 2 || group.Parallel[1].Run != "edge.sh" {
		t.Fatalf("the run lost its branches: %+v", group)
	}
}

// A runner from before loops would run a loop as a step with no command and
// ignore a budget, so a pipeline with either goes only to a runner that lists
// loops, and the budget goes with the run.
func TestALoopOrABudgetNeedsARunnerThatRunsLoops(t *testing.T) {
	e := newEngine(t)
	e.Factory = &factory.Factory{
		Presets: map[string]factory.Preset{
			"polish": {Name: "polish", Budget: &runner.Budget{Cost: 2.5}, Steps: []runner.Step{
				{Name: "checkout", Run: "checkout.sh"},
				{Name: "polish", Loop: &runner.Loop{Max: 3, Until: "steps.fix.outcome == 'success'", Steps: []runner.Step{{Name: "fix", Run: "fix.sh"}}}},
			}},
		},
	}
	if _, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{
		Source: "api", Repo: "owner/repo", Title: "polish", Body: "Do it", Agent: "polish", CreatedBy: "alice", SourceKey: "polish",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	stage3 := []string{protocol.FeatureControlFlow, protocol.FeatureTaskAndHide, protocol.FeatureParallel}
	if request, err := e.Assign(t.Context(), "stage-3-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, true, stage3, nil); err != nil || request != nil {
		t.Fatalf("stage 3 runner got %+v, err %v, want nothing", request, err)
	}
	request, err := e.Assign(t.Context(), "new-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, true, protocol.Features, nil)
	if err != nil || request == nil {
		t.Fatalf("new runner got %+v, err %v", request, err)
	}
	if request.Budget == nil || request.Budget.Cost != 2.5 || request.Steps[1].Loop == nil || request.Steps[1].Loop.Max != 3 {
		t.Fatalf("request = %+v", request)
	}
}

// A runner from before keep would resume without the kept paths, so a
// pipeline that keeps any goes only to a runner that lists keep, and the run
// carries them.
func TestAPipelineThatKeepsPathsNeedsARunnerThatKeepsThem(t *testing.T) {
	e := newEngine(t)
	e.Factory = &factory.Factory{
		Presets: map[string]factory.Preset{
			"kept": {Name: "kept", Keep: []string{"orch"}, Steps: []runner.Step{{Name: "build", Run: "build.sh"}}},
		},
	}
	if _, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{
		Source: "api", Repo: "owner/repo", Title: "kept", Body: "Do it", Agent: "kept", CreatedBy: "alice", SourceKey: "kept",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	older := slices.DeleteFunc(slices.Clone(protocol.Features), func(feature string) bool { return feature == protocol.FeatureKeep })
	if request, err := e.Assign(t.Context(), "older-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, true, older, nil); err != nil || request != nil {
		t.Fatalf("older runner got %+v, err %v, want nothing", request, err)
	}
	request, err := e.Assign(t.Context(), "new-runner", tickets.RunnerOwner{}, []string{"steps"}, nil, true, protocol.Features, nil)
	if err != nil || request == nil {
		t.Fatalf("new runner got %+v, err %v", request, err)
	}
	if !slices.Equal(request.Keep, []string{"orch"}) {
		t.Fatalf("request keep = %v", request.Keep)
	}
}

// A pipeline whose agents sign in to an MCP server with OAuth goes only to a
// runner that takes access tokens, with a token for its owner's job.
func TestARunGetsAccessTokensForItsAgentsOAuthServers(t *testing.T) {
	e := newEngine(t)
	e.Factory = &factory.Factory{
		Presets: map[string]factory.Preset{
			"design": {Name: "design", Steps: []runner.Step{{Name: "build", Run: "machinist agent design"}}},
		},
		Agents: map[string]harness.Agent{"design": {Name: "design", Harness: "claude", MCP: []string{"figma"}, Prompt: "Build it."}},
		Files:  map[string]string{"mcp/figma.json": `{"type": "http", "url": "https://mcp.figma.com/mcp", "oauth": {}}`},
	}
	var asked []string
	e.MCPTokens = func(_ context.Context, owner string, servers []string) (map[string]string, error) {
		asked = append(asked, owner)
		if owner == "" {
			return nil, errors.New("no account is connected to MCP server figma")
		}
		return map[string]string{"figma": "token-for-" + owner}, nil
	}
	var ownerless tickets.Ticket
	for _, owner := range []string{"usr_ada", ""} {
		ticket, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{
			Source: "api", Repo: "owner/repo", Title: "design", Body: "Do it", Agent: "design", CreatedBy: "alice", SourceKey: "design-" + owner, OwnerUserID: owner,
		})
		if err != nil {
			t.Fatal(err)
		}
		ownerless = ticket
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	withoutTokens := slices.DeleteFunc(slices.Clone(protocol.Features), func(feature string) bool { return feature == protocol.FeatureMCPOAuth })
	if request, err := e.Assign(t.Context(), "kubernetes", tickets.RunnerOwner{}, []string{"steps", "claude"}, nil, true, withoutTokens, nil); err != nil || request != nil {
		t.Fatalf("a runner that takes no tokens got %+v, err %v", request, err)
	}
	request, err := e.Assign(t.Context(), "local", tickets.RunnerOwner{}, []string{"steps", "claude"}, nil, true, protocol.Features, nil)
	if err != nil || request == nil {
		t.Fatalf("local runner got %+v, err %v", request, err)
	}
	if request.MCPTokens["figma"] != "token-for-usr_ada" {
		t.Fatalf("tokens = %v", request.MCPTokens)
	}
	// A job with no account to use fails and says why.
	if request, err := e.Assign(t.Context(), "local", tickets.RunnerOwner{}, []string{"steps", "claude"}, nil, true, protocol.Features, nil); err != nil || request != nil {
		t.Fatalf("the job with no account got %+v, err %v", request, err)
	}
	message := lastMessage(t, e, ownerless.ID)
	failed := state(t, e, ownerless.ID) == tickets.StateFailed && strings.Contains(message, "could not sign the job's agents in to their MCP servers: no account is connected to MCP server figma")
	if !failed || len(asked) != 2 {
		t.Fatalf("the ownerless job did not fail as it should: %q (asked %v)", message, asked)
	}
}
