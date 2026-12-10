package runner

import (
	"slices"
	"strings"
	"testing"
)

// A step's prompt reaches the agents it runs through its environment, and
// one step's never leaks into the next.
func TestAStepsPromptIsInItsEnvironmentAlone(t *testing.T) {
	base := []string{"PATH=/bin", "MACHINIST_STEP_PROMPT=from before", "MACHINIST_MODEL=old"}
	env := stepOverrideEnvironment(base, Step{Name: "plan", Prompt: "Plan it.", Model: "opus"})
	if !slices.Contains(env, "MACHINIST_STEP_PROMPT=Plan it.") || slices.Contains(env, "MACHINIST_STEP_PROMPT=from before") || !slices.Contains(env, "MACHINIST_MODEL=opus") {
		t.Fatalf("env = %q", env)
	}
	if env := stepOverrideEnvironment(base, Step{Name: "test"}); slices.ContainsFunc(env, func(entry string) bool { return strings.HasPrefix(entry, "MACHINIST_STEP_PROMPT=") }) {
		t.Fatalf("a step with no prompt has one: %q", env)
	}
}
