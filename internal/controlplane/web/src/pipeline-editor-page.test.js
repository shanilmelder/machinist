import assert from "node:assert/strict";
import test from "node:test";
import { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

// The read model the list shows is derived from each stored spec, roughly as
// the server does, so the editor and the cards agree.
function readModel(name, spec) {
  return {
    name,
    description: spec.description || "",
    extends: spec.extends || "",
    steps: (spec.steps || []).map(step => ({
      name: step.name,
      run: step.run || (step.agent ? `machinist agent ${step.agent}` : ""),
      gate: step.gate,
      trigger: step.trigger,
      agents: step.agent ? [{ name: step.agent, harness: "claude" }] : [],
    })),
  };
}

// mount starts the app. The steps show as a list unless view is "canvas";
// jsdom draws no layout, so the canvas gets just enough to start.
async function mount(context, role, { view = "list" } = {}) {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/settings/pipelines" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT", "requestAnimationFrame", "cancelAnimationFrame", "ResizeObserver", "DOMMatrixReadOnly"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.requestAnimationFrame = dom.window.requestAnimationFrame = callback => setTimeout(callback, 0);
  globalThis.cancelAnimationFrame = dom.window.cancelAnimationFrame = handle => clearTimeout(handle);
  // React Flow measures each node, and its dots, before it draws the wires.
  // jsdom lays nothing out, so a node is the size its style gives it, and is
  // measured as soon as it is watched.
  globalThis.ResizeObserver = dom.window.ResizeObserver = class {
    constructor(callback) { this.callback = callback; }
    observe(target) { setTimeout(() => this.callback([{ target }], this), 0); }
    unobserve() {}
    disconnect() {}
  };
  Object.defineProperties(dom.window.HTMLElement.prototype, {
    offsetWidth: { configurable: true, get() { return parseFloat(this.style.width) || (this.classList.contains("react-flow") ? 960 : 1); } },
    offsetHeight: { configurable: true, get() { return parseFloat(this.style.height) || (this.classList.contains("react-flow") ? 640 : 1); } },
  });
  dom.window.SVGElement.prototype.getBBox = () => ({ x: 0, y: 0, width: 0, height: 0 });
  dom.window.HTMLElement.prototype.getBoundingClientRect = function () {
    const width = this.offsetWidth;
    const height = this.offsetHeight;
    return { x: 0, y: 0, top: 0, left: 0, right: width, bottom: height, width, height };
  };
  globalThis.DOMMatrixReadOnly = dom.window.DOMMatrixReadOnly = class { constructor() { this.m22 = 1; } };
  dom.window.localStorage.setItem("machinist.pipelineView", view);
  dom.window.confirm = () => true;

  const state = {
    dryRuns: [],
    mcpAccounts: { available: true, admin: true, servers: [] },
    blocks: {
      review: { version: 2, used_by: ["ship → check"], spec: { description: "Review the change.", steps: [{ name: "look", agent: "implement" }, { name: "judge", run: "judge.sh" }] } },
    },
    recipes: [
      { name: "spec-and-build", description: "Draft a spec and wait for approval.", spec: { description: "Draft a spec and wait for approval.", extends: "default", steps: [{ name: "spec", agent: "spec", before: "implement" }] }, agents: { spec: { harness: "claude", prompt: "Write a spec." } }, adds: ["spec"], needs: [] },
      { name: "ship-and-deploy", description: "Deploy once merged.", spec: { description: "Deploy once merged.", extends: "default", on_merge: [{ pipeline: "staged-deploy" }] }, adds: [], needs: ["pipeline staged-deploy"] },
    ],
    default: "default",
    pipelines: {
      default: { version: 1, spec: { description: "Implement and open a pull request.", steps: [{ name: "checkout", run: "checkout.sh" }, { name: "implement", agent: "implement" }] } },
      ship: {
        version: 3,
        spec: {
          description: "Build, approve, release.",
          steps: [
            { name: "build", agent: "implement" },
            { name: "approve", gate: { message: "Ship it?" } },
            { name: "publish", run: "publish.sh" },
            { name: "notify", trigger: { pipeline: "default" } },
          ],
        },
      },
    },
    agents: [{ name: "implement", harness: "claude", model: "opus", prompt: "Implement the change.", pipelines: ["default", "ship"], uses: [{ pipeline: "default", step: "implement", harness: "claude", model: "opus" }], mentions: [], version: 2 }],
    files: [{ path: "scripts/checkout.sh", body: "#!/bin/sh\n", used_by: ["default → checkout"], version: 1 }, { path: "scripts/publish.sh", body: "#!/bin/sh\n", used_by: ["ship → publish"], version: 1 }],
  };
  const requests = [];
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
  globalThis.fetch = async (url, options = {}) => {
    const method = options.method || "GET";
    const body = options.body ? JSON.parse(options.body) : undefined;
    // A preview's dry runs change nothing, so they are kept apart.
    if (url === "/api/v1/pipelines/dry-run") {
      state.dryRuns.push(body);
      const steps = body.spec.steps.map(step => ({ name: step.name, kind: step.gate ? "gate" : "step", result: body.scenario[step.name]?.outcome === "failure" ? "fails" : "runs" }));
      const failed = steps.find(step => step.result === "fails");
      return reply(200, {
        steps,
        end: failed ? "failed" : "succeeded",
        at: failed?.name || "",
        pipeline: body.spec.steps.map(step => ({ ...step, agents: step.agent ? [{ name: step.agent }] : [] })),
        inputs: {},
        needs: { harnesses: ["claude"], labels: [], features: [], online: 1, missing_harnesses: [], missing_labels: [] },
      });
    }
    if (url.endsWith("/versions") && method === "GET") {
      const name = decodeURIComponent(url.split("/")[4]);
      const current = state.pipelines[name].version;
      return reply(200, { versions: Array.from({ length: current }, (_, index) => ({ version: current - index, updated_by: "alice", updated_at: "2026-12-10T10:00:00Z" })) });
    }
    if (/\/versions\/\d+$/.test(url)) {
      return reply(200, { version: 1, updated_by: "alice", spec: { description: "The first ship.", steps: [{ name: "build", agent: "implement" }] } });
    }
    if (method !== "GET") requests.push({ method, url, body });
    if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: [], token_signin_enabled: true });
    if (url === "/api/v1/me") return reply(200, { auth_method: "token", role, version: "v1.0.0", token_name: "alice" });
    if (url === "/api/v1/setup") return reply(200, { ready: true, checks: [], repositories: [{ id: "p1", repo: "owner/web", name: "web" }] });
    if (url === "/api/v1/repositories") return reply(200, { repositories: [], name: "alice" });
    if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
    if (url === "/api/v1/tickets") return reply(200, { tickets: [] });
    if (url === "/api/v1/pipelines" && method === "GET") {
      const definitions = role === "admin";
      return reply(200, {
        default: state.default,
        pipelines: Object.entries(state.pipelines).sort(([a], [b]) => a.localeCompare(b)).map(([name, stored]) => ({
          ...readModel(name, stored.spec),
          ...(definitions ? { definition: { spec: stored.spec, version: stored.version, used_by: name === "default" ? ["ship → notify"] : [] } } : {}),
        })),
      });
    }
    if (url === "/api/v1/pipelines" && method === "POST") {
      state.pipelines[body.name] = { version: 1, spec: body.spec };
      return reply(201, { name: body.name });
    }
    if (url.startsWith("/api/v1/pipelines/") && method === "PUT") {
      const name = decodeURIComponent(url.slice("/api/v1/pipelines/".length));
      if (body.version !== state.pipelines[name].version) return reply(409, { error: "someone else changed it" });
      delete state.pipelines[name];
      state.pipelines[body.name] = { version: body.version + 1, spec: body.spec };
      return reply(200, { name: body.name });
    }
    if (url.startsWith("/api/v1/pipelines/") && method === "DELETE") {
      delete state.pipelines[decodeURIComponent(url.slice("/api/v1/pipelines/".length))];
      return { ok: true, status: 204, json: async () => ({}) };
    }
    if (url === "/api/v1/settings/default-pipeline" && method === "PUT") {
      state.default = body.name;
      return reply(200, { name: body.name });
    }
    if (url === "/api/v1/agents" && method === "GET") return reply(200, { agents: state.agents });
    if (url === "/api/v1/agents" && method === "POST") {
      state.agents.push({ ...body, pipelines: [], uses: [], mentions: [], version: 1 });
      return reply(201, { name: body.name });
    }
    if (url === "/api/v1/factory-files" && method === "GET") return reply(200, { files: state.files });
    if (url === "/api/v1/factory-files" && method === "POST") {
      state.files.push({ ...body, used_by: [], version: 1 });
      return reply(201, { name: body.path });
    }
    const discover = url.match(/^\/api\/v1\/mcp-servers\/([^/]+)\/discover$/);
    if (discover && method === "POST") {
      const file = state.files.find(entry => entry.path === `mcp/${discover[1]}.json`);
      if (!file) return reply(404, { error: "not found" });
      file.discovery = { state: "pending", needs: ["LINEAR_API_KEY"], runners: ["server"], tools: [] };
      return reply(202, file.discovery);
    }
    if (url === "/api/v1/mcp-accounts") return reply(200, state.mcpAccounts);
    if (url === "/api/v1/recipes") return reply(200, { recipes: state.recipes });
    if (url === "/api/v1/blocks" && method === "GET") return reply(200, { blocks: Object.entries(state.blocks).map(([name, stored]) => ({ name, ...stored })) });
    if (url === "/api/v1/blocks" && method === "POST") {
      state.blocks[body.name] = { spec: body.spec, version: 1, used_by: [] };
      return reply(201, { name: body.name });
    }
    if (url.startsWith("/api/v1/blocks/") && method === "PUT") {
      const name = decodeURIComponent(url.slice("/api/v1/blocks/".length));
      const stored = state.blocks[name];
      delete state.blocks[name];
      state.blocks[body.name] = { ...stored, spec: body.spec, version: stored.version + 1 };
      return reply(200, { name: body.name });
    }
    return reply(404, { error: `no route ${method} ${url}` });
  };

  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom" });
  let root;
  context.after(async () => {
    globalThis.IS_REACT_ACT_ENVIRONMENT = true;
    await act(async () => root?.unmount());
    await server.close();
    dom.window.close();
    for (const [name, descriptor] of previous) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    }
  });
  globalThis.IS_REACT_ACT_ENVIRONMENT = false;
  root = (await server.ssrLoadModule("/src/main.jsx")).appRoot;
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  return { state, requests };
}

const heading = () => document.querySelector("h1")?.textContent;
const go = async hash => act(async () => {
  window.location.hash = hash;
  window.dispatchEvent(new window.HashChangeEvent("hashchange"));
});
const click = async element => {
  assert.ok(element, "nothing to click");
  await act(async () => element.click());
};
const button = (label, scope = document) => scope.querySelector(`[aria-label="${label}"]`) || [...scope.querySelectorAll("button, a")].find(element => element.textContent.trim() === label) || null;
const stepNames = () => [...document.querySelectorAll(".step-editor-name")].map(input => input.value);

async function setValue(element, value) {
  assert.ok(element, "no field to fill");
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(element), "value").set;
  await act(async () => {
    setter.call(element, value);
    element.dispatchEvent(new window.Event(element.tagName === "SELECT" ? "change" : "input", { bubbles: true }));
  });
}

async function drag(from, to) {
  const fire = async (element, type) => act(async () => {
    const event = new window.Event(type, { bubbles: true, cancelable: true });
    Object.defineProperty(event, "dataTransfer", { value: { setData() {}, effectAllowed: "", dropEffect: "" } });
    element.dispatchEvent(event);
  });
  await fire(from, "dragstart");
  await fire(to, "dragover");
  await fire(to, "drop");
  await fire(from, "dragend");
}

async function eventually(check, attempts = 80) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

test("an admin makes, edits, reorders, defaults and deletes pipelines, and makes agents", { timeout: 30000 }, async context => {
  const { state, requests } = await mount(context, "admin");
  await go("#/settings/pipelines");
  await eventually(() => assert.equal(document.querySelectorAll(".preset-card").length, 2));
  const card = name => [...document.querySelectorAll(".preset-card")].find(element => element.querySelector("strong")?.textContent === name);

  // The default pipeline can be neither made default again nor deleted.
  assert.equal(button("Make default the default", card("default")), null);
  assert.ok(button("Delete default", card("default")).disabled);
  assert.equal(button("Edit ship", card("ship")).getAttribute("href"), "#/settings/pipelines/edit/ship");

  // Make default.
  await click(button("Make ship the default", card("ship")));
  await eventually(() => assert.ok(card("ship").textContent.includes("Default")));
  assert.deepEqual(requests.at(-1), { method: "PUT", url: "/api/v1/settings/default-pipeline", body: { name: "ship" } });

  // Edit: reorder by drag and by buttons, change a model, add a step, save.
  await go("#/settings/pipelines/edit/ship");
  await eventually(() => assert.equal(heading(), "Edit ship"));
  await eventually(() => assert.deepEqual(stepNames(), ["build", "approve", "publish", "notify"]));
  assert.equal(button("Save pipeline").disabled, true, "nothing to save yet");
  const items = () => [...document.querySelectorAll(".step-editor")];
  await drag(items()[3], items()[2]);
  assert.deepEqual(stepNames(), ["build", "approve", "notify", "publish"]);
  await click(button("Move step approve down"));
  assert.deepEqual(stepNames(), ["build", "notify", "approve", "publish"]);
  assert.ok(button("Move step build up").disabled);
  await setValue(items()[0].querySelector('input[id$="-model"]'), "sonnet");
  await click(button("Shell step"));
  assert.equal(items().length, 5);
  await setValue(items()[4].querySelector(".step-editor-name"), "lint");
  await setValue(items()[4].querySelector('textarea[id$="-run"]'), "make lint");
  assert.match(document.querySelector(".editor-foot").textContent, /Unsaved changes/);
  await click(button("Save pipeline"));
  await eventually(() => assert.equal(window.location.hash, "#/settings/pipelines"));
  const saved = requests.find(request => request.method === "PUT" && request.url === "/api/v1/pipelines/ship");
  assert.equal(saved.body.version, 3);
  assert.equal(saved.body.name, "ship");
  assert.deepEqual(saved.body.spec.steps, [
    { name: "build", agent: "implement", model: "sonnet" },
    { name: "notify", trigger: { pipeline: "default" } },
    { name: "approve", gate: { message: "Ship it?" } },
    { name: "publish", run: "publish.sh" },
    { name: "lint", run: "make lint" },
  ]);
  await eventually(() => assert.ok(card("ship")));

  // New pipeline: the form says what is missing before asking the server.
  await click(button("New pipeline"));
  await eventually(() => assert.equal(heading(), "New pipeline"));
  await click(button("Create pipeline"));
  const problems = document.querySelector(".editor-problems").textContent;
  assert.match(problems, /Give the pipeline a name/);
  assert.match(problems, /pick an agent/);
  assert.equal(requests.filter(request => request.method === "POST").length, 0);
  await setValue(document.querySelector("#pipeline-name"), "quick");
  await setValue(document.querySelector("#pipeline-description"), "A quick change.");
  await setValue(items()[0].querySelector(".step-editor-name"), "implement");
  await setValue(items()[0].querySelector('select[id$="-agent"]'), "implement");
  await click(button("Gate step"));
  await click(button("Step 2 kind").querySelector("button:nth-child(2)"));
  await setValue(items()[1].querySelector(".step-editor-name"), "test");
  await setValue(items()[1].querySelector('textarea[id$="-run"]'), "make test");
  await click(button("Create pipeline"));
  await eventually(() => assert.equal(window.location.hash, "#/settings/pipelines"));
  assert.deepEqual(requests.find(request => request.method === "POST" && request.url === "/api/v1/pipelines").body, {
    name: "quick",
    spec: { description: "A quick change.", steps: [{ name: "implement", agent: "implement" }, { name: "test", run: "make test" }] },
  });

  // Delete asks first.
  await eventually(() => assert.ok(card("quick")));
  await click(button("Delete quick", card("quick")));
  assert.match(document.querySelector('[role="dialog"]').textContent, /Delete quick\?/);
  await click(button("Delete pipeline"));
  await eventually(() => assert.equal(card("quick"), undefined));
  assert.deepEqual(requests.at(-1), { method: "DELETE", url: "/api/v1/pipelines/quick", body: undefined });
  assert.equal(state.pipelines.quick, undefined);

  // A new agent.
  await click(button("New agent"));
  await setValue(document.querySelector("#agent-name"), "reviewer");
  await setValue(document.querySelector("#agent-harness"), "codex");
  await setValue(document.querySelector("#agent-model"), "gpt-5-codex");
  await setValue(document.querySelector("#agent-prompt"), "Review the diff.");
  await click(button("Create agent"));
  await eventually(() => assert.equal(document.querySelector('[role="dialog"]'), null));
  assert.deepEqual(requests.at(-1), { method: "POST", url: "/api/v1/agents", body: { name: "reviewer", harness: "codex", model: "gpt-5-codex", command: "", tools: [], mcp: [], mcp_tools: {}, prompt: "Review the diff." } });
});

test("an admin adds an MCP server, with its secret on the runners, and gives it to an agent", { timeout: 30000 }, async context => {
  const { state, requests } = await mount(context, "admin");
  await go("#/settings/pipelines");
  await eventually(() => assert.ok(button("New MCP server")));
  assert.match(document.body.textContent, /No MCP servers yet/);

  await click(button("New MCP server"));
  await setValue(document.querySelector("#mcp-name"), "linear");
  await setValue(document.querySelector("#mcp-url"), "https://mcp.linear.app/mcp");
  await click(button("Add a header"));
  await setValue(document.querySelector('[aria-label="Headers name 1"]'), "Authorization");
  // A secret typed in plain is caught before it is saved.
  await setValue(document.querySelector('[aria-label="Headers value 1"]'), "Bearer lin_api_8f3k2j4h5g6f7d8s9a0q");
  assert.match(document.querySelector(".pair-warning").textContent, /looks like a secret/);
  await setValue(document.querySelector('[aria-label="Headers value 1"]'), "Bearer ${LINEAR_API_KEY}");
  assert.equal(document.querySelector(".pair-warning"), null);
  assert.match(document.querySelector(".mcp-needs").textContent, /needs LINEAR_API_KEY in env in its runner\.yaml/);
  await click(button("Create server"));
  await eventually(() => assert.equal(document.querySelector('[role="dialog"]'), null));
  // Saving it asks a runner to list its tools.
  assert.deepEqual(requests.at(-1), { method: "POST", url: "/api/v1/mcp-servers/linear/discover", body: undefined });
  const created = requests.at(-2);
  assert.equal(created.url, "/api/v1/factory-files");
  assert.equal(created.body.path, "mcp/linear.json");
  assert.deepEqual(JSON.parse(created.body.body), { type: "http", url: "https://mcp.linear.app/mcp", headers: { Authorization: "Bearer ${LINEAR_API_KEY}" } });

  // It is listed apart from scripts and prompts.
  await eventually(() => assert.ok(document.querySelector('[aria-label="MCP servers"]')));
  const row = document.querySelector('[aria-label="MCP servers"] li');
  assert.match(row.textContent, /linear.*HTTP · https:\/\/mcp\.linear\.app\/mcp/);
  assert.match(row.textContent, /Runners need LINEAR_API_KEY/);
  assert.ok(![...document.querySelectorAll('[aria-label="Scripts and prompts"] code')].some(code => code.textContent.startsWith("mcp/")));
  assert.match(row.querySelector(".mcp-discovery").textContent, /Waiting for a runner to list its tools/);

  // The page looks again until the runner has listed them.
  state.files.find(file => file.path === "mcp/linear.json").discovery = {
    state: "idle", needs: ["LINEAR_API_KEY"], runners: ["server"], tools_runner: "server", tools_at: new Date().toISOString(),
    tools: [
      { name: "get_issue", description: "Get an issue.", read_only: true },
      { name: "list_issues", read_only: true },
      { name: "delete_issue", destructive: true },
    ],
  };
  await eventually(() => assert.match(document.querySelector('[aria-label="MCP servers"] .mcp-discovery').textContent, /3 tools, listed by server just now/), 250);
  assert.ok(button("List the tools of linear"));

  // An agent gets only the tools and servers ticked on it.
  await click(button("New agent"));
  await setValue(document.querySelector("#agent-name"), "triage");
  await setValue(document.querySelector("#agent-prompt"), "Triage the issue.");
  const radio = label => [...document.querySelectorAll('input[name="agent-tools"]')].find(input => input.parentElement.textContent.includes(label));
  await click(radio("Only these"));
  const chip = name => [...document.querySelectorAll(".choice-chip")].find(element => element.textContent === name).querySelector("input");
  await click(chip("Read"));
  await click(chip("Grep"));
  await setValue(document.querySelector('[aria-label="Another tool"]'), "Bash(git *)");
  await click(button("Add"));
  assert.match(document.querySelector('[role="dialog"]').textContent, /not a tool's name/);
  const server = [...document.querySelectorAll('[aria-label="MCP servers the agent may use"] input')][0];
  assert.match(server.parentElement.textContent, /linear.*needs LINEAR_API_KEY/);
  await click(server);
  // Of linear, it may use only the tools ticked from those the runner found.
  const serverRadio = label => [...document.querySelectorAll('input[name="server-tools-linear"]')].find(input => input.parentElement.textContent.includes(label));
  await click(serverRadio("Only these"));
  const tools = document.querySelector('[aria-label="Tools of linear the agent may use"]');
  assert.match(tools.textContent, /get_issueread-only.*delete_issuedestructive/);
  await click(button("Create agent"));
  assert.match(document.querySelector('[role="dialog"]').textContent, /Pick the tools the agent may use of linear/);
  await click(button("Only the read-only tools"));
  await setValue(document.querySelector('[aria-label="Another tool of linear"]'), "create_comment");
  await click(button("Add", document.querySelector(".server-tools")));
  assert.match(tools.textContent, /create_commentno longer offered/);
  await click(button("Create agent"));
  await eventually(() => assert.equal(document.querySelector('[role="dialog"]'), null));
  assert.deepEqual(requests.at(-1), { method: "POST", url: "/api/v1/agents", body: { name: "triage", harness: "claude", model: "", command: "", tools: ["Read", "Grep"], mcp: ["linear"], mcp_tools: { linear: ["get_issue", "list_issues", "create_comment"] }, prompt: "Triage the issue." } });
  assert.equal(state.agents.at(-1).name, "triage");

  // A harness that cannot limit an agent says so instead of offering the choice.
  await click(button("New agent"));
  await setValue(document.querySelector("#agent-harness"), "codex");
  assert.equal(document.querySelector('input[name="agent-tools"]'), null);
  assert.match(document.querySelector('[role="dialog"]').textContent, /Codex agents use all of the harness's own tools and no MCP servers/);
});

test("an admin adds an MCP server that signs in with OAuth and connects its shared account", { timeout: 30000 }, async context => {
  const { state, requests } = await mount(context, "admin");
  await go("#/settings/pipelines");
  await eventually(() => assert.ok(button("New MCP server")));

  await click(button("New MCP server"));
  await setValue(document.querySelector("#mcp-name"), "figma");
  await setValue(document.querySelector("#mcp-url"), "https://mcp.figma.com/mcp");
  await setValue(document.querySelector("#mcp-sign-in"), "oauth");
  assert.match(document.querySelector(".mcp-needs").textContent, /connect the account every job shares/);
  await setValue(document.querySelector("#mcp-scope"), "files:read  profile");
  await click(button("Create server"));
  await eventually(() => assert.equal(document.querySelector('[role="dialog"]'), null));
  const created = requests.find(request => request.url === "/api/v1/factory-files" && request.method === "POST");
  assert.deepEqual(JSON.parse(created.body.body), { type: "http", url: "https://mcp.figma.com/mcp", oauth: { scope: "files:read profile" } });

  // Until someone connects an account, the row says jobs cannot sign in. The
  // page looks again while Machinist lists the server's tools.
  state.mcpAccounts = { available: true, admin: true, servers: [{ name: "figma", url: "https://mcp.figma.com/mcp", own_only: false, shared: null, own: null, people: 0 }] };
  await eventually(() => assert.match(document.querySelector('[aria-label="MCP servers"] li').textContent, /No shared account/), 250);
  const row = document.querySelector('[aria-label="MCP servers"] li');
  assert.match(row.textContent, /HTTP · https:\/\/mcp\.figma\.com\/mcp · OAuth/);
  assert.equal(button("Connect the shared account of figma").getAttribute("href"), "/auth/mcp/figma/start?account=shared");

  // Once connected, it says who connected it, and it can be disconnected.
  state.mcpAccounts.servers[0].shared = { connected_by: "Owain Lewis", connected_at: new Date().toISOString(), refreshable: true };
  state.mcpAccounts.servers[0].people = 2;
  await eventually(() => assert.match(document.querySelector('[aria-label="MCP servers"] li').textContent, /Shared account\. Connected by Owain Lewis just now\. Machinist renews its access by itself\. 2 people have connected their own\./), 250);
  assert.ok(button("Disconnect the shared account of figma"));
  assert.ok(button("Reconnect the shared account of figma"));
});

test("a member reads pipelines but cannot open the editor", { timeout: 30000 }, async context => {
  const { requests } = await mount(context, "member");
  await go("#/settings/pipelines/edit/ship");
  await eventually(() => assert.equal(window.location.hash, "#/settings/pipelines"));
  await eventually(() => assert.equal(document.querySelectorAll(".preset-card").length, 2));
  assert.equal(document.querySelector(".preset-card-actions"), null);
  assert.equal(document.querySelector('a[href="#/settings/pipelines/new"]'), null);
  assert.equal(document.querySelector('[aria-labelledby="files-title"]'), null);
  assert.equal(button("New agent"), null);
  assert.equal(requests.length, 0);
});

test("the editor previews a dry run, and restores an older version", { timeout: 30000 }, async context => {
  const { state } = await mount(context, "admin");
  await go("#/settings/pipelines/edit/ship");
  await eventually(() => assert.equal(heading(), "Edit ship"));

  // The preview draws the pipeline and how a job would end.
  await eventually(() => assert.equal(document.querySelectorAll(".preview-node").length, 4));
  assert.equal(document.querySelector(".preview-end").textContent, "The job succeeds.");
  assert.match(document.querySelector(".preview-needs").textContent, /A runner online now can take it/);

  // Picking a step and saying it fails asks again with that scenario.
  await click(button("build: Runs"));
  await click(button("Fails", document.querySelector(".preview-inspector")));
  await eventually(() => assert.equal(document.querySelector(".preview-end").textContent, "The job fails at build."));
  assert.deepEqual(state.dryRuns.at(-1).scenario, { build: { outcome: "failure" } });
  assert.equal(state.dryRuns.at(-1).name, "ship");

  // History lists each version; restoring one puts it in the form unsaved.
  await eventually(() => assert.equal(document.querySelectorAll(".history-row").length, 3));
  assert.ok(document.querySelector(".history-row .pill").textContent.includes("Current"));
  await click(button("Restore version 1"));
  await eventually(() => assert.deepEqual(stepNames(), ["build"]));
  assert.match(document.querySelector(".editor-foot").textContent, /Unsaved changes/);
  assert.equal(document.querySelector("#pipeline-name").value, "ship");
});

test("a new pipeline starts from a recipe, which adds the agents it comes with", { timeout: 30000 }, async context => {
  const { state, requests } = await mount(context, "admin");
  await go("#/settings/pipelines/new");
  await eventually(() => assert.equal(document.querySelectorAll(".recipe-card").length, 2));
  assert.match(document.querySelectorAll(".recipe-card")[0].textContent, /Adds the spec agent/);
  assert.match(document.querySelectorAll(".recipe-card")[1].textContent, /Needs pipeline staged-deploy/);

  await click(document.querySelectorAll(".recipe-card")[0]);
  await eventually(() => assert.equal(document.querySelector("#pipeline-name").value, "spec-and-build"));
  assert.deepEqual(requests.find(request => request.url === "/api/v1/agents"), { method: "POST", url: "/api/v1/agents", body: { name: "spec", harness: "claude", prompt: "Write a spec." } });
  assert.equal(document.querySelector("#pipeline-extends").value, "default");
  assert.deepEqual(stepNames(), ["spec"]);
  assert.equal(document.querySelectorAll(".recipe-card")[0].getAttribute("aria-pressed"), "true");
  assert.doesNotMatch(document.querySelectorAll(".recipe-card")[0].textContent, /Adds the spec agent/);

  await click(button("Create pipeline"));
  await eventually(() => assert.equal(window.location.hash, "#/settings/pipelines"));
  assert.deepEqual(state.pipelines["spec-and-build"].spec.steps, [{ name: "spec", before: "implement", agent: "spec" }]);
});

test("blocks are listed, made and used from a pipeline's Block step", { timeout: 30000 }, async context => {
  const { state } = await mount(context, "admin");
  await go("#/settings/pipelines");
  await eventually(() => assert.ok(button("Edit block review")));
  assert.match(document.querySelector('[aria-label="Blocks"]').textContent, /look → judge/);
  assert.match(document.querySelector('[aria-label="Blocks"]').textContent, /Used by ship → check/);

  // A new block is a description and steps; it cannot use another block.
  await go("#/settings/pipelines/blocks/new");
  await eventually(() => assert.equal(heading(), "New block"));
  assert.equal(button("Use a block"), null);
  await setValue(document.querySelector("#block-name"), "lint");
  await setValue(document.querySelector("#block-description"), "Run the linters.");
  const items = () => [...document.querySelectorAll(".step-editor")];
  await click(button("Shell", items()[0]));
  await setValue(items()[0].querySelector(".step-editor-name"), "lint");
  await setValue(items()[0].querySelector('textarea[id$="-run"]'), "make lint");
  await click(button("Create block"));
  await eventually(() => assert.equal(window.location.hash, "#/settings/pipelines"));
  assert.deepEqual(state.blocks.lint.spec, { description: "Run the linters.", steps: [{ name: "lint", run: "make lint" }] });

  // A pipeline's Block step picks a block and says what its steps are called.
  await go("#/settings/pipelines/edit/ship");
  await eventually(() => assert.equal(heading(), "Edit ship"));
  await click(button("Use a block"));
  const added = items().at(-1);
  await setValue(added.querySelector(".step-editor-name"), "check");
  await setValue(added.querySelector('select[id$="-uses"]'), "review");
  assert.match(added.textContent, /check-look, check-judge/);
  await click(button("Save pipeline"));
  await eventually(() => assert.equal(window.location.hash, "#/settings/pipelines"));
  assert.deepEqual(state.pipelines.ship.spec.steps.at(-1), { name: "check", uses: "review" });
});

test("the canvas edits a pipeline's steps, and simulates a job", { timeout: 30000 }, async context => {
  const { state } = await mount(context, "admin", { view: "canvas" });
  await go("#/settings/pipelines/edit/ship");
  await eventually(() => assert.equal(heading(), "Edit ship"));
  const nodeNames = () => [...document.querySelectorAll(".react-flow__node .canvas-node-label")].map(node => node.textContent);
  const nodeOf2 = name => [...document.querySelectorAll(".react-flow__node")].find(node => node.querySelector(".canvas-node-label")?.textContent === name);
  await eventually(() => assert.deepEqual(nodeNames(), ["build", "approve", "publish", "notify"]));
  // The settings that are set show in a line; the panel starts closed.
  assert.equal(document.querySelector(".editor-settings").open, false);

  // A palette click adds a step last, named, and opens it.
  await click(button("Add Shell step"));
  await eventually(() => assert.deepEqual(nodeNames(), ["build", "approve", "publish", "notify", "shell-1"]));
  assert.equal(document.querySelector("#canvas-step-name").value, "shell-1");
  await setValue(document.querySelector("#canvas-step-name"), "lint");
  await setValue(document.querySelector('.canvas-inspector textarea[id$="-run"]'), "make lint");
  // A step's prompt, for what its agent is for here.
  await click(nodeOf2("build"));
  await setValue(document.querySelector('.canvas-inspector textarea[id$="-prompt"]'), "Build the API only.");
  assert.match(document.querySelector(".canvas-inspector .step-agent-prompt").textContent, /Implement the change/);
  await click(nodeOf2("lint"));
  await eventually(() => assert.ok(nodeNames().includes("lint")));

  // The + on the wire after build puts a gate there.
  const idOf = name => [...document.querySelectorAll(".react-flow__node")].find(node => node.querySelector(".canvas-node-label")?.textContent === name)?.dataset.id;
  await eventually(() => assert.ok(document.querySelector(`[data-testid="rf__edge-${idOf("build")}->${idOf("approve")}"]`), "a wire runs from build to approve"));
  await click(document.querySelectorAll('[aria-label="Add a step here, after this step"]')[0]);
  await click([...document.querySelectorAll('.canvas-edge-menu [role="menuitem"]')].find(item => item.textContent === "Gate"));
  await eventually(() => assert.deepEqual(nodeNames(), ["build", "gate-1", "approve", "publish", "notify", "lint"]));

  // Disconnecting a step keeps it on the canvas, out of the flow; saving then
  // asks for it to be wired in or deleted.
  await click(button("Disconnect"));
  await click(button("Save pipeline"));
  await eventually(() => assert.match(document.querySelector(".editor-problems").textContent, /gate-1 is not connected/));
  // With nothing selected, the help lists steps not wired in.
  await click(button("Close"));
  await click(document.querySelector(".canvas-loose .link-button"));
  assert.equal(document.querySelector("#canvas-step-name").value, "gate-1");
  await click(button("Delete step"));

  await click(button("Save pipeline"));
  await eventually(() => assert.equal(window.location.hash, "#/settings/pipelines"));
  assert.deepEqual(state.pipelines.ship.spec.steps.map(step => step.name), ["build", "approve", "publish", "notify", "lint"]);
  assert.deepEqual(state.pipelines.ship.spec.steps.at(-1), { name: "lint", run: "make lint" });
  assert.equal(state.pipelines.ship.spec.steps[0].prompt, "Build the API only.");

  // Simulate paints each node with what a dry run says it does.
  await go("#/settings/pipelines/edit/ship");
  await eventually(() => assert.equal(nodeNames().length, 5));
  await click(button("Simulate"));
  await eventually(() => assert.equal(document.querySelector(".canvas-sim-end")?.textContent, "The job succeeds."));
  await eventually(() => assert.equal(document.querySelector('.canvas-node[data-result="runs"] .canvas-node-label')?.textContent, "build"));
  assert.equal(document.querySelector(".canvas-palette"), null, "no palette while simulating");
  await click(button("Build"));

  // Either side panel folds away to give the canvas room, and stays folded next time.
  await click(document.querySelector('button[aria-label="Hide step palette"]'));
  assert.equal(document.querySelector(".canvas-palette"), null);
  await click(document.querySelector('button[aria-label="Hide step settings"]'));
  assert.equal(document.querySelector(".canvas-inspector"), null);
  assert.equal(window.localStorage.getItem("machinist-canvas-inspector"), "closed");
  await click(document.querySelector('button[aria-label="Show step palette"]'));
  await click(document.querySelector('button[aria-label="Show step settings"]'));
  assert.ok(document.querySelector(".canvas-palette"));
  assert.ok(document.querySelector(".canvas-inspector"));

  // The list view shows the same steps, and leads back to the canvas.
  await click(button("List view"));
  await eventually(() => assert.deepEqual(stepNames(), ["build", "approve", "publish", "notify", "lint"]));
  await click(button("Canvas view"));
  await eventually(() => assert.equal(nodeNames().length, 5));
});

test("an extending pipeline is built on the canvas among its base's steps", { timeout: 30000 }, async context => {
  const { state } = await mount(context, "admin", { view: "canvas" });
  state.pipelines.docs = { version: 1, spec: { extends: "default", steps: [{ name: "lint", after: "checkout", run: "make lint" }] } };
  await go("#/settings/pipelines/edit/docs");
  await eventually(() => assert.equal(heading(), "Edit docs"));
  const nodeNames = () => [...document.querySelectorAll(".react-flow__node .canvas-node-label")].map(node => node.textContent);
  const nodeOf = name => [...document.querySelectorAll(".react-flow__node")].find(node => node.querySelector(".canvas-node-label")?.textContent === name);
  await eventually(() => assert.deepEqual(nodeNames(), ["checkout", "lint", "implement"]));
  assert.equal(nodeOf("checkout").querySelector(".canvas-node-tag").title, "From default");
  assert.equal(nodeOf("lint").querySelector(".canvas-node-tag"), null);
  assert.match(document.querySelector(".canvas-help-base").textContent, /extends default/);

  // A step added last goes after the base's steps; the + after the start puts
  // one ahead of them.
  await click(button("Add Shell step"));
  await setValue(document.querySelector('.canvas-inspector textarea[id$="-run"]'), "make docs");
  await eventually(() => assert.deepEqual(nodeNames(), ["checkout", "lint", "implement", "shell-1"]));
  const afterStart = '[aria-label="Add a step here, after the start"]';
  await eventually(() => assert.ok(document.querySelector(afterStart)));
  await click(document.querySelector(afterStart));
  await click([...document.querySelectorAll('.canvas-edge-menu [role="menuitem"]')].find(item => item.textContent === "Gate"));
  await eventually(() => assert.deepEqual(nodeNames(), ["gate-1", "checkout", "lint", "implement", "shell-1"]));

  // A base step changes some of its settings, and only those are saved.
  await click(nodeOf("implement"));
  await eventually(() => assert.ok(button("Change this step")));
  await click(button("Change this step"));
  await click(button("Add an If"));
  await eventually(() => assert.ok(document.querySelector("#canvas-if-condition")));
  await setValue(document.querySelector("#canvas-if-condition"), "inputs.docs == 'yes'");
  await eventually(() => assert.equal(nodeOf("implement").querySelector(".canvas-node-tag").textContent, "changed"));

  await click(button("Save pipeline"));
  await eventually(() => assert.equal(window.location.hash, "#/settings/pipelines"));
  assert.deepEqual(state.pipelines.docs.spec.steps, [
    { name: "gate-1", gate: { message: "Approve to go on?" }, before: "checkout" },
    { name: "lint", run: "make lint", after: "checkout" },
    { name: "implement", if: "inputs.docs == 'yes'" },
    { name: "shell-1", run: "make docs", after: "implement" },
  ]);
});

test("a condition is an If on the canvas, in front of its step", { timeout: 30000 }, async context => {
  const { state } = await mount(context, "admin", { view: "canvas" });
  state.pipelines.ship.spec.steps[2] = { name: "publish", run: "publish.sh", if: "steps.approve.outcome == 'success'" };
  await go("#/settings/pipelines/edit/ship");
  await eventually(() => assert.equal(heading(), "Edit ship"));
  const ifs = () => [...document.querySelectorAll(".react-flow__node .canvas-if-text")].map(node => node.textContent);
  await eventually(() => assert.deepEqual(ifs(), ["steps.approve.outcome == 'success'"]));
  // Its wires: yes down to publish, no past it to notify.
  await eventually(() => assert.deepEqual([...document.querySelectorAll(".canvas-edge-label")].map(label => label.textContent).sort(), ["no", "yes"]));
  assert.ok(document.querySelector(".palette, .canvas-palette").textContent.includes("If"));

  // Selecting a step and clicking If in the palette puts one in front of it.
  const nodeOf = name => [...document.querySelectorAll(".react-flow__node")].find(node => node.querySelector(".canvas-node-label")?.textContent === name);
  await click(nodeOf("notify"));
  await click(button("Add If step"));
  await eventually(() => assert.ok(document.querySelector("#canvas-if-condition")));
  assert.match(document.querySelector(".canvas-if-for").textContent, /notify runs/);
  // Until it has a condition, the If says so.
  await eventually(() => assert.match(document.querySelector(".canvas-if[data-open] .canvas-if-problem")?.getAttribute("aria-label") || "", /notify: write the If's condition/));
  await setValue(document.querySelector("#canvas-if-condition"), "steps.publish.outcome == 'success'");
  await eventually(() => assert.equal(ifs().length, 2));

  // The publish If goes, so publish runs every time.
  const publishIf = [...document.querySelectorAll(".react-flow__node")].find(node => node.querySelector(".canvas-if-text")?.textContent.startsWith("steps.approve"));
  await click(publishIf);
  await click(button("Remove the If"));
  await eventually(() => assert.equal(ifs().length, 1));

  await click(button("Save pipeline"));
  await eventually(() => assert.equal(window.location.hash, "#/settings/pipelines"));
  const steps = state.pipelines.ship.spec.steps;
  assert.equal(steps[2].if, undefined);
  assert.equal(steps[3].if, "steps.publish.outcome == 'success'");
});
