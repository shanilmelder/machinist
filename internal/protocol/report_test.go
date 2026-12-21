package protocol

import (
	"slices"
	"strings"
	"testing"
)

func TestReportValidateAcceptsEachOutcome(t *testing.T) {
	for _, report := range []Report{
		{Outcome: OutcomePRReady, Summary: "Opened"},
		{Outcome: OutcomeNoChange, Summary: "Nothing to do"},
		{Outcome: OutcomeNeedsInput, Summary: "Which API?"},
		{Outcome: OutcomeNeedsInput, Summary: "Waits on the skeleton.", WaitsOn: []int{16674, 16679}},
		{Outcome: OutcomeFailed, Summary: "Tests cannot run"},
	} {
		if err := report.Validate(); err != nil {
			t.Fatalf("%+v: %v", report, err)
		}
	}
}

func TestReportValidateRejectsInvalidReports(t *testing.T) {
	for _, test := range []struct {
		report Report
		want   string
	}{
		{Report{Outcome: "complete", Summary: "old"}, "not one of"},
		{Report{Outcome: OutcomePRReady, Summary: "  "}, "summary is empty"},
		{Report{Outcome: OutcomeNeedsInput, Summary: " "}, "summary is empty"},
		{Report{Outcome: OutcomeMerged, Summary: "Merged"}, "not one of"},
		{Report{Outcome: OutcomeNoChange, Summary: "Done", WaitsOn: []int{1}}, "only a question can"},
		{Report{Outcome: OutcomeNeedsInput, Summary: "Wait", WaitsOn: []int{0}}, "not an issue number"},
	} {
		if err := test.report.Validate(); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%+v: error = %v, want %q", test.report, err, test.want)
		}
	}
}

func TestParseWaitsOnReadsNumbersAndLeavesOutTheRest(t *testing.T) {
	got := ParseWaitsOn("#16674, AB#16679\n16687 16674 the skeleton 0 -3 007\r\n")
	if want := []int{16674, 16679, 16687}; !slices.Equal(got, want) {
		t.Fatalf("ParseWaitsOn = %v, want %v", got, want)
	}
	if got := ParseWaitsOn(""); got != nil {
		t.Fatalf("ParseWaitsOn(\"\") = %v", got)
	}
	many := strings.Repeat("1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22", 1)
	if got := ParseWaitsOn(many); len(got) != MaxWaitsOn {
		t.Fatalf("ParseWaitsOn kept %d numbers", len(got))
	}
}
