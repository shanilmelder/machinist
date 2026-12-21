package ship

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testPlan = `# Plan: Accounts

Add user accounts in three steps.

## 1. Add the users table
Blocked by: none
Add a users table with a migration, and its tests.

## 2. Add sign-up and login
Blocked by: 1
Add the pages, using the users table.

### Out of scope
Password reset.

## 3. Add the forgot-password email
Blocked by: 1
Send a reset link.
`

// A task may wait on issues from before the plan, after its "Blocked by:"
// line, beside its team and tags in any order.
func TestATaskCanWaitOnIssuesFromBeforeThePlan(t *testing.T) {
	tasks, err := ParsePlan("## 1. First\nBlocked by: none\nTeam: team-pw\nWaits on: #16674, #16679, #16674\nTags: mod-shared\nDo it.\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || !slices.Equal(tasks[0].WaitsOn, []int{16674, 16679}) || tasks[0].Team != "team-pw" || !slices.Equal(tasks[0].Tags, []string{"mod-shared"}) || tasks[0].Body != "Do it." {
		t.Fatalf("tasks = %+v", tasks)
	}
}

func TestAPlanIsReadIntoTasksThatWaitOnlyOnEarlierOnes(t *testing.T) {
	tasks, err := ParsePlan(testPlan)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 3 || tasks[1].Title != "Add sign-up and login" || !slices.Equal(tasks[1].BlockedBy, []int{1}) || tasks[0].BlockedBy != nil {
		t.Fatalf("tasks = %+v", tasks)
	}
	if !strings.Contains(tasks[1].Body, "### Out of scope\nPassword reset.") {
		t.Fatalf("task 2 body = %q", tasks[1].Body)
	}

	for _, test := range []struct{ plan, want string }{
		{"# Plan\nNothing.\n", "the plan has no tasks"},
		{"## 2. Second\nBlocked by: none\nDo it.\n", "numbered 2"},
		{"## 1. First\nDo it.\n", `not "Blocked by: none"`},
		{"## 1. First\nBlocked by: none\n", "says nothing of what to do"},
		{"## 1. First\nBlocked by: 1\nDo it.\n", "can wait only on tasks before it"},
		{"## 1. First\nBlocked by: none\nDo it.\n## 2. Second\nBlocked by: 3\nDo it.\n", "blocked by task 3"},
		{"## 1. First\nBlocked by: none\nDo it.\n## 2. Second\nBlocked by: one\nDo it.\n", `"one", which is not a task's number`},
		{"## 1. First\nBlocked by: none\nWaits on: 16674\nDo it.\n", `waits on "16674"; name an issue or work item by its number, as #16674`},
		{"## 1. First\nBlocked by: none\nWaits on: #1\nWaits on: #2\nDo it.\n", `one "Waits on:" line`},
		{"## 1. First\nBlocked by: none\nWaits on:\nDo it.\n", `names no issue`},
	} {
		if _, err := ParsePlan(test.plan); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: err = %v, want %q", test.plan, err, test.want)
		}
	}
}

// fakeIssues answers the gh api calls FileIssues makes, for one repository.
type fakeIssues struct {
	issues       []githubIssue
	bodies       map[int]string
	blockedBy    map[int][]int64
	labels       map[int][]string
	comments     map[int][]string
	noDependency bool
	calls        []string
}

func (f *fakeIssues) gh(_ context.Context, args ...string) ([]byte, string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	field := func(name string) string {
		for index, arg := range args {
			if (arg == "-f" || arg == "-F") && strings.HasPrefix(args[index+1], name+"=") {
				return strings.TrimPrefix(args[index+1], name+"=")
			}
		}
		return ""
	}
	path := args[len(args)-1]
	for index, arg := range args {
		if strings.HasPrefix(arg, "repos/") && (index == len(args)-1 || strings.HasPrefix(args[index+1], "-")) {
			path = arg
		}
	}
	var number int
	switch {
	case strings.HasPrefix(path, "repos/acme/app/issues?state=open"):
		var out strings.Builder
		for _, issue := range f.issues {
			line, _ := json.Marshal(issue)
			out.Write(line)
			out.WriteString("\n")
		}
		return []byte(out.String()), "", nil
	case path == "repos/acme/app/issues":
		issue := githubIssue{Number: 100 + len(f.issues), ID: int64(9000 + len(f.issues)), Title: field("title")}
		issue.URL = fmt.Sprintf("https://github.com/acme/app/issues/%d", issue.Number)
		f.issues = append(f.issues, issue)
		f.bodies[issue.Number] = field("body")
		out, _ := json.Marshal(issue)
		return out, "", nil
	case scan(path, "repos/acme/app/issues/%d/dependencies/blocked_by", &number):
		if f.noDependency {
			return nil, "gh: Not Found (HTTP 404)", errors.New("exit status 1")
		}
		var id int64
		fmt.Sscanf(field("issue_id"), "%d", &id)
		f.blockedBy[number] = append(f.blockedBy[number], id)
		return []byte("{}"), "", nil
	case scan(path, "repos/acme/app/issues/%d/labels", &number):
		f.labels[number] = append(f.labels[number], field("labels[]"))
		return []byte("[]"), "", nil
	case scan(path, "repos/acme/app/issues/%d/comments", &number):
		f.comments[number] = append(f.comments[number], field("body"))
		return []byte("{}"), "", nil
	}
	return nil, "unexpected call", fmt.Errorf("unexpected gh %q", args)
}

func scan(path, format string, number *int) bool {
	var rest string
	n, _ := fmt.Sscanf(path, format+"%s", number, &rest)
	return n >= 1 && fmt.Sprintf(format, *number) == path
}

func newFakeIssues() *fakeIssues {
	return &fakeIssues{bodies: map[int]string{}, blockedBy: map[int][]int64{}, labels: map[int][]string{}, comments: map[int][]string{}}
}

func writeControl(t *testing.T, plan, prompt string) string {
	t.Helper()
	control := t.TempDir()
	if err := os.WriteFile(filepath.Join(control, PlanFile), []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(control, "prompt.md"), []byte(prompt), 0o600); err != nil {
		t.Fatal(err)
	}
	return control
}

func TestAnApprovedPlanIsFiledAsLinkedIssues(t *testing.T) {
	github := newFakeIssues()
	// Task 3 is already open, as from an earlier run.
	github.issues = []githubIssue{{Number: 7, ID: 707, Title: "Add the forgot-password email", URL: "https://github.com/acme/app/issues/7"}}
	control := writeControl(t, testPlan, "Accounts\n\nhttps://github.com/acme/app/issues/5\n")
	output := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(output, []byte("earlier=kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	if err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", JobID: "t_1", Output: output, GH: github.gh, Log: &log}); err != nil {
		t.Fatal(err)
	}

	// Tasks 1 and 2 are filed in order; task 3 keeps #7.
	if len(github.issues) != 3 || github.issues[1].Title != "Add the users table" || github.issues[2].Title != "Add sign-up and login" {
		t.Fatalf("issues = %+v", github.issues)
	}
	usersTable, signUp := github.issues[1], github.issues[2]
	if body := github.bodies[signUp.Number]; !strings.Contains(body, "Add the pages") || !strings.Contains(body, fmt.Sprintf("Blocked by #%d.", usersTable.Number)) || !strings.Contains(body, "Part of #5.") || !strings.Contains(body, "job t_1") {
		t.Fatalf("sign-up body = %q", body)
	}
	if !slices.Equal(github.blockedBy[signUp.Number], []int64{usersTable.ID}) || !slices.Equal(github.blockedBy[7], []int64{usersTable.ID}) {
		t.Fatalf("blocked by = %v", github.blockedBy)
	}
	// Filing labels nothing: Machinist starts the issues itself, from the
	// filed_issues output, each once what blocks it has closed.
	if len(github.labels) != 0 {
		t.Fatalf("labels = %v", github.labels)
	}
	outputs, _ := os.ReadFile(output)
	if want := fmt.Sprintf("earlier=kept\nfiled_issues=%d %d<%d 7<%d\n", usersTable.Number, signUp.Number, usersTable.Number, usersTable.Number); string(outputs) != want {
		t.Fatalf("outputs = %q, want %q", outputs, want)
	}
	// The job's result, which Machinist posts on issue #5, is the checklist.
	checklist, _ := os.ReadFile(filepath.Join(control, "result.md"))
	if !strings.Contains(string(checklist), fmt.Sprintf("- [ ] #%d Add sign-up and login (blocked by #%d)", signUp.Number, usersTable.Number)) ||
		!strings.Contains(string(checklist), "- [ ] #7 Add the forgot-password email (blocked by #101; already open)") ||
		!strings.Contains(string(checklist), "Machinist starts #101 now, and each blocked issue once the issues it waits on have closed.") {
		t.Fatalf("result.md = %q", checklist)
	}
	if len(github.comments) != 0 {
		t.Fatalf("commented on its own: %v", github.comments)
	}

	// Filing again files nothing more.
	if err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", GH: github.gh}); err != nil {
		t.Fatal(err)
	}
	if len(github.issues) != 3 {
		t.Fatalf("filing again filed %d issues", len(github.issues)-3)
	}
}

func TestARepositoryWithoutDependenciesStillSaysWhatBlocksWhat(t *testing.T) {
	github := newFakeIssues()
	github.noDependency = true
	control := writeControl(t, testPlan, "Accounts, from the API.\n")
	var log strings.Builder
	if err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", GH: github.gh, Log: &log}); err != nil {
		t.Fatal(err)
	}
	// A repository without issue dependencies still says what blocks what.
	if !strings.Contains(log.String(), "Could not mark #101 as blocked by #100, so its text says so instead") || !strings.Contains(github.bodies[101], "Blocked by #100.") {
		t.Fatalf("log = %s", log.String())
	}
	// A job that came from no issue links none.
	if strings.Contains(github.bodies[100], "Part of") {
		t.Fatalf("body = %q", github.bodies[100])
	}
	if !strings.Contains(log.String(), "Machinist starts #100 now") {
		t.Fatalf("log = %s", log.String())
	}
}

func TestFilingNeedsAnApprovedPlan(t *testing.T) {
	control := t.TempDir()
	err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", GH: newFakeIssues().gh})
	if err == nil || !strings.Contains(err.Error(), "read the approved plan") {
		t.Fatalf("err = %v", err)
	}
	control = writeControl(t, "## 1. Only\nDo it.\n", "")
	if err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", GH: newFakeIssues().gh}); err == nil || !strings.Contains(err.Error(), "plan.md: task 1") {
		t.Fatalf("err = %v", err)
	}
}
