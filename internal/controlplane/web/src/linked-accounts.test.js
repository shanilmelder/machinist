import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

async function eventually(check, attempts = 60) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

async function setupDOM(context, { url, fetchImpl }) {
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
  return {
    server,
    async render(element) {
      globalThis.IS_REACT_ACT_ENVIRONMENT = true;
      const { createRoot } = await import("react-dom/client");
      root = createRoot(document.getElementById("root"));
      await act(async () => { root.render(element); });
    },
  };
}

function type(selector, value) {
  const input = document.querySelector(selector);
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), "value").set;
  setter.call(input, value);
  input.dispatchEvent(new window.Event("input", { bubbles: true }));
}

function button(text) {
  return [...document.querySelectorAll("button")].find(element => element.textContent.trim() === text);
}

test("a member who signs in with Microsoft links an Azure DevOps token on My Account", { timeout: 30000 }, async context => {
  let accounts = {
    github: { available: true, linked: false, sign_in: true },
    microsoft: { available: true, linked: true, sign_in: true, name: "Ada Lovelace", email: "ada@contoso.com", linked_at: "2026-12-01T10:00:00Z" },
    azure_devops: { available: true, linked: false, organization: "shanilmelder" },
  };
  const posted = [];
  const env = await setupDOM(context, {
    url: "http://localhost/#/settings/account?linked=microsoft",
    fetchImpl: async (url, options = {}) => {
      if (url === "/api/v1/me/sessions") return reply(200, { sessions: [] });
      if (url === "/api/v1/me/linked-accounts") return reply(200, accounts);
      if (url === "/api/v1/me/linked-accounts/azure-devops" && options.method === "POST") {
        const body = JSON.parse(options.body);
        posted.push(body.token);
        if (body.token === "bad") return reply(400, { error: "shanilmelder did not accept that token" });
        accounts = { ...accounts, azure_devops: { available: true, linked: true, name: "Ada Lovelace", email: "ada@contoso.com", organization: "shanilmelder" } };
        return reply(200, accounts.azure_devops);
      }
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { AccountPage } = await env.server.ssrLoadModule("/src/team-pages.jsx");
  await env.render(React.createElement(AccountPage, {
    me: { role: "member", user: { id: "usr_1", github_login: "", name: "Ada Lovelace", email: "ada@contoso.com" } },
    onSignedOut: () => {},
  }));

  await eventually(() => assert.equal(document.querySelectorAll(".linked-item").length, 3));
  assert.match(document.querySelector(".linked-notice").textContent, /Microsoft account is linked/);
  assert.equal(window.location.hash, "#/settings/account", "the notice is dropped from the address");
  assert.match(document.querySelector(".account-meta").textContent, /ada@contoso\.com/);
  assert.doesNotMatch(document.querySelector(".account-meta").textContent, /@ada@|^@/);
  // Microsoft is her only sign-in, so it cannot be unlinked.
  assert.equal(button("Unlink").disabled, true);
  assert.equal(document.querySelector('a[href="/auth/github/start?link=1"]').textContent, "Link GitHub");

  await act(async () => button("Add token").click());
  assert.match(document.querySelector("#azure-token-hint a").href, /dev\.azure\.com\/shanilmelder\/_usersSettings\/tokens/);
  await act(async () => type("#azure-token", "bad"));
  await act(async () => document.querySelector(".linked-token-form").requestSubmit());
  await eventually(() => assert.match(document.querySelector(".page-error")?.textContent || "", /did not accept that token/));
  await act(async () => type("#azure-token", "good-pat"));
  await act(async () => document.querySelector(".linked-token-form").requestSubmit());
  await eventually(() => assert.match(document.querySelector(".linked-notice")?.textContent || "", /Azure DevOps is linked/));
  assert.deepEqual(posted, ["bad", "good-pat"]);
  assert.equal(document.querySelector("#azure-token"), null);
  assert.equal(document.querySelectorAll(".linked-item .pill-success").length, 2);
});

test("an email invite asks for a mail server, then emails a fresh link", { timeout: 30000 }, async context => {
  const calls = [];
  let emailReady = false;
  const invite = { id: "inv_1", role: "member", email: "ada@contoso.com", created_by: "usr_1", expires_at: "2026-12-21T00:00:00Z", created_at: "2026-12-14T00:00:00Z" };
  const env = await setupDOM(context, {
    url: "http://localhost/#/settings/team",
    fetchImpl: async (url, options = {}) => {
      calls.push(`${options.method || "GET"} ${url}`);
      if (url === "/api/v1/team/members") return reply(200, { members: [] });
      if (url === "/api/v1/team/invites" && options.method === "POST") return reply(201, { invite, invite_url: "https://m.example/#/invite#one", emailed: false, email_setup_needed: true });
      if (url === "/api/v1/team/invites") return reply(200, { invites: [invite] });
      if (url === "/api/v1/settings/email" && options.method === "PUT") {
        const body = JSON.parse(options.body);
        if (body.smtp_host.includes(":")) return reply(400, { error: "smtp_host: \"smtp.example.com:587\" should be a host name alone" });
        assert.equal(body.smtp_port, 465);
        emailReady = true;
        return reply(200, { configured: true, source: "settings" });
      }
      if (url === "/api/v1/team/invites/inv_1/regenerate") {
        assert.ok(emailReady);
        return reply(200, { invite, invite_url: "https://m.example/#/invite#two", emailed: true });
      }
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { TeamPage } = await env.server.ssrLoadModule("/src/team-pages.jsx");
  await env.render(React.createElement(TeamPage, { onSignedOut: () => {} }));
  await eventually(() => assert.ok(document.querySelector("#invite-target-type")));

  const kind = document.querySelector("#invite-target-type");
  await act(async () => {
    kind.value = "email";
    kind.dispatchEvent(new window.Event("change", { bubbles: true }));
  });
  await act(async () => type("#invite-target-value", "ada@contoso.com"));
  await act(async () => document.querySelector(".team-invite-form").requestSubmit());
  await eventually(() => assert.ok(document.querySelector(".email-setup")));
  assert.match(document.querySelector(".team-invite-url").textContent, /#one/);

  await act(async () => type("#smtp-host", "smtp.example.com:587"));
  await act(async () => type("#smtp-from", "Machinist <machinist@example.com>"));
  const port = document.querySelector("#smtp-port");
  await act(async () => {
    port.value = "465";
    port.dispatchEvent(new window.Event("change", { bubbles: true }));
  });
  await act(async () => document.querySelector(".email-setup").requestSubmit());
  await eventually(() => assert.match(document.querySelector(".email-setup .form-error")?.textContent || "", /host name alone/));
  await act(async () => type("#smtp-host", "smtp.example.com"));
  await act(async () => document.querySelector(".email-setup").requestSubmit());
  await eventually(() => assert.match(document.querySelector(".team-invite-emailed")?.textContent || "", /Invite emailed to ada@contoso\.com/));
  assert.equal(document.querySelector(".email-setup"), null);
  assert.match(document.querySelector(".team-invite-url").textContent, /#two/);
  assert.ok(calls.includes("PUT /api/v1/settings/email") && calls.includes("POST /api/v1/team/invites/inv_1/regenerate"));
});

test("a member connects their own account to an OAuth MCP server on My Account", { timeout: 30000 }, async context => {
  let own = null;
  const deleted = [];
  const env = await setupDOM(context, {
    url: "http://localhost/#/settings/account?mcp_connected=tracker",
    fetchImpl: async (url, options = {}) => {
      if (url === "/api/v1/mcp-accounts") {
        return reply(200, {
          available: true,
          admin: false,
          servers: [
            { name: "figma", url: "https://mcp.figma.com/mcp", own_only: false, shared: { connected_by: "Owain", connected_at: "2026-12-14T10:00:00Z", refreshable: true }, own: null, people: 0 },
            { name: "tracker", url: "https://mcp.example.com/mcp", own_only: true, shared: null, own, people: own ? 1 : 0 },
          ],
        });
      }
      if (options.method === "DELETE") {
        deleted.push(url);
        own = null;
        return { ok: true, status: 204, json: async () => ({}) };
      }
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  own = { connected_at: new Date().toISOString(), refreshable: true };
  const { McpAccountsPanel } = await env.server.ssrLoadModule("/src/linked-accounts.jsx");
  await env.render(React.createElement(McpAccountsPanel, { onSignedOut: () => {} }));

  await eventually(() => assert.equal(document.querySelectorAll("#root .linked-item").length, 2));
  // The notice from coming back says it worked, once.
  assert.match(document.querySelector(".linked-notice").textContent, /tracker is connected/);
  assert.equal(window.location.hash, "#/settings/account");
  const [figma, tracker] = document.querySelectorAll("#root .linked-item");
  assert.match(figma.textContent, /Your jobs use the shared account/);
  assert.equal(figma.querySelector("a").getAttribute("href"), "/auth/mcp/figma/start?account=own");
  assert.match(tracker.textContent, /Connected/);
  assert.match(tracker.textContent, /renews its access by itself/);

  await act(async () => [...tracker.querySelectorAll("button")].find(element => element.textContent.includes("Disconnect")).click());
  await eventually(() => assert.match(document.querySelectorAll("#root .linked-item")[1].textContent, /cannot use this server without it/));
  assert.deepEqual(deleted, ["/api/v1/mcp-accounts/tracker/own"]);
});
