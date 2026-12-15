package controlplane

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/tickets"
)

func TestRunAPIPausesARunningJobAtItsNextStepAndResumesIt(t *testing.T) {
	f := newFixture(t)
	run := f.queueRun(t)
	queued, err := f.store.Run(t.Context(), run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	ticketID := queued.TicketID

	// A read-only token cannot pause.
	readToken := f.newScopedToken(t, "watcher", tickets.ScopeRead)
	if response, body := f.call(t, http.MethodPost, "/machinist/jobs/"+ticketID+"/pause", readToken, nil); response.StatusCode != http.StatusForbidden {
		t.Fatalf("pause with read token = %d: %s", response.StatusCode, body)
	}

	response, body := f.call(t, http.MethodPost, "/machinist/jobs/"+ticketID+"/pause", f.token, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("pause = %d: %s", response.StatusCode, body)
	}
	if pausing := decodeJob(t, body); pausing.State != JobRunning || !pausing.Pausing {
		t.Fatalf("pausing job = %+v", pausing)
	}

	var beat protocol.HeartbeatResponse
	response, body = f.call(t, http.MethodPost, "/api/v1/runs/"+run.RunID+"/heartbeat", f.token, struct{}{})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat = %d: %s", response.StatusCode, body)
	}
	if err := json.Unmarshal(body, &beat); err != nil {
		t.Fatal(err)
	}
	if !beat.Pause || beat.Cancel {
		t.Fatalf("heartbeat = %+v, want pause", beat)
	}

	completion := protocol.Completion{
		State:      tickets.RunPaused,
		PausedStep: "work",
		Checkpoint: &protocol.Checkpoint{FailedStep: "work", HeadSHA: "deadbeef", BaseRef: "origin/main"},
	}
	if response, body := f.call(t, http.MethodPost, "/api/v1/runs/"+run.RunID+"/complete", f.token, completion); response.StatusCode != http.StatusNoContent {
		t.Fatalf("complete = %d: %s", response.StatusCode, body)
	}
	if paused := f.getJob(t, ticketID); paused.State != JobPaused || paused.Pausing {
		t.Fatalf("paused job = %+v", paused)
	}
	// Pausing twice, or rerunning while paused, conflicts.
	if response, body := f.call(t, http.MethodPost, "/machinist/jobs/"+ticketID+"/pause", f.token, nil); response.StatusCode != http.StatusConflict {
		t.Fatalf("pause paused = %d: %s", response.StatusCode, body)
	}
	if response, body := f.call(t, http.MethodPost, "/machinist/jobs/"+ticketID+"/rerun", f.token, nil); response.StatusCode != http.StatusConflict {
		t.Fatalf("rerun paused = %d: %s", response.StatusCode, body)
	}

	response, body = f.call(t, http.MethodPost, "/api/v1/tickets/"+ticketID+"/resume", f.token, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("resume = %d: %s", response.StatusCode, body)
	}
	if err := f.server.engine.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	response, body = f.call(t, http.MethodPost, "/api/v1/runners/poll", f.token, protocol.PollRequest{Harnesses: []string{protocol.StepsHarness}})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("poll = %d: %s", response.StatusCode, body)
	}
	var resumed runner.RunRequest
	if err := json.Unmarshal(body, &resumed); err != nil {
		t.Fatal(err)
	}
	if resumed.ResumeFromStep != "work" || resumed.Checkpoint == nil || resumed.Checkpoint.HeadSHA != "deadbeef" {
		t.Fatalf("resumed run = %+v", resumed)
	}
	if response, body := f.call(t, http.MethodPost, "/machinist/jobs/"+ticketID+"/resume", f.token, nil); response.StatusCode != http.StatusConflict {
		t.Fatalf("resume working = %d: %s", response.StatusCode, body)
	}
}

func TestMCPPauseAndResumeJob(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	botToken := f.newScopedToken(t, "grokbot", tickets.ScopeRun)
	created := decodeMCPToolJSON[mcpRunJobResult](t, f.mcpTool(t, botToken, "run_job", map[string]any{"repo": "owner/repo", "prompt": "Pause me"}))

	paused := decodeMCPToolJSON[mcpJobDetail](t, f.mcpTool(t, botToken, "pause_job", map[string]any{"id": created.ID}))
	if paused.State != JobPaused || !strings.Contains(paused.LatestMessage, "Paused by grokbot") {
		t.Fatalf("paused = %+v", paused)
	}
	again := f.mcpTool(t, botToken, "pause_job", map[string]any{"id": created.ID})
	if !again.IsError || !strings.Contains(again.Content[0].Text, "not queued or running") {
		t.Fatalf("pause paused = %+v", again)
	}
	listed := f.mcpTool(t, botToken, "list_jobs", map[string]any{"state": "paused"})
	if listed.IsError || !strings.Contains(listed.Content[0].Text, created.ID) {
		t.Fatalf("list paused = %+v", listed)
	}

	resumed := decodeMCPToolJSON[mcpJobDetail](t, f.mcpTool(t, botToken, "resume_job", map[string]any{"id": created.ID}))
	if resumed.State != JobQueued || !strings.Contains(resumed.LatestMessage, "Resumed by grokbot") {
		t.Fatalf("resumed = %+v", resumed)
	}
	notPaused := f.mcpTool(t, botToken, "resume_job", map[string]any{"id": created.ID})
	if !notPaused.IsError || !strings.Contains(notPaused.Content[0].Text, "is not paused") {
		t.Fatalf("resume working = %+v", notPaused)
	}
	missing := f.mcpTool(t, botToken, "pause_job", map[string]any{"id": "t_missing"})
	if !missing.IsError || !strings.Contains(missing.Content[0].Text, "not found") {
		t.Fatalf("pause missing = %+v", missing)
	}
}
