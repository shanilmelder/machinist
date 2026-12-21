package ship

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/owainlewis/machinist/internal/protocol"
)

// PlanSummaryFile is what a person reads at a plan's gate: the plan itself
// when a gate can show it whole, or else its index.
const PlanSummaryFile = "plan-summary.md"

// SummarizePlan checks plan.md in the control directory and writes
// plan-summary.md for the plan's gate. A gate shows at most
// protocol.MaxControlFileBytes, and a plan of a whole backlog is larger: then
// the summary is the plan's introduction and each task's title and blockers,
// and plan.md, kept by the pipeline, is filed as written. A plan that would
// not file fails here, before anyone is asked to approve it, and so does a
// task that leaves out a section of the issue template the planner was given.
//
// With batched, the tasks a later batch's planner wrote to batch-plan.md go
// into plan.md first, and the summary is the batch machinist plan-batch chose: the
// plan's introduction, the batch's tasks in full, and the titles of the
// tasks before and after it.
//
// While teams are on, each task is for the team its "Team:" line names, or
// else the plan's team, and a task for no team's label fails here. The gate
// says which tasks are each team's, and the plan_teams output in output
// lists the teams of the tasks it shows, a person of each of which approves.
func SummarizePlan(control string, batched bool, teams PlanTeams, output string, log io.Writer) error {
	if batched {
		if err := mergeBatchPlan(control, log); err != nil {
			return err
		}
	}
	body, err := os.ReadFile(filepath.Join(control, PlanFile))
	if err != nil {
		return fmt.Errorf("read the plan: %w", err)
	}
	plan := strings.ReplaceAll(string(body), "\r\n", "\n")
	tasks, err := parsePlan(plan, planLimit(batched))
	if err != nil {
		return fmt.Errorf("%s: %w", PlanFile, err)
	}
	if err := teams.resolve(tasks); err != nil {
		return fmt.Errorf("%s: %w", PlanFile, err)
	}
	summary := strings.TrimSpace(plan) + "\n"
	shown := tasks
	if !batched {
		if err := checkTemplateSections(control, tasks); err != nil {
			return err
		}
	} else {
		filed, batch, err := batchOf(control, true, tasks)
		if err != nil {
			return err
		}
		if err := checkTemplateSections(control, batch); err != nil {
			return err
		}
		shown = batch
		summary = batchSummary(plan, tasks, len(filed), len(batch), protocol.MaxControlFileBytes-len(teamsLine(batch))-2)
		fmt.Fprintf(log, "This batch is tasks %d to %d of the plan's %d\n", len(filed)+1, len(filed)+len(batch), len(tasks))
	}
	line := teamsLine(shown)
	if !batched && len(summary)+len(line)+2 > protocol.MaxControlFileBytes {
		summary = planIndex(plan, tasks, protocol.MaxControlFileBytes-len(line)-2)
		fmt.Fprintf(log, "The plan is %d KiB, more than a gate shows, so its gate shows the %d tasks by title\n", len(plan)>>10, len(tasks))
	}
	if line != "" {
		summary = line + "\n\n" + summary
		fmt.Fprintln(log, line)
	}
	if teams.On() {
		if err := appendOutput(output, protocol.PlanTeamsOutput, protocol.FormatPlanTeams(teamsOf(shown))); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(control, PlanSummaryFile), []byte(summary), 0o600); err != nil {
		return fmt.Errorf("write the plan's summary: %w", err)
	}
	fmt.Fprintf(log, "The plan has %d tasks\n", len(tasks))
	return nil
}

// batchSummary is what a batch's gate shows: the plan's introduction, the
// count tasks after the first filed in full, and the titles of the rest, cut
// to fit in limit bytes.
func batchSummary(plan string, tasks []Task, filed, count int, limit int) string {
	var summary strings.Builder
	if intro := planIntro(plan); intro != "" {
		if len(intro) > limit/4 {
			intro = strings.ToValidUTF8(intro[:limit/4], "") + "…"
		}
		summary.WriteString(intro + "\n\n")
	}
	first, last := filed+1, filed+count
	fmt.Fprintf(&summary, "# This batch: tasks %d to %d of %d\n\n", first, last, len(tasks))
	if filed > 0 {
		fmt.Fprintf(&summary, "Tasks 1 to %d are filed already. ", filed)
	}
	if last < len(tasks) {
		fmt.Fprintf(&summary, "Tasks %d to %d come in later batches; their titles are at the end.", last+1, len(tasks))
	}
	summary.WriteString("\n\n")
	var later strings.Builder
	if last < len(tasks) {
		later.WriteString("# Later tasks\n\n")
		for _, task := range tasks[last:] {
			later.WriteString(taskIndexLine(task))
		}
	}
	const cut = "\n…the rest of this batch is in plan.md, and files as written.\n\n"
	for _, task := range tasks[first-1 : last] {
		text := fmt.Sprintf("## %d. %s\nBlocked by: %s\n%s\n%s\n\n", task.Number, task.Title, blockersText(task.BlockedBy), teamText(task), task.Body)
		if summary.Len()+len(text)+len(cut)+min(later.Len(), limit/4) > limit {
			// Too large to show whole: the batch's remaining tasks by title.
			summary.WriteString(cut)
			for _, rest := range tasks[task.Number-1 : last] {
				line := taskIndexLine(rest)
				if summary.Len()+len(line)+min(later.Len(), limit/4) > limit {
					break
				}
				summary.WriteString(line)
			}
			summary.WriteString("\n")
			break
		}
		summary.WriteString(text)
	}
	if room := limit - summary.Len(); later.Len() > room {
		text := later.String()
		end := strings.LastIndex(text[:max(room-32, 0)], "\n")
		summary.WriteString(text[:max(end+1, 0)] + "…\n")
	} else {
		summary.WriteString(later.String())
	}
	return strings.TrimRight(summary.String(), "\n") + "\n"
}

// planIntro is the plan's text above its first task.
func planIntro(plan string) string {
	var intro []string
	for line := range strings.Lines(plan) {
		if taskHeading.MatchString(strings.TrimRight(line, "\n")) {
			break
		}
		intro = append(intro, line)
	}
	return strings.TrimSpace(strings.Join(intro, ""))
}

// planIndex is the plan's introduction, the text above its first task, then
// one line a task, cut to fit in limit bytes.
func planIndex(plan string, tasks []Task, limit int) string {
	var index strings.Builder
	if text := planIntro(plan); text != "" {
		index.WriteString(text + "\n\n")
	}
	fmt.Fprintf(&index, "## Tasks\n\nThe whole plan is %d KiB, more than a gate shows, so here are its %d tasks by title. "+
		"Each is filed with the text the plan gives it.\n\n", len(plan)>>10, len(tasks))
	const tail = "\n…and %d more tasks.\n"
	for at, task := range tasks {
		line := taskIndexLine(task)
		if index.Len()+len(line)+len(tail)+8 > limit {
			fmt.Fprintf(&index, tail, len(tasks)-at)
			break
		}
		index.WriteString(line)
	}
	return index.String()
}

// taskIndexLine is a task by title, with what blocks it and its team.
func taskIndexLine(task Task) string {
	notes := "blocked by " + blockersText(task.BlockedBy)
	if len(task.WaitsOn) > 0 {
		notes += "; waits on " + strings.Join(hashed(task.WaitsOn), ", ")
	}
	if task.Team != "" {
		notes += "; team " + task.Team
	}
	if len(task.Tags) > 0 {
		notes += "; tags " + strings.Join(task.Tags, ", ")
	}
	return fmt.Sprintf("%d. %s (%s)\n", task.Number, task.Title, notes)
}

// teamText is a task's "Waits on:", "Team:" and "Tags:" lines, each ending in a newline,
// or nothing.
func teamText(task Task) string {
	text := ""
	if len(task.WaitsOn) > 0 {
		text += "Waits on: " + strings.Join(hashed(task.WaitsOn), ", ") + "\n"
	}
	if task.Team != "" {
		text += "Team: " + task.Team + "\n"
	}
	if len(task.Tags) > 0 {
		text += "Tags: " + strings.Join(task.Tags, ", ") + "\n"
	}
	return text
}

func blockersText(blockers []int) string {
	if len(blockers) == 0 {
		return "none"
	}
	parts := make([]string, len(blockers))
	for i, number := range blockers {
		parts[i] = fmt.Sprint(number)
	}
	return strings.Join(parts, ", ")
}

// maxMissingListed bounds how many tasks an error about missing template
// sections names.
const maxMissingListed = 10

// checkTemplateSections fails when any of tasks leaves out a section of the
// issue template the planner was given, issue-template.md, so a task that
// does not follow it fails before its gate rather than being approved and
// filed. With no issue-template.md, any text will do.
func checkTemplateSections(control string, tasks []Task) error {
	body, err := os.ReadFile(filepath.Join(control, IssueTemplateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", IssueTemplateFile, err)
	}
	template := IssueTemplate{Path: IssueTemplateFile, Sections: headings(string(body))}
	var problems []string
	count := 0
	for _, task := range tasks {
		missing := template.missingSections(task.Body)
		if len(missing) == 0 {
			continue
		}
		count++
		if len(problems) < maxMissingListed {
			problems = append(problems, fmt.Sprintf("task %d leaves out %s", task.Number, quoteAll(missing)))
		}
	}
	if count == 0 {
		return nil
	}
	if count > len(problems) {
		problems = append(problems, fmt.Sprintf("and %d more", count-len(problems)))
	}
	return fmt.Errorf("%d %s not follow %s: %s; plan %s again", count, plural(count, "task does", "tasks do"), IssueTemplateFile, strings.Join(problems, "; "), plural(count, "it", "them"))
}
