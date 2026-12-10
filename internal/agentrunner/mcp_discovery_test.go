package agentrunner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestARunnerListsAnMCPServersToolsWithItsSecrets(t *testing.T) {
	yes := true
	server := mcp.NewServer(&mcp.Implementation{Name: "issues"}, nil)
	handle := func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	}
	schema := map[string]any{"type": "object"}
	server.AddTool(&mcp.Tool{Name: "get_issue", Description: "Get an issue.\n\nLong details.", InputSchema: schema, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, handle)
	server.AddTool(&mcp.Tool{Name: "delete-issue", Title: "Delete issue", InputSchema: schema, Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes}}, handle)
	server.AddTool(&mcp.Tool{Name: "comment", InputSchema: schema}, handle)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	http := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(http.Close)

	body := `{"type": "http", "url": "` + http.URL + `", "headers": {"Authorization": "Bearer ${ISSUES_KEY}"}}`
	setup := discoverySetup{names: []string{"ISSUES_KEY"}, lookup: func(name string) (string, bool) {
		if name == "ISSUES_KEY" {
			return "secret", true
		}
		return "", false
	}}
	tools, err := listMCPTools(t.Context(), body, setup)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, tool := range tools {
		found[tool.Name] = true
		switch tool.Name {
		case "get_issue":
			if !tool.ReadOnly || tool.Destructive || tool.Description != "Get an issue." {
				t.Errorf("get_issue = %+v", tool)
			}
		case "delete-issue":
			if !tool.Destructive || tool.ReadOnly || tool.Title != "Delete issue" {
				t.Errorf("delete-issue = %+v", tool)
			}
		case "comment":
			// A server that says nothing is neither.
			if tool.ReadOnly || tool.Destructive {
				t.Errorf("comment = %+v", tool)
			}
		}
	}
	if len(found) != 3 {
		t.Fatalf("tools = %+v", tools)
	}

	// Without the secret it does not connect, and says what is missing.
	setup.lookup = func(string) (string, bool) { return "", false }
	if _, err := listMCPTools(t.Context(), body, setup); err == nil || !strings.Contains(err.Error(), "ISSUES_KEY is not set on this runner") {
		t.Fatalf("err = %v", err)
	}
	// A Docker runner cannot start a stdio server where its agents would.
	if _, err := listMCPTools(t.Context(), `{"type": "stdio", "command": "issues-mcp"}`, discoverySetup{lookup: setup.lookup}); err == nil || !strings.Contains(err.Error(), "inside its containers") {
		t.Fatalf("err = %v", err)
	}
}

func TestALongToolDescriptionIsCutOnAWord(t *testing.T) {
	long := strings.Repeat("word ", 200)
	got := shortDescription(long)
	if len(got) > maxToolDescription+len("…") || !strings.HasSuffix(got, "word…") {
		t.Fatalf("short description = %q", got)
	}
}
