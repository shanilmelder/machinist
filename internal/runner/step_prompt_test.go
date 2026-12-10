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

// A step's rules reach its agents as MACHINIST_RULES: a list, an empty one for
// none, or nothing at all when the pipeline names none.
func TestAStepsRulesAreInItsEnvironmentAlone(t *testing.T) {
	base := []string{"PATH=/bin", "MACHINIST_RULES=from-before"}
	rules, none := []string{"security", "rules"}, []string{}
	if env := stepOverrideEnvironment(base, Step{Name: "plan", Rules: &rules}); !slices.Contains(env, "MACHINIST_RULES=security,rules") || slices.Contains(env, "MACHINIST_RULES=from-before") {
		t.Fatalf("env = %q", env)
	}
	if env := stepOverrideEnvironment(base, Step{Name: "plan", Rules: &none}); !slices.Contains(env, "MACHINIST_RULES=") {
		t.Fatalf("env = %q", env)
	}
	if env := stepOverrideEnvironment(base, Step{Name: "test"}); slices.ContainsFunc(env, func(entry string) bool { return strings.HasPrefix(entry, "MACHINIST_RULES=") }) {
		t.Fatalf("a step with no rules has some: %q", env)
	}
	if features := (Step{Name: "plan", Rules: &none}).RequiredFeatures(); !slices.Contains(features, "rules") {
		t.Fatalf("features = %v", features)
	}
}
