package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/tickets"
)

// factoryWatchInterval is how often a control plane looks for changes another
// control plane made to the pipelines.
const factoryWatchInterval = 5 * time.Second

// importActor is who the imported pipelines, agents, scripts and prompts are
// recorded as written by.
const importActor = "import"

// storedFactory is the factory as the database holds it, read into specs.
type storedFactory struct {
	revision        int64
	imported        bool
	defaultPipeline string
	source          factory.Source
	items           map[factoryKey]tickets.FactoryItem
}

type factoryKey struct{ kind, name string }

func emptySource() factory.Source {
	return factory.Source{Pipelines: map[string]factory.PipelineSpec{}, Agents: map[string]factory.AgentSpec{}, Files: map[string]string{}, Blocks: map[string]factory.BlockSpec{}}
}

func readStoredFactory(ctx context.Context, store *tickets.Store) (storedFactory, error) {
	held, err := store.Factory(ctx)
	if err != nil {
		return storedFactory{}, fmt.Errorf("read the pipelines: %w", err)
	}
	stored := storedFactory{
		revision:        held.Revision,
		imported:        held.Imported,
		defaultPipeline: held.DefaultPipeline,
		source:          emptySource(),
		items:           map[factoryKey]tickets.FactoryItem{},
	}
	for _, item := range held.Items {
		stored.items[factoryKey{item.Kind, item.Name}] = item
		switch item.Kind {
		case tickets.FactoryPipeline:
			var spec factory.PipelineSpec
			if err := json.Unmarshal([]byte(item.Body), &spec); err != nil {
				return storedFactory{}, fmt.Errorf("pipeline %s: %w", item.Name, err)
			}
			stored.source.Pipelines[item.Name] = spec
		case tickets.FactoryAgent:
			var spec factory.AgentSpec
			if err := json.Unmarshal([]byte(item.Body), &spec); err != nil {
				return storedFactory{}, fmt.Errorf("agent %s: %w", item.Name, err)
			}
			stored.source.Agents[item.Name] = spec
		case tickets.FactoryFile:
			stored.source.Files[item.Name] = item.Body
		case tickets.FactoryBlock:
			var spec factory.BlockSpec
			if err := json.Unmarshal([]byte(item.Body), &spec); err != nil {
				return storedFactory{}, fmt.Errorf("block %s: %w", item.Name, err)
			}
			stored.source.Blocks[item.Name] = spec
		}
	}
	return stored, nil
}

// LoadFactory builds the pipelines, agents, scripts and prompts jobs run on
// from the database. The first time, it imports them: from the factory folder
// in server.factory when there is one, or else the starter factory, with
// server.default_pipeline as the default pipeline. It returns the
// configuration with the database's default pipeline in it.
func LoadFactory(ctx context.Context, store *tickets.Store, machinistConfig config.Config, log io.Writer) (config.Config, *factory.Factory, error) {
	if log == nil {
		log = io.Discard
	}
	stored, err := readStoredFactory(ctx, store)
	if err != nil {
		return config.Config{}, nil, err
	}
	if !stored.imported {
		if err := importFactory(ctx, store, machinistConfig, stored.revision, log); err != nil {
			return config.Config{}, nil, err
		}
		if stored, err = readStoredFactory(ctx, store); err != nil {
			return config.Config{}, nil, err
		}
	}
	built, err := factory.Build(stored.source)
	if err != nil {
		return config.Config{}, nil, fmt.Errorf("the pipelines in the database: %w", err)
	}
	machinistConfig.Server.DefaultPipeline = stored.defaultPipeline
	machinistConfig.Server.DefaultPreset = ""
	return machinistConfig, built, nil
}

func importFactory(ctx context.Context, store *tickets.Store, machinistConfig config.Config, revision int64, log io.Writer) error {
	from := machinistConfig.Server.Factory
	var source factory.Source
	var err error
	if info, statErr := os.Stat(from); statErr == nil && info.IsDir() {
		source, err = factory.ReadDir(from)
	} else {
		from = "the starter factory"
		source, err = factory.ReadFS(factory.Shipped())
	}
	if err != nil {
		return fmt.Errorf("import %s: %w", from, err)
	}
	if _, err := factory.Build(source); err != nil {
		return fmt.Errorf("import %s: %w", from, err)
	}
	for _, automation := range source.Automations {
		imported := tickets.Automation{
			Name:       automation.Name,
			Repo:       automation.Repo,
			BaseBranch: automation.BaseBranch,
			Pipeline:   automation.Preset,
			Prompt:     automation.Prompt,
			Harness:    automation.Harness,
			Model:      automation.Model,
			RunsOn:     automation.RunsOn,
			Vars:       automation.Vars,
			CreatedBy:  importActor,
		}
		if automation.Cron != nil {
			imported.Schedule = automation.Cron.Expression()
			imported.Timezone = automation.Cron.Timezone()
		}
		if _, err := store.CreateAutomation(ctx, imported); errors.Is(err, tickets.ErrAutomationExists) {
			fmt.Fprintf(log, "machinist: warning: automation %s is already in the database, so automations/%s.md was not imported\n", automation.Name, automation.Name)
		} else if err != nil {
			return fmt.Errorf("import automation %s: %w", automation.Name, err)
		}
	}
	draft := newFactoryDraft(storedFactory{revision: revision, source: emptySource(), items: map[factoryKey]tickets.FactoryItem{}}, importActor)
	for name, spec := range source.Pipelines {
		if err := draft.putPipeline(name, spec); err != nil {
			return err
		}
	}
	for name, spec := range source.Agents {
		if err := draft.putAgent(name, spec); err != nil {
			return err
		}
	}
	for path, body := range source.Files {
		draft.putFile(path, body)
	}
	for name, spec := range source.Blocks {
		if err := draft.putBlock(name, spec); err != nil {
			return err
		}
	}
	draft.setDefault(machinistConfig.Server.EffectiveDefaultPipeline())
	write := draft.finish()
	write.Imported = true
	if _, err := store.WriteFactory(ctx, write); err != nil {
		return fmt.Errorf("import %s: %w", from, err)
	}
	fmt.Fprintf(log, "machinist: imported %s, %s, %s and %s from %s into the database; edit them in Settings → Pipelines and agents. Machinist no longer reads %s\n",
		count(len(source.Pipelines), "pipeline", "pipelines"), count(len(source.Agents), "agent", "agents"),
		count(len(source.Files), "script or prompt", "scripts and prompts"), count(len(source.Automations), "automation", "automations"), from, from)
	return nil
}

// factoryDraft is a change to the factory being made: the source as it will
// be, and the write that makes it so.
type factoryDraft struct {
	stored          storedFactory
	source          factory.Source
	defaultPipeline string
	actor           string
	puts            map[factoryKey]string
	deletes         map[factoryKey]bool
	renames         map[string]string
	defaultChanged  bool
}

func newFactoryDraft(stored storedFactory, actor string) *factoryDraft {
	return &factoryDraft{
		stored: stored,
		source: factory.Source{
			Pipelines:   maps.Clone(stored.source.Pipelines),
			Agents:      maps.Clone(stored.source.Agents),
			Files:       maps.Clone(stored.source.Files),
			Blocks:      maps.Clone(stored.source.Blocks),
			Automations: stored.source.Automations,
		},
		defaultPipeline: stored.defaultPipeline,
		actor:           actor,
		puts:            map[factoryKey]string{},
		deletes:         map[factoryKey]bool{},
		renames:         map[string]string{},
	}
}

func (d *factoryDraft) put(key factoryKey, body string) {
	delete(d.deletes, key)
	d.puts[key] = body
}

func (d *factoryDraft) remove(key factoryKey) {
	delete(d.puts, key)
	if _, ok := d.stored.items[key]; ok {
		d.deletes[key] = true
	}
}

func (d *factoryDraft) putPipeline(name string, spec factory.PipelineSpec) error {
	body, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	d.source.Pipelines[name] = spec
	d.put(factoryKey{tickets.FactoryPipeline, name}, string(body))
	return nil
}

func (d *factoryDraft) putAgent(name string, spec factory.AgentSpec) error {
	body, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	d.source.Agents[name] = spec
	d.put(factoryKey{tickets.FactoryAgent, name}, string(body))
	return nil
}

func (d *factoryDraft) putBlock(name string, spec factory.BlockSpec) error {
	body, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	if d.source.Blocks == nil {
		d.source.Blocks = map[string]factory.BlockSpec{}
	}
	d.source.Blocks[name] = spec
	d.put(factoryKey{tickets.FactoryBlock, name}, string(body))
	return nil
}

func (d *factoryDraft) deleteBlock(name string) {
	delete(d.source.Blocks, name)
	d.remove(factoryKey{tickets.FactoryBlock, name})
}

// renameBlock renames a block, and the steps that use it.
func (d *factoryDraft) renameBlock(old, renamed string) error {
	spec := d.source.Blocks[old]
	d.deleteBlock(old)
	if err := d.putBlock(renamed, spec); err != nil {
		return err
	}
	return d.changeSteps(func(step *factory.StepSpec) bool {
		if step.Uses != old {
			return false
		}
		step.Uses = renamed
		return true
	})
}

// changeSteps calls change on every step of every pipeline and block,
// branches and loop steps too, and saves each one it changed.
func (d *factoryDraft) changeSteps(change func(*factory.StepSpec) bool) error {
	var walk func(steps []factory.StepSpec) ([]factory.StepSpec, bool)
	walk = func(steps []factory.StepSpec) ([]factory.StepSpec, bool) {
		copied := slices.Clone(steps)
		changed := false
		for i := range copied {
			if change(&copied[i]) {
				changed = true
			}
			if copied[i].Parallel != nil {
				if branches, ok := walk(*copied[i].Parallel); ok {
					copied[i].Parallel = &branches
					changed = true
				}
			}
			if copied[i].Loop != nil {
				if inner, ok := walk(copied[i].Loop.Steps); ok {
					loop := *copied[i].Loop
					loop.Steps = inner
					copied[i].Loop = &loop
					changed = true
				}
			}
		}
		return copied, changed
	}
	for _, name := range slices.Sorted(maps.Keys(d.source.Pipelines)) {
		pipeline := d.source.Pipelines[name]
		if steps, changed := walk(pipeline.Steps); changed {
			pipeline.Steps = steps
			if err := d.putPipeline(name, pipeline); err != nil {
				return err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(d.source.Blocks)) {
		block := d.source.Blocks[name]
		if steps, changed := walk(block.Steps); changed {
			block.Steps = steps
			if err := d.putBlock(name, block); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *factoryDraft) putFile(path, body string) {
	d.source.Files[path] = body
	d.put(factoryKey{tickets.FactoryFile, path}, body)
}

func (d *factoryDraft) setDefault(name string) {
	d.defaultPipeline = name
	d.defaultChanged = true
}

// renamePipeline renames a pipeline, and points the default pipeline,
// automations, and other pipelines' extends, triggers and on_merge at its new
// name.
func (d *factoryDraft) renamePipeline(old, renamed string) error {
	spec := d.source.Pipelines[old]
	delete(d.source.Pipelines, old)
	d.remove(factoryKey{tickets.FactoryPipeline, old})
	if err := d.putPipeline(renamed, spec); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(d.source.Pipelines)) {
		other := d.source.Pipelines[name]
		changed := false
		if other.Extends == old {
			other.Extends = renamed
			changed = true
		}
		steps := slices.Clone(other.Steps)
		for i, step := range steps {
			if step.Trigger != nil && step.Trigger.Pipeline == old {
				trigger := *step.Trigger
				trigger.Pipeline = renamed
				steps[i].Trigger = &trigger
				changed = true
			}
		}
		other.Steps = steps
		if other.OnMerge != nil {
			onMerge := slices.Clone(*other.OnMerge)
			for i := range onMerge {
				if onMerge[i].Pipeline == old {
					onMerge[i].Pipeline = renamed
					changed = true
				}
			}
			other.OnMerge = &onMerge
		}
		if changed {
			if err := d.putPipeline(name, other); err != nil {
				return err
			}
		}
	}
	if d.defaultPipeline == old {
		d.setDefault(renamed)
	}
	d.renames[old] = renamed
	return nil
}

func (d *factoryDraft) deletePipeline(name string) {
	delete(d.source.Pipelines, name)
	d.remove(factoryKey{tickets.FactoryPipeline, name})
}

// renameAgent renames an agent, and the steps that run it, wherever they are.
func (d *factoryDraft) renameAgent(old, renamed string) error {
	spec := d.source.Agents[old]
	delete(d.source.Agents, old)
	d.remove(factoryKey{tickets.FactoryAgent, old})
	if err := d.putAgent(renamed, spec); err != nil {
		return err
	}
	return d.changeSteps(func(step *factory.StepSpec) bool {
		if step.Agent != old {
			return false
		}
		step.Agent = renamed
		return true
	})
}

func (d *factoryDraft) deleteAgent(name string) {
	delete(d.source.Agents, name)
	d.remove(factoryKey{tickets.FactoryAgent, name})
}

func (d *factoryDraft) deleteFile(path string) {
	delete(d.source.Files, path)
	d.remove(factoryKey{tickets.FactoryFile, path})
}

// finish is the write that makes the change, in a fixed order.
func (d *factoryDraft) finish() tickets.FactoryWrite {
	write := tickets.FactoryWrite{Revision: d.stored.revision, Actor: d.actor}
	for _, key := range sortedKeys(d.deletes) {
		write.Delete = append(write.Delete, tickets.FactoryItem{Kind: key.kind, Name: key.name})
	}
	for _, key := range sortedKeys(d.puts) {
		write.Put = append(write.Put, tickets.FactoryItem{Kind: key.kind, Name: key.name, Body: d.puts[key]})
	}
	if d.defaultChanged {
		name := d.defaultPipeline
		write.DefaultPipeline = &name
	}
	if len(d.renames) > 0 {
		write.RenamePipelines = maps.Clone(d.renames)
	}
	return write
}

func sortedKeys[V any](items map[factoryKey]V) []factoryKey {
	keys := slices.Collect(maps.Keys(items))
	slices.SortFunc(keys, func(a, b factoryKey) int {
		return strings.Compare(a.kind+"\x00"+a.name, b.kind+"\x00"+b.name)
	})
	return keys
}

// factoryError is a change to the factory refused with an HTTP status.
type factoryError struct {
	status int
	err    error
}

func (e factoryError) Error() string { return e.err.Error() }
func (e factoryError) Unwrap() error { return e.err }

func refuse(status int, format string, args ...any) error {
	return factoryError{status: status, err: fmt.Errorf(format, args...)}
}

// changeFactory makes a change to the pipelines, agents, scripts or prompts.
// The change is made to a copy, which is built and checked against the
// configuration as start would; only if it is valid is it saved and swapped
// in, so a running control plane never holds pipelines it could not start
// with.
func (s *Server) changeFactory(ctx context.Context, actor string, change func(*factoryDraft, config.Config) error) error {
	if s.store == nil {
		return refuse(http.StatusServiceUnavailable, "there is no database")
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	stored, err := readStoredFactory(ctx, s.store)
	if err != nil {
		return err
	}
	current := s.state().config
	draft := newFactoryDraft(stored, actor)
	if err := change(draft, current); err != nil {
		return err
	}
	built, err := factory.Build(draft.source)
	if err != nil {
		return refuse(http.StatusBadRequest, "%s", err)
	}
	nextConfig := current
	nextConfig.Server.DefaultPipeline = draft.defaultPipeline
	nextConfig.Server.DefaultPreset = ""
	next, err := s.prepare(ctx, nextConfig, built)
	if err != nil {
		if errors.Is(err, errReloadInvalid) {
			return refuse(http.StatusBadRequest, "%s", strings.TrimPrefix(err.Error(), errReloadInvalid.Error()+": "))
		}
		return err
	}
	revision, err := s.store.WriteFactory(ctx, draft.finish())
	if errors.Is(err, tickets.ErrFactoryChanged) {
		return refuse(http.StatusConflict, "%s", err)
	}
	if err != nil {
		return err
	}
	s.commit(next)
	s.factoryRevision = revision
	return nil
}

// watchFactory rebuilds the pipelines when another control plane changes
// them.
func (s *Server) watchFactory(ctx context.Context) {
	if s.store == nil {
		return
	}
	ticker := time.NewTicker(factoryWatchInterval)
	defer ticker.Stop()
	failing := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		err := s.refreshFactory(ctx)
		switch {
		case err != nil && err.Error() != failing:
			failing = err.Error()
			fmt.Fprintf(s.log, "machinist: warning: could not apply pipelines changed by another control plane: %v\n", err)
		case err == nil:
			failing = ""
		}
	}
}

// refreshFactory rebuilds the pipelines from the database if they changed
// since this control plane last built them.
func (s *Server) refreshFactory(ctx context.Context) error {
	revision, err := s.store.FactoryRevision(ctx)
	if err != nil {
		return err
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	if revision == s.factoryRevision {
		return nil
	}
	stored, err := readStoredFactory(ctx, s.store)
	if err != nil {
		return err
	}
	built, err := factory.Build(stored.source)
	if err != nil {
		return err
	}
	nextConfig := s.state().config
	nextConfig.Server.DefaultPipeline = stored.defaultPipeline
	nextConfig.Server.DefaultPreset = ""
	next, err := s.prepare(ctx, nextConfig, built)
	if err != nil {
		return err
	}
	s.commit(next)
	s.factoryRevision = stored.revision
	return nil
}

// agentCommand finds a script or command that runs an agent by name.
func agentCommand(name string) *regexp.Regexp {
	return regexp.MustCompile(`machinist\s+agent\s+` + regexp.QuoteMeta(name) + `\b`)
}

// pipelineUses lists what refers to a pipeline: the default, automations,
// the Linear and GitHub Issues sections of config.yaml, and other pipelines.
func pipelineUses(name string, source factory.Source, defaultPipeline string, automations []tickets.Automation, machinistConfig config.Config) []string {
	var uses []string
	if name == defaultPipeline {
		uses = append(uses, "it is the default pipeline")
	}
	for _, automation := range automations {
		if automation.Pipeline == name {
			uses = append(uses, "automation "+automation.Name)
		}
	}
	uses = append(uses, configPipelineUses(name, machinistConfig)...)
	for _, other := range slices.Sorted(maps.Keys(source.Pipelines)) {
		if other == name {
			continue
		}
		spec := source.Pipelines[other]
		switch {
		case spec.Extends == name:
			uses = append(uses, "pipeline "+other+" extends it")
		case slices.ContainsFunc(spec.Steps, func(step factory.StepSpec) bool { return step.Trigger != nil && step.Trigger.Pipeline == name }):
			uses = append(uses, "pipeline "+other+" starts it")
		case spec.OnMerge != nil && slices.ContainsFunc(*spec.OnMerge, func(target factory.TargetSpec) bool { return target.Pipeline == name }):
			uses = append(uses, "pipeline "+other+" starts it on merge")
		}
	}
	for _, block := range slices.Sorted(maps.Keys(source.Blocks)) {
		if slices.ContainsFunc(source.Blocks[block].Steps, func(step factory.StepSpec) bool { return step.Trigger != nil && step.Trigger.Pipeline == name }) {
			uses = append(uses, "block "+block+" starts it")
		}
	}
	return uses
}

// blockUses lists the pipelines that use a block, as pipeline → step.
func blockUses(name string, source factory.Source) []string {
	var uses []string
	for _, pipeline := range slices.Sorted(maps.Keys(source.Pipelines)) {
		for _, step := range source.Pipelines[pipeline].Steps {
			if step.Uses == name {
				uses = append(uses, pipeline+" → "+step.Name)
			}
		}
	}
	return uses
}

// everyStep lists each pipeline's and block's steps, branches and loop steps
// included, with where each is: "pipeline → step", or "block X → step".
func everyStep(source factory.Source, visit func(where string, step factory.StepSpec)) {
	for _, pipeline := range slices.Sorted(maps.Keys(source.Pipelines)) {
		for _, top := range source.Pipelines[pipeline].Steps {
			for _, step := range top.Commands() {
				visit(pipeline+" → "+step.Name, step)
			}
		}
	}
	for _, block := range slices.Sorted(maps.Keys(source.Blocks)) {
		for _, top := range source.Blocks[block].Steps {
			for _, step := range top.Commands() {
				visit("block "+block+" → "+step.Name, step)
			}
		}
	}
}

// configPipelineUses lists the sections of config.yaml that name a pipeline.
func configPipelineUses(name string, machinistConfig config.Config) []string {
	var uses []string
	if machinistConfig.Linear.Enabled() && machinistConfig.Linear.EffectivePipeline() == name {
		uses = append(uses, "linear.pipeline in config.yaml")
	}
	if machinistConfig.GitHubIssues.Enabled() && machinistConfig.GitHubIssues.EffectivePipeline() == name {
		uses = append(uses, "github_issues.pipeline in config.yaml")
	}
	return uses
}

// agentUses lists the steps that run an agent, and the scripts and commands
// that name it.
func agentUses(name string, source factory.Source) (steps, mentions []string) {
	command := agentCommand(name)
	everyStep(source, func(where string, step factory.StepSpec) {
		if step.Agent == name {
			steps = append(steps, where)
		}
		if command.MatchString(step.Run) {
			mentions = append(mentions, where)
		}
	})
	for _, path := range slices.Sorted(maps.Keys(source.Files)) {
		if command.MatchString(source.Files[path]) {
			mentions = append(mentions, path)
		}
	}
	return steps, mentions
}

// fileMention finds a script or prompt named in a command or text: by its file
// name, since scripts are on the PATH of every step, standing as a word of its
// own. A period after it may end a sentence, but not start an extension.
func fileMention(path string) *regexp.Regexp {
	name := path[strings.LastIndex(path, "/")+1:]
	return regexp.MustCompile(`(^|[^A-Za-z0-9_.-])` + regexp.QuoteMeta(name) + `($|[^A-Za-z0-9_.-]|\.($|[^A-Za-z0-9_-]))`)
}

// fileUses lists the steps, scripts, prompts and agents that name a script or
// prompt, or the agents that use an MCP server.
func fileUses(path string, source factory.Source) []string {
	if name, ok := strings.CutPrefix(path, "mcp/"); ok {
		return mcpUses(strings.TrimSuffix(name, ".json"), source)
	}
	mention := fileMention(path)
	var uses []string
	everyStep(source, func(where string, step factory.StepSpec) {
		if mention.MatchString(step.Run) {
			uses = append(uses, where)
		}
	})
	if prompt, ok := strings.CutPrefix(path, "prompts/"); ok {
		name := strings.TrimSuffix(prompt, ".md")
		for _, pipeline := range slices.Sorted(maps.Keys(source.Pipelines)) {
			if rules := source.Pipelines[pipeline].Rules; rules != nil && slices.ContainsFunc(*rules, func(rule string) bool {
				return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(rule), "prompts/"), ".md") == name
			}) {
				uses = append(uses, pipeline+" → rules")
			}
		}
		uses = append(uses, inputUses(name, mention, source)...)
	}
	for _, other := range slices.Sorted(maps.Keys(source.Files)) {
		if other != path && mention.MatchString(source.Files[other]) {
			uses = append(uses, other)
		}
	}
	for _, agent := range slices.Sorted(maps.Keys(source.Agents)) {
		if mention.MatchString(source.Agents[agent].Prompt) {
			uses = append(uses, "agent "+agent)
		}
	}
	return uses
}

// inputUses lists the pipeline inputs whose default names a shared prompt, by
// its name or its path, such as plan-to-issues' template input naming the
// issue template prompts/feature.md as "feature".
func inputUses(name string, mention *regexp.Regexp, source factory.Source) []string {
	var uses []string
	for _, pipeline := range slices.Sorted(maps.Keys(source.Pipelines)) {
		inputs := source.Pipelines[pipeline].Inputs
		for _, input := range slices.Sorted(maps.Keys(inputs)) {
			value := inputs[input].Default
			if value == nil {
				continue
			}
			if trimmed := strings.TrimSpace(*value); trimmed == name || mention.MatchString(trimmed) {
				uses = append(uses, pipeline+" → input "+input)
			}
		}
	}
	return uses
}

// count says how many of something there are, in words.
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// mcpUses lists the agents that use an MCP server.
func mcpUses(name string, source factory.Source) []string {
	var uses []string
	for _, agent := range slices.Sorted(maps.Keys(source.Agents)) {
		if slices.Contains(source.Agents[agent].MCP, name) {
			uses = append(uses, "agent "+agent)
		}
	}
	return uses
}
