import React, { useEffect, useRef, useState } from "react";
import { Bot, FileCode2, FileText, LoaderCircle, Plug, Plus, Trash2, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import { api, SignedOutError } from "./api.js";
import { harnessLabel } from "./agents.js";
import { modelPlaceholder, supportedHarnesses } from "./new-job.js";
import { fileKind, fileName, filePath, namePattern } from "./pipeline-editor.js";
import { accessHarnesses, bodyVariables, commonTools, discoveryStatus, emptyServerForm, limitedTools, looksLikeSecret, mcpName, mcpPath, mcpToolProblem, mcpSignIns, mcpTransports, serverBody, serverForm, serverProblems, serverVariables, formServer, splitTools, toolChoices, toolProblem } from "./mcp-servers.js";
import { sentence } from "./setup-page.jsx";

// useSave runs one save or delete, and keeps what went wrong to show.
function useSave(onSignedOut) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const mounted = useRef(true);
  useEffect(() => () => { mounted.current = false; }, []);
  async function run(work) {
    setBusy(true);
    setError("");
    try {
      await work();
      return true;
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut();
      else if (mounted.current) setError(sentence(failure.message));
      return false;
    } finally {
      if (mounted.current) setBusy(false);
    }
  }
  return { busy, error, setError, run };
}

// ConfirmDialog asks before something is deleted.
export function ConfirmDialog({ id, title, children, confirmLabel, onConfirm, onClose, onSignedOut }) {
  const { busy, error, run } = useSave(onSignedOut);
  async function confirm() {
    if (await run(onConfirm)) onClose();
  }
  return <Dialog id={id} title={title} busy={busy} onClose={onClose}>
    <div className="modal-body">
      {children}
      {error && <p className="form-error" role="alert">{error}</p>}
      <footer className="modal-foot">
        <div className="modal-foot-actions">
          <Button type="button" variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button>
          <Button type="button" variant="destructive" onClick={confirm} disabled={busy}>{busy ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Trash2 className="size-3.5" aria-hidden="true" />}{confirmLabel}</Button>
        </div>
      </footer>
    </div>
  </Dialog>;
}

// AgentDialog makes or changes an agent: the harness that runs it, the model,
// and its prompt. Renaming it renames the steps that run it.
export function AgentDialog({ agent, servers = [], onClose, onSaved, onSignedOut }) {
  const isNew = !agent;
  const [name, setName] = useState(agent?.name || "");
  const [harness, setHarness] = useState(agent?.harness || "claude");
  const [model, setModel] = useState(agent?.model || "");
  const [command, setCommand] = useState(agent?.command || "");
  const [prompt, setPrompt] = useState(agent?.prompt || "");
  const [showAdvanced, setShowAdvanced] = useState(Boolean(agent?.command));
  const [limitTools, setLimitTools] = useState(Boolean(agent?.tools?.length));
  const [tools, setTools] = useState(agent?.tools || []);
  const [mcp, setMcp] = useState(agent?.mcp || []);
  const [mcpTools, setMcpTools] = useState(agent?.mcp_tools || {});
  const canLimit = accessHarnesses.includes(harness);
  const { busy, error, setError, run } = useSave(onSignedOut);
  const uses = agent?.uses || [];
  const mentions = agent?.mentions || [];

  async function save(event) {
    event.preventDefault();
    const trimmed = name.trim();
    if (!namePattern.test(trimmed)) return setError("An agent's name is letters, digits, dashes and underscores, starting with a letter or digit.");
    if (!prompt.trim()) return setError("Write the agent's prompt.");
    const chosenTools = limitTools ? tools : [];
    if (limitTools && !tools.length) return setError("Pick the tools the agent may use, or let it use all of them.");
    if (!canLimit && (chosenTools.length || mcp.length)) return setError(`${harnessLabel(harness)} cannot limit an agent's tools or give it MCP servers. Use Claude Code, or clear the tools and MCP servers.`);
    const limits = limitedTools(mcp, mcpTools);
    const empty = Object.keys(limits).find(server => !limits[server].length);
    if (empty) return setError(`Pick the tools the agent may use of ${empty}, or let it use all of them.`);
    const body = { name: trimmed, harness, model: model.trim(), command: command.trim(), tools: chosenTools, mcp, mcp_tools: limits, prompt };
    const saved = await run(() => isNew
      ? api("/api/v1/agents", { method: "POST", body })
      : api(`/api/v1/agents/${encodeURIComponent(agent.name)}`, { method: "PUT", body: { ...body, version: agent.version || 0 } }));
    if (saved) onSaved();
  }

  return <Dialog id="agent-dialog-title" title={isNew ? "New agent" : `Edit agent ${agent.name}`} meta={<><Bot className="size-3.5" aria-hidden="true" />An agent is a prompt run by a harness, such as Claude Code or Codex.</>} busy={busy} wide onClose={onClose}>
    <form className="modal-body" onSubmit={save} noValidate>
      <div className="editor-grid">
        <div>
          <label className="field-label" htmlFor="agent-name">Name</label>
          <input id="agent-name" className="field-control mono" value={name} onChange={event => setName(event.target.value)} disabled={busy} placeholder="reviewer" autoComplete="off" spellCheck={false} autoFocus={isNew} />
          {!isNew && name.trim() !== agent.name && uses.length > 0 && <p className="field-hint">The {uses.length === 1 ? "step" : `${uses.length} steps`} that run it will use the new name.</p>}
        </div>
        <div>
          <label className="field-label" htmlFor="agent-harness">Harness</label>
          <Select id="agent-harness" value={harness} onChange={value => { if (value !== harness) setModel(""); setHarness(value); }} disabled={busy}>
            {supportedHarnesses.map(value => <option key={value} value={value}>{harnessLabel(value)}</option>)}
          </Select>
        </div>
        <div className="editor-span">
          <label className="field-label" htmlFor="agent-model">Model <span className="field-optional">optional</span></label>
          <input id="agent-model" className="field-control mono" value={model} onChange={event => setModel(event.target.value)} disabled={busy} placeholder={modelPlaceholder(harness)} spellCheck={false} />
        </div>
        <AgentAccess harness={harness} canLimit={canLimit} limitTools={limitTools} setLimitTools={setLimitTools} tools={tools} setTools={setTools} mcp={mcp} setMcp={setMcp} mcpTools={mcpTools} setMcpTools={setMcpTools} servers={servers} busy={busy} />
        <div className="editor-span">
          <label className="field-label" htmlFor="agent-prompt">Prompt</label>
          <textarea id="agent-prompt" className="field-control agent-prompt-field" rows={14} value={prompt} onChange={event => setPrompt(event.target.value)} disabled={busy} placeholder="What this agent does, and how. The job's own prompt comes after it." autoFocus={!isNew} />
        </div>
        <div className="editor-span">
          {showAdvanced
            ? <>
              <label className="field-label" htmlFor="agent-command">Program <span className="field-optional">optional</span></label>
              <input id="agent-command" className="field-control mono" value={command} onChange={event => setCommand(event.target.value)} disabled={busy} placeholder="/usr/local/bin/claude" spellCheck={false} />
              <p className="field-hint">Runs this program instead of the harness's own, with the harness's arguments.</p>
            </>
            : <button type="button" className="link-button" onClick={() => setShowAdvanced(true)}>Use a different program for the harness</button>}
        </div>
      </div>
      {!isNew && (uses.length > 0 || mentions.length > 0) && <div className="agent-dialog-uses">
        <span className="label">Used by</span>
        <ul className="inspector-uses">
          {uses.map((use, index) => <li key={`${use.pipeline}-${use.step}-${index}`}><span className="inspector-use-target"><code>{use.pipeline || use.preset}</code><span>→</span><code>{use.step}</code></span></li>)}
          {mentions.map(mention => <li key={mention}><span className="inspector-use-target"><code>{mention}</code></span><span className="ticket-meta">runs it by name</span></li>)}
        </ul>
      </div>}
      {error && <p className="form-error" role="alert">{error}</p>}
      <footer className="modal-foot">
        <span className="ticket-meta">Saved agents apply to the next run of every step that uses them.</span>
        <div className="modal-foot-actions">
          <Button type="button" variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button>
          <Button type="submit" disabled={busy}>{busy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}{isNew ? "Create agent" : "Save agent"}</Button>
        </div>
      </footer>
    </form>
  </Dialog>;
}

// toggled adds a name to a list, or takes it out.
function toggled(list, name, on) {
  return on ? (list.includes(name) ? list : [...list, name]) : list.filter(item => item !== name);
}

// AgentAccess picks the built-in tools and MCP servers an agent may use.
function AgentAccess({ harness, canLimit, limitTools, setLimitTools, tools, setTools, mcp, setMcp, mcpTools, setMcpTools, servers, busy }) {
  const [extra, setExtra] = useState("");
  const [extraError, setExtraError] = useState("");
  const choices = [...commonTools, ...tools.filter(tool => !commonTools.includes(tool))];
  const missing = mcp.filter(name => !servers.some(server => mcpName(server.path) === name));

  function addExtra() {
    const names = splitTools(extra);
    const problem = toolProblem(names);
    if (problem) return setExtraError(problem);
    setTools(names.reduce((list, name) => toggled(list, name, true), tools));
    setExtra("");
    setExtraError("");
  }

  if (!canLimit) {
    return <div className="editor-span">
      <span className="field-label">Tools and MCP servers</span>
      <p className="field-hint">{harnessLabel(harness)} agents use all of the harness's own tools and no MCP servers. Use Claude Code to choose them.</p>
      {(tools.length > 0 || mcp.length > 0) && <p className="page-warning">This agent lists {[tools.length && "tools", mcp.length && "MCP servers"].filter(Boolean).join(" and ")}, which {harnessLabel(harness)} cannot give it. <button type="button" className="link-button" onClick={() => { setTools([]); setMcp([]); setLimitTools(false); }} disabled={busy}>Clear them</button></p>}
    </div>;
  }

  return <>
    <fieldset className="editor-span access-field" disabled={busy}>
      <legend className="field-label">Built-in tools</legend>
      <div className="access-choice">
        <label className="editor-check"><input type="radio" name="agent-tools" checked={!limitTools} onChange={() => setLimitTools(false)} />All of {harnessLabel(harness)}'s tools</label>
        <label className="editor-check"><input type="radio" name="agent-tools" checked={limitTools} onChange={() => setLimitTools(true)} />Only these</label>
      </div>
      {limitTools && <>
        <div className="choice-chips" role="group" aria-label="Tools the agent may use">
          {choices.map(tool => <label key={tool} className={`choice-chip${tools.includes(tool) ? " choice-chip-on" : ""}`}>
            <input type="checkbox" checked={tools.includes(tool)} onChange={event => setTools(toggled(tools, tool, event.target.checked))} />
            <span className="mono">{tool}</span>
          </label>)}
        </div>
        <div className="access-extra">
          <input className="field-control mono" value={extra} onChange={event => { setExtra(event.target.value); setExtraError(""); }} onKeyDown={event => { if (event.key === "Enter") { event.preventDefault(); addExtra(); } }} placeholder="Another tool, such as NotebookEdit" aria-label="Another tool" spellCheck={false} />
          <Button type="button" variant="outline" size="sm" onClick={addExtra} disabled={!extra.trim()}><Plus className="size-3.5" aria-hidden="true" />Add</Button>
        </div>
        {extraError && <p className="form-error" role="alert">{extraError}</p>}
        <p className="field-hint">The agent can use only the ticked tools. Without <code>Bash</code> it cannot run commands; without <code>Edit</code> and <code>Write</code> it cannot change files.</p>
      </>}
    </fieldset>
    <fieldset className="editor-span access-field" disabled={busy}>
      <legend className="field-label">MCP servers</legend>
      {servers.length
        ? <ul className="access-servers" aria-label="MCP servers the agent may use">
          {servers.map(server => {
            const name = mcpName(server.path);
            const needs = bodyVariables(server.body);
            return <li key={server.path}>
              <label className="editor-check">
                <input type="checkbox" checked={mcp.includes(name)} onChange={event => setMcp(toggled(mcp, name, event.target.checked))} />
                <code>{name}</code>
                {needs.length > 0 && <span className="ticket-meta">needs {needs.map((variable, index) => <React.Fragment key={variable}>{index > 0 && ", "}<code>{variable}</code></React.Fragment>)}</span>}
              </label>
              {mcp.includes(name) && <ServerTools
                name={name}
                discovery={server.discovery}
                picked={mcpTools[name] || null}
                setPicked={picked => setMcpTools(current => {
                  const next = { ...current };
                  if (picked) next[name] = picked;
                  else delete next[name];
                  return next;
                })}
              />}
            </li>;
          })}
        </ul>
        : <p className="field-hint">There are no MCP servers yet. Add one under MCP servers on this page.</p>}
      {missing.length > 0 && <p className="page-warning">{missing.join(", ")} {missing.length === 1 ? "is" : "are"} not a server any more; untick {missing.length === 1 ? "it" : "them"} to save.</p>}
      {mcp.length === 0 && servers.length > 0 && <p className="field-hint">The agent uses no MCP server, not even one the repository configures.</p>}
    </fieldset>
  </>;
}

// ServerTools picks which of a server's tools an agent may use: all of them,
// or only those ticked from what a runner found on it, or typed by name.
function ServerTools({ name, discovery, picked, setPicked }) {
  const [extra, setExtra] = useState("");
  const [extraError, setExtraError] = useState("");
  const choices = toolChoices(discovery, picked || []);
  const status = discoveryStatus(discovery);
  const readOnly = choices.filter(tool => tool.read_only).map(tool => tool.name);

  function addExtra() {
    const names = splitTools(extra);
    const problem = mcpToolProblem(names);
    if (problem) return setExtraError(problem);
    setPicked(names.reduce((list, tool) => toggled(list, tool, true), picked || []));
    setExtra("");
    setExtraError("");
  }

  return <div className="server-tools">
    <div className="access-choice">
      <label className="editor-check"><input type="radio" name={`server-tools-${name}`} checked={!picked} onChange={() => setPicked(null)} />All its tools</label>
      <label className="editor-check"><input type="radio" name={`server-tools-${name}`} checked={Boolean(picked)} onChange={() => setPicked(picked || [])} />Only these</label>
    </div>
    {picked && <>
      {choices.length > 0 && <>
        <div className="server-tools-actions">
          {readOnly.length > 0 && <button type="button" className="link-button" onClick={() => setPicked(readOnly)}>Only the read-only tools</button>}
          {picked.length > 0 && <button type="button" className="link-button" onClick={() => setPicked([])}>Clear</button>}
          <span className="ticket-meta server-tools-count">{picked.length} of {choices.length} ticked</span>
        </div>
        <ul className="server-tool-list" aria-label={`Tools of ${name} the agent may use`}>
          {choices.map(tool => <li key={tool.name}>
            <label className="server-tool">
              <input type="checkbox" checked={picked.includes(tool.name)} onChange={event => setPicked(toggled(picked, tool.name, event.target.checked))} />
              <span className="server-tool-text">
                <span className="server-tool-name">
                  <code>{tool.name}</code>
                  {tool.read_only && <span className="tool-badge tool-badge-read">read-only</span>}
                  {tool.destructive && <span className="tool-badge tool-badge-destructive">destructive</span>}
                  {!tool.offered && <span className="tool-badge tool-badge-gone">no longer offered</span>}
                </span>
                {(tool.title || tool.description) && <span className="ticket-meta server-tool-description">{[tool.title, tool.description].filter(Boolean).join(" — ")}</span>}
              </span>
            </label>
          </li>)}
        </ul>
      </>}
      {!discovery?.tools?.length && <p className={`field-hint discovery-${status.tone}`}>{status.text} List them under MCP servers on this page to pick from them, or type their names.</p>}
      <div className="access-extra">
        <input className="field-control mono" value={extra} onChange={event => { setExtra(event.target.value); setExtraError(""); }} onKeyDown={event => { if (event.key === "Enter") { event.preventDefault(); addExtra(); } }} placeholder="A tool's name, such as get_issue" aria-label={`Another tool of ${name}`} spellCheck={false} />
        <Button type="button" variant="outline" size="sm" onClick={addExtra} disabled={!extra.trim()}><Plus className="size-3.5" aria-hidden="true" />Add</Button>
      </div>
      {extraError && <p className="form-error" role="alert">{extraError}</p>}
    </>}
  </div>;
}

// PairRows edits a list of names and values: a server's headers, or the
// environment of a server it starts.
function PairRows({ label, rows, setRows, keyPlaceholder, valuePlaceholder, busy }) {
  const update = (index, field, value) => setRows(rows.map((row, at) => at === index ? { ...row, [field]: value } : row));
  return <div className="editor-span">
    <span className="field-label">{label} <span className="field-optional">optional</span></span>
    <div className="pair-rows">
      {rows.map((row, index) => <div key={index} className="pair-row">
        <input className="field-control mono" value={row.key} onChange={event => update(index, "key", event.target.value)} placeholder={keyPlaceholder} aria-label={`${label} name ${index + 1}`} disabled={busy} spellCheck={false} />
        <input className="field-control mono" value={row.value} onChange={event => update(index, "value", event.target.value)} placeholder={valuePlaceholder} aria-label={`${label} value ${index + 1}`} disabled={busy} spellCheck={false} autoComplete="off" />
        <Button type="button" variant="ghost" size="sm" onClick={() => setRows(rows.filter((_, at) => at !== index))} disabled={busy} aria-label={`Remove ${row.key || `row ${index + 1}`}`}><X className="size-3.5" aria-hidden="true" /></Button>
        {looksLikeSecret(row.value) && <p className="pair-warning">This looks like a secret. Put it in the runners' environment and write <code>{"${NAME}"}</code> here: everyone who can see pipelines can read this file.</p>}
      </div>)}
    </div>
    <button type="button" className="link-button" onClick={() => setRows([...rows, { key: "", value: "" }])} disabled={busy}>Add {label.endsWith("eaders") ? "a header" : "a variable"}</button>
  </div>;
}

// McpServerDialog makes or changes an MCP server that agents may be given. Its
// secrets stay on the runners, named as ${NAME}, or it signs in with OAuth
// through an account someone connects once it is saved.
export function McpServerDialog({ server, onClose, onSaved, onSignedOut }) {
  const isNew = !server;
  const [form, setForm] = useState(() => server ? serverForm(server.path, server.body) : emptyServerForm());
  const { busy, error, setError, run } = useSave(onSignedOut);
  const set = (field, value) => setForm(current => ({ ...current, [field]: value }));
  const needs = serverVariables(formServer(form));
  const usedBy = server?.used_by || [];
  const oauth = form.type !== "stdio" && form.signIn === "oauth";

  async function save(event) {
    event.preventDefault();
    const problem = serverProblems(form);
    if (problem) return setError(problem);
    const body = { path: mcpPath(form.name), body: serverBody(form) };
    const saved = await run(async () => {
      const result = await (isNew
        ? api("/api/v1/factory-files", { method: "POST", body })
        : api(`/api/v1/factory-files/${server.path.split("/").map(encodeURIComponent).join("/")}`, { method: "PUT", body: { ...body, version: server.version || 0 } }));
      // A runner lists the saved server's tools, so agents can pick from
      // them. The server is saved whether or not one can.
      await api(`/api/v1/mcp-servers/${encodeURIComponent(form.name.trim())}/discover`, { method: "POST" }).catch(error => {
        if (error instanceof SignedOutError) throw error;
      });
      return result;
    });
    if (saved) onSaved();
  }

  return <Dialog
    id="mcp-dialog-title"
    title={isNew ? "New MCP server" : `Edit MCP server ${mcpName(server.path)}`}
    meta={<><Plug className="size-3.5" aria-hidden="true" />{oauth ? "Agents you give it can use its tools, signed in with an account you connect after saving." : "Agents you give it can use its tools. Its secrets stay on your runners."}</>}
    busy={busy}
    wide
    onClose={onClose}
  >
    <form className="modal-body" onSubmit={save} noValidate>
      <div className="editor-grid">
        <div>
          <label className="field-label" htmlFor="mcp-name">Name</label>
          <input id="mcp-name" className="field-control mono" value={form.name} onChange={event => set("name", event.target.value)} disabled={busy} placeholder="linear" autoComplete="off" spellCheck={false} autoFocus={isNew} />
          {!isNew && form.name.trim() !== mcpName(server.path) && usedBy.length > 0 && <p className="field-hint">Used by {usedBy.join(", ")}; change those first.</p>}
        </div>
        <div>
          <label className="field-label" htmlFor="mcp-type">Transport</label>
          <Select id="mcp-type" value={form.type} onChange={value => set("type", value)} disabled={busy}>
            {mcpTransports.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </Select>
        </div>
        {form.type === "stdio"
          ? <>
            <div className="editor-span">
              <label className="field-label" htmlFor="mcp-command">Command</label>
              <input id="mcp-command" className="field-control mono" value={form.command} onChange={event => set("command", event.target.value)} disabled={busy} placeholder="npx" spellCheck={false} />
              <p className="field-hint">Runs on the runner, in the agent's workspace, so the runner needs the program installed.</p>
            </div>
            <div className="editor-span">
              <label className="field-label" htmlFor="mcp-args">Arguments <span className="field-optional">one per line</span></label>
              <textarea id="mcp-args" className="field-control mono" rows={3} value={form.args} onChange={event => set("args", event.target.value)} disabled={busy} placeholder={"-y\n@sentry/mcp-server"} spellCheck={false} />
            </div>
            <PairRows label="Environment" rows={form.env} setRows={rows => set("env", rows)} keyPlaceholder="SENTRY_TOKEN" valuePlaceholder="${SENTRY_TOKEN}" busy={busy} />
          </>
          : <>
            <div className="editor-span">
              <label className="field-label" htmlFor="mcp-url">URL</label>
              <input id="mcp-url" className="field-control mono" value={form.url} onChange={event => set("url", event.target.value)} disabled={busy} placeholder="https://mcp.linear.app/mcp" spellCheck={false} />
            </div>
            <div className="editor-span">
              <label className="field-label" htmlFor="mcp-sign-in">Sign-in</label>
              <Select id="mcp-sign-in" value={form.signIn} onChange={value => set("signIn", value)} disabled={busy}>
                {mcpSignIns.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
              </Select>
            </div>
            {oauth && <>
              <div>
                <label className="field-label" htmlFor="mcp-client-id">Client ID <span className="field-optional">optional</span></label>
                <input id="mcp-client-id" className="field-control mono" value={form.clientId} onChange={event => set("clientId", event.target.value)} disabled={busy} placeholder="Registered by Machinist" autoComplete="off" spellCheck={false} />
              </div>
              <div>
                <label className="field-label" htmlFor="mcp-scope">Scopes <span className="field-optional">optional</span></label>
                <input id="mcp-scope" className="field-control mono" value={form.scope} onChange={event => set("scope", event.target.value)} disabled={busy} placeholder="The server's own" autoComplete="off" spellCheck={false} />
              </div>
              <p className="field-hint editor-span">Leave the client ID empty when the server lets apps register themselves, as most do. Machinist registers itself the first time someone connects an account.</p>
              <label className="editor-check editor-span">
                <input type="checkbox" checked={form.ownOnly} onChange={event => set("ownOnly", event.target.checked)} disabled={busy} />
                Only people's own accounts, never a shared one. A job whose owner has not connected theirs fails.
              </label>
            </>}
            <PairRows label={oauth ? "Other headers" : "Headers"} rows={form.headers} setRows={rows => set("headers", rows)} keyPlaceholder={oauth ? "X-Team" : "Authorization"} valuePlaceholder={oauth ? "design" : "Bearer ${LINEAR_API_KEY}"} busy={busy} />
          </>}
      </div>
      <div className="mcp-needs">
        {oauth
          ? <p className="field-hint">{form.ownOnly
            ? "Once it is saved, each person connects their own account on My Account, and their jobs sign in with it."
            : "Once it is saved, connect the account every job shares under MCP servers. Anyone can connect their own on My Account, which their jobs then use instead."} Machinist keeps the tokens encrypted and gives each run a fresh one.{needs.length > 0 && <> Runners still need {needs.map((name, index) => <React.Fragment key={name}>{index > 0 && ", "}<code>{name}</code></React.Fragment>)} in <code>env</code>.</>}</p>
          : needs.length
          ? <p className="field-hint">Each runner that runs an agent with this server needs {needs.map((name, index) => <React.Fragment key={name}>{index > 0 && (index === needs.length - 1 ? " and " : ", ")}<code>{name}</code></React.Fragment>)} in <code>env</code> in its <code>runner.yaml</code>. Machinist fills {needs.length === 1 ? "it" : "them"} in when the agent starts.</p>
          : <p className="field-hint">Write a secret as <code>{"${NAME}"}</code>, and set <code>NAME</code> in <code>env</code> in each runner's <code>runner.yaml</code>. Machinist fills it in when the agent starts, so the secret never leaves the runner.</p>}
      </div>
      {error && <p className="form-error" role="alert">{error}</p>}
      <footer className="modal-foot">
        <span className="ticket-meta">Saved servers apply to the next run of every agent that uses them.</span>
        <div className="modal-foot-actions">
          <Button type="button" variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button>
          <Button type="submit" disabled={busy}>{busy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}{isNew ? "Create server" : "Save server"}</Button>
        </div>
      </footer>
    </form>
  </Dialog>;
}

// FileDialog makes or changes a script, which steps run by name, or a shared
// prompt, which agents and scripts read.
export function FileDialog({ file, kind: newKind = "script", onClose, onSaved, onSignedOut }) {
  const isNew = !file;
  const kind = file ? fileKind(file.path) : newKind;
  const [name, setName] = useState(file ? fileName(file.path) : "");
  const [body, setBody] = useState(file?.body ?? (kind === "script" ? "#!/bin/sh\nset -eu\n\n" : ""));
  const { busy, error, setError, run } = useSave(onSignedOut);
  const path = filePath(kind, name);
  const Icon = kind === "script" ? FileCode2 : FileText;

  async function save(event) {
    event.preventDefault();
    if (!/^[A-Za-z0-9][A-Za-z0-9_.-]*$/.test(name.trim())) return setError("A file name is letters, digits, dots, dashes and underscores, starting with a letter or digit.");
    const saved = await run(() => isNew
      ? api("/api/v1/factory-files", { method: "POST", body: { path, body } })
      : api(`/api/v1/factory-files/${file.path.split("/").map(encodeURIComponent).join("/")}`, { method: "PUT", body: { path, version: file.version || 0, body } }));
    if (saved) onSaved();
  }

  return <Dialog
    id="file-dialog-title"
    title={isNew ? (kind === "script" ? "New script" : "New prompt") : `Edit ${file.path}`}
    meta={<><Icon className="size-3.5" aria-hidden="true" />{kind === "script" ? "Scripts are on the PATH of every step, so a step runs one by its name." : "Every run carries shared prompts; agents and scripts read them from prompts/. A prompt can also be an issue template, which plan-to-issues names in its template input."}</>}
    busy={busy}
    wide
    onClose={onClose}
  >
    <form className="modal-body" onSubmit={save} noValidate>
      <div>
        <label className="field-label" htmlFor="file-name">Name</label>
        <div className="file-name-field">
          <span className="file-name-prefix mono">{kind === "script" ? "scripts/" : "prompts/"}</span>
          <input id="file-name" className="field-control mono" value={name} onChange={event => setName(event.target.value)} disabled={busy} placeholder={kind === "script" ? "lint.sh" : "rules.md"} autoComplete="off" spellCheck={false} autoFocus={isNew} />
        </div>
        {kind === "prompt" && name.trim() && !name.trim().endsWith(".md") && <p className="field-hint">Saved as <code>{path}</code>.</p>}
        {!isNew && file.used_by?.length > 0 && <p className="field-hint">Used by {file.used_by.join(", ")}.</p>}
      </div>
      <div>
        <label className="field-label" htmlFor="file-body">{kind === "script" ? "Script" : "Prompt"}</label>
        <textarea id="file-body" className="field-control mono editor-code file-body-field" rows={18} value={body} onChange={event => setBody(event.target.value)} disabled={busy} spellCheck={kind === "prompt"} autoFocus={!isNew} />
      </div>
      {error && <p className="form-error" role="alert">{error}</p>}
      <footer className="modal-foot">
        <div className="modal-foot-actions">
          <Button type="button" variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button>
          <Button type="submit" disabled={busy}>{busy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}{isNew ? `Create ${kind}` : `Save ${kind}`}</Button>
        </div>
      </footer>
    </form>
  </Dialog>;
}
