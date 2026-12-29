package protocol

import "testing"

func TestHoldReasonIsWhatTheStepsLastSaid(t *testing.T) {
	stage := func(name, state, reason string) StageResult {
		result := StageResult{Name: name, State: state}
		if reason != "" {
			result.Outputs = map[string]string{HoldReasonOutput: reason}
		}
		return result
	}
	for name, test := range map[string]struct {
		stages []StageResult
		want   string
	}{
		"none":           {[]StageResult{stage("check", "succeeded", "")}, ""},
		"failed step":    {[]StageResult{stage("check", "failed", " Checks failed "), stage("merge", "succeeded", "")}, "Checks failed"},
		"passed later":   {[]StageResult{stage("check", "failed", "Checks failed"), stage("check", "succeeded", "")}, ""},
		"another holds":  {[]StageResult{stage("review", "succeeded", "Not reviewed"), stage("check", "failed", "Checks failed"), stage("check", "succeeded", "")}, "Not reviewed"},
		"skipped later":  {[]StageResult{stage("check", "failed", "Checks failed"), stage("check", StageSkipped, "")}, "Checks failed"},
		"the last holds": {[]StageResult{stage("review", "succeeded", "Not reviewed"), stage("check", "failed", "Checks failed")}, "Checks failed"},
	} {
		if got := HoldReason(test.stages); got != test.want {
			t.Errorf("%s: HoldReason = %q, want %q", name, got, test.want)
		}
	}
}
