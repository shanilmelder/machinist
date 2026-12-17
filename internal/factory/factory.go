// Package factory checks a team's pipelines, agents, scripts and prompts and
// builds what jobs run on. They live in the database; a factory folder is read
// only to import it, and the starter factory ships inside the binary.
package factory

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/flow"
	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/triggers"
	"go.yaml.in/yaml/v3"
)

const (
	maxFileBytes = 1 << 20
	// maxStepPromptBytes bounds a step's prompt, which a step's agents get in
	// their environment.
	maxStepPromptBytes = 32 << 10
	// MaxInputBytes caps the UTF-8 byte length of a preset input default or value.
	MaxInputBytes = 1024
	// MaxGateMessageBytes caps the UTF-8 byte length of a gate's message.
	MaxGateMessageBytes = 1024
	// ReservedInputRepo is the built-in repo variable, which presets cannot redeclare.
	ReservedInputRepo = "repo"
)

var (
	validName      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	validInputName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// ValidName reports whether name is a valid preset, agent, step, or automation name.
func ValidName(name string) bool { return validName.MatchString(name) }

// ValidInputName reports whether name is a valid preset input name.
func ValidInputName(name string) bool { return validInputName.MatchString(name) }

// ValidateInputValue checks that an input default or runtime value is valid UTF-8,
// contains no NUL bytes, and is at most MaxInputBytes bytes long.
func ValidateInputValue(name, value string) error {
	if strings.ContainsRune(value, '\x00') {
		return fmt.Errorf("var %q must not contain NUL bytes", name)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("var %q must be valid UTF-8", name)
	}
	if len(value) > MaxInputBytes {
		return fmt.Errorf("var %q must be at most %d bytes", name, MaxInputBytes)
	}
	return nil
}

// Input is one declared variable on a preset. A nil Default means the input is
// required; a non-nil Default (including empty string) makes it optional.
type Input struct {
	Description string  `json:"description,omitempty"`
	Default     *string `json:"default,omitempty"`
}

// Required reports whether this input must be supplied by the caller.
func (in Input) Required() bool { return in.Default == nil }

func cloneInput(in Input) Input {
	copied := Input{Description: in.Description}
	if in.Default != nil {
		value := *in.Default
		copied.Default = &value
	}
	return copied
}

func cloneInputs(inputs map[string]Input) map[string]Input {
	if len(inputs) == 0 {
		return nil
	}
	copied := make(map[string]Input, len(inputs))
	for name, in := range inputs {
		copied[name] = cloneInput(in)
	}
	return copied
}

// TriggerSpec describes a downstream preset triggered automatically (such as on_merge).
type TriggerSpec struct {
	Preset string            `json:"preset"`
	Vars   map[string]string `json:"vars,omitempty"`
}

func cloneTriggerSpec(spec TriggerSpec) TriggerSpec {
	copied := TriggerSpec{Preset: spec.Preset}
	if len(spec.Vars) > 0 {
		copied.Vars = maps.Clone(spec.Vars)
	}
	return copied
}

func cloneTriggerSpecs(specs []TriggerSpec) []TriggerSpec {
	if len(specs) == 0 {
		return nil
	}
	copied := make([]TriggerSpec, len(specs))
	for i, spec := range specs {
		copied[i] = cloneTriggerSpec(spec)
	}
	return copied
}

// Preset is a straight list of steps. Every job of a preset runs the same
// steps, in order, in one empty workspace.
type Preset struct {
	Name string
	// Description says in a sentence what a job on this preset does. The New
	// job form shows it under the preset picker.
	Description string
	// Extends is the base preset this preset inherited from, if any.
	Extends string
	// Timeout covers all steps together. Zero means the server's run deadline.
	Timeout time.Duration
	// Harness and Model override every agent invoked in this preset unless a
	// step sets its own override.
	Harness string
	Model   string
	// RunsOn names the runner labels a host must advertise to claim jobs of
	// this preset. Empty matches any runner.
	RunsOn []string
	// Rules are the shared prompts every agent of the preset follows as its
	// rules, by name, in order. None means no rules. Each agent and run step
	// carries them.
	Rules []string
	// Inputs are the named parameters this preset accepts, injected into steps
	// as MACHINIST_INPUT_<UPPER(NAME)>.
	Inputs map[string]Input
	// OnMerge lists downstream presets started automatically once a job's pull
	// request merges.
	OnMerge []TriggerSpec
	Steps   []runner.Step
	// Budget, when set, is what one run may spend on agents.
	Budget *runner.Budget
	// Keep lists the control-directory paths a checkpoint saves and a
	// resumed run puts back.
	Keep []string
	// Image, when set, is the container image the pipeline's jobs run in,
	// in place of their project's.
	Image string

	// inheritedNonEmpty records optional inputs on this preset that are
	// inherited (directly or across a chained trigger/on_merge graph) to
	// satisfy a downstream preset's required input, mapped to the downstream
	// preset name that requires it. Such inputs may be omitted (using their
	// non-empty default) but cannot be given an empty string value.
	inheritedNonEmpty map[string]string
	nonEmptyComputed  bool
}

// RequiredInputs returns the sorted names of inputs that have no default.
func (p Preset) RequiredInputs() []string {
	var required []string
	for name, in := range p.Inputs {
		if in.Required() {
			required = append(required, name)
		}
	}
	sort.Strings(required)
	return required
}

type emptyInheritedVar struct {
	name   string
	target string
}

// ResolveVars validates provided preset input vars (excluding built-in repo)
// against p.Inputs, checks value limits, rejects unknown or missing required
// inputs (as well as empty values for optional inputs inherited to satisfy a
// downstream trigger or on_merge required input), and applies defaults. It
// returns nil when the preset declares no inputs.
func (p Preset) ResolveVars(provided map[string]string) (map[string]string, error) {
	var unknown []string
	for name := range provided {
		if _, ok := p.Inputs[name]; !ok {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("unknown vars: %s", strings.Join(unknown, ", "))
	}
	for _, name := range slices.Sorted(maps.Keys(provided)) {
		if err := ValidateInputValue(name, provided[name]); err != nil {
			return nil, err
		}
	}
	if len(p.Inputs) == 0 {
		return nil, nil
	}
	var missing []string
	var emptyInherited []emptyInheritedVar
	resolved := make(map[string]string, len(p.Inputs))
	for _, name := range slices.Sorted(maps.Keys(p.Inputs)) {
		spec := p.Inputs[name]
		value, ok := provided[name]
		if ok {
			if spec.Required() && value == "" {
				missing = append(missing, name)
				continue
			}
			if value == "" {
				if target, nonEmpty := p.inheritedNonEmpty[name]; nonEmpty {
					emptyInherited = append(emptyInherited, emptyInheritedVar{name: name, target: target})
					continue
				}
			}
			resolved[name] = value
			continue
		}
		if spec.Required() {
			missing = append(missing, name)
			continue
		}
		def := *spec.Default
		if def == "" {
			if target, nonEmpty := p.inheritedNonEmpty[name]; nonEmpty {
				emptyInherited = append(emptyInherited, emptyInheritedVar{name: name, target: target})
				continue
			}
		}
		resolved[name] = def
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required vars: %s", strings.Join(missing, ", "))
	}
	if len(emptyInherited) > 0 {
		if len(emptyInherited) == 1 {
			e := emptyInherited[0]
			if e.target != "" {
				return nil, fmt.Errorf("var %q must not be empty (required by downstream pipeline %q)", e.name, e.target)
			}
			return nil, fmt.Errorf("var %q must not be empty", e.name)
		}
		parts := make([]string, len(emptyInherited))
		for i, e := range emptyInherited {
			if e.target != "" {
				parts[i] = fmt.Sprintf("%q (required by downstream pipeline %q)", e.name, e.target)
			} else {
				parts[i] = fmt.Sprintf("%q", e.name)
			}
		}
		return nil, fmt.Errorf("vars must not be empty: %s", strings.Join(parts, ", "))
	}
	return resolved, nil
}

func cloneGate(gate *runner.Gate) *runner.Gate {
	if gate == nil {
		return nil
	}
	copied := *gate
	return &copied
}

func cloneTrigger(trigger *runner.Trigger) *runner.Trigger {
	if trigger == nil {
		return nil
	}
	copied := runner.Trigger{Preset: trigger.Preset}
	if len(trigger.Vars) > 0 {
		copied.Vars = maps.Clone(trigger.Vars)
	}
	return &copied
}

// EffectiveStep returns step with preset-level harness and model overrides
// applied when the step does not override them itself.
func (p Preset) EffectiveStep(step runner.Step) runner.Step {
	step.Gate = cloneGate(step.Gate)
	step.Trigger = cloneTrigger(step.Trigger)
	step.Hide = slices.Clone(step.Hide)
	if step.Gate != nil || step.Trigger != nil {
		return step
	}
	if step.Parallel != nil {
		branches := make([]runner.Step, len(step.Parallel))
		for index, branch := range step.Parallel {
			branches[index] = p.EffectiveStep(branch)
		}
		step.Parallel = branches
		return step
	}
	if step.Loop != nil {
		loop := *step.Loop
		loop.Steps = make([]runner.Step, len(step.Loop.Steps))
		for index, inner := range step.Loop.Steps {
			loop.Steps[index] = p.EffectiveStep(inner)
		}
		step.Loop = &loop
		return step
	}
	step.Harness, step.Model = harness.MergeOverride(p.Harness, p.Model, step.Harness, step.Model)
	return step
}

// RequiredFeatures lists the runner features the pipeline's steps need, such
// as protocol.FeatureControlFlow. A runner without one of them would run the
// pipeline wrongly, so it is never given it.
func (p Preset) RequiredFeatures() []string {
	var features []string
	for _, step := range p.Steps {
		for _, feature := range step.RequiredFeatures() {
			if !slices.Contains(features, feature) {
				features = append(features, feature)
			}
		}
	}
	// The runners that run loops keep budgets.
	if p.Budget != nil && !slices.Contains(features, protocol.FeatureLoops) {
		features = append(features, protocol.FeatureLoops)
	}
	// An older runner would resume without the kept paths.
	if len(p.Keep) > 0 {
		features = append(features, protocol.FeatureKeep)
	}
	slices.Sort(features)
	return features
}

// JobImage is the image p's jobs run in: the pipeline's, or else the
// project's. Empty means the runner's own.
func (p Preset) JobImage(projectImage string) string {
	if p.Image != "" {
		return p.Image
	}
	return projectImage
}

// Images lists, once each, the images a job of p in a project with
// projectImage needs a runner to allow: the job's own, and those its steps
// and their services name.
func (p Preset) Images(projectImage string) []string {
	images := []string{}
	if image := p.JobImage(projectImage); image != "" {
		images = append(images, image)
	}
	for _, image := range runner.Images(p.Steps) {
		if !slices.Contains(images, image) {
			images = append(images, image)
		}
	}
	return images
}

// WithOverride returns a copy of p with run-level harness and model overrides
// applied on top of every step's effective override.
func (p Preset) WithOverride(harnessName, model string) Preset {
	if harnessName == "" && model == "" {
		return p
	}
	overridden := p
	// Every step's effective harness/model is materialized below; clear the
	// preset-level defaults so subsequent EffectiveStep calls do not reapply a
	// preset model onto a step whose model was cleared by a harness switch.
	overridden.Harness, overridden.Model = "", ""
	overridden.OnMerge = cloneTriggerSpecs(p.OnMerge)
	overridden.Budget = cloneBudget(p.Budget)
	overridden.Keep = slices.Clone(p.Keep)
	if len(p.inheritedNonEmpty) > 0 {
		overridden.inheritedNonEmpty = maps.Clone(p.inheritedNonEmpty)
	}
	overridden.Steps = make([]runner.Step, len(p.Steps))
	for index, step := range p.Steps {
		effective := p.EffectiveStep(step)
		switch {
		case effective.Parallel != nil:
			for b, branch := range effective.Parallel {
				effective.Parallel[b].Harness, effective.Parallel[b].Model = harness.MergeOverride(branch.Harness, branch.Model, harnessName, model)
			}
		case effective.Loop != nil:
			for b, inner := range effective.Loop.Steps {
				if inner.Gate != nil {
					continue
				}
				effective.Loop.Steps[b].Harness, effective.Loop.Steps[b].Model = harness.MergeOverride(inner.Harness, inner.Model, harnessName, model)
			}
		case effective.Gate == nil && effective.Trigger == nil:
			effective.Harness, effective.Model = harness.MergeOverride(effective.Harness, effective.Model, harnessName, model)
		}
		overridden.Steps[index] = effective
	}
	return overridden
}

type Automation struct {
	Name       string
	Repo       string
	BaseBranch string
	Preset     string
	Harness    string
	Model      string
	RunsOn     []string
	Vars       map[string]string
	Prompt     string
	Cron       *triggers.Cron
	// OwnerUserID is the person whose runner runs the automation's scheduled
	// jobs. Only automations made in the web app have one.
	OwnerUserID string
}

type Factory struct {
	Presets map[string]Preset
	// Automations come from an automations folder a factory was read from.
	// Automations made in the web app live in the database instead.
	Automations []Automation
	// Agents are the agents by name. A step with agent: <name> runs one.
	Agents map[string]harness.Agent
	// Files are the agents as agents/<name>.md, and the MCP servers
	// mcp/*.json, shared prompts/*.md and scripts/*, by path. Every run
	// carries them into its control directory, where steps read them.
	Files map[string]string
}

// Every run carries the factory's files, so they share one size limit.
const maxFactoryFiles = 4 << 20

// Source is everything a factory is built from: what the database holds, or
// what a factory folder held before it was imported.
type Source struct {
	Pipelines map[string]PipelineSpec
	Agents    map[string]AgentSpec
	// Files are the mcp/*.json, scripts/* and prompts/*.md, by path.
	Files       map[string]string
	Automations []Automation
	// Blocks are steps pipelines use by name. See BlockSpec.
	Blocks map[string]BlockSpec
}

// Build checks a source and makes the factory jobs run on.
func Build(source Source) (*Factory, error) {
	factory := &Factory{Presets: map[string]Preset{}, Agents: map[string]harness.Agent{}, Files: map[string]string{}}
	total := 0
	for _, name := range slices.Sorted(maps.Keys(source.Agents)) {
		if !validName.MatchString(name) {
			return nil, fmt.Errorf("agent: invalid name %q", name)
		}
		for _, server := range slices.Sorted(maps.Keys(source.Agents[name].MCPTools)) {
			if !slices.Contains(source.Agents[name].MCP, server) {
				return nil, fmt.Errorf("agent: %s: limits the tools of MCP server %s, which it does not use", name, server)
			}
		}
		body := source.Agents[name].File()
		agent, err := harness.ParseAgent(name, body)
		if err != nil {
			return nil, fmt.Errorf("agent: %s: %w", name, err)
		}
		factory.Agents[name] = agent
		factory.Files["agents/"+name+".md"] = body
		total += len(body)
	}
	for _, path := range slices.Sorted(maps.Keys(source.Files)) {
		if err := ValidFilePath(path); err != nil {
			return nil, err
		}
		body := source.Files[path]
		if len(body) > maxFileBytes {
			return nil, fmt.Errorf("%s must be under 1 MiB", path)
		}
		factory.Files[path] = body
		total += len(body)
	}
	if total > maxFactoryFiles {
		return nil, fmt.Errorf("agents, MCP servers, prompts and scripts must add up to less than %d MiB", maxFactoryFiles>>20)
	}
	if err := checkMCP(factory); err != nil {
		return nil, err
	}
	rawPresets := map[string]rawPreset{}
	for _, name := range slices.Sorted(maps.Keys(source.Pipelines)) {
		if !validName.MatchString(name) {
			return nil, fmt.Errorf("pipeline: invalid name %q", name)
		}
		if err := source.Pipelines[name].Layout.check(); err != nil {
			return nil, fmt.Errorf("pipeline: %s: %w", name, err)
		}
		spec, err := expandBlocks(source.Pipelines[name], source.Blocks)
		if err != nil {
			return nil, fmt.Errorf("pipeline: %s: %w", name, err)
		}
		// Where the canvas draws steps is for the editor alone.
		spec.Layout = nil
		body, err := spec.YAML()
		if err != nil {
			return nil, fmt.Errorf("pipeline: %s: %w", name, err)
		}
		preset, err := parsePreset(name, body, factory.Agents)
		if err != nil {
			return nil, fmt.Errorf("pipeline: %s: %w", name, err)
		}
		rawPresets[name] = preset
	}
	if len(rawPresets) == 0 {
		return nil, errors.New("there are no pipelines")
	}
	presets, err := resolvePresets(rawPresets)
	if err != nil {
		return nil, fmt.Errorf("pipeline: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(source.Blocks)) {
		if err := checkBlock(name, source.Blocks[name], factory.Agents, rawPresets); err != nil {
			return nil, fmt.Errorf("block: %w", err)
		}
	}
	factory.Presets = presets
	if err := factory.checkRules(); err != nil {
		return nil, err
	}
	if err := factory.checkAgentAccess(); err != nil {
		return nil, err
	}
	factory.Automations = slices.Clone(source.Automations)
	return factory, nil
}

// checkMCP checks every MCP server file, and that each agent's MCP servers
// are there.
func checkMCP(factory *Factory) error {
	for _, path := range slices.Sorted(maps.Keys(factory.Files)) {
		if !strings.HasPrefix(path, "mcp/") {
			continue
		}
		if _, err := harness.ParseMCPServer(factory.Files[path]); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(factory.Agents)) {
		for _, server := range factory.Agents[name].MCP {
			if _, ok := factory.Files[harness.MCPPath(server)]; !ok {
				return fmt.Errorf("agent: %s: there is no MCP server %s; add %s", name, server, harness.MCPPath(server))
			}
		}
	}
	return nil
}

// normalizeRules reads a pipeline's rules: shared prompt names, given as
// rules or prompts/rules.md, each once, in order.
func normalizeRules(names []string) ([]string, error) {
	rules := []string{}
	for _, name := range names {
		name = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(name), "prompts/"), ".md")
		if !validName.MatchString(name) {
			return nil, fmt.Errorf("rules: %q is not the name of a prompt", name)
		}
		if !slices.Contains(rules, name) {
			rules = append(rules, name)
		}
	}
	return rules, nil
}

// presetRules is a preset's rules, or nil for none.
func presetRules(preset rawPreset) []string {
	if len(preset.rules) == 0 {
		return nil
	}
	return slices.Clone(preset.rules)
}

// checkRules refuses a pipeline whose rules name a prompt that is not there.
func (f *Factory) checkRules() error {
	for _, name := range slices.Sorted(maps.Keys(f.Presets)) {
		for _, rule := range f.Presets[name].Rules {
			if _, ok := f.Files["prompts/"+rule+".md"]; !ok {
				return fmt.Errorf("pipeline: %s: rules: there is no prompt %s; add prompts/%s.md", name, rule, rule)
			}
		}
	}
	return nil
}

// checkAgentAccess refuses a step that runs an agent with tools or MCP
// servers on a harness that cannot limit them, such as a step that switches
// a Claude agent to Codex.
func (f *Factory) checkAgentAccess() error {
	for _, name := range slices.Sorted(maps.Keys(f.Presets)) {
		preset := f.Presets[name]
		for _, step := range preset.Steps {
			for _, agent := range f.stepResolvedAgents(preset.EffectiveStep(step)) {
				if err := agent.CheckAccess(); err != nil {
					return fmt.Errorf("pipeline: %s: step %s: %w", name, step.Name, err)
				}
			}
		}
	}
	return nil
}

// RequiredFeatures lists the runner features a pipeline needs: its steps',
// and agent access when an agent it runs sets tools or MCP servers.
func (f *Factory) RequiredFeatures(preset Preset) []string {
	features := preset.RequiredFeatures()
	if !slices.Contains(features, protocol.FeatureAgentAccess) {
	limited:
		for _, step := range preset.Steps {
			for _, agent := range f.stepResolvedAgents(preset.EffectiveStep(step)) {
				if agent.Limited() {
					features = append(features, protocol.FeatureAgentAccess)
					break limited
				}
			}
		}
	}
	if len(f.OAuthServers(preset)) > 0 && !slices.Contains(features, protocol.FeatureMCPOAuth) {
		features = append(features, protocol.FeatureMCPOAuth)
	}
	return features
}

// OAuthServers are the MCP servers that sign in with OAuth which the preset's
// agents use, sorted: the ones a run of it needs access tokens for.
func (f *Factory) OAuthServers(preset Preset) []string {
	var servers []string
	for _, step := range preset.Steps {
		for _, agent := range f.stepResolvedAgents(preset.EffectiveStep(step)) {
			for _, name := range agent.MCP {
				if slices.Contains(servers, name) {
					continue
				}
				if server, err := harness.ParseMCPServer(f.Files[harness.MCPPath(name)]); err == nil && server.UsesOAuth() {
					servers = append(servers, name)
				}
			}
		}
	}
	slices.Sort(servers)
	return servers
}

// RunFiles are the files a run carries to a runner with features. A runner
// from before agent access refuses mcp/ files, and runs no agent that needs
// them, so it is not sent them.
func (f *Factory) RunFiles(features []string) map[string]string {
	if slices.Contains(features, protocol.FeatureAgentAccess) {
		return f.Files
	}
	files := make(map[string]string, len(f.Files))
	for path, body := range f.Files {
		if !strings.HasPrefix(path, "mcp/") {
			files[path] = body
		}
	}
	return files
}

// ValidFilePath checks the path of a script, shared prompt or MCP server.
func ValidFilePath(path string) error {
	if !runner.FilePath.MatchString(path) || strings.Contains(path, "..") || strings.HasPrefix(path, "agents/") {
		return fmt.Errorf("%q must be scripts/<name>, prompts/<name>.md or mcp/<name>.json", path)
	}
	if strings.HasPrefix(path, "prompts/") && !strings.HasSuffix(path, ".md") {
		return fmt.Errorf("%q: a prompt's name ends in .md", path)
	}
	if name, ok := strings.CutPrefix(path, "mcp/"); ok {
		if base, ok := strings.CutSuffix(name, ".json"); !ok || !validName.MatchString(base) {
			return fmt.Errorf("%q: an MCP server is mcp/<name>.json, with a name of letters, digits, dashes and underscores", path)
		}
	}
	return nil
}

// Load reads and checks a factory folder.
func Load(directory string) (*Factory, error) {
	source, err := ReadDir(directory)
	if err != nil {
		return nil, err
	}
	return Build(source)
}

// ReadDir reads a factory folder. See ReadFS.
func ReadDir(directory string) (Source, error) {
	return ReadFS(os.DirFS(directory))
}

// ReadFS reads a factory laid out as files: pipelines/*.yaml (or the older
// presets/), agents/*.md, blocks/*.yaml, mcp/*.json, scripts/*, prompts/*.md and automations/*.md. Only
// regular files are read, so a link cannot carry another file into runs.
func ReadFS(fsys fs.FS) (Source, error) {
	source := Source{Pipelines: map[string]PipelineSpec{}, Agents: map[string]AgentSpec{}, Files: map[string]string{}, Blocks: map[string]BlockSpec{}}
	if err := eachFile(fsys, "agents", ".md", func(name, body string) error {
		agent, err := harness.ParseAgent(name, body)
		if err != nil {
			return err
		}
		source.Agents[name] = agentSpecOf(agent)
		return nil
	}); err != nil {
		return Source{}, fmt.Errorf("agent: %w", err)
	}
	for _, subdir := range []string{"pipelines", "presets"} {
		if err := eachFile(fsys, subdir, ".toml", func(name, _ string) error {
			return fmt.Errorf("%s/%s.toml is TOML, and Machinist now reads YAML. Rewrite it as %s/%s.yaml", subdir, name, subdir, name)
		}); err != nil {
			return Source{}, fmt.Errorf("pipeline: %w", err)
		}
	}
	pipelineSources := map[string]string{}
	for _, subdir := range []string{"pipelines", "presets"} {
		if err := eachFile(fsys, subdir, ".yaml", func(name, body string) error {
			relPath := subdir + "/" + name + ".yaml"
			if prev, exists := pipelineSources[name]; exists {
				return fmt.Errorf("duplicate pipeline %q defined in both %s and %s", name, prev, relPath)
			}
			spec, err := ParsePipelineSpec(name, body)
			if err != nil {
				return err
			}
			source.Pipelines[name] = spec
			pipelineSources[name] = relPath
			return nil
		}); err != nil {
			return Source{}, fmt.Errorf("pipeline: %w", err)
		}
	}
	if err := eachFile(fsys, "blocks", ".yaml", func(name, body string) error {
		spec, err := ParseBlockSpec(name, body)
		if err != nil {
			return err
		}
		source.Blocks[name] = spec
		return nil
	}); err != nil {
		return Source{}, fmt.Errorf("block: %w", err)
	}
	for _, kind := range []struct{ directory, suffix string }{{"mcp", ".json"}, {"prompts", ".md"}, {"scripts", ""}} {
		entries, err := regularFiles(fsys, kind.directory)
		if err != nil {
			return Source{}, err
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry, kind.suffix) {
				continue
			}
			relative := kind.directory + "/" + entry
			if !runner.FilePath.MatchString(relative) {
				return Source{}, fmt.Errorf("%s: invalid file name", relative)
			}
			body, err := readFile(fsys, relative)
			if err != nil {
				return Source{}, fmt.Errorf("%s: %w", relative, err)
			}
			source.Files[relative] = body
		}
	}
	if err := eachFile(fsys, "automations", ".md", func(name, body string) error {
		automation, err := parseAutomation(name, body)
		if err != nil {
			return err
		}
		source.Automations = append(source.Automations, automation)
		return nil
	}); err != nil {
		return Source{}, fmt.Errorf("automation: %w", err)
	}
	return source, nil
}

// Preset finds a pipeline by name.
func (f *Factory) Preset(name string) (Preset, bool) {
	if f == nil {
		return Preset{}, false
	}
	preset, ok := f.Presets[name]
	if !ok {
		return Preset{}, false
	}
	if !preset.nonEmptyComputed && len(preset.Inputs) > 0 && hasTriggers(preset) {
		preset.inheritedNonEmpty = f.computeInheritedNonEmpty(name)
		preset.nonEmptyComputed = true
	}
	return preset, true
}

// Pipeline finds a pipeline by name.
func (f *Factory) Pipeline(name string) (Preset, bool) {
	return f.Preset(name)
}

func hasTriggers(p Preset) bool {
	if len(p.OnMerge) > 0 {
		return true
	}
	for _, step := range p.Steps {
		if step.Trigger != nil {
			return true
		}
	}
	return false
}

// computeInheritedNonEmpty computes inheritedNonEmpty for a preset on a Factory
// constructed directly in Go rather than via Load. It reads f.Presets without
// mutating it so concurrent Preset calls remain race-free.
func (f *Factory) computeInheritedNonEmpty(name string) map[string]string {
	memo := make(map[string]map[string]string)
	visiting := make(map[string]bool)
	var nonEmptyFor func(presetName string) map[string]string
	nonEmptyFor = func(presetName string) map[string]string {
		if cached, ok := memo[presetName]; ok {
			return cached
		}
		if visiting[presetName] {
			return nil
		}
		preset, ok := f.Presets[presetName]
		if !ok {
			return nil
		}
		visiting[presetName] = true
		required := make(map[string]string)
		targetLabel := preset.Name
		if targetLabel == "" {
			targetLabel = presetName
		}
		for _, req := range preset.RequiredInputs() {
			required[req] = targetLabel
		}
		for _, edge := range presetTriggerEdges(preset) {
			targetNonEmpty := nonEmptyFor(edge.target)
			for _, req := range slices.Sorted(maps.Keys(targetNonEmpty)) {
				if _, provided := edge.vars[req]; provided {
					continue
				}
				if _, inherited := preset.Inputs[req]; !inherited {
					continue
				}
				if _, exists := required[req]; !exists {
					required[req] = targetNonEmpty[req]
				}
			}
		}
		visiting[presetName] = false
		memo[presetName] = required
		return required
	}

	preset := f.Presets[name]
	required := nonEmptyFor(name)
	var inherited map[string]string
	for _, req := range slices.Sorted(maps.Keys(required)) {
		if in, ok := preset.Inputs[req]; ok && !in.Required() {
			if inherited == nil {
				inherited = make(map[string]string)
			}
			inherited[req] = required[req]
		}
	}
	return inherited
}

func parseDuration(field, value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration such as 30m, not %q", field, value)
	}
	return duration, nil
}

type rawPreset struct {
	name        string
	extends     string
	description string
	timeout     time.Duration
	harness     string
	model       string
	runsOn      []string
	hasRunsOn   bool
	rules       []string
	hasRules    bool
	inputs      map[string]Input
	onMerge     []TriggerSpec
	hasOnMerge  bool
	steps       []rawStep
	// budgetTokens and budgetCost are the budget's fields, each when set.
	budgetTokens *int64
	budgetCost   *float64
	keep         []string
	hasKeep      bool
	image        string
	hasImage     bool
}

type rawGate struct {
	message       string
	hasMessage    bool
	timeoutMillis int64
	hasTimeout    bool
	details       string
	hasDetails    bool
}

type rawGateYAML struct {
	set        bool
	message    string
	hasMessage bool
	timeout    string
	hasTimeout bool
	details    string
	hasDetails bool
}

func (g *rawGateYAML) UnmarshalYAML(value *yaml.Node) error {
	g.set = true
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag != "!!str" {
			return fmt.Errorf("line %d: gate must be a message string or mapping", value.Line)
		}
		g.message = value.Value
		g.hasMessage = true
		return nil
	case yaml.MappingNode:
		for i := 0; i < len(value.Content); i += 2 {
			keyNode := value.Content[i]
			valNode := value.Content[i+1]
			if keyNode.Kind != yaml.ScalarNode {
				return fmt.Errorf("line %d: gate key must be a string", keyNode.Line)
			}
			switch keyNode.Value {
			case "message":
				if g.hasMessage {
					return fmt.Errorf("line %d: duplicate gate key %q", keyNode.Line, keyNode.Value)
				}
				if valNode.Kind != yaml.ScalarNode || valNode.Tag != "!!str" {
					return fmt.Errorf("line %d: gate message must be a string", valNode.Line)
				}
				g.message = valNode.Value
				g.hasMessage = true
			case "timeout":
				if g.hasTimeout {
					return fmt.Errorf("line %d: duplicate gate key %q", keyNode.Line, keyNode.Value)
				}
				if valNode.Kind != yaml.ScalarNode || (valNode.Tag != "!!str" && valNode.Tag != "!!null") {
					return fmt.Errorf("line %d: gate timeout must be a duration string", valNode.Line)
				}
				if valNode.Tag != "!!null" {
					g.timeout = valNode.Value
				}
				g.hasTimeout = true
			case "details":
				if g.hasDetails {
					return fmt.Errorf("line %d: duplicate gate key %q", keyNode.Line, keyNode.Value)
				}
				if valNode.Kind != yaml.ScalarNode || (valNode.Tag != "!!str" && valNode.Tag != "!!null") {
					return fmt.Errorf("line %d: gate details must be a filename string", valNode.Line)
				}
				if valNode.Tag != "!!null" {
					g.details = valNode.Value
				}
				g.hasDetails = true
			default:
				return fmt.Errorf("unknown key gate.%s on line %d", keyNode.Value, keyNode.Line)
			}
		}
		return nil
	default:
		return fmt.Errorf("line %d: gate must be a message string or mapping", value.Line)
	}
}

type rawTrigger struct {
	preset    string
	hasPreset bool
	vars      map[string]string
	hasVars   bool
}

func cloneRawTrigger(trigger *rawTrigger) *rawTrigger {
	if trigger == nil {
		return nil
	}
	copied := *trigger
	if len(trigger.vars) > 0 {
		copied.vars = maps.Clone(trigger.vars)
	}
	return &copied
}

type rawTriggerYAML struct {
	set       bool
	preset    string
	hasPreset bool
	vars      map[string]string
	hasVars   bool
}

func unmarshalTriggerMapping(value *yaml.Node, fieldName string) (preset string, hasPreset bool, vars map[string]string, hasVars bool, err error) {
	var hasPipelineKey, hasPresetKey bool
	for i := 0; i < len(value.Content); i += 2 {
		keyNode := value.Content[i]
		valNode := value.Content[i+1]
		if keyNode.Kind != yaml.ScalarNode {
			return "", false, nil, false, fmt.Errorf("line %d: %s key must be a string", keyNode.Line, fieldName)
		}
		switch keyNode.Value {
		case "pipeline":
			if hasPipelineKey {
				return "", false, nil, false, fmt.Errorf("line %d: duplicate %s key %q", keyNode.Line, fieldName, keyNode.Value)
			}
			if hasPresetKey {
				return "", false, nil, false, fmt.Errorf("line %d: %s cannot set both pipeline and preset", keyNode.Line, fieldName)
			}
			if valNode.Kind != yaml.ScalarNode || valNode.Tag != "!!str" {
				return "", false, nil, false, fmt.Errorf("line %d: %s pipeline must be a string", valNode.Line, fieldName)
			}
			preset = valNode.Value
			hasPipelineKey = true
			hasPreset = true
		case "preset":
			if hasPresetKey {
				return "", false, nil, false, fmt.Errorf("line %d: duplicate %s key %q", keyNode.Line, fieldName, keyNode.Value)
			}
			if hasPipelineKey {
				return "", false, nil, false, fmt.Errorf("line %d: %s cannot set both pipeline and preset", keyNode.Line, fieldName)
			}
			if valNode.Kind != yaml.ScalarNode || valNode.Tag != "!!str" {
				return "", false, nil, false, fmt.Errorf("line %d: %s preset must be a string", valNode.Line, fieldName)
			}
			preset = valNode.Value
			hasPresetKey = true
			hasPreset = true
		case "vars":
			if hasVars {
				return "", false, nil, false, fmt.Errorf("line %d: duplicate %s key %q", keyNode.Line, fieldName, keyNode.Value)
			}
			if valNode.Kind == yaml.ScalarNode && valNode.Tag == "!!null" {
				hasVars = true
				vars = nil
				continue
			}
			if valNode.Kind != yaml.MappingNode {
				return "", false, nil, false, fmt.Errorf("line %d: %s vars must be a mapping of string values", valNode.Line, fieldName)
			}
			parsed := make(map[string]string, len(valNode.Content)/2)
			for j := 0; j < len(valNode.Content); j += 2 {
				varKey := valNode.Content[j]
				varVal := valNode.Content[j+1]
				if varKey.Kind != yaml.ScalarNode || varKey.Tag != "!!str" {
					return "", false, nil, false, fmt.Errorf("line %d: %s var name must be a string", varKey.Line, fieldName)
				}
				if _, dup := parsed[varKey.Value]; dup {
					return "", false, nil, false, fmt.Errorf("line %d: duplicate %s var %q", varKey.Line, fieldName, varKey.Value)
				}
				if varVal.Kind != yaml.ScalarNode || varVal.Tag != "!!str" {
					return "", false, nil, false, fmt.Errorf("line %d: %s var %q must be a string", varVal.Line, fieldName, varKey.Value)
				}
				parsed[varKey.Value] = varVal.Value
			}
			vars = parsed
			hasVars = true
		default:
			return "", false, nil, false, fmt.Errorf("unknown key %s.%s on line %d", fieldName, keyNode.Value, keyNode.Line)
		}
	}
	return preset, hasPreset, vars, hasVars, nil
}

func (t *rawTriggerYAML) UnmarshalYAML(value *yaml.Node) error {
	t.set = true
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag != "!!str" {
			return fmt.Errorf("line %d: trigger must be a pipeline name or mapping", value.Line)
		}
		t.preset = value.Value
		t.hasPreset = true
		return nil
	case yaml.MappingNode:
		preset, hasPreset, vars, hasVars, err := unmarshalTriggerMapping(value, "trigger")
		if err != nil {
			return err
		}
		t.preset = preset
		t.hasPreset = hasPreset
		t.vars = vars
		t.hasVars = hasVars
		return nil
	default:
		return fmt.Errorf("line %d: trigger must be a pipeline name or mapping", value.Line)
	}
}

func parseOnMerge(value *yaml.Node) ([]TriggerSpec, bool, error) {
	if value == nil || value.Kind == 0 {
		return nil, false, nil
	}
	decodeItem := func(node *yaml.Node) (TriggerSpec, error) {
		if node.Kind != yaml.MappingNode {
			return TriggerSpec{}, fmt.Errorf("line %d: on_merge entry must be a mapping", node.Line)
		}
		preset, _, vars, _, err := unmarshalTriggerMapping(node, "on_merge")
		if err != nil {
			return TriggerSpec{}, err
		}
		preset = strings.TrimSpace(preset)
		if preset == "" {
			return TriggerSpec{}, fmt.Errorf("line %d: on_merge pipeline is required", node.Line)
		}
		var copiedVars map[string]string
		if len(vars) > 0 {
			copiedVars = maps.Clone(vars)
		}
		return TriggerSpec{Preset: preset, Vars: copiedVars}, nil
	}
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag == "!!null" {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("line %d: on_merge must be a mapping or list of mappings", value.Line)
	case yaml.MappingNode:
		spec, err := decodeItem(value)
		if err != nil {
			return nil, false, err
		}
		return []TriggerSpec{spec}, true, nil
	case yaml.SequenceNode:
		if len(value.Content) == 0 {
			return nil, true, nil
		}
		specs := make([]TriggerSpec, 0, len(value.Content))
		for _, item := range value.Content {
			spec, err := decodeItem(item)
			if err != nil {
				return nil, false, err
			}
			specs = append(specs, spec)
		}
		return specs, true, nil
	default:
		return nil, false, fmt.Errorf("line %d: on_merge must be a mapping or list of mappings", value.Line)
	}
}

type rawStep struct {
	name              string
	before            string
	after             string
	run               string
	hasCommand        bool
	gate              *rawGate
	trigger           *rawTrigger
	timeoutMillis     int64
	idleTimeoutMillis int64
	harness           string
	model             string
	// condition is the step's if, when hasCondition. In a pipeline that
	// extends another, an empty one that is set clears the base step's.
	condition    string
	hasCondition bool
	// continueOnError, when set, says whether the run goes on after the step
	// fails.
	continueOnError *bool
	// agent names the agent an agent step runs; empty for any other step.
	agent string
	// task is the file in the control directory the agent works on instead
	// of the job's prompt, when hasTask. Set but empty, it clears the base
	// step's.
	task    string
	hasTask bool
	// prompt is added to the system prompt of the agents the step runs,
	// when hasPrompt. Set but empty, it clears the base step's.
	prompt    string
	hasPrompt bool
	// hide lists the workspace paths taken out of the working tree while the
	// step runs, when hasHide. Set but empty, it clears the base step's.
	hide    []string
	hasHide bool
	// image is the container image the step runs in, when hasImage. Set but
	// empty, the step runs in the job's image again.
	image    string
	hasImage bool
	// services start before the step and stop after it, when hasServices.
	// Set but empty, it clears the base step's.
	services    []runner.Service
	hasServices bool
	// parallel is a group's branches; a group has no command of its own.
	parallel []rawStep
	// loop is a loop's steps and when it ends.
	loop *rawLoop
}

// cloneRawStep copies a step deeply enough that changing the copy leaves the
// original alone.
func cloneRawStep(step rawStep) rawStep {
	if step.gate != nil {
		copiedGate := *step.gate
		step.gate = &copiedGate
	}
	step.trigger = cloneRawTrigger(step.trigger)
	step.hide = slices.Clone(step.hide)
	step.services = cloneServices(step.services)
	if step.parallel != nil {
		branches := make([]rawStep, len(step.parallel))
		for index, branch := range step.parallel {
			branches[index] = cloneRawStep(branch)
		}
		step.parallel = branches
	}
	if step.loop != nil {
		loop := *step.loop
		loop.steps = make([]rawStep, len(step.loop.steps))
		for index, inner := range step.loop.steps {
			loop.steps[index] = cloneRawStep(inner)
		}
		step.loop = &loop
	}
	return step
}

// cloneServices copies a step's services.
func cloneServices(services []runner.Service) []runner.Service {
	if services == nil {
		return nil
	}
	copied := make([]runner.Service, len(services))
	for index, service := range services {
		service.Env = maps.Clone(service.Env)
		copied[index] = service
	}
	return copied
}

// cloneBudget copies a budget.
func cloneBudget(budget *runner.Budget) *runner.Budget {
	if budget == nil {
		return nil
	}
	copied := *budget
	return &copied
}

// resolvedBudget is a pipeline's budget from its fields, or nil when it has
// none.
func resolvedBudget(tokens *int64, cost *float64) *runner.Budget {
	budget := runner.Budget{}
	if tokens != nil {
		budget.Tokens = *tokens
	}
	if cost != nil {
		budget.Cost = *cost
	}
	if budget.Tokens == 0 && budget.Cost == 0 {
		return nil
	}
	return &budget
}

// cloneHide copies hidden paths, leaving none as nil.
func cloneHide(hide []string) []string {
	if len(hide) == 0 {
		return nil
	}
	return slices.Clone(hide)
}

// Limits on a step's task and hide paths, and a pipeline's kept paths.
const (
	maxStepPathBytes = 256
	maxHiddenPaths   = 16
	maxKeptPaths     = 8
)

// normalizeKeep reads a pipeline's kept paths: control-directory paths with
// the same rules as a task file, none the runner writes itself, each once.
func normalizeKeep(paths []string) ([]string, error) {
	if len(paths) > maxKeptPaths {
		return nil, fmt.Errorf("keep lists more than %d paths", maxKeptPaths)
	}
	keep := []string{}
	for _, path := range paths {
		path = strings.TrimSuffix(strings.TrimSpace(path), "/")
		if err := validStepPath("keep", path); err != nil {
			return nil, err
		}
		if protocol.KeepPathReserved(path) {
			return nil, fmt.Errorf("keep: %q is written by the runner for every run, so it cannot be kept", path)
		}
		if !slices.Contains(keep, path) {
			keep = append(keep, path)
		}
	}
	return keep, nil
}

var stepPathSegment = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// validStepPath checks a task file or hidden path: relative, made of plain
// segments, never leaving its directory. The runner quotes nothing, so the
// characters are kept to what needs no quoting.
func validStepPath(field, path string) error {
	if path == "" {
		return fmt.Errorf("%s: a path is empty", field)
	}
	if len(path) > maxStepPathBytes {
		return fmt.Errorf("%s: %q is longer than %d bytes", field, path, maxStepPathBytes)
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "" || segment == "." || segment == ".." || !stepPathSegment.MatchString(segment) {
			return fmt.Errorf("%s: %q must be a relative path of letters, digits, '.', '_' and '-', separated by '/', with no '..'", field, path)
		}
	}
	return nil
}

// ValidateHarnessOverride checks that value is empty or a supported harness name.
func ValidateHarnessOverride(value string) error {
	if value == "" {
		return nil
	}
	if _, ok := harness.Find(value); !ok {
		return fmt.Errorf("harness must be one of %s, not %q", strings.Join(harness.Names(), ", "), value)
	}
	return nil
}

func validateHarnessOverride(value string) error { return ValidateHarnessOverride(value) }

func parsePreset(name, body string, agents map[string]harness.Agent) (rawPreset, error) {
	var settings struct {
		Description string `yaml:"description"`
		Extends     string `yaml:"extends"`
		Timeout     string `yaml:"timeout"`
		Budget      *struct {
			Tokens *int64   `yaml:"tokens"`
			Cost   *float64 `yaml:"cost"`
		} `yaml:"budget"`
		Harness string    `yaml:"harness"`
		Model   string    `yaml:"model"`
		RunsOn  *[]string `yaml:"runs_on"`
		Rules   *[]string `yaml:"rules"`
		Keep    *[]string `yaml:"keep"`
		Image   *string   `yaml:"image"`
		Inputs  map[string]struct {
			Description string  `yaml:"description"`
			Default     *string `yaml:"default"`
		} `yaml:"inputs"`
		OnMerge yaml.Node  `yaml:"on_merge"`
		Steps   []stepYAML `yaml:"steps"`
	}
	if err := config.DecodeStrict(name, []byte(body), &settings); err != nil {
		return rawPreset{}, err
	}
	timeout, err := parseDuration("timeout", settings.Timeout)
	if err != nil {
		return rawPreset{}, err
	}
	if err := validateHarnessOverride(settings.Harness); err != nil {
		return rawPreset{}, err
	}
	var runsOn []string
	hasRunsOn := settings.RunsOn != nil
	if hasRunsOn {
		runsOn, err = config.NormalizeLabels(*settings.RunsOn)
		if err != nil {
			return rawPreset{}, fmt.Errorf("runs_on: %w", err)
		}
	}
	var rules []string
	hasRules := settings.Rules != nil
	if hasRules {
		rules, err = normalizeRules(*settings.Rules)
		if err != nil {
			return rawPreset{}, err
		}
	}
	var keep []string
	hasKeep := settings.Keep != nil
	if hasKeep {
		keep, err = normalizeKeep(*settings.Keep)
		if err != nil {
			return rawPreset{}, err
		}
	}
	image := ""
	if settings.Image != nil {
		image = strings.TrimSpace(*settings.Image)
		if image != "" {
			if err := config.ValidImage(image); err != nil {
				return rawPreset{}, fmt.Errorf("image: %w", err)
			}
		}
	}
	var inputs map[string]Input
	if len(settings.Inputs) > 0 {
		inputs = make(map[string]Input, len(settings.Inputs))
		for _, inputName := range slices.Sorted(maps.Keys(settings.Inputs)) {
			if inputName == ReservedInputRepo {
				return rawPreset{}, fmt.Errorf("input %q is reserved", inputName)
			}
			if !validInputName.MatchString(inputName) {
				return rawPreset{}, fmt.Errorf("input %q: invalid name (must match ^[a-z][a-z0-9_]*$)", inputName)
			}
			rawInput := settings.Inputs[inputName]
			in := Input{
				Description: strings.Join(strings.Fields(rawInput.Description), " "),
			}
			if rawInput.Default != nil {
				if err := ValidateInputValue(inputName, *rawInput.Default); err != nil {
					return rawPreset{}, fmt.Errorf("input %s default: %w", inputName, err)
				}
				val := *rawInput.Default
				in.Default = &val
			}
			inputs[inputName] = in
		}
	}
	onMerge, hasOnMerge, err := parseOnMerge(&settings.OnMerge)
	if err != nil {
		return rawPreset{}, err
	}
	preset := rawPreset{
		name:        name,
		extends:     settings.Extends,
		description: strings.Join(strings.Fields(settings.Description), " "),
		timeout:     timeout,
		harness:     settings.Harness,
		model:       strings.TrimSpace(settings.Model),
		runsOn:      runsOn,
		hasRunsOn:   hasRunsOn,
		rules:       rules,
		hasRules:    hasRules,
		keep:        keep,
		hasKeep:     hasKeep,
		image:       image,
		hasImage:    settings.Image != nil,
		inputs:      inputs,
		onMerge:     onMerge,
		hasOnMerge:  hasOnMerge,
	}
	if settings.Budget != nil {
		budget := settings.Budget
		if budget.Tokens == nil && budget.Cost == nil {
			return rawPreset{}, errors.New("budget: give it tokens, cost, or both")
		}
		if budget.Tokens != nil && *budget.Tokens < 0 {
			return rawPreset{}, errors.New("budget: tokens cannot be negative")
		}
		if budget.Cost != nil && (*budget.Cost < 0 || math.IsNaN(*budget.Cost) || math.IsInf(*budget.Cost, 0)) {
			return rawPreset{}, errors.New("budget: cost must be a number of dollars, zero or more")
		}
		preset.budgetTokens, preset.budgetCost = budget.Tokens, budget.Cost
	}
	if preset.extends == "" && len(settings.Steps) == 0 {
		return rawPreset{}, errors.New("a pipeline needs at least one step")
	}
	names := map[string]bool{}
	for index, step := range settings.Steps {
		parsed, err := parseStep(step, index, preset.extends != "", topLevel, agents, names)
		if err != nil {
			return rawPreset{}, err
		}
		preset.steps = append(preset.steps, parsed)
	}
	if preset.extends == "" && preset.description == "" {
		return rawPreset{}, errors.New("add a description: one sentence on what a job on this pipeline does")
	}
	return preset, nil
}

// stepYAML is a step as a pipeline file writes it.
type stepYAML struct {
	Name        string         `yaml:"name"`
	Before      string         `yaml:"before"`
	After       string         `yaml:"after"`
	Run         string         `yaml:"run"`
	Agent       string         `yaml:"agent"`
	Gate        rawGateYAML    `yaml:"gate"`
	Trigger     rawTriggerYAML `yaml:"trigger"`
	Timeout     string         `yaml:"timeout"`
	IdleTimeout string         `yaml:"idle_timeout"`
	Harness     string         `yaml:"harness"`
	Model       string         `yaml:"model"`
	If          *string        `yaml:"if"`
	// ContinueOnError lets the run go on after the step fails.
	ContinueOnError *bool `yaml:"continue_on_error"`
	// Task is the file an agent step works on instead of the prompt.
	Task *string `yaml:"task"`
	// Prompt is added to the system prompt of the agents the step runs.
	Prompt *string `yaml:"prompt"`
	// Hide lists paths taken out of the working tree while the step runs.
	Hide *[]string `yaml:"hide"`
	// Image is the container image the step runs in.
	Image *string `yaml:"image"`
	// Services start beside the step.
	Services *[]ServiceSpec `yaml:"services"`
	// Parallel makes the step a group of branches that run side by side.
	Parallel *[]stepYAML `yaml:"parallel"`
	// Loop makes the step a loop whose steps run until a condition holds.
	Loop *loopYAML `yaml:"loop"`
}

type loopYAML struct {
	Max   int        `yaml:"max"`
	Until string     `yaml:"until"`
	Steps []stepYAML `yaml:"steps"`
}

// Where a step is: at the top of a pipeline, a group's branch, or one of a
// loop's steps.
type stepPlace int

const (
	topLevel stepPlace = iota
	inGroup
	inLoop
)

// rawLoop is a loop as a pipeline file wrote it.
type rawLoop struct {
	max   int
	until string
	steps []rawStep
}

// Limits on a loop.
const (
	maxLoopTimes = 10
	maxLoopSteps = 16
)

// Limits on a parallel group.
const (
	minBranches = 2
	maxBranches = 8
)

// parseStep reads one step, or a group and its branches. extends says the
// pipeline extends another, so a step may change a base step of its name;
// branch says the step is a group's branch. names holds every step name seen
// so far, branches included, and gains this one's.
func parseStep(step stepYAML, index int, extends bool, place stepPlace, agents map[string]harness.Agent, names map[string]bool) (rawStep, error) {
	if place != topLevel {
		what := "a branch"
		if place == inLoop {
			what = "a loop's step"
		}
		switch {
		case place == inGroup && (step.Gate.set || step.Trigger.set):
			return rawStep{}, fmt.Errorf("step %s: %s is an agent or run step, not a gate or trigger", step.Name, what)
		case place == inLoop && step.Trigger.set:
			return rawStep{}, fmt.Errorf("step %s: %s is an agent, run or gate step, not a trigger", step.Name, what)
		case step.Parallel != nil || step.Loop != nil:
			return rawStep{}, fmt.Errorf("step %s: %s cannot hold a group or a loop", step.Name, what)
		case place == inGroup && step.Hide != nil:
			return rawStep{}, fmt.Errorf("step %s: a branch cannot hide paths, since every branch shares the working tree; hide them on the group", step.Name)
		case step.Before != "" || step.After != "":
			return rawStep{}, fmt.Errorf("step %s: %s cannot set before or after", step.Name, what)
		case step.Agent == "" && strings.TrimSpace(step.Run) == "" && !step.Gate.set:
			return rawStep{}, fmt.Errorf("step %s: give %s agent or run", step.Name, what)
		}
		// A branch or a loop's step is whole even in a pipeline that
		// extends another.
		extends = false
	}
	if step.Parallel != nil && step.Loop != nil {
		return rawStep{}, fmt.Errorf("step %s: give it parallel or loop, not both", step.Name)
	}
	if step.Parallel != nil {
		return parseGroup(step, index, extends, agents, names)
	}
	if step.Loop != nil {
		return parseLoop(step, index, extends, agents, names)
	}
	if !validName.MatchString(step.Name) {
		return rawStep{}, fmt.Errorf("step %d: invalid name %q", index+1, step.Name)
	}
	if names[step.Name] {
		return rawStep{}, fmt.Errorf("step %s is listed twice", step.Name)
	}
	names[step.Name] = true
	if err := validateHarnessOverride(step.Harness); err != nil {
		return rawStep{}, fmt.Errorf("step %s: %w", step.Name, err)
	}
	if step.Before != "" && step.After != "" {
		return rawStep{}, fmt.Errorf("step %s: give it before or after, not both", step.Name)
	}
	if (step.Before != "" || step.After != "") && !extends {
		return rawStep{}, fmt.Errorf("step %s: before and after are only allowed in pipelines using extends", step.Name)
	}
	run := step.Run
	hasCommand := false
	var gate *rawGate
	var trigger *rawTrigger
	condition := ""
	if step.If != nil {
		condition = strings.TrimSpace(*step.If)
		if condition != "" {
			if _, err := flow.Parse(condition); err != nil {
				return rawStep{}, fmt.Errorf("step %s: if: %w", step.Name, err)
			}
		}
	}
	if step.ContinueOnError != nil && *step.ContinueOnError && (step.Gate.set || step.Trigger.set) {
		return rawStep{}, fmt.Errorf("step %s: continue_on_error is only for agent and run steps", step.Name)
	}
	task := ""
	if step.Task != nil {
		task = strings.TrimSpace(*step.Task)
		if task != "" {
			if step.Gate.set || step.Trigger.set || strings.TrimSpace(step.Run) != "" {
				return rawStep{}, fmt.Errorf("step %s: task is only for agent steps", step.Name)
			}
			if err := validStepPath("step "+step.Name+": task", task); err != nil {
				return rawStep{}, err
			}
		}
	}
	prompt := ""
	if step.Prompt != nil {
		prompt = strings.TrimSpace(strings.ReplaceAll(*step.Prompt, "\r\n", "\n"))
		if prompt != "" && (step.Gate.set || step.Trigger.set) {
			return rawStep{}, fmt.Errorf("step %s: prompt is only for agent and run steps", step.Name)
		}
		if len(prompt) > maxStepPromptBytes {
			return rawStep{}, fmt.Errorf("step %s: prompt must be under %d KiB", step.Name, maxStepPromptBytes>>10)
		}
	}
	image := ""
	if step.Image != nil {
		image = strings.TrimSpace(*step.Image)
		if image != "" {
			if step.Gate.set || step.Trigger.set {
				return rawStep{}, fmt.Errorf("step %s: image is only for agent and run steps", step.Name)
			}
			if err := config.ValidImage(image); err != nil {
				return rawStep{}, fmt.Errorf("step %s: image: %w", step.Name, err)
			}
		}
	}
	var services []runner.Service
	if step.Services != nil {
		if len(*step.Services) > 0 && (step.Gate.set || step.Trigger.set) {
			return rawStep{}, fmt.Errorf("step %s: services are only for agent and run steps", step.Name)
		}
		var err error
		services, err = parseServices(*step.Services)
		if err != nil {
			return rawStep{}, fmt.Errorf("step %s: %w", step.Name, err)
		}
	}
	var hide []string
	if step.Hide != nil {
		if len(*step.Hide) > 0 && (step.Gate.set || step.Trigger.set) {
			return rawStep{}, fmt.Errorf("step %s: hide is only for agent and run steps", step.Name)
		}
		if len(*step.Hide) > maxHiddenPaths {
			return rawStep{}, fmt.Errorf("step %s: hide lists more than %d paths", step.Name, maxHiddenPaths)
		}
		hide = []string{}
		for _, path := range *step.Hide {
			path = strings.TrimSuffix(strings.TrimSpace(path), "/")
			if err := validStepPath("step "+step.Name+": hide", path); err != nil {
				return rawStep{}, err
			}
			if !slices.Contains(hide, path) {
				hide = append(hide, path)
			}
		}
	}
	if step.Gate.set && step.Trigger.set {
		return rawStep{}, fmt.Errorf("step %s: gate cannot be combined with trigger", step.Name)
	}
	if step.Gate.set {
		if step.Agent != "" || step.Run != "" {
			return rawStep{}, fmt.Errorf("step %s: gate cannot be combined with agent or run", step.Name)
		}
		if step.Timeout != "" {
			return rawStep{}, fmt.Errorf("step %s: put timeout inside gate:, not at step level", step.Name)
		}
		if step.IdleTimeout != "" {
			return rawStep{}, fmt.Errorf("step %s: gate steps cannot set idle_timeout", step.Name)
		}
		if step.Harness != "" || strings.TrimSpace(step.Model) != "" {
			return rawStep{}, fmt.Errorf("step %s: gate steps cannot set harness or model", step.Name)
		}
		gateTimeout, err := parseDuration("step "+step.Name+": gate.timeout", step.Gate.timeout)
		if err != nil {
			return rawStep{}, err
		}
		gate = &rawGate{
			message:       step.Gate.message,
			hasMessage:    step.Gate.hasMessage,
			timeoutMillis: gateTimeout.Milliseconds(),
			hasTimeout:    step.Gate.hasTimeout,
			details:       step.Gate.details,
			hasDetails:    step.Gate.hasDetails,
		}
	} else if step.Trigger.set {
		if step.Agent != "" || step.Run != "" {
			return rawStep{}, fmt.Errorf("step %s: trigger cannot be combined with agent, run, or gate", step.Name)
		}
		if step.Timeout != "" || step.IdleTimeout != "" {
			return rawStep{}, fmt.Errorf("step %s: trigger steps cannot set timeout or idle_timeout", step.Name)
		}
		if step.Harness != "" || strings.TrimSpace(step.Model) != "" {
			return rawStep{}, fmt.Errorf("step %s: trigger steps cannot set harness or model", step.Name)
		}
		trigger = &rawTrigger{
			preset:    strings.TrimSpace(step.Trigger.preset),
			hasPreset: step.Trigger.hasPreset,
			vars:      maps.Clone(step.Trigger.vars),
			hasVars:   step.Trigger.hasVars,
		}
	} else {
		switch {
		case step.Agent != "" && strings.TrimSpace(step.Run) != "":
			return rawStep{}, fmt.Errorf("step %s: give it agent or run, not both", step.Name)
		case step.Agent != "":
			if _, ok := agents[step.Agent]; !ok {
				return rawStep{}, fmt.Errorf("step %s: agent %q is not in agents/", step.Name, step.Agent)
			}
			run = "machinist agent " + step.Agent
			hasCommand = true
		case strings.TrimSpace(step.Run) != "":
			hasCommand = true
		case !extends || step.Run != "":
			return rawStep{}, fmt.Errorf("step %s: give it agent or run", step.Name)
		}
	}
	stepTimeout, err := parseDuration("step "+step.Name+": timeout", step.Timeout)
	if err != nil {
		return rawStep{}, err
	}
	idleTimeout, err := parseDuration("step "+step.Name+": idle_timeout", step.IdleTimeout)
	if err != nil {
		return rawStep{}, err
	}
	parsed := rawStep{
		name:              step.Name,
		before:            step.Before,
		after:             step.After,
		run:               run,
		hasCommand:        hasCommand,
		gate:              gate,
		trigger:           trigger,
		timeoutMillis:     stepTimeout.Milliseconds(),
		idleTimeoutMillis: idleTimeout.Milliseconds(),
		harness:           step.Harness,
		model:             strings.TrimSpace(step.Model),
		condition:         condition,
		hasCondition:      step.If != nil,
		continueOnError:   step.ContinueOnError,
		agent:             step.Agent,
		task:              task,
		hasTask:           step.Task != nil,
		prompt:            prompt,
		hasPrompt:         step.Prompt != nil,
		hide:              hide,
		hasHide:           step.Hide != nil,
		image:             image,
		hasImage:          step.Image != nil,
		services:          services,
		hasServices:       step.Services != nil,
	}
	return parsed, nil
}

// parseGroup reads a group: a name, maybe if and hide, and its branches.
func parseGroup(step stepYAML, index int, extends bool, agents map[string]harness.Agent, names map[string]bool) (rawStep, error) {
	if !validName.MatchString(step.Name) {
		return rawStep{}, fmt.Errorf("step %d: invalid name %q", index+1, step.Name)
	}
	if names[step.Name] {
		return rawStep{}, fmt.Errorf("step %s is listed twice", step.Name)
	}
	names[step.Name] = true
	switch {
	case step.Agent != "" || step.Run != "" || step.Gate.set || step.Trigger.set:
		return rawStep{}, fmt.Errorf("step %s: a group runs its branches; it cannot have agent, run, gate or trigger of its own", step.Name)
	case step.Task != nil || step.ContinueOnError != nil || step.Prompt != nil || step.Image != nil || step.Services != nil:
		return rawStep{}, fmt.Errorf("step %s: put task, prompt, image, services and continue_on_error on the branches, not the group", step.Name)
	case step.Timeout != "" || step.IdleTimeout != "" || step.Harness != "" || strings.TrimSpace(step.Model) != "":
		return rawStep{}, fmt.Errorf("step %s: put timeout, idle_timeout, harness and model on the branches, not the group", step.Name)
	case step.Before != "" && step.After != "":
		return rawStep{}, fmt.Errorf("step %s: give it before or after, not both", step.Name)
	case (step.Before != "" || step.After != "") && !extends:
		return rawStep{}, fmt.Errorf("step %s: before and after are only allowed in pipelines using extends", step.Name)
	case len(*step.Parallel) < minBranches || len(*step.Parallel) > maxBranches:
		return rawStep{}, fmt.Errorf("step %s: a group has %d to %d branches, not %d", step.Name, minBranches, maxBranches, len(*step.Parallel))
	}
	// Hide and if read as on any step.
	shell, err := parseStep(stepYAML{Name: step.Name, Run: "true", If: step.If, Hide: step.Hide}, index, false, topLevel, agents, map[string]bool{})
	if err != nil {
		return rawStep{}, err
	}
	group := rawStep{
		name:         step.Name,
		before:       step.Before,
		after:        step.After,
		condition:    shell.condition,
		hasCondition: shell.hasCondition,
		hide:         shell.hide,
		hasHide:      shell.hasHide,
	}
	for position, branchStep := range *step.Parallel {
		branch, err := parseStep(branchStep, position, false, inGroup, agents, names)
		if err != nil {
			return rawStep{}, fmt.Errorf("step %s: %w", step.Name, err)
		}
		group.parallel = append(group.parallel, branch)
	}
	return group, nil
}

// parseLoop reads a loop: a name, maybe if and continue_on_error, and how
// many times its steps may run and until what.
func parseLoop(step stepYAML, index int, extends bool, agents map[string]harness.Agent, names map[string]bool) (rawStep, error) {
	if !validName.MatchString(step.Name) {
		return rawStep{}, fmt.Errorf("step %d: invalid name %q", index+1, step.Name)
	}
	if names[step.Name] {
		return rawStep{}, fmt.Errorf("step %s is listed twice", step.Name)
	}
	names[step.Name] = true
	loop := step.Loop
	switch {
	case step.Agent != "" || step.Run != "" || step.Gate.set || step.Trigger.set:
		return rawStep{}, fmt.Errorf("step %s: a loop runs its steps; it cannot have agent, run, gate or trigger of its own", step.Name)
	case step.Task != nil || step.Hide != nil || step.Prompt != nil || step.Image != nil || step.Services != nil:
		return rawStep{}, fmt.Errorf("step %s: put task, prompt, image, services and hide on the loop's steps, not the loop", step.Name)
	case step.Timeout != "" || step.IdleTimeout != "" || step.Harness != "" || strings.TrimSpace(step.Model) != "":
		return rawStep{}, fmt.Errorf("step %s: put timeout, idle_timeout, harness and model on the loop's steps, not the loop", step.Name)
	case step.Before != "" && step.After != "":
		return rawStep{}, fmt.Errorf("step %s: give it before or after, not both", step.Name)
	case (step.Before != "" || step.After != "") && !extends:
		return rawStep{}, fmt.Errorf("step %s: before and after are only allowed in pipelines using extends", step.Name)
	case loop.Max < 1 || loop.Max > maxLoopTimes:
		return rawStep{}, fmt.Errorf("step %s: loop.max is how many times the loop may run, 1 to %d", step.Name, maxLoopTimes)
	case strings.TrimSpace(loop.Until) == "":
		return rawStep{}, fmt.Errorf("step %s: loop.until is required: the condition that ends the loop", step.Name)
	case len(loop.Steps) == 0 || len(loop.Steps) > maxLoopSteps:
		return rawStep{}, fmt.Errorf("step %s: a loop has 1 to %d steps", step.Name, maxLoopSteps)
	}
	until := strings.TrimSpace(loop.Until)
	if _, err := flow.Parse(until); err != nil {
		return rawStep{}, fmt.Errorf("step %s: loop.until: %w", step.Name, err)
	}
	shell, err := parseStep(stepYAML{Name: step.Name, Run: "true", If: step.If}, index, false, topLevel, agents, map[string]bool{})
	if err != nil {
		return rawStep{}, err
	}
	parsed := rawStep{
		name:            step.Name,
		before:          step.Before,
		after:           step.After,
		condition:       shell.condition,
		hasCondition:    shell.hasCondition,
		continueOnError: step.ContinueOnError,
		loop:            &rawLoop{max: loop.Max, until: until},
	}
	for position, inner := range loop.Steps {
		innerStep, err := parseStep(inner, position, false, inLoop, agents, names)
		if err != nil {
			return rawStep{}, fmt.Errorf("step %s: %w", step.Name, err)
		}
		parsed.loop.steps = append(parsed.loop.steps, innerStep)
	}
	return parsed, nil
}

// resolvePresets expands extends chains and applies preset-level harness/model
// defaults to every step that does not set its own override.
func resolvePresets(raw map[string]rawPreset) (map[string]Preset, error) {
	resolvedRaw := map[string]rawPreset{}
	var resolve func(name string, chain []string) (rawPreset, error)
	resolve = func(name string, chain []string) (rawPreset, error) {
		if done, ok := resolvedRaw[name]; ok {
			return done, nil
		}
		if idx := slices.Index(chain, name); idx >= 0 {
			cycle := strings.Join(append(append([]string(nil), chain[idx:]...), name), " -> ")
			return rawPreset{}, fmt.Errorf("%s: extends cycle: %s", chain[idx], cycle)
		}
		current := raw[name]
		if current.extends == "" {
			resolvedRaw[name] = current
			return current, nil
		}
		if _, ok := raw[current.extends]; !ok {
			return rawPreset{}, fmt.Errorf("%s: extends unknown pipeline %q", name, current.extends)
		}
		base, err := resolve(current.extends, append(chain, name))
		if err != nil {
			return rawPreset{}, err
		}
		merged := rawPreset{
			name:        current.name,
			extends:     current.extends,
			description: base.description,
			timeout:     base.timeout,
			runsOn:      slices.Clone(base.runsOn),
			hasRunsOn:   base.hasRunsOn,
			rules:       slices.Clone(base.rules),
			hasRules:    base.hasRules,
			keep:        slices.Clone(base.keep),
			hasKeep:     base.hasKeep,
			image:       base.image,
			hasImage:    base.hasImage,
			inputs:      cloneInputs(base.inputs),
			onMerge:     cloneTriggerSpecs(base.onMerge),
			hasOnMerge:  base.hasOnMerge,
			steps:       append([]rawStep(nil), base.steps...),
		}
		if current.description != "" {
			merged.description = current.description
		}
		if current.timeout > 0 {
			merged.timeout = current.timeout
		}
		if current.hasRunsOn {
			merged.runsOn = slices.Clone(current.runsOn)
			merged.hasRunsOn = true
		}
		if current.hasRules {
			merged.rules = slices.Clone(current.rules)
			merged.hasRules = true
		}
		if current.hasKeep {
			merged.keep = slices.Clone(current.keep)
			merged.hasKeep = true
		}
		if current.hasImage {
			merged.image = current.image
			merged.hasImage = true
		}
		merged.budgetTokens, merged.budgetCost = base.budgetTokens, base.budgetCost
		if current.budgetTokens != nil {
			merged.budgetTokens = current.budgetTokens
		}
		if current.budgetCost != nil {
			merged.budgetCost = current.budgetCost
		}
		if current.hasOnMerge {
			merged.onMerge = cloneTriggerSpecs(current.onMerge)
			merged.hasOnMerge = true
		}
		if len(current.inputs) > 0 {
			if merged.inputs == nil {
				merged.inputs = make(map[string]Input, len(current.inputs))
			}
			for inputName, override := range current.inputs {
				if existing, ok := merged.inputs[inputName]; ok {
					if override.Description != "" {
						existing.Description = override.Description
					}
					if override.Default != nil {
						val := *override.Default
						existing.Default = &val
					}
					merged.inputs[inputName] = existing
					continue
				}
				merged.inputs[inputName] = cloneInput(override)
			}
		}
		merged.harness, merged.model = harness.MergeOverride(base.harness, base.model, current.harness, current.model)
		// Switching the preset harness invalidates inherited model-only step
		// overrides so a model from the previous harness is not passed to the
		// new one.
		harnessChanged := current.harness != "" && current.harness != base.harness
		baseStepNames := make(map[string]bool, len(merged.steps))
		for i, step := range merged.steps {
			if harnessChanged && step.harness == "" && step.gate == nil && step.trigger == nil {
				merged.steps[i].model = ""
			}
			if harnessChanged && step.parallel != nil {
				merged.steps[i] = cloneRawStep(step)
				for b, branch := range merged.steps[i].parallel {
					if branch.harness == "" {
						merged.steps[i].parallel[b].model = ""
					}
				}
			}
			if harnessChanged && step.loop != nil {
				merged.steps[i] = cloneRawStep(step)
				for b, inner := range merged.steps[i].loop.steps {
					if inner.harness == "" {
						merged.steps[i].loop.steps[b].model = ""
					}
				}
			}
			baseStepNames[step.name] = true
		}
		afterOffsets := make(map[string]int)
		findStep := func(target string) int {
			for i, step := range merged.steps {
				if step.name == target {
					return i
				}
			}
			return -1
		}
		for _, override := range current.steps {
			if idx := findStep(override.name); idx >= 0 {
				if override.before != "" || override.after != "" {
					return rawPreset{}, fmt.Errorf("%s: step %s: before and after cannot be used when overriding an existing step", name, override.name)
				}
				existing := merged.steps[idx]
				if override.parallel != nil || override.loop != nil {
					// A group or a loop replaces the base step whole.
					replaced := cloneRawStep(override)
					replaced.before, replaced.after = "", ""
					merged.steps[idx] = replaced
					continue
				}
				if existing.parallel != nil {
					switch {
					case override.gate != nil || override.trigger != nil || override.hasCommand:
						// Turning a group into another kind drops its branches.
						existing.parallel, existing.hide = nil, nil
					case override.timeoutMillis > 0 || override.idleTimeoutMillis > 0 || override.harness != "" || override.model != "" || override.continueOnError != nil || override.hasTask || override.hasPrompt || override.hasImage || override.hasServices:
						return rawPreset{}, fmt.Errorf("%s: step %s: is a group; put timeout, idle_timeout, harness, model, task, prompt, image, services and continue_on_error on its branches", name, override.name)
					}
				}
				if existing.loop != nil {
					switch {
					case override.gate != nil || override.trigger != nil || override.hasCommand:
						// Turning a loop into another kind drops its steps.
						existing.loop = nil
					case override.timeoutMillis > 0 || override.idleTimeoutMillis > 0 || override.harness != "" || override.model != "" || override.hasTask || override.hasHide || override.hasPrompt || override.hasImage || override.hasServices:
						return rawPreset{}, fmt.Errorf("%s: step %s: is a loop; put timeout, idle_timeout, harness, model, task, prompt, image, services and hide on its steps", name, override.name)
					}
				}
				switch {
				case override.gate != nil:
					if existing.gate != nil {
						mergedGate := *existing.gate
						if override.gate.hasMessage {
							mergedGate.message = override.gate.message
							mergedGate.hasMessage = true
						}
						if override.gate.hasTimeout {
							mergedGate.timeoutMillis = override.gate.timeoutMillis
							mergedGate.hasTimeout = true
						}
						if override.gate.hasDetails {
							mergedGate.details = override.gate.details
							mergedGate.hasDetails = true
						}
						existing.gate = &mergedGate
					} else {
						copiedGate := *override.gate
						existing.gate = &copiedGate
						existing.continueOnError = nil
						existing.agent, existing.task, existing.hide = "", "", nil
						existing.trigger = nil
						existing.run = ""
						existing.hasCommand = false
						existing.timeoutMillis = 0
						existing.idleTimeoutMillis = 0
						existing.harness = ""
						existing.model = ""
					}
				case override.trigger != nil:
					if existing.trigger != nil {
						mergedTrigger := cloneRawTrigger(existing.trigger)
						if override.trigger.hasPreset {
							if override.trigger.preset != existing.trigger.preset {
								mergedTrigger.vars = maps.Clone(override.trigger.vars)
								mergedTrigger.hasVars = override.trigger.hasVars
							}
							mergedTrigger.preset = override.trigger.preset
							mergedTrigger.hasPreset = true
						}
						if override.trigger.hasVars && (!override.trigger.hasPreset || override.trigger.preset == existing.trigger.preset) {
							if override.trigger.vars == nil {
								mergedTrigger.vars = nil
							} else {
								if mergedTrigger.vars == nil {
									mergedTrigger.vars = make(map[string]string, len(override.trigger.vars))
								}
								maps.Copy(mergedTrigger.vars, override.trigger.vars)
							}
							mergedTrigger.hasVars = true
						}
						existing.trigger = mergedTrigger
					} else {
						existing.trigger = cloneRawTrigger(override.trigger)
						existing.continueOnError = nil
						existing.agent, existing.task, existing.hide = "", "", nil
						existing.gate = nil
						existing.run = ""
						existing.hasCommand = false
						existing.timeoutMillis = 0
						existing.idleTimeoutMillis = 0
						existing.harness = ""
						existing.model = ""
					}
				case override.hasCommand:
					existing.gate = nil
					existing.trigger = nil
					existing.run = override.run
					existing.hasCommand = true
					// A run step has no task, so changing an agent step into
					// one drops the base step's.
					if existing.agent = override.agent; existing.agent == "" {
						existing.task = ""
					}
					if override.timeoutMillis > 0 {
						existing.timeoutMillis = override.timeoutMillis
					}
					if override.idleTimeoutMillis > 0 {
						existing.idleTimeoutMillis = override.idleTimeoutMillis
					}
					existing.harness, existing.model = harness.MergeOverride(existing.harness, existing.model, override.harness, override.model)
				default:
					if existing.gate != nil {
						if override.timeoutMillis > 0 {
							return rawPreset{}, fmt.Errorf("%s: step %s: put timeout inside gate:, not at step level", name, override.name)
						}
						if override.idleTimeoutMillis > 0 {
							return rawPreset{}, fmt.Errorf("%s: step %s: gate steps cannot set idle_timeout", name, override.name)
						}
						if override.harness != "" || override.model != "" {
							return rawPreset{}, fmt.Errorf("%s: step %s: gate steps cannot set harness or model", name, override.name)
						}
					} else if existing.trigger != nil {
						if override.timeoutMillis > 0 || override.idleTimeoutMillis > 0 {
							return rawPreset{}, fmt.Errorf("%s: step %s: trigger steps cannot set timeout or idle_timeout", name, override.name)
						}
						if override.harness != "" || override.model != "" {
							return rawPreset{}, fmt.Errorf("%s: step %s: trigger steps cannot set harness or model", name, override.name)
						}
					} else {
						if override.timeoutMillis > 0 {
							existing.timeoutMillis = override.timeoutMillis
						}
						if override.idleTimeoutMillis > 0 {
							existing.idleTimeoutMillis = override.idleTimeoutMillis
						}
						existing.harness, existing.model = harness.MergeOverride(existing.harness, existing.model, override.harness, override.model)
					}
				}
				if override.hasCondition {
					existing.condition = override.condition
					existing.hasCondition = true
				}
				if override.continueOnError != nil {
					if *override.continueOnError && (existing.gate != nil || existing.trigger != nil) {
						return rawPreset{}, fmt.Errorf("%s: step %s: continue_on_error is only for agent and run steps", name, override.name)
					}
					existing.continueOnError = override.continueOnError
				}
				if override.hasTask {
					existing.task = override.task
				}
				if override.hasPrompt {
					if override.prompt != "" && (existing.gate != nil || existing.trigger != nil) {
						return rawPreset{}, fmt.Errorf("%s: step %s: prompt is only for agent and run steps", name, override.name)
					}
					existing.prompt = override.prompt
				}
				if override.hasHide {
					if len(override.hide) > 0 && (existing.gate != nil || existing.trigger != nil) {
						return rawPreset{}, fmt.Errorf("%s: step %s: hide is only for agent and run steps", name, override.name)
					}
					existing.hide = slices.Clone(override.hide)
				}
				if override.hasImage {
					if override.image != "" && (existing.gate != nil || existing.trigger != nil) {
						return rawPreset{}, fmt.Errorf("%s: step %s: image is only for agent and run steps", name, override.name)
					}
					existing.image = override.image
				}
				if override.hasServices {
					if len(override.services) > 0 && (existing.gate != nil || existing.trigger != nil) {
						return rawPreset{}, fmt.Errorf("%s: step %s: services are only for agent and run steps", name, override.name)
					}
					existing.services = cloneServices(override.services)
				}
				merged.steps[idx] = existing
				continue
			}
			if !override.hasCommand && override.gate == nil && override.trigger == nil && override.parallel == nil && override.loop == nil {
				return rawPreset{}, fmt.Errorf("%s: step %s: not in base pipeline %q; give it agent, run, gate, or trigger to add a new step", name, override.name, current.extends)
			}
			inserted := cloneRawStep(override)
			inserted.before, inserted.after = "", ""
			switch {
			case override.before != "":
				if !baseStepNames[override.before] {
					return rawPreset{}, fmt.Errorf("%s: step %s: before references unknown step %q in base pipeline %q", name, override.name, override.before, current.extends)
				}
				insertAt := findStep(override.before)
				merged.steps = slices.Insert(merged.steps, insertAt, inserted)
			case override.after != "":
				if !baseStepNames[override.after] {
					return rawPreset{}, fmt.Errorf("%s: step %s: after references unknown step %q in base pipeline %q", name, override.name, override.after, current.extends)
				}
				insertAt := findStep(override.after) + 1 + afterOffsets[override.after]
				merged.steps = slices.Insert(merged.steps, insertAt, inserted)
				afterOffsets[override.after]++
			default:
				merged.steps = append(merged.steps, inserted)
			}
		}
		resolvedRaw[name] = merged
		return merged, nil
	}

	names := make([]string, 0, len(raw))
	for name := range raw {
		names = append(names, name)
	}
	sort.Strings(names)
	presets := make(map[string]Preset, len(raw))
	for _, name := range names {
		done, err := resolve(name, nil)
		if err != nil {
			return nil, err
		}
		checkoutIdx := -1
		for i, step := range done.steps {
			if step.name == "checkout" {
				checkoutIdx = i
				break
			}
		}
		// command resolves an agent or run step, or a group's branch.
		command := func(step rawStep) (runner.Step, error) {
			effHarness, effModel := harness.MergeOverride(done.harness, done.model, step.harness, step.model)
			run := step.run
			if step.task != "" {
				if step.agent == "" {
					return runner.Step{}, fmt.Errorf("%s: step %s: task is only for agent steps", name, step.name)
				}
				// validStepPath keeps the path to characters that need no quoting.
				run = "machinist agent " + step.agent + ` --task-file "$MACHINIST_DIR/` + step.task + `"`
			}
			return runner.Step{
				Name:              step.name,
				Run:               run,
				Task:              step.task,
				Prompt:            step.prompt,
				Hide:              cloneHide(step.hide),
				TimeoutMillis:     step.timeoutMillis,
				IdleTimeoutMillis: step.idleTimeoutMillis,
				Harness:           effHarness,
				Model:             effModel,
				If:                step.condition,
				ContinueOnError:   step.continueOnError != nil && *step.continueOnError,
				Rules:             presetRules(done),
				Image:             step.image,
				Services:          cloneServices(step.services),
			}, nil
		}
		steps := make([]runner.Step, len(done.steps))
		for i, step := range done.steps {
			if step.gate != nil {
				gate, err := gateStep(name, step)
				if err != nil {
					return nil, err
				}
				if i == 0 {
					return nil, fmt.Errorf("%s: step %s: gate cannot be the first step", name, step.name)
				}
				if i == len(done.steps)-1 {
					return nil, fmt.Errorf("%s: step %s: gate cannot be the last step", name, step.name)
				}
				if checkoutIdx >= 0 && i <= checkoutIdx {
					return nil, fmt.Errorf("%s: step %s: gate must appear after checkout", name, step.name)
				}
				steps[i] = gate
				continue
			}
			if step.trigger != nil {
				targetPreset := strings.TrimSpace(step.trigger.preset)
				if targetPreset == "" {
					return nil, fmt.Errorf("%s: step %s: trigger pipeline is required", name, step.name)
				}
				var triggerVars map[string]string
				if len(step.trigger.vars) > 0 {
					triggerVars = maps.Clone(step.trigger.vars)
				}
				steps[i] = runner.Step{
					Name: step.name,
					If:   step.condition,
					Trigger: &runner.Trigger{
						Preset: targetPreset,
						Vars:   triggerVars,
					},
				}
				continue
			}
			if step.loop != nil {
				loop := runner.Step{
					Name:            step.name,
					If:              step.condition,
					ContinueOnError: step.continueOnError != nil && *step.continueOnError,
					Loop:            &runner.Loop{Max: step.loop.max, Until: step.loop.until},
				}
				for position, inner := range step.loop.steps {
					if inner.gate != nil {
						// A gate's approval resumes the run at the step
						// after it, so one in a loop needs a step to follow.
						switch {
						case position == len(step.loop.steps)-1:
							return nil, fmt.Errorf("%s: step %s: a gate cannot be the last of loop %s's steps", name, inner.name, step.name)
						case i == 0 || (checkoutIdx >= 0 && i <= checkoutIdx):
							return nil, fmt.Errorf("%s: step %s: a loop with a gate must come after checkout", name, step.name)
						}
						gate, err := gateStep(name, inner)
						if err != nil {
							return nil, err
						}
						loop.Loop.Steps = append(loop.Loop.Steps, gate)
						continue
					}
					resolved, err := command(inner)
					if err != nil {
						return nil, err
					}
					loop.Loop.Steps = append(loop.Loop.Steps, resolved)
				}
				steps[i] = loop
				continue
			}
			if step.parallel != nil {
				group := runner.Step{Name: step.name, If: step.condition, Hide: cloneHide(step.hide)}
				for _, branch := range step.parallel {
					resolved, err := command(branch)
					if err != nil {
						return nil, err
					}
					group.Parallel = append(group.Parallel, resolved)
				}
				steps[i] = group
				continue
			}
			resolved, err := command(step)
			if err != nil {
				return nil, err
			}
			steps[i] = resolved
		}
		seen := map[string]bool{}
		for _, step := range runner.Flatten(steps) {
			if seen[step.Name] {
				return nil, fmt.Errorf("%s: step %s is listed twice; a branch's name must differ from every other step's", name, step.Name)
			}
			seen[step.Name] = true
		}
		if err := validateConditions(steps, done.inputs); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := uniqueServices(steps); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		presets[name] = Preset{
			Name:        done.name,
			Description: done.description,
			Extends:     done.extends,
			Timeout:     done.timeout,
			Harness:     done.harness,
			Model:       done.model,
			RunsOn:      slices.Clone(done.runsOn),
			Rules:       presetRules(done),
			Inputs:      cloneInputs(done.inputs),
			OnMerge:     cloneTriggerSpecs(done.onMerge),
			Budget:      resolvedBudget(done.budgetTokens, done.budgetCost),
			Keep:        cloneHide(done.keep),
			Image:       done.image,
			Steps:       steps,
		}
	}
	if err := validateTriggers(presets, names); err != nil {
		return nil, err
	}
	return presets, nil
}

// gateStep is a gate step of the pipeline name, checked: at the top of the
// pipeline or one of a loop's steps.
func gateStep(name string, step rawStep) (runner.Step, error) {
	msg := strings.TrimSpace(step.gate.message)
	if msg == "" {
		return runner.Step{}, fmt.Errorf("%s: step %s: gate message is required", name, step.name)
	}
	if strings.ContainsRune(msg, '\x00') || !utf8.ValidString(msg) {
		return runner.Step{}, fmt.Errorf("%s: step %s: gate message must be valid UTF-8 without NUL bytes", name, step.name)
	}
	if len(msg) > MaxGateMessageBytes {
		return runner.Step{}, fmt.Errorf("%s: step %s: gate message must be at most %d bytes", name, step.name, MaxGateMessageBytes)
	}
	if step.gate.details != "" && !protocol.ValidControlFileName(step.gate.details) {
		return runner.Step{}, fmt.Errorf("%s: step %s: invalid gate details filename %q (must match ^[A-Za-z0-9][A-Za-z0-9_.-]*$)", name, step.name, step.gate.details)
	}
	return runner.Step{
		Name: step.name,
		If:   step.condition,
		Gate: &runner.Gate{
			Message:       msg,
			TimeoutMillis: step.gate.timeoutMillis,
			Details:       step.gate.details,
		},
	}, nil
}

type triggerEdge struct {
	label     string
	varSource string
	target    string
	vars      map[string]string
}

func presetTriggerEdges(p Preset) []triggerEdge {
	var edges []triggerEdge
	for _, step := range p.Steps {
		if step.Trigger == nil {
			continue
		}
		edges = append(edges, triggerEdge{
			label:     "step " + step.Name + ": trigger",
			varSource: "trigger",
			target:    step.Trigger.Preset,
			vars:      step.Trigger.Vars,
		})
	}
	for idx, spec := range p.OnMerge {
		label := "on_merge"
		if len(p.OnMerge) > 1 {
			label = fmt.Sprintf("on_merge[%d]", idx)
		}
		edges = append(edges, triggerEdge{
			label:     label,
			varSource: "on_merge",
			target:    spec.Preset,
			vars:      spec.Vars,
		})
	}
	return edges
}

// validateTriggers checks every trigger step and on_merge entry after extends
// resolution: target presets exist, trigger vars match declared child inputs
// (without repo) and satisfy value limits, every required child input is
// provided via non-empty trigger vars or a same-named non-empty input on the
// parent preset (including across chained trigger/on_merge graphs), and the
// combined trigger + on_merge graph is acyclic. It also records inherited
// non-empty input constraints on each preset so ResolveVars rejects empty
// overrides up front.
func validateTriggers(presets map[string]Preset, names []string) error {
	for _, name := range names {
		preset := presets[name]
		for _, edge := range presetTriggerEdges(preset) {
			target, ok := presets[edge.target]
			if !ok {
				return fmt.Errorf("%s: %s references unknown pipeline %q", preset.Name, edge.label, edge.target)
			}
			for _, varName := range slices.Sorted(maps.Keys(edge.vars)) {
				if varName == ReservedInputRepo {
					return fmt.Errorf("%s: %s var %q is reserved", preset.Name, edge.label, varName)
				}
				if _, declared := target.Inputs[varName]; !declared {
					return fmt.Errorf("%s: %s var %q is not an input of pipeline %q", preset.Name, edge.label, varName, target.Name)
				}
				if err := ValidateInputValue(varName, edge.vars[varName]); err != nil {
					return fmt.Errorf("%s: %s %w", preset.Name, edge.label, err)
				}
			}
			for _, req := range target.RequiredInputs() {
				if val, provided := edge.vars[req]; provided {
					if val == "" {
						return fmt.Errorf("%s: %s pipeline %q requires non-empty input %q", preset.Name, edge.label, target.Name, req)
					}
					continue
				}
				parentIn, inherited := preset.Inputs[req]
				if !inherited {
					return fmt.Errorf("%s: %s pipeline %q requires input %q, which is not provided in %s.vars or declared on pipeline %q", preset.Name, edge.label, target.Name, req, edge.varSource, preset.Name)
				}
				if parentIn.Default != nil && *parentIn.Default == "" {
					return fmt.Errorf("%s: %s pipeline %q requires non-empty input %q, but pipeline %q declares input %q with an empty default", preset.Name, edge.label, target.Name, req, preset.Name, req)
				}
			}
		}
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(presets))
	postOrder := make([]string, 0, len(names))
	var visit func(name string, path []string) error
	visit = func(name string, path []string) error {
		state[name] = visiting
		nextPath := append(path, name)
		for _, edge := range presetTriggerEdges(presets[name]) {
			switch state[edge.target] {
			case visiting:
				idx := slices.Index(nextPath, edge.target)
				cycle := strings.Join(append(append([]string(nil), nextPath[idx:]...), edge.target), " -> ")
				return fmt.Errorf("trigger cycle: %s", cycle)
			case unvisited:
				if err := visit(edge.target, nextPath); err != nil {
					return err
				}
			}
		}
		state[name] = visited
		postOrder = append(postOrder, name)
		return nil
	}
	for _, name := range names {
		if state[name] == unvisited {
			if err := visit(name, nil); err != nil {
				return err
			}
		}
	}

	// Propagate non-empty input constraints bottom-up along the acyclic trigger
	// graph so chained inheritance (A -> B -> C) rejects empty defaults or empty
	// vars overrides and marks optional parent inputs that cannot accept "".
	nonEmpty := make(map[string]map[string]string, len(presets))
	for _, name := range postOrder {
		preset := presets[name]
		required := make(map[string]string)
		for _, req := range preset.RequiredInputs() {
			required[req] = preset.Name
		}
		var inheritedNonEmpty map[string]string
		for _, edge := range presetTriggerEdges(preset) {
			target := presets[edge.target]
			targetNonEmpty := nonEmpty[edge.target]
			for _, req := range slices.Sorted(maps.Keys(targetNonEmpty)) {
				downstream := targetNonEmpty[req]
				if val, provided := edge.vars[req]; provided {
					if val == "" {
						if downstream == target.Name {
							return fmt.Errorf("%s: %s pipeline %q requires non-empty input %q", preset.Name, edge.label, target.Name, req)
						}
						return fmt.Errorf("%s: %s pipeline %q requires non-empty input %q (inherited by downstream pipeline %q)", preset.Name, edge.label, target.Name, req, downstream)
					}
					continue
				}
				parentIn, inherited := preset.Inputs[req]
				if !inherited {
					continue
				}
				if parentIn.Default != nil && *parentIn.Default == "" {
					if downstream == target.Name {
						return fmt.Errorf("%s: %s pipeline %q requires non-empty input %q, but pipeline %q declares input %q with an empty default", preset.Name, edge.label, target.Name, req, preset.Name, req)
					}
					return fmt.Errorf("%s: %s pipeline %q requires non-empty input %q (inherited by downstream pipeline %q), but pipeline %q declares input %q with an empty default", preset.Name, edge.label, target.Name, req, downstream, preset.Name, req)
				}
				if _, exists := required[req]; !exists {
					required[req] = downstream
				}
				if !parentIn.Required() {
					if inheritedNonEmpty == nil {
						inheritedNonEmpty = make(map[string]string)
					}
					if _, exists := inheritedNonEmpty[req]; !exists {
						inheritedNonEmpty[req] = downstream
					}
				}
			}
		}
		nonEmpty[name] = required
		preset.inheritedNonEmpty = inheritedNonEmpty
		preset.nonEmptyComputed = true
		presets[name] = preset
	}
	return nil
}

// Validate checks what depends on the control plane's own configuration.
func (f *Factory) Validate(defaultPipeline string, repositories []string) error {
	def, ok := f.Preset(defaultPipeline)
	if !ok {
		return fmt.Errorf("default_pipeline %q is not in the factory", defaultPipeline)
	}
	if required := def.RequiredInputs(); len(required) > 0 {
		return fmt.Errorf("default_pipeline %q declares required inputs (%s) and cannot be used as default_pipeline", defaultPipeline, strings.Join(required, ", "))
	}
	if _, err := def.ResolveVars(nil); err != nil {
		return fmt.Errorf("default_pipeline %q: %w", defaultPipeline, err)
	}
	for _, automation := range f.Automations {
		preset, ok := f.Preset(automation.Preset)
		if !ok {
			return fmt.Errorf("automation %s: pipeline %q is not in the factory", automation.Name, automation.Preset)
		}
		if !slices.Contains(repositories, automation.Repo) {
			return fmt.Errorf("automation %s: repository %q is not in github.repositories", automation.Name, automation.Repo)
		}
		if _, err := preset.ResolveVars(automation.Vars); err != nil {
			return fmt.Errorf("automation %s: %w", automation.Name, err)
		}
	}
	return nil
}

// regularFiles lists the regular files in a folder, in name order. A missing
// folder has none.
func regularFiles(fsys fs.FS, directory string) ([]string, error) {
	entries, err := fs.ReadDir(fsys, directory)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			return nil, fmt.Errorf("%s/%s must be a regular file under 1 MiB", directory, entry.Name())
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}

func readFile(fsys fs.FS, path string) (string, error) {
	body, err := fs.ReadFile(fsys, path)
	if err != nil {
		return "", err
	}
	if len(body) > maxFileBytes {
		return "", fmt.Errorf("%s must be under 1 MiB", path)
	}
	return string(body), nil
}

// eachFile visits the regular files in a folder whose names end in suffix,
// in name order, by their name without it.
func eachFile(fsys fs.FS, directory, suffix string, visit func(name, body string) error) error {
	names, err := regularFiles(fsys, directory)
	if err != nil {
		return err
	}
	for _, file := range names {
		name, ok := strings.CutSuffix(file, suffix)
		if !ok {
			continue
		}
		if !validName.MatchString(name) {
			return fmt.Errorf("invalid file name %q", file)
		}
		body, err := readFile(fsys, directory+"/"+file)
		if err != nil {
			return err
		}
		if err := visit(name, body); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

const frontMatterFence = "---\n"

func parseAutomation(name, body string) (Automation, error) {
	if strings.HasPrefix(body, "+++\n") {
		return Automation{}, errors.New("front matter is TOML between +++ lines, and Machinist now reads YAML between --- lines")
	}
	if !strings.HasPrefix(body, frontMatterFence) {
		return Automation{}, errors.New("must start with --- YAML front matter")
	}
	front, prompt, found := strings.Cut(strings.TrimPrefix(body, frontMatterFence), "\n"+frontMatterFence)
	if !found {
		return Automation{}, errors.New("front matter is not closed with ---")
	}
	var settings struct {
		Schedule   string            `yaml:"schedule"`
		Timezone   string            `yaml:"timezone"`
		Repo       string            `yaml:"repo"`
		BaseBranch string            `yaml:"base_branch"`
		Pipeline   *string           `yaml:"pipeline"`
		Preset     *string           `yaml:"preset"`
		Harness    string            `yaml:"harness"`
		Model      string            `yaml:"model"`
		RunsOn     []string          `yaml:"runs_on"`
		Vars       map[string]string `yaml:"vars"`
	}
	if err := config.DecodeStrict(name, []byte(front), &settings); err != nil {
		return Automation{}, err
	}
	if settings.Pipeline != nil && settings.Preset != nil {
		return Automation{}, errors.New("cannot set both pipeline and preset")
	}
	var pipeline string
	if settings.Pipeline != nil {
		pipeline = strings.TrimSpace(*settings.Pipeline)
	} else if settings.Preset != nil {
		pipeline = strings.TrimSpace(*settings.Preset)
	}
	if settings.Repo == "" || pipeline == "" {
		return Automation{}, errors.New("repo and pipeline are required")
	}
	if err := protocol.ValidateBaseBranch(settings.BaseBranch); err != nil {
		return Automation{}, err
	}
	if err := ValidateHarnessOverride(strings.TrimSpace(settings.Harness)); err != nil {
		return Automation{}, err
	}
	runsOn, err := config.NormalizeLabels(settings.RunsOn)
	if err != nil {
		return Automation{}, fmt.Errorf("runs_on: %w", err)
	}
	if strings.TrimSpace(prompt) == "" {
		return Automation{}, errors.New("prompt is empty")
	}
	var cron *triggers.Cron
	schedule := strings.TrimSpace(settings.Schedule)
	timezone := strings.TrimSpace(settings.Timezone)
	if schedule != "" {
		var err error
		cron, err = triggers.ParseCron(schedule, timezone)
		if err != nil {
			return Automation{}, err
		}
	} else if timezone != "" {
		return Automation{}, errors.New("timezone requires schedule")
	}
	var vars map[string]string
	if len(settings.Vars) > 0 {
		vars = maps.Clone(settings.Vars)
	}
	return Automation{
		Name:       name,
		Repo:       settings.Repo,
		BaseBranch: settings.BaseBranch,
		Preset:     pipeline,
		Harness:    strings.TrimSpace(settings.Harness),
		Model:      strings.TrimSpace(settings.Model),
		RunsOn:     runsOn,
		Vars:       vars,
		Prompt:     strings.TrimSpace(prompt),
		Cron:       cron,
	}, nil
}

// validateConditions checks every step's if, once extends is expanded: each
// steps.<step> must name a step earlier in the pipeline, and each
// inputs.<name> an input the pipeline declares.
func validateConditions(steps []runner.Step, inputs map[string]Input) error {
	earlier := map[string]bool{}
	// check reads one condition: field names it in an error, as if or
	// loop.until.
	check := func(name, field, source string, branch bool) error {
		if source == "" {
			return nil
		}
		condition, err := flow.Parse(source)
		if err != nil {
			return fmt.Errorf("step %s: %s: %w", name, field, err)
		}
		for _, ref := range condition.References() {
			switch ref.Kind {
			case "input":
				if _, ok := inputs[ref.Name]; !ok {
					return fmt.Errorf("step %s: %s: %s is not an input of this pipeline", name, field, ref)
				}
			default:
				// A loop's step may read itself as it last ran.
				if ref.Step == name && !earlier[ref.Step] {
					return fmt.Errorf("step %s: %s: %s is this step; a condition can only read earlier steps", name, field, ref)
				}
				if !earlier[ref.Step] {
					if branch {
						return fmt.Errorf("step %s: %s: %s names no earlier step; a branch can read only steps before its group", name, field, ref)
					}
					return fmt.Errorf("step %s: %s: %s names no earlier step", name, field, ref)
				}
			}
		}
		return nil
	}
	for _, step := range steps {
		if err := check(step.Name, "if", step.If, false); err != nil {
			return err
		}
		if step.Loop != nil {
			// A loop's steps and its until read the steps before it, the
			// loop itself, and any of its steps, as they last ran.
			earlier[step.Name] = true
			for _, inner := range step.Loop.Steps {
				earlier[inner.Name] = true
			}
			for _, inner := range step.Loop.Steps {
				if err := check(inner.Name, "if", inner.If, false); err != nil {
					return fmt.Errorf("step %s: %w", step.Name, err)
				}
			}
			if err := check(step.Name, "loop.until", step.Loop.Until, false); err != nil {
				return err
			}
			continue
		}
		// A branch reads the steps before its group, never a sibling.
		for _, branch := range step.Parallel {
			if err := check(branch.Name, "if", branch.If, true); err != nil {
				return fmt.Errorf("step %s: %w", step.Name, err)
			}
		}
		earlier[step.Name] = true
		for _, branch := range step.Parallel {
			earlier[branch.Name] = true
		}
	}
	return nil
}
