package ship

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/forge"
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
