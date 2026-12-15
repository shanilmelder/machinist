// Package mcptools lists the tools an MCP server offers, for an admin to pick
// which of them each agent may use.
package mcptools

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/protocol"
)

const (
	// MaxTools and maxDescription bound what one server can send back.
	MaxTools       = 500
	maxDescription = 400
)

// RemoteTransport reaches an http or sse server, sending its headers with
// every request.
func RemoteTransport(server harness.MCPServer) (mcp.Transport, error) {
	switch server.Type {
	case "http":
		return &mcp.StreamableClientTransport{Endpoint: server.URL, HTTPClient: headerClient(server.Headers)}, nil
	case "sse":
		return &mcp.SSEClientTransport{Endpoint: server.URL, HTTPClient: headerClient(server.Headers)}, nil
	}
	return nil, fmt.Errorf("type %q is not http or sse", server.Type)
}

// List connects to a server and lists its tools.
func List(ctx context.Context, transport mcp.Transport) ([]protocol.MCPTool, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "machinist", Title: "Machinist"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer session.Close()
	tools := []protocol.MCPTool{}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("list tools: %w", err)
		}
		if len(tools) == MaxTools {
			break
		}
		tools = append(tools, toolOf(tool))
	}
	return tools, nil
}

// toolOf is what Machinist keeps of a tool: its name, a short description and
// the server's hints about what it changes.
func toolOf(tool *mcp.Tool) protocol.MCPTool {
	found := protocol.MCPTool{Name: tool.Name, Title: tool.Title, Description: shortDescription(tool.Description)}
	if annotations := tool.Annotations; annotations != nil {
		if found.Title == "" {
			found.Title = annotations.Title
		}
		found.ReadOnly = annotations.ReadOnlyHint
		found.Destructive = !annotations.ReadOnlyHint && annotations.DestructiveHint != nil && *annotations.DestructiveHint
	}
	return found
}

// shortDescription is a tool's description up to its first blank line, cut
// to maxDescription bytes on a word.
func shortDescription(description string) string {
	description, _, _ = strings.Cut(strings.TrimSpace(description), "\n\n")
	description = strings.Join(strings.Fields(description), " ")
	if len(description) <= maxDescription {
		return description
	}
	cut := strings.LastIndexByte(description[:maxDescription], ' ')
	if cut < maxDescription/2 {
		cut = maxDescription
	}
	return description[:cut] + "…"
}

// headerClient sends headers with every request to a server.
func headerClient(headers map[string]string) *http.Client {
	if len(headers) == 0 {
		return &http.Client{}
	}
	return &http.Client{Transport: headerTransport{headers: headers, next: http.DefaultTransport}}
}

type headerTransport struct {
	headers map[string]string
	next    http.RoundTripper
}

func (t headerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	for name, value := range t.headers {
		request.Header.Set(name, value)
	}
	return t.next.RoundTrip(request)
}
