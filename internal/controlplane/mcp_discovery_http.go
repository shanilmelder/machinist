package controlplane

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

// discoveryTimeout is how long a runner has to list a server's tools before
// another runner may take the listing over.
const discoveryTimeout = 2 * time.Minute

// mcpDiscoveryView is what the web app shows of a server's tools: the last
// list a runner found, and whether a runner is finding them again.
type mcpDiscoveryView struct {
	// State is idle, pending or running.
	State       string             `json:"state"`
	Runner      string             `json:"runner,omitempty"`
	RequestedAt *time.Time         `json:"requested_at,omitempty"`
	Error       string             `json:"error,omitempty"`
	Tools       []protocol.MCPTool `json:"tools"`
	ToolsRunner string             `json:"tools_runner,omitempty"`
	ToolsAt     *time.Time         `json:"tools_at,omitempty"`
	// Stale is set when the server changed after its tools were found.
	Stale bool `json:"stale,omitempty"`
	// Needs are the runner variables the server names, and Runners the
	// online runners that have them all.
	Needs   []string `json:"needs"`
	Runners []string `json:"runners"`
	// OAuth says the server signs in with an account someone connected, so
	// the control plane lists its tools, not a runner.
	OAuth bool `json:"oauth,omitempty"`
}

// mcpDiscoveryViews describes the tools of each MCP server in files, by path.
func (s *Server) mcpDiscoveryViews(r *http.Request, files map[string]string) map[string]*mcpDiscoveryView {
	views := map[string]*mcpDiscoveryView{}
	if s.store == nil {
		return views
	}
	discoveries, err := s.store.MCPDiscoveries(r.Context())
	if err != nil {
		return views
	}
	var online []tickets.Runner
	if runners, _, err := s.store.Fleet(r.Context()); err == nil {
		online = s.onlineRunners(runners)
	}
	for path, body := range files {
		name, ok := mcpServerName(path)
		if !ok {
			continue
		}
		server, err := harness.ParseMCPServer(body)
		if err != nil {
			continue
		}
		view := &mcpDiscoveryView{State: tickets.DiscoveryIdle, Tools: []protocol.MCPTool{}, Needs: orEmpty(server.Variables()), Runners: []string{}, OAuth: server.UsesOAuth()}
		for _, runner := range online {
			if hasAll(runner.Env, view.Needs) {
				view.Runners = append(view.Runners, runner.Name)
			}
		}
		if discovery, ok := discoveries[name]; ok {
			view.State, view.Runner, view.RequestedAt, view.Error = discovery.State, discovery.Runner, discovery.RequestedAt, discovery.Error
			view.Tools, view.ToolsRunner, view.ToolsAt = discovery.Tools, discovery.ToolsRunner, discovery.ToolsAt
			view.Stale = discovery.ToolsAt != nil && discovery.ToolsBody != body
		}
		views[path] = view
	}
	return views
}

// mcpServerName is the name of the MCP server at a factory path.
func mcpServerName(path string) (string, bool) {
	name, ok := strings.CutPrefix(path, "mcp/")
	if !ok {
		return "", false
	}
	return strings.CutSuffix(name, ".json")
}

func hasAll(have, want []string) bool {
	for _, name := range want {
		if !slices.Contains(have, name) {
			return false
		}
	}
	return true
}

// discoverMCPTools asks a runner to list an MCP server's tools.
func (s *Server) discoverMCPTools(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("there is no database"))
		return
	}
	var body string
	ok := false
	if current := s.state().factory; current != nil {
		body, ok = current.Files[harness.MCPPath(name)]
	}
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("MCP server %s is not found", name))
		return
	}
	server, err := harness.ParseMCPServer(body)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	if err := s.store.RequestMCPDiscovery(r.Context(), name, body); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// The control plane alone holds the tokens of a server that signs in
	// with OAuth, so it lists that server's tools itself.
	if server.UsesOAuth() {
		p, _ := principalFromRequest(r)
		go s.listOAuthServerTools(name, body, p.UserID)
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "mcp_server.discover", actorID, actorName, name, "succeeded")
	views := s.mcpDiscoveryViews(r, map[string]string{harness.MCPPath(name): body})
	writeJSON(w, http.StatusAccepted, views[harness.MCPPath(name)])
}

// pollMCPDiscovery gives a runner an MCP server to list the tools of, if one
// waits that it has the secrets for, and records the names of its variables.
func (s *Server) pollMCPDiscovery(w http.ResponseWriter, r *http.Request, tokenName string) {
	var poll protocol.MCPDiscoveryPoll
	if !decodeJSON(w, r, maxRequestBytes, &poll) {
		return
	}
	if err := s.store.RecordRunnerEnv(r.Context(), tokenName, poll.Env); err != nil {
		writeRunError(w, err)
		return
	}
	current := s.state().factory
	canRun := func(name, body string) bool {
		// A server changed or deleted since its tools were asked for waits
		// for the next request.
		if current == nil || current.Files[harness.MCPPath(name)] != body {
			return false
		}
		server, err := harness.ParseMCPServer(body)
		if err != nil {
			return false
		}
		return !server.UsesOAuth() && (server.Type != "stdio" || poll.Stdio) && hasAll(poll.Env, server.Variables())
	}
	claimed, err := s.store.ClaimMCPDiscovery(r.Context(), tokenName, s.now().Add(-discoveryTimeout), canRun)
	if err != nil {
		writeRunError(w, err)
		return
	}
	if claimed == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, protocol.MCPDiscovery{Server: claimed.Server, Body: claimed.RequestBody})
}

// finishMCPDiscovery records the tools a runner found on an MCP server.
func (s *Server) finishMCPDiscovery(w http.ResponseWriter, r *http.Request, tokenName string) {
	var result protocol.MCPDiscoveryResult
	if !decodeJSON(w, r, maxFactoryRequestBytes, &result) {
		return
	}
	err := s.store.FinishMCPDiscovery(r.Context(), tokenName, result)
	switch {
	case errors.Is(err, tickets.ErrDiscoveryNotClaimed):
		writeError(w, http.StatusConflict, err)
	case err != nil:
		writeRunError(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
