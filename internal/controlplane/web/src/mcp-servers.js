// MCP servers live in the factory as mcp/<name>.json, in Claude Code's own
// form for one server. A value names a secret on the runner as ${NAME}, so the
// secret itself never reaches the control plane.

export const mcpTransports = [
  ["http", "HTTP"],
  ["sse", "SSE"],
  ["stdio", "Command (stdio)"],
];

// commonTools are Claude Code's built-in tools offered as choices; an agent
// may name others.
export const commonTools = ["Read", "Grep", "Glob", "Edit", "Write", "Bash", "WebFetch", "WebSearch"];

// accessHarnesses are the harnesses that can limit an agent's tools and give
// it MCP servers.
export const accessHarnesses = ["claude"];

const toolPattern = /^[A-Za-z][A-Za-z0-9_]*$/;
const variablePattern = /\$\{([^}]*)\}/g;
const variableName = /^[A-Za-z_][A-Za-z0-9_]*$/;

export function isMcpPath(path) {
  return /^mcp\//.test(String(path));
}

export function mcpPath(name) {
  return `mcp/${String(name || "").trim()}.json`;
}

export function mcpName(path) {
  return String(path).replace(/^mcp\//, "").replace(/\.json$/, "");
}

export function emptyServerForm() {
  return { name: "", type: "http", url: "", headers: [], command: "", args: "", env: [] };
}

function pairs(values) {
  return Object.entries(values || {}).map(([key, value]) => ({ key, value: String(value) }));
}

// serverForm reads a server file into the dialog's fields.
export function serverForm(path, body) {
  let server = {};
  try {
    server = JSON.parse(body || "{}") || {};
  } catch {
    server = {};
  }
  return {
    name: mcpName(path),
    type: server.type || "http",
    url: server.url || "",
    headers: pairs(server.headers),
    command: server.command || "",
    args: (server.args || []).join("\n"),
    env: pairs(server.env),
  };
}

function pairObject(rows) {
  const object = {};
  for (const row of rows) {
    const key = row.key.trim();
    if (key) object[key] = row.value;
  }
  return Object.keys(object).length ? object : undefined;
}

// formServer is the server the fields describe, with only the keys its
// transport uses.
export function formServer(form) {
  if (form.type === "stdio") {
    const args = form.args.split("\n").map(arg => arg.trim()).filter(Boolean);
    return { type: "stdio", command: form.command.trim(), ...(args.length ? { args } : {}), ...(pairObject(form.env) ? { env: pairObject(form.env) } : {}) };
  }
  return { type: form.type, url: form.url.trim(), ...(pairObject(form.headers) ? { headers: pairObject(form.headers) } : {}) };
}

export function serverBody(form) {
  return `${JSON.stringify(formServer(form), null, 2)}\n`;
}

function serverValues(server) {
  return [server.command, server.url, ...(server.args || []), ...Object.values(server.env || {}), ...Object.values(server.headers || {})].filter(Boolean).map(String);
}

// serverVariables lists the runner environment variables a server names,
// sorted and once each.
export function serverVariables(server) {
  const names = new Set();
  for (const value of serverValues(server || {})) {
    for (const match of value.matchAll(variablePattern)) names.add(match[1]);
  }
  return [...names].sort();
}

export function bodyVariables(body) {
  try {
    return serverVariables(JSON.parse(body));
  } catch {
    return [];
  }
}

// looksLikeSecret is a value typed in plain where a ${NAME} belongs: long,
// with no spaces and no variable, or a bearer token.
export function looksLikeSecret(value) {
  const text = String(value || "").trim();
  if (!text || text.includes("${")) return false;
  const token = text.replace(/^(Bearer|Basic|token)\s+/i, "");
  return token.length >= 20 && !/\s/.test(token) && /[0-9]/.test(token) && /[A-Za-z]/.test(token);
}

export function serverProblems(form) {
  if (!/^[A-Za-z0-9][A-Za-z0-9_-]*$/.test(form.name.trim())) return "A server's name is letters, digits, dashes and underscores, starting with a letter or digit.";
  if (form.type === "stdio") {
    if (!form.command.trim()) return "Give the command that starts the server.";
  } else {
    let url;
    try {
      url = new URL(form.url.trim());
    } catch {
      return "Give the server's URL, starting with https://.";
    }
    if (url.protocol !== "https:" && url.protocol !== "http:") return "The server's URL starts with https:// or http://.";
  }
  const rows = form.type === "stdio" ? form.env : form.headers;
  const keys = rows.map(row => row.key.trim()).filter(Boolean);
  if (new Set(keys).size !== keys.length) return `Each ${form.type === "stdio" ? "variable" : "header"} is listed once.`;
  if (rows.some(row => !row.key.trim() && row.value.trim())) return `Name each ${form.type === "stdio" ? "variable" : "header"} that has a value.`;
  for (const value of serverValues(formServer(form))) {
    for (const match of value.matchAll(variablePattern)) {
      if (!variableName.test(match[1])) return `\${${match[1]}} is not an environment variable's name.`;
    }
  }
  return "";
}

// serverSummary says how a server is reached, in one line.
export function serverSummary(body) {
  let server;
  try {
    server = JSON.parse(body);
  } catch {
    return "";
  }
  if (server.type === "stdio") return ["Command", [server.command, ...(server.args || [])].join(" ")].join(" · ");
  return [server.type === "sse" ? "SSE" : "HTTP", server.url].join(" · ");
}

// splitTools reads tool names typed with commas or spaces between them.
export function splitTools(text) {
  return String(text || "").split(/[\s,]+/).map(name => name.trim()).filter(Boolean);
}

export function toolProblem(names) {
  const bad = names.find(name => !toolPattern.test(name));
  return bad ? `"${bad}" is not a tool's name; use names such as Read or Bash.` : "";
}

// An MCP tool's name, as Claude Code can call it.
const mcpToolPattern = /^[A-Za-z0-9_-]{1,64}$/;

export function mcpToolProblem(names) {
  const bad = names.find(name => !mcpToolPattern.test(name));
  return bad ? `"${bad}" is not an MCP tool's name; it is letters, digits, dashes and underscores.` : "";
}

// discoveryBusy says a runner is listing a server's tools, or an online one
// can, so the page should look again soon.
export function discoveryBusy(discovery) {
  return discovery?.state === "running" || (discovery?.state === "pending" && discovery.runners?.length > 0);
}

// discoveryStatus says, in one line, what is known of a server's tools: tone
// is "busy", "error", "warning", "done" or "none".
export function discoveryStatus(discovery, now = Date.now()) {
  if (!discovery) return { tone: "none", text: "Its tools have not been listed." };
  const needs = discovery.needs || [];
  const runners = discovery.runners || [];
  if (discovery.state === "running") return { tone: "busy", text: `${discovery.runner || "A runner"} is listing its tools…` };
  if (discovery.state === "pending") {
    if (!runners.length) {
      return { tone: "warning", text: needs.length
        ? `Waiting for an online runner with ${listNames(needs)} in its env.`
        : "Waiting for an online runner." };
    }
    return { tone: "busy", text: "Waiting for a runner to list its tools…" };
  }
  if (discovery.error) return { tone: "error", text: `Could not list its tools: ${discovery.error}` };
  if (!discovery.tools_at) return { tone: "none", text: "Its tools have not been listed." };
  const count = discovery.tools.length;
  const found = `${count} ${count === 1 ? "tool" : "tools"}, listed by ${discovery.tools_runner} ${ago(discovery.tools_at, now)}.`;
  if (discovery.stale) return { tone: "warning", text: `${found} The server changed since; list them again.` };
  return { tone: "done", text: found };
}

function listNames(names) {
  if (names.length < 2) return names.join("");
  return `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
}

function ago(at, now) {
  const seconds = Math.max(0, Math.round((now - new Date(at).getTime()) / 1000));
  if (seconds < 60) return "just now";
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes} ${minutes === 1 ? "minute" : "minutes"} ago`;
  const hours = Math.round(minutes / 60);
  if (hours < 48) return `${hours} ${hours === 1 ? "hour" : "hours"} ago`;
  const days = Math.round(hours / 24);
  return `${days} days ago`;
}

// limitedTools is what an agent sends as mcp_tools: the tools it may use of
// each server it uses only some of.
export function limitedTools(mcp, limits) {
  const chosen = {};
  for (const server of mcp) {
    if (limits[server]) chosen[server] = limits[server];
  }
  return chosen;
}

// toolChoices are the tools to offer for a server: those a runner found, in
// its order, then any the agent names that it no longer offers.
export function toolChoices(discovery, picked = []) {
  const found = discovery?.tools || [];
  const names = new Set(found.map(tool => tool.name));
  return [
    ...found.map(tool => ({ ...tool, offered: true })),
    ...picked.filter(name => !names.has(name)).map(name => ({ name, offered: !discovery?.tools_at })),
  ];
}
