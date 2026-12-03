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

async function mount(context, role) {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/settings/pipelines" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT", "requestAnimationFrame"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.requestAnimationFrame = callback => setTimeout(callback, 0);
  dom.window.confirm = () => true;

  const state = {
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
  await eventually(() => assert.match(card("ship").textContent, /lint/));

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
  assert.deepEqual(requests.at(-1), { method: "POST", url: "/api/v1/agents", body: { name: "reviewer", harness: "codex", model: "gpt-5-codex", command: "", prompt: "Review the diff." } });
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
