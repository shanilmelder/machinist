// The harnesses Machinist runs, by the name an agent file gives.
const harnesses = { claude: "Claude Code", codex: "Codex", agy: "Antigravity", pi: "Pi" };

export function harnessLabel(harness = "") {
  return harnesses[harness] || harness;
}

// listOf joins words for a sentence: "a", "a and b", "a, b and c".
export function listOf(words = []) {
  if (words.length < 2) return words.join("");
  return `${words.slice(0, -1).join(", ")} and ${words.at(-1)}`;
}

// harnessList names harnesses for a sentence: "Codex", "Antigravity and Codex".
export function harnessList(names = []) {
  return listOf(names.map(harnessLabel));
}

// labelList names host labels for a sentence: "label macos", "labels arm64 and macos".
export function labelList(labels = []) {
  if (!labels.length) return "";
  const joined = labels.length < 2 ? labels[0] : `${labels.slice(0, -1).join(", ")} and ${labels.at(-1)}`;
  return `${labels.length === 1 ? "label" : "labels"} ${joined}`;
}

// waitingForRunner says what a queued job waits for: any runner, one that
// allows the images it needs, or one with the harnesses and/or host labels no
// online runner has.
export function waitingForRunner(harnesses = [], labels = [], images = []) {
  if (images.length) return `Waiting for a runner that allows ${listOf(images)}`;
  const parts = [];
  if (harnesses.length) parts.push(harnessList(harnesses));
  if (labels.length) parts.push(labelList(labels));
  return parts.length ? `Waiting for a runner with ${parts.join(" and ")}` : "Waiting for a runner";
}

// agentSummary says what runs an agent: its model, or the harness's default
// model when the agent names none.
export function agentSummary(agent) {
  return agent.model || `${harnessLabel(agent.harness)} default`;
}

// agentTitle is the full description, for a tooltip or a screen reader.
export function agentTitle(agent) {
  return `Agent ${agent.name}, on ${harnessLabel(agent.harness)}, model ${agent.model || "the harness default"}`;
}

// pipelineAgents lists each agent a pipeline runs once, in the order its steps
// first run them.
export function pipelineAgents(pipeline) {
  const seen = new Map();
  for (const step of pipeline?.steps || []) {
    for (const agent of step.agents || []) {
      const key = `${agent.name}\u0000${agent.harness}\u0000${agent.model || ""}`;
      if (!seen.has(key)) seen.set(key, agent);
    }
  }
  return [...seen.values()];
}
