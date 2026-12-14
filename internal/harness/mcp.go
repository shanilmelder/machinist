package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// MCPServer is one MCP server an agent may use, as a factory's
// mcp/<name>.json holds it: Claude Code's own form for one server. A value
// can name a variable from the runner's environment as ${NAME}, so a secret
// stays on the runner that has it.
//
//	{"type": "http", "url": "https://mcp.linear.app/mcp",
//	 "headers": {"Authorization": "Bearer ${LINEAR_API_KEY}"}}
type MCPServer struct {
	// Type is how Machinist reaches the server: stdio, http or sse.
	Type string `json:"type"`
	// Command and Args start a stdio server.
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	// Env is a stdio server's environment.
	Env map[string]string `json:"env,omitempty"`
	// URL is where an http or sse server is.
	URL string `json:"url,omitempty"`
	// Headers go with every request to an http or sse server.
	Headers map[string]string `json:"headers,omitempty"`
	// OAuth, on an http or sse server, signs agents in with an account
	// someone connected in a browser, in place of a secret in Headers.
	OAuth *MCPOAuth `json:"oauth,omitempty"`
}

// MCPOAuth is how Machinist signs in to an MCP server with OAuth. Every field
// is optional: Machinist finds the server's authorization server and registers
// itself there when the server allows it.
type MCPOAuth struct {
	// ClientID is a client already registered with the authorization server,
	// for one that does not let clients register themselves.
	ClientID string `json:"client_id,omitempty"`
	// Scope is the scopes to ask for, space-separated, in place of those the
	// server lists.
	Scope string `json:"scope,omitempty"`
	// OwnOnly gives each job only its owner's own account, never the shared
	// one, so a job with no owner, or one whose owner connected none, fails.
	OwnOnly bool `json:"own_only,omitempty"`
}

// MCPPath is where a factory keeps the MCP server with a name.
func MCPPath(name string) string { return "mcp/" + name + ".json" }

// variable is a reference to a runner's environment variable in a value.
var variable = regexp.MustCompile(`\$\{([^}]*)\}`)

// variableName is the form of an environment variable's name.
var variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ParseMCPServer reads and checks an mcp/<name>.json file.
func ParseMCPServer(body string) (MCPServer, error) {
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.DisallowUnknownFields()
	var server MCPServer
	if err := decoder.Decode(&server); err != nil {
		return MCPServer{}, fmt.Errorf("not an MCP server: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return MCPServer{}, errors.New("not an MCP server: more than one JSON value")
	}
	switch server.Type {
	case "stdio":
		if strings.TrimSpace(server.Command) == "" {
			return MCPServer{}, errors.New("a stdio server needs a command")
		}
		if server.URL != "" || len(server.Headers) > 0 {
			return MCPServer{}, errors.New("a stdio server has a command, not a url or headers")
		}
	case "http", "sse":
		parsed, err := url.Parse(server.URL)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
			return MCPServer{}, fmt.Errorf("an %s server needs an http or https url, not %q", server.Type, server.URL)
		}
		if server.Command != "" || len(server.Args) > 0 || len(server.Env) > 0 {
			return MCPServer{}, fmt.Errorf("an %s server has a url, not a command, args or env", server.Type)
		}
		if server.OAuth != nil {
			for name := range server.Headers {
				if strings.EqualFold(name, "Authorization") {
					return MCPServer{}, errors.New("a server that signs in with oauth gets its Authorization header from the account connected to it; remove the header")
				}
			}
			if strings.ContainsAny(server.OAuth.ClientID, " \t\r\n") || strings.Contains(server.OAuth.ClientID+server.OAuth.Scope, "${") {
				return MCPServer{}, errors.New("oauth: client_id and scope are plain values, not ${NAME}")
			}
		}
	default:
		return MCPServer{}, fmt.Errorf("type must be stdio, http or sse, not %q", server.Type)
	}
	if server.OAuth != nil && server.Type == "stdio" {
		return MCPServer{}, errors.New("only an http or sse server signs in with oauth; a stdio server signs itself in")
	}
	for _, value := range server.values() {
		for _, match := range variable.FindAllStringSubmatch(value, -1) {
			if !variableName.MatchString(match[1]) {
				return MCPServer{}, fmt.Errorf("${%s} is not an environment variable's name", match[1])
			}
		}
	}
	return server, nil
}

// UsesOAuth reports whether agents sign in to the server with an account
// someone connected, which the control plane sends with each run.
func (s MCPServer) UsesOAuth() bool { return s.OAuth != nil }

// SignedIn is the server as an agent reaches it with an OAuth access token:
// the token in its Authorization header, and no oauth settings, which Claude
// Code does not read.
func (s MCPServer) SignedIn(accessToken string) MCPServer {
	signed := s
	signed.OAuth = nil
	signed.Headers = make(map[string]string, len(s.Headers)+1)
	for name, value := range s.Headers {
		signed.Headers[name] = value
	}
	signed.Headers["Authorization"] = "Bearer " + accessToken
	return signed
}

// values lists every value that may name a variable, in a fixed order.
func (s MCPServer) values() []string {
	values := []string{s.Command, s.URL}
	values = append(values, s.Args...)
	for _, key := range slices.Sorted(maps.Keys(s.Env)) {
		values = append(values, s.Env[key])
	}
	for _, key := range slices.Sorted(maps.Keys(s.Headers)) {
		values = append(values, s.Headers[key])
	}
	return values
}

// Variables lists the runner environment variables the server names, sorted
// and once each.
func (s MCPServer) Variables() []string {
	var names []string
	for _, value := range s.values() {
		for _, match := range variable.FindAllStringSubmatch(value, -1) {
			if !slices.Contains(names, match[1]) {
				names = append(names, match[1])
			}
		}
	}
	slices.Sort(names)
	return names
}

// Expand fills in each ${NAME} from lookup. A variable that is not set is an
// error, so an agent never reaches a server with an empty secret.
func (s MCPServer) Expand(lookup func(string) (string, bool)) (MCPServer, error) {
	var missing []string
	expand := func(value string) string {
		return variable.ReplaceAllStringFunc(value, func(reference string) string {
			name := reference[2 : len(reference)-1]
			found, ok := lookup(name)
			if !ok {
				if !slices.Contains(missing, name) {
					missing = append(missing, name)
				}
				return ""
			}
			return found
		})
	}
	expanded := MCPServer{Type: s.Type, Command: expand(s.Command), URL: expand(s.URL)}
	for _, arg := range s.Args {
		expanded.Args = append(expanded.Args, expand(arg))
	}
	expanded.Env = expandMap(s.Env, expand)
	expanded.Headers = expandMap(s.Headers, expand)
	if len(missing) > 0 {
		slices.Sort(missing)
		verb, them := "is", "it"
		if len(missing) > 1 {
			verb, them = "are", "them"
		}
		return MCPServer{}, fmt.Errorf("%s %s not set on this runner; add %s to env in runner.yaml", strings.Join(missing, ", "), verb, them)
	}
	return expanded, nil
}

func expandMap(values map[string]string, expand func(string) string) map[string]string {
	if values == nil {
		return nil
	}
	expanded := make(map[string]string, len(values))
	for key, value := range values {
		expanded[key] = expand(value)
	}
	return expanded
}

// MCPConfig is the servers as one Claude Code --mcp-config file.
func MCPConfig(servers map[string]MCPServer) ([]byte, error) {
	var config bytes.Buffer
	encoder := json.NewEncoder(&config)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(map[string]map[string]MCPServer{"mcpServers": servers}); err != nil {
		return nil, err
	}
	return config.Bytes(), nil
}
