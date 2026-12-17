package ship

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
)

func summarize(t *testing.T, plan string) (string, error) {
	t.Helper()
	control := t.TempDir()
	if err := os.WriteFile(filepath.Join(control, PlanFile), []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SummarizePlan(control, false, PlanTeams{}, "", io.Discard); err != nil {
		return "", err
	}
	summary, err := os.ReadFile(filepath.Join(control, PlanSummaryFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(summary), nil
}

func TestAPlanThatFitsIsItsOwnSummary(t *testing.T) {
	summary, err := summarize(t, testPlan)
	if err != nil {
		t.Fatal(err)
	}
	if summary != strings.TrimSpace(testPlan)+"\n" {
		t.Fatalf("summary = %q", summary)
	}
}

// A whole backlog is larger than a gate shows: its gate shows the
// introduction and each task by title, and still fits.
func TestALargePlanIsSummarizedByTitle(t *testing.T) {
	var plan strings.Builder
	plan.WriteString("# Plan: TiqView\n\nThe whole backlog. Decide on RS-1 first.\n\n")
	detail := strings.Repeat("Acceptance criteria and the files to change. ", 60)
	for number := 1; number <= protocol.MaxFiledIssues; number++ {
		blockedBy := "none"
		if number > 1 {
			blockedBy = fmt.Sprint(number - 1)
		}
		fmt.Fprintf(&plan, "## %d. Build part %d\nBlocked by: %s\n%s\n\n", number, number, blockedBy, detail)
	}
	if plan.Len() <= protocol.MaxControlFileBytes {
		t.Fatalf("the plan is only %d bytes", plan.Len())
	}
	summary, err := summarize(t, plan.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(summary) > protocol.MaxControlFileBytes {
		t.Fatalf("the summary is %d bytes", len(summary))
	}
	for _, want := range []string{"Decide on RS-1 first.", "1. Build part 1 (blocked by none)", fmt.Sprintf("%d. Build part %d (blocked by %d)", protocol.MaxFiledIssues, protocol.MaxFiledIssues, protocol.MaxFiledIssues-1)} {
		if !strings.Contains(summary, want) {
			t.Errorf("the summary leaves out %q", want)
		}
	}
	if strings.Contains(summary, "Acceptance criteria") {
		t.Error("the summary holds the tasks' text")
	}
}

func TestAnIndexTooLongForTheGateIsCut(t *testing.T) {
	tasks := make([]Task, 50)
	for i := range tasks {
		tasks[i] = Task{Number: i + 1, Title: strings.Repeat("x", 200)}
	}
	index := planIndex("# Plan\n", tasks, 4096)
	if len(index) > 4096 || !strings.Contains(index, "more tasks.") {
		t.Fatalf("index is %d bytes: %q", len(index), index[len(index)-40:])
	}
}

// A plan that would not file fails before anyone is asked to approve it.
func TestAPlanThatWouldNotFileFailsBeforeItsGate(t *testing.T) {
	if _, err := summarize(t, "# Plan\n\n## 1. First\nBlocked by: 2\nDo it.\n"); err == nil || !strings.Contains(err.Error(), "plan.md") {
		t.Fatalf("err = %v", err)
	}
}
