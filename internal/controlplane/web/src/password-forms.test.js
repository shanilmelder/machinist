import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

// react-dom is imported only once the DOM is in place: it decides at load
// how to listen for typing.
async function mountSignIn(context, { url, authStatus, fetchImpl, props = {} }) {
  const dom = new JSDOM('<div id="root"></div>', { url });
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
  const { SignIn } = await server.ssrLoadModule("/src/sign-in.jsx");
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  const { createRoot } = await import("react-dom/client");
  root = createRoot(document.getElementById("root"));
  await act(async () => {
    root.render(React.createElement(SignIn, { authStatus, onSignedIn: () => {}, ...props }));
  });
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

const jsonReply = (status, body) => ({ ok: status < 400, status, json: async () => body });

test("an email invitee chooses a password, with GitHub offered beside it", { timeout: 30000 }, async context => {
  const posted = [];
  let signedIn = 0;
  await mountSignIn(context, {
    url: "http://localhost/#/invite#minv_secret123",
    authStatus: { methods: ["github", "password"], token_signin_enabled: false },
    props: { onSignedIn: () => { signedIn += 1; } },
    fetchImpl: async (url, options = {}) => {
      if (url === "/api/v1/invites/prepare") return jsonReply(200, { valid: true, role: "member", email: "ada@contoso.com", password: true, start_urls: { github: "/auth/github/start" } });
      if (url === "/api/v1/invites/accept-password") {
        posted.push(JSON.parse(options.body));
        return jsonReply(200, { name: "Ada" });
      }
      throw new Error(`unexpected ${url}`);
    },
  });
  await until(() => assert.ok(document.querySelector("#invite-email")));
  assert.equal(document.querySelector("#invite-email").value, "ada@contoso.com");
  assert.equal(document.querySelector("#invite-email").readOnly, true);
  assert.match(document.querySelector('[role="status"]').textContent, /Choose a password to accept, or use an account you already have/);
  assert.equal(document.querySelector("#email"), null, "no sign-in form while accepting an invite");
  assert.ok(document.querySelector('a[href="/auth/github/start"]'));

  const create = [...document.querySelectorAll("button")].find(element => element.textContent === "Create account");
  await act(async () => typeInto("#invite-name", "Ada Lovelace"));
  await act(async () => typeInto("#new-password", "a long enough password"));
  assert.equal(create.disabled, true, "the password must be confirmed");
  await act(async () => typeInto("#confirm-password", "a long enough password"));
  assert.equal(create.disabled, false);
  await act(async () => document.querySelector('form[aria-label="Create your account"]').requestSubmit());
  await until(() => assert.equal(signedIn, 1));
  assert.deepEqual(posted, [{ name: "Ada Lovelace", password: "a long enough password" }]);
});

test("a member signs in with email and password, and asks for a reset link", { timeout: 30000 }, async context => {
  const calls = [];
  let signedIn = 0;
  await mountSignIn(context, {
    url: "http://localhost/#/sign-in",
    authStatus: { methods: ["password"], token_signin_enabled: false, password_reset_email: true },
    props: { onSignedIn: () => { signedIn += 1; } },
    fetchImpl: async (url, options = {}) => {
      const body = JSON.parse(options.body);
      calls.push([url, body]);
      if (url === "/api/v1/auth/password") return body.password === "right password!" ? jsonReply(200, { name: "Ada" }) : jsonReply(401, { error: "no" });
      if (url === "/api/v1/auth/password/forgot") return jsonReply(202, { accepted: true });
      throw new Error(`unexpected ${url}`);
    },
  });
  await act(async () => typeInto("#email", "ada@contoso.com"));
  await act(async () => typeInto("#password", "wrong password"));
  await act(async () => document.querySelector('form[aria-label="Sign in with email"]').requestSubmit());
  await until(() => assert.match(document.querySelector('[role="alert"]')?.textContent || "", /do not match an account/));
  await act(async () => typeInto("#password", "right password!"));
  await act(async () => document.querySelector('form[aria-label="Sign in with email"]').requestSubmit());
  await until(() => assert.equal(signedIn, 1));

  await act(async () => [...document.querySelectorAll("button")].find(element => element.textContent === "Forgot password?").click());
  assert.equal(document.querySelector("#forgot-email").value, "ada@contoso.com", "the address typed carries over");
  await act(async () => document.querySelector(".sign-in-panel form").requestSubmit());
  await until(() => assert.match(document.querySelector('[role="status"]')?.textContent || "", /reset link is on its way/));
  assert.deepEqual(calls.at(-1), ["/api/v1/auth/password/forgot", { email: "ada@contoso.com" }]);
});

test("a reset link takes the secret out of the address and sets a new password", { timeout: 30000 }, async context => {
  const posted = [];
  let signedIn = 0;
  await mountSignIn(context, {
    url: "http://localhost/#/reset-password#mpwr_abc",
    authStatus: { methods: ["password"], token_signin_enabled: false },
    props: { onSignedIn: () => { signedIn += 1; } },
    fetchImpl: async (url, options = {}) => {
      posted.push([url, JSON.parse(options.body)]);
      if (url === "/api/v1/auth/password/reset/check") return jsonReply(200, { email: "ada@contoso.com" });
      if (url === "/api/v1/auth/password/reset") return jsonReply(200, { name: "Ada" });
      throw new Error(`unexpected ${url}`);
    },
  });
  assert.equal(window.location.hash, "#/sign-in");
  await until(() => assert.match(document.querySelector(".sign-in-lead")?.textContent || "", /ada@contoso\.com/));
  await act(async () => typeInto("#new-password", "a brand new password"));
  await act(async () => typeInto("#confirm-password", "a brand new password"));
  await act(async () => document.querySelector(".sign-in-panel form").requestSubmit());
  await until(() => assert.equal(signedIn, 1));
  assert.deepEqual(posted, [
    ["/api/v1/auth/password/reset/check", { token: "mpwr_abc" }],
    ["/api/v1/auth/password/reset", { token: "mpwr_abc", password: "a brand new password" }],
  ]);
});
