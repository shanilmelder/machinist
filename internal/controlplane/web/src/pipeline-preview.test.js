import assert from "node:assert/strict";
import test from "node:test";
import { endText, nextChoice, outputsRead, outputsText, parseOutputs, previewNodes, readinessText, scenarioKey, summaryOf, supposedChoice, withChoice, withOutputs } from "./pipeline-preview.js";

const pipeline = [
  { name: "plan", agents: [{ name: "planner" }] },
  { name: "review", parallel: [{ name: "blind", agents: [{ name: "reviewer" }] }, { name: "docs", run: "docs.sh", if: "inputs.docs == 'yes'" }] },
  { name: "polish", if: "steps.blind.outputs.verdict != 'clean'", loop: { max: 3, until: "steps.rereview.outputs.verdict == 'accepted'", steps: [{ name: "fix", run: "fix.sh" }, { name: "rereview", run: "check.sh" }] } },
  { name: "ship", gate: { message: "Ship it?" } },
];

test("a dry run's steps join the pipeline they ran in", () => {
  const nodes = previewNodes(pipeline, [
    { name: "plan", kind: "step", result: "runs" },
    { name: "review", kind: "group", result: "runs" },
    { name: "blind", group: "review", kind: "step", result: "runs" },
    { name: "docs", group: "review", kind: "step", result: "skipped", detail: "inputs.docs == 'yes' is false." },
    { name: "polish", kind: "loop", result: "runs" },
    { name: "fix", group: "polish", iteration: 1, kind: "step", result: "runs" },
    { name: "rereview", group: "polish", iteration: 1, kind: "step", result: "runs" },
    { name: "fix", group: "polish", iteration: 2, kind: "step", result: "fails", detail: "Fails." },
    { name: "ship", kind: "gate", result: "not_reached" },
  ]);
  assert.deepEqual(nodes.map(node => [node.name, node.kind, node.result]), [["plan", "step", "runs"], ["review", "group", "runs"], ["polish", "loop", "runs"], ["ship", "gate", "not_reached"]]);
  assert.equal(nodes[0].agent, true);
  assert.equal(nodes[1].children[1].condition, "inputs.docs == 'yes'");
  const fix = nodes[2].children[0];
  assert.equal(fix.result, "fails");
  assert.deepEqual(fix.rounds.map(round => round.iteration), [1, 2]);
  assert.deepEqual(nodes[2].loop, { max: 3, until: "steps.rereview.outputs.verdict == 'accepted'" });
});

test("summaries say what each kind of step does", () => {
  assert.deepEqual(pipeline.map(summaryOf), ["planner", "2 branches side by side", "Up to 3 times", "Ship it?"]);
  assert.equal(summaryOf({ name: "go", trigger: { pipeline: "deploy" } }), "Starts deploy");
});

test("a scenario keeps only what differs from success", () => {
  let scenario = withChoice({}, "fix", "failure");
  assert.deepEqual(scenario, { fix: { outcome: "failure" } });
  scenario = withOutputs(scenario, scenarioKey("rereview", 2), { verdict: "accepted" });
  assert.deepEqual(scenario["rereview#2"], { outputs: { verdict: "accepted" } });
  scenario = withChoice(scenario, "rereview#2", "stop");
  assert.deepEqual(scenario["rereview#2"], { stop: true, outputs: { verdict: "accepted" } });
  assert.equal(supposedChoice(scenario, "rereview#2"), "stop");
  scenario = withChoice(scenario, "fix", "success");
  assert.equal("fix" in scenario, false);
  assert.equal(supposedChoice(scenario, "fix"), "success");
  assert.equal(nextChoice("gate", "failure"), "success");
  assert.equal(nextChoice("step", "failure"), "stop");
});

test("outputs read as key=value lines", () => {
  assert.deepEqual(parseOutputs("verdict = accepted\n\nBad=x\nscore=9=10\n=nothing"), { verdict: "accepted", score: "9=10" });
  assert.equal(outputsText({ verdict: "accepted", score: "9" }), "verdict=accepted\nscore=9");
  assert.deepEqual(outputsRead(pipeline, "rereview"), ["verdict"]);
  assert.deepEqual(outputsRead(pipeline, "blind"), ["verdict"]);
  assert.deepEqual(outputsRead(pipeline, "plan"), []);
});

test("the end and the runners read as sentences", () => {
  assert.equal(endText({ end: "failed", at: "review", detail: "blind fails." }), "The job fails at review. blind fails.");
  assert.equal(endText({ end: "stopped", at: "fix" }), "The job ends early and succeeds: fix stops it.");
  assert.equal(readinessText({ online: 0 }), "No runner is online to take it now.");
  assert.equal(readinessText({ online: 2, missing_harnesses: ["codex"], missing_labels: ["gpu"] }), "No runner online has the codex harness and the gpu label.");
  assert.equal(readinessText({ online: 1, missing_harnesses: [], missing_labels: [] }), "A runner online now can take it (1 online).");
});
