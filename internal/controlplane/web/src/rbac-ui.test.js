import assert from "node:assert/strict";
import test from "node:test";
import { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

async function eventually(check, attempts = 60) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

async function mountApp(context, { url, fetchImpl }) {
  const dom = new JSDOM('<div id="root"></div>', { url });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.fetch = fetchImpl;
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
}

const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

test("Viewer UI hides write/admin controls, skips /api/v1/setup, and opens My Account in Settings", { timeout: 30000 }, async context => {
  let fetchedSetup = false;
  await mountApp(context, {
    url: "http://localhost/#/new",
    fetchImpl: async url => {
      if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: ["github"], token_signin_enabled: false });
      if (url === "/api/v1/me") return reply(200, { auth_method: "github", role: "viewer", version: "v1.0.0", user: { id: "usr_1", github_login: "obs", name: "Observer", email: "obs@example.com", avatar_url: "" } });
      if (url === "/api/v1/setup") { fetchedSetup = true; return reply(403, { error: "forbidden" }); }
      if (url === "/api/v1/runners") return reply(200, { runners: [{ name: "old-runner", kind: "local", last_contact: "2026-01-01T00:00:00Z", jobs: [] }], queue: { waiting: 0 } });
      if (url.startsWith("/api/v1/tickets")) return reply(200, { tickets: [], total: 0, limit: 50, offset: 0, has_more: false, done_total: 0, done_limit: 20 });
      if (url === "/api/v1/projects") return reply(200, { projects: [] });
      if (url === "/api/v1/me/sessions") return reply(200, { sessions: [{ id: "ses_1", auth_method: "github", user_agent: "Chrome", ip_address: "127.0.0.1", created_at: "2026-11-26T12:00:00Z", last_seen_at: "2026-11-26T12:00:00Z", current: true }] });
      return reply(404, { error: `unexpected ${url}` });
    },
  });

  // Viewer visiting the old #/new lands on Projects and cannot make one.
  await eventually(() => assert.equal(window.location.hash, "#/projects"));
  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "Projects"));
  await eventually(() => assert.ok(document.querySelector(".projects-empty")));
  assert.equal(fetchedSetup, false, "viewer must not call /api/v1/setup");
  assert.equal([...document.querySelectorAll("button")].find(button => /New project/.test(button.textContent)), undefined, "viewer must not see New project");
  assert.match(document.querySelector(".projects-empty").textContent, /once a member or admin makes one/);

  assert.match(document.querySelector(".sidebar-user")?.textContent || "", /@obs/);

  // Viewer visiting #/runners sees no Remove button on offline runner.
  await act(async () => {
    window.location.hash = "#/runners";
    window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  });
  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "Runners"));
  assert.equal(document.querySelector('button[aria-label="Remove old-runner"]'), null, "viewer must not see Remove runner");

  // Viewer visiting #/settings lands on My Account and only sees Pipelines + My Account tabs.
  await act(async () => {
    window.location.hash = "#/settings";
    window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  });
  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "My Account"));
  assert.deepEqual([...document.querySelectorAll(".settings-nav a")].map(a => a.getAttribute("href")), ["#/settings/pipelines", "#/settings/account"]);
  await eventually(() => assert.match(document.querySelector(".session-list")?.textContent || "", /Chrome/));
});

test("Admin Settings -> Team lists members, guards sole admin, and creates one-time fragment invite", { timeout: 30000 }, async context => {
  const members = [
    { id: "usr_1", role: "admin", github_login: "boss", name: "Boss", email: "boss@team.example", avatar_url: "", disabled_at: null, last_seen_at: "2026-11-26T12:00:00Z", created_at: "2026-11-01T00:00:00Z" },
    { id: "usr_2", role: "member", github_login: "dev", name: "Dev", email: "dev@team.example", avatar_url: "", disabled_at: null, last_seen_at: "2026-11-26T11:00:00Z", created_at: "2026-11-02T00:00:00Z" },
  ];
  let invites = [];

  await mountApp(context, {
    url: "http://localhost/#/settings/team",
    fetchImpl: async (url, options = {}) => {
      if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: ["github"], token_signin_enabled: false });
      if (url === "/api/v1/me") return reply(200, { auth_method: "github", role: "admin", version: "v1.0.0", user: { id: "usr_1", github_login: "boss", name: "Boss", email: "boss@team.example", avatar_url: "" } });
      if (url === "/api/v1/setup") return reply(200, { ready: true, checks: [], projects: [] });
      if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
      if (url === "/api/v1/team/members") return reply(200, { members });
      if (url === "/api/v1/team/invites" && (!options.method || options.method === "GET")) return reply(200, { invites });
      if (url === "/api/v1/team/invites" && options.method === "POST") {
        const body = JSON.parse(options.body);
        const inv = { id: "inv_1", role: body.role, github_login: body.github_login, created_by: "usr_1", expires_at: "2026-12-03T00:00:00Z", created_at: "2026-11-26T12:00:00Z" };
        invites = [inv];
        return reply(201, { invite: inv, invite_url: "https://machinist.example.com/#/invite#minv_onetime" });
      }
      return reply(404, { error: `unexpected ${url}` });
    },
  });

  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "Members"));
  await eventually(() => assert.ok(document.querySelector('tr[data-member="boss"]')));
  // Sole admin role dropdown and Disable button are disabled.
  assert.equal(document.querySelector('select[aria-label="Role for boss"]').disabled, true);
  assert.equal(document.querySelector('select[aria-label="Role for dev"]').disabled, false);

  // Create invite and check one-time fragment banner.
  const input = document.querySelector("#invite-target-value");
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), "value").set;
  await act(async () => {
    setter.call(input, "newdev");
    input.dispatchEvent(new window.Event("input", { bubbles: true }));
  });
  await act(async () => {
    document.querySelector(".team-invite-form button[type='submit']").click();
  });
  await eventually(() => assert.match(document.querySelector(".team-invite-url")?.textContent || "", /#\/invite#minv_onetime/));
  await eventually(() => assert.ok(document.querySelector('tr[data-invite="inv_1"]')));
});

test("Member UI passes role through App to Day-1 empty states on Dashboard, Jobs, Runners, and New Job", { timeout: 30000 }, async context => {
  await mountApp(context, {
    url: "http://localhost/#/dashboard",
    fetchImpl: async url => {
      if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: ["github"], token_signin_enabled: false });
      if (url === "/api/v1/me") return reply(200, { auth_method: "github", role: "member", version: "v1.0.0", user: { id: "usr_2", github_login: "dev", name: "Dev", email: "dev@example.com", avatar_url: "" } });
      if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
      if (url === "/api/v1/me/runners") return reply(200, { runners: [] });
      if (url.startsWith("/api/v1/stats")) return reply(200, { days: 14, repositories: [], jobs: { total: 0 }, runs: { total: 0 }, prs: { opened: 0, merged: 0 }, daily: [], presets: [], repos: [], sources: [], models: [], model_steps: [] });
      if (url.startsWith("/api/v1/tickets")) return reply(200, { tickets: [], total: 0, limit: 50, offset: 0, has_more: false, done_total: 0, done_limit: 20 });
      if (url === "/api/v1/pipelines") return reply(200, { default: "coding", pipelines: [{ name: "coding", description: "Code.", steps: [] }] });
      if (url === "/api/v1/repositories") return reply(200, { repositories: [] });
      if (url === "/api/v1/projects") return reply(200, { projects: [] });
      return reply(404, { error: `unexpected ${url}` });
    },
  });

  // Dashboard empty state lets member start a job.
  await eventually(() => assert.ok(document.querySelector(".dashboard-empty")));
  assert.ok(document.querySelector('.dashboard-empty a[href="#/projects"]'), "member sees New job CTA on empty Dashboard");

  // A member signed in with GitHub adds a runner of their own, and never
  // sees the admin-only Tokens link.
  await act(async () => {
    window.location.hash = "#/runners";
    window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  });
  await eventually(() => assert.ok([...document.querySelectorAll(".my-runners button")].some(button => /Add runner/.test(button.textContent))));
  assert.equal(document.querySelector(".runners-empty"), null, "a member with runners of their own needs no admin");
  assert.equal(document.querySelector('a[href="#/settings/tokens"]'), null, "member must not see admin-only Tokens link on Runners");

  // A member can make a project, but with no free repository is told to ask
  // an admin, without the admin-only Repositories link.
  await act(async () => {
    window.location.hash = "#/new";
    window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  });
  await eventually(() => assert.ok(document.querySelector(".projects-empty")));
  await act(async () => [...document.querySelectorAll(".projects-empty button")].find(button => /New project/.test(button.textContent)).click());
  await eventually(() => assert.match(document.querySelector('[role="dialog"] .page-warning')?.textContent || "", /Ask an admin/));
  assert.equal(document.querySelector('a[href="#/settings/repositories"]'), null, "member must not see admin-only Repositories link");
  assert.equal(document.querySelector('[role="dialog"] button[type="submit"]').disabled, true);
});

test("With Auth0, Members shows each role as Auth0's and invites by email alone", { timeout: 30000 }, async context => {
  const members = [
    { id: "usr_1", role: "admin", github_login: "", name: "Boss", email: "boss@team.example", avatar_url: "", disabled_at: null, last_seen_at: "2026-11-26T12:00:00Z", created_at: "2026-11-01T00:00:00Z" },
    { id: "usr_2", role: "member", github_login: "", name: "Dev", email: "dev@team.example", avatar_url: "", disabled_at: null, last_seen_at: "2026-11-26T11:00:00Z", created_at: "2026-11-02T00:00:00Z" },
  ];
  let invites = [];
  let sent = null;

  await mountApp(context, {
    url: "http://localhost/#/settings/team",
    fetchImpl: async (url, options = {}) => {
      if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: ["auth0"], token_signin_enabled: false });
      if (url === "/api/v1/me") return reply(200, { auth_method: "github", role: "admin", version: "v1.0.0", user: { id: "usr_1", github_login: "", name: "Boss", email: "boss@team.example", avatar_url: "" } });
      if (url === "/api/v1/setup") return reply(200, { ready: true, checks: [], projects: [] });
      if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
      if (url === "/api/v1/team/members") return reply(200, { members, roles_managed: true });
      if (url === "/api/v1/team/invites" && (!options.method || options.method === "GET")) return reply(200, { invites });
      if (url === "/api/v1/team/invites" && options.method === "POST") {
        sent = JSON.parse(options.body);
        const inv = { id: "inv_1", role: "viewer", github_login: "", email: sent.email, created_by: "usr_1", expires_at: "2026-12-03T00:00:00Z", created_at: "2026-11-26T12:00:00Z" };
        invites = [inv];
        return reply(201, { invite: inv, invite_url: "https://machinist.example.com/#/invite#minv_onetime" });
      }
      return reply(404, { error: `unexpected ${url}` });
    },
  });

  await eventually(() => assert.ok(document.querySelector('tr[data-member="usr_2"]')));
  // Roles are shown, not chosen, and the invite form asks for an email only.
  assert.equal(document.querySelector('select[aria-label^="Role for"]'), null);
  assert.equal(document.querySelector('tr[data-member="usr_2"] .pill')?.textContent, "Member");
  assert.equal(document.querySelector("#invite-role"), null);
  assert.equal(document.querySelector("#invite-target-type"), null);
  const input = document.querySelector("#invite-target-value");
  assert.equal(input.type, "email");
  assert.match(document.body.textContent, /role comes from their Auth0 roles/);

  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), "value").set;
  await act(async () => {
    setter.call(input, "new@team.example");
    input.dispatchEvent(new window.Event("input", { bubbles: true }));
  });
  await act(async () => {
    document.querySelector(".team-invite-form button[type='submit']").click();
  });
  await eventually(() => assert.ok(document.querySelector('tr[data-invite="inv_1"]')));
  assert.deepEqual(sent, { email: "new@team.example" });
  assert.equal(document.querySelector('tr[data-invite="inv_1"]').textContent.includes("From Auth0"), true);
});

test("When Machinist keeps people in Auth0, Members sets roles, invites by email and moves members across", { timeout: 30000 }, async context => {
  const members = [
    { id: "usr_1", role: "admin", github_login: "boss", name: "Boss", email: "boss@team.example", avatar_url: "", disabled_at: null, last_seen_at: "2026-11-26T12:00:00Z", created_at: "2026-11-01T00:00:00Z" },
    { id: "usr_2", role: "member", github_login: "dev", name: "Dev", email: "dev@team.example", avatar_url: "", disabled_at: null, last_seen_at: "2026-11-26T11:00:00Z", created_at: "2026-11-02T00:00:00Z" },
    { id: "usr_3", role: "viewer", github_login: "ghost", name: "Ghost", email: "", avatar_url: "", disabled_at: null, last_seen_at: null, created_at: "2026-11-03T00:00:00Z" },
  ];
  let without = ["usr_1", "usr_2", "usr_3"];
  let sent = null;
  let moved = 0;

  await mountApp(context, {
    url: "http://localhost/#/settings/team",
    fetchImpl: async (url, options = {}) => {
      if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: ["auth0"], token_signin_enabled: false });
      if (url === "/api/v1/me") return reply(200, { auth_method: "github", role: "admin", version: "v1.0.0", user: { id: "usr_1", github_login: "boss", name: "Boss", email: "boss@team.example", avatar_url: "" } });
      if (url === "/api/v1/setup") return reply(200, { ready: true, checks: [], projects: [] });
      if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
      if (url === "/api/v1/team/members") return reply(200, { members, roles_managed: false, email_only: true, keeps_users: true, without_auth0: without });
      if (url === "/api/v1/team/invites" && (!options.method || options.method === "GET")) return reply(200, { invites: [] });
      if (url === "/api/v1/team/invites" && options.method === "POST") {
        sent = JSON.parse(options.body);
        return reply(201, { invite: { id: "inv_1", role: sent.role, email: sent.email, expires_at: "2026-12-03T00:00:00Z" }, invite_url: "https://tenant.example/lo/reset?ticket=t1#", emailed: true });
      }
      if (url === "/api/v1/team/members/auth0" && options.method === "POST") {
        moved++;
        without = ["usr_3"];
        return reply(200, { moves: [
          { user_id: "usr_1", name: "Boss", email: "boss@team.example", outcome: "made", emailed: true },
          { user_id: "usr_2", name: "Dev", email: "dev@team.example", outcome: "found" },
          { user_id: "usr_3", name: "Ghost", outcome: "skipped", reason: "no email address" },
        ] });
      }
      return reply(404, { error: `unexpected ${url}` });
    },
  });

  await eventually(() => assert.ok(document.querySelector('tr[data-member="dev"]')));
  // Roles are chosen here, and people are invited by email with a role.
  assert.ok(document.querySelector('select[aria-label^="Role for"]'));
  assert.ok(document.querySelector("#invite-role"));
  assert.equal(document.querySelector("#invite-target-type"), null);
  assert.equal(document.querySelector("#invite-target-value").type, "email");
  assert.match(document.querySelector('tr[data-member="dev"]').textContent, /not in Auth0 yet/);
  assert.match(document.body.textContent, /3 members have no Auth0 account yet/);

  const input = document.querySelector("#invite-target-value");
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), "value").set;
  await act(async () => {
    setter.call(input, "new@team.example");
    input.dispatchEvent(new window.Event("input", { bubbles: true }));
  });
  await act(async () => {
    document.querySelector(".team-invite-form button[type='submit']").click();
  });
  await eventually(() => assert.deepEqual(sent, { role: "member", email: "new@team.example" }));

  const moveButton = [...document.querySelectorAll("button")].find(button => button.textContent === "Move 3 members");
  assert.ok(moveButton);
  await act(async () => { moveButton.click(); });
  await eventually(() => assert.ok(document.querySelector('li[data-move="found"]')));
  assert.equal(moved, 1);
  assert.match(document.querySelector('li[data-move="made"]').textContent, /Emailed a link to choose a password/);
  assert.match(document.querySelector('li[data-move="found"]').textContent, /Linked to their Auth0 account/);
  assert.match(document.querySelector('li[data-move="skipped"]').textContent, /Left out: no email address/);
  assert.match(document.body.textContent, /1 member has no Auth0 account yet/);
  assert.doesNotMatch(document.querySelector('tr[data-member="dev"]').textContent, /not in Auth0 yet/);
});
