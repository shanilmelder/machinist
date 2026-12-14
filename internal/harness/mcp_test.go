package harness

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestParseMCPServerChecksEachKind(t *testing.T) {
	for _, body := range []string{
		`{"type": "http", "url": "https://mcp.linear.app/mcp", "headers": {"Authorization": "Bearer ${LINEAR_API_KEY}"}}`,
		`{"type": "sse", "url": "http://localhost:8080/sse"}`,
		`{"type": "http", "url": "https://mcp.figma.com/mcp", "oauth": {}}`,
		`{"type": "http", "url": "https://mcp.example.com/mcp", "oauth": {"client_id": "abc", "scope": "read write", "own_only": true}, "headers": {"X-Team": "${TEAM}"}}`,
		`{"type": "stdio", "command": "npx", "args": ["-y", "@sentry/mcp-server"], "env": {"SENTRY_TOKEN": "${SENTRY_TOKEN}"}}`,
	} {
		if _, err := ParseMCPServer(body); err != nil {
			t.Errorf("%s: %v", body, err)
		}
	}
	for _, test := range []struct{ body, want string }{
		{`{"type": "ws", "url": "wss://x"}`, `type must be stdio, http or sse, not "ws"`},
		{`{"type": "stdio"}`, "a stdio server needs a command"},
		{`{"type": "stdio", "command": "x", "url": "https://x"}`, "not a url or headers"},
		{`{"type": "http", "url": "file:///etc/passwd"}`, "needs an http or https url"},
		{`{"type": "http", "url": "https://x", "command": "x"}`, "not a command, args or env"},
		{`{"type": "http", "url": "https://x", "auth": true}`, "unknown field"},
		{`{"type": "stdio", "command": "x", "oauth": {}}`, "only an http or sse server signs in with oauth"},
		{`{"type": "http", "url": "https://x", "oauth": {}, "headers": {"authorization": "Bearer x"}}`, "remove the header"},
		{`{"type": "http", "url": "https://x", "oauth": {"client_id": "${ID}"}}`, "plain values"},
		{`{"type": "http", "url": "https://x"} {}`, "more than one JSON value"},
		{`{"type": "http", "url": "https://x", "headers": {"A": "${not-a-name}"}}`, "${not-a-name} is not"},
	} {
		if _, err := ParseMCPServer(test.body); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: error = %v, want %q", test.body, err, test.want)
		}
	}
}

func TestMCPServerFillsInTheRunnersSecrets(t *testing.T) {
	server, err := ParseMCPServer(`{"type": "stdio", "command": "${TOOLS}/mcp", "args": ["--team", "${TEAM}"], "env": {"TOKEN": "${TOKEN}", "TEAM": "${TEAM}"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := server.Variables(); !slices.Equal(got, []string{"TEAM", "TOKEN", "TOOLS"}) {
		t.Fatalf("Variables = %q", got)
	}
	env := map[string]string{"TOOLS": "/opt", "TEAM": "core", "TOKEN": "s3cret"}
	lookup := func(name string) (string, bool) { value, ok := env[name]; return value, ok }
	expanded, err := server.Expand(lookup)
	if err != nil {
		t.Fatal(err)
	}
	if expanded.Command != "/opt/mcp" || !slices.Equal(expanded.Args, []string{"--team", "core"}) || expanded.Env["TOKEN"] != "s3cret" {
		t.Fatalf("expanded = %+v", expanded)
	}
	if server.Env["TOKEN"] != "${TOKEN}" {
		t.Fatal("Expand changed the server it was called on")
	}
	delete(env, "TOKEN")
	delete(env, "TEAM")
	if _, err := server.Expand(lookup); err == nil || err.Error() != "TEAM, TOKEN are not set on this runner; add them to env in runner.yaml" {
		t.Fatalf("missing: %v", err)
	}
}

func TestMCPConfigIsClaudesForm(t *testing.T) {
	config, err := MCPConfig(map[string]MCPServer{"linear": {Type: "http", URL: "https://mcp.linear.app/mcp?a=1&b=2"}})
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(config, &decoded); err != nil || decoded.MCPServers["linear"]["url"] != "https://mcp.linear.app/mcp?a=1&b=2" {
		t.Fatalf("config = %s, err = %v", config, err)
	}
	if strings.Contains(string(config), "command") || strings.Contains(string(config), `\u0026`) {
		t.Fatalf("config = %s", config)
	}
}

func TestASignedInServerCarriesItsTokenAndNotItsOAuthSettings(t *testing.T) {
	server, err := ParseMCPServer(`{"type": "http", "url": "https://mcp.figma.com/mcp", "oauth": {"scope": "files:read"}, "headers": {"X-Team": "design"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if !server.UsesOAuth() {
		t.Fatal("UsesOAuth() = false")
	}
	signed := server.SignedIn("tok-123")
	if signed.UsesOAuth() || signed.Headers["Authorization"] != "Bearer tok-123" || signed.Headers["X-Team"] != "design" {
		t.Fatalf("signed in = %+v", signed)
	}
	if _, ok := server.Headers["Authorization"]; ok {
		t.Fatal("SignedIn changed the server it was called on")
	}
	config, err := MCPConfig(map[string]MCPServer{"figma": signed})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(config), "oauth") || !strings.Contains(string(config), "Bearer tok-123") {
		t.Fatalf("config = %s", config)
	}
}
