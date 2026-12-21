package protocol

import (
	"slices"
	"strings"
	"testing"
)

func TestFiledIssuesRoundTrip(t *testing.T) {
	issues := []FiledIssue{{Number: 12}, {Number: 13, BlockedBy: []int{12}}, {Number: 7, BlockedBy: []int{12, 13}}}
	value := FormatFiledIssues(issues)
	if value != "12 13<12 7<12,13" {
		t.Fatalf("value = %q", value)
	}
	got, err := ParseFiledIssues(value)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(got, issues, func(a, b FiledIssue) bool { return a.Number == b.Number && slices.Equal(a.BlockedBy, b.BlockedBy) }) {
		t.Fatalf("got = %+v", got)
	}
}

func TestABadFiledIssuesListIsRefused(t *testing.T) {
	for _, test := range []struct{ value, want string }{
		{"", "lists no issues"},
		{"1 x", `"x" is not an issue number`},
		{"1 02", `"02" is not an issue number`},
		{"1 -2", `"-2" is not an issue number`},
		{"1 1", "lists #1 twice"},
		{"1 2<2", "#2 waits on itself"},
		{"1 2<", `"" is not an issue number`},
		{strings.Repeat("9 ", MaxFiledIssues+1), "at most"},
	} {
		if _, err := ParseFiledIssues(test.value); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("ParseFiledIssues(%q) = %v, want %q", test.value, err, test.want)
		}
	}
}

// An issue may wait on one the list does not hold: an earlier batch's, or
// another plan's.
func TestAFiledIssueMayWaitOnAnIssueTheListDoesNotHold(t *testing.T) {
	got, err := ParseFiledIssues("12 13<12,7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !slices.Equal(got[1].BlockedBy, []int{12, 7}) {
		t.Fatalf("got = %+v", got)
	}
}

// A whole backlog's list is longer than one output's value, so it spreads
// over several outputs, each ending at an entry, and joins back whole.
func TestALongListSpreadsOverOutputs(t *testing.T) {
	var issues []FiledIssue
	for number := 10001; number < 10001+MaxFiledIssues; number++ {
		issue := FiledIssue{Number: number}
		if number > 10001 {
			issue.BlockedBy = []int{10001, number - 1}
		}
		issues = append(issues, issue)
	}
	outputs := FiledIssuesOutputs(issues)
	if len(outputs) < 2 || len(outputs) > maxFiledIssuesParts {
		t.Fatalf("%d outputs", len(outputs))
	}
	for name, value := range outputs {
		if len(value) > filedIssuesPartBytes {
			t.Errorf("%s is %d bytes", name, len(value))
		}
	}
	value, ok := JoinFiledIssues(outputs)
	if !ok || value != FormatFiledIssues(issues) {
		t.Fatalf("joined = %q, %v", value, ok)
	}
	if _, err := ParseFiledIssues(value); err != nil {
		t.Fatal(err)
	}
}

func TestAShortListIsOneOutput(t *testing.T) {
	outputs := FiledIssuesOutputs([]FiledIssue{{Number: 1}, {Number: 2, BlockedBy: []int{1}}})
	if len(outputs) != 1 || outputs[FiledIssuesOutput] != "1 2<1" {
		t.Fatalf("outputs = %v", outputs)
	}
	if _, ok := JoinFiledIssues(map[string]string{"other": "1"}); ok {
		t.Fatal("joined a list from a step that set none")
	}
}
