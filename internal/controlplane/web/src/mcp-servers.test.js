import test from "node:test";
import assert from "node:assert/strict";
import { bodyVariables, discoveryBusy, discoveryStatus, limitedTools, mcpToolProblem, toolChoices, emptyServerForm, formServer, isMcpPath, looksLikeSecret, mcpName, mcpPath, serverBody, serverForm, serverProblems, serverSummary, serverVariables, splitTools, toolProblem } from "./mcp-servers.js";

const linear = `{"type": "http", "url": "https://mcp.linear.app/mcp", "headers": {"Authorization": "Bearer \${LINEAR_API_KEY}"}}`;

test("an MCP server is stored at mcp/<name>.json", () => {
  assert.equal(mcpPath(" linear "), "mcp/linear.json");
  assert.equal(mcpName("mcp/linear.json"), "linear");
  assert.equal(isMcpPath("mcp/linear.json"), true);
  assert.equal(isMcpPath("scripts/mcp.sh"), false);
});

test("a server file reads into the form and back without change", () => {
  const form = serverForm("mcp/linear.json", linear);
  assert.equal(form.name, "linear");
  assert.equal(form.type, "http");
  assert.deepEqual(form.headers, [{ key: "Authorization", value: "Bearer ${LINEAR_API_KEY}" }]);
  assert.deepEqual(formServer(form), JSON.parse(linear));
  assert.equal(serverBody(form), `${JSON.stringify(JSON.parse(linear), null, 2)}\n`);
});

test("a stdio server keeps only a command's keys, one argument per line", () => {
  const form = { ...emptyServerForm(), name: "sentry", type: "stdio", url: "https://left.over", headers: [{ key: "A", value: "b" }], command: " npx ", args: "-y\n\n@sentry/mcp-server\n", env: [{ key: "SENTRY_TOKEN", value: "${SENTRY_TOKEN}" }, { key: " ", value: "" }] };
  assert.deepEqual(formServer(form), { type: "stdio", command: "npx", args: ["-y", "@sentry/mcp-server"], env: { SENTRY_TOKEN: "${SENTRY_TOKEN}" } });
  assert.deepEqual(formServer({ ...form, args: "", env: [] }), { type: "stdio", command: "npx" });
});

test("the variables a server needs from its runners are listed once, sorted", () => {
  assert.deepEqual(serverVariables({ type: "stdio", command: "${TOOLS}/mcp", args: ["${TEAM}"], env: { A: "${TOKEN}", B: "${TEAM}" } }), ["TEAM", "TOKEN", "TOOLS"]);
  assert.deepEqual(bodyVariables(linear), ["LINEAR_API_KEY"]);
  assert.deepEqual(bodyVariables("not json"), []);
});

test("a server form says what is wrong before it is saved", () => {
  const valid = serverForm("mcp/linear.json", linear);
  assert.equal(serverProblems(valid), "");
  assert.match(serverProblems({ ...valid, name: "../x" }), /name is letters/);
  assert.match(serverProblems({ ...valid, url: "mcp.linear.app" }), /starting with https/);
  assert.match(serverProblems({ ...valid, url: "file:///etc/passwd" }), /starts with https/);
  assert.match(serverProblems({ ...valid, type: "stdio", command: " " }), /command/);
  assert.match(serverProblems({ ...valid, headers: [{ key: "A", value: "1" }, { key: "A", value: "2" }] }), /listed once/);
  assert.match(serverProblems({ ...valid, headers: [{ key: "", value: "x" }] }), /Name each header/);
  assert.match(serverProblems({ ...valid, headers: [{ key: "A", value: "${not-a-name}" }] }), /not an environment variable/);
});

test("a secret typed in plain is caught, and a reference is not", () => {
  assert.equal(looksLikeSecret("Bearer lin_api_8f3k2j4h5g6f7d8s9a0q"), true);
  assert.equal(looksLikeSecret("ghp_1234567890abcdefghijABCDEFGHIJ"), true);
  assert.equal(looksLikeSecret("Bearer ${LINEAR_API_KEY}"), false);
  assert.equal(looksLikeSecret("application/json"), false);
  assert.equal(looksLikeSecret("team-platform-engineering-core"), false);
});

test("a server is summed up in one line", () => {
  assert.equal(serverSummary(linear), "HTTP · https://mcp.linear.app/mcp");
  assert.equal(serverSummary(`{"type": "stdio", "command": "npx", "args": ["-y", "pkg"]}`), "Command · npx -y pkg");
  assert.equal(serverSummary("{"), "");
});

test("tool names are read from commas or spaces and checked", () => {
  assert.deepEqual(splitTools(" Read, Grep  Glob,,"), ["Read", "Grep", "Glob"]);
  assert.equal(toolProblem(["Read", "Grep"]), "");
  assert.match(toolProblem(["Bash(git *)"]), /not a tool's name/);
});

test("a server's tools say whether a runner is listing them, could not, or found them", () => {
  const now = Date.parse("2026-12-10T12:00:00Z");
  assert.deepEqual(discoveryStatus(undefined, now), { tone: "none", text: "Its tools have not been listed." });
  assert.equal(discoveryStatus({ state: "pending", needs: ["LINEAR_API_KEY", "TEAM"], runners: [], tools: [] }, now).text, "Waiting for an online runner with LINEAR_API_KEY and TEAM in its env.");
  assert.equal(discoveryStatus({ state: "pending", needs: [], runners: ["mac"], tools: [] }, now).tone, "busy");
  assert.equal(discoveryStatus({ state: "running", runner: "mac", tools: [] }, now).text, "mac is listing its tools…");
  assert.equal(discoveryStatus({ state: "idle", error: "connect: 401", tools: [] }, now).text, "Could not list its tools: connect: 401");
  const found = { state: "idle", tools: [{ name: "a" }, { name: "b" }], tools_runner: "mac", tools_at: "2026-12-10T10:00:00Z" };
  assert.deepEqual(discoveryStatus(found, now), { tone: "done", text: "2 tools, listed by mac 2 hours ago." });
  assert.equal(discoveryStatus({ ...found, stale: true }, now).tone, "warning");
  assert.ok(discoveryBusy({ state: "running" }) && discoveryBusy({ state: "pending", runners: ["mac"] }));
  // Waiting for a runner that is not there, the page need not look again.
  assert.ok(!discoveryBusy({ state: "pending", runners: [] }) && !discoveryBusy({ state: "idle" }) && !discoveryBusy(undefined));
});

test("an agent limits only the servers it uses, and keeps tools a server no longer offers", () => {
  assert.deepEqual(limitedTools(["linear", "sentry"], { linear: ["get_issue"], github: ["x"] }), { linear: ["get_issue"] });
  const discovery = { tools_at: "2026-12-10T10:00:00Z", tools: [{ name: "get_issue", read_only: true }] };
  assert.deepEqual(toolChoices(discovery, ["get_issue", "old_tool"]).map(tool => [tool.name, tool.offered]), [["get_issue", true], ["old_tool", false]]);
  // Before any listing, a typed tool is not marked as gone.
  assert.deepEqual(toolChoices(undefined, ["get_issue"]).map(tool => tool.offered), [true]);
  assert.equal(mcpToolProblem(["get-issue", "list_issues"]), "");
  assert.match(mcpToolProblem(["get issue"]), /not an MCP tool's name/);
});
