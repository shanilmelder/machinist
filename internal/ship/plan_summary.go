package ship

import (
	"fmt"
	"io"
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
// not file fails here, before anyone is asked to approve it.
func SummarizePlan(control string, log io.Writer) error {
	body, err := os.ReadFile(filepath.Join(control, PlanFile))
	if err != nil {
		return fmt.Errorf("read the plan: %w", err)
	}
	plan := strings.ReplaceAll(string(body), "\r\n", "\n")
	tasks, err := ParsePlan(plan)
	if err != nil {
		return fmt.Errorf("%s: %w", PlanFile, err)
	}
	summary := strings.TrimSpace(plan) + "\n"
	if len(summary) > protocol.MaxControlFileBytes {
		summary = planIndex(plan, tasks, protocol.MaxControlFileBytes)
		fmt.Fprintf(log, "The plan is %d KiB, more than a gate shows, so its gate shows the %d tasks by title\n", len(plan)>>10, len(tasks))
	}
	if err := os.WriteFile(filepath.Join(control, PlanSummaryFile), []byte(summary), 0o600); err != nil {
		return fmt.Errorf("write the plan's summary: %w", err)
	}
	fmt.Fprintf(log, "The plan has %d tasks\n", len(tasks))
	return nil
}

// planIndex is the plan's introduction, the text above its first task, then
// one line a task, cut to fit in limit bytes.
func planIndex(plan string, tasks []Task, limit int) string {
	var intro []string
	for line := range strings.Lines(plan) {
		if taskHeading.MatchString(strings.TrimRight(line, "\n")) {
			break
		}
		intro = append(intro, line)
	}
	var index strings.Builder
	if text := strings.TrimSpace(strings.Join(intro, "")); text != "" {
		index.WriteString(text + "\n\n")
	}
	fmt.Fprintf(&index, "## Tasks\n\nThe whole plan is %d KiB, more than a gate shows, so here are its %d tasks by title. "+
		"Each is filed with the text the plan gives it.\n\n", len(plan)>>10, len(tasks))
	const tail = "\n…and %d more tasks.\n"
	for at, task := range tasks {
		line := fmt.Sprintf("%d. %s (blocked by %s)\n", task.Number, task.Title, blockersText(task.BlockedBy))
		if index.Len()+len(line)+len(tail)+8 > limit {
			fmt.Fprintf(&index, tail, len(tasks)-at)
			break
		}
		index.WriteString(line)
	}
	return index.String()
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
