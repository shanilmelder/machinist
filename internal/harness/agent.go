package harness

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Agent is one agent file, factory/agents/<name>.md: YAML front matter that
// picks the harness and model, then the agent's prompt.
//
//	---
//	harness: claude
//	model: opus
//	tools: [Read, Grep, Glob]
//	mcp:
//	  linear: [get_issue, list_issues]
//	  sentry: all
//	---
//	Review the change on this branch...
type Agent struct {
	Name    string
	Harness string
	// Model is the model to ask for. Empty means the harness's default.
	Model string
	// Program replaces the harness's program, such as a full path. The
	// arguments stay the harness's own. Its key in the file is command.
	Program string
	// Tools are the harness's built-in tools the agent may use. None means
	// the harness's own default set.
	Tools []string
	// MCP names the factory's MCP servers, mcp/<name>.json, the agent may
	// use. It uses no others.
	MCP []string
	// MCPTools are the tools the agent may use of the servers it may use only
	// some of, by server. A server in MCP but not here gives all its tools.
	MCPTools map[string][]string
	Prompt   string
}

// mcpToolName is the form of an MCP tool's name that Claude Code can call.
var mcpToolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// standardTools are the built-in tools an agent with no tools list may use
// when some of its MCP servers are limited, which turns off Claude Code's
// bypass of permission checks. Task and Agent are one tool, by its old and new
// names.
var standardTools = []string{"Task", "Agent", "Bash", "Edit", "Glob", "Grep", "NotebookEdit", "Read", "Skill", "TodoWrite", "ToolSearch", "WebFetch", "WebSearch", "Write"}

// mcpSetting is an agent file's mcp key: a list of servers, each with all its
// tools, or a map from server to all or to the tools it may use.
type mcpSetting struct {
	servers []string
	tools   map[string][]string
}

func (m *mcpSetting) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.SequenceNode:
		return node.Decode(&m.servers)
	case yaml.MappingNode:
		for index := 0; index+1 < len(node.Content); index += 2 {
			server, value := node.Content[index].Value, node.Content[index+1]
			m.servers = append(m.servers, server)
			switch {
			case value.Kind == yaml.ScalarNode && value.Value == "all":
			case value.Kind == yaml.SequenceNode:
				var tools []string
				if err := value.Decode(&tools); err != nil {
					return err
				}
				if len(tools) == 0 {
					return fmt.Errorf("mcp: %s: list the tools it may use, or write all", server)
				}
				if m.tools == nil {
					m.tools = map[string][]string{}
				}
				m.tools[server] = tools
			default:
				return fmt.Errorf("mcp: %s: write all, or a list of its tools", server)
			}
		}
		return nil
	default:
		return errors.New("mcp: list the servers, or map each one to all or to its tools")
	}
}

// MCPNode is the mcp key as an agent file writes it: a list when every server
// gives all its tools, or else a map from each server to all or its tools.
func MCPNode(servers []string, tools map[string][]string) *yaml.Node {
	if len(tools) == 0 {
		node := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, server := range servers {
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: server})
		}
		return node
	}
	node := &yaml.Node{Kind: yaml.MappingNode}
	for _, server := range servers {
		value := &yaml.Node{Kind: yaml.ScalarNode, Value: "all"}
		if limited, ok := tools[server]; ok {
			value = &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
			for _, tool := range limited {
				value.Content = append(value.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: tool})
			}
		}
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: server}, value)
	}
	return node
}

// AllowedTools is what the agent may use when some of its MCP servers are
// limited, as Claude Code's allow rules: its built-in tools, each allowed tool
// of a limited server, and each other server whole. It is nil when no server
// is limited, and the agent keeps the bypass of permission checks.
func (a Agent) AllowedTools() []string {
	if len(a.MCPTools) == 0 {
		return nil
	}
	allowed := slices.Clone(a.Tools)
	if len(allowed) == 0 {
		allowed = slices.Clone(standardTools)
	}
	for _, server := range a.MCP {
		limited, ok := a.MCPTools[server]
		if !ok {
			allowed = append(allowed, "mcp__"+server)
			continue
		}
		for _, tool := range limited {
			allowed = append(allowed, "mcp__"+server+"__"+tool)
		}
	}
	return allowed
}

// toolName is the form of a harness's built-in tool's name, such as Read.
var toolName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// mcpName is the form of an MCP server's name in a factory.
var mcpName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// accessHarnesses are the harnesses that can limit an agent's tools and give
// it MCP servers.
var accessHarnesses = []string{"claude"}

// Limited reports whether the agent sets the tools or MCP servers it may use.
func (a Agent) Limited() bool { return len(a.Tools) > 0 || len(a.MCP) > 0 }

// CheckAccess refuses an agent that sets tools or MCP servers on a harness
// that cannot give it only those.
func (a Agent) CheckAccess() error {
	if a.Limited() && !slices.Contains(accessHarnesses, a.Harness) {
		return fmt.Errorf("agent %s sets tools or mcp, which only the %s harness supports, not %s", a.Name, strings.Join(accessHarnesses, " or "), a.Harness)
	}
	return nil
}

// Equal reports whether two agents are the same.
func (a Agent) Equal(b Agent) bool {
	return a.Name == b.Name && a.Harness == b.Harness && a.Model == b.Model && a.Program == b.Program &&
		a.Prompt == b.Prompt && slices.Equal(a.Tools, b.Tools) && slices.Equal(a.MCP, b.MCP) &&
		maps.EqualFunc(a.MCPTools, b.MCPTools, slices.Equal)
}

// checkNames refuses a list with a name not in form, or one named twice.
func checkNames(key string, names []string, form *regexp.Regexp) error {
	for index, name := range names {
		if !form.MatchString(name) {
			return fmt.Errorf("%s: %q is not a name", key, name)
		}
		if slices.Contains(names[:index], name) {
			return fmt.Errorf("%s: %s is listed twice", key, name)
		}
	}
	return nil
}

const fence = "---\n"

// ParseAgent reads an agent file.
func ParseAgent(name, body string) (Agent, error) {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	if !strings.HasPrefix(body, fence) {
		return Agent{}, errors.New("must start with --- YAML front matter that names its harness")
	}
	front, prompt, found := strings.Cut(strings.TrimPrefix(body, fence), "\n"+fence)
	if !found {
		front, found = strings.CutSuffix(strings.TrimPrefix(body, fence), "\n---")
		if !found {
			return Agent{}, errors.New("front matter is not closed with ---")
		}
		prompt = ""
	}
	var settings struct {
		Harness string     `yaml:"harness"`
		Model   string     `yaml:"model"`
		Command string     `yaml:"command"`
		Tools   []string   `yaml:"tools"`
		MCP     mcpSetting `yaml:"mcp"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader([]byte(front)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&settings); err != nil && !errors.Is(err, io.EOF) {
		return Agent{}, fmt.Errorf("front matter: %w", err)
	}
	if _, ok := Find(settings.Harness); !ok {
		return Agent{}, fmt.Errorf("harness must be one of %s, not %q", strings.Join(Names(), ", "), settings.Harness)
	}
	if strings.TrimSpace(prompt) == "" {
		return Agent{}, errors.New("the prompt after the front matter is empty")
	}
	if err := checkNames("tools", settings.Tools, toolName); err != nil {
		return Agent{}, err
	}
	if err := checkNames("mcp", settings.MCP.servers, mcpName); err != nil {
		return Agent{}, err
	}
	for _, server := range slices.Sorted(maps.Keys(settings.MCP.tools)) {
		if err := checkNames("mcp: "+server, settings.MCP.tools[server], mcpToolName); err != nil {
			return Agent{}, err
		}
	}
	agent := Agent{Name: name, Harness: settings.Harness, Model: settings.Model, Program: settings.Command, Tools: nonEmpty(settings.Tools), MCP: nonEmpty(settings.MCP.servers), MCPTools: settings.MCP.tools, Prompt: strings.TrimSpace(prompt)}
	if err := agent.CheckAccess(); err != nil {
		return Agent{}, err
	}
	return agent, nil
}

// nonEmpty is nil for an empty list, so an agent that lists nothing is the
// same as one that leaves the key out.
func nonEmpty(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	return names
}

// MergeOverride applies an override harness and/or model on top of a base
// harness and model. Switching to a different harness without naming a model
// clears the base model so a model from the previous harness is not passed to
// the new one.
func MergeOverride(baseHarness, baseModel, overHarness, overModel string) (string, string) {
	h, m := baseHarness, baseModel
	if overHarness != "" && overHarness != h {
		h = overHarness
		m = ""
	}
	if overModel != "" {
		m = overModel
	}
	return h, m
}

// Override returns a copy of the agent with harness and/or model replaced.
// When harnessName is non-empty it must name a known harness; switching to a
// different harness clears the agent file's model and custom command unless
// model is also given.
func (a Agent) Override(harnessName, model string) (Agent, error) {
	if harnessName != "" {
		if _, ok := Find(harnessName); !ok {
			return Agent{}, fmt.Errorf("harness must be one of %s, not %q", strings.Join(Names(), ", "), harnessName)
		}
		if harnessName != a.Harness {
			a.Harness = harnessName
			a.Model = ""
			a.Program = ""
		}
	}
	if model != "" {
		a.Model = model
	}
	return a, nil
}

// Command builds the agent's argv and stdin for one turn. mcpConfig is the
// file that holds the agent's MCP servers, or empty when it has none.
func (a Agent) Command(system, prompt, mcpConfig string) ([]string, string) {
	found, _ := Find(a.Harness)
	args, stdin := found.Command(Request{System: system, Prompt: prompt, Model: a.Model, Tools: a.Tools, MCPConfig: mcpConfig, AllowedTools: a.AllowedTools()})
	if a.Program != "" {
		args[0] = a.Program
	}
	return args, stdin
}

// Format is the agent's harness's formatter.
func (a Agent) Format() Formatter {
	found, _ := Find(a.Harness)
	return found.Format
}
