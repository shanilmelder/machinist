import React, { useMemo, useRef, useState } from "react";
import { ArrowDown, ArrowUp, Blocks, Bot, CirclePause, Columns3, Database, GripVertical, Plus, Repeat, Split, Terminal, Trash2, Workflow, Wrench, X, Zap } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { harnessLabel } from "./agents.js";
import { modelPlaceholder, supportedHarnesses } from "./new-job.js";
import { blockStepKinds, blockStepNames, branchKinds, loopStepKinds, canContinueOnError, canHaveImage, canHavePrompt, canHaveTask, canHide, changeKind, emptyService, emptyStep, emptyVar, maxServices, fileKind, fileName, maxBranches, maxLoopSteps, maxLoopTimes, minBranches, moveItem, stepKinds, withKind } from "./pipeline-editor.js";

// The editors for a pipeline's steps, shared by the pipeline and block
// editors and the canvas: a step's fields, and the list of steps.

export const kindIcons = { agent: Bot, shell: Terminal, group: Columns3, loop: Repeat, block: Blocks, gate: CirclePause, trigger: Zap, change: Wrench, if: Split };

// ConditionHint says what a step's condition can read, and how to write it.
export function ConditionHint({ kind }) {
  return <p className="field-hint">Skips the step{kind === "group" ? " and all its branches" : kind === "loop" ? " and all its steps" : kind === "block" ? "s of the block" : ""} unless this holds. Read <code>steps.&lt;step&gt;.outputs.&lt;name&gt;</code>, <code>steps.&lt;step&gt;.outcome</code> or <code>inputs.&lt;name&gt;</code>; compare with <code>==</code> and <code>!=</code>, and combine with <code>&amp;&amp;</code>, <code>||</code> and <code>!</code>. A step sets outputs by writing <code>name=value</code> lines to <code>$MACHINIST_OUTPUT</code>.</p>;
}

// HarnessFields picks a harness and model, or leaves both to what comes from
// further down.
export function HarnessFields({ idPrefix, harness, model, inheritLabel, onHarness, onModel, disabled }) {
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

export function VarsEditor({ label, vars, onChange, disabled }) {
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

// ServicesEditor edits a step's services: containers that start before the
// step, on a network only the job reaches, and stop after it.
export function ServicesEditor({ id, services, onChange, disabled }) {
  const update = (key, patch) => onChange(services.map(row => row.key === key ? { ...row, ...patch } : row));
  return <div className="editor-services">
    {services.map((service, index) => {
      const serviceId = `${id}-service-${service.key}`;
      const label = service.name.trim() || `service ${index + 1}`;
      return <fieldset key={service.key} className="editor-service" aria-label={`Service ${label}`}>
        <div className="editor-service-head">
          <Database className="size-3.5" aria-hidden="true" />
          <strong>{label}</strong>
          <Button type="button" variant="ghost" size="icon" aria-label={`Remove service ${label}`} onClick={() => onChange(services.filter(other => other.key !== service.key))} disabled={disabled}><Trash2 className="size-3.5" aria-hidden="true" /></Button>
        </div>
        <div className="editor-grid">
          <div>
            <label className="field-label" htmlFor={`${serviceId}-name`}>Host name</label>
            <input id={`${serviceId}-name`} className="field-control mono" value={service.name} onChange={event => update(service.key, { name: event.target.value })} placeholder="db" disabled={disabled} spellCheck={false} />
          </div>
          <div>
            <label className="field-label" htmlFor={`${serviceId}-image`}>Image</label>
            <input id={`${serviceId}-image`} className="field-control mono" value={service.image} onChange={event => update(service.key, { image: event.target.value })} placeholder="postgres:17" disabled={disabled} spellCheck={false} />
          </div>
          <div className="editor-span">
            <label className="field-label" htmlFor={`${serviceId}-run`}>Command <span className="field-optional">optional</span></label>
            <input id={`${serviceId}-run`} className="field-control mono" value={service.run} onChange={event => update(service.key, { run: event.target.value })} placeholder="The image's own" disabled={disabled} spellCheck={false} />
          </div>
          <div>
            <label className="field-label" htmlFor={`${serviceId}-port`}>Ready on port <span className="field-optional">optional</span></label>
            <input id={`${serviceId}-port`} className="field-control mono" inputMode="numeric" value={service.port} onChange={event => update(service.key, { port: event.target.value })} placeholder="5432" disabled={disabled} spellCheck={false} />
          </div>
          <div>
            <label className="field-label" htmlFor={`${serviceId}-ready`}>Wait up to <span className="field-optional">optional</span></label>
            <input id={`${serviceId}-ready`} className="field-control mono" value={service.readyTimeout} onChange={event => update(service.key, { readyTimeout: event.target.value })} placeholder="2m" disabled={disabled || !service.port.trim()} spellCheck={false} />
          </div>
          <div className="editor-span">
            <label className="field-label" htmlFor={`${serviceId}-env`}>Environment <span className="field-optional">optional</span></label>
            <textarea id={`${serviceId}-env`} className="field-control mono" rows={Math.min(6, Math.max(2, service.env.split("\n").length))} value={service.env} onChange={event => update(service.key, { env: event.target.value })} placeholder="POSTGRES_PASSWORD=test" disabled={disabled} spellCheck={false} />
            <p className="field-hint">One <code>NAME=value</code> a line. It is stored in the pipeline: settings for a test service, never secrets.</p>
          </div>
          <label className="editor-check editor-span"><input type="checkbox" checked={service.workspace} onChange={event => update(service.key, { workspace: event.target.checked })} disabled={disabled} />Run it in the job's workspace, read-only, so it can serve what earlier steps built</label>
        </div>
      </fieldset>;
    })}
    {services.length < maxServices && <Button type="button" variant="ghost" size="sm" className="editor-var-add" onClick={() => onChange([...services, emptyService()])} disabled={disabled}><Plus className="size-3.5" aria-hidden="true" />Add service</Button>}
  </div>;
}

// StepsEditor lists the steps in the order they run. A step is moved by
// dragging its handle, or with its up and down buttons.
// StepsEditor edits a pipeline's steps, or with inBlock, a block's.
export function StepsEditor({ form, onChange, agents, files, pipelines, blocks = [], base, inBlock = false, onCanvas = null, disabled }) {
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
      {onCanvas && <Button type="button" variant="outline" size="sm" onClick={onCanvas}><Workflow className="size-3.5" aria-hidden="true" />Canvas view</Button>}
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
        ? "These steps run in turn, then the loop checks Until. Each gets MACHINIST_ITERATION, from 1. A step that fails ends the loop, unless it keeps going. A gate waits for a person each time round."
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
            {(loop ? loopStepKinds : branchKinds).map(([kind, kindLabel]) => <button key={kind} type="button" aria-pressed={branch.kind === kind} onClick={() => updateInner(branch.key, { kind })} disabled={disabled}>{kindLabel}</button>)}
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
// a loop's steps. On the canvas it shows what a step needs first, and the
// rest under More options; a group's or loop's own steps are on the canvas.
// On the canvas, a step's condition is an If node in front of it; onIf, when
// given, opens that node or adds one, and hasIf says whether there is one.
export function StepFields({ step, index, update, agents, files, pipelines, blocks = [], base, extending, parent = null, canvas = false, onIf = null, hasIf = false, disabled }) {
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
  const ifNode = canvas && onIf && !parent;
  // The step's prompt: what its agent is for here. An agent step shows it
  // beside the agent; a command keeps it with the other options.
  const promptField = canHavePrompt(step.kind) && <div className="editor-span step-prompt">
    <label className="field-label" htmlFor={`${id}-prompt`}>Prompt <span className="field-optional">optional</span></label>
    <textarea id={`${id}-prompt`} className="field-control editor-prompt" rows={Math.min(14, Math.max(3, step.prompt.split("\n").length + 1))} value={step.prompt} onChange={event => update({ prompt: event.target.value, clearPrompt: false })} placeholder={step.kind === "shell" ? "What any agent this command runs is for here." : "What the agent does in this step: its part of the job, what to read, what to write."} disabled={disabled} />
    <p className="field-hint">{step.kind === "shell"
      ? <>Added to the system prompt of any agent this command runs with <code>machinist agent</code>, for this step alone.</>
      : <>Added to the end of {step.agent ? <code>{step.agent}</code> : "the agent"}'s system prompt, for this step alone. Keep the agent's own prompt about who it is and how it works; say here what this step is for.</>}</p>
    {chosenAgent?.prompt && <details className="step-agent-prompt">
      <summary>What {chosenAgent.name} is told already</summary>
      <pre>{chosenAgent.prompt}</pre>
    </details>}
    {extending && !step.prompt.trim() && <label className="editor-check"><input type="checkbox" checked={step.clearPrompt} onChange={event => update({ clearPrompt: event.target.checked })} disabled={disabled} />Clear the base step's prompt</label>}
  </div>;
  const flow = <>
    {!ifNode && <div className="editor-span">
      <label className="field-label" htmlFor={`${id}-if`}>Run only if <span className="field-optional">optional</span></label>
      <input id={`${id}-if`} className="field-control mono" value={step.condition} onChange={event => update({ condition: event.target.value, clearCondition: false })} placeholder="steps.plan.outputs.mode == 'full'" disabled={disabled} spellCheck={false} />
      {parent?.loop
        ? <p className="field-hint">Skips the step this time round unless this holds. It can read the steps before {parent.name}, and the loop's steps as they last ran; <code>steps.{parent.name === "the loop" ? "loop" : parent.name}.outputs.iteration</code> is the time round.</p>
        : parent
        ? <p className="field-hint">Skips the branch unless this holds. It can read the steps before {parent.name}, not the other branches, which run at the same time.</p>
        : <ConditionHint kind={step.kind} />}
      {extending && !step.condition.trim() && <label className="editor-check"><input type="checkbox" checked={step.clearCondition} onChange={event => update({ clearCondition: event.target.checked })} disabled={disabled} />Clear the base step's condition</label>}
    </div>}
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
    {step.kind === "shell" && promptField}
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
    {canHaveImage(step.kind) && <div className="editor-span">
      <label className="field-label" htmlFor={`${id}-image`}>Image <span className="field-optional">optional</span></label>
      <input id={`${id}-image`} className="field-control mono" value={step.image} onChange={event => update({ image: event.target.value, clearImage: false })} placeholder="The job's" disabled={disabled} spellCheck={false} />
      <p className="field-hint">Runs this step in its own container from this image, with the job's workspace, such as a .NET SDK for the backend while the job runs in Node. A Docker runner must list it in <code>docker.allowed_images</code>. {step.kind === "agent" ? <>An agent step needs an image built <code>FROM</code> the Machinist runner image.</> : <>Any image with <code>sh</code> works.</>}</p>
      {extending && !step.image.trim() && <label className="editor-check"><input type="checkbox" checked={step.clearImage} onChange={event => update({ clearImage: event.target.checked })} disabled={disabled} />Run it in the job's image, not the base step's</label>}
    </div>}
    {canHaveImage(step.kind) && <div className="editor-span">
      <span className="field-label">Services <span className="field-optional">optional</span></span>
      <p className="field-hint">Containers that start before the step and stop after it, such as a database or the backend for end-to-end tests. The step reaches each by its host name, on a network nothing else can reach.</p>
      <ServicesEditor id={id} services={step.services} onChange={services => update({ services, clearServices: false })} disabled={disabled} />
      {extending && step.services.length === 0 && <label className="editor-check"><input type="checkbox" checked={step.clearServices} onChange={event => update({ clearServices: event.target.checked })} disabled={disabled} />Clear the base step's services</label>}
    </div>}
  </>;

  const chosenBlock = blocks.find(block => block.name === step.uses);
  // runs says the step runs a command, so it has a harness and timeouts.
  const runs = step.kind === "agent" || step.kind === "shell" || step.kind === "change";
  const setCount = [
    runs && step.harness, runs && step.model.trim(), runs && step.timeout.trim(), runs && step.idleTimeout.trim(),
    !ifNode && step.condition.trim(), step.continueOnError === "yes", step.kind === "shell" && step.prompt.trim(), canHaveTask(step.kind) && step.task.trim(), canHide(step.kind) && step.hide.trim(), canHaveImage(step.kind) && step.image.trim(), canHaveImage(step.kind) && step.services.length > 0,
  ].filter(Boolean).length;
  const [moreOpen] = useState(setCount > 0);
  return <div className="step-editor-body editor-grid">
    {ifNode && <div className="editor-span canvas-if-link">
      <Split className="size-3.5" aria-hidden="true" />
      {hasIf
        ? <span>Runs only when its <button type="button" className="link-button" onClick={onIf} disabled={disabled}>If</button> holds.</span>
        : <span>Runs every time. <button type="button" className="link-button" onClick={onIf} disabled={disabled}>Add an If</button> to run it only sometimes.</span>}
    </div>}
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
      {promptField}
    </>}
    {step.kind === "shell" && <>
      <div className="editor-span">
        <label className="field-label" htmlFor={`${id}-run`}>Command</label>
        <textarea id={`${id}-run`} className="field-control mono editor-code" rows={Math.min(8, Math.max(2, step.run.split("\n").length + 1))} value={step.run} onChange={event => update({ run: event.target.value })} placeholder="make test" disabled={disabled} spellCheck={false} />
        {canvas && scripts.length > 0 && <Select aria-label="Insert a script" value="" onChange={value => value && update({ run: step.run ? `${step.run}\n${value}` : value })} disabled={disabled}>
          <option value="">Insert a script…</option>
          {scripts.map(file => <option key={file.path} value={fileName(file.path)}>{fileName(file.path)}</option>)}
        </Select>}
        {!canvas && scripts.length > 0 && <p className="field-hint">Scripts are on the PATH: {scripts.map((file, at) => <React.Fragment key={file.path}>{at > 0 && ", "}<button type="button" className="link-button mono" onClick={() => update({ run: step.run ? `${step.run}\n${fileName(file.path)}` : fileName(file.path) })} disabled={disabled}>{fileName(file.path)}</button></React.Fragment>)}. Run an agent with <code>machinist agent &lt;name&gt;</code>.</p>}
      </div>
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
    {!canvas && (step.kind === "group" || step.kind === "loop") && <InnerStepsEditor parent={step} onChange={branches => update({ branches })} agents={agents} files={files} pipelines={pipelines} disabled={disabled} />}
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
      {promptField}
    </>}
    {canvas
      ? <details className="editor-span step-more" open={moreOpen || undefined}>
        <summary>More options{setCount > 0 && <span className="step-more-count">{setCount} set</span>}</summary>
        <div className="editor-grid">{runs && <>{harness}{timeouts}</>}{flow}</div>
      </details>
      : <>{runs && <>{harness}{timeouts}</>}{flow}</>}
    {extending && !parent && !canvas && baseSteps.length > 0 && <div className="editor-span editor-placement">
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
