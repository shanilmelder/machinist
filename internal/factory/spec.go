package factory

import (
	"fmt"
	"math"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/harness"
)

// PipelineSpec is a pipeline as it is stored and edited: the keys of a
// pipeline file, in their one long form. A pointer or a nil list is a key that
// is not set, which matters to a pipeline that extends another: an unset key
// keeps the base pipeline's value, and a set but empty one clears it.
type PipelineSpec struct {
	Description string    `json:"description,omitempty" yaml:"description,omitempty"`
	Extends     string    `json:"extends,omitempty" yaml:"extends,omitempty"`
	Timeout     string    `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Harness     string    `json:"harness,omitempty" yaml:"harness,omitempty"`
	Model       string    `json:"model,omitempty" yaml:"model,omitempty"`
	RunsOn      *[]string `json:"runs_on,omitempty" yaml:"runs_on,omitempty"`
	// Rules are the shared prompts the pipeline's agents follow as their
	// rules, by name, in order. Unset or empty, they follow none; a pipeline
	// that extends another keeps its rules unless it sets its own.
	Rules   *[]string            `json:"rules,omitempty" yaml:"rules,omitempty"`
	Inputs  map[string]InputSpec `json:"inputs,omitempty" yaml:"inputs,omitempty"`
	OnMerge *OnMergeSpec         `json:"on_merge,omitempty" yaml:"on_merge,omitempty"`
	// Budget is what one run may spend on agents.
	Budget *BudgetSpec `json:"budget,omitempty" yaml:"budget,omitempty"`
	// Keep lists control-directory paths a checkpoint saves and a resumed
	// run puts back. Set but empty, it clears the base pipeline's.
	Keep *[]string `json:"keep,omitempty" yaml:"keep,omitempty"`
	// Image is the container image the pipeline's jobs run in, in place of
	// their project's. Set but empty, it clears the base pipeline's.
	Image *string    `json:"image,omitempty" yaml:"image,omitempty"`
	Steps []StepSpec `json:"steps,omitempty" yaml:"steps,omitempty"`
	// Layout is where the web app's canvas draws each step. No job reads it.
	Layout Layout `json:"layout,omitempty" yaml:"layout,omitempty"`
}

// Layout is where a canvas draws each step, by step name. The start and end
// are ":start" and ":end".
type Layout map[string]Position

// Position is a point on a canvas.
type Position struct {
	X float64 `json:"x" yaml:"x"`
	Y float64 `json:"y" yaml:"y"`
}

// The most a layout holds, and how far from the middle a step may be.
const (
	maxLayoutSteps = 1000
	maxLayoutReach = 1e6
)

// check refuses a layout too big to be a canvas's.
func (l Layout) check() error {
	if len(l) > maxLayoutSteps {
		return fmt.Errorf("layout: at most %d steps", maxLayoutSteps)
	}
	for name, at := range l {
		if name == "" || len(name) > 200 {
			return fmt.Errorf("layout: %q is not a step name", name)
		}
		for _, value := range []float64{at.X, at.Y} {
			if math.IsNaN(value) || math.Abs(value) > maxLayoutReach {
				return fmt.Errorf("layout: %s is off the canvas", name)
			}
		}
	}
	return nil
}

// BudgetSpec is what one run may spend: tokens, dollars, or both. A pipeline
// that extends another changes only the fields it sets.
type BudgetSpec struct {
	Tokens *int64   `json:"tokens,omitempty" yaml:"tokens,omitempty"`
	Cost   *float64 `json:"cost,omitempty" yaml:"cost,omitempty"`
}

// LoopSpec is a loop: steps that run in turn until Until holds, at most Max
// times.
type LoopSpec struct {
	Max   int        `json:"max" yaml:"max"`
	Until string     `json:"until" yaml:"until"`
	Steps []StepSpec `json:"steps" yaml:"steps"`
}

// InputSpec is one named input a pipeline takes. With no default, it is
// required.
type InputSpec struct {
	Description string  `json:"description,omitempty" yaml:"description,omitempty"`
	Default     *string `json:"default,omitempty" yaml:"default,omitempty"`
}

// OnMergeSpec is the pipelines a job starts once its pull request merges. An
// empty, set list clears what a base pipeline started.
type OnMergeSpec []TargetSpec

// TargetSpec names a pipeline to start, with the inputs to give it. On a
// trigger that changes a base pipeline's, a set but empty Vars clears the base
// trigger's vars.
type TargetSpec struct {
	Pipeline string             `json:"pipeline,omitempty" yaml:"pipeline,omitempty"`
	Vars     *map[string]string `json:"vars,omitempty" yaml:"vars,omitempty"`
}

// StepSpec is one step. It does one of four things: runs an agent, runs a
// shell command, waits at a gate for a person, or starts another pipeline. In
// a pipeline that extends another, a step with none of them changes the base
// step of the same name.
type StepSpec struct {
	Name        string      `json:"name" yaml:"name"`
	Before      string      `json:"before,omitempty" yaml:"before,omitempty"`
	After       string      `json:"after,omitempty" yaml:"after,omitempty"`
	Agent       string      `json:"agent,omitempty" yaml:"agent,omitempty"`
	Run         string      `json:"run,omitempty" yaml:"run,omitempty"`
	Gate        *GateSpec   `json:"gate,omitempty" yaml:"gate,omitempty"`
	Trigger     *TargetSpec `json:"trigger,omitempty" yaml:"trigger,omitempty"`
	Timeout     string      `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	IdleTimeout string      `json:"idle_timeout,omitempty" yaml:"idle_timeout,omitempty"`
	Harness     string      `json:"harness,omitempty" yaml:"harness,omitempty"`
	Model       string      `json:"model,omitempty" yaml:"model,omitempty"`
	// If is the condition the step runs on. Set but empty, it clears the
	// base step's condition.
	If *string `json:"if,omitempty" yaml:"if,omitempty"`
	// ContinueOnError lets the run go on after an agent or run step fails.
	ContinueOnError *bool `json:"continue_on_error,omitempty" yaml:"continue_on_error,omitempty"`
	// Task is the file in $MACHINIST_DIR an agent step works on instead of
	// the job's prompt. Set but empty, it clears the base step's.
	Task *string `json:"task,omitempty" yaml:"task,omitempty"`
	// Prompt is added to the system prompt of the agents an agent or run
	// step runs, for this step alone, so an agent's own prompt can stay
	// generic. Set but empty, it clears the base step's.
	Prompt *string `json:"prompt,omitempty" yaml:"prompt,omitempty"`
	// Hide lists workspace paths taken out of the working tree while the
	// step runs. Set but empty, it clears the base step's.
	Hide *[]string `json:"hide,omitempty" yaml:"hide,omitempty"`
	// Image is the container image an agent or run step runs in, in place
	// of the job's. Set but empty, it clears the base step's.
	Image *string `json:"image,omitempty" yaml:"image,omitempty"`
	// Services are containers that start before an agent or run step and
	// stop after it. Set but empty, it clears the base step's.
	Services *[]ServiceSpec `json:"services,omitempty" yaml:"services,omitempty"`
	// Parallel makes the step a group whose branches run side by side.
	Parallel *[]StepSpec `json:"parallel,omitempty" yaml:"parallel,omitempty"`
	// Loop makes the step a loop.
	Loop *LoopSpec `json:"loop,omitempty" yaml:"loop,omitempty"`
	// Uses puts a block's steps in the pipeline in this step's place.
	Uses string `json:"uses,omitempty" yaml:"uses,omitempty"`
}

// Commands lists the step and, for a group or a loop, the steps it holds.
func (s StepSpec) Commands() []StepSpec {
	all := []StepSpec{s}
	if s.Parallel != nil {
		all = append(all, *s.Parallel...)
	}
	if s.Loop != nil {
		all = append(all, s.Loop.Steps...)
	}
	return all
}

// ServiceSpec is a container a step reaches by Name on the job's own
// network, such as a database, or the project's backend run from the
// workspace.
type ServiceSpec struct {
	Name  string `json:"name" yaml:"name"`
	Image string `json:"image" yaml:"image"`
	// Run, when set, is the shell command the service runs instead of its
	// image's own.
	Run string            `json:"run,omitempty" yaml:"run,omitempty"`
	Env map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	// Port is the TCP port the step waits for before it starts, up to
	// ReadyTimeout.
	Port         int    `json:"port,omitempty" yaml:"port,omitempty"`
	ReadyTimeout string `json:"ready_timeout,omitempty" yaml:"ready_timeout,omitempty"`
	// Workspace mounts the job's workspace, read-only, as the service's
	// working directory.
	Workspace bool `json:"workspace,omitempty" yaml:"workspace,omitempty"`
}

// GateSpec stops the job until a person approves it. Its fields are pointers
// so a step that changes a base pipeline's gate can set just one of them.
type GateSpec struct {
	Message *string `json:"message,omitempty" yaml:"message,omitempty"`
	Timeout *string `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Details *string `json:"details,omitempty" yaml:"details,omitempty"`
}

// AgentSpec is an agent as it is stored and edited.
type AgentSpec struct {
	Harness string `json:"harness"`
	Model   string `json:"model,omitempty"`
	Command string `json:"command,omitempty"`
	// Tools are the built-in tools the agent may use; none means the
	// harness's default set.
	Tools []string `json:"tools,omitempty"`
	// MCP names the factory's MCP servers the agent may use.
	MCP []string `json:"mcp,omitempty"`
	// MCPTools are the only tools the agent may use of some of those
	// servers, by server. Every other server gives all its tools.
	MCPTools map[string][]string `json:"mcp_tools,omitempty"`
	Prompt   string              `json:"prompt"`
}

// agentSpecOf is an agent read from its file, as it is stored.
func agentSpecOf(agent harness.Agent) AgentSpec {
	return AgentSpec{Harness: agent.Harness, Model: agent.Model, Command: agent.Program, Tools: agent.Tools, MCP: agent.MCP, MCPTools: agent.MCPTools, Prompt: agent.Prompt}
}

// File is the agent as an agents/<name>.md file, which steps read from the
// run's control directory.
func (a AgentSpec) File() string {
	front := struct {
		Harness string     `yaml:"harness"`
		Model   string     `yaml:"model,omitempty"`
		Command string     `yaml:"command,omitempty"`
		Tools   []string   `yaml:"tools,omitempty,flow"`
		MCP     *yaml.Node `yaml:"mcp,omitempty"`
	}{Harness: a.Harness, Model: a.Model, Command: a.Command, Tools: a.Tools}
	if len(a.MCP) > 0 {
		front.MCP = harness.MCPNode(a.MCP, a.MCPTools)
	}
	body, err := yaml.Marshal(front)
	if err != nil {
		// Strings and lists of strings always encode.
		panic(err)
	}
	return "---\n" + string(body) + "---\n" + strings.TrimSpace(strings.ReplaceAll(a.Prompt, "\r\n", "\n")) + "\n"
}

// YAML is the pipeline as a pipeline file.
func (p PipelineSpec) YAML() (string, error) {
	body, err := yaml.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// ParsePipelineSpec reads a pipeline file, in any of the forms it may take,
// into its one long form.
func ParsePipelineSpec(name, body string) (PipelineSpec, error) {
	var spec PipelineSpec
	if err := config.DecodeStrict(name, []byte(body), &spec); err != nil {
		return PipelineSpec{}, err
	}
	// A null on_merge clears what a base pipeline started, but YAML leaves a
	// null pointer unset, so look for it.
	if spec.OnMerge == nil {
		var document yaml.Node
		if yaml.Unmarshal([]byte(body), &document) == nil && len(document.Content) == 1 {
			top := document.Content[0]
			for i := 0; i+1 < len(top.Content); i += 2 {
				if top.Content[i].Value == "on_merge" && top.Content[i+1].Tag == "!!null" {
					spec.OnMerge = &OnMergeSpec{}
				}
			}
		}
	}
	return spec, nil
}

// UnmarshalYAML reads a gate given as its message alone, or as a mapping. A
// null timeout or details is kept as set and empty, which clears a base
// pipeline's.
func (g *GateSpec) UnmarshalYAML(value *yaml.Node) error {
	var raw rawGateYAML
	if err := raw.UnmarshalYAML(value); err != nil {
		return err
	}
	*g = GateSpec{}
	if raw.hasMessage {
		g.Message = &raw.message
	}
	if raw.hasTimeout {
		g.Timeout = &raw.timeout
	}
	if raw.hasDetails {
		g.Details = &raw.details
	}
	return nil
}

// UnmarshalYAML reads a step's trigger, given as a pipeline name alone or as
// a mapping, where the older key preset may stand for pipeline.
func (t *TargetSpec) UnmarshalYAML(value *yaml.Node) error {
	var raw rawTriggerYAML
	if err := raw.UnmarshalYAML(value); err != nil {
		return err
	}
	*t = TargetSpec{Pipeline: raw.preset}
	switch {
	case raw.hasVars && raw.vars == nil:
		// vars: null clears the vars of the base pipeline's trigger.
		t.Vars = &map[string]string{}
	case len(raw.vars) > 0:
		t.Vars = &raw.vars
	}
	return nil
}

// MarshalYAML writes a set but empty Vars as vars: null, which clears the
// vars of the base pipeline's trigger.
func (t TargetSpec) MarshalYAML() (any, error) {
	type plain TargetSpec
	if t.Vars == nil || len(*t.Vars) > 0 {
		return plain(t), nil
	}
	node := &yaml.Node{Kind: yaml.MappingNode}
	if t.Pipeline != "" {
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "pipeline"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: t.Pipeline})
	}
	node.Content = append(node.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: "vars"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"})
	return node, nil
}

// UnmarshalYAML reads on_merge given as one mapping, or as a list of them.
func (o *OnMergeSpec) UnmarshalYAML(value *yaml.Node) error {
	decode := func(node *yaml.Node) (TargetSpec, error) {
		if node.Kind != yaml.MappingNode {
			return TargetSpec{}, fmt.Errorf("line %d: on_merge entry must be a mapping", node.Line)
		}
		pipeline, _, vars, hasVars, err := unmarshalTriggerMapping(node, "on_merge")
		if err != nil {
			return TargetSpec{}, err
		}
		target := TargetSpec{Pipeline: pipeline}
		if hasVars && len(vars) > 0 {
			target.Vars = &vars
		}
		return target, nil
	}
	switch value.Kind {
	case yaml.MappingNode:
		target, err := decode(value)
		if err != nil {
			return err
		}
		*o = OnMergeSpec{target}
		return nil
	case yaml.SequenceNode:
		targets := OnMergeSpec{}
		for _, item := range value.Content {
			target, err := decode(item)
			if err != nil {
				return err
			}
			targets = append(targets, target)
		}
		*o = targets
		return nil
	}
	return fmt.Errorf("line %d: on_merge must be a mapping or list of mappings", value.Line)
}
