import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

async function mount(context, { exportName, props = {}, fetchImpl }) {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/projects" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.fetch = fetchImpl;
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  let root;
  context.after(async () => {
    await act(async () => root?.unmount());
    await server.close();
    dom.window.close();
    for (const [name, descriptor] of previous) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    }
  });
  const module = await server.ssrLoadModule("/src/two-factor.jsx");
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  const { createRoot } = await import("react-dom/client");
  root = createRoot(document.getElementById("root"));
  await act(async () => { root.render(React.createElement(module[exportName], props)); });
}

function typeInto(selector, value) {
  const input = document.querySelector(selector);
  const setValue = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, "value").set;
  setValue.call(input, value);
  input.dispatchEvent(new window.Event("input", { bubbles: true }));
}

async function until(check) {
  for (let i = 0; i < 60; i++) {
    try { check(); return; } catch (error) { if (i === 59) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
const button = text => [...document.querySelectorAll("button")].find(element => element.textContent.trim() === text);

test("a member an admin requires it of sets up an app before going on", { timeout: 30000 }, async context => {
  const calls = [];
  let done = 0;
  let signedOut = 0;
  await mount(context, {
    exportName: "TwoFactorGate",
    props: { onDone: () => { done += 1; }, onSignOut: () => { signedOut += 1; } },
    fetchImpl: async (url, options = {}) => {
      calls.push(url);
      if (url === "/api/v1/me/two-factor/setup") return reply(200, { secret: "ABCD EFGH", uri: "otpauth://totp/x", qr_svg: "<svg xmlns=\"http://www.w3.org/2000/svg\"><path d=\"M0 0h1v1h-1z\"/></svg>" });
      if (url === "/api/v1/me/two-factor/enable") return reply(200, { two_factor: { enabled: true }, recovery_codes: ["aaaa-bbbb-cccc", "dddd-eeee-ffff"], body: options.body });
      throw new Error(`unexpected ${url}`);
    },
  });
  await until(() => assert.ok(document.querySelector(".two-factor-qr svg"), "the QR code is drawn as markup"));
  assert.match(document.querySelector("h1").textContent, /Set up two-factor authentication/);
  await act(async () => typeInto("#two-factor-setup-code", "123456"));
  await act(async () => document.querySelector(".two-factor-setup").requestSubmit());
  await until(() => assert.equal(document.querySelectorAll(".recovery-code-list li").length, 2));
  assert.equal(done, 0, "the codes are shown before going on");
  await act(async () => button("I have saved them").click());
  assert.equal(done, 1);
  assert.deepEqual(calls, ["/api/v1/me/two-factor/setup", "/api/v1/me/two-factor/enable"]);
  assert.equal(signedOut, 0);
});

test("admins require two-factor authentication on Settings → Members", { timeout: 30000 }, async context => {
  const puts = [];
  let required = false;
  await mount(context, {
    exportName: "TwoFactorRulePanel",
    fetchImpl: async (url, options = {}) => {
      if (url !== "/api/v1/team/two-factor") throw new Error(`unexpected ${url}`);
      if (options.method === "PUT") {
        const body = JSON.parse(options.body);
        puts.push(body);
        if (puts.length === 1) return reply(409, { error: "set up two-factor authentication for yourself on My Account first" });
        required = body.required;
      }
      return reply(200, { required, available: true, members_without: 3 });
    },
  });
  await until(() => assert.ok(button("Require")));
  assert.match(document.querySelector(".linked-info").textContent, /3 members have no app yet/);
  await act(async () => button("Require").click());
  await until(() => assert.match(document.querySelector('[role="alert"]')?.textContent || "", /for yourself/));
  assert.ok(document.querySelector('[role="alert"] a[href="#/settings/account"]'));
  await act(async () => button("Require").click());
  await until(() => assert.ok(button("Stop requiring")));
  assert.match(document.querySelector(".linked-info").textContent, /Required.*will set one up at their next visit/);
  assert.deepEqual(puts, [{ required: true }, { required: true }]);
});
