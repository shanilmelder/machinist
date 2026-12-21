package ship

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// A plan filed in batches: a planner outlines the whole goal and writes its
// first tasks in full, a person approves them and they are filed, then the
// planner writes the next tasks in full, and so on round a loop, so the
// first issues start long before the last are planned.
const (
	// BatchFile says which of the plan's tasks this time round writes in
	// full, approves and files: the pipeline keeps it across the gate.
	BatchFile = "batch.json"
	// BatchBriefFile is what the planner is asked to do this time round.
	BatchBriefFile = "batch.md"
	// BatchPlanFile is where the planner writes a later batch's tasks, which
	// plan-summary --batch merges into plan.md, so the planner never writes
	// the whole plan again.
	BatchPlanFile = "batch-plan.md"
	// LedgerFile lists the tasks earlier batches filed, and their issues,
	// so a later task waits on an earlier batch's issue. The pipeline keeps
	// it across gates.
	LedgerFile = "filed-issues.json"
)

// planBatch is the tasks of one batch, First to Last, chosen before the
// planner writes them, so a planner that adds tasks to the outline does not
// grow the batch.
type planBatch struct {
	First int `json:"first"`
	Last  int `json:"last"`
}

// last is the batch's last task in a plan of total tasks.
func (b planBatch) last(total int) int {
	return min(b.Last, total)
}

// ledgerEntry is a task an earlier batch filed, with its issue.
type ledgerEntry struct {
	Task int `json:"task"`
	// PlanTitle is the task's title in the plan; Title is the issue's,
	// with an issue template's prefix.
	PlanTitle string `json:"plan_title"`
	Title     string `json:"title"`
	BlockedBy []int  `json:"blocked_by,omitempty"`
	WaitsOn   []int  `json:"waits_on,omitempty"`
	Number    int    `json:"number"`
	ID        int64  `json:"id,omitempty"`
	URL       string `json:"url"`
	Existed   bool   `json:"existed,omitempty"`
}

// PlanBatchOptions configures choosing the next batch of a plan.
type PlanBatchOptions struct {
	Control string
	// Size is how many tasks a batch writes in full and files.
	Size int
	// Rounds is how many times the pipeline's loop may go round, and
	// Iteration the time round this is, from 1. A batch grows past Size
	// when the tasks left would not otherwise fit in the rounds left.
	Rounds, Iteration int
	Log               io.Writer
}

// PlanBatch chooses the plan's next batch, the tasks after those earlier
// batches filed, and writes batch.json and the planner's brief, batch.md.
// Before there is a plan, the brief asks for an outline of the whole goal
// with its first tasks written in full.
func PlanBatch(options PlanBatchOptions) error {
	if options.Log == nil {
		options.Log = io.Discard
	}
	if options.Size < 1 || options.Size > maxPlanTasks {
		return fmt.Errorf("a batch is 1 to %d tasks, not %d", maxPlanTasks, options.Size)
	}
	if options.Rounds < 1 {
		options.Rounds = 1
	}
	options.Iteration = max(options.Iteration, 1)
	ledger, err := readLedger(options.Control)
	if err != nil {
		return err
	}
	size := options.Size
	batch := planBatch{First: len(ledger) + 1, Last: len(ledger) + size}
	if err := os.Remove(filepath.Join(options.Control, BatchPlanFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("clear the last batch: %w", err)
	}
	var brief string
	plan, err := os.ReadFile(filepath.Join(options.Control, PlanFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if len(ledger) > 0 {
			return fmt.Errorf("%d tasks are filed, but there is no %s to file the rest from", len(ledger), PlanFile)
		}
		brief = firstBatchBrief(batch)
		fmt.Fprintf(options.Log, "No plan yet: the planner outlines the whole goal and writes tasks 1 to %d in full\n", batch.Last)
	case err != nil:
		return fmt.Errorf("read the plan: %w", err)
	default:
		tasks, err := parsePlan(string(plan), maxBatchedPlanTasks)
		if err != nil {
			return fmt.Errorf("%s: %w", PlanFile, err)
		}
		if err := checkLedger(ledger, tasks); err != nil {
			return err
		}
		left := len(tasks) - len(ledger)
		if left <= 0 {
			return fmt.Errorf("all %d tasks of the plan are filed: there is no batch left", len(tasks))
		}
		// The rounds left must hold the tasks left.
		roundsLeft := max(options.Rounds-options.Iteration+1, 1)
		fit := (left + roundsLeft - 1) / roundsLeft
		if fit > maxPlanTasks {
			return fmt.Errorf("%d tasks are left for %d %s, more than the %d a batch files: plan fewer tasks, or larger batches", left, roundsLeft, plural(roundsLeft, "round", "rounds"), maxPlanTasks)
		}
		if fit > size {
			fmt.Fprintf(options.Log, "%d tasks are left for %d %s, so this batch is %d tasks, not %d\n", left, roundsLeft, plural(roundsLeft, "round", "rounds"), fit, size)
			size = fit
		}
		batch.Last = min(batch.First+size-1, len(tasks))
		brief = nextBatchBrief(batch, len(tasks))
		fmt.Fprintf(options.Log, "Tasks %d to %d of %d are next; %d %s filed\n", batch.First, batch.last(len(tasks)), len(tasks), len(ledger), plural(len(ledger), "is", "are"))
	}
	body, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(options.Control, BatchFile), body, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", BatchFile, err)
	}
	if err := os.WriteFile(filepath.Join(options.Control, BatchBriefFile), []byte(brief), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", BatchBriefFile, err)
	}
	return nil
}

func firstBatchBrief(batch planBatch) string {
	return fmt.Sprintf(`# This batch: an outline, and tasks 1 to %[1]d in full

The plan is approved and filed in batches of about %[1]d tasks, so the first tasks can start before
the last are written. Plan the whole goal now, in `+"`plan.md`"+`, in the plan's usual form:
every task's heading and its `+"`Blocked by`"+` line, in the order they will be done. Filed in
batches, a plan may have up to %[2]d tasks, not 100: plan the whole goal.

- Write tasks 1 to %[1]d in full, as the plan's form asks: these are approved and filed first.
- Under each later task's heading and `+"`Blocked by`"+` line, write only one or two sentences
  saying what it covers. Each is written in full in a later batch.

Put the work in an order where the first %[1]d tasks stand on their own.
`, batch.Last, maxBatchedPlanTasks)
}

func nextBatchBrief(batch planBatch, total int) string {
	var filed string
	if batch.First > 1 {
		filed = fmt.Sprintf("Tasks 1 to %d are approved and filed as issues: leave their headings, `Blocked by` lines and\ntext exactly as they are.\n\n", batch.First-1)
	}
	last := batch.last(total)
	// Without the limit in front of it, a planner rewriting the later
	// outline tends to add a few tasks, and a plan near the limit fails.
	room := fmt.Sprintf("The whole plan may have at most %d tasks, so the new outline ends at `## %d.` at the latest:\nmerge or drop outlined tasks rather than add more.", maxBatchedPlanTasks, maxBatchedPlanTasks)
	if last >= maxBatchedPlanTasks {
		room = fmt.Sprintf("The whole plan may have at most %d tasks, and task %d is the last of them: add no tasks after it.", maxBatchedPlanTasks, last)
	}
	return fmt.Sprintf(`# This batch: tasks %[1]d to %[2]d in full

%[3]s`+"`plan.md`"+` holds the whole plan, with tasks %[1]d to %[2]d only outlined. Write them in full, as the
plan's form asks, to `+"`%[4]s`"+` in the control directory: only those tasks, from `+"`## %[1]d.`"+` to `+"`## %[2]d.`"+`,
each with its heading and `+"`Blocked by`"+` line. Machinist puts them into `+"`plan.md`"+` in place of their
outlines, and they are approved and filed next. Do not write `+"`plan.md`"+` itself.

Read the code again where you need to: the repository has not changed, but what you planned
for the earlier tasks is now settled. If the tasks after %[2]d should change, add their new
outline to `+"`%[4]s`"+` after task %[2]d, from `+"`## %[5]d.`"+` to the last task, numbered on in order with
each waiting only on tasks before it; it replaces the old outline. Otherwise stop at task %[2]d.
%[6]s
`, batch.First, last, filed, BatchPlanFile, last+1, room)
}

// mergeBatchPlan puts the tasks the planner wrote to batch-plan.md into
// plan.md: the batch's tasks in full in place of their outlines, and a new
// outline of the later tasks, if it gave one. The first batch has no
// batch-plan.md, since its planner writes plan.md itself; a later batch
// without one fails, since plan.md holds only its outlines.
func mergeBatchPlan(control string, log io.Writer) error {
	batch, err := readBatch(control)
	if err != nil {
		return err
	}
	written, err := os.ReadFile(filepath.Join(control, BatchPlanFile))
	if errors.Is(err, fs.ErrNotExist) {
		if batch.First <= 1 {
			return nil
		}
		// A run resumed after the plan step, from a checkpoint, finds no
		// batch-plan.md: the planner's tasks were never kept.
		return fmt.Errorf("there is no %s with tasks %d to %d in full, so %s holds only their outlines; retry the round, which plans the batch again", BatchPlanFile, batch.First, batch.Last, PlanFile)
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", BatchPlanFile, err)
	}
	body, err := os.ReadFile(filepath.Join(control, PlanFile))
	if err != nil {
		return fmt.Errorf("read the plan: %w", err)
	}
	plan := strings.ReplaceAll(string(body), "\r\n", "\n")
	intro, sections := splitTasks(plan)
	_, added := splitTasks(strings.ReplaceAll(string(written), "\r\n", "\n"))
	last := batch.last(len(sections))
	if len(added) < last-batch.First+1 {
		return fmt.Errorf("%s has %d tasks; it should have tasks %d to %d in full", BatchPlanFile, len(added), batch.First, last)
	}
	merged := []string{intro}
	merged = append(merged, sections[:batch.First-1]...)
	merged = append(merged, added...)
	if len(added) == last-batch.First+1 {
		// No new outline: the later tasks stay as they were.
		merged = append(merged, sections[last:]...)
	}
	result := strings.Join(merged, "")
	if _, err := parsePlan(result, maxBatchedPlanTasks); err != nil {
		// Only planning the batch again helps, so say where to retry from.
		return fmt.Errorf("%s does not fit into %s: %w; retry the round, which plans the batch again", BatchPlanFile, PlanFile, err)
	}
	if err := os.WriteFile(filepath.Join(control, PlanFile), []byte(result), 0o600); err != nil {
		return fmt.Errorf("write the plan: %w", err)
	}
	fmt.Fprintf(log, "Put the %d tasks of %s into %s\n", len(added), BatchPlanFile, PlanFile)
	return os.Remove(filepath.Join(control, BatchPlanFile))
}

// splitTasks splits a plan into the text above its first task and each
// task's text, from its heading to the next, each ending in a blank line.
func splitTasks(plan string) (string, []string) {
	var intro strings.Builder
	var sections []string
	var current *strings.Builder
	finish := func() {
		if current != nil {
			sections = append(sections, strings.TrimRight(current.String(), "\n")+"\n\n")
		}
	}
	for line := range strings.Lines(plan) {
		if taskHeading.MatchString(strings.TrimRight(line, "\n")) {
			finish()
			current = &strings.Builder{}
		}
		if current == nil {
			intro.WriteString(line)
		} else {
			current.WriteString(line)
		}
	}
	finish()
	text := strings.TrimRight(intro.String(), "\n")
	if text != "" {
		text += "\n\n"
	}
	return text, sections
}

// planLimit is how many tasks a plan may have: more when it is filed in
// batches.
func planLimit(batched bool) int {
	if batched {
		return maxBatchedPlanTasks
	}
	return maxPlanTasks
}

// readBatch reads the batch this time round files.
func readBatch(control string) (planBatch, error) {
	body, err := os.ReadFile(filepath.Join(control, BatchFile))
	if err != nil {
		return planBatch{}, fmt.Errorf("read %s, which machinist plan-batch writes: %w", BatchFile, err)
	}
	var batch planBatch
	if err := json.Unmarshal(body, &batch); err != nil || batch.First < 1 || batch.Last < batch.First {
		return planBatch{}, fmt.Errorf("%s is not a batch of the plan", BatchFile)
	}
	return batch, nil
}

func readLedger(control string) ([]ledgerEntry, error) {
	body, err := os.ReadFile(filepath.Join(control, LedgerFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", LedgerFile, err)
	}
	var ledger []ledgerEntry
	if err := json.Unmarshal(body, &ledger); err != nil {
		return nil, fmt.Errorf("read %s: %w", LedgerFile, err)
	}
	for index, entry := range ledger {
		if entry.Task != index+1 {
			return nil, fmt.Errorf("%s does not list tasks 1, 2, 3 in order", LedgerFile)
		}
	}
	return ledger, nil
}

func writeLedger(control string, filed []filedIssue) error {
	ledger := make([]ledgerEntry, len(filed))
	for index, issue := range filed {
		ledger[index] = ledgerEntry{
			Task: issue.Task.Number, PlanTitle: issue.PlanTitle, Title: issue.Task.Title, BlockedBy: issue.Task.BlockedBy, WaitsOn: issue.Task.WaitsOn,
			Number: issue.Number, ID: issue.ID, URL: issue.URL, Existed: issue.Existed,
		}
	}
	body, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(control, LedgerFile), append(body, '\n'), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", LedgerFile, err)
	}
	return nil
}

// checkLedger says whether the plan still has the tasks earlier batches
// filed, as they were filed.
func checkLedger(ledger []ledgerEntry, tasks []Task) error {
	if len(ledger) > len(tasks) {
		return fmt.Errorf("%d tasks are filed, but the plan now has %d: a later batch must keep the filed tasks", len(ledger), len(tasks))
	}
	for index, entry := range ledger {
		if tasks[index].Title != entry.PlanTitle {
			return fmt.Errorf("task %d is filed as #%d %q, but the plan now calls it %q: a later batch must keep the filed tasks as they are", entry.Task, entry.Number, entry.PlanTitle, tasks[index].Title)
		}
	}
	return nil
}

// batchOf splits a plan's tasks for filing: the tasks earlier batches
// filed, as their issues, and the tasks to file now. Without batch, every
// task is filed now.
func batchOf(control string, batched bool, tasks []Task) ([]filedIssue, []Task, error) {
	if !batched {
		return nil, tasks, nil
	}
	batch, err := readBatch(control)
	if err != nil {
		return nil, nil, err
	}
	ledger, err := readLedger(control)
	if err != nil {
		return nil, nil, err
	}
	if err := checkLedger(ledger, tasks); err != nil {
		return nil, nil, err
	}
	if batch.First != len(ledger)+1 || batch.First > len(tasks) {
		return nil, nil, fmt.Errorf("%s starts at task %d, but %d of the plan's %d tasks are filed", BatchFile, batch.First, len(ledger), len(tasks))
	}
	filed := make([]filedIssue, len(ledger))
	for index, entry := range ledger {
		filed[index] = filedIssue{
			Task:      Task{Number: entry.Task, Title: entry.Title, BlockedBy: entry.BlockedBy, WaitsOn: entry.WaitsOn},
			PlanTitle: entry.PlanTitle,
			Number:    entry.Number, ID: entry.ID, URL: entry.URL, Existed: entry.Existed, Linked: true, Earlier: true,
		}
	}
	return filed, tasks[batch.First-1 : batch.last(len(tasks))], nil
}

// finishBatch keeps what this batch filed for the next, and hands the
// pipeline's loop how many tasks are left as the remaining output.
func finishBatch(control, output string, filed []filedIssue, total int) error {
	if err := writeLedger(control, filed); err != nil {
		return err
	}
	return appendOutput(output, "remaining", fmt.Sprint(total-len(filed)))
}

func appendOutput(output, name, value string) error {
	if output == "" {
		return nil
	}
	file, err := os.OpenFile(output, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("write the %s output: %w", name, err)
	}
	_, err = fmt.Fprintf(file, "%s=%s\n", name, strings.TrimSpace(value))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write the %s output: %w", name, err)
	}
	return nil
}
