import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ArrowDown, ArrowLeft, ArrowUp, Blocks, BookOpen, Bot, Check, CirclePause, Columns3, GripVertical, Repeat, LoaderCircle, Plus, Terminal, Trash2, Wrench, X, Zap } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { api, SignedOutError } from "./api.js";
import { harnessLabel } from "./agents.js";
import { modelPlaceholder, supportedHarnesses } from "./new-job.js";
import { blockStepKinds, blockStepNames, branchKinds, canContinueOnError, canHaveTask, canHide, changeKind, maxBranches, maxLoopSteps, maxLoopTimes, minBranches, withKind, emptyForm, emptyInput, emptyStep, emptyTarget, emptyVar, fileKind, fileName, formProblems, formToSpec, moveItem, sameForm, specToForm, stepKinds, copyName } from "./pipeline-editor.js";
import { PipelineHistory, PipelinePreview } from "./pipeline-preview.jsx";
import { SettingsHead, sentence } from "./setup-page.jsx";

const listHref = "#/settings/pipelines";

const kindIcons = { agent: Bot, shell: Terminal, group: Columns3, loop: Repeat, block: Blocks, gate: CirclePause, trigger: Zap, change: Wrench };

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

  const title = item.isNew ? "New pipeline" : `Edit ${item.name}`;
  const others = (loaded?.pipelines || []).filter(pipeline => pipeline.name !== item.name);
  const base = form?.extends ? others.find(pipeline => pipeline.name === form.extends) : null;

  return <>
    <SettingsHead title={title} sub={item.isNew ? "Name it, say what it does, and list its steps in order." : "Change its settings or steps; drag a step to reorder it."}>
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
        </div>
      </section>

      <InputsEditor inputs={form.inputs} onChange={inputs => set("inputs", inputs)} disabled={saving} />

      <StepsEditor form={form} onChange={steps => set("steps", steps)} agents={loaded.agents} files={loaded.files} pipelines={others} blocks={loaded.blocks} base={base} disabled={saving} />

      <PipelinePreview form={form} name={item.isNew ? "" : item.name} problems={problems} onSignedOut={onSignedOut} />

      <section className="panel editor-section" aria-labelledby="editor-on-merge">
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

// HarnessFields picks a harness and model, or leaves both to what comes from
// further down.
function HarnessFields({ idPrefix, harness, model, inheritLabel, onHarness, onModel, disabled }) {
  return <>
    <div>
      <label className="field-label" htmlFor={`${idPrefix}-harness`}>Harness <span className="field-optional">optional</span></label>
      <Select id={`${idPrefix}-harness`} value={harness} onChange={onHarness} disabled={disabled}>
        <option value="">{inheritLabel}</option>
        {supportedHarnesses.map(name => <option key={name} value={name}>{harnessLabel(name)}</option>)}
      </Select>
    </div>
    <div>
      <label className="field-label" htmlFor={`${idPrefix}-model`}>Model <span className="field-optional">optional</span></label>
      <input id={`${idPrefix}-model`} className="field-control mono" value={model} onChange={event => onModel(event.target.value)} disabled={disabled} placeholder={harness ? modelPlaceholder(harness) : "The agent's model"} spellCheck={false} />
    </div>
  </>;
}

function InputsEditor({ inputs, onChange, disabled }) {
  const update = (key, patch) => onChange(inputs.map(input => input.key === key ? { ...input, ...patch } : input));
  return <section className="panel editor-section" aria-labelledby="editor-inputs">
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

function VarsEditor({ label, vars, onChange, disabled }) {
  const update = (key, patch) => onChange(vars.map(row => row.key === key ? { ...row, ...patch } : row));
  return <div className="editor-vars" role="group" aria-label={label}>
    {vars.map((row, index) => <div key={row.key} className="editor-var">
      <input aria-label={`${label}: name ${index + 1}`} className="field-control mono" value={row.name} onChange={event => update(row.key, { name: event.target.value })} placeholder="name" disabled={disabled} spellCheck={false} />
      <span aria-hidden="true">=</span>
      <input aria-label={`${label}: value ${index + 1}`} className="field-control mono" value={row.value} onChange={event => update(row.key, { value: event.target.value })} placeholder="value" disabled={disabled} spellCheck={false} />
      <Button type="button" variant="ghost" size="icon" aria-label={`${label}: remove ${row.name || index + 1}`} onClick={() => onChange(vars.filter(other => other.key !== row.key))} disabled={disabled}><X className="size-3.5" aria-hidden="true" /></Button>
    </div>)}
    <Button type="button" variant="ghost" size="sm" className="editor-var-add" onClick={() => onChange([...vars, emptyVar()])} disabled={disabled}><Plus className="size-3.5" aria-hidden="true" />Add input value</Button>
  </div>;
}

// StepsEditor lists the steps in the order they run. A step is moved by
// dragging its handle, or with its up and down buttons.
// StepsEditor edits a pipeline's steps, or with inBlock, a block's.
export function StepsEditor({ form, onChange, agents, files, pipelines, blocks = [], base, inBlock = false, disabled }) {
  const { steps } = form;
  const [armed, setArmed] = useState("");
  const [dragging, setDragging] = useState(-1);
  const [over, setOver] = useState(-1);
  const listRef = useRef(null);
  const extending = Boolean(form.extends);
  const ownKinds = inBlock ? blockStepKinds : stepKinds;
  const kinds = extending ? [...ownKinds, changeKind] : ownKinds;

  const update = (key, patch) => onChange(steps.map(step => step.key === key ? { ...step, ...patch } : step));
  const move = (from, to) => onChange(moveItem(steps, from, to));
  const add = kind => {
    const step = emptyStep(kind);
    onChange([...steps, step]);
    requestAnimationFrame(() => listRef.current?.querySelector(`[data-step-key="${step.key}"] input`)?.focus());
  };
  const endDrag = () => { setArmed(""); setDragging(-1); setOver(-1); };

  return <section className="panel editor-section" aria-labelledby="editor-steps">
    <div className="editor-section-head">
      <div>
        <h2 id="editor-steps" className="chart-title">Steps</h2>
        <p className="ticket-meta">{inBlock
          ? "Steps run in this order where a pipeline uses the block, each named after the step that uses it. Their conditions read only each other and the job's inputs."
          : extending
          ? `Steps run in ${form.extends}'s order. A step here with a base step's name replaces it; give a new step a place before or after a base step, or it runs last.`
          : "Steps run in this order, in one workspace. The first that fails ends the job."}</p>
      </div>
    </div>
    {steps.length > 0 && <ol className="step-editor-list" ref={listRef}>{steps.map((step, index) => {
      const KindIcon = kindIcons[step.kind] || Terminal;
      return <li
        key={step.key}
        data-step-key={step.key}
        className="step-editor"
        data-dragging={dragging === index || undefined}
        data-over={over === index && dragging !== index ? (dragging < index ? "after" : "before") : undefined}
        draggable={armed === step.key}
        onDragStart={event => { if (event.dataTransfer) { event.dataTransfer.effectAllowed = "move"; event.dataTransfer.setData("text/plain", step.key); } setDragging(index); }}
        onDragOver={event => { if (dragging < 0) return; event.preventDefault(); if (event.dataTransfer) event.dataTransfer.dropEffect = "move"; if (over !== index) setOver(index); }}
        onDrop={event => { event.preventDefault(); if (dragging >= 0) move(dragging, index); endDrag(); }}
        onDragEnd={endDrag}
      >
        <div className="step-editor-head">
          <span className="step-editor-handle" title="Drag to reorder" aria-hidden="true" onPointerDown={() => setArmed(step.key)} onPointerUp={() => setArmed("")}><GripVertical className="size-4" /></span>
          <span className="preset-step-number" aria-hidden="true">{index + 1}</span>
          <KindIcon className="size-3.5 step-editor-kind-icon" aria-hidden="true" />
          <input aria-label={`Step ${index + 1} name`} className="field-control mono step-editor-name" value={step.name} onChange={event => update(step.key, { name: event.target.value })} placeholder="step-name" disabled={disabled} spellCheck={false} />
          <div className="range step-editor-kinds" role="group" aria-label={`Step ${index + 1} kind`}>
            {kinds.map(([kind, label]) => <button key={kind} type="button" aria-pressed={step.kind === kind} onClick={() => onChange(steps.map(other => other.key === step.key ? withKind(other, kind) : other))} disabled={disabled}>{label}</button>)}
          </div>
          <div className="step-editor-actions">
            <Button type="button" variant="ghost" size="icon" aria-label={`Move step ${step.name || index + 1} up`} onClick={() => move(index, index - 1)} disabled={disabled || index === 0}><ArrowUp className="size-3.5" aria-hidden="true" /></Button>
            <Button type="button" variant="ghost" size="icon" aria-label={`Move step ${step.name || index + 1} down`} onClick={() => move(index, index + 1)} disabled={disabled || index === steps.length - 1}><ArrowDown className="size-3.5" aria-hidden="true" /></Button>
            <Button type="button" variant="ghost" size="icon" aria-label={`Remove step ${step.name || index + 1}`} onClick={() => onChange(steps.filter(other => other.key !== step.key))} disabled={disabled}><Trash2 className="size-3.5" aria-hidden="true" /></Button>
          </div>
        </div>
        <StepFields step={step} index={index} update={patch => update(step.key, patch)} agents={agents} files={files} pipelines={pipelines} blocks={blocks} base={base} extending={extending} disabled={disabled} />
      </li>;
    })}</ol>}
    <div className="step-editor-add" role="group" aria-label="Add a step">
      {kinds.map(([kind, label]) => {
        const KindIcon = kindIcons[kind];
        return <Button key={kind} type="button" variant="outline" size="sm" onClick={() => add(kind)} disabled={disabled}><KindIcon className="size-3.5" aria-hidden="true" />{kind === "change" ? "Change a base step" : kind === "group" ? "Parallel group" : kind === "loop" ? "Loop" : kind === "block" ? "Use a block" : `${label} step`}</Button>;
      })}
    </div>
  </section>;
}

// InnerStepsEditor edits a group's branches, which run side by side, or a
// loop's steps, which run in turn each time round. Each is an agent or shell
// step in the one workspace.
function InnerStepsEditor({ parent, onChange, agents, files, pipelines, disabled }) {
  const { branches } = parent;
  const loop = parent.kind === "loop";
  const listRef = useRef(null);
  const parentName = parent.name.trim() || (loop ? "the loop" : "the group");
  const noun = loop ? "step" : "branch";
  const [fewest, most] = loop ? [1, maxLoopSteps] : [minBranches, maxBranches];
  const updateInner = (key, patch) => onChange(branches.map(branch => branch.key === key ? { ...branch, ...patch } : branch));
  const add = () => {
    const branch = emptyStep("agent");
    onChange([...branches, branch]);
    requestAnimationFrame(() => listRef.current?.querySelector(`[data-branch-key="${branch.key}"] input`)?.focus());
  };
  return <div className="editor-span branch-editor">
    <div className="branch-editor-head">
      <span className="field-label">{loop ? "Each time round" : "Branches"}</span>
      <span className="ticket-meta">{loop
        ? "These steps run in turn, then the loop checks Until. Each gets MACHINIST_ITERATION, from 1. A step that fails ends the loop, unless it keeps going."
        : "Run side by side, in the same workspace. A branch that fails stops the others, unless it keeps going."}</span>
    </div>
    <ol className="branch-editor-list" data-kind={loop ? "loop" : "group"} ref={listRef}>{branches.map((branch, index) => {
      const KindIcon = kindIcons[branch.kind] || Terminal;
      const label = `${parentName} ${noun} ${index + 1}`;
      return <li key={branch.key} data-branch-key={branch.key} className="branch-editor-item">
        <div className="step-editor-head">
          {loop && <span className="preset-step-number" aria-hidden="true">{index + 1}</span>}
          <KindIcon className="size-3.5 step-editor-kind-icon" aria-hidden="true" />
          <input aria-label={`${label} name`} className="field-control mono step-editor-name" value={branch.name} onChange={event => updateInner(branch.key, { name: event.target.value })} placeholder={`${noun}-name`} disabled={disabled} spellCheck={false} />
          <div className="range step-editor-kinds" role="group" aria-label={`${label} kind`}>
            {branchKinds.map(([kind, kindLabel]) => <button key={kind} type="button" aria-pressed={branch.kind === kind} onClick={() => updateInner(branch.key, { kind })} disabled={disabled}>{kindLabel}</button>)}
          </div>
          <div className="step-editor-actions">
            {loop && <>
              <Button type="button" variant="ghost" size="icon" aria-label={`Move ${branch.name || label} up`} onClick={() => onChange(moveItem(branches, index, index - 1))} disabled={disabled || index === 0}><ArrowUp className="size-3.5" aria-hidden="true" /></Button>
              <Button type="button" variant="ghost" size="icon" aria-label={`Move ${branch.name || label} down`} onClick={() => onChange(moveItem(branches, index, index + 1))} disabled={disabled || index === branches.length - 1}><ArrowDown className="size-3.5" aria-hidden="true" /></Button>
            </>}
            <Button type="button" variant="ghost" size="icon" aria-label={`Remove ${branch.name || label}`} onClick={() => onChange(branches.filter(other => other.key !== branch.key))} disabled={disabled || branches.length <= fewest}><Trash2 className="size-3.5" aria-hidden="true" /></Button>
          </div>
        </div>
        <StepFields step={branch} index={index} update={patch => updateInner(branch.key, patch)} agents={agents} files={files} pipelines={pipelines} base={null} extending={false} parent={{ name: parentName, loop }} disabled={disabled} />
      </li>;
    })}</ol>
    <div>
      <Button type="button" variant="outline" size="sm" onClick={add} disabled={disabled || branches.length >= most}><Plus className="size-3.5" aria-hidden="true" />{loop ? "Add a step" : "Add a branch"}</Button>
    </div>
  </div>;
}

// StepFields edits one step, or, given parent, one of a group's branches or
// a loop's steps.
function StepFields({ step, index, update, agents, files, pipelines, blocks = [], base, extending, parent = null, disabled }) {
  const id = `step-${step.key}`;
  const scripts = files.filter(file => fileKind(file.path) === "script");
  const agentNames = useMemo(() => {
    const names = agents.map(agent => agent.name);
    return step.agent && !names.includes(step.agent) ? [step.agent, ...names] : names;
  }, [agents, step.agent]);
  const chosenAgent = agents.find(agent => agent.name === step.agent);
  const baseSteps = base?.steps.map(baseStep => baseStep.name) || [];
  const timeouts = <>
    <div>
      <label className="field-label" htmlFor={`${id}-timeout`}>Timeout <span className="field-optional">optional</span></label>
      <input id={`${id}-timeout`} className="field-control mono" value={step.timeout} onChange={event => update({ timeout: event.target.value })} placeholder="30m" disabled={disabled} spellCheck={false} />
    </div>
    <div>
      <label className="field-label" htmlFor={`${id}-idle`}>Idle timeout <span className="field-optional">optional</span></label>
      <input id={`${id}-idle`} className="field-control mono" value={step.idleTimeout} onChange={event => update({ idleTimeout: event.target.value })} placeholder="10m" disabled={disabled} spellCheck={false} />
    </div>
  </>;
  const harness = <HarnessFields idPrefix={id} harness={step.harness} model={step.model} inheritLabel="The pipeline's or agent's" onHarness={value => update({ harness: value, model: value !== step.harness ? "" : step.model })} onModel={value => update({ model: value })} disabled={disabled} />;
  const flow = <>
    <div className="editor-span">
      <label className="field-label" htmlFor={`${id}-if`}>Run only if <span className="field-optional">optional</span></label>
      <input id={`${id}-if`} className="field-control mono" value={step.condition} onChange={event => update({ condition: event.target.value, clearCondition: false })} placeholder="steps.plan.outputs.mode == 'full'" disabled={disabled} spellCheck={false} />
      {parent?.loop
        ? <p className="field-hint">Skips the step this time round unless this holds. It can read the steps before {parent.name}, and the loop's steps as they last ran; <code>steps.{parent.name === "the loop" ? "loop" : parent.name}.outputs.iteration</code> is the time round.</p>
        : parent
        ? <p className="field-hint">Skips the branch unless this holds. It can read the steps before {parent.name}, not the other branches, which run at the same time.</p>
        : <p className="field-hint">Skips the step{step.kind === "group" ? " and all its branches" : step.kind === "loop" ? " and all its steps" : step.kind === "block" ? "s of the block" : ""} unless this holds. Read <code>steps.&lt;step&gt;.outputs.&lt;name&gt;</code>, <code>steps.&lt;step&gt;.outcome</code> or <code>inputs.&lt;name&gt;</code>; compare with <code>==</code> and <code>!=</code>, and combine with <code>&amp;&amp;</code>, <code>||</code> and <code>!</code>. A step sets outputs by writing <code>name=value</code> lines to <code>$MACHINIST_OUTPUT</code>.</p>}
      {extending && !step.condition.trim() && <label className="editor-check"><input type="checkbox" checked={step.clearCondition} onChange={event => update({ clearCondition: event.target.checked })} disabled={disabled} />Clear the base step's condition</label>}
    </div>
    {canContinueOnError(step.kind) && (extending
      ? <div>
        <label className="field-label" htmlFor={`${id}-continue`}>Keep going if it fails</label>
        <Select id={`${id}-continue`} value={step.continueOnError} onChange={value => update({ continueOnError: value })} disabled={disabled}>
          <option value="">{step.kind === "change" || baseSteps.includes(step.name.trim()) ? "As the base step" : "No"}</option>
          <option value="yes">Yes</option>
          <option value="no">No</option>
        </Select>
      </div>
      : <label className="editor-check editor-span"><input type="checkbox" checked={step.continueOnError === "yes"} onChange={event => update({ continueOnError: event.target.checked ? "yes" : "" })} disabled={disabled} />Keep going if it fails, so a later step can read <code>steps.{step.name.trim() || "this-step"}.outcome</code></label>)}
    {canHaveTask(step.kind) && <div className="editor-span">
      <label className="field-label" htmlFor={`${id}-task`}>Task file <span className="field-optional">optional</span></label>
      <input id={`${id}-task`} className="field-control mono" value={step.task} onChange={event => update({ task: event.target.value, clearTask: false })} placeholder="briefs/implement.md" disabled={disabled} spellCheck={false} />
      <p className="field-hint">The agent works on this file in <code>$MACHINIST_DIR</code> instead of the job's prompt, so an earlier step can write it a brief. The step fails if the file is missing or empty.</p>
      {extending && !step.task.trim() && <label className="editor-check"><input type="checkbox" checked={step.clearTask} onChange={event => update({ clearTask: event.target.checked })} disabled={disabled} />Clear the base step's task file</label>}
    </div>}
    {canHide(step.kind) && (!parent || parent.loop) && <div className="editor-span">
      <label className="field-label" htmlFor={`${id}-hide`}>Hide while it runs <span className="field-optional">optional</span></label>
      <textarea id={`${id}-hide`} className="field-control mono" rows={2} value={step.hide} onChange={event => update({ hide: event.target.value, clearHide: false })} placeholder=".machinist/notes" disabled={disabled} spellCheck={false} />
      <p className="field-hint">Paths in the repository, one per line, taken out of the working tree while the {step.kind === "group" ? "branches run" : "step runs"} and put back after. They must be committed. It keeps files out of an agent's sight; it is not a sandbox.</p>
      {extending && !step.hide.trim() && <label className="editor-check"><input type="checkbox" checked={step.clearHide} onChange={event => update({ clearHide: event.target.checked })} disabled={disabled} />Clear the base step's hidden paths</label>}
    </div>}
  </>;

  const chosenBlock = blocks.find(block => block.name === step.uses);
  return <div className="step-editor-body editor-grid">
    {step.kind === "block" && <div className="editor-span">
      <label className="field-label" htmlFor={`${id}-uses`}>Block</label>
      <Select id={`${id}-uses`} value={step.uses} onChange={value => update({ uses: value })} disabled={disabled}>
        <option value="">{blocks.length ? "Pick a block" : "No blocks yet"}</option>
        {step.uses && !chosenBlock && <option value={step.uses}>{step.uses}</option>}
        {blocks.map(block => <option key={block.name} value={block.name}>{block.name}</option>)}
      </Select>
      <p className="field-hint">{chosenBlock
        ? <>{chosenBlock.spec.description} Its steps go here, named {blockStepNames(step.name.trim(), chosenBlock).map((name, at) => <React.Fragment key={name}>{at > 0 && ", "}<code>{name}</code></React.Fragment>)}; later steps read them by those names.</>
        : <>A block is steps kept apart to use in many pipelines. Make one under <strong>Blocks</strong> in Pipelines and agents.</>}</p>
    </div>}
    {step.kind === "agent" && <>
      <div className="editor-span">
        <label className="field-label" htmlFor={`${id}-agent`}>Agent</label>
        <Select id={`${id}-agent`} value={step.agent} onChange={value => update({ agent: value })} disabled={disabled}>
          <option value="">Pick an agent</option>
          {agentNames.map(name => <option key={name} value={name}>{name}</option>)}
        </Select>
        {chosenAgent && <p className="field-hint">{harnessLabel(chosenAgent.harness)}{chosenAgent.model ? ` · ${chosenAgent.model}` : ", its default model"}. {chosenAgent.prompt.split("\n")[0].slice(0, 120)}</p>}
      </div>
      {harness}
      {timeouts}
    </>}
    {step.kind === "shell" && <>
      <div className="editor-span">
        <label className="field-label" htmlFor={`${id}-run`}>Command</label>
        <textarea id={`${id}-run`} className="field-control mono editor-code" rows={Math.min(8, Math.max(2, step.run.split("\n").length + 1))} value={step.run} onChange={event => update({ run: event.target.value })} placeholder="make test" disabled={disabled} spellCheck={false} />
        {scripts.length > 0 && <p className="field-hint">Scripts are on the PATH: {scripts.map((file, at) => <React.Fragment key={file.path}>{at > 0 && ", "}<button type="button" className="link-button mono" onClick={() => update({ run: step.run ? `${step.run}\n${fileName(file.path)}` : fileName(file.path) })} disabled={disabled}>{fileName(file.path)}</button></React.Fragment>)}. Run an agent with <code>machinist agent &lt;name&gt;</code>.</p>}
      </div>
      {harness}
      {timeouts}
    </>}
    {step.kind === "loop" && <>
      <div>
        <label className="field-label" htmlFor={`${id}-max`}>At most</label>
        <div className="editor-inline">
          <input id={`${id}-max`} className="field-control mono editor-number" inputMode="numeric" value={step.loopMax} onChange={event => update({ loopMax: event.target.value })} placeholder="3" disabled={disabled} spellCheck={false} />
          <span className="ticket-meta">times, 1 to {maxLoopTimes}</span>
        </div>
      </div>
      <div className="editor-span">
        <label className="field-label" htmlFor={`${id}-until`}>Until</label>
        <input id={`${id}-until`} className="field-control mono" value={step.loopUntil} onChange={event => update({ loopUntil: event.target.value })} placeholder="steps.review.outputs.verdict == 'accepted'" disabled={disabled} spellCheck={false} />
        <p className="field-hint">Read after each time round. The loop ends once it holds; if it never does, the loop fails{step.continueOnError === "yes" ? ", and the job goes on" : ""}.</p>
      </div>
    </>}
    {(step.kind === "group" || step.kind === "loop") && <InnerStepsEditor parent={step} onChange={branches => update({ branches })} agents={agents} files={files} pipelines={pipelines} disabled={disabled} />}
    {step.kind === "gate" && <>
      <div className="editor-span">
        <label className="field-label" htmlFor={`${id}-message`}>Message</label>
        <textarea id={`${id}-message`} className="field-control" rows={2} value={step.gateMessage} onChange={event => update({ gateMessage: event.target.value })} placeholder="Approve this plan before the build starts?" disabled={disabled} />
        <p className="field-hint">The job waits here until someone approves or denies it.</p>
      </div>
      <div>
        <label className="field-label" htmlFor={`${id}-gate-timeout`}>Wait at most <span className="field-optional">optional</span></label>
        <input id={`${id}-gate-timeout`} className="field-control mono" value={step.gateTimeout} onChange={event => update({ gateTimeout: event.target.value })} placeholder="24h" disabled={disabled} spellCheck={false} />
      </div>
      <div>
        <label className="field-label" htmlFor={`${id}-details`}>Details file <span className="field-optional">optional</span></label>
        <input id={`${id}-details`} className="field-control mono" value={step.gateDetails} onChange={event => update({ gateDetails: event.target.value })} placeholder="plan.md" disabled={disabled} spellCheck={false} />
      </div>
    </>}
    {step.kind === "trigger" && <>
      <div className="editor-span">
        <label className="field-label" htmlFor={`${id}-trigger`}>Start pipeline</label>
        <Select id={`${id}-trigger`} value={step.triggerPipeline} onChange={value => update({ triggerPipeline: value })} disabled={disabled}>
          <option value="">{extending ? "The base step's pipeline" : "Pick a pipeline"}</option>
          {pipelines.map(pipeline => <option key={pipeline.name} value={pipeline.name}>{pipeline.name}</option>)}
        </Select>
        <p className="field-hint">Starts a new job on that pipeline, on the same repository, and moves on. Inputs both pipelines declare pass along; set others here.</p>
      </div>
      <div className="editor-span">
        <VarsEditor label={`Inputs for ${step.triggerPipeline || "the pipeline"}`} vars={step.triggerVars} onChange={triggerVars => update({ triggerVars })} disabled={disabled} />
        {extending && step.triggerVars.length === 0 && <label className="editor-check"><input type="checkbox" checked={step.clearTriggerVars} onChange={event => update({ clearTriggerVars: event.target.checked })} disabled={disabled} />Clear the base step's input values</label>}
      </div>
    </>}
    {step.kind === "change" && <>
      <p className="field-hint editor-span">Changes the base step named <code>{step.name || "…"}</code>{baseSteps.length > 0 && !baseSteps.includes(step.name.trim()) ? `, which ${base.name} does not have` : ""}. Only what is set here changes.</p>
      {harness}
      {timeouts}
    </>}
    {flow}
    {extending && !parent && baseSteps.length > 0 && <div className="editor-span editor-placement">
      <label className="field-label" htmlFor={`${id}-placement`}>Place</label>
      <Select id={`${id}-placement`} value={step.placement} onChange={value => update({ placement: value, anchor: value ? step.anchor || baseSteps[0] : "" })} disabled={disabled}>
        <option value="">{baseSteps.includes(step.name.trim()) ? "Where the base step is" : "After the base steps"}</option>
        <option value="before">Before</option>
        <option value="after">After</option>
      </Select>
      {step.placement && <Select aria-label={`Step ${index + 1} placed ${step.placement}`} value={step.anchor} onChange={value => update({ anchor: value })} disabled={disabled}>
        {baseSteps.map(name => <option key={name} value={name}>{name}</option>)}
      </Select>}
    </div>}
  </div>;
}
