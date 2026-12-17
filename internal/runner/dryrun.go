package runner

import (
	"fmt"
	"maps"
	"strconv"

	"github.com/owainlewis/machinist/internal/flow"
)

// Supposed is what a dry run takes a step to do: its outcome, the outputs it
// writes, and whether it stops the run. For a gate, failure means it is
// denied.
type Supposed struct {
	Outcome string            `json:"outcome,omitempty"`
	Outputs map[string]string `json:"outputs,omitempty"`
	Stop    bool              `json:"stop,omitempty"`
}

// A Scenario says what each step is supposed to do in a dry run, by name. A
// loop's step can be told apart for one time round as name#2; otherwise its
// name covers every time round. A step the scenario does not name succeeds
// and writes nothing.
type Scenario map[string]Supposed

func (s Scenario) of(name string, iteration int) Supposed {
	if iteration > 0 {
		if supposed, ok := s[name+"#"+strconv.Itoa(iteration)]; ok {
			return supposed
		}
	}
	supposed := s[name]
	if supposed.Outcome == "" {
		supposed.Outcome = flow.OutcomeSuccess
	}
	return supposed
}

// What a step does in a dry run.
const (
	DryRuns       = "runs"
	DrySkipped    = "skipped"
	DryFails      = "fails"
	DryContinues  = "continues"
	DryStops      = "stops"
	DryNotReached = "not_reached"
)

// DryStep is one step in a dry run. A loop's steps appear once for each time
// round, with Iteration set.
type DryStep struct {
	Name      string `json:"name"`
	Group     string `json:"group,omitempty"`
	Iteration int    `json:"iteration,omitempty"`
	// Kind is step, gate, trigger, group or loop.
	Kind   string `json:"kind"`
	Result string `json:"result"`
	Detail string `json:"detail,omitempty"`
}

// DryRunResult is how a run would go: each step, and how the run ends.
type DryRunResult struct {
	Steps []DryStep `json:"steps"`
	// End is succeeded, failed, stopped or paused, at FailedStep for a
	// failure and at the gate for a pause.
	End    string `json:"end"`
	At     string `json:"at,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// DryRun walks steps as RunSteps would, without running anything: each step
// does what scenario supposes, and conditions, groups and loops decide the
// rest, with the same rules. Gates are approved unless the scenario says
// otherwise, and nothing about time, budgets or hidden paths is checked.
func DryRun(steps []Step, inputs map[string]string, scenario Scenario) (DryRunResult, error) {
	state := flow.State{Steps: map[string]flow.StepState{}, Inputs: maps.Clone(inputs)}
	result := DryRunResult{Steps: []DryStep{}, End: "succeeded"}
	record := func(name, outcome string, outputs map[string]string) {
		state.Steps[name] = flow.StepState{Outcome: outcome, Outputs: outputs}
	}
	holds := func(source string) (bool, error) {
		if source == "" {
			return true, nil
		}
		condition, err := flow.Parse(source)
		if err != nil {
			return false, fmt.Errorf("condition %q: %w", source, err)
		}
		return condition.Eval(state), nil
	}
	add := func(step DryStep) { result.Steps = append(result.Steps, step) }
	// rest marks the steps after index as not reached.
	rest := func(index int, why string) {
		for _, step := range steps[index+1:] {
			add(DryStep{Name: step.Name, Kind: dryKind(step), Result: DryNotReached, Detail: why})
		}
	}
	for index, step := range steps {
		kind := dryKind(step)
		allowed, err := holds(step.If)
		if err != nil {
			return DryRunResult{}, fmt.Errorf("step %s: %w", step.Name, err)
		}
		if !allowed {
			add(DryStep{Name: step.Name, Kind: kind, Result: DrySkipped, Detail: step.If + " is false."})
			record(step.Name, flow.OutcomeSkipped, nil)
			for _, inner := range step.Body() {
				add(DryStep{Name: inner.Name, Group: step.Name, Kind: "step", Result: DrySkipped, Detail: "Its " + kind + " was skipped."})
				record(inner.Name, flow.OutcomeSkipped, nil)
			}
			continue
		}
		var done dryDone
		switch {
		case step.Gate != nil:
			supposed := scenario.of(step.Name, 0)
			if supposed.Outcome == flow.OutcomeFailure {
				add(DryStep{Name: step.Name, Kind: kind, Result: DryFails, Detail: "Denied."})
				result.End, result.At, result.Detail = "failed", step.Name, "The gate is denied."
				rest(index, "The gate was denied.")
				return result, nil
			}
			add(DryStep{Name: step.Name, Kind: kind, Result: DryRuns, Detail: "Waits for approval, then goes on."})
			record(step.Name, flow.OutcomeSuccess, nil)
			continue
		case step.Trigger != nil:
			add(DryStep{Name: step.Name, Kind: kind, Result: DryRuns, Detail: "Starts " + step.Trigger.Preset + " once the job succeeds."})
			record(step.Name, flow.OutcomeSuccess, nil)
			continue
		case len(step.Parallel) > 0:
			done, err = dryGroup(step, scenario, holds, record, add)
		case step.Loop != nil:
			done, err = dryLoop(step, scenario, holds, record, add)
		default:
			done = dryCommand(step, step.Name, 0, "", scenario, record, add)
		}
		if err != nil {
			return DryRunResult{}, fmt.Errorf("step %s: %w", step.Name, err)
		}
		switch {
		case done.failed:
			result.End, result.At, result.Detail = "failed", step.Name, done.detail
			rest(index, "The run failed at "+step.Name+".")
			return result, nil
		case done.stop != "":
			result.End, result.At, result.Detail = "stopped", done.stop, "Stopped early by "+done.stop+"."
			rest(index, "The run stopped early.")
			return result, nil
		}
	}
	return result, nil
}

func dryKind(step Step) string {
	switch {
	case step.Gate != nil:
		return "gate"
	case step.Trigger != nil:
		return "trigger"
	case len(step.Parallel) > 0:
		return "group"
	case step.Loop != nil:
		return "loop"
	}
	return "step"
}

// dryDone is how a step, group or loop ended in a dry run.
type dryDone struct {
	failed bool
	// stop names the step that stopped the run.
	stop   string
	detail string
}

// dryCommand supposes one agent or run step, and records it.
func dryCommand(step Step, name string, iteration int, group string, scenario Scenario, record func(string, string, map[string]string), add func(DryStep)) dryDone {
	supposed := scenario.of(name, iteration)
	entry := DryStep{Name: name, Group: group, Iteration: iteration, Kind: "step", Result: DryRuns}
	if supposed.Outcome == flow.OutcomeFailure {
		record(name, flow.OutcomeFailure, supposed.Outputs)
		if step.ContinueOnError {
			entry.Result, entry.Detail = DryContinues, "Fails; continue_on_error lets the run go on."
			add(entry)
			return dryDone{}
		}
		entry.Result, entry.Detail = DryFails, "Fails."
		add(entry)
		return dryDone{failed: true, detail: name + " fails."}
	}
	record(name, flow.OutcomeSuccess, supposed.Outputs)
	if supposed.Stop {
		entry.Result, entry.Detail = DryStops, "Succeeds and stops the run."
		add(entry)
		return dryDone{stop: name}
	}
	add(entry)
	return dryDone{}
}

// dryGroup supposes a group's branches, as runGroup ends them: a branch that
// fails stops the others, one that continues marks the group continued, and
// a group whose branches were all skipped is skipped.
func dryGroup(group Step, scenario Scenario, holds func(string) (bool, error), record func(string, string, map[string]string), add func(DryStep)) (dryDone, error) {
	entry := DryStep{Name: group.Name, Kind: "group", Result: DryRuns}
	// Branches start together, so each reads the state from before the group.
	allowed := make([]bool, len(group.Parallel))
	for index, branch := range group.Parallel {
		ok, err := holds(branch.If)
		if err != nil {
			return dryDone{}, fmt.Errorf("branch %s: %w", branch.Name, err)
		}
		allowed[index] = ok
	}
	var branches []DryStep
	collect := func(step DryStep) { branches = append(branches, step) }
	done := dryDone{}
	failed, continued, ran := "", false, false
	for index, branch := range group.Parallel {
		if !allowed[index] {
			collect(DryStep{Name: branch.Name, Group: group.Name, Kind: "step", Result: DrySkipped, Detail: branch.If + " is false."})
			record(branch.Name, flow.OutcomeSkipped, nil)
			continue
		}
		ran = true
		branchDone := dryCommand(branch, branch.Name, 0, group.Name, scenario, record, collect)
		switch {
		case branchDone.failed && failed == "":
			failed, done.detail = branch.Name, branchDone.detail
		case branches[len(branches)-1].Result == DryContinues:
			continued = true
		case branchDone.stop != "" && done.stop == "":
			done.stop = branchDone.stop
		}
	}
	outcome := flow.OutcomeSuccess
	switch {
	case failed != "":
		outcome, done.failed, done.stop = flow.OutcomeFailure, true, ""
		entry.Result, entry.Detail = DryFails, done.detail+" The other branches are stopped."
		for index := range branches {
			if branches[index].Name != failed && branches[index].Result == DryRuns {
				branches[index].Result, branches[index].Detail = DryNotReached, "Stopped because "+failed+" failed."
			}
		}
	case continued:
		outcome = flow.OutcomeFailure
		entry.Result, entry.Detail = DryContinues, "A branch fails, and continue_on_error lets the run go on."
	case !ran:
		outcome = flow.OutcomeSkipped
		entry.Result, entry.Detail = DrySkipped, "Every branch is skipped."
	case done.stop != "":
		entry.Result, entry.Detail = DryStops, done.stop+" stops the run once the group ends."
	}
	record(group.Name, outcome, nil)
	add(entry)
	for _, branch := range branches {
		add(branch)
	}
	return done, nil
}

func dryLoop(loop Step, scenario Scenario, holds func(string) (bool, error), record func(string, string, map[string]string), add func(DryStep)) (dryDone, error) {
	var inner []DryStep
	collect := func(step DryStep) { inner = append(inner, step) }
	entry := DryStep{Name: loop.Name, Kind: "loop", Result: DryRuns}
	finish := func(done dryDone, outcome string, iteration int) (dryDone, error) {
		record(loop.Name, outcome, map[string]string{"iteration": strconv.Itoa(iteration)})
		add(entry)
		for _, step := range inner {
			add(step)
		}
		return done, nil
	}
	iteration := 0
	for iteration < loop.Loop.Max {
		iteration++
		record(loop.Name, "", map[string]string{"iteration": strconv.Itoa(iteration)})
		for _, step := range loop.Loop.Steps {
			allowed, err := holds(step.If)
			if err != nil {
				return dryDone{}, fmt.Errorf("%s: %w", step.Name, err)
			}
			if !allowed {
				collect(DryStep{Name: step.Name, Group: loop.Name, Iteration: iteration, Kind: "step", Result: DrySkipped, Detail: step.If + " is false."})
				record(step.Name, flow.OutcomeSkipped, nil)
				continue
			}
			if step.Gate != nil {
				gate := DryStep{Name: step.Name, Group: loop.Name, Iteration: iteration, Kind: "gate", Result: DryRuns, Detail: "Waits for approval, then goes on."}
				if scenario.of(step.Name, iteration).Outcome == flow.OutcomeFailure {
					gate.Result, gate.Detail = DryFails, "Denied."
					collect(gate)
					entry.Result, entry.Detail = DryFails, fmt.Sprintf("%s is denied the %s time round.", step.Name, ordinal(iteration))
					return finish(dryDone{failed: true, detail: entry.Detail}, flow.OutcomeFailure, iteration)
				}
				collect(gate)
				record(step.Name, flow.OutcomeSuccess, nil)
				continue
			}
			done := dryCommand(step, step.Name, iteration, loop.Name, scenario, record, collect)
			if done.failed {
				entry.Result, entry.Detail = DryFails, fmt.Sprintf("%s fails the %s time round.", step.Name, ordinal(iteration))
				done.detail = entry.Detail
				return finish(done, flow.OutcomeFailure, iteration)
			}
			if done.stop != "" {
				entry.Result, entry.Detail = DryStops, fmt.Sprintf("Stopped by %s the %s time round.", step.Name, ordinal(iteration))
				return finish(done, flow.OutcomeSuccess, iteration)
			}
		}
		ended, err := holds(loop.Loop.Until)
		if err != nil {
			return dryDone{}, fmt.Errorf("until: %w", err)
		}
		if ended {
			entry.Detail = fmt.Sprintf("Done after %d %s: %s holds.", iteration, plural(iteration, "time", "times"), loop.Loop.Until)
			return finish(dryDone{}, flow.OutcomeSuccess, iteration)
		}
	}
	message := fmt.Sprintf("Runs %d %s, and %s never holds.", iteration, plural(iteration, "time", "times"), loop.Loop.Until)
	if loop.ContinueOnError {
		entry.Result, entry.Detail = DryContinues, message+" continue_on_error lets the run go on."
		return finish(dryDone{}, flow.OutcomeFailure, iteration)
	}
	entry.Result, entry.Detail = DryFails, message
	return finish(dryDone{failed: true, detail: message}, flow.OutcomeFailure, iteration)
}
