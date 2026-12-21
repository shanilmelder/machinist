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

test("a password that is right asks for the authenticator code next", { timeout: 30000 }, async context => {
  const calls = [];
  let signedIn = 0;
  await mountSignIn(context, {
    url: "http://localhost/#/sign-in",
    authStatus: { methods: ["password"], token_signin_enabled: false },
    props: { onSignedIn: () => { signedIn += 1; } },
    fetchImpl: async (url, options = {}) => {
      const body = JSON.parse(options.body);
      calls.push([url, body]);
      if (url === "/api/v1/auth/password") return jsonReply(200, { two_factor_required: true });
      if (url === "/api/v1/auth/two-factor") {
        if (body.code === "654321") return jsonReply(200, { name: "Ada", return_to: "/#/jobs" });
        return jsonReply(400, { error: "that code is not right" });
      }
      throw new Error(`unexpected ${url}`);
    },
  });
  await act(async () => typeInto("#email", "ada@contoso.com"));
  await act(async () => typeInto("#password", "right password!"));
  await act(async () => document.querySelector('form[aria-label="Sign in with email"]').requestSubmit());
  await until(() => assert.ok(document.querySelector("#two-factor-code")));
  assert.equal(signedIn, 0, "the password alone does not sign in");
  assert.equal(document.querySelector("#two-factor-code").getAttribute("autocomplete"), "one-time-code");

  // Six digits are sent as soon as they are typed.
  await act(async () => typeInto("#two-factor-code", "111111"));
  await until(() => assert.match(document.querySelector('[role="alert"]')?.textContent || "", /not right/));
  assert.equal(document.querySelector("#two-factor-code").value, "", "a wrong code is cleared for the next");
  await act(async () => typeInto("#two-factor-code", "654321"));
  await until(() => assert.equal(signedIn, 1));
  assert.equal(window.location.hash, "#/jobs", "it goes where the sign-in was headed");
  assert.deepEqual(calls.slice(1).map(([url, body]) => [url, body.code]), [["/api/v1/auth/two-factor", "111111"], ["/api/v1/auth/two-factor", "654321"]]);
});

test("a GitHub sign-in that comes back for its code takes a recovery code", { timeout: 30000 }, async context => {
  const posted = [];
  let signedIn = 0;
  await mountSignIn(context, {
    url: "http://localhost/#/sign-in?two_factor=1",
    authStatus: { methods: ["github"], token_signin_enabled: false },
    props: { onSignedIn: () => { signedIn += 1; } },
    fetchImpl: async (url, options = {}) => {
      posted.push([url, JSON.parse(options.body)]);
      return jsonReply(200, { name: "Ada", return_to: "/" });
    },
  });
  assert.equal(window.location.hash, "#/sign-in", "the address forgets the pending sign-in");
  await act(async () => [...document.querySelectorAll("button")].find(element => element.textContent === "Use a recovery code").click());
  assert.equal(document.querySelector('label[for="two-factor-code"]').textContent, "Recovery code");
  const verify = [...document.querySelectorAll("button")].find(element => element.textContent === "Verify");
  await act(async () => typeInto("#two-factor-code", "k7mq-2xhp"));
  assert.equal(verify.disabled, true, "a recovery code is not sent half typed");
  await act(async () => typeInto("#two-factor-code", "k7mq-2xhp-9tra"));
  await act(async () => document.querySelector(".sign-in-panel form").requestSubmit());
  await until(() => assert.equal(signedIn, 1));
  assert.deepEqual(posted, [["/api/v1/auth/two-factor", { code: "k7mq-2xhp-9tra" }]]);
});

test("an expired sign-in sends the member back to sign in again", { timeout: 30000 }, async context => {
  await mountSignIn(context, {
    url: "http://localhost/#/sign-in?two_factor=1",
    authStatus: { methods: ["github"], token_signin_enabled: false },
    fetchImpl: async () => jsonReply(410, { error: "this sign-in has expired; sign in again" }),
  });
  await act(async () => typeInto("#two-factor-code", "123456"));
  await until(() => assert.match(document.querySelector('[role="alert"]')?.textContent || "", /expired/));
  assert.equal(document.querySelector("#two-factor-code"), null, "no code is asked for any more");
  await act(async () => [...document.querySelectorAll("button")].find(element => element.textContent === "Back to sign in").click());
  assert.ok(document.querySelector('a[href="/auth/github/start"]'));
});
