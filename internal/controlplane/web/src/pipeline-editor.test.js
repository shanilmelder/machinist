import test from "node:test";
import assert from "node:assert/strict";
import { copyName, emptyForm, emptyStep, withKind, filePath, fileKind, fileName, formProblems, formToSpec, labels, moveItem, sameForm, specToForm, blockToForm, formToBlock, blockStepNames, promptNames, withRule } from "./pipeline-editor.js";

const full = {
  description: "Build, wait, ship.",
  timeout: "45m",
  harness: "codex",
  model: "gpt-5-codex",
  runs_on: ["gpu", "linux"],
  rules: ["security", "rules"],
  keep: ["orch", "notes/state.md"],
  inputs: { env: { description: "Where to", default: "staging" }, target: { description: "What" } },
  on_merge: [{ pipeline: "deploy", vars: { env: "prod" } }, { pipeline: "docs" }],
  steps: [
    { name: "build", agent: "implement", timeout: "30m", idle_timeout: "5m", harness: "claude", model: "opus", prompt: "Build only the API.\nLeave the UI." },
    { name: "approve", gate: { message: "Ship it?", timeout: "24h", details: "plan.md" } },
    { name: "lint", run: "sh \"$MACHINIST_CONTROL/scripts/lint.sh\"", prompt: "Fix lint errors only." },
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
      { name: "review", timeout: "1h", prompt: "" },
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

test("a pipeline's rules are chosen in order, and an extending one can clear its base's", () => {
  const form = specToForm("p", { description: "D.", steps: [] });
  assert.equal(formToSpec(form).rules, undefined);
  // An extending pipeline keeps its base's rules, or replaces them, with none too.
  const child = specToForm("c", { extends: "default", rules: [] });
  assert.deepEqual(formToSpec(child).rules, []);
  child.setRules = false;
  assert.equal(formToSpec(child).rules, undefined);
  form.rules = withRule(withRule(form.rules, "security", true), "rules", true);
  assert.deepEqual(form.rules, ["security", "rules"]);
  assert.deepEqual(formToSpec(form).rules, ["security", "rules"]);
  assert.deepEqual(withRule(form.rules, "security", false), ["rules"]);
  assert.deepEqual(promptNames([{ path: "prompts/rules.md" }, { path: "scripts/x.sh" }, { path: "prompts/feature.md" }]), ["feature", "rules"]);
});

test("a pipeline keeps control-directory paths, and an extending one can clear its base's", () => {
  const form = specToForm("p", { description: "D.", steps: [{ name: "a", run: "true" }] });
  assert.equal(form.keep, "");
  assert.equal(formToSpec(form).keep, undefined);
  form.keep = "orch/, briefs\norch";
  assert.deepEqual(formToSpec(form).keep, ["orch", "briefs"]);
  assert.deepEqual(formProblems(form), []);
  const child = specToForm("c", { extends: "default", keep: [] });
  assert.equal(child.setKeep, true);
  assert.deepEqual(formToSpec(child).keep, []);
  child.setKeep = false;
  assert.equal(formToSpec(child).keep, undefined);
});

test("the form refuses kept paths the runner would refuse", () => {
  const form = specToForm("p", { description: "D.", steps: [{ name: "a", run: "true" }] });
  form.keep = "../x, scripts, steps.json, agents/a.md, my notes";
  const problems = formProblems(form);
  for (const path of ["../x", "scripts", "steps.json", "agents/a.md", "my notes"]) {
    assert.ok(problems.some(problem => problem.includes(`"${path}"`)), `${path}: ${problems}`);
  }
  form.keep = "a, b, c, d, e, f, g, h, i";
  assert.ok(formProblems(form).includes("Keep at most 8 paths."));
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
    "agent-1: pick an agent.",
  ]);
  form.steps[0].name = "";
  assert.deepEqual(formProblems(form).slice(2), ["Step 1 needs a name.", "Step 1: pick an agent."]);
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
  assert.equal(fileKind("mcp/linear.json"), "mcp");
  assert.equal(fileName("mcp/linear.json"), "linear.json");
});

test("an unchanged form is not dirty", () => {
  const a = specToForm("ship", full);
  const b = specToForm("ship", full);
  assert.ok(sameForm(a, b));
  b.steps[0].model = "sonnet";
  assert.ok(!sameForm(a, b));
});

test("conditions and continue_on_error survive the form", () => {
  const spec = {
    description: "Plan, then build the way the plan chose.",
    steps: [
      { name: "plan", agent: "planner" },
      { name: "spec", agent: "spec-writer", if: "steps.plan.outputs.mode == 'full'" },
      { name: "test", run: "make test", continue_on_error: true },
      { name: "approve", gate: { message: "Ship it?" }, if: "steps.test.outcome == 'success'" },
      { name: "notify", trigger: { pipeline: "notify" }, if: "steps.test.outcome == 'failure'" },
    ],
  };
  assert.deepEqual(formToSpec(specToForm("flow", spec)), spec);
  // A gate or trigger cannot go on after failing, so switching kind drops it.
  const form = specToForm("flow", spec);
  form.steps[2].kind = "gate";
  assert.deepEqual(formToSpec(form).steps[2], { name: "test", gate: {} });
});

test("an extending pipeline can clear a base step's condition and switch continue_on_error off", () => {
  const spec = {
    extends: "flow",
    steps: [
      { name: "spec", if: "" },
      { name: "test", continue_on_error: false },
      { name: "lint", after: "test", run: "make lint", if: "steps.test.outcome == 'success'", continue_on_error: true },
    ],
  };
  const form = specToForm("child", spec);
  assert.equal(form.steps[0].clearCondition, true);
  assert.equal(form.steps[1].continueOnError, "no");
  assert.deepEqual(formToSpec(form), spec);
  // Without extends there is nothing to clear or switch off.
  form.extends = "";
  form.description = "Alone.";
  const alone = formToSpec(form);
  assert.equal(alone.steps[0].if, undefined);
  assert.equal(alone.steps[1].continue_on_error, undefined);
});

test("a condition with double quotes is caught before saving", () => {
  const form = emptyForm();
  form.name = "flow";
  form.description = "Flow.";
  form.steps[0].name = "plan";
  form.steps[0].agent = "planner";
  form.steps[0].condition = `steps.x.outputs.mode == "full"`;
  assert.ok(formProblems(form).some(problem => problem.includes("single quotes")));
});

test("a task file and hidden paths survive the form", () => {
  const spec = {
    description: "Brief each agent.",
    steps: [
      { name: "implement", agent: "implement", task: "briefs/implement.md", hide: [".machinist/notes", "plan.md"] },
      { name: "test", run: "make test", hide: [".machinist/notes"] },
    ],
  };
  const form = specToForm("briefed", spec);
  assert.equal(form.steps[0].hide, ".machinist/notes\nplan.md");
  assert.deepEqual(formToSpec(form), spec);
  // Commas, a trailing slash and repeats are tidied.
  form.steps[1].hide = ".machinist/notes/, plan.md\nplan.md";
  assert.deepEqual(formToSpec(form).steps[1].hide, [".machinist/notes", "plan.md"]);
  // A shell step has no task, and a gate hides nothing.
  form.steps[0].kind = "gate";
  assert.deepEqual(formToSpec(form).steps[0], { name: "implement", gate: {} });
});

test("an extending pipeline can clear a base step's task and hidden paths", () => {
  const spec = { extends: "briefed", steps: [{ name: "implement", task: "", hide: [] }] };
  const form = specToForm("child", spec);
  assert.equal(form.steps[0].clearTask, true);
  assert.equal(form.steps[0].clearHide, true);
  assert.deepEqual(formToSpec(form), spec);
});

test("a task or hidden path outside the workspace is caught before saving", () => {
  const form = emptyForm();
  form.name = "briefed";
  form.description = "Briefed.";
  form.steps[0].name = "implement";
  form.steps[0].agent = "implement";
  form.steps[0].task = "../secrets.md";
  form.steps[0].hide = "notes\n/etc";
  const problems = formProblems(form);
  assert.ok(problems.some(problem => problem.includes(`task file "../secrets.md"`)), problems);
  assert.ok(problems.some(problem => problem.includes(`hide "/etc"`)), problems);
  assert.ok(!problems.some(problem => problem.includes(`hide "notes"`)), problems);
});

test("a parallel group and its branches survive the form", () => {
  const spec = {
    description: "Review three ways at once.",
    steps: [
      { name: "plan", agent: "planner" },
      {
        name: "review",
        if: "steps.plan.outcome == 'success'",
        hide: [".machinist/notes"],
        parallel: [
          { name: "blind", agent: "reviewer", task: "briefs/blind.md", timeout: "20m" },
          { name: "edge", agent: "edge-reviewer", continue_on_error: true },
          { name: "lint", run: "make lint", if: "inputs.depth == 'full'" },
        ],
      },
    ],
  };
  const form = specToForm("review", spec);
  assert.equal(form.steps[1].kind, "group");
  assert.equal(form.steps[1].branches.length, 3);
  assert.deepEqual(formToSpec(form), spec);
  assert.deepEqual(formProblems(form), []);
});

test("a step that becomes a group starts with two branches, and keeps them", () => {
  const step = withKind(emptyStep("agent"), "group");
  assert.equal(step.branches.length, 2);
  assert.ok(step.branches.every(branch => branch.kind === "agent"));
  const again = withKind({ ...withKind(step, "shell") }, "group");
  assert.equal(again.branches, step.branches);
  assert.equal(emptyStep("group").branches.length, 2);
});

test("a group's branches are checked before saving", () => {
  const form = specToForm("review", {
    description: "Review.",
    steps: [
      { name: "plan", agent: "planner" },
      { name: "review", parallel: [{ name: "plan", agent: "reviewer" }, { name: "", run: "" }] },
      { name: "solo", parallel: [{ name: "only", run: "true" }] },
    ],
  });
  form.steps[1].branches[1].kind = "shell";
  const problems = formProblems(form);
  assert.ok(problems.includes(`Step "plan" is listed twice.`), problems);
  assert.ok(problems.includes("review: branch 2 needs a name."), problems);
  assert.ok(problems.some(problem => problem.includes("write the command to run")), problems);
  assert.ok(problems.includes("solo: a group has 2 to 8 branches."), problems);
});

test("a loop, its steps and a budget survive the form", () => {
  const spec = {
    description: "Fix until accepted.",
    budget: { cost: 5, tokens: 2000000 },
    steps: [
      { name: "plan", agent: "planner" },
      {
        name: "polish",
        if: "steps.plan.outcome == 'success'",
        continue_on_error: true,
        loop: {
          max: 3,
          until: "steps.rereview.outputs.verdict == 'accepted'",
          steps: [
            { name: "fix", agent: "implement", task: "briefs/fix.md", hide: [".notes"] },
            { name: "rereview", agent: "verifier", timeout: "10m" },
          ],
        },
      },
    ],
  };
  const form = specToForm("polish", spec);
  assert.equal(form.steps[1].kind, "loop");
  assert.equal(form.steps[1].loopMax, "3");
  assert.equal(form.budgetCost, "5");
  assert.deepEqual(formToSpec(form), spec);
  assert.deepEqual(formProblems(form), []);
  assert.equal(withKind(emptyStep("shell"), "loop").branches.length, 1);
});

test("a loop and a budget are checked before saving", () => {
  const form = specToForm("polish", {
    description: "Polish.",
    steps: [{ name: "polish", loop: { max: 12, until: "", steps: [] } }],
  });
  form.budgetCost = "five";
  form.budgetTokens = "1.5";
  const problems = formProblems(form);
  assert.ok(problems.includes("polish: a loop runs 1 to 10 times."), problems);
  assert.ok(problems.some(problem => problem.startsWith("polish: say when the loop is done")), problems);
  assert.ok(problems.includes("polish: a loop has 1 to 16 steps."), problems);
  assert.ok(problems.includes(`Budget "five" is not an amount of dollars, such as 5 or 2.50.`), problems);
  assert.ok(problems.includes(`Budget "1.5" is not a whole number of tokens.`), problems);
});

test("a loop may wait at a gate each time round, but not as its last step", () => {
  const spec = {
    description: "Batches.",
    steps: [{ name: "batches", loop: { max: 10, until: "steps.file.outputs.remaining == '0'", steps: [
      { name: "plan", agent: "planner" },
      { name: "approve", gate: { message: "File these?", details: "plan-summary.md" } },
      { name: "file", run: "machinist file-issues --batch" },
    ] } }],
  };
  const form = specToForm("batches", spec);
  assert.equal(form.steps[0].branches[1].kind, "gate");
  assert.deepEqual(formToSpec(form).steps[0].loop.steps[1], { name: "approve", gate: { message: "File these?", details: "plan-summary.md" } });
  assert.ok(!formProblems(form).some(problem => problem.includes("gate")), formProblems(form));
  form.steps[0].branches = form.steps[0].branches.slice(0, 2);
  assert.ok(formProblems(form).includes("batches: a gate cannot be the loop's last step; put the step it lets run after it."), formProblems(form));
});

test("a Block step and a block's form survive the round trip", () => {
  const spec = { description: "Uses a block.", steps: [{ name: "build", agent: "implement" }, { name: "check", if: "steps.build.outcome == 'success'", uses: "review" }] };
  const form = specToForm("ship", spec);
  assert.equal(form.steps[1].kind, "block");
  assert.deepEqual(formToSpec(form), spec);
  form.steps[1].uses = "";
  assert.ok(formProblems(form).includes("check: pick a block."));

  const block = { description: "Review twice.", steps: [{ name: "look", agent: "implement" }, { name: "fix", loop: { max: 2, until: "steps.look.outcome == 'success'", steps: [{ name: "again", run: "fix.sh" }] } }] };
  const blockForm = blockToForm("review", block);
  assert.deepEqual(formToBlock(blockForm), block);
  assert.deepEqual(formProblems(blockForm, "block"), []);
  blockForm.description = "";
  blockForm.steps.push({ ...emptyStep("block"), name: "inner", uses: "other" });
  assert.deepEqual(formProblems(blockForm, "block"), ["Add a description: one sentence on what the block's steps do.", "inner: a block cannot use another block."]);
  assert.deepEqual(blockStepNames("check", { spec: block }), ["check-look", "check-fix"]);
});

const imaged = {
  description: "A .NET backend and a Node front end, tested end to end.",
  image: "registry.example.com/team/node:22",
  steps: [
    { name: "backend", run: "dotnet test", image: "registry.example.com/team/dotnet:9" },
    {
      name: "e2e",
      run: "npm run e2e",
      services: [
        { name: "db", image: "postgres:17", env: { POSTGRES_PASSWORD: "test", POSTGRES_DB: "shop" }, port: 5432, ready_timeout: "1m" },
        { name: "api", image: "registry.example.com/team/dotnet:9", run: "dotnet run --project api", port: 8080, workspace: true },
      ],
    },
  ],
};

test("a pipeline's image, and its steps' images and services, survive the form", () => {
  const form = specToForm("shop", imaged);
  assert.equal(form.image, "registry.example.com/team/node:22");
  assert.equal(form.steps[1].services[0].env, "POSTGRES_PASSWORD=test\nPOSTGRES_DB=shop");
  assert.deepEqual(formToSpec(form), imaged);
  assert.deepEqual(formProblems(form), []);
});

test("an extending pipeline can put its jobs and steps back in the project's image and drop services", () => {
  const spec = { extends: "shop", image: "", steps: [{ name: "backend", image: "" }, { name: "e2e", services: [] }] };
  assert.deepEqual(formToSpec(specToForm("child", spec)), spec);
});

test("the form refuses images and services the server would refuse", () => {
  const form = specToForm("shop", imaged);
  form.image = "not an image";
  form.steps[0].image = "--privileged";
  const [db, api] = form.steps[1].services;
  Object.assign(db, { name: "DB", port: "70000", env: "POSTGRES_PASSWORD\n1BAD=x" });
  Object.assign(api, { image: "", readyTimeout: "soon" });
  const problems = formProblems(form);
  for (const want of [
    /Image "not an image" is not an image reference/,
    /backend: image "--privileged" is not an image reference/,
    /service DB: the name is the host name/,
    /service DB: the port is a number from 1 to 65535/,
    /service DB: "POSTGRES_PASSWORD" is not NAME=value/,
    /service DB: "1BAD=x" is not NAME=value/,
    /service api: name its image/,
    /service api: ready timeout "soon" is not a duration/,
  ]) assert.ok(problems.some(problem => want.test(problem)), `no problem matches ${want}: ${problems.join(" | ")}`);
});

test("branches that run at once need their own service names", () => {
  const form = specToForm("suites", { description: "Two suites.", steps: [{ name: "suites", parallel: [
    { name: "api", run: "make api", services: [{ name: "db", image: "postgres:17" }] },
    { name: "web", run: "make web", services: [{ name: "db", image: "postgres:17" }] },
  ] }] });
  assert.ok(formProblems(form).some(problem => problem.includes("branches api and web both have a service db")), formProblems(form).join(" | "));
});
