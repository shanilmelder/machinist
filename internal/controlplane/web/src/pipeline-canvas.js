// The pipeline canvas draws a pipeline's steps as nodes a person drags around
// and wires together. A pipeline still runs its steps in order, so the order
// is what the form keeps: form.steps are the steps wired between the start
// and the end, in turn, and form.loose are steps on the canvas that are not
// wired in yet, which a job would not run. Wiring a step moves it in that
// order; where a node sits is only where it is drawn.
//
// These functions lay the steps out, and change the form for each thing a
// person does on the canvas. Each returns a new form, and leaves the old one
// as it was.

import { emptyStep, endId, maxBranches, maxLoopSteps, minBranches, startId, withKind } from "./pipeline-editor.js";

export { endId, startId } from "./pipeline-editor.js";

// The sizes the layout works in. The nodes are drawn at exactly these.
export const nodeWidth = 248;
export const nodeHeight = 64;
export const terminalWidth = 168;
export const terminalHeight = 40;
const rowGap = 56;
const innerGap = 36;
const branchGap = 16;
const padding = 16;
export const containerHead = 60;
export const ifWidth = 232;
export const ifHeight = 40;
const ifGap = 30;
const containerFoot = 44;
const looseColumn = 360;

// The kinds that can go inside a group or a loop.
export function canNest(kind) {
  return kind === "agent" || kind === "shell";
}

// stepName makes a name for a new step of a kind that no step has yet:
// agent-1, shell-2, loop-1.
export function stepName(form, kind) {
  const taken = new Set(allRows(form).map(row => row.name.trim()));
  const stem = { group: "parallel", change: "change" }[kind] || kind;
  for (let n = 1; ; n++) {
    if (!taken.has(`${stem}-${n}`)) return `${stem}-${n}`;
  }
}

// newRow is a new step of a kind, named, ready to drop on the canvas.
export function newRow(form, kind) {
  const row = emptyStep(kind);
  row.name = stepName(form, kind);
  if (kind === "gate") row.gateMessage = "Approve to go on?";
  // A new group's or loop's steps need names too, and different ones.
  let draft = { ...form, loose: [...(form.loose || []), row] };
  row.branches = row.branches.map(branch => {
    const named = { ...branch, name: stepName(draft, branch.kind) };
    draft = { ...draft, loose: [...draft.loose, named] };
    return named;
  });
  return row;
}

// changeKind makes a step another kind. A step that becomes a group or loop
// gets steps inside it, named as new steps are.
export function changeKind(form, key, kind) {
  const found = findRow(form, key);
  if (!found) return form;
  const changed = withKind(found.row, kind);
  let draft = updateRow(form, key, changed);
  const branches = changed.branches.map(branch => {
    if (branch.name.trim()) return branch;
    const named = { ...branch, name: stepName(draft, branch.kind) };
    draft = { ...draft, loose: [...(draft.loose || []), named] };
    return named;
  });
  return updateRow(form, key, { ...changed, branches });
}

// allRows lists every step on the canvas, wired or not, with the steps inside
// groups and loops.
export function allRows(form) {
  const rows = [];
  const walk = list => list.forEach(row => { rows.push(row); walk(row.branches || []); });
  walk(form.steps);
  walk(form.loose || []);
  return rows;
}

// findRow finds a step anywhere on the canvas: where it is, and the group or
// loop it is in, if any.
export function findRow(form, key) {
  for (const list of ["steps", "loose"]) {
    const rows = form[list] || [];
    for (let index = 0; index < rows.length; index++) {
      const row = rows[index];
      if (row.key === key) return { row, list, index, parent: null };
      const inner = (row.branches || []).findIndex(branch => branch.key === key);
      if (inner >= 0) return { row: row.branches[inner], list, index: inner, parent: row };
    }
  }
  return null;
}

function replaceTop(form, key, change) {
  const map = rows => rows.map(row => row.key === key ? change(row) : row);
  return { ...form, steps: map(form.steps), loose: map(form.loose || []) };
}

// takeOut removes a step from wherever it is, and gives it back.
function takeOut(form, key) {
  const found = findRow(form, key);
  if (!found) return [form, null];
  if (found.parent) {
    return [replaceTop(form, found.parent.key, parent => ({ ...parent, branches: parent.branches.filter(branch => branch.key !== key) })), found.row];
  }
  return [{ ...form, [found.list]: form[found.list].filter(row => row.key !== key) }, found.row];
}

function insertInChain(form, row, index) {
  const steps = form.steps.slice();
  steps.splice(Math.max(0, Math.min(index, steps.length)), 0, row);
  return { ...form, steps };
}

// connect wires source to target: the target runs straight after the source.
// A step that is not wired in yet joins the order there, and one that is
// moves. It returns the form unchanged, with an error, for a wire the order
// cannot take.
export function connect(form, source, target) {
  if (!source || !target || source === target || source === endId || target === startId) return { form };
  if (source === startId && target === endId) return { form, error: "Put a step between the start and the end." };
  const from = source === startId ? null : findRow(form, source);
  const to = target === endId ? null : findRow(form, target);
  if (from?.parent || to?.parent) return { form, error: "Steps in a group or a loop are wired by the group or loop. Wire the group or loop itself." };
  if (to?.row.from) return { form, error: `${to.row.name} comes from ${to.row.from}, so it runs where it is. Wire your own steps around it.` };
  if (target === endId) {
    if (from.row.from) return { form, error: `${from.row.name} comes from ${from.row.from}, so it runs where it is.` };
    const [rest, row] = takeOut(form, source);
    return { form: insertInChain(rest, row, rest.steps.length) };
  }
  if (source === startId) {
    const [rest, row] = takeOut(form, target);
    return { form: insertInChain(rest, row, 0) };
  }
  if (from.list === "steps") {
    const [rest, row] = takeOut(form, target);
    const at = rest.steps.findIndex(step => step.key === source);
    return { form: insertInChain(rest, row, at + 1) };
  }
  if (to.list === "steps") {
    if (from.row.from) return { form, error: `${from.row.name} comes from ${from.row.from}, so it runs where it is.` };
    const [rest, row] = takeOut(form, source);
    const at = rest.steps.findIndex(step => step.key === target);
    return { form: insertInChain(rest, row, at) };
  }
  return { form, error: "Wire one of these steps into the flow first, from the start or another step." };
}

// detach takes a step out of the order, and leaves it on the canvas. The
// steps either side of it are wired to each other.
export function detach(form, key) {
  const found = findRow(form, key);
  if (!found || found.list !== "steps" || found.parent || found.row.from) return form;
  const [rest, row] = takeOut(form, key);
  return { ...rest, loose: [...(rest.loose || []), row] };
}

// remove deletes a step, and the steps inside it. Removing a change to a base
// step undoes it, and a base step as it is stays.
export function remove(form, key) {
  const found = findRow(form, key);
  if (!found || locked({ row: {}, parent: found.parent })) return form;
  if (found.row.from) return found.row.restore ? replaceTop(form, key, () => found.row.restore) : form;
  if (found.parent) {
    const fewest = found.parent.kind === "loop" ? 1 : minBranches;
    if (found.parent.branches.length <= fewest) return form;
  }
  return takeOut(form, key)[0];
}

// canRemove says whether a step can go: a group keeps two branches and a loop
// one step.
export function canRemove(form, key) {
  const found = findRow(form, key);
  if (!found || found.parent?.locked) return false;
  if (found.row.from) return Boolean(found.row.restore);
  if (!found.parent) return true;
  return found.parent.branches.length > (found.parent.kind === "loop" ? 1 : minBranches);
}

// insertAfter puts a new step in the order straight after another, or first
// for the start. Inside a loop, after names a step of the loop, or the loop
// itself to go first.
export function insertAfter(form, after, row, container = null) {
  if (container) return addInside(form, container, row, after === container ? 0 : undefined, after);
  if (findRow(form, after)?.parent) return form;
  if (after === startId || !after) return insertInChain(form, row, 0);
  const at = form.steps.findIndex(step => step.key === after);
  return insertInChain(form, row, at < 0 ? form.steps.length : at + 1);
}

// append puts a new step last in the order.
export function append(form, row) {
  return insertInChain(form, row, form.steps.length);
}

// place puts a new step on the canvas without wiring it in.
export function place(form, row) {
  return { ...form, loose: [...(form.loose || []), row] };
}

// room says whether a group or loop can take another step.
export function room(container) {
  return container.branches.length < (container.kind === "loop" ? maxLoopSteps : maxBranches);
}

// addInside adds a step to a group's branches or a loop's steps: last, at an
// index, or after one of its steps.
export function addInside(form, containerKey, row, index, afterKey) {
  const found = findRow(form, containerKey);
  if (!found || found.parent || found.row.locked || !room(found.row) || !canNest(row.kind)) return form;
  return replaceTop(form, containerKey, container => {
    const branches = container.branches.slice();
    let at = index ?? branches.length;
    if (afterKey && afterKey !== containerKey) at = branches.findIndex(branch => branch.key === afterKey) + 1;
    branches.splice(at, 0, row);
    return { ...container, branches };
  });
}

// moveInto moves a step into a group or loop, last. Only agent and shell
// steps can go in, and only while the group or loop has room.
export function moveInto(form, key, containerKey) {
  const found = findRow(form, key);
  const container = findRow(form, containerKey);
  if (!found || !container || container.parent || key === containerKey) return { form };
  if (found.parent?.key === containerKey) return { form };
  if (found.row.from || found.parent?.locked) return { form, error: `${found.row.name} comes from the base pipeline, so it stays where it is.` };
  if (container.row.locked) return { form, error: `${container.row.name} comes from ${container.row.from}. Change it to put steps in it.` };
  if (!canNest(found.row.kind)) return { form, error: "Only agent and shell steps go inside a group or a loop." };
  if (!room(container.row)) return { form, error: `${container.row.name || "That"} ${container.row.kind === "loop" ? "loop" : "group"} is full.` };
  if (found.parent && !canRemove(form, key)) return { form, error: `${found.parent.name} needs that step.` };
  const [rest, row] = takeOut(form, key);
  return { form: addInside(rest, containerKey, row) };
}

// moveOut takes a step out of its group or loop, and wires it in straight
// after it.
export function moveOut(form, key) {
  const found = findRow(form, key);
  if (!found?.parent || found.parent.locked || !canRemove(form, key)) return form;
  const [rest, row] = takeOut(form, key);
  if (found.list === "loose") return { ...rest, loose: [...rest.loose, row] };
  const at = rest.steps.findIndex(step => step.key === found.parent.key);
  return insertInChain(rest, row, at + 1);
}

// moveWithin moves a loop's step or a group's branch up or down.
export function moveWithin(form, key, by) {
  const found = findRow(form, key);
  if (!found?.parent || found.parent.locked) return form;
  const to = found.index + by;
  if (to < 0 || to >= found.parent.branches.length) return form;
  return replaceTop(form, found.parent.key, container => {
    const branches = container.branches.slice();
    const [row] = branches.splice(found.index, 1);
    branches.splice(to, 0, row);
    return { ...container, branches };
  });
}

// updateRow changes a step anywhere on the canvas.
export function updateRow(form, key, patch) {
  const found = findRow(form, key);
  if (!found) return form;
  if (found.parent) {
    return replaceTop(form, found.parent.key, container => ({ ...container, branches: container.branches.map(branch => branch.key === key ? { ...branch, ...patch } : branch) }));
  }
  return replaceTop(form, key, row => row.change ? { ...row, change: { ...row.change, ...patch } } : { ...row, ...patch });
}

// The size a step is drawn at: a group or loop is big enough for its steps.
export function sizeOf(row) {
  const count = row.branches?.length || 0;
  if (row.kind === "group") {
    return { width: Math.max(nodeWidth + 2 * padding, count * nodeWidth + (count - 1) * branchGap + 2 * padding), height: containerHead + nodeHeight + containerFoot };
  }
  if (row.kind === "loop") {
    return { width: nodeWidth + 2 * padding, height: containerHead + count * nodeHeight + Math.max(0, count - 1) * innerGap + containerFoot };
  }
  return { width: nodeWidth, height: nodeHeight };
}

function childPosition(row, index) {
  if (row.kind === "group") return { x: padding + index * (nodeWidth + branchGap), y: containerHead };
  return { x: padding, y: containerHead + index * (nodeHeight + innerGap) };
}

// layout places the steps for drawing: the start, the steps in order down a
// column, the end, and the steps not wired in beside them. pins are where a
// person dragged a step to, by key; a pinned step stays there. Each node
// carries what it is: kind "start", "end", "step" or "container", with its
// row and, for a step inside another, the key of that one.
export function layout(form, pins = {}) {
  const nodes = [];
  const pinned = (key, position) => pins[key] || position;
  let y = 0;
  nodes.push({ id: startId, kind: "start", position: pinned(startId, { x: -terminalWidth / 2, y }), width: terminalWidth, height: terminalHeight });
  y += terminalHeight + rowGap;
  const add = (row, position, wired) => {
    const size = sizeOf(row);
    const container = row.kind === "group" || row.kind === "loop";
    nodes.push({ id: row.key, kind: container ? "container" : "step", row, wired, position: pinned(row.key, position), ...size });
    if (container) {
      row.branches.forEach((branch, index) => nodes.push({ id: branch.key, kind: "step", row: branch, wired, parent: row.key, inLoop: row.kind === "loop", position: childPosition(row, index), width: nodeWidth, height: nodeHeight }));
    }
    return size;
  };
  for (const row of form.steps) {
    const width = sizeOf(row).width;
    const conditioned = hasIf(row);
    if (conditioned) y += ifHeight + ifGap;
    const size = add(row, { x: -width / 2, y }, true);
    if (conditioned) {
      // The If sits above its step, wherever the step is put.
      const at = nodes.find(node => node.id === row.key).position;
      nodes.splice(nodes.findIndex(node => node.id === row.key), 0, { id: ifId(row.key), kind: "condition", row, wired: true, position: ifPosition(at, width), width: ifWidth, height: ifHeight });
    }
    y += size.height + rowGap;
  }
  nodes.push({ id: endId, kind: "end", position: pinned(endId, { x: -terminalWidth / 2, y }), width: terminalWidth, height: terminalHeight });
  let looseY = 0;
  for (const row of form.loose || []) {
    const size = add(row, { x: looseColumn, y: looseY }, false);
    looseY += size.height + rowGap;
  }
  return nodes;
}

// wires lists what is wired to what: the start to the first step, each step
// to the next, the last to the end, and a loop's steps in turn. after says
// where a step put on the wire goes: after which step, and in which loop.
export function wires(form) {
  const list = [];
  const chain = [startId, ...form.steps.map(row => row.key), endId];
  const conditioned = new Set(form.steps.filter(hasIf).map(row => row.key));
  // A step with an If is entered through it.
  const entry = key => conditioned.has(key) ? ifId(key) : key;
  for (let index = 1; index < chain.length; index++) {
    const source = chain[index - 1];
    const step = chain[index];
    list.push({ id: `${source}->${entry(step)}`, source, target: entry(step), after: source, step, container: null });
    if (conditioned.has(step)) {
      list.push({ id: `${ifId(step)}->${step}`, source: ifId(step), target: step, after: source, step, container: null, branch: "yes" });
      list.push({ id: `${ifId(step)}->skip`, source: ifId(step), sourceHandle: "no", target: entry(chain[index + 1]), after: step, step: chain[index + 1], container: null, branch: "no", past: step });
    }
  }
  for (const row of [...form.steps, ...(form.loose || [])]) {
    if (row.kind !== "loop") continue;
    for (let index = 1; index < row.branches.length; index++) {
      const source = row.branches[index - 1].key;
      const target = row.branches[index].key;
      list.push({ id: `${source}->${target}`, source, target, after: source, container: row.key, locked: Boolean(row.locked) });
    }
  }
  return list;
}

// absolute gives a node's position on the canvas, adding its container's.
export function absolute(nodes, node) {
  if (!node.parent) return node.position;
  const parent = nodes.find(other => other.id === node.parent);
  return { x: parent.position.x + node.position.x, y: parent.position.y + node.position.y };
}

// dropTarget says where a step dropped at a point on the canvas goes: into a
// group or loop under it, onto a wire near it, or on its own.
export function dropTarget(form, nodes, point, kind) {
  for (const node of nodes) {
    if (node.kind !== "container") continue;
    const { x, y } = node.position;
    if (point.x >= x && point.x <= x + node.width && point.y >= y && point.y <= y + node.height) {
      return canNest(kind) && !node.row.locked ? { into: node.id } : { onto: null };
    }
  }
  let best = null;
  for (const wire of wires(form)) {
    if (wire.branch) continue;
    const from = nodes.find(node => node.id === wire.source);
    const to = nodes.find(node => node.id === wire.target);
    if (!from || !to) continue;
    const a = absolute(nodes, from);
    const b = absolute(nodes, to);
    const start = { x: a.x + from.width / 2, y: a.y + from.height };
    const end = { x: b.x + to.width / 2, y: b.y };
    const distance = segmentDistance(point, start, end);
    if (distance <= 48 && (!best || distance < best.distance)) best = { distance, wire };
  }
  if (best) return { after: best.wire.after, container: best.wire.container, step: best.wire.step };
  return { onto: null };
}

function segmentDistance(p, a, b) {
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  const length = dx * dx + dy * dy;
  const t = length ? Math.max(0, Math.min(1, ((p.x - a.x) * dx + (p.y - a.y) * dy) / length)) : 0;
  return Math.hypot(p.x - (a.x + t * dx), p.y - (a.y + t * dy));
}

// summary is the line under a step's name on its node.
export function summary(row, blocks = []) {
  switch (row.kind) {
    case "agent": return row.agent ? `Agent ${row.agent}` : "Pick an agent";
    case "shell": return row.run.trim() ? row.run.trim().split("\n")[0] : "Add a command";
    case "gate": return row.gateMessage.trim() || "Waits for approval";
    case "trigger": return row.triggerPipeline ? `Starts ${row.triggerPipeline}` : "Pick a pipeline to start";
    case "block": {
      const block = blocks.find(other => other.name === row.uses);
      return row.uses ? `${block?.spec.steps.length ?? "?"} steps from ${row.uses}` : "Pick a block";
    }
    case "group": return `${row.branches.length} branches side by side`;
    case "loop": return `Up to ${row.loopMax || "?"} times${row.loopUntil.trim() ? `, until ${row.loopUntil.trim()}` : ""}`;
    default: return "Changes the base step";
  }
}

// problemsOf picks out the problems that name a step.
export function problemsOf(problems, name) {
  const trimmed = name.trim();
  if (!trimmed) return [];
  return problems.filter(problem => problem.startsWith(`${trimmed}:`) || problem.startsWith(`Step "${trimmed}"`) || problem.startsWith(`${trimmed} is not connected`));
}

// A pipeline that extends another runs the base pipeline's steps, with its
// own steps put among them and changes made to some. The canvas draws all of
// them in the order a job runs them: mergeView makes that view of a form, and
// unmergeView turns a changed view back into the steps the form saves.
//
// In the view, a step that comes from the base has from set to the base's
// name. It stays where it is in the order. A base step as it is, and the
// steps inside it, are locked. A base step that the form changes carries the
// change: as change, for a change to some of its settings, in which case it
// is drawn as the base step and stays locked; or as the row itself, for a
// step that takes its place whole. Either way restore is the base step, which
// undoing the change brings back.

export function baseKey(name) {
  return `base:${name}`;
}

// baseRow makes a row of a base pipeline's step, as /api/v1/pipelines gives
// it, to draw and not to edit.
export function baseRow(step, from) {
  const kind = step.loop ? "loop" : step.parallel?.length ? "group" : step.gate ? "gate" : step.trigger ? "trigger" : step.run ? "shell" : "agent";
  const row = emptyStep(kind);
  Object.assign(row, {
    key: baseKey(step.name),
    name: step.name,
    from,
    locked: true,
    agent: step.agents?.[0]?.name || "",
    run: step.run || "",
    gateMessage: step.gate?.message || "",
    triggerPipeline: step.trigger?.pipeline || step.trigger?.preset || "",
    condition: step.if || "",
    continueOnError: step.continue_on_error ? "yes" : "",
    task: step.task || "",
    prompt: step.prompt || "",
    hide: (step.hide || []).join("\n"),
    branches: (step.loop?.steps || step.parallel || []).map(inner => baseRow(inner, from)),
  });
  if (step.loop) {
    row.loopMax = String(step.loop.max || "");
    row.loopUntil = step.loop.until || "";
  }
  return row;
}

// mergeView puts a form's steps among its base pipeline's, as the control
// plane does: a step named as a base step changes it where it is, one placed
// before or after a base step goes there, and the rest go last. base is the
// base pipeline as /api/v1/pipelines gives it. A form that extends nothing,
// or a base not loaded, is drawn as it is.
export function mergeView(form, base) {
  if (!form.extends || !base?.steps?.length) return form;
  const chain = base.steps.map(step => baseRow(step, base.name));
  const names = new Set(chain.map(row => row.name));
  const at = name => chain.findIndex(row => row.name === name);
  const afterCounts = {};
  for (const row of form.steps) {
    const name = row.name.trim();
    if (names.has(name)) {
      const index = at(name);
      const restore = chain[index].restore || chain[index];
      chain[index] = row.kind === "change"
        ? { ...restore, key: row.key, change: row, restore }
        : { ...row, from: base.name, restore };
      continue;
    }
    if (row.placement === "before" && names.has(row.anchor)) {
      chain.splice(at(row.anchor), 0, row);
    } else if (row.placement === "after" && names.has(row.anchor)) {
      afterCounts[row.anchor] = (afterCounts[row.anchor] || 0) + 1;
      chain.splice(at(row.anchor) + afterCounts[row.anchor], 0, row);
    } else {
      chain.push(row);
    }
  }
  return { ...form, steps: chain, merged: base.name };
}

const viewFields = ["from", "locked", "change", "restore"];
function ownRow(row) {
  const own = { ...row };
  for (const field of viewFields) delete own[field];
  return own;
}

// unmergeView turns a view back into the form's own steps: each change to a
// base step, and each step of its own, placed after the base step before it,
// or before the first one if it comes ahead of them all.
export function unmergeView(view) {
  if (!view.merged) return view;
  const firstBase = view.steps.find(row => row.from)?.name;
  let lastBase = null;
  const steps = [];
  for (const row of view.steps) {
    if (row.from) {
      lastBase = row.name;
      if (row.change) steps.push(row.change);
      else if (!row.locked) steps.push(ownRow(row));
      continue;
    }
    const placed = lastBase ? { placement: "after", anchor: lastBase } : firstBase ? { placement: "before", anchor: firstBase } : { placement: "", anchor: "" };
    steps.push({ ...ownRow(row), ...placed });
  }
  const form = { ...view, steps, loose: (view.loose || []).map(ownRow) };
  delete form.merged;
  return form;
}

// changeBase starts a change to a base step: settings set on it change the
// base step's, and the rest stay as they are. It gives the key of the change.
export function changeBase(view, key) {
  const found = findRow(view, key);
  if (!found || found.parent || !found.row.from || !found.row.locked || found.row.change) return { form: view, key };
  const change = { ...emptyStep("change"), name: found.row.name };
  const form = replaceTop(view, key, row => ({ ...row, key: change.key, change, restore: row }));
  return { form, key: change.key };
}

// locked says whether a step cannot be changed where it is: a base step, or
// one inside a base group or loop.
export function locked(found) {
  return Boolean(found?.row.locked || found?.parent?.locked);
}

// A step's condition is drawn as an If node in front of it: the job goes on
// to the step when it holds, and past it when it does not. It is saved as the
// step's if, so only the steps in the flow have one on the canvas; inside a
// group or loop, a step's condition is set in its panel.

export function ifId(key) {
  return `if:${key}`;
}

export function isIf(id) {
  return typeof id === "string" && id.startsWith("if:");
}

// stepOfIf is the key of the step an If decides on.
export function stepOfIf(id) {
  return id.slice(3);
}

function ifPosition(at, width) {
  return { x: at.x + (width - ifWidth) / 2, y: at.y - ifHeight - ifGap };
}

// ifAbove is where a step's If goes when the step is at a point.
export function ifAbove(at, row) {
  return ifPosition(at, sizeOf(row).width);
}

// conditionOf is the condition a step runs under, as the canvas draws it:
// its text, and whether it is an If not written yet. A change to a base step
// that sets no condition keeps the base step's, or clears it.
export function conditionOf(row) {
  const own = row.change || row;
  if (own.condition.trim() || own.conditionOpen) return { text: own.condition.trim(), open: Boolean(own.conditionOpen) };
  if (row.change && !own.clearCondition && row.condition.trim()) return { text: row.condition.trim(), open: false, inherited: true };
  return null;
}

export function hasIf(row) {
  return Boolean(conditionOf(row));
}

// addIf puts an If in front of a step, to write its condition in. A base step
// is changed first, so the If is this pipeline's.
export function addIf(form, key) {
  let found = findRow(form, key);
  if (!found || found.parent || hasIf(found.row)) return { form, key };
  let next = form;
  if (found.row.locked && !found.row.change) {
    const changed = changeBase(form, key);
    next = changed.form;
    key = changed.key;
    found = findRow(next, key);
  }
  return { form: updateRow(next, key, { conditionOpen: true }), key };
}

// removeIf takes a step's If away, so it runs every time. On a step that
// changes a base step with a condition, that clears the base step's.
export function removeIf(form, key) {
  const found = findRow(form, key);
  if (!found || (found.row.locked && !found.row.change)) return form;
  const base = found.row.restore || null;
  return updateRow(form, key, { condition: "", conditionOpen: false, clearCondition: Boolean(base?.condition.trim()) });
}

// canIf says whether an If can go in front of a step: one in the flow with
// none yet.
export function canIf(form, key) {
  const found = findRow(form, key);
  return Boolean(found && !found.parent && found.list === "steps" && !hasIf(found.row));
}
