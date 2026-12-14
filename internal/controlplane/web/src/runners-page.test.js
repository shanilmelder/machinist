import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

test("Runners: removing an offline runner asks first, then drops it from the fleet", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/runners" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const now = new Date().toISOString();
  let runners = [
    { name: "laptop", kind: "local", last_contact: now, jobs: [] },
    { name: "old-laptop", kind: "local", last_contact: "2026-01-01T00:00:00Z", jobs: [] },
  ];
  const removed = [];
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
  globalThis.fetch = async (url, options = {}) => {
    if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: [], token_signin_enabled: true });
    if (url === "/api/v1/me") return reply(200, { auth_method: "token", role: "admin", version: "v1.0.0", token_name: "alice" });
    if (url === "/api/v1/repositories") return reply(200, { repositories: [], name: "alice" });
    if (url === "/api/v1/setup") return reply(200, { ready: true, checks: [], projects: [] });
    if (url === "/api/v1/tickets") return reply(200, { tickets: [] });
    if (url === "/api/v1/runners") return reply(200, { runners, queue: { waiting: 0 } });
    if (url.startsWith("/api/v1/runners/") && options.method === "DELETE") {
      const name = decodeURIComponent(url.slice("/api/v1/runners/".length));
      removed.push(name);
      runners = runners.filter(runner => runner.name !== name);
      return reply(200, { runners, queue: { waiting: 0 } });
    }
    return reply(404, { error: `no route ${url}` });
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

  await eventually(() => assert.match(document.querySelector(".page-sub")?.textContent || "", /1 of 2 online/));
  assert.equal(document.querySelector('[aria-label="Remove laptop"]'), null, "an online runner cannot be removed");
  await act(async () => document.querySelector('[aria-label="Remove old-laptop"]').click());
  assert.deepEqual(removed, [], "removing asks first");
  assert.match(document.querySelector('[aria-label="Remove old-laptop?"]').textContent, /comes back if it asks for work again/);
  await act(async () => [...document.querySelectorAll('[aria-label="Remove old-laptop?"] button')].find(button => button.textContent === "Remove").click());
  await eventually(() => assert.match(document.querySelector(".page-sub").textContent, /1 of 1 online/));
  assert.deepEqual(removed, ["old-laptop"]);
});

test("Runners empty state shows role-aware Tokens CTA and copyable runner.yaml and start command", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "https://machinist.example/#/runners" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const copied = [];
  Object.defineProperty(dom.window.navigator, "clipboard", {
    configurable: true,
    value: { writeText: async value => { copied.push(value); } },
  });
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;

  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    dom.window.close();
    for (const [name, descriptor] of previous) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    }
  });

  const { RunnersPage } = await server.ssrLoadModule("/src/runners.jsx");
  await act(async () => root.render(React.createElement(RunnersPage, { runners: [], queue: { waiting: 0 }, loaded: true, role: "admin" })));

  const panel = document.querySelector("section.panel.runners-empty");
  assert.ok(panel, "expected structured runners-empty panel");
  assert.ok(panel.querySelector('a[href="#/settings/tokens"]'), "admin sees Tokens CTA");
  assert.match(panel.textContent, /control_plane: https:\/\/machinist\.example/);
  assert.match(panel.textContent, /machinist runner start/);

  const copyYamlBtn = panel.querySelector('button[aria-label="Copy runner.yaml"]');
  const copyStartBtn = panel.querySelector('button[aria-label="Copy start command"]');
  assert.ok(copyYamlBtn);
  assert.ok(copyStartBtn);
  await act(async () => copyYamlBtn.click());
  await act(async () => copyStartBtn.click());
  assert.equal(copied.length, 2);
  assert.match(copied[0], /control_plane: https:\/\/machinist\.example/);
  assert.equal(copied[1], "machinist runner start");
  assert.match(copyYamlBtn.textContent, /Copied/);
  assert.match(copyStartBtn.textContent, /Copied/);

  // Non-admin roles (member, viewer) must not see dead-end #/settings/tokens link.
  for (const role of ["member", "viewer"]) {
    await act(async () => root.render(React.createElement(RunnersPage, { runners: [], queue: { waiting: 0 }, loaded: true, role })));
    const nonAdminPanel = document.querySelector("section.panel.runners-empty");
    assert.ok(nonAdminPanel);
    assert.equal(nonAdminPanel.querySelector('a[href="#/settings/tokens"]'), null, `${role} must not see admin-only Tokens link`);
    assert.match(nonAdminPanel.textContent, /Ask an admin/);
  }
});

test("Runners: a member adds a runner of their own, sees its setup once, and can share it", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "https://machinist.example/#/runners" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  let mine = [];
  const requests = [];
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
  globalThis.fetch = async (url, options = {}) => {
    const body = options.body ? JSON.parse(options.body) : undefined;
    requests.push({ url, method: options.method || "GET", body });
    if (url === "/api/v1/me/runners" && options.method === "POST") {
      mine = [{ name: body.name, shareable: body.shareable, prefix: "mrt_ab", created_at: "2026-12-07T00:00:00Z" }];
      return reply(201, { token: "mrt_secret", name: body.name, control_plane: "https://machinist.example", runner_image: "registry.example/machinist/runner:1.2.3", runners: mine });
    }
    if (url === "/api/v1/me/runners") return reply(200, { runners: mine });
    if (url.startsWith("/api/v1/me/runners/") && options.method === "PATCH") {
      mine = mine.map(runner => ({ ...runner, shareable: body.shareable }));
      return reply(200, { runners: mine });
    }
    return reply(404, { error: `no route ${url}` });
  };
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    dom.window.close();
    for (const [name, descriptor] of previous) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    }
  });

  const { RunnersPage } = await server.ssrLoadModule("/src/runners.jsx");
  const me = { auth_method: "github", role: "member", user: { id: "usr_dev", github_login: "Dev" } };
  const fleet = [
    { name: "shared-box", kind: "local", last_contact: new Date().toISOString(), jobs: [] },
    { name: "boss-pc", kind: "local", last_contact: new Date().toISOString(), jobs: [], owner_user_id: "usr_boss", owner_login: "boss", shareable: true },
  ];
  await act(async () => root.render(React.createElement(RunnersPage, { runners: fleet, queue: { waiting: 0 }, loaded: true, role: "member", me })));
  await eventually(() => assert.ok(document.querySelector('[aria-labelledby="my-runners-title"] button')));

  // Every runner says whose it is.
  const rows = document.querySelectorAll("ul.list > li");
  assert.match(rows[0].textContent, /Shared/);
  assert.match(rows[1].textContent, /@boss · shareable/);

  await act(async () => [...document.querySelectorAll("button")].find(button => button.textContent.includes("Add runner")).click());
  const nameField = document.getElementById("my-runner-name");
  assert.equal(nameField.value, "dev-pc", "suggests a name from the login");
  await act(async () => document.querySelector('form[aria-label="New runner"]').dispatchEvent(new dom.window.Event("submit", { bubbles: true, cancelable: true })));

  const create = requests.find(request => request.method === "POST");
  assert.deepEqual(create.body, { name: "dev-pc", shareable: false });
  const reveal = document.querySelector('section[aria-label="New runner setup"]');
  assert.ok(reveal, "shows the setup once");
  assert.match(reveal.textContent, /control_plane: https:\/\/machinist\.example/);
  assert.match(reveal.textContent, /mrt_secret/);
  // Docker first: the image, and the token in .env alone.
  assert.equal(reveal.querySelector('[role="tab"][aria-selected="true"]').textContent, "In Docker");
  assert.match(reveal.textContent, /image: registry\.example\/machinist\/runner:1\.2\.3/);
  assert.match(reveal.textContent, /MACHINIST_RUNNER_TOKEN=mrt_secret/);
  assert.equal(reveal.querySelector(".form-error"), null, "an image is named, so nothing to replace");
  await act(async () => [...reveal.querySelectorAll('[role="tab"]')].find(tab => tab.textContent === "On this machine").click());
  assert.match(reveal.textContent, /token_file: \.machinist\/runner\.token/);
  assert.match(reveal.textContent, /machinist runner start/);
  assert.doesNotMatch(reveal.textContent, /compose\.yaml/);

  const share = document.querySelector('ul[aria-label="My runners"] input[type="checkbox"]');
  assert.equal(share.checked, false);
  await act(async () => share.click());
  await eventually(() => assert.equal(document.querySelector('ul[aria-label="My runners"] input[type="checkbox"]').checked, true));
  assert.deepEqual(requests.find(request => request.method === "PATCH"), { url: "/api/v1/me/runners/dev-pc", method: "PATCH", body: { shareable: true } });

  await act(async () => [...document.querySelectorAll("button")].find(button => button.textContent.includes("Done")).click());
  assert.equal(document.querySelector('section[aria-label="New runner setup"]'), null, "the token is gone once dismissed");
});

async function eventually(check, attempts = 60) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}
