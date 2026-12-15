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
    azure_devops: { available: true, linked: false, organization: "shanilmelder", known_organizations: ["shanilmelder", "TIQRI-Corp"] },
  };
  const posted = [];
  const deleted = [];
  const env = await setupDOM(context, {
    url: "http://localhost/#/settings/account?linked=microsoft",
    fetchImpl: async (url, options = {}) => {
      if (url === "/api/v1/me/sessions") return reply(200, { sessions: [] });
      if (url === "/api/v1/me/linked-accounts") return reply(200, accounts);
      if (url === "/api/v1/me/linked-accounts/azure-devops" && options.method === "POST") {
        const body = JSON.parse(options.body);
        posted.push(`${body.organization}:${body.token}`);
        if (body.token === "bad") return reply(400, { error: "the Azure DevOps organization shanilmelder did not accept that token" });
        const linked = { organization: body.organization, name: "Ada Lovelace", email: body.organization === "TIQRI-Corp" ? "ada@tiqri.com" : "ada@contoso.com", linked_at: "2026-12-15T10:00:00Z" };
        accounts = { ...accounts, azure_devops: { ...accounts.azure_devops, linked: true, organizations: [...(accounts.azure_devops.organizations || []), linked] } };
        return reply(200, linked);
      }
      if (url.startsWith("/api/v1/me/linked-accounts/azure-devops?organization=") && options.method === "DELETE") {
        const organization = decodeURIComponent(url.split("=")[1]);
        deleted.push(organization);
        const organizations = accounts.azure_devops.organizations.filter(item => item.organization !== organization);
        accounts = { ...accounts, azure_devops: { ...accounts.azure_devops, linked: organizations.length > 0, organizations } };
        return reply(204, null);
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
  assert.equal(document.querySelector("#azure-organization").value, "shanilmelder");
  assert.deepEqual([...document.querySelectorAll("#azure-organizations option")].map(option => option.value), ["shanilmelder", "TIQRI-Corp"]);
  assert.match(document.querySelector("#azure-token-hint a").href, /dev\.azure\.com\/shanilmelder\/_usersSettings\/tokens/);
  await act(async () => type("#azure-token", "bad"));
  await act(async () => document.querySelector(".linked-token-form").requestSubmit());
  await eventually(() => assert.match(document.querySelector(".page-error")?.textContent || "", /did not accept that token/));
  await act(async () => type("#azure-token", "good-pat"));
  await act(async () => document.querySelector(".linked-token-form").requestSubmit());
  await eventually(() => assert.match(document.querySelector(".linked-notice")?.textContent || "", /Azure DevOps token is linked/));
  assert.equal(document.querySelector("#azure-token"), null);
  assert.equal(document.querySelectorAll(".linked-item .pill-success").length, 2);

  // A token for another organization: the form starts on the one not linked
  // yet, and the token link follows the organization typed.
  await act(async () => button("Add organization").click());
  assert.equal(document.querySelector("#azure-organization").value, "TIQRI-Corp");
  assert.match(document.querySelector("#azure-token-hint a").href, /dev\.azure\.com\/TIQRI-Corp\/_usersSettings\/tokens/);
  await act(async () => type("#azure-token", "tiqri-pat"));
  await act(async () => document.querySelector(".linked-token-form").requestSubmit());
  await eventually(() => assert.equal(document.querySelectorAll(".linked-organizations li").length, 2));
  assert.deepEqual(posted, ["shanilmelder:bad", "shanilmelder:good-pat", "TIQRI-Corp:tiqri-pat"]);
  assert.match(document.querySelectorAll(".linked-organizations li")[1].textContent, /TIQRI-Corp.*ada@tiqri\.com/);

  await act(async () => document.querySelector('[aria-label="Unlink TIQRI-Corp"]').click());
  await eventually(() => assert.equal(document.querySelectorAll(".linked-organizations li").length, 1));
  assert.deepEqual(deleted, ["TIQRI-Corp"]);
});

test("a member who signs in with a password links a GitHub token for another email, and changes the password", { timeout: 30000 }, async context => {
  let accounts = {
    password: { available: true, linked: true, sign_in: true, email: "ada@contoso.com", linked_at: "2026-12-14T10:00:00Z" },
    github: { available: true, linked: false, sign_in: false, token_available: true },
    azure_devops: { available: true, linked: false, organization: "shanilmelder" },
  };
  const calls = [];
  const env = await setupDOM(context, {
    url: "http://localhost/#/settings/account",
    fetchImpl: async (url, options = {}) => {
      const body = options.body ? JSON.parse(options.body) : null;
      calls.push([`${options.method || "GET"} ${url}`, body]);
      if (url === "/api/v1/me/sessions") return reply(200, { sessions: [] });
      if (url === "/api/v1/me/linked-accounts") return reply(200, accounts);
      if (url === "/api/v1/me/linked-accounts/github" && options.method === "POST") {
        if (body.email === "ada@contoso.com") return reply(400, { error: "that token is for @ada-codes, whose verified email addresses on GitHub do not include ada@contoso.com" });
        accounts = { ...accounts, github: { ...accounts.github, linked: true, login: "ada-codes", token: true, token_email: body.email } };
        return reply(200, accounts.github);
      }
      if (url === "/api/v1/me/password" && options.method === "PUT") return reply(200, accounts.password);
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { AccountPage } = await env.server.ssrLoadModule("/src/team-pages.jsx");
  await env.render(React.createElement(AccountPage, {
    me: { role: "member", user: { id: "usr_1", github_login: "", name: "Ada Lovelace", email: "ada@contoso.com" } },
    onSignedOut: () => {},
  }));

  await eventually(() => assert.equal(document.querySelectorAll(".linked-item").length, 3));
  const [password, github] = document.querySelectorAll(".linked-item");
  assert.match(password.textContent, /ada@contoso\.com/);
  // The password is her only way in, so it stays; GitHub sign-in is off, so
  // only a token can link it.
  assert.equal(button("Remove").disabled, true);
  assert.equal(document.querySelector('a[href="/auth/github/start?link=1"]'), null);

  await act(async () => [...github.querySelectorAll("button")].find(element => element.textContent === "Add token").click());
  assert.match(document.querySelector("#github-token-hint a").href, /github\.com\/settings\/personal-access-tokens/);
  await act(async () => type("#github-token", "ghp_token"));
  await act(async () => type("#github-email", "ada@contoso.com"));
  await act(async () => document.querySelector(".linked-token-form").requestSubmit());
  await eventually(() => assert.match(document.querySelector(".page-error")?.textContent || "", /do not include ada@contoso\.com/));
  await act(async () => type("#github-email", "ada@home.example"));
  await act(async () => document.querySelector(".linked-token-form").requestSubmit());
  await eventually(() => assert.match(document.querySelector(".linked-notice")?.textContent || "", /GitHub token is linked/));
  assert.match(document.querySelectorAll(".linked-item")[1].textContent, /@ada-codes.*Token for ada@home\.example/);
  assert.ok(button("Remove token"));

  // Changing the password asks for the current one and a confirmed new one.
  await act(async () => button("Change").click());
  assert.equal(document.querySelector("#password-email").value, "ada@contoso.com");
  await act(async () => type("#current-password", "the old password"));
  await act(async () => type("#new-password", "short"));
  assert.match(document.querySelector("#new-password-hint").textContent, /at least 12 characters/i);
  await act(async () => type("#new-password", "a brand new password"));
  await act(async () => type("#confirm-password", "a brand new passwor"));
  assert.match(document.querySelector("#new-password-hint").textContent, /do not match/);
  assert.equal(button("Save").disabled, true);
  await act(async () => type("#confirm-password", "a brand new password"));
  await act(async () => document.querySelector(".linked-token-form").requestSubmit());
  await eventually(() => assert.match(document.querySelector(".linked-notice")?.textContent || "", /password is saved/));
  const put = calls.find(([what]) => what === "PUT /api/v1/me/password");
  assert.deepEqual(put[1], { email: "ada@contoso.com", current_password: "the old password", password: "a brand new password" });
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
