// The pipeline editor works on a form: the stored pipeline spec, unpacked into
// plain rows a person edits. specToForm and formToSpec turn one into the
// other, and keep keys the editor never shows, so nothing is lost on a save.

export const namePattern = /^[A-Za-z0-9][A-Za-z0-9_-]*$/;
export const inputNamePattern = /^[a-z][a-z0-9_]*$/;
export const durationPattern = /^(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/;

// A step does one of seven things. In a pipeline that extends another, a
// step may also only change the base step of the same name. A group's
// branches are agent or shell steps, a loop's steps may also be gates, and a
// block's steps cannot use another block.
export const stepKinds = [
  ["agent", "Agent"],
  ["shell", "Shell"],
  ["group", "Parallel"],
  ["loop", "Loop"],
  ["gate", "Gate"],
  ["trigger", "Trigger"],
  ["block", "Block"],
];
export const blockStepKinds = stepKinds.filter(([kind]) => kind !== "block");
export const branchKinds = stepKinds.filter(([kind]) => kind === "agent" || kind === "shell");
export const loopStepKinds = stepKinds.filter(([kind]) => kind === "agent" || kind === "shell" || kind === "gate");

// The limits on a group's branches.
export const minBranches = 2;
export const maxBranches = 8;

// The limits on a loop.
export const maxLoopTimes = 10;
export const maxLoopSteps = 16;
export const changeKind = ["change", "Change base step"];

let lastKey = 0;
function key() {
  lastKey += 1;
  return `k${lastKey}`;
}

function varsToRows(vars) {
  return Object.entries(vars || {}).sort(([a], [b]) => a.localeCompare(b)).map(([name, value]) => ({ key: key(), name, value }));
}

function rowsToVars(rows) {
  const vars = {};
  for (const row of rows) {
    const name = row.name.trim();
    if (name) vars[name] = row.value;
  }
  return vars;
}

export function emptyStep(kind = "agent") {
  return {
    key: key(),
    name: "",
    kind,
    agent: "",
    run: "",
    gateMessage: "",
    gateTimeout: "",
    gateDetails: "",
    triggerPipeline: "",
    triggerVars: [],
    clearTriggerVars: false,
    placement: "",
    anchor: "",
    timeout: "",
    idleTimeout: "",
    harness: "",
    model: "",
    // condition is the step's if. In a pipeline that extends another, an
    // empty condition with clearCondition clears the base step's.
    condition: "",
    clearCondition: false,
    // continueOnError is "yes", "no", or "" to leave it as it is: off for a
    // new step, the base step's for one that changes it.
    continueOnError: "",
    // task is the file in $MACHINIST_DIR an agent works on instead of the
    // job's prompt; hide is the paths kept out of the working tree, one per
    // line. In a pipeline that extends another, clearTask and clearHide clear
    // the base step's.
    task: "",
    clearTask: false,
    // prompt is added to the system prompt of the agents the step runs, for
    // this step alone. In a pipeline that extends another, clearPrompt
    // clears the base step's.
    prompt: "",
    clearPrompt: false,
    hide: "",
    clearHide: false,
    // image is the container image the step runs in instead of the job's;
    // services are containers that start beside it. In a pipeline that
    // extends another, clearImage and clearServices clear the base step's.
    image: "",
    clearImage: false,
    services: [],
    clearServices: false,
    // branches are a group's steps, which run side by side, or a loop's,
    // which run in turn.
    branches: kind === "group" ? [emptyStep("agent"), emptyStep("agent")] : kind === "loop" ? [emptyStep("agent")] : [],
    // loopMax and loopUntil are how many times a loop may run, and the
    // condition that ends it.
    loopMax: "3",
    loopUntil: "",
    // uses names the block whose steps take this step's place.
    uses: "",
  };
}

// withKind changes a step's kind. A step that becomes a group starts with two
// empty branches, and one that becomes a loop with one step.
export function withKind(step, kind) {
  if (kind === "group" && step.branches.length === 0) return { ...step, kind, branches: [emptyStep("agent"), emptyStep("agent")] };
  if (kind === "loop" && step.branches.length === 0) return { ...step, kind, branches: [emptyStep("agent")] };
  return { ...step, kind };
}

// emptyService is a service row. env is its variables, one NAME=value a
// line.
export function emptyService() {
  return { key: key(), name: "", image: "", run: "", port: "", readyTimeout: "", workspace: false, env: "" };
}

function serviceToRow(service) {
  return {
    ...emptyService(),
    name: service.name || "",
    image: service.image || "",
    run: service.run || "",
    port: service.port ? String(service.port) : "",
    readyTimeout: service.ready_timeout || "",
    workspace: Boolean(service.workspace),
    env: Object.entries(service.env || {}).map(([name, value]) => `${name}=${value}`).join("\n"),
  };
}

// serviceEnv reads a service's env field: NAME=value, one a line. A line with
// no = is kept with an empty name, so formProblems can point at it.
export function serviceEnv(text) {
  const env = {};
  const bad = [];
  for (const line of text.split("\n")) {
    if (!line.trim()) continue;
    const at = line.indexOf("=");
    const name = at < 0 ? "" : line.slice(0, at).trim();
    if (!envNamePattern.test(name)) bad.push(line.trim());
    else env[name] = line.slice(at + 1);
  }
  return { env, bad };
}

function rowToService(row) {
  const service = { name: row.name.trim(), image: row.image.trim() };
  if (row.run.trim()) service.run = row.run.trim();
  const { env } = serviceEnv(row.env);
  if (Object.keys(env).length > 0) service.env = env;
  if (row.port.trim()) service.port = Number(row.port.trim());
  if (row.readyTimeout.trim()) service.ready_timeout = row.readyTimeout.trim();
  if (row.workspace) service.workspace = true;
  return service;
}

export function emptyVar() {
  return { key: key(), name: "", value: "" };
}

export function emptyInput() {
  return { key: key(), name: "", description: "", required: false, default: "" };
}

export function emptyTarget() {
  return { key: key(), pipeline: "", vars: [] };
}

function stepKindOf(step) {
  if (step.uses) return "block";
  if (step.loop) return "loop";
  if (step.parallel) return "group";
  if (step.gate) return "gate";
  if (step.trigger) return "trigger";
  if (step.agent) return "agent";
  if (step.run) return "shell";
  return "change";
}

function stepToRow(step) {
  const row = emptyStep(stepKindOf(step));
  row.name = step.name || "";
  row.agent = step.agent || "";
  row.run = step.run || "";
  row.gateMessage = step.gate?.message ?? "";
  row.gateTimeout = step.gate?.timeout ?? "";
  row.gateDetails = step.gate?.details ?? "";
  row.triggerPipeline = step.trigger?.pipeline || "";
  row.triggerVars = varsToRows(step.trigger?.vars);
  row.clearTriggerVars = Boolean(step.trigger?.vars && Object.keys(step.trigger.vars).length === 0);
  row.placement = step.before ? "before" : step.after ? "after" : "";
  row.anchor = step.before || step.after || "";
  row.timeout = step.timeout || "";
  row.idleTimeout = step.idle_timeout || "";
  row.harness = step.harness || "";
  row.model = step.model || "";
  row.condition = step.if || "";
  row.clearCondition = step.if === "";
  row.continueOnError = step.continue_on_error === true ? "yes" : step.continue_on_error === false ? "no" : "";
  row.task = step.task || "";
  row.clearTask = step.task === "";
  row.prompt = step.prompt || "";
  row.clearPrompt = step.prompt === "";
  row.hide = (step.hide || []).join("\n");
  row.clearHide = Array.isArray(step.hide) && step.hide.length === 0;
  row.image = step.image || "";
  row.clearImage = step.image === "";
  row.services = (step.services || []).map(serviceToRow);
  row.clearServices = Array.isArray(step.services) && step.services.length === 0;
  row.uses = step.uses || "";
  row.branches = (step.loop?.steps || step.parallel || []).map(stepToRow);
  if (step.loop) {
    row.loopMax = step.loop.max ? String(step.loop.max) : "";
    row.loopUntil = step.loop.until || "";
  }
  return row;
}

// The kinds of step that can hide paths while they run: a group hides them
// from all its branches at once.
export function canHide(kind) {
  return kind === "agent" || kind === "shell" || kind === "change" || kind === "group";
}

// The kinds of step that can go on after failing: those that run a command,
// and a loop that runs out of tries.
export function canContinueOnError(kind) {
  return kind === "agent" || kind === "shell" || kind === "change" || kind === "loop";
}

// The kinds of step that can be given a prompt: those that run agents, or
// a command that may.
export function canHavePrompt(kind) {
  return kind === "agent" || kind === "shell" || kind === "change";
}

// The kinds of step that can run in an image of their own and have services:
// those that run a command.
export function canHaveImage(kind) {
  return kind === "agent" || kind === "shell" || kind === "change";
}

// imagePattern mirrors the server's check on an image reference.
export const imagePattern = /^[A-Za-z0-9][A-Za-z0-9._/:@-]*$/;
export const maxImageLength = 512;
// serviceNamePattern is a host name a step reaches its service by.
export const serviceNamePattern = /^[a-z][a-z0-9-]{0,62}$/;
export const envNamePattern = /^[A-Za-z_][A-Za-z0-9_]*$/;
export const maxServices = 8;

// imageProblem says what is wrong with an image reference, or "" when
// nothing is.
export function imageProblem(image) {
  if (image.length > maxImageLength) return `must be under ${maxImageLength} characters`;
  if (!imagePattern.test(image)) return "is not an image reference such as registry.example.com/team/rust:1.92";
  return "";
}

// maxStepPrompt is the most a step's prompt may hold, in bytes.
export const maxStepPrompt = 32 << 10;

// The kinds of step that can be given a task file: an agent, or a change to
// a base step that may be one.
export function canHaveTask(kind) {
  return kind === "agent" || kind === "change";
}

// hidePaths splits the hide field into paths, one per line or comma.
export function hidePaths(text) {
  return [...new Set(text.split(/[\n,]/).map(path => path.trim().replace(/\/+$/, "")).filter(Boolean))];
}

const stepPathPattern = /^[A-Za-z0-9_.-]+(\/[A-Za-z0-9_.-]+)*$/;

// validStepPath mirrors the server's check on task and hide paths.
export function validStepPath(path) {
  return path.length <= 256 && stepPathPattern.test(path) && !path.split("/").some(segment => segment === "." || segment === "..");
}

// The control-directory names the runner writes for every run, which a
// pipeline cannot keep, and how many paths it may keep. The server checks
// the same.
const reservedKeepRoots = ["agents", "prompts", "scripts", "mcp", "branches", "prompt.md", "steps.json"];
export const maxKeptPaths = 8;

// keepProblem says what is wrong with a kept path, or "" when nothing is.
export function keepProblem(path) {
  if (!validStepPath(path)) return `Keep "${path}" must be a path inside $MACHINIST_DIR, such as orch.`;
  if (reservedKeepRoots.includes(path.split("/")[0])) return `Keep "${path}": the runner writes it for every run, so it cannot be kept.`;
  return "";
}

// specToForm unpacks a stored pipeline for editing.
export function specToForm(name = "", spec = {}) {
  const form = {
    name,
    description: spec.description || "",
    extends: spec.extends || "",
    timeout: spec.timeout || "",
    harness: spec.harness || "",
    model: spec.model || "",
    setRunsOn: Array.isArray(spec.runs_on),
    runsOn: (spec.runs_on || []).join(", "),
    // setRules is an extending pipeline that replaces its base's rules.
    setRules: Array.isArray(spec.rules),
    rules: [...(spec.rules || [])],
    inputs: Object.entries(spec.inputs || {}).sort(([a], [b]) => a.localeCompare(b)).map(([inputName, input]) => ({
      key: key(),
      name: inputName,
      description: input.description || "",
      required: input.default === undefined || input.default === null,
      default: input.default ?? "",
    })),
    budgetCost: spec.budget?.cost != null ? String(spec.budget.cost) : "",
    budgetTokens: spec.budget?.tokens != null ? String(spec.budget.tokens) : "",
    // setKeep is an extending pipeline that replaces its base's kept paths.
    setKeep: Array.isArray(spec.keep),
    keep: (spec.keep || []).join(", "),
    // setImage is an extending pipeline that replaces its base's image.
    setImage: typeof spec.image === "string",
    image: spec.image || "",
    setOnMerge: Array.isArray(spec.on_merge),
    onMerge: (spec.on_merge || []).map(target => ({ key: key(), pipeline: target.pipeline || "", vars: varsToRows(target.vars) })),
    steps: (spec.steps || []).map(stepToRow),
    // loose are steps on the canvas not wired into the order yet. They are
    // not saved; a form with any cannot be.
    loose: [],
  };
  form.pins = pinsFromLayout(spec.layout, form);
  return form;
}

// The canvas's start and end, as its pins and wires name them.
export const startId = "start";
export const endId = "end";

// A pipeline's layout is where the canvas draws each step, by step name, with
// the start and end as ":start" and ":end". The form keeps it as pins by row
// key, so a renamed step keeps its place.
export function pinsFromLayout(layout, form) {
  const pins = {};
  if (!layout || typeof layout !== "object") return pins;
  const own = new Set();
  for (const row of form.steps) {
    const at = layout[row.name.trim()];
    own.add(row.name.trim());
    if (at) pins[row.key] = { x: at.x, y: at.y };
  }
  for (const id of [startId, endId]) if (layout[`:${id}`]) pins[id] = { ...layout[`:${id}`] };
  // The rest are the base pipeline's steps, in a pipeline that extends one.
  if (form.extends) {
    for (const [name, at] of Object.entries(layout)) {
      if (!name.startsWith(":") && !own.has(name)) pins[`base:${name}`] = { x: at.x, y: at.y };
    }
  }
  return pins;
}

// layoutOf is the layout to save: the pins of the steps the pipeline runs,
// at whole points.
export function layoutOf(form) {
  const pins = form.pins || {};
  const layout = {};
  const at = pin => ({ x: Math.round(pin.x), y: Math.round(pin.y) });
  for (const row of form.steps) {
    if (pins[row.key] && row.name.trim()) layout[row.name.trim()] = at(pins[row.key]);
  }
  for (const id of [startId, endId]) if (pins[id]) layout[`:${id}`] = at(pins[id]);
  if (form.extends) {
    for (const [key, pin] of Object.entries(pins)) {
      const name = key.startsWith("base:") ? key.slice(5) : "";
      if (name && !(name in layout)) layout[name] = at(pin);
    }
  }
  return layout;
}

// emptyForm is a new pipeline's form, with one agent step to start from.
export function emptyForm() {
  const form = specToForm("", {});
  form.steps = [{ ...emptyStep("agent"), name: "agent-1" }];
  return form;
}

// labels reads the runner labels a person typed, split on commas or spaces.
export function labels(text) {
  return [...new Set(String(text || "").split(/[\s,]+/).map(label => label.trim()).filter(Boolean))];
}

function rowToStep(row, extending) {
  const step = { name: row.name.trim() };
  if (extending && row.placement && row.anchor) step[row.placement] = row.anchor;
  const harnessAndModel = () => {
    if (row.harness) step.harness = row.harness;
    if (row.model.trim()) step.model = row.model.trim();
  };
  const timeouts = () => {
    if (row.timeout.trim()) step.timeout = row.timeout.trim();
    if (row.idleTimeout.trim()) step.idle_timeout = row.idleTimeout.trim();
  };
  switch (row.kind) {
    case "agent":
      step.agent = row.agent;
      timeouts();
      harnessAndModel();
      break;
    case "shell":
      step.run = row.run;
      timeouts();
      harnessAndModel();
      break;
    case "gate": {
      const gate = {};
      if (row.gateMessage.trim()) gate.message = row.gateMessage.trim();
      if (row.gateTimeout.trim()) gate.timeout = row.gateTimeout.trim();
      if (row.gateDetails.trim()) gate.details = row.gateDetails.trim();
      step.gate = gate;
      break;
    }
    case "group":
      // A branch is whole, even in a pipeline that extends another.
      step.parallel = row.branches.map(branch => rowToStep(branch, false));
      break;
    case "loop":
      step.loop = { max: Number(row.loopMax.trim()) || 0, until: row.loopUntil.trim(), steps: row.branches.map(inner => rowToStep(inner, false)) };
      break;
    case "block":
      step.uses = row.uses;
      break;
    case "trigger": {
      const trigger = {};
      if (row.triggerPipeline) trigger.pipeline = row.triggerPipeline;
      const vars = rowsToVars(row.triggerVars);
      if (Object.keys(vars).length > 0) trigger.vars = vars;
      else if (extending && row.clearTriggerVars) trigger.vars = {};
      step.trigger = trigger;
      break;
    }
    default:
      // Changes the base step of the same name: only what is set here.
      timeouts();
      harnessAndModel();
  }
  const condition = row.condition.trim();
  if (condition) step.if = condition;
  else if (extending && row.clearCondition) step.if = "";
  if (canContinueOnError(row.kind)) {
    if (row.continueOnError === "yes") step.continue_on_error = true;
    else if (extending && row.continueOnError === "no") step.continue_on_error = false;
  }
  if (canHavePrompt(row.kind)) {
    const prompt = row.prompt.trim();
    if (prompt) step.prompt = prompt;
    else if (extending && row.clearPrompt) step.prompt = "";
  }
  if (canHide(row.kind)) {
    const hide = hidePaths(row.hide);
    if (hide.length > 0) step.hide = hide;
    else if (extending && row.clearHide) step.hide = [];
  }
  if (canHaveTask(row.kind)) {
    const task = row.task.trim();
    if (task) step.task = task;
    else if (extending && row.clearTask) step.task = "";
  }
  if (canHaveImage(row.kind)) {
    const image = row.image.trim();
    if (image) step.image = image;
    else if (extending && row.clearImage) step.image = "";
    if (row.services.length > 0) step.services = row.services.map(rowToService);
    else if (extending && row.clearServices) step.services = [];
  }
  return step;
}

// promptNames are the names of the shared prompts among the factory's files,
// which a pipeline can follow as its rules.
export function promptNames(files = []) {
  return files
    .map(file => String(file.path || ""))
    .filter(path => path.startsWith("prompts/") && path.endsWith(".md"))
    .map(path => path.slice("prompts/".length, -".md".length))
    .sort((a, b) => a.localeCompare(b));
}

// withRule turns one prompt on or off in a pipeline's rules. They keep the
// order they were chosen in, which is the order agents read them.
export function withRule(rules, name, on) {
  const others = rules.filter(rule => rule !== name);
  return on ? [...others, name] : others;
}

// formToSpec packs the form into the pipeline spec the API stores.
export function formToSpec(form) {
  const extending = Boolean(form.extends);
  const spec = {};
  if (form.description.trim()) spec.description = form.description.trim().replace(/\s+/g, " ");
  if (extending) spec.extends = form.extends;
  if (form.timeout.trim()) spec.timeout = form.timeout.trim();
  if (form.harness) spec.harness = form.harness;
  if (form.model.trim()) spec.model = form.model.trim();
  const runsOn = labels(form.runsOn);
  if (runsOn.length > 0 || (extending && form.setRunsOn)) spec.runs_on = runsOn;
  if (form.rules.length > 0 || (extending && form.setRules)) spec.rules = [...form.rules];
  if (form.inputs.length > 0) {
    spec.inputs = {};
    for (const input of form.inputs) {
      const name = input.name.trim();
      if (!name) continue;
      const entry = {};
      if (input.description.trim()) entry.description = input.description.trim();
      if (!input.required) entry.default = input.default;
      spec.inputs[name] = entry;
    }
  }
  const onMerge = form.onMerge.filter(target => target.pipeline).map(target => {
    const vars = rowsToVars(target.vars);
    return Object.keys(vars).length > 0 ? { pipeline: target.pipeline, vars } : { pipeline: target.pipeline };
  });
  if (onMerge.length > 0 || (extending && form.setOnMerge)) spec.on_merge = onMerge;
  const budget = {};
  if (form.budgetCost.trim()) budget.cost = Number(form.budgetCost.trim());
  if (form.budgetTokens.trim()) budget.tokens = Number(form.budgetTokens.trim());
  if (Object.keys(budget).length > 0) spec.budget = budget;
  const keep = hidePaths(form.keep);
  if (keep.length > 0 || (extending && form.setKeep)) spec.keep = keep;
  const image = form.image.trim();
  if (image || (extending && form.setImage)) spec.image = image;
  if (form.steps.length > 0) spec.steps = form.steps.map(row => rowToStep(row, extending));
  const layout = layoutOf(form);
  if (Object.keys(layout).length > 0) spec.layout = layout;
  return spec;
}

// moveItem returns a copy of list with the item at from moved to to.
export function moveItem(list, from, to) {
  if (from === to || from < 0 || to < 0 || from >= list.length || to >= list.length) return list;
  const next = list.slice();
  const [item] = next.splice(from, 1);
  next.splice(to, 0, item);
  return next;
}

// formProblems lists what will keep the form from saving, before the server
// is asked. The server checks everything again and has the last word. what
// is "pipeline", or "block" for a block's form.
export function formProblems(form, what = "pipeline") {
  const problems = [];
  const name = form.name.trim();
  if (!name) problems.push(`Give the ${what} a name.`);
  else if (!namePattern.test(name)) problems.push(`A ${what}'s name is letters, digits, dashes and underscores, starting with a letter or digit.`);
  if (what === "block" && !form.description.trim()) problems.push("Add a description: one sentence on what the block's steps do.");
  if (what === "pipeline" && !form.extends && !form.description.trim()) problems.push("Add a description: one sentence on what a job on this pipeline does.");
  if (!form.extends && form.steps.length === 0) problems.push("Add at least one step.");
  if (form.timeout.trim() && !durationPattern.test(form.timeout.trim())) problems.push(`Timeout "${form.timeout.trim()}" is not a duration such as 45m or 1h30m.`);
  if (form.budgetCost.trim() && !/^\d+(\.\d+)?$/.test(form.budgetCost.trim())) problems.push(`Budget "${form.budgetCost.trim()}" is not an amount of dollars, such as 5 or 2.50.`);
  if (form.budgetTokens.trim() && !/^\d+$/.test(form.budgetTokens.trim())) problems.push(`Budget "${form.budgetTokens.trim()}" is not a whole number of tokens.`);
  const keep = hidePaths(form.keep);
  for (const path of keep) {
    const problem = keepProblem(path);
    if (problem) problems.push(problem);
  }
  if (keep.length > maxKeptPaths) problems.push(`Keep at most ${maxKeptPaths} paths.`);
  const pipelineImage = form.image.trim();
  if (pipelineImage && imageProblem(pipelineImage)) problems.push(`Image "${pipelineImage}" ${imageProblem(pipelineImage)}.`);
  // serviceOwners finds a name two branches of one group both give a
  // service: they run at once, so it would answer for both.
  const serviceOwners = new Map();
  const inputNames = new Set();
  for (const input of form.inputs) {
    const inputName = input.name.trim();
    if (!inputName) problems.push("Every input needs a name.");
    else if (!inputNamePattern.test(inputName)) problems.push(`Input "${inputName}" must be lower case letters, digits and underscores, starting with a letter.`);
    else if (inputName === "repo") problems.push(`Input "repo" is reserved.`);
    else if (inputNames.has(inputName)) problems.push(`Input "${inputName}" is listed twice.`);
    inputNames.add(inputName);
  }
  const stepNames = new Set();
  // check reads one step; group names the group or loop it is in, and loop
  // says it is a loop's step, which may hide paths where a branch may not.
  const check = (step, index, group = "", loop = false) => {
    const stepName = step.name.trim();
    const label = stepName || (group ? `${group}: ${loop ? "step" : "branch"} ${index + 1}` : `Step ${index + 1}`);
    if (!stepName) problems.push(group ? `${label} needs a name.` : `Step ${index + 1} needs a name.`);
    else if (!namePattern.test(stepName)) problems.push(`Step "${stepName}": a name is letters, digits, dashes and underscores.`);
    else if (stepNames.has(stepName)) problems.push(`Step "${stepName}" is listed twice.`);
    stepNames.add(stepName);
    if (step.kind === "agent" && !step.agent) problems.push(`${label}: pick an agent.`);
    if (step.kind === "block" && !step.uses) problems.push(`${label}: pick a block.`);
    if (step.kind === "block" && what === "block") problems.push(`${label}: a block cannot use another block.`);
    if (step.kind === "shell" && !step.run.trim()) problems.push(`${label}: write the command to run.`);
    if (step.kind === "trigger" && !step.triggerPipeline && !form.extends) problems.push(`${label}: pick the pipeline to start.`);
    for (const [field, value] of [["timeout", step.timeout], ["idle timeout", step.idleTimeout], ["gate timeout", step.gateTimeout]]) {
      if (value.trim() && !durationPattern.test(value.trim())) problems.push(`${label}: ${field} "${value.trim()}" is not a duration such as 30m.`);
    }
    if (new TextEncoder().encode(step.prompt || "").length > maxStepPrompt) problems.push(`${label}: the prompt must be under 32 KiB.`);
    // conditionOpen is an If put on the canvas, before it has a condition.
    if (step.conditionOpen && !step.condition.trim()) problems.push(`${label}: write the If's condition, or remove the If.`);
    if (step.condition.includes('"')) problems.push(`${label}: write strings in a condition with single quotes, as in 'full'.`);
    const task = step.task.trim();
    if (canHaveTask(step.kind) && task && !validStepPath(task)) problems.push(`${label}: the task file "${task}" must be a path inside $MACHINIST_DIR, such as briefs/implement.md.`);
    if (canHide(step.kind) && (!group || loop)) {
      const hide = hidePaths(step.hide);
      for (const path of hide.filter(path => !validStepPath(path))) problems.push(`${label}: hide "${path}" must be a path in the repository, such as .machinist/notes.`);
      if (hide.length > 16) problems.push(`${label}: hide at most 16 paths.`);
    }
    if (canHaveImage(step.kind)) {
      const image = step.image.trim();
      if (image && imageProblem(image)) problems.push(`${label}: image "${image}" ${imageProblem(image)}.`);
      if (step.services.length > maxServices) problems.push(`${label}: a step has at most ${maxServices} services.`);
      const names = new Set();
      step.services.forEach((service, at) => {
        const serviceName = service.name.trim();
        const serviceLabel = `${label}: service ${serviceName || at + 1}`;
        if (!serviceNamePattern.test(serviceName)) problems.push(`${serviceLabel}: the name is the host name the step reaches it by: lower case letters, digits and dashes, starting with a letter.`);
        else if (names.has(serviceName)) problems.push(`${label}: service ${serviceName} is listed twice.`);
        else if (group && !loop && serviceOwners.has(`${group}|${serviceName}`)) problems.push(`${group}: branches ${serviceOwners.get(`${group}|${serviceName}`)} and ${stepName} both have a service ${serviceName}; give each its own name.`);
        names.add(serviceName);
        if (group && !loop) serviceOwners.set(`${group}|${serviceName}`, stepName);
        const serviceImage = service.image.trim();
        if (!serviceImage) problems.push(`${serviceLabel}: name its image.`);
        else if (imageProblem(serviceImage)) problems.push(`${serviceLabel}: image "${serviceImage}" ${imageProblem(serviceImage)}.`);
        const port = service.port.trim();
        if (port && (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535)) problems.push(`${serviceLabel}: the port is a number from 1 to 65535.`);
        const ready = service.readyTimeout.trim();
        if (ready && !durationPattern.test(ready)) problems.push(`${serviceLabel}: ready timeout "${ready}" is not a duration such as 1m.`);
        if (ready && !port) problems.push(`${serviceLabel}: the ready timeout is how long to wait for its port; give it a port.`);
        for (const line of serviceEnv(service.env).bad) problems.push(`${serviceLabel}: "${line}" is not NAME=value.`);
      });
    }
    if (step.kind === "group") {
      if (step.branches.length < minBranches || step.branches.length > maxBranches) problems.push(`${label}: a group has ${minBranches} to ${maxBranches} branches.`);
      step.branches.forEach((branch, at) => check(branch, at, label));
    }
    if (step.kind === "loop") {
      const times = Number(step.loopMax.trim());
      if (!/^\d+$/.test(step.loopMax.trim()) || times < 1 || times > maxLoopTimes) problems.push(`${label}: a loop runs 1 to ${maxLoopTimes} times.`);
      if (!step.loopUntil.trim()) problems.push(`${label}: say when the loop is done, as in steps.review.outputs.verdict == 'accepted'.`);
      else if (step.loopUntil.includes('"')) problems.push(`${label}: write strings in a condition with single quotes, as in 'full'.`);
      if (step.branches.length < 1 || step.branches.length > maxLoopSteps) problems.push(`${label}: a loop has 1 to ${maxLoopSteps} steps.`);
      // Approving a gate goes on with the step after it.
      if (step.branches.at(-1)?.kind === "gate") problems.push(`${label}: a gate cannot be the loop's last step; put the step it lets run after it.`);
      step.branches.forEach((inner, at) => check(inner, at, label, true));
    }
  };
  form.steps.forEach((step, index) => check(step, index));
  for (const step of form.loose || []) {
    problems.push(`${step.name.trim() || "A step"} is not connected: wire it into the flow, or delete it.`);
  }
  return problems;
}

// sameForm is true when two forms would save the same pipeline, and have no
// steps waiting to be wired in.
export function sameForm(a, b) {
  return a.name.trim() === b.name.trim() && JSON.stringify(formToSpec(a)) === JSON.stringify(formToSpec(b)) && (a.loose || []).length === (b.loose || []).length;
}

// copyName is a free name for a copy of a pipeline.
export function copyName(name, taken) {
  const names = new Set(taken);
  for (let n = 1; ; n += 1) {
    const candidate = n === 1 ? `${name}-copy` : `${name}-copy-${n}`;
    if (!names.has(candidate)) return candidate;
  }
}

// An admin edits a pipeline at #/settings/pipelines/edit/<name>, and makes
// one at #/settings/pipelines/new.
export function pipelineEditHref(name) {
  return `#/settings/pipelines/edit/${encodeURIComponent(name)}`;
}

export const newPipelineHref = "#/settings/pipelines/new";

// pipelineItemHref is the address of what a route's item opens.
export function pipelineItemHref(item) {
  if (!item) return "#/settings/pipelines";
  if (item.kind === "block") return item.isNew ? newBlockHref : blockEditHref(item.name);
  return item.isNew ? newPipelineHref : pipelineEditHref(item.name);
}

// pipelineItem reads what the rest of a #/settings/pipelines/... address
// opens, or null: a pipeline, or with blocks/ in front, a block.
export function pipelineItem(rest) {
  const block = rest.startsWith("blocks/");
  const what = block ? rest.slice("blocks/".length) : rest;
  const kind = block ? "block" : "pipeline";
  if (what === "new") return { kind, isNew: true, name: "" };
  if (what.startsWith("edit/") && what.length > 5) {
    try {
      return { kind, isNew: false, name: decodeURIComponent(what.slice(5)) };
    } catch {
      return null;
    }
  }
  return null;
}

export const newBlockHref = "#/settings/pipelines/blocks/new";

export function blockEditHref(name) {
  return `#/settings/pipelines/blocks/edit/${encodeURIComponent(name)}`;
}

// blockToForm unpacks a stored block for the editor, which edits it as a
// pipeline of steps alone.
export function blockToForm(name = "", spec = {}) {
  return specToForm(name, { description: spec.description, steps: spec.steps, layout: spec.layout });
}

// formToBlock packs a block's form into the spec the API stores.
export function formToBlock(form) {
  const spec = formToSpec({ ...form, extends: "" });
  const block = { description: spec.description || "", steps: spec.steps || [] };
  if (spec.layout) block.layout = spec.layout;
  return block;
}

// blockStepNames are the names a block's steps take where a step named
// using uses it.
export function blockStepNames(using, block) {
  return (block?.spec?.steps || []).map(step => `${using || "step"}-${step.name}`);
}

// filePath is the path a script or prompt is stored at.
export function filePath(kind, name) {
  const trimmed = String(name || "").trim();
  if (kind === "prompt") return `prompts/${trimmed.endsWith(".md") ? trimmed : `${trimmed}.md`}`;
  return `scripts/${trimmed}`;
}

export function fileKind(path) {
  if (String(path).startsWith("mcp/")) return "mcp";
  return String(path).startsWith("prompts/") ? "prompt" : "script";
}

export function fileName(path) {
  return String(path).replace(/^(scripts|prompts|mcp)\//, "");
}
