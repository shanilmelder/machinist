// The editor's preview: the pipeline as a job would run it, drawn as a graph,
// with what a dry run says each step does. The server resolves the pipeline
// and walks it; these functions shape what it sends for the page, and keep
// the scenario the person builds by clicking steps.

// What each kind of step can be supposed to do, in the order a click moves
// through them. A gate is approved or denied; a trigger always starts its
// pipeline, so it has nothing to choose.
const choices = {
  step: ["success", "failure", "stop"],
  gate: ["success", "failure"],
};

export const choiceLabels = {
  success: "Succeeds",
  failure: "Fails",
  stop: "Stops the run",
};

export const gateChoiceLabels = {
  success: "Approved",
  failure: "Denied",
};

// What a dry run says a step does, in words.
export const resultWords = {
  runs: "Runs",
  skipped: "Skipped",
  fails: "Fails",
  continues: "Fails, run goes on",
  stops: "Stops the run",
  not_reached: "Not reached",
};

// stepKindOf names what a resolved step is.
export function stepKindOf(step) {
  if (step.gate) return "gate";
  if (step.trigger) return "trigger";
  if (step.parallel?.length) return "group";
  if (step.loop) return "loop";
  return "step";
}

// summaryOf is a step's one-line description: the agents it runs, its
// command, or what it waits for.
export function summaryOf(step) {
  switch (stepKindOf(step)) {
    case "gate": return step.gate.message || "Waits for approval";
    case "trigger": return `Starts ${step.trigger.pipeline || step.trigger.preset || "a pipeline"}`;
    case "group": return `${step.parallel.length} branches side by side`;
    case "loop": return `Up to ${step.loop.max} ${step.loop.max === 1 ? "time" : "times"}`;
  }
  if (step.agents?.length) return step.agents.map(agent => agent.name).join(", ");
  return step.run || "";
}

// scenarioKey names what a scenario says about a step: the step, or one time
// round of a loop's step as name#2.
export function scenarioKey(name, round = 0) {
  return round > 0 ? `${name}#${round}` : name;
}

// supposedChoice is what a scenario has a step do: success, failure or stop.
export function supposedChoice(scenario, key) {
  const supposed = scenario[key];
  if (!supposed) return "success";
  if (supposed.stop) return "stop";
  return supposed.outcome === "failure" ? "failure" : "success";
}

// withChoice has the scenario suppose a step does choice, keeping the outputs
// it writes. A step that succeeds and writes nothing leaves the scenario.
export function withChoice(scenario, key, choice) {
  const outputs = scenario[key]?.outputs;
  return tidy(scenario, key, {
    ...(choice === "failure" ? { outcome: "failure" } : {}),
    ...(choice === "stop" ? { stop: true } : {}),
    ...(outputs ? { outputs } : {}),
  });
}

// withOutputs has the scenario suppose a step writes outputs.
export function withOutputs(scenario, key, outputs) {
  const { outputs: _old, ...rest } = scenario[key] || {};
  return tidy(scenario, key, Object.keys(outputs).length ? { ...rest, outputs } : rest);
}

function tidy(scenario, key, supposed) {
  const next = { ...scenario };
  if (Object.keys(supposed).length) next[key] = supposed;
  else delete next[key];
  return next;
}

// nextChoice is the choice after current, for a step of kind.
export function nextChoice(kind, current) {
  const list = choices[kind] || [];
  if (!list.length) return current;
  return list[(list.indexOf(current) + 1) % list.length];
}

export function choicesFor(kind) {
  return choices[kind] || [];
}

// outputsText writes outputs as the lines a step would write to
// $MACHINIST_OUTPUT.
export function outputsText(outputs = {}) {
  return Object.entries(outputs).map(([key, value]) => `${key}=${value}`).join("\n");
}

// parseOutputs reads key=value lines. Lines without a key are left out.
export function parseOutputs(text) {
  const outputs = {};
  for (const line of String(text || "").split("\n")) {
    const at = line.indexOf("=");
    if (at <= 0) continue;
    const key = line.slice(0, at).trim();
    if (/^[a-z][a-z0-9_]*$/.test(key)) outputs[key] = line.slice(at + 1).trim();
  }
  return outputs;
}

// outputsRead lists the outputs of a step that the pipeline's conditions
// read, so the preview can offer them.
export function outputsRead(pipeline, name) {
  const pattern = new RegExp(`steps\\.${name.replace(/[^A-Za-z0-9_-]/g, "")}\\.outputs\\.([a-z][a-z0-9_]*)`, "g");
  const found = new Set();
  const visit = steps => {
    for (const step of steps || []) {
      for (const condition of [step.if, step.loop?.until]) {
        for (const match of String(condition || "").matchAll(pattern)) found.add(match[1]);
      }
      visit(step.parallel);
      visit(step.loop?.steps);
    }
  };
  visit(pipeline);
  // A loop's iteration is the runner's, not the step's to write.
  found.delete("iteration");
  return [...found].sort();
}

// previewNodes joins the resolved pipeline with a dry run's steps. Each node
// has what the dry run says it did; a loop's steps carry every time round,
// and show the last.
export function previewNodes(pipeline = [], dryRun = []) {
  const results = new Map();
  for (const step of dryRun) {
    const key = step.group ? `${step.group}/${step.name}` : step.name;
    if (!results.has(key)) results.set(key, []);
    results.get(key).push(step);
  }
  const node = (step, parent = "") => {
    const kind = stepKindOf(step);
    const seen = results.get(parent ? `${parent}/${step.name}` : step.name) || [];
    const last = seen[seen.length - 1];
    return {
      name: step.name,
      kind,
      agent: kind === "step" && Boolean(step.agents?.length),
      summary: summaryOf(step),
      condition: step.if || "",
      continueOnError: Boolean(step.continue_on_error),
      result: last?.result || "",
      detail: last?.detail || "",
      rounds: seen.filter(round => round.iteration > 0).map(round => ({ iteration: round.iteration, result: round.result, detail: round.detail || "" })),
      loop: step.loop ? { max: step.loop.max, until: step.loop.until } : null,
      children: (step.parallel || step.loop?.steps || []).map(child => node(child, step.name)),
    };
  };
  return pipeline.map(step => node(step));
}

// endText says how the dry run ended.
export function endText(result) {
  if (!result) return "";
  switch (result.end) {
    case "succeeded": return "The job succeeds.";
    case "stopped": return `The job ends early and succeeds: ${result.at} stops it.`;
    case "failed": return `The job fails at ${result.at}. ${result.detail || ""}`.trim();
    default: return "";
  }
}

// readinessText says whether a runner online now could take the pipeline.
export function readinessText(needs) {
  if (!needs) return "";
  if (!needs.online) return "No runner is online to take it now.";
  const missing = [
    ...(needs.missing_harnesses || []).map(name => `the ${name} harness`),
    ...(needs.missing_labels || []).map(label => `the ${label} label`),
  ];
  if (!missing.length) return `A runner online now can take it (${needs.online} online).`;
  return `No runner online has ${missing.join(" and ")}.`;
}
