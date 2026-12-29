import assert from "node:assert/strict";
import test from "node:test";
import { executionDuration, gateDecisionNote, groupExecutions, latestAction, noStepsNote, outputLimit, pipeline, pollEvents, runHold, runSpend, spend, stepKey, stepTime, steps, stitchExecution } from "./step-log.js";

const output = (text, stream = "stdout") => ({ type: "process.output", stream, encoding: "base64", data: Buffer.from(text).toString("base64") });
const started = name => ({ type: "step.started", message: `name=${name}`, time: "2026-11-17T21:24:57Z" });

test("each step keeps what it printed", () => {
  const events = [started("checkout"), output("Switched to a new branch\n", "stderr"), started("test"), output("ok  pkg\n"), output("PASS\n")];
  const stages = [{ name: "checkout", state: "succeeded", duration_millis: 5088 }, { name: "test", state: "failed", duration_millis: 900, error: "command exited with status 1" }, { name: "publish", state: "skipped" }];
  assert.deepEqual(steps(events, stages, "failed").map(({ name, output, state, error }) => ({ name, output, state, error })), [
    { name: "checkout", output: "Switched to a new branch\n", state: "succeeded", error: "" },
    { name: "test", output: "ok  pkg\nPASS\n", state: "failed", error: "command exited with status 1" },
    { name: "publish", output: "", state: "skipped", error: "" },
  ]);
});

test("a run from before the steps runner keeps its stage output", () => {
  const events = [{ type: "stage.started", message: "name=unit tests kind=script" }, output("ok\n"), { type: "stage.started", message: "name=agent kind=agent" }, output("{}")];
  const stages = [{ name: "unit tests", kind: "script", state: "succeeded" }, { name: "agent", kind: "agent", state: "succeeded" }];
  assert.deepEqual(steps(events, stages, "succeeded").map(step => [step.name, step.output]), [["unit tests", "ok\n"], ["agent", "{}"]]);
});

test("while a run is going its last step is the one running", () => {
  const result = steps([started("checkout"), started("plan"), output("thinking")], [], "running");
  assert.deepEqual(result.map(step => [step.name, step.state]), [["checkout", "succeeded"], ["plan", "running"]]);
});

test("a step keeps the end of long output", () => {
  const [step] = steps([started("test"), output("a".repeat(outputLimit)), output("the failure")], [], "running");
  assert.equal(step.output.length, outputLimit);
  assert.ok(step.output.endsWith("the failure"));
});

test("a multibyte character split across chunks decodes whole", () => {
  const bytes = Buffer.from("é");
  const events = [started("plan"), { type: "process.output", encoding: "base64", data: bytes.subarray(0, 1).toString("base64") }, { type: "process.output", encoding: "base64", data: bytes.subarray(1).toString("base64") }];
  assert.equal(steps(events, [], "running")[0].output, "é");
});

test("events stop being polled once a run has ended", () => {
  assert.equal(pollEvents({ status: "running" }), true);
  assert.equal(pollEvents({ status: "queued" }), true);
  assert.equal(pollEvents({ status: "succeeded", ended_at: "x" }), false);
  assert.equal(pollEvents({ status: "cancelled" }), true);
  assert.equal(pollEvents({ status: "cancelled", ended_at: "x" }), false);
});

test("the pipeline shows every preset step, and the ones not reached yet", async () => {
  const { pipeline } = await import("./step-log.js");
  const ran = [{ name: "checkout", state: "succeeded" }, { name: "plan", state: "running" }];
  assert.deepEqual(pipeline(["checkout", "plan", "test"], ran, "running").map(step => [step.name, step.state]), [["checkout", "succeeded"], ["plan", "running"], ["test", "pending"]]);
  assert.deepEqual(pipeline(["checkout", "plan", "test"], [], "").map(step => step.state), ["pending", "pending", "pending"]);
  assert.deepEqual(pipeline(["checkout", "test"], [{ name: "checkout", state: "failed" }], "failed").map(step => step.state), ["failed", "skipped"]);
  assert.deepEqual(pipeline(["new"], [{ name: "old", state: "succeeded" }], "succeeded").map(step => step.name), ["old"]);
});

test("the latest action is the last line agent-log marked as one", () => {
  assert.equal(latestAction("Claude Code started\n▸ Read go.mod\nThinking it over\n▸ Run go test ./...\nok\n"), "Run go test ./...");
  assert.equal(latestAction("plain output\n"), "");
  assert.equal(latestAction(), "");
});

test("a running step counts up from when it started, and an ended one shows how long it took", () => {
  const start = Date.parse("2026-11-19T15:00:00Z");
  assert.equal(stepTime({ state: "running", started_at: "2026-11-19T15:00:00Z" }, start + 192000), "3m 12s");
  assert.equal(stepTime({ state: "succeeded", started_at: "2026-11-19T15:00:00Z", duration_millis: 45000 }, start + 999999), "45s");
  assert.equal(stepTime({ state: "waiting", duration_millis: 0 }, start + 999999), "");
  assert.equal(stepTime({ state: "pending" }), "");
});

test("pipeline names each step's agents, from the run once it ran and the preset before", () => {
  const review = { name: "review", harness: "agy", model: "gemini-4-neon-high" };
  const implement = { name: "implement", harness: "claude" };
  const preset = [{ name: "checkout", agents: [] }, { name: "implement", agents: [implement] }, { name: "review", agents: [review] }];
  const ran = [{ name: "checkout", state: "succeeded", agents: [] }, { name: "implement", state: "succeeded", agents: [{ ...implement, model: "opus" }] }];
  assert.deepEqual(pipeline(preset, ran, "running").map(step => step.agents), [[], [{ ...implement, model: "opus" }], [review]]);
  assert.deepEqual(steps([], [{ name: "review", state: "succeeded", agents: [review] }], "succeeded")[0].agents, [review]);
  const going = steps([{ type: "stage.started", message: "name=implement kind=agent" }, { type: "stage.started", message: "name=review kind=agent" }], [], "running");
  assert.deepEqual(pipeline(preset, going, "running").map(step => step.agents), [[], [implement], [review]]);
  // A step that ran and called no agent, such as one that skipped a branch, shows none.
  assert.deepEqual(pipeline(preset, [{ name: "checkout", state: "succeeded" }, { name: "implement", state: "succeeded", agents: [] }, { name: "review", state: "failed", agents: [] }], "failed").map(step => step.agents), [[], [], []]);
});

test("spend never shows an unreported cost as free", () => {
  assert.equal(spend({ tokens: 394651, cost: 0.42 }), "395k tokens · $0.42");
  assert.equal(spend({ tokens: 524789, cost_unknown: true }), "525k tokens · cost not reported");
  assert.equal(spend({ tokens: 60000, cost: 0.2, cost_unknown: true }), "60k tokens · $0.20+");
  assert.equal(spend({}), "");
  const stages = [{ name: "checkout" }, { name: "implement", tokens: 394651, cost: 0.42 }, { name: "review", tokens: 524789, cost_unknown: true }, { name: "publish", tokens: 159671, cost: 0.26 }];
  assert.equal(runSpend(stages), "1.1M tokens · $0.68+");
  assert.equal(runSpend([{ name: "review", tokens: 10, cost_unknown: true }]), "10 tokens · cost not reported");
  assert.equal(runSpend([]), "");
  const [review] = steps([], [{ name: "review", state: "succeeded", tokens: 10, cost_unknown: true }], "succeeded");
  assert.equal(review.cost_unknown, true);
  assert.equal(review.tokens, 10);
});

test("a run with no steps says why, and never waits forever on a finished run", () => {
  assert.equal(noStepsNote("queued", false), "No step has started.");
  assert.equal(noStepsNote("running", false), "Loading steps");
  assert.equal(noStepsNote("running", true), "No step has started.");
  assert.equal(noStepsNote("failed", false), "Loading steps");
  assert.equal(noStepsNote("failed", true), "No steps ran.");
  assert.equal(noStepsNote("cancelled", true), "No steps ran.");
});

test("groupExecutions stitches gate-resumed runs into one attempt while keeping genuine retries separate", () => {
  // Single gate pause + continuation -> 1 execution.
  assert.deepEqual(
    groupExecutions([
      { id: "run_1", status: "waiting" },
      { id: "run_2", status: "succeeded", resume_from_step: "implement" },
    ]).map(g => [g.number, g.runs.map(r => r.id)]),
    [[1, ["run_1", "run_2"]]],
  );

  // Multi-gate preset -> 1 execution across all 3 runs.
  assert.deepEqual(
    groupExecutions([
      { id: "run_1", status: "waiting" },
      { id: "run_2", status: "waiting", resume_from_step: "implement" },
      { id: "run_3", status: "running", resume_from_step: "deploy" },
    ]).map(g => [g.number, g.runs.map(r => r.id)]),
    [[1, ["run_1", "run_2", "run_3"]]],
  );

  // Failed run + checkpoint retry -> 2 separate attempts.
  assert.deepEqual(
    groupExecutions([
      { id: "run_1", status: "failed" },
      { id: "run_2", status: "succeeded", resume_from_step: "review" },
    ]).map(g => [g.number, g.runs.map(r => r.id)]),
    [[1, ["run_1"]], [2, ["run_2"]]],
  );

  // Manual rerun / PR Steward requeue -> 2 separate attempts.
  assert.deepEqual(
    groupExecutions([
      { id: "run_1", status: "succeeded" },
      { id: "run_2", status: "running" },
    ]).map(g => [g.number, g.runs.map(r => r.id)]),
    [[1, ["run_1"]], [2, ["run_2"]]],
  );

  // Gate-resumed execution that fails, then retried from failed step -> Attempt 1 = [r1, r2], Attempt 2 = [r3].
  assert.deepEqual(
    groupExecutions([
      { id: "run_1", status: "waiting" },
      { id: "run_2", status: "failed", resume_from_step: "implement" },
      { id: "run_3", status: "succeeded", resume_from_step: "implement" },
    ]).map(g => [g.number, g.runs.map(r => r.id)]),
    [[1, ["run_1", "run_2"]], [2, ["run_3"]]],
  );

  // Denied gate followed by full Run again (no resume_from_step) -> 2 separate attempts.
  assert.deepEqual(
    groupExecutions([
      { id: "run_1", status: "waiting" },
      { id: "run_2", status: "running" },
    ]).map(g => [g.number, g.runs.map(r => r.id)]),
    [[1, ["run_1"]], [2, ["run_2"]]],
  );
});

test("stitchExecution merges gate-resumed steps, preserves pre-gate logs, and tucks resumed checkout into restore", () => {
  const run1 = {
    id: "run_1",
    status: "waiting",
    runner: "vm-1",
    started_at: "2026-11-29T10:00:00Z",
    ended_at: "2026-11-29T10:00:34Z",
    stages: [
      { name: "checkout", kind: "step", state: "succeeded", duration_millis: 4000 },
      { name: "plan", kind: "step", state: "succeeded", duration_millis: 30000, tokens: 12000, cost: 0.12 },
      { name: "approve-plan", kind: "gate", state: "waiting", duration_millis: 0 },
      { name: "implement", kind: "step", state: "skipped" },
      { name: "publish", kind: "step", state: "skipped" },
    ],
  };
  const run2 = {
    id: "run_2",
    status: "succeeded",
    runner: "vm-2",
    resume_from_step: "implement",
    started_at: "2026-11-29T12:00:00Z",
    ended_at: "2026-11-29T12:01:02Z",
    stages: [
      { name: "checkout", kind: "step", state: "succeeded", duration_millis: 2000 },
      { name: "plan", kind: "step", state: "skipped", outcome: "resumed" },
      { name: "approve-plan", kind: "gate", state: "skipped", outcome: "resumed" },
      { name: "implement", kind: "step", state: "succeeded", duration_millis: 50000, tokens: 30000, cost: 0.30 },
      { name: "publish", kind: "step", state: "succeeded", duration_millis: 10000 },
    ],
  };
  const eventsByRun = {
    run_1: [started("checkout"), output("original clone\n"), started("plan"), output("wrote spec\n")],
    run_2: [started("checkout"), output("Switched to a new branch 'machinist/t_1'\n"), started("implement"), output("implemented feature\n"), started("publish"), output("opened PR\n")],
  };
  const ticket = {
    state: "done",
    gate: { decision: "approved", decided_by: "alice", reason: "Looks solid" },
  };
  const entries = [
    { kind: "comment", author: "alice", body: 'Approved gate "approve-plan": Looks solid', created_at: "2026-11-29T11:59:55Z" },
  ];

  const stitched = stitchExecution([run1, run2], eventsByRun, { ticket, entries, isLatest: true });
  assert.equal(stitched.status, "succeeded");
  assert.equal(stitched.activeRestore, null);
  assert.deepEqual(
    stitched.list.map(s => [s.name, s.state, s.duration_millis ?? null]),
    [
      ["checkout", "succeeded", 4000],
      ["plan", "succeeded", 30000],
      ["approve-plan", "approved", 0],
      ["implement", "succeeded", 50000],
      ["publish", "succeeded", 10000],
    ],
  );
  assert.equal(stitched.list[0].output, "original clone\n", "step-1 checkout keeps original pre-gate logs");
  assert.equal(stitched.list[1].output, "wrote spec\n", "pre-gate step keeps original logs");
  assert.equal(stitched.list[2].decided_by, "alice");
  assert.equal(stitched.list[2].reason, "Looks solid");
  assert.equal(gateDecisionNote(stitched.list[2]), "by alice · Looks solid");
  assert.equal(stitched.list[2].restore.runner, "vm-2");
  assert.equal(stitched.list[2].restore.state, "succeeded");
  assert.equal(stitched.list[2].restore.duration_millis, 2000);
  assert.equal(stitched.list[2].restore.output, "Switched to a new branch 'machinist/t_1'\n");
  assert.equal(stitched.list[3].output, "implemented feature\n");
  // Active duration sums 34s + 62s = 1m 36s, excluding the 2h gate pause.
  assert.equal(executionDuration([run1, run2]), "1m 36s");
});

test("stitchExecution keeps step-1 checkout green while resumed checkout runs, and surfaces restore failure", () => {
  const run1 = {
    id: "run_1",
    status: "waiting",
    runner: "vm-1",
    stages: [
      { name: "checkout", kind: "step", state: "succeeded", duration_millis: 3000 },
      { name: "approve", kind: "gate", state: "waiting" },
      { name: "deploy", kind: "step", state: "skipped" },
    ],
  };

  // While resumed checkout is running: checkout stays succeeded, activeRestore is set, deploy is pending.
  const runningRun2 = { id: "run_2", status: "running", runner: "vm-2", resume_from_step: "deploy" };
  const restoring = stitchExecution(
    [run1, runningRun2],
    {
      run_1: [started("checkout"), output("initial clone\n")],
      run_2: [started("checkout"), output("Switched to a new branch\n")],
    },
    { ticket: { state: "working", gate: { decision: "approved", decided_by: "bob" } }, isLatest: true },
  );
  assert.equal(restoring.status, "running");
  assert.equal(restoring.list[0].state, "succeeded");
  assert.equal(restoring.list[0].output, "initial clone\n");
  assert.equal(restoring.list[1].state, "approved");
  assert.equal(restoring.list[2].state, "pending");
  assert.ok(restoring.activeRestore);
  assert.equal(restoring.activeRestore.state, "running");
  assert.equal(restoring.activeRestore.output, "Switched to a new branch\n");

  // If resumed checkout fails: restore records the failure while step-1 checkout stays green.
  const failedRun2 = {
    id: "run_2",
    status: "failed",
    runner: "vm-2",
    resume_from_step: "deploy",
    stages: [
      { name: "checkout", kind: "step", state: "failed", duration_millis: 1200, error: "git fetch failed" },
      { name: "approve", kind: "gate", state: "skipped", outcome: "resumed" },
      { name: "deploy", kind: "step", state: "skipped" },
    ],
  };
  const failed = stitchExecution(
    [run1, failedRun2],
    {
      run_1: [started("checkout"), output("initial clone\n")],
      run_2: [started("checkout"), output("fatal: could not read from remote\n")],
    },
    { ticket: { state: "failed", gate: { decision: "approved", decided_by: "bob" } }, isLatest: true },
  );
  assert.equal(failed.status, "failed");
  assert.equal(failed.list[0].state, "succeeded");
  assert.equal(failed.list[1].restore.state, "failed");
  assert.equal(failed.list[1].restore.error, "git fetch failed");
  assert.equal(failed.list[2].state, "skipped");
});

test("stitchExecution handles multi-gate presets and denied or timed-out gates", () => {
  const run1 = {
    id: "run_1",
    status: "waiting",
    ended_at: "2026-11-29T10:01:00Z",
    stages: [
      { name: "checkout", kind: "step", state: "succeeded", duration_millis: 2000 },
      { name: "gate1", kind: "gate", state: "waiting" },
      { name: "work", kind: "step", state: "skipped" },
      { name: "gate2", kind: "gate", state: "skipped" },
      { name: "ship", kind: "step", state: "skipped" },
    ],
  };
  const run2 = {
    id: "run_2",
    status: "waiting",
    resume_from_step: "work",
    started_at: "2026-11-29T10:05:00Z",
    ended_at: "2026-11-29T10:06:00Z",
    stages: [
      { name: "checkout", kind: "step", state: "succeeded", duration_millis: 1000 },
      { name: "gate1", kind: "gate", state: "skipped", outcome: "resumed" },
      { name: "work", kind: "step", state: "succeeded", duration_millis: 40000 },
      { name: "gate2", kind: "gate", state: "waiting" },
      { name: "ship", kind: "step", state: "skipped" },
    ],
  };
  const run3 = {
    id: "run_3",
    status: "succeeded",
    resume_from_step: "ship",
    started_at: "2026-11-29T10:10:00Z",
    ended_at: "2026-11-29T10:10:20Z",
    stages: [
      { name: "checkout", kind: "step", state: "succeeded", duration_millis: 1000 },
      { name: "gate1", kind: "gate", state: "skipped", outcome: "resumed" },
      { name: "work", kind: "step", state: "skipped", outcome: "resumed" },
      { name: "gate2", kind: "gate", state: "skipped", outcome: "resumed" },
      { name: "ship", kind: "step", state: "succeeded", duration_millis: 15000 },
    ],
  };
  const entries = [
    { kind: "comment", author: "alice", body: 'Approved gate "gate1": Plan looks good', created_at: "2026-11-29T10:04:50Z" },
    { kind: "comment", author: "bob", body: 'Approved gate "gate2".', created_at: "2026-11-29T10:09:50Z" },
  ];

  const multi = stitchExecution([run1, run2, run3], {}, { ticket: { state: "done", gate: { decision: "approved", decided_by: "bob" } }, entries, isLatest: true });
  assert.deepEqual(
    multi.list.map(s => [s.name, s.state, s.decided_by || "", s.reason || ""]),
    [
      ["checkout", "succeeded", "", ""],
      ["gate1", "approved", "alice", "Plan looks good"],
      ["work", "succeeded", "", ""],
      ["gate2", "approved", "bob", ""],
      ["ship", "succeeded", "", ""],
    ],
  );
  assert.ok(multi.list[1].restore && multi.list[3].restore, "each approved gate carries its restore detail");

  // Denied gate resolves to denied instead of stale waiting.
  const denied = stitchExecution([run1], {}, { ticket: { state: "cancelled", gate: { decision: "denied", decided_by: "carol", reason: "Not ready" } }, isLatest: true });
  assert.equal(denied.status, "denied");
  assert.equal(denied.list[1].state, "denied");
  assert.equal(denied.list[1].decided_by, "carol");
  assert.equal(denied.list[1].reason, "Not ready");
  assert.equal(denied.list[2].state, "skipped");

  // Timed-out gate resolves to timed_out.
  const timedOut = stitchExecution([run1], {}, { ticket: { state: "cancelled", gate: { decision: "timed_out" } }, isLatest: true });
  assert.equal(timedOut.status, "timed_out");
  assert.equal(timedOut.list[1].state, "timed_out");
  assert.equal(stepTime(timedOut.list[1]), "");
});

test("stitchExecution parses dotted denier names and keeps gate outcome entries scoped to their attempt window", () => {
  const attempt1 = {
    id: "run_1",
    status: "waiting",
    started_at: "2026-11-29T10:00:00Z",
    ended_at: "2026-11-29T10:01:00Z",
    stages: [
      { name: "checkout", kind: "step", state: "succeeded", duration_millis: 2000 },
      { name: "approve", kind: "gate", state: "waiting" },
      { name: "deploy", kind: "step", state: "skipped" },
    ],
  };

  // Dotted email denier with reason on a prior attempt.
  const deniedWithEmail = stitchExecution([attempt1], {}, {
    ticket: { state: "done" },
    entries: [
      { kind: "message", author: "machinist", body: "Denied by alice@example.com: Needs security review.", created_at: "2026-11-29T10:02:00Z" },
    ],
    isLatest: false,
    nextExecutionStartedAt: "2026-11-29T10:05:00Z",
  });
  assert.equal(deniedWithEmail.status, "denied");
  assert.equal(deniedWithEmail.list[1].state, "denied");
  assert.equal(deniedWithEmail.list[1].decided_by, "alice@example.com");
  assert.equal(deniedWithEmail.list[1].reason, "Needs security review.");

  // Dotted username denier without reason on a prior attempt.
  const deniedWithDottedUser = stitchExecution([attempt1], {}, {
    ticket: { state: "done" },
    entries: [
      { kind: "message", author: "machinist", body: "Denied by alice.smith.", created_at: "2026-11-29T10:02:00Z" },
    ],
    isLatest: false,
    nextExecutionStartedAt: "2026-11-29T10:05:00Z",
  });
  assert.equal(deniedWithDottedUser.status, "denied");
  assert.equal(deniedWithDottedUser.list[1].state, "denied");
  assert.equal(deniedWithDottedUser.list[1].decided_by, "alice.smith");
  assert.equal(deniedWithDottedUser.list[1].reason, "");

  // Attempt 1 was cancelled before Attempt 2 started; Attempt 2 was denied later.
  // Attempt 1 must not borrow Attempt 2's denial from outside its [ended_at, nextExecutionStartedAt] window.
  const cancelledBeforeRetry = stitchExecution([attempt1], {}, {
    ticket: { state: "cancelled", gate: { decision: "denied", decided_by: "bob", reason: "Second attempt rejected" } },
    entries: [
      { kind: "message", author: "machinist", body: "Denied by bob: Second attempt rejected", created_at: "2026-11-29T10:15:00Z" },
    ],
    isLatest: false,
    nextExecutionStartedAt: "2026-11-29T10:10:00Z",
  });
  assert.equal(cancelledBeforeRetry.status, "cancelled");
  assert.equal(cancelledBeforeRetry.list[1].state, "cancelled");
  assert.equal(cancelledBeforeRetry.list[1].decided_by, "");
  assert.equal(cancelledBeforeRetry.list[1].reason, "");
});

test("stitchExecution only marks approved waiting runs as queued/pending while ticket is working", () => {
  const waitingRun = {
    id: "run_1",
    status: "waiting",
    started_at: "2026-11-29T10:00:00Z",
    ended_at: "2026-11-29T10:01:00Z",
    stages: [
      { name: "checkout", kind: "step", state: "succeeded", duration_millis: 2000 },
      { name: "approve", kind: "gate", state: "waiting" },
      { name: "deploy", kind: "step", state: "skipped" },
    ],
  };

  const resuming = stitchExecution([waitingRun], {}, {
    ticket: { state: "working", gate: { decision: "approved", decided_by: "alice", reason: "Ship it" } },
    isLatest: true,
  });
  assert.equal(resuming.status, "queued");
  assert.equal(resuming.list[1].state, "approved");
  assert.equal(resuming.list[2].state, "pending");

  const cancelledAfterApproval = stitchExecution([waitingRun], {}, {
    ticket: { state: "cancelled", gate: { decision: "approved", decided_by: "alice", reason: "Ship it" } },
    isLatest: true,
  });
  assert.equal(cancelledAfterApproval.status, "cancelled");
  assert.equal(cancelledAfterApproval.list[1].state, "approved");
  assert.equal(cancelledAfterApproval.list[2].state, "skipped");
});

test("a stage carries its outputs and why it was skipped or went on", () => {
  const stages = [
    { name: "plan", state: "succeeded", outputs: { mode: "small" } },
    { name: "spec", state: "skipped", outcome: "condition_false", detail: "Skipped: steps.plan.outputs.mode == 'full' was false." },
    { name: "test", state: "failed", outcome: "continued", detail: "Failed, and continue_on_error let the run go on.", error: "exit 2" },
  ];
  const [plan, spec, check] = steps([started("plan"), started("test")], stages, "succeeded");
  assert.deepEqual(plan.outputs, { mode: "small" });
  assert.equal(plan.detail, "");
  assert.equal(spec.outcome, "condition_false");
  assert.match(spec.detail, /was false/);
  assert.equal(spec.outputs, null);
  assert.equal(check.outcome, "continued");
  assert.equal(check.error, "exit 2");
});

test("a group's branches keep their own output, though they print at once", () => {
  const branch = (name, text) => ({ ...output(text), step: name, group: "review" });
  const events = [
    started("plan"), output("planned\n"),
    { ...started("review"), step: "review" },
    { ...started("blind"), step: "blind", group: "review" },
    { ...started("edge"), step: "edge", group: "review" },
    branch("blind", "blind one\n"), branch("edge", "edge one\n"), branch("blind", "blind two\n"),
  ];
  const stages = [
    { name: "plan", kind: "step", state: "succeeded" },
    { name: "review", kind: "group", state: "succeeded" },
    { name: "blind", kind: "step", state: "succeeded", group: "review" },
    { name: "edge", kind: "step", state: "succeeded", group: "review" },
  ];
  const [plan, review, blind, edge] = steps(events, stages, "succeeded");
  assert.equal(plan.output, "planned\n");
  assert.equal(review.kind, "group");
  assert.equal(blind.output, "blind one\nblind two\n");
  assert.equal(edge.output, "edge one\n");
  assert.equal(blind.group, "review");
});

test("while a group runs, each branch runs until it says it ended", () => {
  const events = [
    started("plan"),
    { ...started("review"), step: "review" },
    { ...started("blind"), step: "blind", group: "review" },
    { ...started("edge"), step: "edge", group: "review" },
    { type: "run.completed", step: "blind", group: "review", message: "state=succeeded exit_code=0 message=" },
  ];
  const result = steps(events, [], "running");
  assert.deepEqual(result.map(step => [step.name, step.state, step.group]), [
    ["plan", "succeeded", ""],
    ["review", "running", ""],
    ["blind", "succeeded", "review"],
    ["edge", "running", "review"],
  ]);
  assert.ok(!("ended" in result[2]));
});

test("a loop's steps show once for each time round, with their own output", () => {
  const round = (name, iteration) => ({ ...started(name), step: name, group: "polish", iteration });
  const said = (name, iteration, text) => ({ ...output(text), step: name, group: "polish", iteration });
  const events = [
    { ...started("polish"), step: "polish" },
    round("fix", 1), said("fix", 1, "first fix\n"),
    round("rereview", 1), said("rereview", 1, "revise\n"),
    round("fix", 2), said("fix", 2, "second fix\n"),
  ];
  const stages = [
    { name: "polish", kind: "loop", state: "succeeded" },
    { name: "fix", kind: "step", state: "succeeded", group: "polish", iteration: 1 },
    { name: "rereview", kind: "step", state: "succeeded", group: "polish", iteration: 1, outputs: { verdict: "revise" } },
    { name: "fix", kind: "step", state: "succeeded", group: "polish", iteration: 2 },
  ];
  const result = steps(events, stages, "succeeded");
  assert.deepEqual(result.map(step => [stepKey(step), step.output]), [
    ["polish", ""], ["fix#1", "first fix\n"], ["rereview#1", "revise\n"], ["fix#2", "second fix\n"],
  ]);
  // The pipeline shows each loop step as it last ran.
  const nodes = pipeline([{ name: "polish", kind: "loop", agents: [] }, { name: "fix", group: "polish", agents: [] }, { name: "rereview", group: "polish", agents: [] }], result, "succeeded");
  assert.deepEqual(nodes.map(node => [node.name, node.kind, node.iteration || 0]), [["polish", "loop", 0], ["fix", "step", 2], ["rereview", "step", 1]]);
});

test("while a loop runs, a finished round's steps have ended", () => {
  const events = [
    { ...started("polish"), step: "polish" },
    { ...started("fix"), step: "fix", group: "polish", iteration: 1 },
    { type: "run.completed", step: "fix", group: "polish", iteration: 1, message: "state=succeeded exit_code=0 message=" },
    { ...started("fix"), step: "fix", group: "polish", iteration: 2 },
  ];
  assert.deepEqual(steps(events, [], "running").map(step => [stepKey(step), step.state]), [["polish", "running"], ["fix#1", "succeeded"], ["fix#2", "running"]]);
});

test("stitchExecution shows each time round of a loop whose gate splits it over runs", () => {
  const loopStage = state => ({ name: "batches", kind: "loop", state });
  const round = (name, iteration, state, extra = {}) => ({ name, kind: name === "approve" ? "gate" : "step", group: "batches", iteration, state, ...extra });
  const run1 = {
    id: "run_1", status: "waiting", started_at: "2026-12-16T10:00:00Z", ended_at: "2026-12-16T10:10:00Z",
    stages: [
      { name: "checkout", kind: "step", state: "succeeded" },
      loopStage("waiting"),
      round("plan", 1, "succeeded"), round("approve", 1, "waiting"),
      { name: "after", kind: "step", state: "skipped" },
    ],
  };
  const run2 = {
    id: "run_2", status: "waiting", resume_from_step: "file", started_at: "2026-12-16T11:00:00Z", ended_at: "2026-12-16T11:10:00Z",
    stages: [
      { name: "checkout", kind: "step", state: "succeeded" },
      loopStage("waiting"),
      round("plan", 1, "skipped", { outcome: "resumed" }), round("approve", 1, "skipped", { outcome: "resumed" }),
      round("file", 1, "succeeded"), round("plan", 2, "succeeded"), round("approve", 2, "waiting"),
      { name: "after", kind: "step", state: "skipped" },
    ],
  };
  const entries = [{ kind: "comment", author: "alice", body: 'Approved gate "approve".', created_at: "2026-12-16T10:59:00Z" }];
  const stitched = stitchExecution([run1, run2], {}, { ticket: { state: "waiting", gate: { step: "approve" } }, entries, isLatest: true });
  assert.equal(stitched.status, "waiting");
  assert.deepEqual(stitched.list.map(step => [stepKey(step), step.state]), [
    ["checkout", "succeeded"],
    ["batches", "waiting"],
    ["plan#1", "succeeded"],
    ["approve#1", "approved"],
    ["file#1", "succeeded"],
    ["plan#2", "succeeded"],
    ["approve#2", "waiting"],
    ["after", "pending"],
  ]);
  assert.equal(stitched.list[3].decided_by, "alice");
});

test("a paused run and the run that resumes it are one attempt, marking where it stopped", () => {
  assert.deepEqual(
    groupExecutions([
      { id: "run_1", status: "paused", paused_step: "implement" },
      { id: "run_2", status: "succeeded", resume_from_step: "implement" },
      { id: "run_3", status: "failed" },
    ]).map(g => [g.number, g.runs.map(r => r.id)]),
    [[1, ["run_1", "run_2"]], [2, ["run_3"]]],
  );

  const paused = {
    id: "run_1",
    status: "paused",
    paused_step: "implement",
    stages: [
      { name: "checkout", state: "succeeded" },
      { name: "plan", state: "succeeded" },
      { name: "implement", state: "skipped" },
      { name: "review", state: "skipped" },
    ],
  };
  const stopped = stitchExecution([paused], {}, { ticket: { state: "paused" }, isLatest: true });
  assert.equal(stopped.status, "paused");
  assert.deepEqual(stopped.list.map(step => [step.name, step.state]), [["checkout", "succeeded"], ["plan", "succeeded"], ["implement", "paused"], ["review", "pending"]]);
  assert.equal(stepTime({ state: "paused", duration_millis: 0 }), "");

  // Resumed and queued: nothing is paused any more, and the rest waits to run.
  const resuming = stitchExecution([paused, { id: "run_2", status: "queued", resume_from_step: "implement" }], {}, { ticket: { state: "working" }, isLatest: true });
  assert.equal(resuming.status, "queued");
  assert.deepEqual(resuming.list.map(step => [step.name, step.state]), [["checkout", "succeeded"], ["plan", "succeeded"], ["implement", "pending"], ["review", "pending"]]);

  // Cancelled while paused: the steps that never ran stay skipped.
  const cancelled = stitchExecution([paused], {}, { ticket: { state: "cancelled" }, isLatest: true });
  assert.equal(cancelled.status, "cancelled");
  assert.deepEqual(cancelled.list.map(step => step.state), ["succeeded", "succeeded", "skipped", "skipped"]);

  // The graph shows the steps a paused job has yet to run as pending.
  assert.deepEqual(pipeline(["a", "b"], [{ name: "a", state: "succeeded" }], "paused").map(step => step.state), ["succeeded", "pending"]);
});

test("a run says why its own steps held the pull request", () => {
  const held = (name, reason) => ({ name, state: "succeeded", outputs: reason ? { hold_reason: reason } : {} });
  assert.equal(runHold([held("check"), { name: "merge", state: "succeeded" }]), "");
  assert.equal(runHold([{ name: "check", state: "failed", outcome: "continued", outputs: { hold_reason: " Checks failed " } }, held("merge")]), "Checks failed");
  assert.equal(runHold([held("check", "Checks failed"), held("check")]), "", "a step counts as it last ran");
  assert.equal(runHold([held("review", "Not reviewed"), held("check", "Checks failed"), held("check")]), "Not reviewed");
  assert.equal(runHold([held("check", "Checks failed"), { name: "check", state: "skipped" }]), "Checks failed");
});
