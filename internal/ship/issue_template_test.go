package ship

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const featureTemplate = `---
name: Feature
about: Ask for something new
title: "[Feature]: "
labels: enhancement, triage
assignees:
  - octocat
---

## Summary

## Acceptance criteria

` + "```" + `
## Not a section
` + "```" + `
`

const bugForm = `name: Bug report
description: Something is broken
title: "[Bug]: "
labels: ["bug"]
body:
  - type: markdown
    attributes:
      value: Thanks for the report.
  - type: textarea
    id: what
    attributes:
      label: What happened?
      description: Tell us what you saw.
    validations:
      required: true
  - type: dropdown
    id: area
    attributes:
      label: Area
      options: [API, Web app]
  - type: checkboxes
    id: terms
    attributes:
      label: Checks
      options:
        - label: I searched the open issues
`

// writeRepo writes files into a checked-out repository.
func writeRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	repo := t.TempDir()
	for name, body := range files {
		target := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func TestAMarkdownIssueTemplateIsFoundByName(t *testing.T) {
	repo := writeRepo(t, map[string]string{".github/ISSUE_TEMPLATE/feature.md": strings.ReplaceAll(featureTemplate, "\n", "\r\n")})
	template, err := LoadIssueTemplate(repo, "", "feature")
	if err != nil {
		t.Fatal(err)
	}
	if template.Path != ".github/ISSUE_TEMPLATE/feature.md" || template.Title != "[Feature]: " ||
		!slices.Equal(template.Labels, []string{"enhancement", "triage"}) || !slices.Equal(template.Assignees, []string{"octocat"}) {
		t.Fatalf("template = %+v", template)
	}
	// A heading in a code block is no section.
	if !slices.Equal(template.Sections, []string{"Summary", "Acceptance criteria"}) || strings.Contains(template.Body, "about:") {
		t.Fatalf("sections = %q, body = %q", template.Sections, template.Body)
	}
	if got := template.IssueTitle("Add the users table"); got != "[Feature]: Add the users table" {
		t.Fatalf("title = %q", got)
	}
	if got := template.IssueTitle("[Feature]: Add the users table"); got != "[Feature]: Add the users table" {
		t.Fatalf("title prefixed twice: %q", got)
	}
	if missing := template.missingSections("## summary\nDo it.\n"); !slices.Equal(missing, []string{"Acceptance criteria"}) {
		t.Fatalf("missing = %q", missing)
	}
}

func TestAnIssueFormBecomesTheSectionsGitHubFilesItAs(t *testing.T) {
	repo := writeRepo(t, map[string]string{".github/ISSUE_TEMPLATE/bug_report.yml": bugForm})
	control := t.TempDir()
	template, err := WriteIssueTemplate(repo, control, "bug_report.yml")
	if err != nil {
		t.Fatal(err)
	}
	if template.Title != "[Bug]: " || !slices.Equal(template.Labels, []string{"bug"}) || !slices.Equal(template.Sections, []string{"What happened?", "Area", "Checks"}) {
		t.Fatalf("template = %+v", template)
	}
	written, _ := os.ReadFile(filepath.Join(control, IssueTemplateFile))
	for _, want := range []string{
		"### What happened?\n\n<!-- Tell us what you saw. Required. -->",
		"### Area\n\n<!-- One of: API; Web app. -->",
		"### Checks\n\n- [ ] I searched the open issues",
	} {
		if !strings.Contains(string(written), want) {
			t.Fatalf("issue-template.md = %q, want %q in it", written, want)
		}
	}
	if strings.Contains(string(written), "Thanks for the report") {
		t.Fatalf("a form's markdown is not part of the issue: %q", written)
	}
}

func TestAMissingIssueTemplateNamesTheOnesThereAre(t *testing.T) {
	repo := writeRepo(t, map[string]string{
		".github/ISSUE_TEMPLATE/feature.md":     featureTemplate,
		".github/ISSUE_TEMPLATE/bug_report.yml": bugForm,
		".github/ISSUE_TEMPLATE/config.yml":     "blank_issues_enabled: false\n",
	})
	if _, err := LoadIssueTemplate(repo, "", "task"); err == nil || !strings.Contains(err.Error(), "the repository has bug_report, feature") {
		t.Fatalf("err = %v", err)
	}
	if _, err := LoadIssueTemplate(repo, "", "../../etc/passwd"); err == nil || !strings.Contains(err.Error(), "outside the repository") {
		t.Fatalf("err = %v", err)
	}
	if _, err := LoadIssueTemplate(t.TempDir(), "", "feature"); err == nil || !strings.Contains(err.Error(), "or in Machinist's shared prompts (add it as prompts/feature.md") {
		t.Fatalf("err = %v", err)
	}
	broken := writeRepo(t, map[string]string{"docs/task.md": "---\ntitle: x\n"})
	if _, err := LoadIssueTemplate(broken, "", "docs/task.md"); err == nil || !strings.Contains(err.Error(), "no closing") {
		t.Fatalf("err = %v", err)
	}
}

func TestIssuesAreFiledFromTheTemplate(t *testing.T) {
	github := newFakeIssues()
	// Task 1 is already open under its template title, from an earlier run.
	github.issues = []githubIssue{{Number: 7, ID: 707, Title: "[Feature]: Add the users table", URL: "https://github.com/acme/app/issues/7"}}
	repo := writeRepo(t, map[string]string{".github/ISSUE_TEMPLATE/feature.md": strings.Replace(featureTemplate, "labels: enhancement, triage", "labels: enhancement, machinist", 1)})
	template, err := LoadIssueTemplate(repo, "", "feature")
	if err != nil {
		t.Fatal(err)
	}
	plan := "## 1. Add the users table\nBlocked by: none\n## Summary\nA table.\n## Acceptance criteria\nIt migrates.\n\n" +
		"## 2. Add sign-up\nBlocked by: 1\n## Summary\nPages.\n"
	control := writeControl(t, plan, "")
	var log strings.Builder
	if err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", Label: "machinist", Template: &template, GH: github.gh, Log: &log}); err != nil {
		t.Fatal(err)
	}
	if len(github.issues) != 2 || github.issues[1].Title != "[Feature]: Add sign-up" {
		t.Fatalf("issues = %+v", github.issues)
	}
	create := github.calls[len(github.calls)-2]
	if !strings.Contains(create, "labels[]=enhancement") || !strings.Contains(create, "assignees[]=octocat") {
		t.Fatalf("create = %q", create)
	}
	// The trigger label would start the blocked task early, so it stays off.
	if strings.Contains(create, "labels[]=machinist") || !strings.Contains(log.String(), `Leaving .github/ISSUE_TEMPLATE/feature.md's label "machinist" off: it would start blocked tasks early`) {
		t.Fatalf("create = %q, log = %s", create, log.String())
	}
	if !strings.Contains(log.String(), `Task 2 leaves out the sections "Acceptance criteria" of .github/ISSUE_TEMPLATE/feature.md`) || strings.Contains(log.String(), "Task 1 leaves out") {
		t.Fatalf("log = %s", log.String())
	}
	checklist, _ := os.ReadFile(filepath.Join(control, "result.md"))
	if !strings.Contains(string(checklist), "- [ ] #7 [Feature]: Add the users table (already open)") {
		t.Fatalf("result.md = %q", checklist)
	}
	// The caller's template keeps its labels.
	if !slices.Contains(template.Labels, "machinist") {
		t.Fatalf("labels = %q", template.Labels)
	}
}

func TestASharedPromptIsAnIssueTemplateUnlessTheRepositoryHasItsOwn(t *testing.T) {
	control := writeRepo(t, map[string]string{"prompts/feature.md": featureTemplate, "prompts/task.md": "## Goal\n"})
	repo := writeRepo(t, map[string]string{".github/ISSUE_TEMPLATE/task.yml": bugForm})

	template, err := LoadIssueTemplate(repo, control, "feature")
	if err != nil {
		t.Fatal(err)
	}
	if template.Path != "prompts/feature.md" || template.Title != "[Feature]: " || !slices.Equal(template.Sections, []string{"Summary", "Acceptance criteria"}) {
		t.Fatalf("template = %+v", template)
	}
	// The repository's own template wins over the shared one of its name.
	if template, err := LoadIssueTemplate(repo, control, "task"); err != nil || template.Path != ".github/ISSUE_TEMPLATE/task.yml" {
		t.Fatalf("template = %+v, err = %v", template, err)
	}
	// prompts/<name> is only the shared prompt.
	for _, name := range []string{"prompts/task", "prompts/task.md"} {
		if template, err := LoadIssueTemplate(repo, control, name); err != nil || template.Path != "prompts/task.md" {
			t.Fatalf("%s: template = %+v, err = %v", name, template, err)
		}
	}
	if _, err := LoadIssueTemplate(repo, control, "prompts/../../x"); err == nil || !strings.Contains(err.Error(), "outside the repository") {
		t.Fatalf("err = %v", err)
	}
	if _, err := LoadIssueTemplate(repo, control, "prompts/bug"); err == nil || strings.Contains(err.Error(), "add it as") {
		t.Fatalf("err = %v", err)
	}

	written := t.TempDir()
	if err := os.MkdirAll(filepath.Join(written, "prompts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(written, "prompts", "feature.md"), []byte(featureTemplate), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteIssueTemplate(repo, written, "feature"); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(written, IssueTemplateFile))
	if !strings.HasPrefix(string(body), "## Summary") {
		t.Fatalf("issue-template.md = %q", body)
	}
}
