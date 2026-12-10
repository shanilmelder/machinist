package agentrunner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/protocol"
)

const (
	// defaultDiscoveryInterval is how often a runner asks for MCP servers to
	// list the tools of.
	defaultDiscoveryInterval = 5 * time.Second
	// discoveryListTimeout bounds connecting to a server and listing its
	// tools, which may start a stdio server's command first.
	discoveryListTimeout = 60 * time.Second
	// maxDiscoveredTools and maxToolDescription bound what one server can
	// send back.
	maxDiscoveredTools = 500
	maxToolDescription = 400
)

// discoverySetup is what a runner lists MCP servers' tools with: the names of
// the variables its steps get, how to read them, and whether it can start a
// stdio server where its agents would.
type discoverySetup struct {
	names  []string
	lookup func(string) (string, bool)
	stdio  bool
	// login gives a stdio server the user's own HOME, as a login runner
	// gives its steps; otherwise it gets an empty one.
	login bool
}

// discoverySetup says how this runner lists servers' tools, or false when it
// cannot: a Kubernetes runner's secrets are in its cluster, not here.
func (d *Daemon) discoverySetup() (discoverySetup, bool) {
	if d.config.Kubernetes != nil {
		return discoverySetup{}, false
	}
	setup := discoverySetup{lookup: os.LookupEnv, login: d.config.Login}
	for _, name := range d.config.Env {
		if value, ok := os.LookupEnv(name); ok && value != "" {
			setup.names = append(setup.names, name)
		}
	}
	// A Docker runner's agents start a stdio server inside their container,
	// so this host may not have its command.
	setup.stdio = d.config.Docker == nil
	return setup, true
}

// serveDiscovery asks the control plane for MCP servers to list the tools of
// until ctx ends. It stops for good when the control plane is from before
// discovery.
func (d *Daemon) serveDiscovery(ctx context.Context, setup discoverySetup) {
	interval := d.discoveryInterval
	if interval <= 0 {
		interval = defaultDiscoveryInterval
	}
	wait := interval
	for ctx.Err() == nil {
		var discovery protocol.MCPDiscovery
		err := d.client.Post(ctx, "/api/v1/runners/mcp-discovery", protocol.MCPDiscoveryPoll{Env: setup.names, Stdio: setup.stdio}, &discovery)
		var response *ResponseError
		if errors.As(err, &response) && (response.Status == http.StatusNotFound || response.Status == http.StatusMethodNotAllowed) {
			return
		}
		// The slots explain a rejected token; this only asks less often.
		if rejectedToken(err) {
			wait = min(wait*2, max(d.maxBackoff, interval))
			sleep(ctx, wait)
			continue
		}
		wait = interval
		if err != nil || discovery.Server == "" {
			sleep(ctx, interval)
			continue
		}
		result := protocol.MCPDiscoveryResult{Server: discovery.Server, Body: discovery.Body}
		listCtx, cancel := context.WithTimeout(ctx, discoveryListTimeout)
		tools, err := listMCPTools(listCtx, discovery.Body, setup)
		cancel()
		if err != nil {
			result.Error = err.Error()
			fmt.Fprintf(d.log, "machinist: could not list the tools of MCP server %s: %v\n", discovery.Server, err)
		} else {
			result.Tools = tools
			fmt.Fprintf(d.log, "machinist: MCP server %s offers %d tools\n", discovery.Server, len(tools))
		}
		if err := d.client.Post(context.WithoutCancel(ctx), "/api/v1/runners/mcp-discovery/result", result, nil); err != nil && ctx.Err() == nil {
			fmt.Fprintf(d.log, "machinist: report the tools of MCP server %s: %v\n", discovery.Server, err)
		}
	}
}

// listMCPTools connects to the server body defines, with this runner's
// secrets filled in, and lists its tools.
func listMCPTools(ctx context.Context, body string, setup discoverySetup) ([]protocol.MCPTool, error) {
	server, err := harness.ParseMCPServer(body)
	if err != nil {
		return nil, err
	}
	if server, err = server.Expand(setup.lookup); err != nil {
		return nil, err
	}
	var transport mcp.Transport
	switch server.Type {
	case "http":
		transport = &mcp.StreamableClientTransport{Endpoint: server.URL, HTTPClient: headerClient(server.Headers)}
	case "sse":
		transport = &mcp.SSEClientTransport{Endpoint: server.URL, HTTPClient: headerClient(server.Headers)}
	case "stdio":
		if !setup.stdio {
			return nil, errors.New("this runner starts stdio servers inside its containers, so it cannot list their tools")
		}
		home := ""
		if setup.login {
			home, _ = os.UserHomeDir()
		}
		if home == "" {
			directory, err := os.MkdirTemp("", "machinist-mcp-")
			if err != nil {
				return nil, err
			}
			defer os.RemoveAll(directory)
			home = directory
		}
		command := exec.CommandContext(ctx, server.Command, server.Args...)
		command.Dir = home
		command.Env = stdioEnvironment(setup, home, server.Env)
		transport = &mcp.CommandTransport{Command: command, TerminateDuration: 2 * time.Second}
	default:
		return nil, fmt.Errorf("type %q is not stdio, http or sse", server.Type)
	}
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
		if len(tools) == maxDiscoveredTools {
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
// to maxToolDescription bytes on a word.
func shortDescription(description string) string {
	description, _, _ = strings.Cut(strings.TrimSpace(description), "\n\n")
	description = strings.Join(strings.Fields(description), " ")
	if len(description) <= maxToolDescription {
		return description
	}
	cut := strings.LastIndexByte(description[:maxToolDescription], ' ')
	if cut < maxToolDescription/2 {
		cut = maxToolDescription
	}
	return description[:cut] + "…"
}

// stdioEnvironment is what a stdio server starts with: what every step gets,
// the runner's credentials, a HOME, and the server's own variables.
func stdioEnvironment(setup discoverySetup, home string, serverEnv map[string]string) []string {
	environment := []string{"HOME=" + home}
	for _, name := range append(append([]string{}, environmentAllowlist...), setup.names...) {
		if value, ok := setup.lookup(name); ok && value != "" {
			environment = append(environment, name+"="+value)
		}
	}
	for name, value := range serverEnv {
		environment = append(environment, name+"="+value)
	}
	return environment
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
