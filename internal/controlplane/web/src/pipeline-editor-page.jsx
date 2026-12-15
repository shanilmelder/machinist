import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ArrowLeft, BookOpen, Check, LoaderCircle, Plus, Settings2, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { api, SignedOutError } from "./api.js";
import { copyName, emptyForm, emptyInput, emptyTarget, formProblems, formToSpec, promptNames, sameForm, specToForm, withRule } from "./pipeline-editor.js";
import { PipelineHistory, PipelinePreview } from "./pipeline-preview.jsx";
import { HarnessFields, StepsEditor, VarsEditor } from "./pipeline-steps.jsx";
import { SettingsHead, sentence } from "./setup-page.jsx";

const listHref = "#/settings/pipelines";

// The canvas brings React Flow, so it loads only when an editor opens.
const PipelineCanvas = React.lazy(() => import("./pipeline-canvas.jsx").then(module => ({ default: module.PipelineCanvas })));

// The steps are drawn on a canvas, or listed; which, this browser keeps.
const viewKey = "machinist.pipelineView";

export function useStepsView() {
  const [view, setView] = useState(() => {
    try {
      return globalThis.localStorage?.getItem(viewKey) === "list" ? "list" : "canvas";
    } catch {
      return "canvas";
    }
  });
  const choose = next => {
    setView(next);
    try {
      globalThis.localStorage?.setItem(viewKey, next);
    } catch {
      // The choice then lasts only this visit.
    }
  };
  return [view, choose];
}

// PipelineEditor makes or changes one pipeline: its settings, inputs, steps in
// order, and the pipelines it starts once its pull request merges. Saving
// checks the whole pipeline on the server, which refuses anything a job could
// not run, so a running control plane never holds a broken pipeline.
export function PipelineEditor({ item, onSignedOut }) {
  const [loaded, setLoaded] = useState(null);
  const [loadError, setLoadError] = useState("");
  const [retrying, setRetrying] = useState(false);
  const [form, setForm] = useState(null);
  const [initial, setInitial] = useState(null);
  const [version, setVersion] = useState(0);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [showProblems, setShowProblems] = useState(false);
  const mounted = useRef(true);
  useEffect(() => () => { mounted.current = false; }, []);

  const load = useCallback(async () => {
    try {
      const [pipelines, agents, files, blocks, recipes] = await Promise.all([
        api("/api/v1/pipelines"), api("/api/v1/agents"), api("/api/v1/factory-files"), api("/api/v1/blocks"),
        item.isNew ? api("/api/v1/recipes") : Promise.resolve({ recipes: [] }),
      ]);
      if (!mounted.current) return;
      const list = pipelines.pipelines || [];
      const found = item.isNew ? null : list.find(pipeline => pipeline.name === item.name);
      setLoaded({ pipelines: list, agents: agents.agents || [], files: files.files || [], blocks: blocks.blocks || [], recipes: recipes.recipes || [], missing: !item.isNew && !found?.definition });
      if (item.isNew) {
        const fresh = emptyForm();
        setForm(fresh);
        setInitial(fresh);
      } else if (found?.definition) {
        setForm(specToForm(found.name, found.definition.spec));
        setInitial(specToForm(found.name, found.definition.spec));
        setVersion(found.definition.version);
      }
      setLoadError("");
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof SignedOutError) onSignedOut();
      else setLoadError(sentence(failure.message));
    }
  }, [item, onSignedOut]);

  useEffect(() => { load(); }, [load]);

  const dirty = Boolean(form && initial && !sameForm(form, initial));
  useEffect(() => {
    if (!dirty) return undefined;
    const warn = event => { event.preventDefault(); event.returnValue = ""; };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  const problems = form ? formProblems(form) : [];
  const set = (field, value) => setForm(current => ({ ...current, [field]: value }));
  // The canvas changes the steps and where they are drawn: a whole form, or a
  // change to make to the latest one.
  const setCanvas = next => setForm(current => {
    const changed = typeof next === "function" ? next(current) : next;
    return { ...current, steps: changed.steps, loose: changed.loose, pins: changed.pins };
  });
  const [recipe, setRecipe] = useState("");
  const [adding, setAdding] = useState("");
  const [recipeError, setRecipeError] = useState("");

  // startFrom fills the form from a recipe, after adding the agents it comes
  // with that the factory does not have, so the preview and save can find
  // them.
  async function startFrom(chosen) {
    setAdding(chosen.name);
    setRecipeError("");
    try {
      for (const name of chosen.adds) {
        await api("/api/v1/agents", { method: "POST", body: { name, ...chosen.agents[name] } });
      }
      const agents = chosen.adds.length ? (await api("/api/v1/agents")).agents || [] : loaded.agents;
      if (!mounted.current) return;
      const taken = loaded.pipelines.map(pipeline => pipeline.name);
      setLoaded(current => ({ ...current, agents, recipes: current.recipes.map(other => ({ ...other, adds: other.adds.filter(name => !chosen.adds.includes(name)) })) }));
      setForm(specToForm(taken.includes(chosen.name) ? copyName(chosen.name, taken) : chosen.name, chosen.spec));
      setRecipe(chosen.name);
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof SignedOutError) onSignedOut();
      else setRecipeError(sentence(failure.message));
    }
    if (mounted.current) setAdding("");
  }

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
    const spec = formToSpec(form);
    try {
      if (item.isNew) await api("/api/v1/pipelines", { method: "POST", body: { name, spec } });
      else await api(`/api/v1/pipelines/${encodeURIComponent(item.name)}`, { method: "PUT", body: { name, version, spec } });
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
    if (dirty && !window.confirm("Leave without saving your changes to this pipeline?")) event.preventDefault();
  }

  const [view, setView] = useStepsView();
  const title = item.isNew ? "New pipeline" : `Edit ${item.name}`;
  const others = (loaded?.pipelines || []).filter(pipeline => pipeline.name !== item.name);
  const base = form?.extends ? others.find(pipeline => pipeline.name === form.extends) : null;

  return <>
    <SettingsHead title={title} sub={item.isNew ? "Name it, say what it does, and build its steps." : "Change its steps on the canvas, or its settings."}>
      <a href={listHref} className="settings-back-link" onClick={leave}><ArrowLeft className="size-3.5" aria-hidden="true" />Pipelines</a>
    </SettingsHead>
    {loadError && <ErrorBanner message={loadError} onRetry={async () => { setRetrying(true); await load(); setRetrying(false); }} retrying={retrying} />}
    {!loaded && !loadError && <p className="ticket-meta" role="status"><LoaderCircle className="size-3.5 state-working inline-icon" aria-hidden="true" /> Loading the pipeline…</p>}
    {loaded?.missing && <p className="empty">There is no pipeline named <code>{item.name}</code>. It may have been renamed or deleted. <a href={listHref}>Back to pipelines</a></p>}
    {form && <form className="pipeline-editor" onSubmit={save} noValidate>
      {saveError && <p className="form-error editor-error" role="alert">{saveError}</p>}
      {showProblems && problems.length > 0 && <div className="page-warning editor-problems" role="alert">
        <p><strong>Fix these to save:</strong></p>
        <ul>{problems.map(problem => <li key={problem}>{problem}</li>)}</ul>
      </div>}

      {item.isNew && loaded.recipes.length > 0 && <RecipePicker recipes={loaded.recipes} chosen={recipe} adding={adding} error={recipeError} onChoose={startFrom} onBlank={() => { setForm(emptyForm()); setRecipe(""); }} disabled={saving || Boolean(adding)} />}

      <section className="panel editor-section" aria-labelledby="editor-basics">
        <h2 id="editor-basics" className="chart-title">Pipeline</h2>
        <div className="editor-grid">
          <div>
            <label className="field-label" htmlFor="pipeline-name">Name <span className="field-required" aria-hidden="true">*</span></label>
            <input id="pipeline-name" className="field-control mono" value={form.name} onChange={event => set("name", event.target.value)} disabled={saving} autoComplete="off" spellCheck={false} placeholder="ship-feature" />
            {!item.isNew && form.name.trim() !== item.name && <p className="field-hint">Renaming also updates the default pipeline, automations, and other pipelines that start or extend it.</p>}
          </div>
          <div>
            <label className="field-label" htmlFor="pipeline-extends">Extends <span className="field-optional">optional</span></label>
            <Select id="pipeline-extends" value={form.extends} onChange={value => set("extends", value)} disabled={saving}>
              <option value="">Nothing: list every step</option>
              {others.map(pipeline => <option key={pipeline.name} value={pipeline.name}>{pipeline.name}</option>)}
            </Select>
            {base && <p className="field-hint">Starts from {base.name}'s {base.steps.length} steps: {base.steps.map(step => step.name).join(" → ")}.</p>}
          </div>
          <div className="editor-span">
            <label className="field-label" htmlFor="pipeline-description">Description {!form.extends && <span className="field-required" aria-hidden="true">*</span>}</label>
            <textarea id="pipeline-description" className="field-control" rows={2} value={form.description} onChange={event => set("description", event.target.value)} disabled={saving} placeholder="One sentence on what a job on this pipeline does." />
          </div>
        </div>
      </section>

      {view === "canvas"
        ? <React.Suspense fallback={<CanvasLoading />}><PipelineCanvas form={form} onChange={setCanvas} name={item.isNew ? "" : item.name} agents={loaded.agents} files={loaded.files} pipelines={others} blocks={loaded.blocks} problems={problems} onSignedOut={onSignedOut} onList={() => setView("list")} disabled={saving} /></React.Suspense>
        : <>
          <StepsEditor form={form} onChange={steps => set("steps", steps)} agents={loaded.agents} files={loaded.files} pipelines={others} blocks={loaded.blocks} base={base} onCanvas={() => setView("canvas")} disabled={saving} />
          <PipelinePreview form={form} name={item.isNew ? "" : item.name} problems={problems} onSignedOut={onSignedOut} />
        </>}

      <details className="panel editor-section editor-settings">
        <summary>
          <Settings2 className="size-4" aria-hidden="true" />
          <span className="chart-title">Settings</span>
          <span className="ticket-meta">{settingsSummary(form)}</span>
        </summary>
        <div className="editor-grid">
          <div>
            <label className="field-label" htmlFor="pipeline-timeout">Timeout <span className="field-optional">optional</span></label>
            <input id="pipeline-timeout" className="field-control mono" value={form.timeout} onChange={event => set("timeout", event.target.value)} disabled={saving} placeholder="60m" spellCheck={false} />
            <p className="field-hint">How long a whole job may run, such as 45m or 1h30m.</p>
          </div>
          <div>
            <label className="field-label" htmlFor="pipeline-budget-cost">Budget <span className="field-optional">optional</span></label>
            <div className="editor-inline">
              <span className="ticket-meta" aria-hidden="true">$</span>
              <input id="pipeline-budget-cost" className="field-control mono editor-number" inputMode="decimal" aria-label="Budget in dollars" value={form.budgetCost} onChange={event => set("budgetCost", event.target.value)} disabled={saving} placeholder="5.00" spellCheck={false} />
              <input id="pipeline-budget-tokens" className="field-control mono" inputMode="numeric" aria-label="Budget in tokens" value={form.budgetTokens} onChange={event => set("budgetTokens", event.target.value)} disabled={saving} placeholder="tokens" spellCheck={false} />
            </div>
            <p className="field-hint">What one run may spend on agents. A run that reaches it stops before its next step.{form.extends ? ` Empty keeps ${form.extends}'s.` : ""}</p>
          </div>
          <HarnessFields idPrefix="pipeline" harness={form.harness} model={form.model} inheritLabel="Each agent's own" onHarness={value => setForm(current => ({ ...current, harness: value, model: value !== current.harness ? "" : current.model }))} onModel={value => set("model", value)} disabled={saving} />
          <div className="editor-span">
            <label className="field-label" htmlFor="pipeline-runs-on">Runner labels <span className="field-optional">optional</span></label>
            <input id="pipeline-runs-on" className="field-control mono" value={form.runsOn} onChange={event => set("runsOn", event.target.value)} disabled={saving || (Boolean(form.extends) && !form.setRunsOn)} placeholder="gpu, linux" spellCheck={false} />
            {form.extends
              ? <label className="editor-check"><input type="checkbox" checked={form.setRunsOn} onChange={event => set("setRunsOn", event.target.checked)} disabled={saving} />Replace the runner labels of {form.extends}</label>
              : <p className="field-hint">Jobs run only on runners with all of these labels. Leave empty for any runner.</p>}
          </div>
          <div className="editor-span">
            <label className="field-label" htmlFor="pipeline-keep">Keep on resume <span className="field-optional">optional</span></label>
            <input id="pipeline-keep" className="field-control mono" value={form.keep} onChange={event => set("keep", event.target.value)} disabled={saving || (Boolean(form.extends) && !form.setKeep)} placeholder="orch, briefs" spellCheck={false} />
            {form.extends
              ? <label className="editor-check"><input type="checkbox" checked={form.setKeep} onChange={event => set("setKeep", event.target.checked)} disabled={saving} />Replace the kept paths of {form.extends}{form.setKeep && !form.keep.trim() ? " with none" : ""}</label>
              : <p className="field-hint">Folders or files in <code>$MACHINIST_DIR</code> that a job retried from a step, or resumed after a gate, gets back as the earlier steps left them.</p>}
          </div>
          <div className="editor-span">
            <label className="field-label" htmlFor="pipeline-image">Image <span className="field-optional">optional</span></label>
            <input id="pipeline-image" className="field-control mono" value={form.image} onChange={event => set("image", event.target.value)} disabled={saving || (Boolean(form.extends) && !form.setImage)} placeholder="The project's" spellCheck={false} />
            {form.extends
              ? <label className="editor-check"><input type="checkbox" checked={form.setImage} onChange={event => set("setImage", event.target.checked)} disabled={saving} />Replace the image of {form.extends}{form.setImage && !form.image.trim() ? " with the project's" : ""}</label>
              : <p className="field-hint">The container image this pipeline's jobs run in, in place of their project's. Build it <code>FROM</code> the Machinist runner image; a Docker runner must list it in <code>docker.allowed_images</code>.</p>}
          </div>
          <RulesField form={form} prompts={promptNames(loaded.files)} onChange={patch => setForm(current => ({ ...current, ...patch }))} disabled={saving} />
        </div>

      <InputsEditor inputs={form.inputs} onChange={inputs => set("inputs", inputs)} disabled={saving} />

      <section className="editor-subsection" aria-labelledby="editor-on-merge">
        <div className="editor-section-head">
          <div>
            <h2 id="editor-on-merge" className="chart-title">On merge</h2>
            <p className="ticket-meta">Pipelines to start once a job's pull request merges.</p>
          </div>
          <Button type="button" variant="outline" size="sm" onClick={() => setForm(current => ({ ...current, onMerge: [...current.onMerge, emptyTarget()], setOnMerge: true }))} disabled={saving || !others.length}><Plus className="size-3.5" aria-hidden="true" />Add pipeline</Button>
        </div>
        {form.extends && <label className="editor-check"><input type="checkbox" checked={form.setOnMerge} onChange={event => set("setOnMerge", event.target.checked)} disabled={saving} />Replace the on-merge pipelines of {form.extends}{form.setOnMerge && !form.onMerge.length ? " with none" : ""}</label>}
        {form.onMerge.length > 0 && <ul className="editor-rows">{form.onMerge.map((target, index) => <li key={target.key} className="editor-row editor-target">
          <div className="editor-target-head">
            <Select aria-label={`On-merge pipeline ${index + 1}`} value={target.pipeline} onChange={value => set("onMerge", form.onMerge.map(row => row.key === target.key ? { ...row, pipeline: value } : row))} disabled={saving}>
              <option value="">Pick a pipeline</option>
              {others.map(pipeline => <option key={pipeline.name} value={pipeline.name}>{pipeline.name}</option>)}
            </Select>
            <Button type="button" variant="ghost" size="icon" aria-label={`Remove on-merge pipeline ${index + 1}`} onClick={() => set("onMerge", form.onMerge.filter(row => row.key !== target.key))} disabled={saving}><Trash2 className="size-3.5" aria-hidden="true" /></Button>
          </div>
          <VarsEditor label={`Inputs for ${target.pipeline || "the pipeline"}`} vars={target.vars} onChange={vars => set("onMerge", form.onMerge.map(row => row.key === target.key ? { ...row, vars } : row))} disabled={saving} />
        </li>)}</ul>}
      </section>
      </details>

      {!item.isNew && <PipelineHistory name={item.name} version={version} onRestore={spec => setForm(current => specToForm(current.name, spec))} disabled={saving} onSignedOut={onSignedOut} />}

      <footer className="editor-foot">
        <span className="ticket-meta" role="status">{dirty ? "Unsaved changes" : item.isNew ? "" : "No changes"}</span>
        <div className="modal-foot-actions">
          <Button asChild variant="ghost"><a href={listHref} onClick={leave}>Cancel</a></Button>
          <Button type="submit" disabled={saving || (!dirty && !item.isNew)}>{saving && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}{saving ? "Saving…" : item.isNew ? "Create pipeline" : "Save pipeline"}</Button>
        </div>
      </footer>
    </form>}
  </>;
}

// RecipePicker offers the pipelines Machinist comes with, to start a new one
// from. Each says what it adds to the factory and what it needs that is not
// there.
function RecipePicker({ recipes, chosen, adding, error, onChoose, onBlank, disabled }) {
  return <section className="panel editor-section" aria-labelledby="editor-recipes">
    <div className="editor-section-head">
      <div>
        <h2 id="editor-recipes" className="chart-title">Start from a recipe</h2>
        <p className="ticket-meta">A recipe fills in the editor. Change anything before you create the pipeline.</p>
      </div>
      <Button type="button" variant={chosen ? "outline" : "secondary"} size="sm" onClick={onBlank} disabled={disabled} aria-pressed={!chosen}>Blank</Button>
    </div>
    {error && <p className="form-error" role="alert">{error}</p>}
    <ul className="recipe-cards">{recipes.map(recipe => <li key={recipe.name}>
      <button type="button" className="recipe-card" aria-pressed={chosen === recipe.name} onClick={() => onChoose(recipe)} disabled={disabled}>
        <span className="recipe-card-head">
          <BookOpen className="size-3.5 recipe-card-icon" aria-hidden="true" />
          <span className="recipe-card-name">{recipe.name}</span>
          {adding === recipe.name && <LoaderCircle className="size-3.5 state-working" aria-label="Adding its agents" />}
          {chosen === recipe.name && <Check className="size-3.5 recipe-card-check" aria-hidden="true" />}
        </span>
        <span className="recipe-card-description">{recipe.description}</span>
        {(recipe.adds.length > 0 || recipe.needs.length > 0) && <span className="recipe-card-notes">
          {recipe.adds.length > 0 && <span>Adds the {recipe.adds.join(" and ")} {recipe.adds.length === 1 ? "agent" : "agents"}.</span>}
          {recipe.needs.length > 0 && <span className="recipe-card-needs">Needs {recipe.needs.join(" and ")}.</span>}
        </span>}
      </button>
    </li>)}</ul>
  </section>;
}

export function CanvasLoading() {
  return <p className="ticket-meta canvas-loading" role="status"><LoaderCircle className="size-3.5 state-working inline-icon" aria-hidden="true" /> Loading the canvas…</p>;
}

// settingsSummary says in a line what the pipeline's settings set, for the
// closed Settings panel.
function settingsSummary(form) {
  const set = [
    form.timeout.trim() && `timeout ${form.timeout.trim()}`,
    form.budgetCost.trim() && `budget $${form.budgetCost.trim()}`,
    form.budgetTokens.trim() && `${form.budgetTokens.trim()} tokens`,
    form.harness && `harness ${form.harness}`,
    form.model.trim() && `model ${form.model.trim()}`,
    form.runsOn.trim() && `runners ${form.runsOn.trim()}`,
    form.keep.trim() && `keeps ${form.keep.trim()}`,
    form.image.trim() && `image ${form.image.trim()}`,
    form.rules.length ? `rules ${form.rules.join(", ")}` : (form.extends && form.setRules && "no rules"),
    form.inputs.length && `${form.inputs.length} ${form.inputs.length === 1 ? "input" : "inputs"}`,
    form.onMerge.length && `${form.onMerge.length} on merge`,
  ].filter(Boolean);
  return set.length ? set.join(" · ") : "Timeout, budget, model, runners, kept paths, image, rules, inputs and what starts on merge";
}

// RulesField picks the shared prompts a pipeline's agents follow as their
// rules, in the order they read them. With none, they follow no rules; a
// pipeline that extends another keeps its base's unless it replaces them.
function RulesField({ form, prompts, onChange, disabled }) {
  const inheriting = Boolean(form.extends) && !form.setRules;
  const missing = form.rules.filter(rule => !prompts.includes(rule));
  const names = [...prompts, ...missing];
  return <fieldset className="editor-span editor-rules">
    <legend className="field-label">Rules <span className="field-optional">optional</span></legend>
    {names.length > 0
      ? <ul className="editor-rule-list">{names.map(name => {
        const order = form.rules.indexOf(name);
        return <li key={name}>
          <label className="editor-check">
            <input type="checkbox" checked={order >= 0} onChange={event => onChange({ rules: withRule(form.rules, name, event.target.checked) })} disabled={disabled || inheriting} />
            <span className="mono">prompts/{name}.md</span>
            {missing.includes(name) && <span className="ticket-meta">not found</span>}
            {order >= 0 && form.rules.length > 1 && <span className="ticket-meta">{ordinal(order + 1)}</span>}
          </label>
        </li>;
      })}</ul>
      : <p className="field-hint">There are no prompts yet. Add one under Prompts in Pipelines and agents.</p>}
    {form.extends && <label className="editor-check"><input type="checkbox" checked={form.setRules} onChange={event => onChange({ setRules: event.target.checked })} disabled={disabled} />Replace the rules of {form.extends}{form.setRules && !form.rules.length ? " with none" : ""}</label>}
    {missing.length > 0 && <p className="field-hint">A prompt that is not found must be added, or unticked, before the pipeline saves.</p>}
    {!form.extends && <p className="field-hint">{form.rules.length
      ? "Every agent in this pipeline reads these, in this order, before its own prompt."
      : "Tick the prompts every agent in this pipeline reads before its own. With none ticked, its agents follow no rules."}</p>}
  </fieldset>;
}
function ordinal(n) {
  return ["1st", "2nd", "3rd"][n - 1] || `${n}th`;
}

function InputsEditor({ inputs, onChange, disabled }) {
  const update = (key, patch) => onChange(inputs.map(input => input.key === key ? { ...input, ...patch } : input));
  return <section className="editor-subsection" aria-labelledby="editor-inputs">
    <div className="editor-section-head">
      <div>
        <h2 id="editor-inputs" className="chart-title">Inputs</h2>
        <p className="ticket-meta">Values a job on this pipeline is started with. Steps read them as <code>$MACHINIST_INPUT_&lt;NAME&gt;</code>.</p>
      </div>
      <Button type="button" variant="outline" size="sm" onClick={() => onChange([...inputs, emptyInput()])} disabled={disabled}><Plus className="size-3.5" aria-hidden="true" />Add input</Button>
    </div>
    {inputs.length > 0 && <ul className="editor-rows">{inputs.map((input, index) => <li key={input.key} className="editor-row editor-input">
      <input aria-label={`Input ${index + 1} name`} className="field-control mono" value={input.name} onChange={event => update(input.key, { name: event.target.value })} placeholder="environment" disabled={disabled} spellCheck={false} />
      <input aria-label={`Input ${index + 1} description`} className="field-control" value={input.description} onChange={event => update(input.key, { description: event.target.value })} placeholder="What it is for" disabled={disabled} />
      <label className="editor-check"><input type="checkbox" checked={input.required} onChange={event => update(input.key, { required: event.target.checked })} disabled={disabled} />Required</label>
      <input aria-label={`Input ${index + 1} default`} className="field-control mono" value={input.required ? "" : input.default} onChange={event => update(input.key, { default: event.target.value })} placeholder={input.required ? "No default" : "Default value"} disabled={disabled || input.required} spellCheck={false} />
      <Button type="button" variant="ghost" size="icon" aria-label={`Remove input ${input.name || index + 1}`} onClick={() => onChange(inputs.filter(row => row.key !== input.key))} disabled={disabled}><Trash2 className="size-3.5" aria-hidden="true" /></Button>
    </li>)}</ul>}
  </section>;
}
