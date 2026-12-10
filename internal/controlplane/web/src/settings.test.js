import assert from "node:assert/strict";
import test from "node:test";
import { agentFrontMatter, budgetText, agentOverridden, checkLink, dayLabel, durationShort, githubLine, githubWarnings, groupAgents, pollLabel, roleLabel, scopeLabel, settingsPages, sortedEntries, stepKind, stepKindLabel, stepNodePreview, stepShellPreview, tokenKind, tokenKinds, tokenLine, tokenPrefixLabel, validateTokenName } from "./settings.js";

test("the side nav lists one page per topic, overview first", () => {
  assert.deepEqual(settingsPages.map(([page]) => page), ["overview", "repositories", "github", "linear", "tokens", "team", "pipelines", "account"]);
});

test("a setup check links to the page that holds more about it", () => {
  assert.deepEqual(checkLink("GitHub"), ["#/settings/github", "Open GitHub settings"]);
  assert.deepEqual(checkLink("GitHub Issues"), ["#/settings/github", "Open GitHub settings"]);
  assert.deepEqual(checkLink("Repositories"), ["#/settings/repositories", "Open Repositories settings"]);
  assert.deepEqual(checkLink("Projects"), ["#/projects", "Open Projects"], "projects have a page of their own");
  assert.deepEqual(checkLink("Agents"), ["#/settings/pipelines", "Open Agents settings"]);
  assert.deepEqual(checkLink("Factory"), ["#/settings/pipelines", "Open Pipelines and agents"]);
  assert.deepEqual(checkLink("Runner"), ["#/runners", "Open Runners"], "runners have a page of their own");
  assert.deepEqual(checkLink("Unknown"), ["", ""]);
});

test("the poll interval reads in minutes and seconds", () => {
  assert.equal(pollLabel(60), "Every 1m");
  assert.equal(pollLabel(90), "Every 1m 30s");
  assert.equal(pollLabel(15), "Every 15s");
  assert.equal(pollLabel(0), "");
});

test("roles, scopes and token counts read as words", () => {
  assert.equal(roleLabel("operator")[0], "Person");
  assert.equal(roleLabel("operator", "run")[0], "Bot");
  assert.equal(roleLabel("operator", "read")[0], "Bot");
  assert.equal(roleLabel("runner")[0], "Runner");
  assert.equal(roleLabel("all")[0], "Person and runner");
  assert.equal(scopeLabel(""), null);
  assert.equal(scopeLabel("run")[0], "scope: run");
  assert.equal(scopeLabel("read")[0], "scope: read");
  assert.deepEqual(tokenKinds.map(k => k.label), [
    "Person (full access)",
    "Bot — run & inspect (MCP / API)",
    "Bot — read-only (MCP / API)",
    "Runner",
  ]);
  assert.deepEqual(tokenKind("operator:run"), tokenKinds[1]);
  assert.deepEqual(tokenKind("operator:read"), tokenKinds[2]);
  assert.deepEqual(tokenKind("unknown"), tokenKinds[0]);
  assert.equal(tokenLine([{}, {}]), "2 active tokens.");
  assert.equal(tokenLine([{}, { revoked_at: "2026-11-20T00:00:00Z" }]), "1 active token, 1 revoked.");
  assert.equal(tokenPrefixLabel("mch_ab12"), "mch_ab12…");
  assert.equal(tokenPrefixLabel(""), "No prefix");
  assert.equal(tokenPrefixLabel(undefined), "No prefix");
  assert.deepEqual(validateTokenName("  owain  "), { name: "owain", error: "" });
  assert.deepEqual(validateTokenName("   "), { name: "", error: "" });
  assert.deepEqual(validateTokenName("a/b"), { name: "a/b", error: "Token names cannot contain /." });
  assert.equal(dayLabel("2026-11-20T12:00:00Z"), "Nov 20, 2026");
  assert.equal(dayLabel("nope"), "");
});

test("a repository with a warning or a problem counts once", () => {
  assert.equal(githubWarnings({ repositories: [{ warnings: [] }, { warnings: ["a", "b"] }, { warnings: [], problem: "x" }] }), 2);
  assert.equal(githubWarnings(null), 0);
});

test("the GitHub page says how runs reach GitHub", () => {
  assert.equal(githubLine({ repositories: [] }), "Runs use each runner's own GH_TOKEN.");
  assert.equal(githubLine({ app: { id: 1 }, repositories: [{ warnings: ["x"] }] }), "Runs use short-lived tokens from the GitHub App. 1 repository needs a look.");
});


test("preset steps distinguish gate, trigger, direct agent, script+agent, and shell steps", () => {
  const shell = { name: "checkout", run: "checkout.sh\n# comment", agents: [] };
  const agent = { name: "implement", run: "machinist agent implement", agents: [{ name: "implement", harness: "claude" }] };
  const scriptAgent = { name: "review", run: "review.sh", scripts: [{ path: "scripts/review.sh", content: "machinist agent review" }], agents: [{ name: "review", harness: "claude" }] };
  const gate = { name: "approve-prod", gate: { message: "Promote to production?\nSecond line", timeout_millis: 86400000, details: "smoke.md" }, agents: [] };
  const trigger = { name: "deploy-staging", trigger: { pipeline: "deploy", vars: { env: "staging", region: "us" } }, agents: [] };
  const legacyTrigger = { name: "deploy-legacy", trigger: { preset: "rollback" }, agents: [] };

  assert.equal(stepKind(shell), "shell");
  assert.equal(stepKindLabel(shell), "Shell");
  assert.equal(stepShellPreview(shell), "checkout.sh");
  assert.equal(stepNodePreview(shell), "checkout.sh");

  assert.equal(stepKind(agent), "agent");
  assert.equal(stepKindLabel(agent), "Agent");
  assert.equal(stepShellPreview(agent), "");
  assert.equal(stepNodePreview(agent), "");

  assert.equal(stepKind(scriptAgent), "script_agent");
  assert.equal(stepKindLabel(scriptAgent), "Script · Agent");
  assert.equal(stepShellPreview(scriptAgent), "");
  assert.equal(stepNodePreview(scriptAgent), "");

  assert.equal(stepKind(gate), "gate");
  assert.equal(stepKindLabel(gate), "Gate");
  assert.equal(stepShellPreview(gate), "");
  assert.equal(stepNodePreview(gate), "Promote to production?");

  assert.equal(stepKind(trigger), "trigger");
  assert.equal(stepKindLabel(trigger), "Trigger");
  assert.equal(stepShellPreview(trigger), "");
  assert.equal(stepNodePreview(trigger), "→ deploy");
  assert.equal(stepNodePreview(legacyTrigger), "→ rollback");

  assert.deepEqual(sortedEntries({ z: "1", a: "2" }), [["a", "2"], ["z", "1"]]);
  assert.deepEqual(sortedEntries(null), []);
});

test("durations, front matter, and override detection format cleanly", () => {
  assert.equal(durationShort(0), "");
  assert.equal(durationShort(45000), "45s");
  assert.equal(durationShort(5 * 60 * 1000), "5m");
  assert.equal(durationShort(90 * 60 * 1000), "1h 30m");
  assert.equal(durationShort(60 * 60 * 1000), "1h");
  assert.equal(agentFrontMatter({ harness: "codex", model: "gpt-5", command: "/opt/codex" }), "harness: codex\nmodel: gpt-5\ncommand: /opt/codex");
  assert.equal(agentFrontMatter({ harness: "claude" }), "harness: claude");
  assert.equal(agentFrontMatter({ harness: "claude", mcp: ["sentry", "linear"], mcp_tools: { linear: ["get_issue"] } }), "harness: claude\nmcp:\n  sentry: all\n  linear: [get_issue]");
  assert.equal(agentFrontMatter({ harness: "claude", tools: ["Read", "Grep"], mcp: ["linear"] }), "harness: claude\ntools: [Read, Grep]\nmcp: [linear]");
  assert.equal(agentFrontMatter({ harness: "claude", tools: [], mcp: [] }), "harness: claude");
  assert.equal(agentOverridden({ harness: "claude", model: "" }, { harness: "claude", model: "" }), false);
  assert.equal(agentOverridden({ harness: "agy", model: "gemini-4-neon-high" }, { harness: "claude", model: "" }), true);
  assert.equal(agentOverridden({ harness: "claude", model: "opus" }, { harness: "claude", model: "sonnet" }), true);
});

test("groupAgents separates reusable roles, collapses identical prompts, groups pipeline-specific agents, and isolates unused agents", () => {
  // Single pipeline keeps active agents flat and separates unused ones.
  const single = groupAgents([
    { name: "implement", harness: "claude", prompt: "Implement.", pipelines: ["default"] },
    { name: "unused", harness: "codex", prompt: "Unused.", pipelines: [] },
  ]);
  assert.equal(single.hasShared, false);
  assert.deepEqual(single.primary.map(group => group.key), ["implement"]);
  assert.deepEqual(single.pipelineGroups, []);
  assert.deepEqual(single.unused.map(group => group.key), ["unused"]);

  // Shared roles, duplicate-prompt variants, pipeline-specific agents, and unused agents (supporting legacy presets field).
  const mixed = groupAgents([
    { name: "implement", harness: "claude", prompt: "Implement the task.", pipelines: ["default"] },
    { name: "implement-neon", harness: "agy", model: "gemini-4-neon-high", prompt: "  Implement the task.\n", presets: ["neon"] },
    { name: "review", harness: "claude", prompt: "Review the diff.", pipelines: ["default", "neon"] },
    { name: "writer", harness: "claude", prompt: "Write a spec.", pipelines: ["spec"] },
    { name: "scratch", harness: "pi", prompt: "Old prompt.", pipelines: [] },
  ]);
  assert.equal(mixed.hasShared, true);
  assert.deepEqual(mixed.primary.map(group => group.key), ["implement", "review"]);
  assert.deepEqual(mixed.primary[0].variants.map(v => v.name), ["implement", "implement-neon"]);
  assert.deepEqual(mixed.primary[0].pipelines, ["default", "neon"]);
  assert.deepEqual(mixed.primary[0].harnesses, ["claude", "agy"]);
  assert.equal(mixed.pipelineGroups.length, 1);
  assert.equal(mixed.pipelineGroups[0].pipeline, "spec");
  assert.deepEqual(mixed.pipelineGroups[0].groups.map(group => group.key), ["writer"]);
  assert.deepEqual(mixed.unused.map(group => group.key), ["scratch"]);

  // Multiple pipelines with completely disjoint agents group by pipeline.
  const disjoint = groupAgents([
    { name: "coder", harness: "claude", prompt: "Code.", pipelines: ["coding"] },
    { name: "writer", harness: "agy", prompt: "Write.", presets: ["spec"] },
  ]);
  assert.equal(disjoint.hasShared, false);
  assert.deepEqual(disjoint.primary, []);
  assert.deepEqual(disjoint.pipelineGroups.map(entry => entry.pipeline), ["coding", "spec"]);
});

test("a group is its own kind of step, previewed by its branches", () => {
  const group = { name: "review", parallel: [{ name: "blind", agents: [{ name: "reviewer" }] }, { name: "lint", run: "make lint" }], agents: [{ name: "reviewer" }] };
  assert.equal(stepKind(group), "group");
  assert.equal(stepKindLabel(group), "Parallel · 2 branches");
  assert.equal(stepNodePreview(group), "blind · lint");
});

test("a loop is its own kind of step, and a budget reads briefly", () => {
  const loop = { name: "polish", loop: { max: 3, until: "x", steps: [{ name: "fix" }, { name: "rereview" }] } };
  assert.equal(stepKind(loop), "loop");
  assert.equal(stepKindLabel(loop), "Loop · up to 3 times");
  assert.equal(stepNodePreview(loop), "fix → rereview");
  assert.equal(budgetText({ cost: 5, tokens: 2000000 }), "$5.00 · 2M tokens");
  assert.equal(budgetText({ tokens: 1500 }), "1.5k tokens");
  assert.equal(budgetText(null), "");
});
