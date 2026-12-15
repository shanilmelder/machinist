package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/tickets"
)

// TestPausedJobStopsBetweenStepsAndResumesOnAnotherRunner pauses a job while
// its first runner works, lets that runner stop before the next step, and
// resumes the job on a fresh workspace from that step.
func TestPausedJobStopsBetweenStepsAndResumesOnAnotherRunner(t *testing.T) {
	bare := filepath.Join(t.TempDir(), "remote.git")
	seed := t.TempDir()
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + t.TempDir(),
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=tester",
			"GIT_AUTHOR_EMAIL=tester@example.test",
			"GIT_COMMITTER_NAME=tester",
			"GIT_COMMITTER_EMAIL=tester@example.test",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit(filepath.Dir(bare), "init", "--bare", "--initial-branch=main", bare)
	runGit(seed, "init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(seed, "add", "README.md")
	runGit(seed, "commit", "-m", "Initial")
	runGit(seed, "remote", "add", "origin", bare)
	runGit(seed, "push", "-u", "origin", "main")

	checkout := `git clone --quiet '` + bare + `' . && (git switch "$MACHINIST_BRANCH" 2>/dev/null || git switch -c "$MACHINIST_BRANCH")`
	fac := &factory.Factory{Presets: map[string]factory.Preset{
		"feature": {
			Name:    "feature",
			Timeout: time.Hour,
			Steps: []runner.Step{
				{Name: "checkout", Run: checkout},
				{Name: "plan", Run: `
echo "planned on runner-a" > plan.txt
git add plan.txt
git commit -m "Plan"
`},
				{Name: "implement", Run: `
grep -q "planned on runner-a" plan.txt
printf 'Implemented after resume.\n' > "$MACHINIST_DIR/result.md"
`},
			},
		},
	}}

	store, err := tickets.Open(filepath.Join(t.TempDir(), "machinist.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })
	e := New(Options{Store: store, Factory: fac, RunTimeout: time.Hour, Handle: "bot"})
	e.now = func() time.Time { return now }

	tk, _, err := store.CreateTicket(t.Context(), tickets.NewTicket{
		Source: "api", Repo: "owner/repo", Title: "Add feature", Body: "Build it",
		Agent: "feature", CreatedBy: "alice", SourceKey: "api:pause:1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	req1, err := e.Assign(t.Context(), "runner-a", tickets.RunnerOwner{}, []string{protocol.StepsHarness}, nil, false, nil, nil)
	if err != nil || req1 == nil {
		t.Fatalf("Assign(runner-a) = (%+v, %v)", req1, err)
	}

	// Someone pauses the job while it runs; the runner hears it on its
	// next heartbeat.
	if _, err := store.Pause(t.Context(), tk.ID, "alice"); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	signal, err := e.Heartbeat(t.Context(), req1.RunID)
	if err != nil || !signal.Pause {
		t.Fatalf("Heartbeat = (%+v, %v), want pause", signal, err)
	}
	// The pause arrives while plan runs, so implement never starts.
	stepsAsked := 0
	req1.PauseRequested = func() bool {
		stepsAsked++
		return stepsAsked > 1
	}
	wsA, err := runner.PrepareWorkspace(runner.WorkspaceOptions{
		Request: *req1, Root: t.TempDir(), GitHubToken: "tok",
		Environment: []string{"PATH=" + os.Getenv("PATH")}, Home: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	resA := runner.RunSteps(t.Context(), *req1, wsA, t.TempDir())
	if resA.State != runner.StatePaused || resA.PausedStep != "implement" || resA.Checkpoint == nil {
		t.Fatalf("resA = %+v", resA)
	}
	now = now.Add(10 * time.Minute)
	if err := e.Complete(t.Context(), req1.RunID, protocol.Completion{
		State:      string(resA.State),
		PausedStep: resA.PausedStep,
		Checkpoint: resA.Checkpoint,
		Stages:     resA.Stages,
	}); err != nil {
		t.Fatalf("Complete(paused): %v", err)
	}
	paused, err := store.Ticket(t.Context(), tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if paused.State != tickets.StatePaused {
		t.Fatalf("state = %q, want paused", paused.State)
	}
	// The ten minutes the run ran come off its hour.
	if paused.RemainingTimeoutMillis == nil || *paused.RemainingTimeoutMillis != (50*time.Minute).Milliseconds() {
		t.Fatalf("remaining timeout = %v, want 50m", paused.RemainingTimeoutMillis)
	}
	if message, err := store.LatestMessage(t.Context(), tk.ID); err != nil || message != "Paused before step implement." {
		t.Fatalf("LatestMessage = (%q, %v)", message, err)
	}

	// A paused job gets no run, however long it waits.
	now = now.Add(3 * time.Hour)
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if req, err := e.Assign(t.Context(), "runner-b", tickets.RunnerOwner{}, []string{protocol.StepsHarness}, nil, false, nil, nil); err != nil || req != nil {
		t.Fatalf("Assign while paused = (%+v, %v), want nothing", req, err)
	}

	if _, err := store.Resume(t.Context(), tk.ID, "alice"); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	req2, err := e.Assign(t.Context(), "runner-b", tickets.RunnerOwner{}, []string{protocol.StepsHarness}, nil, false, nil, nil)
	if err != nil || req2 == nil {
		t.Fatalf("Assign(runner-b) = (%+v, %v)", req2, err)
	}
	if req2.ResumeFromStep != "implement" || req2.Checkpoint == nil {
		t.Fatalf("req2 resume = (%q, %+v)", req2.ResumeFromStep, req2.Checkpoint)
	}
	if req2.TimeoutMillis != (50 * time.Minute).Milliseconds() {
		t.Fatalf("req2.TimeoutMillis = %d, want the 50m left", req2.TimeoutMillis)
	}
	wsB, err := runner.PrepareWorkspace(runner.WorkspaceOptions{
		Request: *req2, Root: t.TempDir(), GitHubToken: "tok",
		Environment: []string{"PATH=" + os.Getenv("PATH")}, Home: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	resB := runner.RunSteps(t.Context(), *req2, wsB, t.TempDir())
	if resB.State != runner.StateSucceeded || resB.Report == nil || !strings.Contains(resB.Report.Summary, "Implemented after resume.") {
		t.Fatalf("resB = %+v", resB)
	}
	if err := e.Complete(t.Context(), req2.RunID, protocol.Completion{State: string(resB.State), Report: resB.Report, Stages: resB.Stages}); err != nil {
		t.Fatalf("Complete(succeeded): %v", err)
	}
	final, err := store.Ticket(t.Context(), tk.ID)
	if err != nil || final.State != tickets.StateDone {
		t.Fatalf("final = (%q, %v), want done", final.State, err)
	}
}

func TestPausedCompletionWithoutCheckpointFails(t *testing.T) {
	store, err := tickets.Open(filepath.Join(t.TempDir(), "machinist.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	fac := &factory.Factory{Presets: map[string]factory.Preset{
		"feature": {Name: "feature", Steps: []runner.Step{{Name: "work", Run: "true"}}},
	}}
	e := New(Options{Store: store, Factory: fac, RunTimeout: time.Hour, Handle: "bot"})
	tk, _, err := store.CreateTicket(t.Context(), tickets.NewTicket{
		Source: "api", Repo: "owner/repo", Title: "T", Body: "B",
		Agent: "feature", CreatedBy: "alice", SourceKey: "api:pause:2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	req, err := e.Assign(t.Context(), "runner-a", tickets.RunnerOwner{}, []string{protocol.StepsHarness}, nil, false, nil, nil)
	if err != nil || req == nil {
		t.Fatalf("Assign = (%+v, %v)", req, err)
	}
	if err := e.Complete(t.Context(), req.RunID, protocol.Completion{State: tickets.RunPaused, PausedStep: "work"}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	got, err := store.Ticket(t.Context(), tk.ID)
	if err != nil || got.State != tickets.StateFailed {
		t.Fatalf("state = (%q, %v), want failed", got.State, err)
	}
}
