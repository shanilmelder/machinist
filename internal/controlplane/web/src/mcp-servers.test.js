import test from "node:test";
import assert from "node:assert/strict";
import { bodyVariables, emptyServerForm, formServer, isMcpPath, looksLikeSecret, mcpName, mcpPath, serverBody, serverForm, serverProblems, serverSummary, serverVariables, splitTools, toolProblem } from "./mcp-servers.js";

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
