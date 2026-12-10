import React, { useEffect, useMemo, useState } from "react";
import { Ban, Bot, Check, CircleAlert, CirclePause, Columns3, History, LoaderCircle, Minus, Octagon, Repeat, RotateCcw, Terminal, Zap } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { api, SignedOutError } from "./api.js";
import { relativeTime } from "./display.jsx";
import { formToSpec } from "./pipeline-editor.js";
import { choiceLabels, choicesFor, endText, gateChoiceLabels, outputsRead, outputsText, parseOutputs, previewNodes, readinessText, resultWords, scenarioKey, supposedChoice, withChoice, withOutputs } from "./pipeline-preview.js";

// How long the preview waits after the last edit before it asks again.
const previewDelay = 350;

const kindIcons = { step: Terminal, gate: CirclePause, trigger: Zap, group: Columns3, loop: Repeat };
export const resultIcons = { runs: Check, skipped: Minus, fails: CircleAlert, continues: CircleAlert, stops: Octagon, not_reached: Ban };

// useDryRun walks the pipeline being edited as a dry run, again a moment after
// each change: nothing runs, and each step does what scenario says. The server
// resolves the pipeline, so a pipeline that extends another walks whole.
// While enabled is false, or the form has problems, it does not ask.
export function useDryRun({ form, name, problems, scenario, inputs, onSignedOut, enabled = true }) {
  const [preview, setPreview] = useState(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const spec = useMemo(() => JSON.stringify(formToSpec(form)), [form]);
  const blocked = problems.length > 0;
  const given = useMemo(() => Object.fromEntries(Object.entries(inputs).filter(([key, value]) => value !== "" && form.inputs.some(input => input.name.trim() === key))), [inputs, form.inputs]);

  useEffect(() => {
    if (blocked || !enabled) return undefined;
    const controller = new AbortController();
    setLoading(true);
    const timer = setTimeout(async () => {
      try {
        const answer = await api("/api/v1/pipelines/dry-run", { method: "POST", signal: controller.signal, body: { name, spec: JSON.parse(spec), inputs: given, scenario } });
        setPreview(answer);
        setError("");
      } catch (failure) {
        if (controller.signal.aborted) return;
        if (failure instanceof SignedOutError) onSignedOut();
        else setError(failure.message);
      }
      if (!controller.signal.aborted) setLoading(false);
    }, previewDelay);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [blocked, enabled, spec, name, given, scenario, onSignedOut]);

  const nodes = useMemo(() => previewNodes(preview?.pipeline, preview?.steps), [preview]);
  return { preview, nodes, error, loading, blocked };
}

// PipelinePreview draws the pipeline being edited as a job would run it, and
// walks it as a dry run: nothing runs, and each step does what the person
// picks for it.
export function PipelinePreview({ form, name, problems, onSignedOut }) {
  const [scenario, setScenario] = useState({});
  const [inputs, setInputs] = useState({});
  const [selected, setSelected] = useState(null);
  const { preview, nodes, error, loading, blocked } = useDryRun({ form, name, problems, scenario, inputs, onSignedOut });
  const chosen = selected && findNode(nodes, selected);

  return <section className="panel editor-section" aria-labelledby="editor-preview">
    <div className="editor-section-head">
      <div>
        <h2 id="editor-preview" className="chart-title">Preview</h2>
        <p className="ticket-meta">How a job would go, step by step. Pick a step to say what it does; nothing runs.</p>
      </div>
      <div className="inline-actions">
        {loading && !blocked && <LoaderCircle className="size-3.5 state-working" aria-label="Updating the preview" />}
        <Button type="button" variant="outline" size="sm" onClick={() => { setScenario({}); setSelected(null); }} disabled={!Object.keys(scenario).length}><RotateCcw className="size-3.5" aria-hidden="true" />Everything succeeds</Button>
      </div>
    </div>
    <PreviewInputs form={form} inputs={inputs} onChange={setInputs} />
    {blocked
      ? <p className="ticket-meta preview-note">Fix the problems in the pipeline to see it here.</p>
      : error
      ? <p className="form-error" role="alert">{error.replace(/^pipeline: /, "")}</p>
      : preview && <>
        <div className="preview-layout">
          <ol className="preview-graph" aria-label="Pipeline graph">
            {nodes.map(node => <PreviewItem key={node.name} node={node} selected={selected} onSelect={setSelected} />)}
            <li className="preview-end" data-end={preview.end} role="status">{endText(preview)}</li>
          </ol>
          <aside className="preview-inspector" aria-live="polite">
            {chosen
              ? <StepScenario node={chosen.node} parent={chosen.parent} scenario={scenario} onChange={setScenario} pipeline={preview.pipeline} />
              : <p className="ticket-meta">Select a step to see why it runs or not, and to have it fail, stop the run or write outputs.</p>}
          </aside>
        </div>
        <p className="ticket-meta preview-needs">
          {readinessText(preview.needs)}
          {preview.needs.features.length > 0 && <> Needs a runner from this release or later, for {preview.needs.features.join(", ")}.</>}
        </p>
      </>}
  </section>;
}

// PreviewInputs takes the values of the pipeline's inputs to walk it with.
export function PreviewInputs({ form, inputs, onChange }) {
  const declared = form.inputs.filter(input => input.name.trim());
  if (!declared.length) return null;
  return <div className="preview-inputs">
    {declared.map(input => {
      const key = input.name.trim();
      return <div key={input.key}>
        <label className="field-label" htmlFor={`preview-input-${input.key}`}>inputs.{key}</label>
        <input id={`preview-input-${input.key}`} className="field-control mono" value={inputs[key] ?? ""} onChange={event => onChange(current => ({ ...current, [key]: event.target.value }))} placeholder={input.required ? "required" : input.default || "empty"} spellCheck={false} />
      </div>;
    })}
  </div>;
}

export function findNode(nodes, name, parent = null) {
  for (const node of nodes) {
    if (node.name === name) return { node, parent };
    const inner = findNode(node.children, name, node);
    if (inner) return inner;
  }
  return null;
}

function PreviewItem({ node, selected, onSelect }) {
  return <li className="preview-item">
    {node.condition && <span className="preview-condition" title={node.condition}>if {node.condition}</span>}
    {node.children.length > 0
      ? <div className="preview-box" data-kind={node.kind} data-result={node.result}>
        <PreviewNode node={node} selected={selected} onSelect={onSelect} />
        <ol className={node.kind === "loop" ? "preview-loop-steps" : "preview-branches"}>
          {node.children.map(child => <li key={child.name} className="preview-child">
            {child.condition && <span className="preview-condition" title={child.condition}>if {child.condition}</span>}
            <PreviewNode node={child} selected={selected} onSelect={onSelect} />
          </li>)}
        </ol>
        {node.loop && <p className="preview-until"><Repeat className="size-3" aria-hidden="true" />until <code>{node.loop.until}</code>, up to {node.loop.max} {node.loop.max === 1 ? "time" : "times"}</p>}
      </div>
      : <PreviewNode node={node} selected={selected} onSelect={onSelect} />}
  </li>;
}

function PreviewNode({ node, selected, onSelect }) {
  const KindIcon = node.agent ? Bot : kindIcons[node.kind] || Terminal;
  const ResultIcon = resultIcons[node.result];
  const rounds = node.rounds.length;
  return <button type="button" className="preview-node" data-result={node.result} aria-pressed={selected === node.name} onClick={() => onSelect(selected === node.name ? null : node.name)} aria-label={`${node.name}: ${resultWords[node.result] || "not run"}${rounds > 1 ? `, ${rounds} times` : ""}`}>
    <KindIcon className="size-3.5 preview-node-kind" aria-hidden="true" />
    <span className="preview-node-text">
      <span className="preview-node-name">{node.name}{rounds > 1 && <span className="preview-rounds">×{rounds}</span>}</span>
      {node.summary && <span className="preview-node-summary">{node.summary}</span>}
    </span>
    {ResultIcon && <ResultIcon className="size-3.5 preview-node-result" aria-hidden="true" />}
  </button>;
}

// StepScenario says why a step did what it did in the dry run, and lets the
// person say what it does instead.
export function StepScenario({ node, parent, scenario, onChange, pipeline }) {
  const inLoop = parent?.kind === "loop";
  const [round, setRound] = useState(0);
  useEffect(() => setRound(0), [node.name]);
  const key = scenarioKey(node.name, inLoop ? round : 0);
  const choice = supposedChoice(scenario, key);
  const kind = node.kind === "gate" ? "gate" : node.kind === "step" ? "step" : "";
  const labels = kind === "gate" ? gateChoiceLabels : choiceLabels;
  const read = outputsRead(pipeline, node.name);
  const [text, setText] = useState(outputsText(scenario[key]?.outputs));
  // The text follows the step and round picked, not each keystroke's save.
  useEffect(() => setText(outputsText(scenario[key]?.outputs)), [key]);

  return <div className="preview-scenario">
    <h3 className="preview-scenario-name">{node.name}</h3>
    <p className="preview-scenario-result" data-result={node.result}>{resultWords[node.result] || "Not run"}{node.detail ? `: ${node.detail}` : "."}</p>
    {node.rounds.length > 0 && <ol className="preview-round-list">{node.rounds.map(entry => <li key={entry.iteration} data-result={entry.result}>#{entry.iteration} {resultWords[entry.result]}</li>)}</ol>}
    {inLoop && kind && <div>
      <label className="field-label" htmlFor="preview-round">Time round</label>
      <Select id="preview-round" value={String(round)} onChange={value => setRound(Number(value))}>
        <option value="0">Every time round</option>
        {Array.from({ length: parent.loop.max }, (_, index) => <option key={index + 1} value={String(index + 1)}>Only round {index + 1}</option>)}
      </Select>
    </div>}
    {kind
      ? <>
        <div className="range preview-choices" role="group" aria-label={`What ${node.name} does`}>
          {choicesFor(kind).map(option => <button key={option} type="button" aria-pressed={choice === option} onClick={() => onChange(withChoice(scenario, key, option))}>{labels[option]}</button>)}
        </div>
        {kind === "step" && <div>
          <label className="field-label" htmlFor="preview-outputs">Outputs it writes</label>
          <textarea id="preview-outputs" className="field-control mono" rows={3} value={text} onChange={event => setText(event.target.value)} onBlur={() => onChange(withOutputs(scenario, key, parseOutputs(text)))} placeholder={read.length ? read.map(name => `${name}=`).join("\n") : "verdict=accepted"} spellCheck={false} />
          <p className="field-hint">{read.length > 0 && <>Conditions read {read.map((output, index) => <React.Fragment key={output}>{index > 0 && ", "}<code>{output}</code></React.Fragment>)}. </>}One <code>key=value</code> a line.</p>
        </div>}
      </>
      : <p className="field-hint">{node.kind === "trigger" ? "A trigger always starts its pipeline once the job succeeds." : node.kind === "loop" ? "A loop does what its steps do. Pick one of its steps to change it." : "A group does what its branches do. Pick a branch to change it."}</p>}
  </div>;
}

// PipelineHistory lists the saved versions of a pipeline, and puts an older
// one into the editor to look at or save again.
export function PipelineHistory({ name, version, onRestore, disabled, onSignedOut }) {
  const [versions, setVersions] = useState(null);
  const [error, setError] = useState("");
  const [restoring, setRestoring] = useState(0);
  const [restored, setRestored] = useState(0);
  useEffect(() => {
    let live = true;
    api(`/api/v1/pipelines/${encodeURIComponent(name)}/versions`)
      .then(answer => { if (live) { setVersions(answer.versions || []); setError(""); } })
      .catch(failure => {
        if (!live) return;
        if (failure instanceof SignedOutError) onSignedOut();
        else setError(failure.message);
      });
    return () => { live = false; };
  }, [name, version, onSignedOut]);

  async function restore(number) {
    setRestoring(number);
    try {
      const answer = await api(`/api/v1/pipelines/${encodeURIComponent(name)}/versions/${number}`);
      onRestore(answer.spec);
      setRestored(number);
      setError("");
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut();
      else setError(failure.message);
    }
    setRestoring(0);
  }

  return <section className="panel editor-section" aria-labelledby="editor-history">
    <div className="editor-section-head">
      <div>
        <h2 id="editor-history" className="chart-title">History</h2>
        <p className="ticket-meta">Each save is kept. Restoring one puts it in the editor; save to keep it.</p>
      </div>
    </div>
    {error && <p className="form-error" role="alert">{error}</p>}
    {restored > 0 && <p className="ticket-meta" role="status">Version {restored} is in the editor. Save to make it current, or cancel to keep version {version}.</p>}
    {!versions && !error && <p className="ticket-meta"><LoaderCircle className="size-3.5 state-working inline-icon" aria-hidden="true" /> Loading versions…</p>}
    {versions?.length > 0 && <ol className="history-list">{versions.map(entry => <li key={entry.version} className="history-row">
      <History className="size-3.5 history-icon" aria-hidden="true" />
      <span className="history-version">Version {entry.version}</span>
      <span className="ticket-meta">{entry.updated_by || "Imported"}{entry.updated_at ? ` · ${relativeTime(entry.updated_at)}` : ""}</span>
      {entry.version === version
        ? <span className="pill">Current</span>
        : <Button type="button" variant="ghost" size="sm" onClick={() => restore(entry.version)} disabled={disabled || restoring > 0} aria-label={`Restore version ${entry.version}`}>{restoring === entry.version ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <RotateCcw className="size-3.5" aria-hidden="true" />}Restore</Button>}
    </li>)}</ol>}
  </section>;
}
