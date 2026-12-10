package flow

import (
	"slices"
	"strings"
	"testing"
)

func TestEval(t *testing.T) {
	state := State{
		Steps: map[string]StepState{
			"plan":            {Outcome: OutcomeSuccess, Outputs: map[string]string{"mode": "small", "empty": "", "no": "false"}},
			"check-implement": {Outcome: OutcomeFailure},
			"spec":            {Outcome: OutcomeSkipped},
		},
		Inputs: map[string]string{"environment": "staging", "quote": "it's"},
	}
	cases := []struct {
		condition string
		want      bool
	}{
		{"steps.plan.outputs.mode == 'small'", true},
		{"steps.plan.outputs.mode != 'small'", false},
		{"steps.plan.outputs.mode == 'Small'", false},
		{"steps.plan.outputs.mode", true},
		{"steps.plan.outputs.empty", false},
		{"steps.plan.outputs.no", false},
		{"steps.plan.outputs.missing", false},
		{"steps.plan.outputs.missing == ''", true},
		{"steps.later.outcome == ''", true},
		{"steps.check-implement.outcome == 'failure'", true},
		{"steps.spec.outcome == 'skipped'", true},
		{"inputs.environment == 'staging' && steps.plan.outputs.mode == 'full'", false},
		{"inputs.environment == 'staging' || steps.plan.outputs.mode == 'full'", true},
		{"!(steps.plan.outputs.mode == 'full')", true},
		{"!steps.plan.outputs.mode", false},
		{"!!steps.plan.outputs.mode", true},
		{"true", true},
		{"false", false},
		{"'false'", false},
		{"'x'", true},
		{"inputs.quote == 'it''s'", true},
		{"false || true && false", false},
		{"(false || true) && true", true},
		{"true == 'true'", true},
	}
	for _, tc := range cases {
		condition, err := Parse(tc.condition)
		if err != nil {
			t.Fatalf("Parse(%q): %v", tc.condition, err)
		}
		if got := condition.Eval(state); got != tc.want {
			t.Errorf("Eval(%q) = %t, want %t", tc.condition, got, tc.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"":                               "empty",
		"   ":                            "empty",
		"steps.plan.outputs.mode = 'x'":  "use ==",
		`steps.plan.outputs.mode == "x"`: "single quotes",
		"steps.plan.outputs.mode == 'x":  "no closing quote",
		"steps.plan.mode":                "unknown value",
		"steps.plan.outputs.Mode":        "unknown value",
		"inputs":                         "unknown value",
		"env.HOME":                       "unknown value",
		"'a' == 'b' == 'c'":              "chained",
		"(true":                          "expected )",
		"true)":                          "unexpected",
		"true &&":                        "expected a value",
		"&& true":                        "expected a value",
		"steps.plan.outcome 'x'":         "unexpected",
		"steps.plan.outcome == 'x' ; ls": "unexpected",
		strings.Repeat("a", 1025):        "longer than",
		"true \x00":                      "NUL",
	}
	for source, want := range cases {
		_, err := Parse(source)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) error = %v, want it to contain %q", source, err, want)
		}
	}
}

func TestReferences(t *testing.T) {
	condition, err := Parse("steps.a.outputs.x == inputs.env || !steps.b-c.outcome")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ref := range condition.References() {
		got = append(got, ref.String())
	}
	want := []string{"steps.a.outputs.x", "inputs.env", "steps.b-c.outcome"}
	if !slices.Equal(got, want) {
		t.Fatalf("References() = %v, want %v", got, want)
	}
}

func TestParseOutputs(t *testing.T) {
	outputs, err := ParseOutputs("mode=small\n\nsummary=a = b\r\nmode=full\n")
	if err != nil {
		t.Fatal(err)
	}
	if outputs["mode"] != "full" || outputs["summary"] != "a = b" || len(outputs) != 2 {
		t.Fatalf("ParseOutputs = %v", outputs)
	}
	if outputs, err := ParseOutputs("\n  \n"); err != nil || outputs != nil {
		t.Fatalf("ParseOutputs(blank) = %v, %v", outputs, err)
	}
	var many strings.Builder
	for i := range MaxOutputs + 1 {
		many.WriteString("o" + strings.Repeat("x", i) + "=1\n")
	}
	for body, want := range map[string]string{
		"novalue":                           "write name=value",
		"Mode=x":                            "invalid name",
		"mode=" + strings.Repeat("x", 1025): "longer than",
		many.String():                       "at most",
		strings.Repeat("x", MaxOutputFileBytes+1): "larger than",
		"mode=\xff": "UTF-8",
	} {
		if _, err := ParseOutputs(body); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseOutputs(%.20q) error = %v, want %q", body, err, want)
		}
	}
}

func TestRenameStepsRewritesOnlyStepNames(t *testing.T) {
	rename := func(step string) string {
		if step == "review" || step == "fix" {
			return "polish-" + step
		}
		return ""
	}
	got, err := RenameSteps("steps.review.outputs.verdict == 'steps.review.outcome' && (steps.fix.outcome != 'failure' || steps.checkout.outcome == 'success') && inputs.review == 'x'", rename)
	if err != nil {
		t.Fatal(err)
	}
	want := "steps.polish-review.outputs.verdict == 'steps.review.outcome' && (steps.polish-fix.outcome != 'failure' || steps.checkout.outcome == 'success') && inputs.review == 'x'"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if _, err := RenameSteps("steps.review.outcome = 'x'", rename); err == nil {
		t.Fatal("a condition that does not parse renamed without an error")
	}
}
