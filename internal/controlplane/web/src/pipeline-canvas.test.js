import assert from "node:assert/strict";
import test from "node:test";
import { addIf, addInside, append, baseKey, conditionOf, ifId, removeIf, canRemove, changeBase, changeKind, connect, detach, dropTarget, endId, findRow, insertAfter, layout, moveInto, updateRow, moveOut, moveWithin, newRow, nodeHeight, place, problemsOf, remove, startId, summary, unmergeView, mergeView, wires } from "./pipeline-canvas.js";
import { blockToForm, formProblems, formToBlock, formToSpec, sameForm, specToForm } from "./pipeline-editor.js";

const spec = {
  description: "Build and review.",
  steps: [
    { name: "build", agent: "implement" },
    { name: "review", parallel: [{ name: "edge", agent: "implement" }, { name: "gap", run: "gap.sh" }] },
    { name: "polish", loop: { max: 2, until: "steps.check.outcome == 'success'", steps: [{ name: "fix", agent: "implement" }, { name: "check", run: "make test" }] } },
    { name: "ship", run: "ship.sh" },
  ],
};

const names = form => form.steps.map(row => row.name);
const key = (form, name) => {
  const walk = rows => rows.flatMap(row => [row, ...(row.branches || [])]);
  return walk([...form.steps, ...form.loose]).find(row => row.name === name).key;
};

test("the canvas lays out the start, the steps in a column, and the end", () => {
  const form = specToForm("ship", spec);
  const nodes = layout(form);
  assert.deepEqual(nodes.filter(node => !node.parent).map(node => node.id), [startId, ...form.steps.map(row => row.key), endId]);
  const ys = nodes.filter(node => !node.parent).map(node => node.position.y);
  assert.deepEqual(ys, [...ys].sort((a, b) => a - b), "each comes below the one before");
  const group = nodes.find(node => node.id === key(form, "review"));
  const branches = nodes.filter(node => node.parent === group.id);
  assert.equal(group.kind, "container");
  assert.equal(branches.length, 2);
  assert.equal(branches[0].position.y, branches[1].position.y, "branches sit side by side");
  const loopSteps = nodes.filter(node => node.parent === key(form, "polish"));
  assert.ok(loopSteps[1].position.y >= loopSteps[0].position.y + nodeHeight, "a loop's steps run down");
  // A pinned step stays where it was put.
  const pinned = layout(form, { [key(form, "ship")]: { x: 500, y: 7 } });
  assert.deepEqual(pinned.find(node => node.id === key(form, "ship")).position, { x: 500, y: 7 });
});

test("wires run from the start through each step to the end, and through a loop's steps", () => {
  const form = specToForm("ship", spec);
  const list = wires(form);
  assert.deepEqual(list.filter(wire => !wire.container).map(wire => [wire.source, wire.target]), [
    [startId, key(form, "build")], [key(form, "build"), key(form, "review")], [key(form, "review"), key(form, "polish")], [key(form, "polish"), key(form, "ship")], [key(form, "ship"), endId],
  ]);
  assert.deepEqual(list.filter(wire => wire.container).map(wire => [wire.source, wire.target, wire.container]), [[key(form, "fix"), key(form, "check"), key(form, "polish")]]);
});

test("wiring moves a step in the order, and brings a loose one in", () => {
  let form = specToForm("ship", spec);
  form = connect(form, key(form, "ship"), key(form, "build")).form;
  assert.deepEqual(names(form), ["review", "polish", "ship", "build"], "build now runs after ship");
  form = connect(form, startId, key(form, "build")).form;
  assert.deepEqual(names(form), ["build", "review", "polish", "ship"]);
  form = connect(form, key(form, "build"), endId).form;
  assert.deepEqual(names(form), ["review", "polish", "ship", "build"]);

  const loose = newRow(form, "shell");
  form = place(form, loose);
  assert.deepEqual(form.loose.map(row => row.name), ["shell-1"]);
  assert.deepEqual(names(form), ["review", "polish", "ship", "build"], "a placed step is not in the order");
  // From a step in the order to a loose one: it runs next.
  form = connect(form, key(form, "review"), loose.key).form;
  assert.deepEqual(names(form), ["review", "shell-1", "polish", "ship", "build"]);
  assert.equal(form.loose.length, 0);
  // From a loose step to one in the order: it runs just before.
  const other = newRow(form, "agent");
  form = connect(place(form, other), other.key, key(form, "ship")).form;
  assert.deepEqual(names(form), ["review", "shell-1", "polish", "agent-1", "ship", "build"]);
});

test("wiring refuses what the order cannot take", () => {
  let form = specToForm("ship", spec);
  const a = newRow(form, "shell");
  form = place(form, a);
  const b = newRow(form, "shell");
  form = place(form, b);
  assert.match(connect(form, a.key, b.key).error, /flow first/);
  assert.match(connect(form, key(form, "edge"), key(form, "ship")).error, /group or a loop/);
  assert.match(connect(form, startId, endId).error, /between the start and the end/);
  assert.equal(connect(form, key(form, "ship"), key(form, "ship")).form, form);
});

test("disconnecting a step takes it out of the order, and its neighbours join up", () => {
  let form = specToForm("ship", spec);
  form = detach(form, key(form, "review"));
  assert.deepEqual(names(form), ["build", "polish", "ship"]);
  assert.deepEqual(form.loose.map(row => row.name), ["review"]);
  assert.match(formProblems(form).at(-1), /review is not connected/);
  assert.equal(formToSpec(form).steps.length, 3, "a loose step is never saved");
  assert.equal(sameForm(form, specToForm("ship", { ...spec, steps: spec.steps.filter(step => step.name !== "review") })), false, "a form with a loose step has changes");
});

test("a group keeps two branches and a loop one step", () => {
  let form = specToForm("ship", spec);
  assert.equal(canRemove(form, key(form, "edge")), false);
  assert.equal(remove(form, key(form, "edge")), form);
  assert.equal(canRemove(form, key(form, "fix")), true);
  form = remove(form, key(form, "fix"));
  assert.deepEqual(findRow(form, key(form, "polish")).row.branches.map(row => row.name), ["check"]);
  assert.equal(canRemove(form, key(form, "check")), false);
  form = remove(form, key(form, "ship"));
  assert.deepEqual(names(form), ["build", "review", "polish"]);
});

test("steps go into a group or loop, move about in it, and come out", () => {
  let form = specToForm("ship", spec);
  let moved = moveInto(form, key(form, "ship"), key(form, "review"));
  assert.equal(moved.error, undefined);
  form = moved.form;
  assert.deepEqual(names(form), ["build", "review", "polish"]);
  assert.deepEqual(findRow(form, key(form, "review")).row.branches.map(row => row.name), ["edge", "gap", "ship"]);
  assert.match(moveInto(form, key(form, "polish"), key(form, "review")).error, /Only agent and shell/);

  form = moveWithin(form, key(form, "ship"), -1);
  assert.deepEqual(findRow(form, key(form, "review")).row.branches.map(row => row.name), ["edge", "ship", "gap"]);
  form = moveOut(form, key(form, "ship"));
  assert.deepEqual(names(form), ["build", "review", "ship", "polish"], "out, it runs straight after the group");

  const inner = newRow(form, "shell");
  form = insertAfter(form, key(form, "fix"), inner, key(form, "polish"));
  assert.deepEqual(findRow(form, key(form, "polish")).row.branches.map(row => row.name), ["fix", "shell-1", "check"]);
  const first = newRow(form, "agent");
  form = insertAfter(form, key(form, "polish"), first, key(form, "polish"));
  assert.equal(findRow(form, key(form, "polish")).row.branches[0].name, "agent-1");
  assert.equal(addInside(form, key(form, "polish"), newRow(form, "gate")), form, "a gate cannot go inside");
});

test("a step dropped on the canvas goes into a box, onto a wire, or on its own", () => {
  const form = specToForm("ship", spec);
  const nodes = layout(form);
  const group = nodes.find(node => node.id === key(form, "review"));
  const inside = { x: group.position.x + 20, y: group.position.y + 20 };
  assert.deepEqual(dropTarget(form, nodes, inside, "agent"), { into: group.id });
  assert.deepEqual(dropTarget(form, nodes, inside, "gate"), { onto: null }, "a gate is not put in a group");
  const build = nodes.find(node => node.id === key(form, "build"));
  const onWire = { x: build.position.x + build.width / 2 + 5, y: build.position.y + build.height + 20 };
  assert.deepEqual(dropTarget(form, nodes, onWire, "gate"), { after: build.id, container: null, step: key(form, "review") });
  assert.deepEqual(dropTarget(form, nodes, { x: 2000, y: 2000 }, "gate"), { onto: null });
});

test("new steps get names no step has, and gates a message", () => {
  let form = specToForm("ship", { steps: [{ name: "agent-1", agent: "implement" }] });
  const row = newRow(form, "agent");
  assert.equal(row.name, "agent-2");
  form = append(form, row);
  const group = newRow(form, "group");
  assert.deepEqual([group.name, ...group.branches.map(branch => branch.name)], ["parallel-1", "agent-3", "agent-4"]);
  assert.equal(newRow(form, "gate").gateMessage, "Approve to go on?");
  assert.equal(summary(newRow(form, "trigger")), "Pick a pipeline to start");
});

test("a step's problems are picked out by its name", () => {
  const problems = ["build: pick an agent.", "Step \"build\" is listed twice.", "builder: pick an agent.", "lint is not connected: wire it into the flow, or delete it."];
  assert.deepEqual(problemsOf(problems, "build"), problems.slice(0, 2));
  assert.deepEqual(problemsOf(problems, "lint"), problems.slice(3));
  assert.deepEqual(problemsOf(problems, " "), []);
});

test("where steps were put is saved with the pipeline, by step name", () => {
  const form = specToForm("ship", { ...spec, layout: { ship: { x: 1, y: 2 }, ":start": { x: 3, y: 4 }, gone: { x: 9, y: 9 } } });
  assert.deepEqual(form.pins, { [key(form, "ship")]: { x: 1, y: 2 }, [startId]: { x: 3, y: 4 } });
  assert.ok(sameForm(form, specToForm("ship", { ...spec, layout: { ship: { x: 1, y: 2 }, ":start": { x: 3, y: 4 } } })), "a step no longer there drops out");
  // Renaming a step keeps its place; moving one is a change to save.
  let moved = { ...form, steps: form.steps.map(row => row.name === "ship" ? { ...row, name: "deploy" } : row) };
  moved = { ...moved, pins: { ...moved.pins, [key(form, "build")]: { x: 10.4, y: 20.6 } } };
  assert.deepEqual(formToSpec(moved).layout, { build: { x: 10, y: 21 }, deploy: { x: 1, y: 2 }, ":start": { x: 3, y: 4 } });
  assert.equal(sameForm(form, moved), false);
  // Tidied up, there is no layout to save.
  assert.equal(formToSpec({ ...form, pins: {} }).layout, undefined);
  assert.deepEqual(formToBlock(blockToForm("review", { description: "d", steps: spec.steps, layout: { build: { x: 5, y: 6 } } })).layout, { build: { x: 5, y: 6 } });
  assert.equal(endId, "end");
});

test("a step made a group or loop gets named steps inside", () => {
  let form = specToForm("ship", spec);
  form = changeKind(form, key(form, "ship"), "loop");
  const loop = findRow(form, key(form, "ship")).row;
  assert.equal(loop.kind, "loop");
  assert.deepEqual(loop.branches.map(row => row.name), ["agent-1"]);
  form = changeKind(form, key(form, "build"), "group");
  assert.deepEqual(findRow(form, key(form, "build")).row.branches.map(row => row.name), ["agent-2", "agent-3"]);
});

// base is a pipeline as /api/v1/pipelines gives it: resolved, with agents.
const base = {
  name: "default",
  steps: [
    { name: "checkout", run: "checkout.sh", agents: [] },
    { name: "implement", agents: [{ name: "implementor", harness: "claude" }] },
    { name: "review", parallel: [{ name: "blind", agents: [{ name: "reviewer" }] }, { name: "edge", run: "edge.sh", agents: [] }], agents: [] },
    { name: "publish", run: "publish.sh", agents: [] },
  ],
};
const extending = {
  extends: "default",
  steps: [
    { name: "lint", after: "implement", run: "make lint" },
    { name: "test", after: "implement", run: "make test" },
    { name: "plan", before: "checkout", agent: "planner" },
    { name: "implement", if: "inputs.mode != 'docs'" },
    { name: "notify", run: "notify.sh" },
  ],
};
const order = view => view.steps.map(row => row.name);
const viewKey = (view, name) => view.steps.find(row => row.name === name).key;

test("an extending pipeline is drawn as a job runs it, among its base's steps", () => {
  const form = specToForm("docs", extending);
  const view = mergeView(form, base);
  assert.deepEqual(order(view), ["plan", "checkout", "implement", "lint", "test", "review", "publish", "notify"]);
  const implement = view.steps[2];
  assert.equal(implement.from, "default");
  assert.equal(implement.agent, "implementor", "a change to some settings is drawn as the base step");
  assert.equal(implement.change.condition, "inputs.mode != 'docs'");
  assert.equal(view.steps[1].key, baseKey("checkout"));
  assert.ok(view.steps[5].branches.every(branch => branch.locked), "a base group's branches are locked");
  // Saved again, each own step is placed by the base step before it.
  const saved = formToSpec(unmergeView(view)).steps.map(step => [step.name, step.before ? `before ${step.before}` : step.after ? `after ${step.after}` : ""]);
  assert.deepEqual(saved, [["plan", "before checkout"], ["implement", ""], ["lint", "after implement"], ["test", "after implement"], ["notify", "after publish"]]);
  assert.equal(mergeView(specToForm("x", spec), base).merged, undefined, "a pipeline that extends nothing is drawn as it is");
});

test("own steps wired among base steps are placed after the base step before them", () => {
  let view = mergeView(specToForm("docs", extending), base);
  view = connect(view, baseKey("review"), viewKey(view, "lint")).form;
  view = connect(view, startId, viewKey(view, "notify")).form;
  const saved = formToSpec(unmergeView(view)).steps;
  const where = name => { const step = saved.find(other => other.name === name); return step.after ? `after ${step.after}` : step.before ? `before ${step.before}` : "here"; };
  assert.deepEqual(["notify", "plan", "test", "lint", "implement"].map(where), ["before checkout", "before checkout", "after implement", "after review", "here"]);
  // Merged again, it is the order that was wired.
  assert.deepEqual(order(mergeView(unmergeView(view), base)), order(view));
});

test("base steps keep their place, and their insides", () => {
  const view = mergeView(specToForm("docs", extending), base);
  assert.match(connect(view, viewKey(view, "plan"), baseKey("publish")).error, /comes from default/);
  assert.match(connect(view, baseKey("publish"), endId).error, /comes from default/);
  assert.equal(detach(view, baseKey("checkout")), view);
  assert.equal(remove(view, baseKey("checkout")), view);
  assert.equal(canRemove(view, baseKey("checkout")), false);
  assert.equal(canRemove(view, baseKey("blind")), false);
  assert.equal(addInside(view, baseKey("review"), newRow(view, "agent")), view);
  assert.match(moveInto(view, viewKey(view, "lint"), baseKey("review")).error, /Change it/);
  assert.equal(newRow(view, "shell").name, "shell-1");
  const nodes = layout(view);
  const group = nodes.find(node => node.id === baseKey("review"));
  assert.deepEqual(dropTarget(view, nodes, { x: group.position.x + 20, y: group.position.y + 20 }, "agent"), { onto: null });
});

test("a base step is changed, and the change undone", () => {
  let view = mergeView(specToForm("docs", extending), base);
  const { form: changed, key } = changeBase(view, baseKey("publish"));
  view = updateRow(changed, key, { condition: "inputs.ship == 'yes'" });
  let saved = formToSpec(unmergeView(view)).steps;
  assert.deepEqual(saved.find(step => step.name === "publish"), { name: "publish", if: "inputs.ship == 'yes'" });
  assert.equal(canRemove(view, key), true);
  view = remove(view, key);
  assert.equal(view.steps.find(row => row.name === "publish").key, baseKey("publish"));
  saved = formToSpec(unmergeView(view)).steps;
  assert.equal(saved.some(step => step.name === "publish"), false, "undone, the base step is as it was");
  // A step that takes a base step's place whole is edited as a step of its own.
  view = mergeView(specToForm("docs", { extends: "default", steps: [{ name: "review", parallel: [{ name: "a", agent: "x" }, { name: "b", run: "b.sh" }] }] }), base);
  const review = view.steps.find(row => row.name === "review");
  assert.equal(review.locked, undefined);
  assert.equal(addInside(view, review.key, newRow(view, "shell")).steps[2].branches.length, 3);
  assert.equal(remove(view, review.key).steps[2].key, baseKey("review"));
});

test("an extending pipeline's layout keeps where its base steps go", () => {
  const form = specToForm("docs", { ...extending, layout: { checkout: { x: 1, y: 2 }, lint: { x: 3, y: 4 } } });
  assert.deepEqual(form.pins[baseKey("checkout")], { x: 1, y: 2 });
  assert.deepEqual(formToSpec(form).layout, { lint: { x: 3, y: 4 }, checkout: { x: 1, y: 2 } });
});

test("a step's condition is an If in front of it, with a way past it", () => {
  let form = specToForm("ship", { steps: [{ name: "plan", run: "plan.sh" }, { name: "spec", if: "steps.plan.outputs.mode == 'full'", agent: "writer" }, { name: "build", run: "make" }] });
  const nodes = layout(form);
  const spec = nodes.find(node => node.id === key(form, "spec"));
  const decide = nodes.find(node => node.id === ifId(key(form, "spec")));
  assert.equal(decide.kind, "condition");
  assert.ok(decide.position.y + decide.height < spec.position.y, "the If is above its step");
  assert.deepEqual(wires(form).map(wire => [wire.source, wire.target, wire.branch || ""]), [
    [startId, key(form, "plan"), ""],
    [key(form, "plan"), ifId(key(form, "spec")), ""],
    [ifId(key(form, "spec")), key(form, "spec"), "yes"],
    [ifId(key(form, "spec")), key(form, "build"), "no"],
    [key(form, "spec"), key(form, "build"), ""],
    [key(form, "build"), endId, ""],
  ]);
  // Moving the step takes its If with it.
  const pinned = layout(form, { [key(form, "spec")]: { x: 300, y: 500 } });
  assert.equal(pinned.find(node => node.id === ifId(key(form, "spec"))).position.y < 500, true);

  // An If added is open until it has a condition, which saving asks for.
  form = addIf(form, key(form, "build")).form;
  assert.deepEqual(conditionOf(findRow(form, key(form, "build")).row), { text: "", open: true });
  assert.match(formProblems({ ...form, description: "d" }).join(" "), /build: write the If's condition/);
  form = updateRow(form, key(form, "build"), { condition: "steps.spec.outcome == 'success'" });
  assert.equal(formToSpec(form).steps[2].if, "steps.spec.outcome == 'success'");
  form = removeIf(form, key(form, "spec"));
  assert.equal(formToSpec(form).steps[1].if, undefined);
  assert.equal(conditionOf(findRow(form, key(form, "spec")).row), null);
});

test("an If on a base step changes the base step", () => {
  const conditioned = { ...base, steps: base.steps.map(step => step.name === "publish" ? { ...step, if: "inputs.ship == 'yes'" } : step) };
  let view = mergeView(specToForm("docs", { extends: "default", steps: [] }), conditioned);
  assert.deepEqual(conditionOf(view.steps.find(row => row.name === "publish")), { text: "inputs.ship == 'yes'", open: false });
  // Adding an If to a base step without one changes it.
  const added = addIf(view, baseKey("implement"));
  assert.notEqual(added.key, baseKey("implement"));
  view = updateRow(added.form, added.key, { condition: "inputs.docs == 'no'" });
  // Removing a base step's If clears it for this pipeline.
  const changed = changeBase(view, baseKey("publish"));
  view = removeIf(changed.form, changed.key);
  assert.equal(conditionOf(view.steps.find(row => row.name === "publish")), null);
  assert.deepEqual(formToSpec(unmergeView(view)).steps, [{ name: "implement", if: "inputs.docs == 'no'" }, { name: "publish", if: "" }]);
});
