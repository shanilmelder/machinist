package ship

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func readControlFile(t *testing.T, control, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(control, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// A plan filed in batches: the first round outlines it, and each round
// files the next tasks, which may wait on an earlier batch's issues, even
// ones that have closed since.
func TestAPlanIsFiledABatchAtATime(t *testing.T) {
	control := t.TempDir()
	if err := os.WriteFile(filepath.Join(control, "prompt.md"), []byte("Accounts\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Before there is a plan, the planner is asked for an outline and the
	// first two tasks in full.
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 2, Rounds: 10, Iteration: 1}); err != nil {
		t.Fatal(err)
	}
	if brief := readControlFile(t, control, BatchBriefFile); !strings.Contains(brief, "Write tasks 1 to 2 in full") {
		t.Fatalf("batch.md = %q", brief)
	}
	if err := os.WriteFile(filepath.Join(control, PlanFile), []byte(testPlan), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SummarizePlan(control, true, PlanTeams{}, "", io.Discard); err != nil {
		t.Fatal(err)
	}
	summary := readControlFile(t, control, PlanSummaryFile)
	if !strings.Contains(summary, "# This batch: tasks 1 to 2 of 3") || !strings.Contains(summary, "Add the pages, using the users table.") ||
		strings.Contains(summary, "## 3.") || !strings.Contains(summary, "3. Add the forgot-password email (blocked by 1)") {
		t.Fatalf("plan-summary.md = %q", summary)
	}

	github := newFakeIssues()
	output := filepath.Join(t.TempDir(), "output")
	if err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", Output: output, Batch: true, GH: github.gh}); err != nil {
		t.Fatal(err)
	}
	if len(github.issues) != 2 {
		t.Fatalf("the first batch filed %+v", github.issues)
	}
	usersTable, signUp := github.issues[0], github.issues[1]
	if outputs := readControlFile(t, filepath.Dir(output), "output"); outputs != fmt.Sprintf("filed_issues=%d %d<%d\nremaining=1\n", usersTable.Number, signUp.Number, usersTable.Number) {
		t.Fatalf("outputs = %q", outputs)
	}

	// The users table merges and its issue closes before the next batch, so
	// no open issue has its title.
	github.issues[0].Title = "(closed)"
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 2, Rounds: 10, Iteration: 2}); err != nil {
		t.Fatal(err)
	}
	if brief := readControlFile(t, control, BatchBriefFile); !strings.Contains(brief, "Tasks 1 to 2 are approved and filed") || !strings.Contains(brief, "# This batch: tasks 3 to 3 in full") || !strings.Contains(brief, BatchPlanFile) {
		t.Fatalf("batch.md = %q", brief)
	}
	// The planner writes only the batch's task, and a new outline after it.
	batchPlan := "## 3. Add the forgot-password email\nBlocked by: 1\nSend a reset link that lasts an hour.\n\n## 4. Add account deletion\nBlocked by: 2\nOutline: delete an account.\n"
	if err := os.WriteFile(filepath.Join(control, BatchPlanFile), []byte(batchPlan), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SummarizePlan(control, true, PlanTeams{}, "", io.Discard); err != nil {
		t.Fatal(err)
	}
	if summary := readControlFile(t, control, PlanSummaryFile); !strings.Contains(summary, "# This batch: tasks 3 to 3 of 4") || !strings.Contains(summary, "Tasks 1 to 2 are filed already.") ||
		!strings.Contains(summary, "lasts an hour") || !strings.Contains(summary, "4. Add account deletion (blocked by 2)") {
		t.Fatalf("plan-summary.md = %q", summary)
	}
	if plan := readControlFile(t, control, PlanFile); !strings.HasPrefix(plan, "# Plan: Accounts") || !strings.Contains(plan, "Add the pages, using the users table.") || !strings.Contains(plan, "lasts an hour") {
		t.Fatalf("plan.md = %q", plan)
	}
	output = filepath.Join(t.TempDir(), "output")
	if err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", Output: output, Batch: true, GH: github.gh}); err != nil {
		t.Fatal(err)
	}
	if len(github.issues) != 3 || github.issues[2].Title != "Add the forgot-password email" {
		t.Fatalf("the second batch filed %+v", github.issues)
	}
	email := github.issues[2]
	if !slices.Equal(github.blockedBy[email.Number], []int64{usersTable.ID}) || !strings.Contains(github.bodies[email.Number], fmt.Sprintf("Blocked by #%d.", usersTable.Number)) {
		t.Fatalf("the email waits on %v: %q", github.blockedBy[email.Number], github.bodies[email.Number])
	}
	if outputs := readControlFile(t, filepath.Dir(output), "output"); outputs != fmt.Sprintf("filed_issues=%d<%d\nremaining=1\n", email.Number, usersTable.Number) {
		t.Fatalf("outputs = %q", outputs)
	}
	// The result is a checklist of every batch's issues.
	checklist := readControlFile(t, control, "result.md")
	for _, want := range []string{
		fmt.Sprintf("- [ ] #%d Add the users table\n", usersTable.Number),
		fmt.Sprintf("- [ ] #%d Add the forgot-password email (blocked by #%d)", email.Number, usersTable.Number),
		"Machinist starts each blocked issue once",
	} {
		if !strings.Contains(checklist, want) {
			t.Fatalf("result.md has no %q: %q", want, checklist)
		}
	}
}

// A later batch whose planner's tasks were lost, as when a run resumes from
// plan-summary with only the pipeline's kept files, fails instead of filing
// the batch's outlines.
func TestALaterBatchWithoutItsTasksInFullFails(t *testing.T) {
	control := writeControl(t, testPlan, "Accounts\n")
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 2, Rounds: 10, Iteration: 1}); err != nil {
		t.Fatal(err)
	}
	if err := SummarizePlan(control, true, PlanTeams{}, "", io.Discard); err != nil {
		t.Fatalf("the first batch, which has no %s: %v", BatchPlanFile, err)
	}
	github := newFakeIssues()
	if err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", Batch: true, GH: github.gh}); err != nil {
		t.Fatal(err)
	}
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 2, Rounds: 10, Iteration: 2}); err != nil {
		t.Fatal(err)
	}
	before := readControlFile(t, control, PlanFile)
	err := SummarizePlan(control, true, PlanTeams{}, "", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "there is no batch-plan.md with tasks 3 to 3 in full") || !strings.Contains(err.Error(), "retry the round") {
		t.Fatalf("error = %v", err)
	}
	if after := readControlFile(t, control, PlanFile); after != before {
		t.Fatalf("plan.md changed: %q", after)
	}
}

// A later batch must keep the tasks earlier batches filed.
func TestALaterBatchCannotChangeAFiledTask(t *testing.T) {
	control := writeControl(t, testPlan, "Accounts\n")
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 1, Rounds: 10, Iteration: 1}); err != nil {
		t.Fatal(err)
	}
	github := newFakeIssues()
	if err := FileIssues(t.Context(), FileIssuesOptions{Control: control, Repo: "acme/app", Batch: true, GH: github.gh}); err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(testPlan, "## 1. Add the users table", "## 1. Add the accounts table", 1)
	if err := os.WriteFile(filepath.Join(control, PlanFile), []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	err := PlanBatch(PlanBatchOptions{Control: control, Size: 1, Rounds: 10, Iteration: 2})
	if err == nil || !strings.Contains(err.Error(), `task 1 is filed as #100 "Add the users table", but the plan now calls it "Add the accounts table"`) {
		t.Fatalf("error = %v", err)
	}
}

// A batch grows when the tasks left would not fit in the loop's rounds.
func TestABatchGrowsToFitTheRoundsLeft(t *testing.T) {
	control := writeControl(t, testPlan, "Accounts\n")
	var log strings.Builder
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 1, Rounds: 2, Iteration: 2, Log: &log}); err != nil {
		t.Fatal(err)
	}
	if brief := readControlFile(t, control, BatchBriefFile); !strings.Contains(brief, "# This batch: tasks 1 to 3 in full") {
		t.Fatalf("batch.md = %q (%s)", brief, log.String())
	}
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 0}); err == nil {
		t.Fatal("a batch of no tasks was chosen")
	}
}

// A plan filed in batches may be larger than one filed at once.
func TestABatchedPlanMayHaveMoreThanAHundredTasks(t *testing.T) {
	plan := numberedPlan(150)
	if _, err := ParsePlan(plan); err == nil {
		t.Fatal("a plan of 150 tasks files at once")
	}
	control := writeControl(t, plan, "A big backlog\n")
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 20, Rounds: 10, Iteration: 2}); err != nil {
		t.Fatal(err)
	}
	if err := SummarizePlan(control, true, PlanTeams{}, "", io.Discard); err != nil {
		t.Fatal(err)
	}
	if summary := readControlFile(t, control, PlanSummaryFile); !strings.Contains(summary, "# This batch: tasks 1 to 20 of 150") {
		t.Fatalf("plan-summary.md = %q", summary[:200])
	}
	// Too many left for the rounds left is refused, not a batch past what one files.
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 20, Rounds: 1, Iteration: 1}); err == nil || !strings.Contains(err.Error(), "more than the 100 a batch files") {
		t.Fatalf("error = %v", err)
	}
}

// A batch whose tasks leave out the issue template's sections fails before
// its gate; the later tasks, still outlines, are not checked.
func TestABatchThatDoesNotFollowTheIssueTemplateFails(t *testing.T) {
	const template = "## Story\n<As a …>\n\n## Acceptance criteria\n- Given …\n"
	followed := "# Plan: Accounts\n\nTwo steps.\n\n" +
		"## 1. Add the users table\nBlocked by: none\n\n## Story\nAs a user, I want an account.\n\n## Acceptance criteria\n- Given a migration, then the table exists.\n\n" +
		"## 2. Add sign-up\nBlocked by: 1\nOutline: the pages.\n"
	skipped := strings.Replace(followed, "\n## Acceptance criteria\n- Given a migration, then the table exists.\n", "", 1)
	for _, test := range []struct {
		name, plan, wantErr string
	}{
		{"followed", followed, ""},
		{"skipped", skipped, `1 task does not follow issue-template.md: task 1 leaves out "Acceptance criteria"; plan it again`},
	} {
		t.Run(test.name, func(t *testing.T) {
			control := writeControl(t, test.plan, "Accounts\n")
			if err := os.WriteFile(filepath.Join(control, IssueTemplateFile), []byte(template), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := PlanBatch(PlanBatchOptions{Control: control, Size: 1, Rounds: 10, Iteration: 1}); err != nil {
				t.Fatal(err)
			}
			err := SummarizePlan(control, true, PlanTeams{}, "", io.Discard)
			switch {
			case test.wantErr == "" && err != nil:
				t.Fatal(err)
			case test.wantErr != "" && (err == nil || err.Error() != test.wantErr):
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

// Without batches, every task must follow the issue template.
func TestAPlanThatDoesNotFollowTheIssueTemplateFails(t *testing.T) {
	control := writeControl(t, testPlan, "Accounts\n")
	if err := os.WriteFile(filepath.Join(control, IssueTemplateFile), []byte("## Story\n\n## Acceptance criteria\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := SummarizePlan(control, false, PlanTeams{}, "", io.Discard)
	if err == nil || !strings.HasPrefix(err.Error(), "3 tasks do not follow issue-template.md: task 1 leaves out \"Story\", \"Acceptance criteria\"; task 2") {
		t.Fatalf("error = %v", err)
	}
}

// numberedPlan is a plan of count outlined tasks.
func numberedPlan(count int) string {
	var plan strings.Builder
	plan.WriteString("# Plan: A big backlog\n\n")
	for number := 1; number <= count; number++ {
		fmt.Fprintf(&plan, "## %d. Task %d\nBlocked by: none\nDo part %d.\n\n", number, number, number)
	}
	return plan.String()
}

// A later batch's brief says how many tasks the whole plan may have, since
// its planner may rewrite the outline after the batch.
func TestALaterBatchIsToldHowLargeThePlanMayGrow(t *testing.T) {
	control := writeControl(t, numberedPlan(280), "A big backlog\n")
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 30, Rounds: 10, Iteration: 1}); err != nil {
		t.Fatal(err)
	}
	if brief := readControlFile(t, control, BatchBriefFile); !strings.Contains(brief, "at most 300 tasks, so the new outline ends at `## 300.` at the latest") {
		t.Fatalf("batch.md = %q", brief)
	}

	// The batch that ends at the limit may add nothing after it.
	if brief := nextBatchBrief(planBatch{First: 271, Last: 300}, 300); !strings.Contains(brief, "task 300 is the last of them: add no tasks after it") {
		t.Fatalf("batch.md = %q", brief)
	}
}

// A batch that grows the plan past the limit fails before its gate, saying
// how large it made the plan and to plan the batch again.
func TestABatchThatGrowsThePlanPastTheLimitFails(t *testing.T) {
	control := writeControl(t, numberedPlan(290), "A big backlog\n")
	if err := PlanBatch(PlanBatchOptions{Control: control, Size: 10, Rounds: 10, Iteration: 1}); err != nil {
		t.Fatal(err)
	}
	// The batch's tasks in full, then a new outline of the later tasks that
	// runs past the limit.
	if err := os.WriteFile(filepath.Join(control, BatchPlanFile), []byte(numberedPlan(303)), 0o600); err != nil {
		t.Fatal(err)
	}
	before := readControlFile(t, control, PlanFile)
	err := SummarizePlan(control, true, PlanTeams{}, "", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "the plan has 303 tasks, more than the 300 a plan filed in batches may have") || !strings.Contains(err.Error(), "retry the round") {
		t.Fatalf("error = %v", err)
	}
	if after := readControlFile(t, control, PlanFile); after != before {
		t.Fatal("plan.md changed")
	}
}
