package factory

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/flow"
	"github.com/owainlewis/machinist/internal/harness"
	"go.yaml.in/yaml/v3"
)

// BlockSpec is a block: steps that pipelines use by name, with a step that
// says uses: <block>. Where a pipeline uses it, its steps take the place of
// that step, each named <step>-<block step>, so one block can be used twice.
// A block's conditions read only its own steps and the job's inputs, so it
// can be checked on its own and means the same in every pipeline.
type BlockSpec struct {
	Description string     `json:"description" yaml:"description"`
	Steps       []StepSpec `json:"steps" yaml:"steps"`
	// Layout is where the web app's canvas draws each step. No job reads it.
	Layout Layout `json:"layout,omitempty" yaml:"layout,omitempty"`
}

// YAML is the block as a block file.
func (b BlockSpec) YAML() (string, error) {
	body, err := yaml.Marshal(b)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// ParseBlockSpec reads a block file.
func ParseBlockSpec(name, body string) (BlockSpec, error) {
	var spec BlockSpec
	if err := config.DecodeStrict(name, []byte(body), &spec); err != nil {
		return BlockSpec{}, err
	}
	return spec, nil
}

// maxBlockSteps bounds a block's steps, branches and loop steps together.
const maxBlockSteps = 32

// checkBlock checks a block on its own: its name and shape, and that its
// steps, built as a pipeline of their own, are valid. others are the
// pipelines a trigger in it may start.
func checkBlock(name string, block BlockSpec, agents map[string]harness.Agent, others map[string]rawPreset) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("invalid name %q", name)
	}
	if strings.TrimSpace(block.Description) == "" {
		return fmt.Errorf("%s: give it a description", name)
	}
	if len(block.Steps) == 0 {
		return fmt.Errorf("%s: a block has at least one step", name)
	}
	if err := block.Layout.check(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	inputs := map[string]InputSpec{}
	count := 0
	var walk func(steps []StepSpec, top bool) error
	walk = func(steps []StepSpec, top bool) error {
		for _, step := range steps {
			count++
			switch {
			case step.Uses != "":
				return fmt.Errorf("%s: step %s: a block cannot use another block", name, step.Name)
			case top && (step.Before != "" || step.After != ""):
				return fmt.Errorf("%s: step %s: a block's steps are in order; before and after are for pipelines that extend another", name, step.Name)
			}
			for _, condition := range []string{deref(step.If), loopUntil(step)} {
				if condition == "" {
					continue
				}
				parsed, err := flow.Parse(condition)
				if err != nil {
					return fmt.Errorf("%s: step %s: %w", name, step.Name, err)
				}
				for _, ref := range parsed.References() {
					if ref.Kind == "input" {
						inputs[ref.Name] = InputSpec{Default: new(string)}
					}
				}
			}
			if step.Parallel != nil {
				if err := walk(*step.Parallel, false); err != nil {
					return err
				}
			}
			if step.Loop != nil {
				if err := walk(step.Loop.Steps, false); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(block.Steps, true); err != nil {
		return err
	}
	if count > maxBlockSteps {
		return fmt.Errorf("%s: a block has at most %d steps, counting branches and loop steps", name, maxBlockSteps)
	}
	// The block's steps as a pipeline of their own, which takes every input
	// they read, so the usual checks say whether the steps are valid and read
	// only each other. The name cannot be a pipeline's.
	alone := PipelineSpec{Description: block.Description, Inputs: inputs, Steps: block.Steps}
	body, err := alone.YAML()
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	key := "block " + name
	preset, err := parsePreset(key, body, agents)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	all := maps.Clone(others)
	all[key] = preset
	if _, err := resolvePresets(all); err != nil {
		return fmt.Errorf("%s: %s", name, strings.ReplaceAll(strings.TrimPrefix(err.Error(), key+": "), key, "the block"))
	}
	return nil
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func loopUntil(step StepSpec) string {
	if step.Loop == nil {
		return ""
	}
	return step.Loop.Until
}

// expandBlocks puts each block a pipeline uses in place of the step that
// uses it. The block's steps are renamed <step>-<block step>, and their
// conditions follow. The using step's if is added to each of the block's
// steps, and its before or after places them in a pipeline that extends
// another.
func expandBlocks(spec PipelineSpec, blocks map[string]BlockSpec) (PipelineSpec, error) {
	uses := func(step StepSpec) bool {
		return slices.ContainsFunc(step.Commands(), func(inner StepSpec) bool { return inner.Uses != "" })
	}
	if !slices.ContainsFunc(spec.Steps, uses) {
		return spec, nil
	}
	expanded := spec
	expanded.Steps = make([]StepSpec, 0, len(spec.Steps))
	for _, step := range spec.Steps {
		for _, inner := range step.Commands()[1:] {
			if inner.Uses != "" {
				return PipelineSpec{}, fmt.Errorf("step %s: step %s: only a pipeline's own steps can use a block, not a branch or a loop's step", step.Name, inner.Name)
			}
		}
		if step.Uses == "" {
			expanded.Steps = append(expanded.Steps, step)
			continue
		}
		block, ok := blocks[step.Uses]
		if !ok {
			return PipelineSpec{}, fmt.Errorf("step %s: there is no block named %s", step.Name, step.Uses)
		}
		if other := usesExtras(step); other != "" {
			return PipelineSpec{}, fmt.Errorf("step %s: a step that uses a block has only name, if, before and after, not %s", step.Name, other)
		}
		if step.Before != "" && step.After != "" {
			return PipelineSpec{}, fmt.Errorf("step %s: give it before or after, not both", step.Name)
		}
		steps, err := renamedBlock(step.Name, block)
		if err != nil {
			return PipelineSpec{}, fmt.Errorf("step %s: block %s: %w", step.Name, step.Uses, err)
		}
		condition := strings.TrimSpace(deref(step.If))
		for index := range steps {
			if condition != "" {
				own := strings.TrimSpace(deref(steps[index].If))
				joined := "(" + condition + ")"
				if own != "" {
					joined += " && (" + own + ")"
				}
				steps[index].If = &joined
			}
			// Steps placed before or after the same base step keep their
			// order, so each takes the using step's place.
			steps[index].Before, steps[index].After = step.Before, step.After
		}
		expanded.Steps = append(expanded.Steps, steps...)
	}
	return expanded, nil
}

// usesExtras names a field a step that uses a block cannot have.
func usesExtras(step StepSpec) string {
	switch {
	case step.Agent != "":
		return "agent"
	case step.Run != "":
		return "run"
	case step.Gate != nil:
		return "gate"
	case step.Trigger != nil:
		return "trigger"
	case step.Parallel != nil:
		return "parallel"
	case step.Loop != nil:
		return "loop"
	case step.Timeout != "" || step.IdleTimeout != "":
		return "a timeout"
	case step.Harness != "" || step.Model != "":
		return "a harness or model"
	case step.Task != nil:
		return "task"
	case step.Prompt != nil:
		return "prompt"
	case step.Hide != nil:
		return "hide"
	case step.Image != nil:
		return "image"
	case step.Services != nil:
		return "services"
	case step.ContinueOnError != nil:
		return "continue_on_error"
	}
	return ""
}

// renamedBlock copies a block's steps, named for the step that uses it.
func renamedBlock(prefix string, block BlockSpec) ([]StepSpec, error) {
	names := map[string]string{}
	var collect func(steps []StepSpec)
	collect = func(steps []StepSpec) {
		for _, step := range steps {
			names[step.Name] = prefix + "-" + step.Name
			if step.Parallel != nil {
				collect(*step.Parallel)
			}
			if step.Loop != nil {
				collect(step.Loop.Steps)
			}
		}
	}
	collect(block.Steps)
	rename := func(step string) string { return names[step] }
	var copySteps func(steps []StepSpec) ([]StepSpec, error)
	copySteps = func(steps []StepSpec) ([]StepSpec, error) {
		copied := make([]StepSpec, len(steps))
		for index, step := range steps {
			step.Name = names[step.Name]
			if condition := deref(step.If); condition != "" {
				renamed, err := flow.RenameSteps(condition, rename)
				if err != nil {
					return nil, fmt.Errorf("step %s: if: %w", step.Name, err)
				}
				step.If = &renamed
			}
			if step.Parallel != nil {
				branches, err := copySteps(*step.Parallel)
				if err != nil {
					return nil, err
				}
				step.Parallel = &branches
			}
			if step.Loop != nil {
				loop := *step.Loop
				until, err := flow.RenameSteps(loop.Until, rename)
				if err != nil {
					return nil, fmt.Errorf("step %s: loop.until: %w", step.Name, err)
				}
				loop.Until = until
				if loop.Steps, err = copySteps(loop.Steps); err != nil {
					return nil, err
				}
				step.Loop = &loop
			}
			if step.Hide != nil {
				hide := slices.Clone(*step.Hide)
				step.Hide = &hide
			}
			if step.Services != nil {
				services := slices.Clone(*step.Services)
				step.Services = &services
			}
			copied[index] = step
		}
		return copied, nil
	}
	return copySteps(block.Steps)
}
