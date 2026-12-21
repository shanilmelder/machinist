import assert from "node:assert/strict";
import test from "node:test";
import { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";
import { runRequest } from "./new-job.js";
import { jobsPerHourText, jobTeamChoice, parseJobsPerHour, suggestTeamLabel, teamName, teamsStatus } from "./teams.js";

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

// The teams helpers, the Teams settings page and the team a new job is for.

test("suggestTeamLabel makes a label from a team's name", () => {
  assert.equal(suggestTeamLabel("Assessment / Proctoring"), "team:assessment-proctoring");
  assert.equal(suggestTeamLabel("  Video "), "team:video");
  assert.equal(suggestTeamLabel(""), "");
});

test("teamsStatus will not turn teams on before there is a team", () => {
  assert.equal(teamsStatus(false, []).canToggle, false);
  assert.equal(teamsStatus(false, [{ id: "t" }]).canToggle, true);
  assert.equal(teamsStatus(true, []).canToggle, true, "teams can always be turned off");
});

test("jobTeamChoice asks for a team only when there is a choice", () => {
  const video = { id: "team_v", name: "Video" };
  const platform = { id: "team_p", name: "Platform" };
  assert.deepEqual(jobTeamChoice(null), { ask: false, teams: [], initial: "", none: false, optional: false });
  assert.equal(jobTeamChoice({ enabled: false, teams: [video] }).ask, false);
  assert.deepEqual(jobTeamChoice({ enabled: true, teams: [video] }), { ask: false, teams: [video], initial: "team_v", none: false, optional: false });
  assert.deepEqual(jobTeamChoice({ enabled: true, teams: [video, platform] }), { ask: true, teams: [video, platform], initial: "team_v", none: false, optional: false });
  assert.equal(jobTeamChoice({ enabled: true, teams: [] }).none, true);
  const admin = jobTeamChoice({ enabled: true, admin: true, teams: [video] });
  assert.equal(admin.ask, true);
  assert.equal(admin.optional, true, "an admin may start a job for no team");
  assert.equal(admin.initial, "");
});

test("runRequest names the team only when one is chosen", () => {
  assert.equal(runRequest({ key: "k", pipeline: "p", prompt: "x" }).team, undefined);
  assert.equal(runRequest({ key: "k", pipeline: "p", prompt: "x", team: "team_v" }).team, "team_v");
});

test("teamName names a team the viewer knows", () => {
  assert.equal(teamName("team_v", [{ id: "team_v", name: "Video" }]), "Video");
  assert.equal(teamName("team_x", [{ id: "team_v", name: "Video" }]), "");
  assert.equal(teamName("", []), "");
});

test("Admin Settings -> Teams makes a team, adds a member and turns teams on", { timeout: 30000 }, async context => {
  const members = [
    { id: "usr_1", role: "admin", github_login: "boss", name: "Boss", email: "boss@team.example", avatar_url: "", disabled_at: null },
    { id: "usr_2", role: "member", github_login: "dev", name: "Dev", email: "dev@team.example", avatar_url: "", disabled_at: null },
    { id: "usr_3", role: "member", github_login: "gone", name: "Gone", email: "gone@team.example", avatar_url: "", disabled_at: "2026-12-01T00:00:00Z" },
  ];
  let enabled = false;
  let teams = [];
  const calls = [];

  await mountApp(context, {
    url: "http://localhost/#/settings/teams",
    fetchImpl: async (url, options = {}) => {
      const method = options.method || "GET";
      if (method !== "GET") calls.push([method, url, options.body ? JSON.parse(options.body) : null]);
      if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: ["github"], token_signin_enabled: false });
      if (url === "/api/v1/me") return reply(200, { auth_method: "github", role: "admin", version: "v1.0.0", user: { id: "usr_1", github_login: "boss", name: "Boss", email: "boss@team.example", avatar_url: "" } });
      if (url === "/api/v1/setup") return reply(200, { ready: true, checks: [], projects: [] });
      if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
      if (url === "/api/v1/team/members") return reply(200, { members });
      if (url === "/api/v1/teams" && method === "GET") return reply(200, { enabled, teams });
      if (url === "/api/v1/teams" && method === "POST") {
        const body = JSON.parse(options.body);
        const team = { id: "team_v", name: body.name, label: body.label, members: [], active_jobs: 0 };
        teams = [team];
        return reply(201, team);
      }
      if (url === "/api/v1/teams/team_v/members" && method === "POST") {
        teams = [{ ...teams[0], members: [JSON.parse(options.body).user_id] }];
        return reply(200, teams[0]);
      }
      if (url === "/api/v1/settings/teams" && method === "PUT") {
        enabled = JSON.parse(options.body).enabled;
        return reply(200, { enabled });
      }
      return reply(404, { error: `unexpected ${method} ${url}` });
    },
  });

  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "Teams"));
  await eventually(() => assert.ok(document.querySelector(".teams-switch")));
  const toggle = () => [...document.querySelectorAll(".teams-switch button")][0];
  assert.equal(toggle().disabled, true, "teams cannot be turned on before there is a team");

  const typeInto = async (selector, value) => {
    const input = document.querySelector(selector);
    const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), "value").set;
    await act(async () => {
      setter.call(input, value);
      input.dispatchEvent(new window.Event("input", { bubbles: true }));
    });
  };
  await typeInto("#team-name", "Video");
  assert.equal(document.querySelector("#team-label").value, "team:video", "the label follows the name");
  await act(async () => document.querySelector(".teams-form button[type='submit']").click());
  await eventually(() => assert.ok(document.querySelector('[data-team="team_v"]')));
  assert.deepEqual(calls[0], ["POST", "/api/v1/teams", { name: "Video", label: "team:video" }]);

  // Only people still allowed in are offered, and none already in the team.
  const add = document.querySelector("#team_v-add");
  assert.deepEqual([...add.options].map(option => option.value), ["", "usr_1", "usr_2"]);
  await act(async () => {
    add.value = "usr_2";
    add.dispatchEvent(new window.Event("change", { bubbles: true }));
  });
  await act(async () => document.querySelector(".team-card-add button[type='submit']").click());
  await eventually(() => assert.match(document.querySelector(".team-card-members")?.textContent || "", /Dev/));
  assert.deepEqual(calls[1], ["POST", "/api/v1/teams/team_v/members", { user_id: "usr_2" }]);

  assert.equal(toggle().disabled, false);
  await act(async () => toggle().click());
  await eventually(() => assert.match(document.querySelector("#teams-switch-heading").textContent, /on/));
  assert.deepEqual(calls[2], ["PUT", "/api/v1/settings/teams", { enabled: true }]);
});

test("jobsPerHourText names a team's own hourly limit, or the tracker's", () => {
  assert.equal(jobsPerHourText(0), "Tracker's hourly limit");
  assert.equal(jobsPerHourText(undefined), "Tracker's hourly limit");
  assert.equal(jobsPerHourText(1), "1 job an hour");
  assert.equal(jobsPerHourText(25), "25 jobs an hour");
});

test("parseJobsPerHour takes empty as the tracker's limit and refuses what the server would", () => {
  assert.deepEqual(parseJobsPerHour(""), { value: 0, error: "" });
  assert.deepEqual(parseJobsPerHour(" 25 "), { value: 25, error: "" });
  assert.deepEqual(parseJobsPerHour("1000"), { value: 1000, error: "" });
  for (const bad of ["0", "1001", "-3", "2.5", "ten"]) {
    assert.ok(parseJobsPerHour(bad).error, `${bad} was accepted`);
  }
});
