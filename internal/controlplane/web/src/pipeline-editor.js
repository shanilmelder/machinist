// The pipeline editor works on a form: the stored pipeline spec, unpacked into
// plain rows a person edits. specToForm and formToSpec turn one into the
// other, and keep keys the editor never shows, so nothing is lost on a save.

export const namePattern = /^[A-Za-z0-9][A-Za-z0-9_-]*$/;
export const inputNamePattern = /^[a-z][a-z0-9_]*$/;
export const durationPattern = /^(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/;

// A step does one of four things. In a pipeline that extends another, a step
// may also only change the base step of the same name.
export const stepKinds = [
  ["agent", "Agent"],
  ["shell", "Shell"],
  ["gate", "Gate"],
  ["trigger", "Trigger"],
];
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
  };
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
  return row;
}

// specToForm unpacks a stored pipeline for editing.
export function specToForm(name = "", spec = {}) {
  return {
    name,
    description: spec.description || "",
    extends: spec.extends || "",
    timeout: spec.timeout || "",
    harness: spec.harness || "",
    model: spec.model || "",
    setRunsOn: Array.isArray(spec.runs_on),
    runsOn: (spec.runs_on || []).join(", "),
    inputs: Object.entries(spec.inputs || {}).sort(([a], [b]) => a.localeCompare(b)).map(([inputName, input]) => ({
      key: key(),
      name: inputName,
      description: input.description || "",
      required: input.default === undefined || input.default === null,
      default: input.default ?? "",
    })),
    setOnMerge: Array.isArray(spec.on_merge),
    onMerge: (spec.on_merge || []).map(target => ({ key: key(), pipeline: target.pipeline || "", vars: varsToRows(target.vars) })),
    steps: (spec.steps || []).map(stepToRow),
  };
}

export function emptyForm() {
  const form = specToForm("", {});
  form.steps = [emptyStep("agent")];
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
  return step;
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
  if (form.steps.length > 0) spec.steps = form.steps.map(row => rowToStep(row, extending));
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
// is asked. The server checks everything again and has the last word.
export function formProblems(form) {
  const problems = [];
  const name = form.name.trim();
  if (!name) problems.push("Give the pipeline a name.");
  else if (!namePattern.test(name)) problems.push("A pipeline's name is letters, digits, dashes and underscores, starting with a letter or digit.");
  if (!form.extends && !form.description.trim()) problems.push("Add a description: one sentence on what a job on this pipeline does.");
  if (!form.extends && form.steps.length === 0) problems.push("Add at least one step.");
  if (form.timeout.trim() && !durationPattern.test(form.timeout.trim())) problems.push(`Timeout "${form.timeout.trim()}" is not a duration such as 45m or 1h30m.`);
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
  form.steps.forEach((step, index) => {
    const stepName = step.name.trim();
    const label = stepName || `Step ${index + 1}`;
    if (!stepName) problems.push(`Step ${index + 1} needs a name.`);
    else if (!namePattern.test(stepName)) problems.push(`Step "${stepName}": a name is letters, digits, dashes and underscores.`);
    else if (stepNames.has(stepName)) problems.push(`Step "${stepName}" is listed twice.`);
    stepNames.add(stepName);
    if (step.kind === "agent" && !step.agent) problems.push(`${label}: pick an agent.`);
    if (step.kind === "shell" && !step.run.trim()) problems.push(`${label}: write the command to run.`);
    if (step.kind === "trigger" && !step.triggerPipeline && !form.extends) problems.push(`${label}: pick the pipeline to start.`);
    for (const [field, value] of [["timeout", step.timeout], ["idle timeout", step.idleTimeout], ["gate timeout", step.gateTimeout]]) {
      if (value.trim() && !durationPattern.test(value.trim())) problems.push(`${label}: ${field} "${value.trim()}" is not a duration such as 30m.`);
    }
  });
  return problems;
}

// sameForm is true when two forms would save the same pipeline.
export function sameForm(a, b) {
  return a.name.trim() === b.name.trim() && JSON.stringify(formToSpec(a)) === JSON.stringify(formToSpec(b));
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
  return item.isNew ? newPipelineHref : pipelineEditHref(item.name);
}

// pipelineItem reads what the rest of a #/settings/pipelines/... address
// opens, or null.
export function pipelineItem(rest) {
  if (rest === "new") return { isNew: true, name: "" };
  if (rest.startsWith("edit/") && rest.length > 5) {
    try {
      return { isNew: false, name: decodeURIComponent(rest.slice(5)) };
    } catch {
      return null;
    }
  }
  return null;
}

// filePath is the path a script or prompt is stored at.
export function filePath(kind, name) {
  const trimmed = String(name || "").trim();
  if (kind === "prompt") return `prompts/${trimmed.endsWith(".md") ? trimmed : `${trimmed}.md`}`;
  return `scripts/${trimmed}`;
}

export function fileKind(path) {
  return String(path).startsWith("prompts/") ? "prompt" : "script";
}

export function fileName(path) {
  return String(path).replace(/^(scripts|prompts)\//, "");
}
