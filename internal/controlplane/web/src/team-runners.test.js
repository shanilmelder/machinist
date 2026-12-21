import assert from "node:assert/strict";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

// Runners shared with their owner's teams take teammates' jobs, as the
// runner's owner. The pages say who a job waits for, and whom a run acted as.
test("team runners say whom they run jobs as, and why a job waits", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView, runnerWaitText } = await server.ssrLoadModule("/src/job-page.jsx");
  const { harnessWaits, ownerWaits, runnerOwnerLabel } = await server.ssrLoadModule("/src/runners.jsx");

  assert.equal(runnerWaitText({ owner: "Randeer Silva", no_accounts: [] }), "This job waits for Randeer Silva's own runner, which is offline or busy.");
  assert.equal(
    runnerWaitText({ owner: "Randeer Silva", no_accounts: ["Shehani Perera"] }),
    "This job waits for Randeer Silva's own runner, which is offline or busy. Shehani Perera shares a runner with the job's team, but Machinist has no account for this repository to run it as them. Link one on My Account.",
  );
  assert.match(runnerWaitText({ shared: true }), /waits for a shared runner, or one shared with its team/);

  assert.deepEqual(ownerWaits({ blocked: [{ owner: "rsl", waiting: 2, no_accounts: ["Shehani Perera", "Esm"] }] }), [
    "2 runs are waiting for @rsl's own runner, which is offline or busy. Shehani Perera and Esm share runners with the team, but Machinist has no account for the repository to run them as each of them",
  ]);

  assert.deepEqual(runnerOwnerLabel({ owner_user_id: "usr_1", owner_login: "msp", team_shared: true }), {
    label: "@msp · teams",
    about: "Runs @msp's jobs, and runs their teams' jobs as @msp when their own runners are busy.",
  });
  assert.equal(runnerOwnerLabel({ owner_user_id: "usr_1", owner_login: "msp" }).label, "@msp");
  // Someone who signs in with Microsoft has a name and no GitHub login.
  assert.equal(runnerOwnerLabel({ owner_user_id: "usr_1", owner_name: "Shehani Perera", team_shared: true }).label, "Shehani Perera · teams");
  assert.deepEqual(ownerWaits({ blocked: [{ owner_name: "Randeer Silva", waiting: 1 }] }), ["1 run is waiting for Randeer Silva's own runner, which is offline or busy"]);
  // A wait for a person's runner is never read as a wait for harnesses.
  assert.deepEqual(harnessWaits({ blocked: [{ owner_name: "Randeer Silva", waiting: 1 }] }), []);

  const minutesAgo = minutes => new Date(Date.now() - minutes * 60000).toISOString();
  const ticket = { id: "t_1", title: "Add correlation IDs", repo: "owner/repo", agent: "default", state: "working", created_at: minutesAgo(9), updated_at: minutesAgo(1) };
  const run = { id: "run_1", ticket_id: "t_1", status: "running", runner: "shehaniperera-runner", acting_user_id: "usr_msp", started_at: minutesAgo(5) };
  const page = renderToStaticMarkup(React.createElement(JobView, { detail: { ticket, runs: [run], acting: { usr_msp: "Shehani Perera" } } }));
  assert.ok(page.includes("running on shehaniperera-runner as Shehani Perera"), page);

  const queued = renderToStaticMarkup(React.createElement(JobView, {
    detail: { ticket: { ...ticket, state: "queued" }, runs: [{ id: "run_2", ticket_id: "t_1", status: "queued" }], waiting_for_runner: { owner: "Randeer Silva", no_accounts: [] } },
  }));
  assert.ok(queued.includes("This job waits for Randeer Silva&#x27;s own runner, which is offline or busy."), queued);
});
