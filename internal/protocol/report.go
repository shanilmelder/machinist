package protocol

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	OutcomePRReady  = "pr_ready"
	OutcomeNoChange = "no_change"
	OutcomeFailed   = "failed"
	// OutcomeNeedsInput is a run a step stopped to ask a person something,
	// through MACHINIST_ASK. The summary is the question; the job waits for
	// a reply, which runs it again.
	OutcomeNeedsInput = "needs_input"
	// OutcomeMerged is never reported by a runner. The control plane records
	// it on a run whose pull request had merged by the time the run ended.
	OutcomeMerged = "merged"
)

// Report is the one result of every run. A run asks a person something only
// by ending with OutcomeNeedsInput.
type Report struct {
	Outcome    string `json:"outcome"`
	Summary    string `json:"summary"`
	FailedStep string `json:"failed_step,omitempty"`
	// WaitsOn, on a needs_input report, are the issues or work items the
	// question waits on, by number, from MACHINIST_WAIT_ON. Once all of them
	// are done, Machinist answers the question itself and runs the job again.
	WaitsOn []int `json:"waits_on,omitempty"`
}

// MaxWaitsOn bounds the issues one question may wait on.
const MaxWaitsOn = 20

func (r Report) Validate() error {
	switch r.Outcome {
	case OutcomePRReady, OutcomeNoChange, OutcomeNeedsInput, OutcomeFailed:
	default:
		return fmt.Errorf("report outcome %q is not one of pr_ready, no_change, needs_input or failed", r.Outcome)
	}
	if strings.TrimSpace(r.Summary) == "" {
		return errors.New("report summary is empty")
	}
	if len(r.WaitsOn) > 0 && r.Outcome != OutcomeNeedsInput {
		return fmt.Errorf("a %s report waits on nothing; only a question can", r.Outcome)
	}
	if len(r.WaitsOn) > MaxWaitsOn {
		return fmt.Errorf("report waits on %d issues; at most %d", len(r.WaitsOn), MaxWaitsOn)
	}
	for _, number := range r.WaitsOn {
		if number <= 0 {
			return fmt.Errorf("report waits on %d, which is not an issue number", number)
		}
	}
	return nil
}

// ParseWaitsOn reads the issues or work items a question waits on, as a step
// wrote them to MACHINIST_WAIT_ON: numbers separated by commas, spaces or
// lines, each optionally after a "#" (as in "#16674" or "AB#16674"). Anything
// else is left out, so a stray word does not lose the question; each number
// counts once, and at most MaxWaitsOn are kept.
func ParseWaitsOn(text string) []int {
	var numbers []int
	for _, field := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		if at := strings.LastIndexByte(field, '#'); at >= 0 {
			field = field[at+1:]
		}
		number, err := strconv.Atoi(field)
		if err != nil || number <= 0 || strconv.Itoa(number) != field {
			continue
		}
		if !slices.Contains(numbers, number) {
			numbers = append(numbers, number)
		}
		if len(numbers) == MaxWaitsOn {
			break
		}
	}
	return numbers
}
