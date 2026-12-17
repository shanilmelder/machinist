package ship

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/protocol"
)

func TestATeamsJobFilesIssuesWithTheTeamsLabel(t *testing.T) {
	github := newFakeIssues()
	control := writeControl(t, "## 1. Add the users table\nBlocked by: none\nA table.\n", "")
	if err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", TeamLabel: "team:video", GH: github.gh}); err != nil {
		t.Fatal(err)
	}
	var create string
	for _, call := range github.calls {
		if strings.Contains(call, "--method POST repos/acme/app/issues ") {
			create = call
		}
	}
	if !strings.Contains(create, "labels[]=team:video") {
		t.Fatalf("create = %q, want the team's label", create)
	}
}

func TestATeamsJobFilesWorkItemsWithTheTeamsTag(t *testing.T) {
	fake, client := newFakeAzureBoards(t)
	var log bytes.Buffer
	err := FileWorkItems(t.Context(), FileWorkItemsOptions{
		Control:   planControl(t),
		Repo:      forge.Repo{Provider: forge.AzureDevOps, Owner: "contoso", Project: "Platform", Name: "api"},
		Client:    client,
		Output:    filepath.Join(t.TempDir(), "output"),
		Template:  &IssueTemplate{Path: "prompts/feature.md", Labels: []string{"enhancement"}},
		TeamLabel: "team:video",
		Log:       &log,
	})
	if err != nil {
		t.Fatalf("file: %v\n%s", err, log.String())
	}
	if tags := field(fake.created[101], "/fields/System.Tags"); tags != "enhancement; team:video" {
		t.Fatalf("tags = %q, want the template's and the team's", tags)
	}
}

func TestWithTeamLabel(t *testing.T) {
	if withTeamLabel(nil, "") != nil {
		t.Fatal("no team, no template: want none")
	}
	if got := withTeamLabel(nil, "team:video"); got == nil || len(got.Labels) != 1 || got.Labels[0] != "team:video" {
		t.Fatalf("got %+v", got)
	}
	template := &IssueTemplate{Labels: []string{"Team:Video"}}
	if got := withTeamLabel(template, "team:video"); got != template {
		t.Fatalf("a label already there is added again: %+v", got)
	}
	template = &IssueTemplate{Labels: []string{"bug"}}
	if got := withTeamLabel(template, "team:video"); len(got.Labels) != 2 || len(template.Labels) != 1 {
		t.Fatalf("got %+v; template %+v must not change", got, template)
	}
}

const teamsPlan = "# Plan\n\n## 1. Add the users table\nBlocked by: none\n\nMake the table.\n\n" +
	"## 2. Add the video room\nBlocked by: 1\nTeam: TEAM:VIDEO\n\nA room.\n\n" +
	"## 3. Add login\nBlocked by: 1, 2\n\nA page.\nTeam: in the text is the task's.\n"

func TestAPlanTasksTeamLineIsReadUnderItsBlockers(t *testing.T) {
	tasks, err := ParsePlan(teamsPlan)
	if err != nil {
		t.Fatal(err)
	}
	if tasks[0].Team != "" || tasks[1].Team != "TEAM:VIDEO" || tasks[1].Body != "A room." {
		t.Fatalf("tasks = %+v", tasks)
	}
	// Only the line under "Blocked by:" names a team; later text is the task's.
	if tasks[2].Team != "" || !strings.Contains(tasks[2].Body, "Team: in the text") {
		t.Fatalf("task 3 = %+v", tasks[2])
	}
	if _, err := ParsePlan("## 1. A\nBlocked by: none\nTeam:\nText.\n"); err == nil || !strings.Contains(err.Error(), "naming one team") {
		t.Fatalf("an empty Team line: err = %v", err)
	}
}

func TestPlanTeamsResolveEachTasksTeam(t *testing.T) {
	teams := PlanTeams{Labels: []string{"team:web", "team:video"}, Default: "team:web"}
	tasks := []Task{{Number: 1}, {Number: 2, Team: "Team:Video"}}
	if err := teams.resolve(tasks); err != nil {
		t.Fatal(err)
	}
	if tasks[0].Team != "team:web" || tasks[1].Team != "team:video" {
		t.Fatalf("tasks = %+v, want the plan's team, then the team as it spells its label", tasks)
	}
	unknown := []Task{{Number: 1, Team: "team:nobody"}}
	if err := teams.resolve(unknown); err == nil || !strings.Contains(err.Error(), `task 1 is for "team:nobody"`) {
		t.Fatalf("an unknown team: err = %v", err)
	}
	// Teams off: a "Team:" line is not read, and a control plane from before
	// teams had tasks still labels every task with the job's team.
	off := []Task{{Number: 1, Team: "team:video"}}
	if err := (PlanTeams{Default: "team:web"}).resolve(off); err != nil || off[0].Team != "team:web" {
		t.Fatalf("teams off: %+v, %v", off, err)
	}
}

func TestPlanSummaryListsEachTeamAndWhoApproves(t *testing.T) {
	control := writeControl(t, teamsPlan, "")
	output := filepath.Join(t.TempDir(), "output")
	teams := PlanTeams{Labels: []string{"team:web", "team:video"}, Default: "team:web"}
	if err := SummarizePlan(control, false, teams, output, io.Discard); err != nil {
		t.Fatal(err)
	}
	summary, err := os.ReadFile(filepath.Join(control, PlanSummaryFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(summary), "Teams: team:web (tasks 1, 3); team:video (task 2). A person of each of these teams approves, or an admin.") {
		t.Fatalf("summary = %q", summary)
	}
	outputs, err := os.ReadFile(output)
	if err != nil || string(outputs) != "plan_teams=team:web,team:video\n" {
		t.Fatalf("outputs = %q, %v", outputs, err)
	}

	bad := writeControl(t, "## 1. A\nBlocked by: none\nTeam: team:nobody\n\nText.\n", "")
	if err := SummarizePlan(bad, false, teams, "", io.Discard); err == nil || !strings.Contains(err.Error(), "no team's label") {
		t.Fatalf("a task for no team: err = %v, want it to fail before the gate", err)
	}
}

func TestAPlansIssuesAreFiledForTheirTasksTeams(t *testing.T) {
	github := newFakeIssues()
	control := writeControl(t, teamsPlan, "")
	output := filepath.Join(t.TempDir(), "output")
	err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", Output: output, TeamLabel: "team:web", TeamLabels: []string{"team:web", "team:video"}, GH: github.gh})
	if err != nil {
		t.Fatal(err)
	}
	var creates []string
	for _, call := range github.calls {
		if strings.Contains(call, "--method POST repos/acme/app/issues ") {
			creates = append(creates, call)
		}
	}
	if len(creates) != 3 || !strings.Contains(creates[0], "labels[]=team:web") || !strings.Contains(creates[1], "labels[]=team:video") || strings.Contains(creates[1], "labels[]=team:web") {
		t.Fatalf("creates = %q", creates)
	}
	outputs, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	teams := protocol.ParseFiledIssueTeams(readOutputs(t, string(outputs)))
	if len(teams) != 3 || teams[101] != "team:video" || teams[100] != "team:web" {
		t.Fatalf("filed_issue_teams = %v from %q", teams, outputs)
	}
}

func TestAPlansWorkItemsAreTaggedForTheirTasksTeams(t *testing.T) {
	fake, client := newFakeAzureBoards(t)
	control := planControl(t)
	if err := os.WriteFile(filepath.Join(control, PlanFile), []byte(teamsPlan), 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	err := FileWorkItems(t.Context(), FileWorkItemsOptions{
		Control:    control,
		Repo:       forge.Repo{Provider: forge.AzureDevOps, Owner: "contoso", Project: "Platform", Name: "api"},
		Client:     client,
		Output:     filepath.Join(t.TempDir(), "output"),
		TeamLabel:  "team:web",
		TeamLabels: []string{"team:web", "team:video"},
		Log:        &log,
	})
	if err != nil {
		t.Fatalf("file: %v\n%s", err, log.String())
	}
	if tags := field(fake.created[101], "/fields/System.Tags"); tags != "team:video" {
		t.Fatalf("tags = %q, want only the task's team's", tags)
	}
}

// readOutputs reads a step's output file.
func readOutputs(t *testing.T, text string) map[string]string {
	t.Helper()
	outputs := map[string]string{}
	for line := range strings.Lines(text) {
		name, value, found := strings.Cut(strings.TrimRight(line, "\n"), "=")
		if !found {
			t.Fatalf("output line %q", line)
		}
		outputs[name] = value
	}
	return outputs
}

const taggedPlan = "## 1. Add the outbox\nBlocked by: none\nTags: mod-shared, machinist, Mod-Shared\nTeam: team:web\n\nIn BuildingBlocks.\n\n" +
	"## 2. Add the room\nBlocked by: 1\nTeam: team:video\nTags: mod-interview, pipeline:fast\n\nA room.\n"

func TestATasksTagsLineGivesItsIssueItsOwnLabels(t *testing.T) {
	tasks, err := ParsePlan(taggedPlan)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(tasks[0].Tags, ",") != "mod-shared,machinist" || tasks[0].Team != "team:web" || tasks[0].Body != "In BuildingBlocks." {
		t.Fatalf("task 1 = %+v", tasks[0])
	}
	if strings.Join(tasks[1].Tags, ",") != "mod-interview,pipeline:fast" || tasks[1].Team != "team:video" {
		t.Fatalf("task 2 = %+v", tasks[1])
	}
	for plan, want := range map[string]string{
		"## 1. A\nBlocked by: none\nTags: ,\nText.\n":                      "names no tag",
		"## 1. A\nBlocked by: none\nTags: a;b\nText.\n":                    "semicolon",
		"## 1. A\nBlocked by: none\nTags: pipeline:a, pipeline:b\nText.\n": "at most one",
		"## 1. A\nBlocked by: none\nTags: a\nTags: b\nText.\n":             "one \"Tags:\" line",
		"## 1. A\nBlocked by: none\nTeam: x\nTeam: y\nText.\n":             "one \"Team:\" line",
	} {
		if _, err := ParsePlan(plan); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", plan, err, want)
		}
	}
	if err := (PlanTeams{Labels: []string{"team:web"}}).resolve([]Task{{Number: 1, Tags: []string{"Team:Web"}}}); err == nil || !strings.Contains(err.Error(), "Team:") {
		t.Fatalf("a team's label as a tag: err = %v", err)
	}
}

func TestATasksTagsAreFiledOnItsIssueOnlyWithoutTheTrigger(t *testing.T) {
	github := newFakeIssues()
	control := writeControl(t, taggedPlan, "")
	var log bytes.Buffer
	err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", Label: "machinist", TeamLabel: "team:web", TeamLabels: []string{"team:web", "team:video"}, GH: github.gh, Log: &log})
	if err != nil {
		t.Fatal(err)
	}
	var creates []string
	for _, call := range github.calls {
		if strings.Contains(call, "--method POST repos/acme/app/issues ") {
			creates = append(creates, call)
		}
	}
	if len(creates) != 2 || !strings.Contains(creates[0], "labels[]=mod-shared") || strings.Contains(creates[0], "labels[]=machinist") || strings.Contains(creates[0], "mod-interview") {
		t.Fatalf("task 1 = %q", creates[0])
	}
	if !strings.Contains(creates[1], "labels[]=mod-interview") || !strings.Contains(creates[1], "labels[]=pipeline:fast") || !strings.Contains(creates[1], "labels[]=team:video") || strings.Contains(creates[1], "mod-shared") {
		t.Fatalf("task 2 = %q", creates[1])
	}
	if !strings.Contains(log.String(), `Leaving task 1's tag "machinist" off`) {
		t.Fatalf("log = %s", log.String())
	}
}

func TestATasksTagsAreTaggedOnItsWorkItem(t *testing.T) {
	fake, client := newFakeAzureBoards(t)
	control := planControl(t)
	plan := "## 1. Add the users table\nBlocked by: none\n\nMake it.\n\n## 2. Add the outbox\nBlocked by: 1\nTags: mod-shared\n\nIn BuildingBlocks.\n"
	if err := os.WriteFile(filepath.Join(control, PlanFile), []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	err := FileWorkItems(t.Context(), FileWorkItemsOptions{
		Control:    control,
		Repo:       forge.Repo{Provider: forge.AzureDevOps, Owner: "contoso", Project: "Platform", Name: "api"},
		Client:     client,
		Output:     filepath.Join(t.TempDir(), "output"),
		Template:   &IssueTemplate{Path: "prompts/user-story.md", Labels: []string{"story"}},
		TeamLabel:  "team-pw",
		TeamLabels: []string{"team-pw", "team-ap"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if tags := field(fake.created[101], "/fields/System.Tags"); tags != "story; mod-shared; team-pw" {
		t.Fatalf("tags = %q", tags)
	}
}

func TestTheGateShowsATasksTags(t *testing.T) {
	control := writeControl(t, taggedPlan, "")
	teams := PlanTeams{Labels: []string{"team:web", "team:video"}, Default: "team:web"}
	if err := SummarizePlan(control, false, teams, "", io.Discard); err != nil {
		t.Fatal(err)
	}
	tasks, err := ParsePlan(taggedPlan)
	if err != nil {
		t.Fatal(err)
	}
	if line := taskIndexLine(tasks[1]); line != "2. Add the room (blocked by 1; team team:video; tags mod-interview, pipeline:fast)\n" {
		t.Fatalf("index line = %q", line)
	}
}
