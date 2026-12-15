import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";
import { activeJobsLabel, freeRepositories, projectBody, projectForRepo, projectHref, projectLabel, projectNames, projectProblem, suggestedName } from "./projects.js";

test("a repository belongs to one project, so only free ones can start a project", () => {
  const projects = [{ id: "web", name: "Web", repo: "Owner/Web" }];
  assert.deepEqual(freeRepositories(["owner/web", "owner/api", "owner/docs"], projects), ["owner/api", "owner/docs"]);
  assert.deepEqual(freeRepositories(undefined, projects), []);
  assert.equal(projectForRepo(projects, "OWNER/WEB"), projects[0]);
  assert.equal(projectForRepo(projects, "owner/api"), null);
});

test("a new project is named after its repository until someone names it", () => {
  assert.equal(suggestedName("owner/storefront"), "storefront");
  assert.equal(suggestedName(""), "");
});

test("jobs show their project's name, or their repository when the project is unknown", () => {
  const names = projectNames([{ id: "web", name: "Web app" }]);
  assert.equal(projectLabel({ project_id: "web", repo: "owner/web" }, names), "Web app");
  assert.equal(projectLabel({ project_id: "gone", repo: "owner/old" }, names), "owner/old");
  assert.equal(projectHref("a b"), "#/projects/a%20b");
});

test("a project needs a name and a repository, within limits", () => {
  assert.equal(projectProblem({ name: "Web", repo: "owner/web" }), "");
  assert.match(projectProblem({ name: "  ", repo: "owner/web" }), /name/);
  assert.match(projectProblem({ name: "Web", repo: "" }), /repository/);
  assert.equal(projectProblem({ name: "Web", repo: "" }, { requireRepo: false }), "", "an edit keeps the repository");
  assert.match(projectProblem({ name: "x".repeat(81), repo: "owner/web" }), /80/);
  assert.match(projectProblem({ name: "Web", repo: "owner/web", description: "d".repeat(2001) }), /2000/);
  assert.deepEqual(projectBody({ name: " Web ", repo: "owner/web", description: " Shop " }), { name: "Web", repo: "owner/web", description: "Shop", image: "" });
  assert.deepEqual(projectBody({ name: "Web", description: "" }), { name: "Web", description: "", image: "" });
  assert.deepEqual(projectBody({ name: "Web", image: " registry.example.com/team/rust:1.92 " }), { name: "Web", description: "", image: "registry.example.com/team/rust:1.92" });
  assert.equal(projectProblem({ name: "Web", repo: "owner/web", image: "registry.example.com/team/rust@sha256:" + "a".repeat(64) }), "");
  assert.match(projectProblem({ name: "Web", repo: "owner/web", image: "--privileged" }), /image/);
  assert.match(projectProblem({ name: "Web", repo: "owner/web", image: "rust 1.92" }), /image/);
  assert.match(projectProblem({ name: "Web", repo: "owner/web", image: "r".repeat(513) }), /512/);
  assert.equal(activeJobsLabel(0), "No active jobs");
  assert.equal(activeJobsLabel(1), "1 active job");
  assert.equal(activeJobsLabel(3), "3 active jobs");
});

function setupDOM(url) {
  const dom = new JSDOM('<div id="root"></div>', { url });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "KeyboardEvent", "Event", "localStorage", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  return {
    dom,
    cleanup() {
      dom.window.close();
      for (const [name, descriptor] of previous) {
        if (descriptor) Object.defineProperty(globalThis, name, descriptor);
        else delete globalThis[name];
      }
    },
  };
}

const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

async function mount(context, url, fetchImpl) {
  const { cleanup } = setupDOM(url);
  globalThis.fetch = fetchImpl;
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });
  return { root, module: await server.ssrLoadModule("/src/projects-page.jsx") };
}

test("New project offers only free repositories, names the project after one, and opens it", { timeout: 30000 }, async context => {
  const created = [];
  const { root, module } = await mount(context, "http://localhost/#/projects", async (url, options = {}) => {
    if (url === "/api/v1/projects" && options.method === "POST") {
      const body = JSON.parse(options.body);
      created.push(body);
      return reply(201, { id: "api-service", ...body, active_jobs: 0 });
    }
    if (url === "/api/v1/projects") return reply(200, { projects: [{ id: "web", name: "Web", repo: "owner/web", description: "The storefront.", active_jobs: 2 }] });
    if (url === "/api/v1/repositories") return reply(200, { repositories: ["owner/web", "owner/api", "owner/docs"] });
    throw new Error(`unexpected ${url}`);
  });
  await act(async () => root.render(React.createElement(module.ProjectsPage, { role: "member", onSignedOut() {} })));
  await eventually(() => assert.ok(document.querySelector(".project-card")));
  assert.match(document.querySelector(".project-card").textContent, /Web.*owner\/web.*The storefront\..*2 active jobs/);
  assert.equal(document.querySelector(".project-card").getAttribute("href"), "#/projects/web");

  await act(async () => [...document.querySelectorAll("button")].find(button => /New project/.test(button.textContent)).click());
  await eventually(() => assert.ok(document.querySelector("select#project-repo")));
  assert.deepEqual([...document.querySelectorAll("#project-repo option")].map(option => option.value), ["owner/api", "owner/docs"], "owner/web already has a project");
  assert.equal(document.querySelector("#project-name").value, "api");

  // Until someone types a name, the name follows the repository.
  await choose("#project-repo", "owner/docs");
  assert.equal(document.querySelector("#project-name").value, "docs");
  await type("#project-name", "API service");
  await choose("#project-repo", "owner/api");
  assert.equal(document.querySelector("#project-name").value, "API service");
  await type("#project-description", "  Backend  ");
  await act(async () => document.querySelector('[role="dialog"] button[type="submit"]').click());
  await eventually(() => assert.equal(window.location.hash, "#/projects/api-service"));
  assert.deepEqual(created, [{ name: "API service", repo: "owner/api", description: "Backend", image: "" }]);
});

test("A project's page starts jobs in it, lists them, and admins can delete it", { timeout: 30000 }, async context => {
  const asked = [];
  let deleteReply = reply(409, { error: 'project "Web" has 1 active job; cancel or finish them first' });
  const project = { id: "web", name: "Web", repo: "owner/web", description: "The storefront.", created_by: "alice", created_at: new Date().toISOString(), active_jobs: 1 };
  const { root, module } = await mount(context, "http://localhost/#/projects/web", async (url, options = {}) => {
    asked.push(`${options.method || "GET"} ${url}`);
    if (url === "/api/v1/projects/web" && options.method === "DELETE") return deleteReply;
    if (url === "/api/v1/projects/web") return reply(200, project);
    if (url === "/api/v1/pipelines") return reply(200, { default: "coding", pipelines: [{ name: "coding", description: "Code.", steps: [] }] });
    if (url === "/api/v1/runners") return reply(200, { runners: [] });
    if (url.startsWith("/api/v1/tickets?")) {
      return reply(200, { tickets: [{ id: "t_1", title: "Fix the cart", repo: "owner/web", project_id: "web", state: "working", source: "web", created_at: project.created_at, updated_at: project.created_at }], total: 1, offset: 0, has_more: false, done_total: 0 });
    }
    throw new Error(`unexpected ${url}`);
  });
  await act(async () => root.render(React.createElement(module.ProjectPage, { projectID: "web", role: "admin", onSignedOut() {} })));
  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "Web"));
  assert.match(document.querySelector(".project-meta").textContent, /owner\/web.*Made by alice/);
  assert.equal(document.querySelector(".project-description").textContent, "The storefront.");
  await eventually(() => assert.match(document.querySelector(".project-jobs")?.textContent || "", /Fix the cart/));
  assert.equal(document.querySelector("form.new-job"), null, "New job opens on demand");
  await act(async () => document.querySelector("#new-job-open").click());
  await eventually(() => assert.ok(document.querySelector('[role="dialog"] form.new-job')));
  await act(async () => [...document.querySelectorAll('[role="dialog"] button')].find(button => button.textContent === "Cancel").click());
  assert.equal(document.querySelector('[role="dialog"]'), null, "Cancel closes New job");
  assert.ok(asked.some(line => line.startsWith("GET /api/v1/tickets?project=web&")), "only the project's jobs are asked for");
  assert.equal(document.querySelector('.project-jobs a[href="#/projects"]'), null, "no New job button inside the project");

  // Delete is refused while the project has active jobs, and says why.
  await act(async () => document.querySelector('button[aria-label="Delete Web"]').click());
  await act(async () => [...document.querySelectorAll('[role="dialog"] button')].find(button => /Delete project/.test(button.textContent)).click());
  await eventually(() => assert.match(document.querySelector('[role="dialog"] .form-error')?.textContent || "", /1 active job/));
  deleteReply = reply(204, null);
  await act(async () => [...document.querySelectorAll('[role="dialog"] button')].find(button => /Delete project/.test(button.textContent)).click());
  await eventually(() => assert.equal(window.location.hash, "#/projects"));
});

test("Members and viewers see what they may do on a project's page", { timeout: 30000 }, async context => {
  const project = { id: "web", name: "Web", repo: "owner/web", description: "", created_by: "upgrade", created_at: new Date().toISOString(), active_jobs: 0 };
  const { root, module } = await mount(context, "http://localhost/#/projects/web", async url => {
    if (url === "/api/v1/projects/web") return reply(200, project);
    if (url === "/api/v1/projects/missing") return reply(404, { error: 'project "missing" does not exist' });
    if (url === "/api/v1/pipelines") return reply(200, { default: "coding", pipelines: [{ name: "coding", steps: [] }] });
    if (url === "/api/v1/runners") return reply(200, { runners: [] });
    if (url.startsWith("/api/v1/tickets?")) return reply(200, { tickets: [], total: 0, offset: 0, has_more: false, done_total: 0 });
    throw new Error(`unexpected ${url}`);
  });
  await act(async () => root.render(React.createElement(module.ProjectPage, { key: "member", projectID: "web", role: "member", onSignedOut() {} })));
  await eventually(() => assert.ok(document.querySelector("#new-job-open")));
  assert.match(document.querySelector(".project-meta").textContent, /Made for jobs from before projects/);
  assert.ok([...document.querySelectorAll("button")].some(button => button.textContent === "Edit"), "members can edit");
  assert.equal(document.querySelector('button[aria-label="Delete Web"]'), null, "only admins delete");
  await eventually(() => assert.match(document.querySelector(".project-jobs .empty")?.textContent || "", /Start one with New job/));

  await act(async () => root.render(React.createElement(module.ProjectPage, { key: "viewer", projectID: "web", role: "viewer", onSignedOut() {} })));
  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "Web"));
  assert.equal(document.querySelector("#new-job-open"), null, "viewers cannot start jobs");
  assert.equal([...document.querySelectorAll("button")].find(button => button.textContent === "Edit"), undefined);

  await act(async () => root.render(React.createElement(module.ProjectPage, { key: "missing", projectID: "missing", role: "admin", onSignedOut() {} })));
  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "This project does not exist"));
});

async function type(selector, value) {
  const element = document.querySelector(selector);
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(element), "value").set;
  await act(async () => {
    setter.call(element, value);
    element.dispatchEvent(new window.Event("input", { bubbles: true }));
  });
}

async function choose(selector, value) {
  const element = document.querySelector(selector);
  await act(async () => {
    element.value = value;
    element.dispatchEvent(new window.Event("change", { bubbles: true }));
  });
}

async function eventually(check, attempts = 80) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}
