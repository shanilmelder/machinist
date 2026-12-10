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

func TestFiledIssuesMustNameOnlyIssuesTheyList(t *testing.T) {
	for _, test := range []struct{ value, want string }{
		{"", "lists no issues"},
		{"1 x", `"x" is not an issue number`},
		{"1 02", `"02" is not an issue number`},
		{"1 -2", `"-2" is not an issue number`},
		{"1 1", "lists #1 twice"},
		{"1 2<2", "#2 waits on itself"},
		{"1 2<3", "#2 waits on #3, which it does not list"},
		{"1 2<", `"" is not an issue number`},
		{strings.Repeat("9 ", MaxFiledIssues+1), "at most"},
	} {
		if _, err := ParseFiledIssues(test.value); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("ParseFiledIssues(%q) = %v, want %q", test.value, err, test.want)
		}
	}
}
