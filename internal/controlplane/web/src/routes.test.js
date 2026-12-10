import assert from "node:assert/strict";
import test from "node:test";
import { jobHref, projectHref, redirectFor, routeFromHash, settingsHref } from "./routes.js";

test("the dashboard, projects, automations and runners are addressable", () => {
  for (const view of ["dashboard", "projects", "automations", "runners"]) assert.deepEqual(routeFromHash(`#/${view}`), { view, jobID: "" });
});

test("a project has its own route, where its jobs start", () => {
  assert.deepEqual(routeFromHash("#/projects/storefront"), { view: "project", jobID: "", projectID: "storefront" });
  assert.deepEqual(routeFromHash(projectHref("a b")), { view: "project", jobID: "", projectID: "a b" });
  assert.deepEqual(routeFromHash("#/projects/%E0%A4%A"), { view: "projects", jobID: "" });
  assert.equal(redirectFor("#/projects/"), "#/projects");
  assert.equal(redirectFor(projectHref("storefront")), "");
});

test("jobs live in a project, so the old new job form and jobs list open the projects", () => {
  for (const role of ["admin", "operator", "viewer"]) {
    for (const hash of ["#/new", "#/jobs", "#/jobs/"]) assert.equal(redirectFor(hash, role), "#/projects", hash);
  }
});

test("the old Settings projects page is now Settings repositories", () => {
  assert.equal(redirectFor("#/settings/projects"), "#/settings/repositories");
  assert.equal(redirectFor("#/settings/projects", "viewer"), "#/settings/account");
});

test("each Settings page has its own route", () => {
  for (const page of ["overview", "repositories", "github", "linear", "tokens", "pipelines"]) {
    assert.deepEqual(routeFromHash(settingsHref(page)), { view: "settings", jobID: "", page });
    assert.equal(redirectFor(settingsHref(page)), "");
  }
});

test("#/settings/presets redirects cleanly to #/settings/pipelines", () => {
  for (const role of ["admin", "operator", "viewer"]) {
    assert.deepEqual(routeFromHash("#/settings/presets", role), { view: "settings", jobID: "", page: "pipelines" });
    assert.equal(redirectFor("#/settings/presets", role), "#/settings/pipelines");
    assert.equal(redirectFor("#settings/presets", role), "#/settings/pipelines");
  }
});

test("Settings with no page, or one it does not have, opens the overview", () => {
  for (const hash of ["#/settings", "#/settings/", "#/settings/nope"]) {
    assert.deepEqual(routeFromHash(hash), { view: "settings", jobID: "", page: "overview" });
    assert.equal(redirectFor(hash), "#/settings/overview");
  }
});

test("the old setup page redirects to the Settings overview", () => {
  assert.equal(redirectFor("#/setup"), "#/settings/overview");
  assert.equal(redirectFor("#setup"), "#/settings/overview");
  for (const hash of ["", "#/", "#/jobs/t_1", "#/dashboard"]) assert.equal(redirectFor(hash), "", hash);
});

test("the app opens on the dashboard, and unknown routes return to it", () => {
  for (const hash of ["", "#/", "#/unknown", "#/home", "#/work", "#/jobs"]) assert.deepEqual(routeFromHash(hash), { view: "dashboard", jobID: "" });
});

test("a job has its own route", () => {
  assert.deepEqual(routeFromHash("#/jobs/t_123"), { view: "job", jobID: "t_123" });
  assert.deepEqual(routeFromHash(jobHref("t/1")), { view: "job", jobID: "t/1" });
});

test("a malformed job route opens the projects", () => {
  assert.deepEqual(routeFromHash("#/jobs/%E0%A4%A"), { view: "projects", jobID: "" });
});

test("an admin edits a pipeline at its own address; others land on the list", () => {
  const settings = item => ({ view: "settings", jobID: "", page: "pipelines", ...(item ? { item } : {}) });
  assert.deepEqual(routeFromHash("#/settings/pipelines/new", "admin"), settings({ kind: "pipeline", isNew: true, name: "" }));
  assert.deepEqual(routeFromHash("#/settings/pipelines/edit/ship-it", "admin"), settings({ kind: "pipeline", isNew: false, name: "ship-it" }));
  // Blocks are edited the same way, under blocks/.
  assert.deepEqual(routeFromHash("#/settings/pipelines/blocks/new", "admin"), settings({ kind: "block", isNew: true, name: "" }));
  assert.deepEqual(routeFromHash("#/settings/pipelines/blocks/edit/review", "admin"), settings({ kind: "block", isNew: false, name: "review" }));
  assert.equal(redirectFor("#/settings/pipelines/blocks/edit/review", "admin"), "");
  // A pipeline may be called "new": it is still reachable.
  assert.deepEqual(routeFromHash("#/settings/pipelines/edit/new", "admin"), settings({ kind: "pipeline", isNew: false, name: "new" }));
  assert.equal(redirectFor("#/settings/pipelines/edit/ship-it", "admin"), "");
  assert.equal(redirectFor("#/settings/pipelines/new", "admin"), "");
  assert.equal(redirectFor("#/settings/pipelines/bogus", "admin"), "#/settings/pipelines");
  assert.equal(redirectFor("#/settings/pipelines/edit/%E0%A4%A", "admin"), "#/settings/pipelines");
  for (const role of ["operator", "viewer"]) {
    assert.deepEqual(routeFromHash("#/settings/pipelines/edit/ship-it", role), settings(null));
    assert.equal(redirectFor("#/settings/pipelines/new", role), "#/settings/pipelines");
  }
});