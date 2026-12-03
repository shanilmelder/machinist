import React, { useEffect, useRef, useState } from "react";
import { Bot, FileCode2, FileText, LoaderCircle, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import { api, SignedOutError } from "./api.js";
import { harnessLabel } from "./agents.js";
import { modelPlaceholder, supportedHarnesses } from "./new-job.js";
import { fileKind, fileName, filePath, namePattern } from "./pipeline-editor.js";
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
export function AgentDialog({ agent, onClose, onSaved, onSignedOut }) {
  const isNew = !agent;
  const [name, setName] = useState(agent?.name || "");
  const [harness, setHarness] = useState(agent?.harness || "claude");
  const [model, setModel] = useState(agent?.model || "");
  const [command, setCommand] = useState(agent?.command || "");
  const [prompt, setPrompt] = useState(agent?.prompt || "");
  const [showAdvanced, setShowAdvanced] = useState(Boolean(agent?.command));
  const { busy, error, setError, run } = useSave(onSignedOut);
  const uses = agent?.uses || [];
  const mentions = agent?.mentions || [];

  async function save(event) {
    event.preventDefault();
    const trimmed = name.trim();
    if (!namePattern.test(trimmed)) return setError("An agent's name is letters, digits, dashes and underscores, starting with a letter or digit.");
    if (!prompt.trim()) return setError("Write the agent's prompt.");
    const body = { name: trimmed, harness, model: model.trim(), command: command.trim(), prompt };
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
    meta={<><Icon className="size-3.5" aria-hidden="true" />{kind === "script" ? "Scripts are on the PATH of every step, so a step runs one by its name." : "Every run carries shared prompts; agents and scripts read them from prompts/."}</>}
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
