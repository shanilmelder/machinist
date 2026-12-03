import test from "node:test";
import assert from "node:assert/strict";
import { copyName, emptyForm, emptyStep, filePath, fileKind, fileName, formProblems, formToSpec, labels, moveItem, sameForm, specToForm } from "./pipeline-editor.js";

const full = {
  description: "Build, wait, ship.",
  timeout: "45m",
  harness: "codex",
  model: "gpt-5-codex",
  runs_on: ["gpu", "linux"],
  inputs: { env: { description: "Where to", default: "staging" }, target: { description: "What" } },
  on_merge: [{ pipeline: "deploy", vars: { env: "prod" } }, { pipeline: "docs" }],
  steps: [
    { name: "build", agent: "implement", timeout: "30m", idle_timeout: "5m", harness: "claude", model: "opus" },
    { name: "approve", gate: { message: "Ship it?", timeout: "24h", details: "plan.md" } },
    { name: "lint", run: "sh \"$MACHINIST_CONTROL/scripts/lint.sh\"" },
    { name: "release", trigger: { pipeline: "release", vars: { env: "prod" } } },
  ],
};

test("a pipeline survives the form unchanged", () => {
  assert.deepEqual(formToSpec(specToForm("ship", full)), full);
});

test("an extending pipeline keeps placements, cleared lists and step changes", () => {
  const spec = {
    extends: "default",
    runs_on: [],
    on_merge: [],
    steps: [
      { name: "lint", after: "build", run: "make lint" },
      { name: "review", timeout: "1h" },
      { name: "kick", trigger: { vars: {} } },
    ],
  };
  const form = specToForm("child", spec);
  assert.equal(form.steps[1].kind, "change");
  assert.equal(form.steps[0].placement, "after");
  assert.deepEqual(formToSpec(form), spec);
  // Without extends, placement and cleared lists mean nothing and are dropped.
  form.extends = "";
  form.description = "Alone.";
  const alone = formToSpec(form);
  assert.equal(alone.runs_on, undefined);
  assert.equal(alone.on_merge, undefined);
  assert.equal(alone.steps[0].after, undefined);
});

test("switching a step's kind keeps only that kind's fields", () => {
  const form = specToForm("p", full);
  form.steps[0].kind = "gate";
  const spec = formToSpec(form);
  assert.deepEqual(spec.steps[0], { name: "build", gate: {} });
});

test("steps reorder by moving one to a new place", () => {
  assert.deepEqual(moveItem(["a", "b", "c", "d"], 0, 2), ["b", "c", "a", "d"]);
  assert.deepEqual(moveItem(["a", "b", "c", "d"], 3, 0), ["d", "a", "b", "c"]);
  const same = ["a", "b"];
  assert.equal(moveItem(same, 1, 1), same);
  assert.equal(moveItem(same, 0, 5), same);
});

test("the form names what keeps it from saving", () => {
  const form = emptyForm();
  assert.deepEqual(formProblems(form), [
    "Give the pipeline a name.",
    "Add a description: one sentence on what a job on this pipeline does.",
    "Step 1 needs a name.",
    "Step 1: pick an agent.",
  ]);
  form.name = "bad name";
  form.description = "d";
  form.timeout = "soon";
  form.steps = [{ ...emptyStep("shell"), name: "x" }, { ...emptyStep("agent"), name: "x", agent: "a", timeout: "10" }];
  form.inputs = [{ key: "1", name: "Repo", description: "", required: true, default: "" }, { key: "2", name: "repo", description: "", required: true, default: "" }];
  const problems = formProblems(form);
  for (const want of [/name is letters/, /Timeout "soon"/, /Input "Repo" must be lower case/, /Input "repo" is reserved/, /x: write the command/, /Step "x" is listed twice/, /timeout "10" is not a duration/]) {
    assert.ok(problems.some(problem => want.test(problem)), `missing ${want} in ${problems.join(" | ")}`);
  }
  assert.deepEqual(formProblems(specToForm("ship", full)), []);
});

test("labels, names and paths", () => {
  assert.deepEqual(labels(" gpu, linux  gpu,,"), ["gpu", "linux"]);
  assert.equal(copyName("ship", ["ship", "ship-copy"]), "ship-copy-2");
  assert.equal(filePath("prompt", "rules"), "prompts/rules.md");
  assert.equal(filePath("prompt", "rules.md"), "prompts/rules.md");
  assert.equal(filePath("script", " lint.sh "), "scripts/lint.sh");
  assert.equal(fileKind("prompts/rules.md"), "prompt");
  assert.equal(fileName("scripts/lint.sh"), "lint.sh");
});

test("an unchanged form is not dirty", () => {
  const a = specToForm("ship", full);
  const b = specToForm("ship", full);
  assert.ok(sameForm(a, b));
  b.steps[0].model = "sonnet";
  assert.ok(!sameForm(a, b));
});
