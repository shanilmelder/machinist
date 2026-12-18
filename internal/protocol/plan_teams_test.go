package protocol

import (
	"strings"
	"testing"
)

func TestFiledIssueTeamsRoundTripOverParts(t *testing.T) {
	teams := map[int]string{}
	for number := 1; number <= 60; number++ {
		teams[number] = "team with a long label " + strings.Repeat("x", 20)
	}
	teams[61] = " "
	outputs := FiledIssueTeamsOutputs(teams)
	if len(outputs) < 2 {
		t.Fatalf("outputs = %d parts, want the list spread over several", len(outputs))
	}
	for name, value := range outputs {
		if len(value) > filedIssuesPartBytes {
			t.Fatalf("%s is %d bytes", name, len(value))
		}
	}
	back := ParseFiledIssueTeams(outputs)
	if len(back) != 60 || back[60] != teams[60] {
		t.Fatalf("back = %d teams, 60 = %q", len(back), back[60])
	}
	if got := ParseFiledIssueTeams(map[string]string{FiledIssueTeamsOutput: "1=a;x=b;3=;4"}); len(got) != 1 || got[1] != "a" {
		t.Fatalf("a bad list = %v, want only what reads", got)
	}
}

func TestPlanTeamsKeepEachLabelOnce(t *testing.T) {
	if got := ParsePlanTeams(" team:a, Team:A ,team:b,,"); len(got) != 2 || got[0] != "team:a" || got[1] != "team:b" {
		t.Fatalf("got %q", got)
	}
	if FormatPlanTeams([]string{"a", "b"}) != "a,b" {
		t.Fatal("format")
	}
}
