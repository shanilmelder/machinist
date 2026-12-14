import assert from "node:assert/strict";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";
import { missingSteps, repoName, settingsNeedAttention, setupLine, shouldOpenSetup } from "./setup.js";

const checks = (...states) => ({ checks: states.map(([name, ok, required = true]) => ({ name, ok, required })) });

async function loadSetupPage(context) {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom" });
  context.after(() => server.close());
  return server.ssrLoadModule("/src/setup-page.jsx");
}

test("only required checks that fail are missing", () => {
  const setup = checks(["GitHub", true], ["Runner", false], ["Linear", false, false]);
  assert.deepEqual(missingSteps(setup).map(check => check.name), ["Runner"]);
  assert.equal(setupLine(setup), "1 of 2 required steps are done.");
  assert.equal(setupLine(checks(["GitHub", true], ["Linear", false, false])), "Machinist is ready to take jobs.");
});

test("a pasted GitHub link becomes owner/name", () => {
  assert.equal(repoName(" https://github.com/owner/repo/ "), "owner/repo");
  assert.equal(repoName("owner/repo.git"), "owner/repo");
  assert.equal(repoName("owner/my.repo"), "owner/my.repo");
  for (const bad of ["", "owner", "owner/", "a/b/c", "owner/re po"]) assert.equal(repoName(bad), "", bad);
  assert.equal(repoName("https://dev.azure.com/contoso/My%20Project/_git/api"), "dev.azure.com/contoso/My Project/api");
  assert.equal(repoName("https://contoso@dev.azure.com/contoso/Platform/_git/api.git"), "dev.azure.com/contoso/Platform/api");
  assert.equal(repoName("dev.azure.com/contoso/Platform/api"), "dev.azure.com/contoso/Platform/api");
  assert.equal(repoName("https://shanilmelder.visualstudio.com/Platform/_git/api"), "dev.azure.com/shanilmelder/Platform/api");
  assert.equal(repoName("https://shanilmelder.visualstudio.com/DefaultCollection/My%20Project/_git/web"), "dev.azure.com/shanilmelder/My Project/web");
  assert.equal(repoName("https://shanilmelder.visualstudio.com/_git/Platform"), "dev.azure.com/shanilmelder/Platform/Platform");
  for (const bad of ["https://dev.azure.com/contoso", "https://dev.azure.com/contoso/Platform/_git", "dev.azure.com/-bad/P/r", "https://dev.azure.com/contoso/P/_apis/r"]) {
    assert.equal(repoName(bad), "", bad);
  }
});

test("a new install opens on setup, but a deep link stays where it points", () => {
  const unready = checks(["Runner", false]);
  assert.equal(shouldOpenSetup(unready, ""), true);
  assert.equal(shouldOpenSetup(unready, "#/dashboard"), true);
  assert.equal(shouldOpenSetup(unready, "#/jobs/t_1"), false);
  assert.equal(shouldOpenSetup(checks(["Runner", true]), ""), false);
});

test("Settings needs attention only while a required step is missing", () => {
  assert.equal(settingsNeedAttention(checks(["Runner", true])), false);
  assert.equal(settingsNeedAttention(checks(["Runner", false])), true);
  assert.equal(settingsNeedAttention(checks(["Runner", false, false])), false);
});

test("OverviewPage and RepositoriesPage render immediately from initial setup and show layout-matched skeletons on cold load", async context => {
  const { OverviewPage, RepositoriesPage } = await loadSetupPage(context);
  const initialSetup = {
    ready: true,
    checks: [
      { name: "GitHub", ok: true, required: true, detail: "Connected as machinist-bot" },
      { name: "Runner", ok: true, required: true, detail: "1 runner online" },
    ],
    repositories: [{ repo: "owner/web", source: "app", added_by: "alice" }],
    install_url: "https://github.com/apps/machinistagent/installations/new",
  };

  // Cold loads show skeletons with accessible status labels and preserved header subtitle geometry.
  const coldOverview = renderToStaticMarkup(React.createElement(OverviewPage, { onSignedOut: () => {} }));
  assert.match(coldOverview, /class="page-sub"[^>]*><span class="skeleton skeleton-sub"/);
  assert.match(coldOverview, /class="settings-skeleton" role="status" aria-busy="true"/);
  assert.match(coldOverview, /<span class="sr-only">Checking setup<\/span>/);
  assert.doesNotMatch(coldOverview, /<p class="page-note" role="status">/);

  const coldProjects = renderToStaticMarkup(React.createElement(RepositoriesPage, { onSignedOut: () => {} }));
  assert.match(coldProjects, /class="page-sub"[^>]*><span class="skeleton skeleton-sub"/);
  assert.match(coldProjects, /class="settings-skeleton setup-repositories" role="status" aria-busy="true"/);
  assert.match(coldProjects, /<span class="sr-only">Loading repositories<\/span>/);
  assert.doesNotMatch(coldProjects, /<p class="page-note" role="status">/);

  // Warm loads with initial setup render checklist and repositories immediately without skeletons.
  const warmOverview = renderToStaticMarkup(React.createElement(OverviewPage, { setup: initialSetup, onSignedOut: () => {} }));
  assert.match(warmOverview, /Machinist is ready to take jobs\./);
  assert.match(warmOverview, /Connected as machinist-bot/);
  assert.match(warmOverview, /class="panel setup-ready"/);
  assert.match(warmOverview, /href="#\/projects"[^>]*>.*Start your first job/);
  assert.doesNotMatch(warmOverview, /settings-skeleton/);
  assert.doesNotMatch(warmOverview, /Checking setup/);

  // Unready setup hides the Start your first job CTA.
  const unreadyOverview = renderToStaticMarkup(React.createElement(OverviewPage, {
    setup: {
      ready: false,
      checks: [
        { name: "GitHub", ok: false, required: true, detail: "Neither a GitHub App nor GH_TOKEN is configured." },
        { name: "Runner", ok: false, required: true, detail: "No runner has connected yet." },
      ],
      repositories: [],
    },
    onSignedOut: () => {},
  }));
  assert.doesNotMatch(unreadyOverview, /setup-ready/);
  assert.doesNotMatch(unreadyOverview, /Start your first job/);

  const warmProjects = renderToStaticMarkup(React.createElement(RepositoriesPage, { setup: initialSetup, onSignedOut: () => {} }));
  assert.match(warmProjects, /1 repository connected\./);
  assert.match(warmProjects, /owner\/web/);
  assert.doesNotMatch(warmProjects, /settings-skeleton/);
  assert.doesNotMatch(warmProjects, /Loading repositories/);
});
