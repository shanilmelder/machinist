package controlplane

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

func TestARunnerWithTheSecretsListsAnMCPServersTools(t *testing.T) {
	f := newFactoryFixture(t)
	body := `{"type": "http", "url": "https://mcp.linear.app/mcp", "headers": {"Authorization": "Bearer ${LINEAR_API_KEY}"}}`
	f.mustCall(t, http.MethodPost, "/api/v1/factory-files", map[string]any{"path": "mcp/linear.json", "body": body}, http.StatusCreated)
	f.mustCall(t, http.MethodPost, "/api/v1/mcp-servers/sentry/discover", nil, http.StatusNotFound)
	f.mustCall(t, http.MethodPost, "/api/v1/mcp-servers/linear/discover", nil, http.StatusAccepted)

	runner := func(name string) string {
		token, err := f.store.CreateToken(t.Context(), name, tickets.RoleRunner)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.store.RecordRunner(t.Context(), name, "local", []string{"claude"}, nil, 1, true, nil); err != nil {
			t.Fatal(err)
		}
		return token
	}
	without, with := runner("laptop"), runner("server")
	poll := func(token string, env []string) (int, protocol.MCPDiscovery) {
		response, data := f.call(t, http.MethodPost, "/api/v1/runners/mcp-discovery", token, protocol.MCPDiscoveryPoll{Env: env, Stdio: true})
		var discovery protocol.MCPDiscovery
		if response.StatusCode == http.StatusOK {
			if err := json.Unmarshal(data, &discovery); err != nil {
				t.Fatal(err)
			}
		}
		return response.StatusCode, discovery
	}

	// A runner without the server's secret is not given it.
	if status, _ := poll(without, []string{"GH_TOKEN"}); status != http.StatusNoContent {
		t.Fatalf("a runner without LINEAR_API_KEY got status %d", status)
	}
	status, discovery := poll(with, []string{"GH_TOKEN", "LINEAR_API_KEY"})
	if status != http.StatusOK || discovery.Server != "linear" || discovery.Body != body {
		t.Fatalf("poll = %d %+v", status, discovery)
	}
	if status, _ := poll(with, []string{"LINEAR_API_KEY"}); status != http.StatusNoContent {
		t.Fatalf("a claimed server was given out twice: %d", status)
	}

	// Only the runner listing the server may report its tools.
	tools := []protocol.MCPTool{{Name: "get_issue", ReadOnly: true}, {Name: "delete_issue", Destructive: true}}
	result := protocol.MCPDiscoveryResult{Server: "linear", Body: body, Tools: tools}
	if response, _ := f.call(t, http.MethodPost, "/api/v1/runners/mcp-discovery/result", without, result); response.StatusCode != http.StatusConflict {
		t.Fatalf("another runner's report = %d", response.StatusCode)
	}
	if response, data := f.call(t, http.MethodPost, "/api/v1/runners/mcp-discovery/result", with, result); response.StatusCode != http.StatusNoContent {
		t.Fatalf("report = %d %s", response.StatusCode, data)
	}

	view := func() *mcpDiscoveryView {
		var listed struct {
			Files []factoryFileView `json:"files"`
		}
		if err := json.Unmarshal(f.mustCall(t, http.MethodGet, "/api/v1/factory-files", nil, http.StatusOK), &listed); err != nil {
			t.Fatal(err)
		}
		for _, file := range listed.Files {
			if file.Path == "mcp/linear.json" {
				return file.Discovery
			}
		}
		t.Fatal("mcp/linear.json is not listed")
		return nil
	}
	got := view()
	if got == nil || got.State != tickets.DiscoveryIdle || len(got.Tools) != 2 || !got.Tools[0].ReadOnly || got.ToolsRunner != "server" || got.Stale {
		t.Fatalf("discovery = %+v", got)
	}
	if !slices.Equal(got.Needs, []string{"LINEAR_API_KEY"}) || !slices.Equal(got.Runners, []string{"server"}) {
		t.Fatalf("needs %q, runners %q", got.Needs, got.Runners)
	}

	// A change to the server marks its tools stale, and a request for the old
	// server waits for a new one.
	f.mustCall(t, http.MethodPost, "/api/v1/mcp-servers/linear/discover", nil, http.StatusAccepted)
	changed := `{"type": "http", "url": "https://mcp.linear.app/sse", "headers": {"Authorization": "Bearer ${LINEAR_API_KEY}"}}`
	f.mustCall(t, http.MethodPut, "/api/v1/factory-files/mcp/linear.json", map[string]any{"body": changed}, http.StatusOK)
	if got := view(); !got.Stale || got.State != tickets.DiscoveryPending || len(got.Tools) != 2 {
		t.Fatalf("after a change, discovery = %+v", got)
	}
	if status, _ := poll(with, []string{"LINEAR_API_KEY"}); status != http.StatusNoContent {
		t.Fatalf("a request for the old server was given out: %d", status)
	}

	// A failure keeps the tools found before and says why.
	f.mustCall(t, http.MethodPost, "/api/v1/mcp-servers/linear/discover", nil, http.StatusAccepted)
	if status, discovery = poll(with, []string{"LINEAR_API_KEY"}); status != http.StatusOK || discovery.Body != changed {
		t.Fatalf("poll = %d %+v", status, discovery)
	}
	failed := protocol.MCPDiscoveryResult{Server: "linear", Body: changed, Error: "connect: 401 Unauthorized"}
	if response, _ := f.call(t, http.MethodPost, "/api/v1/runners/mcp-discovery/result", with, failed); response.StatusCode != http.StatusNoContent {
		t.Fatalf("report = %d", response.StatusCode)
	}
	if got := view(); got.Error != failed.Error || len(got.Tools) != 2 || got.State != tickets.DiscoveryIdle {
		t.Fatalf("after a failure, discovery = %+v", got)
	}
}
