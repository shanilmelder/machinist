import React, { useCallback, useEffect, useRef, useState } from "react";
import { ArrowLeft, LoaderCircle } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { api, SignedOutError } from "./api.js";
import { CanvasLoading, useStepsView } from "./pipeline-editor-page.jsx";
import { StepsEditor } from "./pipeline-steps.jsx";
import { blockToForm, emptyStep, formProblems, formToBlock } from "./pipeline-editor.js";
import { SettingsHead, sentence } from "./setup-page.jsx";

const listHref = "#/settings/pipelines";

// The canvas brings React Flow, so it loads only when an editor opens.
const PipelineCanvas = React.lazy(() => import("./pipeline-canvas.jsx").then(module => ({ default: module.PipelineCanvas })));

function sameBlock(a, b) {
  return a.name.trim() === b.name.trim() && JSON.stringify(formToBlock(a)) === JSON.stringify(formToBlock(b));
}

// BlockEditor makes or changes a block: steps kept apart for pipelines to use
// with a Block step. It edits the steps as the pipeline editor does, and the
// server checks the block on its own, and every pipeline that uses it, before
// it saves.
export function BlockEditor({ item, onSignedOut }) {
  const [loaded, setLoaded] = useState(null);
  const [loadError, setLoadError] = useState("");
  const [retrying, setRetrying] = useState(false);
  const [form, setForm] = useState(null);
  const [initial, setInitial] = useState(null);
  const [version, setVersion] = useState(0);
  const [usedBy, setUsedBy] = useState([]);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [showProblems, setShowProblems] = useState(false);
  const [view, setView] = useStepsView();
  const mounted = useRef(true);
  useEffect(() => () => { mounted.current = false; }, []);

  const load = useCallback(async () => {
    try {
      const [blocks, pipelines, agents, files] = await Promise.all([api("/api/v1/blocks"), api("/api/v1/pipelines"), api("/api/v1/agents"), api("/api/v1/factory-files")]);
      if (!mounted.current) return;
      const found = item.isNew ? null : (blocks.blocks || []).find(block => block.name === item.name);
      setLoaded({ pipelines: pipelines.pipelines || [], agents: agents.agents || [], files: files.files || [], missing: !item.isNew && !found });
      if (item.isNew) {
        const fresh = blockToForm("", {});
        fresh.steps = [{ ...emptyStep("agent"), name: "agent-1" }];
        setForm(fresh);
        setInitial(fresh);
      } else if (found) {
        setForm(blockToForm(found.name, found.spec));
        setInitial(blockToForm(found.name, found.spec));
        setVersion(found.version);
        setUsedBy(found.used_by || []);
      }
      setLoadError("");
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof SignedOutError) onSignedOut();
      else setLoadError(sentence(failure.message));
    }
  }, [item, onSignedOut]);

  useEffect(() => { load(); }, [load]);

  const dirty = Boolean(form && initial && !sameBlock(form, initial));
  useEffect(() => {
    if (!dirty) return undefined;
    const warn = event => { event.preventDefault(); event.returnValue = ""; };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  const problems = form ? formProblems(form, "block") : [];
  const set = (field, value) => setForm(current => ({ ...current, [field]: value }));
  // The canvas changes the steps and where they are drawn: a whole form, or a
  // change to make to the latest one.
  const setCanvas = next => setForm(current => {
    const changed = typeof next === "function" ? next(current) : next;
    return { ...current, steps: changed.steps, loose: changed.loose, pins: changed.pins };
  });

  async function save(event) {
    event.preventDefault();
    if (saving || !form) return;
    if (problems.length) {
      setShowProblems(true);
      return;
    }
    setSaving(true);
    setSaveError("");
    const name = form.name.trim();
    const spec = formToBlock(form);
    try {
      if (item.isNew) await api("/api/v1/blocks", { method: "POST", body: { name, spec } });
      else await api(`/api/v1/blocks/${encodeURIComponent(item.name)}`, { method: "PUT", body: { name, version, spec } });
      if (!mounted.current) return;
      setInitial(form);
      window.location.hash = listHref;
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof SignedOutError) onSignedOut();
      else setSaveError(sentence(failure.message));
      setSaving(false);
    }
  }

  function leave(event) {
    if (dirty && !window.confirm("Leave without saving your changes to this block?")) event.preventDefault();
  }

  return <>
    <SettingsHead title={item.isNew ? "New block" : `Edit block ${item.name}`} sub="Steps to use in many pipelines. A pipeline uses them with a Block step, which they take the place of.">
      <a href={listHref} className="settings-back-link" onClick={leave}><ArrowLeft className="size-3.5" aria-hidden="true" />Pipelines</a>
    </SettingsHead>
    {loadError && <ErrorBanner message={loadError} onRetry={async () => { setRetrying(true); await load(); setRetrying(false); }} retrying={retrying} />}
    {!loaded && !loadError && <p className="ticket-meta" role="status"><LoaderCircle className="size-3.5 state-working inline-icon" aria-hidden="true" /> Loading the block…</p>}
    {loaded?.missing && <p className="empty">There is no block named <code>{item.name}</code>. It may have been renamed or deleted. <a href={listHref}>Back to pipelines</a></p>}
    {form && <form className="pipeline-editor" onSubmit={save} noValidate>
      {saveError && <p className="form-error editor-error" role="alert">{saveError}</p>}
      {showProblems && problems.length > 0 && <div className="page-warning editor-problems" role="alert">
        <p><strong>Fix these to save:</strong></p>
        <ul>{problems.map(problem => <li key={problem}>{problem}</li>)}</ul>
      </div>}

      <section className="panel editor-section" aria-labelledby="editor-block">
        <h2 id="editor-block" className="chart-title">Block</h2>
        <div className="editor-grid">
          <div>
            <label className="field-label" htmlFor="block-name">Name <span className="field-required" aria-hidden="true">*</span></label>
            <input id="block-name" className="field-control mono" value={form.name} onChange={event => set("name", event.target.value)} disabled={saving} autoComplete="off" spellCheck={false} placeholder="review" />
            {!item.isNew && form.name.trim() !== item.name && <p className="field-hint">Renaming also changes the pipelines that use it.</p>}
          </div>
          <div className="editor-span">
            <label className="field-label" htmlFor="block-description">Description <span className="field-required" aria-hidden="true">*</span></label>
            <input id="block-description" className="field-control" value={form.description} onChange={event => set("description", event.target.value)} disabled={saving} placeholder="Review the change side by side, then fix until the reviewer accepts." />
          </div>
        </div>
        {!item.isNew && <p className="ticket-meta">{usedBy.length ? <>Used by {usedBy.join(", ")}. A change applies to each of them; one it would break is refused.</> : "No pipeline uses it yet."}</p>}
      </section>

      {view === "canvas"
        ? <React.Suspense fallback={<CanvasLoading />}><PipelineCanvas form={form} onChange={setCanvas} name={item.isNew ? "" : item.name} what="block" agents={loaded.agents} files={loaded.files} pipelines={loaded.pipelines} problems={problems} onSignedOut={onSignedOut} onList={() => setView("list")} disabled={saving} /></React.Suspense>
        : <StepsEditor form={form} onChange={steps => set("steps", steps)} agents={loaded.agents} files={loaded.files} pipelines={loaded.pipelines} base={null} inBlock onCanvas={() => setView("canvas")} disabled={saving} />}

      <footer className="editor-foot">
        <span className="ticket-meta" role="status">{dirty ? "Unsaved changes" : item.isNew ? "" : "No changes"}</span>
        <div className="modal-foot-actions">
          <Button asChild variant="ghost"><a href={listHref} onClick={leave}>Cancel</a></Button>
          <Button type="submit" disabled={saving || (!dirty && !item.isNew)}>{saving && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}{saving ? "Saving…" : item.isNew ? "Create block" : "Save block"}</Button>
        </div>
      </footer>
    </form>}
  </>;
}
