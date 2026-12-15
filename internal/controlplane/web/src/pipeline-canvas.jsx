import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Background, BaseEdge, Controls, EdgeLabelRenderer, Handle, MarkerType, Position, ReactFlow, ReactFlowProvider, getSmoothStepPath, useReactFlow } from "@xyflow/react";
import "@xyflow/react/dist/base.css";
import { ArrowDown, ArrowUp, CircleAlert, Container, Database, EyeOff, FileText, Flag, FlaskConical, GitBranch, ShieldCheck, LayoutList, LoaderCircle, Lock, LogOut, MessageSquareText, MousePointerClick, PanelLeftClose, PanelLeftOpen, PanelRightClose, PanelRightOpen, Pencil, Play, Plus, RotateCcw, Sparkles, Split, Trash2, Undo2, Unlink, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { ConditionHint, kindIcons, StepFields } from "./pipeline-steps.jsx";
import { blockStepKinds, branchKinds, loopStepKinds, stepKinds } from "./pipeline-editor.js";
import { addIf, addInside, append, baseKey, conditionOf, hasIf, ifAbove, ifId, ifWidth, isIf, removeIf, sizeOf, stepOfIf, canRemove, changeBase, changeKind, connect, detach, dropTarget, endId, findRow, insertAfter, layout, moveInto, moveOut, moveWithin, newRow, place, problemsOf, locked, mergeView, remove, room, startId, summary, unmergeView, updateRow, wires } from "./pipeline-canvas.js";
import { endText, readinessText, resultWords } from "./pipeline-preview.js";
import { PreviewInputs, StepScenario, findNode, resultIcons, useDryRun } from "./pipeline-preview.jsx";

const dragType = "application/x-machinist-step";

// What each kind of step is, in a few words, for the palette.
const kindHints = {
  agent: "An AI agent works on the job",
  shell: "Run a command or script",
  group: "Steps side by side",
  loop: "Repeat steps until done",
  gate: "Wait for a person to approve",
  trigger: "Start another pipeline",
  block: "Reuse a block's steps",
  if: "Run the next step only when…",
};

// withIf puts the If in a list of kinds of step, after the loop.
function withIf(kinds) {
  const at = kinds.findIndex(([kind]) => kind === "loop") + 1;
  return [...kinds.slice(0, at), ["if", "If"], ...kinds.slice(at)];
}

// PipelineCanvas edits a pipeline's steps, or a block's, as nodes to drag
// about and wire together, with the selected step's settings beside them.
// In simulate mode it walks the pipeline as a dry run and paints each node
// with what it does, and the person says what each step does instead.
export function PipelineCanvas(props) {
  return <ReactFlowProvider><Canvas {...props} /></ReactFlowProvider>;
}

function Canvas({ form, onChange, name, what = "pipeline", agents, files, pipelines, blocks = [], problems, onSignedOut, onList, disabled }) {
  const inBlock = what === "block";
  const flow = useReactFlow();
  const pins = form.pins || {};
  // setPins moves steps on the latest form, so it follows a change to the
  // steps made in the same event.
  const setPins = update => onChange(current => ({ ...current, pins: update(current.pins || {}) }));
  const [selected, setSelected] = useState(null);
  const [notice, setNotice] = useState("");
  const [simulating, setSimulating] = useState(false);
  const [scenario, setScenario] = useState({});
  const [inputs, setInputs] = useState({});
  const [dragging, setDragging] = useState(null);
  const [showPalette, setShowPalette] = useRemembered("machinist-canvas-palette");
  const [showInspector, setShowInspector] = useRemembered("machinist-canvas-inspector");
  // A pipeline that extends another is drawn among its base's steps. The
  // canvas works on that view, and each change goes back to the form as the
  // pipeline's own steps.
  const base = form.extends ? pipelines.find(pipeline => pipeline.name === form.extends) : null;
  const view = useMemo(() => mergeView(form, base), [form, base]);
  const viewRef = useRef(view);
  viewRef.current = view;
  const emit = useCallback(next => onChange(typeof next === "function" ? current => unmergeView(next(mergeView(current, base))) : unmergeView(next)), [onChange, base]);

  useEffect(() => {
    if (!notice) return undefined;
    const timer = setTimeout(() => setNotice(""), 4000);
    return () => clearTimeout(timer);
  }, [notice]);

  const dryRun = useDryRun({ form, name: inBlock ? "" : name, problems, scenario, inputs, onSignedOut, enabled: simulating && !inBlock });
  const change = useCallback(next => {
    if (next.error) setNotice(next.error);
    if (next.form) emit(next.form);
    else if (!next.error) emit(next);
  }, [emit]);

  const placed = useMemo(() => layout(view, pins), [view, pins]);
  const nodes = useMemo(() => placed.map(node => {
    if (node.kind === "condition") {
      const at = dragging?.id === node.row.key ? ifAbove(dragging.position, node.row) : node.position;
      const outcome = simulating ? resultOf(dryRun.nodes, { ...node, kind: "step" }, view) : null;
      return {
        id: node.id,
        type: "condition",
        position: at,
        width: node.width,
        height: node.height,
        draggable: false,
        connectable: false,
        deletable: !disabled && !(node.row.locked && !node.row.change),
        selected: selected === node.id,
        data: { node, result: outcome === "skipped" ? "no" : outcome && outcome !== "not_reached" ? "yes" : null, simulating, problems: node.row ? problemsOf(problems, node.row.name).filter(problem => problem.includes("If") || problem.includes("condition")) : [] },
      };
    }
    const at = dragging?.id === node.id ? dragging.position : node.position;
    const result = simulating ? resultOf(dryRun.nodes, node, view) : null;
    return {
      id: node.id,
      type: node.kind === "start" || node.kind === "end" ? "terminal" : node.kind,
      position: at,
      width: node.width,
      height: node.height,
      parentId: node.parent,
      extent: node.parent ? "parent" : undefined,
      draggable: !node.parent && !disabled,
      deletable: node.kind !== "start" && node.kind !== "end" && !disabled && canRemove(view, node.id),
      selected: selected === node.id,
      data: { node, inBlock, blocks, result, problems: node.row ? problemsOf(problems, node.row.name) : [], end: simulating && node.kind === "end" ? dryRun.preview : null, simulating, onAdd: kind => addTo(node.id, kind) },
    };
  }), [placed, dragging, selected, simulating, dryRun.nodes, dryRun.preview, view, disabled, blocks, inBlock, problems]);

  const edges = useMemo(() => wires(view).map(wire => wire.branch ? {
    id: wire.id,
    source: wire.source,
    sourceHandle: wire.sourceHandle || "yes",
    target: wire.target,
    type: "branch",
    deletable: false,
    selectable: false,
    markerEnd: { type: MarkerType.ArrowClosed, width: 16, height: 16 },
    data: { wire, clear: wire.past ? sizeOf(findRow(view, wire.past)?.row || { branches: [] }).width / 2 + 28 : 0 },
  } : {
    id: wire.id,
    source: wire.source,
    target: wire.target,
    type: "insert",
    deletable: !wire.container && !disabled,
    markerEnd: { type: MarkerType.ArrowClosed, width: 16, height: 16 },
    data: { wire, inLoop: Boolean(wire.container), inBlock, onInsert: kind => insert(wire, kind), disabled: disabled || simulating || wire.locked },
  }), [view, disabled, simulating, inBlock]);

  function select(key) {
    setSelected(key);
  }

  function insert(wire, kind) {
    if (kind === "if") return putIf(wire.step);
    const current = viewRef.current;
    const row = newRow(current, kind);
    if (wire.container) {
      const container = findRow(current, wire.container);
      if (!room(container.row)) return setNotice(`${container.row.name} is full.`);
    }
    emit(insertAfter(current, wire.after, row, wire.container));
    select(row.key);
  }

  function addTo(containerKey, kind = "agent") {
    const current = viewRef.current;
    const container = findRow(current, containerKey);
    if (!container || !room(container.row)) return setNotice(`${container?.row.name || "It"} is full.`);
    const row = newRow(current, kind);
    emit(addInside(current, containerKey, row));
    select(row.key);
  }

  function addLast(kind) {
    if (kind === "if") {
      const chosen = selected && !isIf(selected) ? findRow(view, selected) : null;
      if (chosen && !chosen.parent && chosen.list === "steps") return putIf(chosen.row.key);
      return setNotice("Drag the If onto an arrow, in front of the step it decides on. Or select a step, then click If.");
    }
    const row = newRow(view, kind);
    emit(append(view, row));
    select(row.key);
    // Bring the new step into view, at the zoom the person chose.
    requestAnimationFrame(() => {
      const zoom = flow.getZoom?.() ?? 1;
      flow.fitView?.({ nodes: [{ id: row.key }], minZoom: zoom, maxZoom: zoom, duration: 300 });
    });
  }

  function onDrop(event) {
    const kind = event.dataTransfer?.getData(dragType);
    if (!kind || disabled) return;
    event.preventDefault();
    const point = flow.screenToFlowPosition({ x: event.clientX, y: event.clientY });
    const target = dropTarget(view, placed, point, kind);
    if (kind === "if") {
      if (target.after && !target.container) return putIf(target.step);
      return setNotice(target.container ? "Inside a group or loop, set a step's condition in its panel." : "Drop the If onto an arrow, in front of the step it decides on.");
    }
    const row = newRow(view, kind);
    if (target.into) {
      const container = findRow(view, target.into);
      if (!room(container.row)) return setNotice(`${container.row.name} is full.`);
      emit(addInside(view, target.into, row));
    } else if (target.after) {
      emit(insertAfter(view, target.after, row, target.container));
    } else {
      emit(place(view, row));
      setPins(current => ({ ...current, [row.key]: { x: point.x - 124, y: point.y - 32 } }));
      setNotice(`Wire ${row.name} in: drag from the dot under a step to the dot above it.`);
    }
    select(row.key);
  }

  // wire joins two steps. A step that moves in the order joins the column, so
  // its pin goes.
  function wire({ source, target }) {
    const next = connect(viewRef.current, source, target);
    change(next);
    if (!next.error) {
      setPins(current => {
        const kept = { ...current };
        delete kept[source];
        delete kept[target];
        return kept;
      });
    }
  }

  function onNodesChange(changes) {
    for (const change of changes) {
      if (change.type === "position" && change.position) {
        if (change.dragging) setDragging({ id: change.id, position: change.position });
      }
      if (change.type === "select" && change.selected) select(change.id);
    }
  }

  function onNodeDragStop(event, node) {
    setDragging(null);
    const over = flow.getIntersectingNodes(node).find(other => other.type === "container" && other.id !== node.id);
    if (over && node.type === "step") {
      const moved = moveInto(viewRef.current, node.id, over.id);
      if (!moved.error) {
        setPins(current => {
          const next = { ...current };
          delete next[node.id];
          return next;
        });
        return change(moved);
      }
      setNotice(moved.error);
    }
    setPins(current => ({ ...current, [node.id]: node.position }));
  }

  function onDelete({ nodes: gone = [], edges: cut = [] }) {
    let next = viewRef.current;
    for (const edge of cut) {
      if (gone.some(node => node.id === edge.target || node.id === edge.source)) continue;
      const target = isIf(edge.target) ? stepOfIf(edge.target) : edge.target;
      next = detach(next, target === endId ? edge.source : target);
    }
    for (const node of gone) next = isIf(node.id) ? removeIf(next, stepOfIf(node.id)) : remove(next, node.id);
    emit(next);
    if (gone.some(node => node.id === selected)) select(null);
  }

  // The canvas opens on the start and the first steps, at a size to read, and
  // the rest is a scroll away; a short pipeline fits whole.
  const opening = useMemo(() => ({ padding: 0.12, maxZoom: 1, minZoom: 0.7, nodes: [{ id: startId }, ...view.steps.slice(0, 6).map(row => ({ id: row.key })), ...(view.steps.length <= 6 ? [{ id: endId }] : [])] }), []); // eslint-disable-line react-hooks/exhaustive-deps

  const found = selected && selected !== startId && selected !== endId ? findRow(view, isIf(selected) ? stepOfIf(selected) : selected) : null;

  // putIf puts an If in front of a step, or opens the one it has. A base
  // step is changed to take one.
  function putIf(key) {
    if (!key || key === endId) return setNotice("An If goes in front of a step. Drop it onto an arrow into one.");
    const current = viewRef.current;
    const target = findRow(current, key);
    if (!target) return;
    if (hasIf(target.row)) return select(ifId(key));
    const next = addIf(current, key);
    emit(next.form);
    if (next.key !== key) setPins(pins => movePin(pins, key, next.key));
    select(ifId(next.key));
  }

  // changeStep starts a change to a base step, and undoChange gives the base
  // step back. Where the step is drawn goes with it.
  function changeStep(key) {
    const next = changeBase(viewRef.current, key);
    emit(next.form);
    setPins(current => movePin(current, key, next.key));
    select(next.key);
  }

  function undoChange(row) {
    emit(remove(viewRef.current, row.key));
    setPins(current => movePin(current, row.key, baseKey(row.name)));
    select(baseKey(row.name));
  }
  const tidy = () => {
    setPins(() => ({}));
    requestAnimationFrame(() => flow.fitView?.({ ...opening, duration: 300 }));
  };

  return <div className="canvas-shell" data-simulating={simulating || undefined}>
    <div className="canvas-toolbar" role="toolbar" aria-label="Canvas">
      {!simulating && <PanelToggle side="left" open={showPalette} onToggle={setShowPalette} label="step palette" />}
      {!inBlock && <div className="range canvas-modes" role="group" aria-label="Mode">
        <button type="button" aria-pressed={!simulating} onClick={() => setSimulating(false)}><MousePointerClick className="size-3.5" aria-hidden="true" />Build</button>
        <button type="button" aria-pressed={simulating} onClick={() => setSimulating(true)}><FlaskConical className="size-3.5" aria-hidden="true" />Simulate</button>
      </div>}
      {simulating && dryRun.loading && !dryRun.blocked && <LoaderCircle className="size-3.5 state-working" aria-label="Simulating" />}
      {simulating && <Button type="button" variant="ghost" size="sm" onClick={() => { setScenario({}); }} disabled={!Object.keys(scenario).length}><RotateCcw className="size-3.5" aria-hidden="true" />Everything succeeds</Button>}
      <span className="canvas-toolbar-gap" />
      <Button type="button" variant="ghost" size="sm" onClick={tidy} disabled={!Object.keys(pins).length}><Sparkles className="size-3.5" aria-hidden="true" />Tidy up</Button>
      {onList && <Button type="button" variant="ghost" size="sm" onClick={onList}><LayoutList className="size-3.5" aria-hidden="true" />List view</Button>}
      <PanelToggle side="right" open={showInspector} onToggle={setShowInspector} label={simulating ? "simulation panel" : "step settings"} />
    </div>
    <div className="canvas-body">
      {!simulating && showPalette && <Palette kinds={withIf(inBlock ? blockStepKinds : stepKinds)} onAdd={addLast} disabled={disabled} />}
      <div className="canvas-flow" onDragOver={event => { if (event.dataTransfer?.types?.includes(dragType)) { event.preventDefault(); event.dataTransfer.dropEffect = "copy"; } }} onDrop={onDrop}>
        <ReactFlow
          nodes={nodes}
          edges={edges}
          nodeTypes={nodeTypes}
          edgeTypes={edgeTypes}
          onNodesChange={onNodesChange}
          onNodeDragStop={onNodeDragStop}
          onConnect={wire}
          onDelete={onDelete}
          onNodeClick={(event, node) => select(node.id)}
          onPaneClick={() => select(null)}
          nodesConnectable={!disabled && !simulating}
          deleteKeyCode={disabled || simulating ? null : ["Backspace", "Delete"]}
          fitView
          fitViewOptions={opening}
          minZoom={0.3}
          maxZoom={1.6}
          proOptions={{ hideAttribution: true }}
          aria-label={inBlock ? "Block canvas" : "Pipeline canvas"}
        >
          <Background gap={20} size={1} />
          <Controls showInteractive={false} position="bottom-left" />
        </ReactFlow>
        {notice && <p className="canvas-notice" role="status">{notice}<button type="button" aria-label="Dismiss" onClick={() => setNotice("")}><X className="size-3" aria-hidden="true" /></button></p>}
      </div>
      {showInspector && <aside className="canvas-inspector" aria-label="Step settings">
        {simulating
          ? <SimulateInspector found={found} form={form} dryRun={dryRun} scenario={scenario} onScenario={setScenario} inputs={inputs} onInputs={setInputs} />
          : found && isIf(selected)
          ? <ConditionInspector key={selected} found={found} problems={problemsOf(problems, found.row.name)} update={patch => emit(updateRow(viewRef.current, found.row.key, patch))} onRemove={() => { emit(removeIf(viewRef.current, found.row.key)); select(found.row.key); }} onSelect={select} onChangeStep={() => changeStep(found.row.key)} disabled={disabled} />
          : found && locked(found)
          ? <BaseInspector key={found.row.key} found={found} base={base} problems={problemsOf(problems, found.row.name)} update={patch => emit(updateRow(viewRef.current, found.row.key, patch))} onSelect={select} onChangeStep={() => changeStep(found.row.key)} onUndo={() => undoChange(found.row)} onIf={() => putIf(found.row.key)} agents={agents} files={files} pipelines={pipelines} disabled={disabled} />
          : found
          ? <StepInspector key={found.row.key} found={found} form={view} base={base} problems={problemsOf(problems, found.row.name)} onChange={emit} onSelect={select} onUndo={() => undoChange(found.row)} onIf={() => putIf(found.row.key)} agents={agents} files={files} pipelines={pipelines} blocks={blocks} inBlock={inBlock} disabled={disabled} />
          : <CanvasHelp form={view} base={base} inBlock={inBlock} onSelect={select} />}
      </aside>}
    </div>
  </div>;
}

// resultOf is what the dry run says a node does. A block's steps are named
// after the step that uses it; its node shows the worst of them.
function resultOf(previewNodes, node, view) {
  if (node.kind === "start" || node.kind === "end" || !node.wired) return null;
  if (node.parent) {
    const parent = findRow(view, node.parent)?.row;
    const drawn = parent && findNode(previewNodes, parent.name.trim());
    return drawn?.node.children.find(child => child.name === node.row.name.trim())?.result || "";
  }
  if (node.row.kind === "block") {
    const prefix = `${node.row.name.trim()}-`;
    const results = previewNodes.filter(other => other.name.startsWith(prefix)).map(other => other.result);
    for (const worst of ["fails", "stops", "continues", "runs", "skipped", "not_reached"]) if (results.includes(worst)) return worst;
    return "";
  }
  return findNode(previewNodes, node.row.name.trim())?.node.result || "";
}

function Palette({ kinds, onAdd, disabled }) {
  return <nav className="canvas-palette" aria-label="Steps to add">
    <p className="canvas-palette-title">Add a step</p>
    <p className="canvas-palette-hint">Drag onto the canvas, or click to add at the end.</p>
    <ul>{kinds.map(([kind, label]) => {
      const KindIcon = kindIcons[kind];
      return <li key={kind}>
        <button
          type="button"
          className="canvas-palette-item"
          data-kind={kind}
          draggable={!disabled}
          onDragStart={event => { event.dataTransfer.setData(dragType, kind); event.dataTransfer.effectAllowed = "copy"; }}
          onClick={() => onAdd(kind)}
          disabled={disabled}
          aria-label={`Add ${label} step`}
        >
          <span className="canvas-kind-icon" data-kind={kind}><KindIcon className="size-3.5" aria-hidden="true" /></span>
          <span className="canvas-palette-text"><span>{kind === "group" ? "Parallel" : label}</span><small>{kindHints[kind]}</small></span>
        </button>
      </li>;
    })}</ul>
  </nav>;
}

// useRemembered is a panel's open state, kept between visits. Panels start open.
function useRemembered(key) {
  const [open, setOpen] = useState(() => {
    try { return window.localStorage.getItem(key) !== "closed"; } catch { return true; }
  });
  const toggle = useCallback(() => setOpen(current => {
    try { window.localStorage.setItem(key, current ? "closed" : "open"); } catch { /* storage is optional */ }
    return !current;
  }), [key]);
  return [open, toggle];
}

function PanelToggle({ side, open, onToggle, label }) {
  const Icon = side === "left" ? (open ? PanelLeftClose : PanelLeftOpen) : (open ? PanelRightClose : PanelRightOpen);
  const text = `${open ? "Hide" : "Show"} ${label}`;
  return <Button type="button" variant="ghost" size="sm" className="canvas-panel-toggle" onClick={onToggle} aria-pressed={open} aria-label={text} title={text}>
    <Icon className="size-4" aria-hidden="true" />
  </Button>;
}

// movePin moves where a step is drawn to its new key.
function movePin(pins, from, to) {
  if (!pins[from] || from === to) return pins;
  const next = { ...pins, [to]: pins[from] };
  delete next[from];
  return next;
}

function CanvasHelp({ form, base, inBlock, onSelect }) {
  const loose = form.loose || [];
  return <div className="canvas-help">
    <h3>{inBlock ? "Build the block" : "Build the pipeline"}</h3>
    {base && <p className="canvas-help-base"><Lock className="size-3.5" aria-hidden="true" /><span>It extends <strong>{base.name}</strong>, whose steps have a lock. They run where they are: wire your own steps before, after and between them, or click one to change some of its settings.</span></p>}
    <ol>
      <li><strong>Add steps</strong> from the left: drag one onto an arrow to put it there, or click it to add it at the end.</li>
      <li><strong>Click a step</strong> to set it up. Only what it needs shows; the rest is under More options.</li>
      <li><strong>Wire steps</strong> by dragging from the dot under one to the dot above another. Steps run along the arrows, from start to end.</li>
      <li><strong>Drag an agent or shell step into a Parallel or Loop box</strong> to run it there.</li>
    </ol>
    <p className="ticket-meta">Select a step or arrow and press Delete to remove it. Pan by dragging the background, and zoom with the wheel.</p>
    {loose.length > 0 && <div className="canvas-loose">
      <p><CircleAlert className="size-3.5" aria-hidden="true" />Not connected, so they would not run:</p>
      <ul>{loose.map(row => <li key={row.key}><button type="button" className="link-button mono" onClick={() => onSelect(row.key)}>{row.name || "unnamed"}</button></li>)}</ul>
    </div>}
  </div>;
}

function StepInspector({ found, form, base, problems, onChange, onSelect, onUndo, onIf, agents, files, pipelines, blocks, inBlock, disabled }) {
  const { row, parent, list } = found;
  const KindIcon = kindIcons[row.kind] || kindIcons.shell;
  const kinds = parent ? (parent.kind === "loop" ? loopStepKinds : branchKinds) : inBlock ? blockStepKinds : stepKinds;
  // A step named as a base step takes its place: its name is the base step's.
  const replacing = Boolean(row.from);
  const update = patch => onChange(updateRow(form, row.key, patch));
  const noun = parent?.kind === "loop" ? "loop" : "group";
  return <div className="canvas-step">
    <div className="canvas-step-head">
      <span className="canvas-kind-icon" data-kind={row.kind}><KindIcon className="size-4" aria-hidden="true" /></span>
      <div className="canvas-step-title">
        <label className="field-label" htmlFor="canvas-step-name">{replacing ? `Replaces ${row.from}'s step` : "Step name"}</label>
        <input id="canvas-step-name" className="field-control mono" value={row.name} onChange={event => update({ name: event.target.value })} placeholder="step-name" disabled={disabled} readOnly={replacing} spellCheck={false} autoComplete="off" />
      </div>
      <Button type="button" variant="ghost" size="icon" aria-label="Close" onClick={() => onSelect(null)}><X className="size-3.5" aria-hidden="true" /></Button>
    </div>
    <div>
      <label className="field-label" htmlFor="canvas-step-kind">Kind</label>
      <Select id="canvas-step-kind" value={row.kind} onChange={kind => onChange(changeKind(form, row.key, kind))} disabled={disabled}>
        {kinds.map(([kind, label]) => <option key={kind} value={kind}>{kind === "group" ? "Parallel" : label}</option>)}
        {(row.kind === "change" || replacing) && <option value="change">Change some settings</option>}
      </Select>
    </div>
    {problems.length > 0 && list !== "loose" && <ul className="canvas-step-problems" role="alert">{problems.map(problem => <li key={problem}>{problem}</li>)}</ul>}
    {list === "loose" && !parent && <p className="page-warning canvas-step-loose">Not connected, so a job would not run it. Drag from the dot under the step before it to the dot above this one.</p>}
    <StepFields step={row} index={0} update={update} agents={agents} files={files} pipelines={pipelines} blocks={blocks} base={replacing ? base : null} extending={replacing} onIf={list === "steps" ? onIf : null} hasIf={hasIf(row)} parent={parent ? { name: parent.name.trim() || `the ${noun}`, loop: parent.kind === "loop" } : null} canvas disabled={disabled} />
    {(row.kind === "group" || row.kind === "loop") && <p className="field-hint">Its {row.kind === "loop" ? "steps" : "branches"} are inside its box on the canvas: drag agent or shell steps in, or use <strong>Add</strong> in the box.</p>}
    <div className="canvas-step-actions">
      {parent && <>
        <Button type="button" variant="outline" size="sm" onClick={() => onChange(moveWithin(form, row.key, -1))} disabled={disabled || found.index === 0} aria-label={`Move ${row.name} ${parent.kind === "loop" ? "earlier" : "left"}`}><ArrowUp className="size-3.5" aria-hidden="true" />{parent.kind === "loop" ? "Earlier" : "Left"}</Button>
        <Button type="button" variant="outline" size="sm" onClick={() => onChange(moveWithin(form, row.key, 1))} disabled={disabled || found.index === parent.branches.length - 1} aria-label={`Move ${row.name} ${parent.kind === "loop" ? "later" : "right"}`}><ArrowDown className="size-3.5" aria-hidden="true" />{parent.kind === "loop" ? "Later" : "Right"}</Button>
        <Button type="button" variant="outline" size="sm" onClick={() => onChange(moveOut(form, row.key))} disabled={disabled || !canRemove(form, row.key)}><LogOut className="size-3.5" aria-hidden="true" />Take out of {parent.name || `the ${noun}`}</Button>
      </>}
      {!parent && list === "steps" && !replacing && <Button type="button" variant="outline" size="sm" onClick={() => onChange(detach(form, row.key))} disabled={disabled}><Unlink className="size-3.5" aria-hidden="true" />Disconnect</Button>}
      {replacing
        ? <Button type="button" variant="outline" size="sm" className="canvas-delete" onClick={onUndo} disabled={disabled}><Undo2 className="size-3.5" aria-hidden="true" />Use {row.from}'s step</Button>
        : <Button type="button" variant="outline" size="sm" className="canvas-delete" onClick={() => { onChange(remove(form, row.key)); onSelect(null); }} disabled={disabled || !canRemove(form, row.key)}><Trash2 className="size-3.5" aria-hidden="true" />Delete step</Button>}
    </div>
  </div>;
}

// BaseInspector shows a step from the base pipeline. As it is, it can be
// changed; changed, it shows the settings the change sets. A step inside a
// base group or loop changes with it.
function BaseInspector({ found, base, problems, update, onSelect, onChangeStep, onUndo, onIf, agents, files, pipelines, disabled }) {
  const { row, parent } = found;
  const KindIcon = kindIcons[row.kind] || kindIcons.shell;
  return <div className="canvas-step">
    <div className="canvas-step-head">
      <span className="canvas-kind-icon" data-kind={row.kind}><KindIcon className="size-4" aria-hidden="true" /></span>
      <div className="canvas-step-title">
        <p className="field-label">From {row.from}</p>
        <p className="canvas-step-fixed mono">{row.name}</p>
      </div>
      <Button type="button" variant="ghost" size="icon" aria-label="Close" onClick={() => onSelect(null)}><X className="size-3.5" aria-hidden="true" /></Button>
    </div>
    <p className="canvas-base-summary">{summary(row)}</p>
    {problems.length > 0 && <ul className="canvas-step-problems" role="alert">{problems.map(problem => <li key={problem}>{problem}</li>)}</ul>}
    {parent
      ? <p className="field-hint">Part of <strong>{parent.name}</strong>, which comes from {row.from}. Select {parent.name} to change it.</p>
      : row.change
      ? <>
        <p className="field-hint">What you set here changes {row.from}'s step. The rest stays as {row.from} has it.</p>
        <StepFields step={row.change} index={0} update={update} agents={agents} files={files} pipelines={pipelines} base={base} extending canvas onIf={onIf} hasIf={hasIf(row)} disabled={disabled} />
      </>
      : <p className="field-hint">It runs here in every job, as {row.from} has it. Wire your own steps before or after it, or change some of its settings for this pipeline.</p>}
    {!parent && <div className="canvas-step-actions">
      {row.change
        ? <Button type="button" variant="outline" size="sm" className="canvas-delete" onClick={onUndo} disabled={disabled}><Undo2 className="size-3.5" aria-hidden="true" />Undo change</Button>
        : <Button type="button" variant="outline" size="sm" onClick={onChangeStep} disabled={disabled}><Pencil className="size-3.5" aria-hidden="true" />Change this step</Button>}
    </div>}
  </div>;
}

// ConditionInspector edits an If: the condition its step runs under.
function ConditionInspector({ found, problems, update, onRemove, onSelect, onChangeStep, disabled }) {
  const { row } = found;
  const condition = conditionOf(row) || { text: "" };
  const base = row.locked && !row.change;
  const step = <button type="button" className="link-button mono" onClick={() => onSelect(row.key)}>{row.name || "the step"}</button>;
  return <div className="canvas-step">
    <div className="canvas-step-head">
      <span className="canvas-kind-icon" data-kind="if"><Split className="size-4" aria-hidden="true" /></span>
      <div className="canvas-step-title">
        <p className="field-label">If</p>
        <p className="canvas-if-for">Decides whether {step} runs</p>
      </div>
      <Button type="button" variant="ghost" size="icon" aria-label="Close" onClick={() => onSelect(null)}><X className="size-3.5" aria-hidden="true" /></Button>
    </div>
    {base
      ? <>
        <p className="canvas-base-summary mono">{condition.text}</p>
        <p className="field-hint">The condition comes from {row.from}. Change the step to change it for this pipeline.</p>
      </>
      : <div>
        <label className="field-label" htmlFor="canvas-if-condition">Run {row.name || "the step"} only if</label>
        <textarea id="canvas-if-condition" className="field-control mono canvas-if-input" rows={Math.min(5, Math.max(2, Math.ceil(condition.text.length / 38)))} value={condition.text} onChange={event => update({ condition: event.target.value.replace(/\n/g, " "), conditionOpen: true, clearCondition: false })} placeholder="steps.plan.outputs.mode == 'full'" disabled={disabled} spellCheck={false} autoFocus={!condition.text} />
        {condition.inherited && <p className="field-hint">As {row.from} has it. What you write here takes its place.</p>}
        <ConditionHint kind={row.kind} />
      </div>}
    {problems.length > 0 && <ul className="canvas-step-problems" role="alert">{problems.map(problem => <li key={problem}>{problem}</li>)}</ul>}
    <ul className="canvas-if-paths">
      <li data-branch="yes"><strong>yes</strong> {row.name || "the step"} runs.</li>
      <li data-branch="no"><strong>no</strong> The job skips it and goes on to the next step. A later step can read <code>steps.{row.name.trim() || "this-step"}.outcome</code>, which is <code>skipped</code>.</li>
    </ul>
    <div className="canvas-step-actions">
      {base
        ? <Button type="button" variant="outline" size="sm" onClick={onChangeStep} disabled={disabled}><Pencil className="size-3.5" aria-hidden="true" />Change this step</Button>
        : <Button type="button" variant="outline" size="sm" className="canvas-delete" onClick={onRemove} disabled={disabled}><Trash2 className="size-3.5" aria-hidden="true" />Remove the If</Button>}
    </div>
  </div>;
}

function SimulateInspector({ found, form, dryRun, scenario, onScenario, inputs, onInputs }) {
  const { preview, nodes, error, blocked } = dryRun;
  if (blocked) return <div className="canvas-help"><h3>Simulate</h3><p className="ticket-meta">Fix the problems in the pipeline to simulate it.</p></div>;
  if (error) return <div className="canvas-help"><h3>Simulate</h3><p className="form-error" role="alert">{error.replace(/^pipeline: /, "")}</p></div>;
  if (!preview) return <div className="canvas-help"><h3>Simulate</h3><p className="ticket-meta"><LoaderCircle className="size-3.5 state-working inline-icon" aria-hidden="true" /> Walking the pipeline…</p></div>;
  if (found && found.row.kind === "block") {
    return <div className="canvas-help"><h3>{found.row.name}</h3><p className="ticket-meta">A block's steps run here as {nodes.filter(node => node.name.startsWith(`${found.row.name.trim()}-`)).map(node => node.name).join(", ") || "its steps"}. Use the list view's Preview to change what each one does.</p></div>;
  }
  const chosen = found ? findNode(nodes, found.row.name.trim()) : null;
  if (chosen) return <StepScenario node={chosen.node} parent={chosen.parent} scenario={scenario} onChange={onScenario} pipeline={preview.pipeline} />;
  return <div className="canvas-help">
    <h3>Simulate a job</h3>
    <p className="ticket-meta">Nothing runs. Each step is painted with what it would do. Click a step to make it fail, stop the run, or write outputs, and see what follows.</p>
    <p className="canvas-sim-end" data-end={preview.end} role="status">{endText(preview)}</p>
    <PreviewInputs form={form} inputs={inputs} onChange={onInputs} />
    <p className="ticket-meta">{readinessText(preview.needs)}{preview.needs.features.length > 0 && <> Needs a runner from this release or later, for {preview.needs.features.join(", ")}.</>}</p>
  </div>;
}

function TerminalNode({ data }) {
  const { node, inBlock, end } = data;
  const start = node.kind === "start";
  return <div className="canvas-terminal" data-kind={node.kind} data-end={end?.end}>
    {start ? <Play className="size-3.5" aria-hidden="true" /> : <Flag className="size-3.5" aria-hidden="true" />}
    <span>{start ? (inBlock ? "Block starts" : "Job starts") : end ? endWord(end) : inBlock ? "Block ends" : "Job ends"}</span>
    {start ? <Handle type="source" position={Position.Bottom} /> : <Handle type="target" position={Position.Top} />}
  </div>;
}

function endWord(end) {
  return { succeeded: "Job succeeds", stopped: "Job stops early", failed: "Job fails" }[end.end] || "Job ends";
}

function StepNode({ data, selected }) {
  const { node, blocks, result, simulating, problems } = data;
  const row = node.row;
  const KindIcon = kindIcons[row.kind] || kindIcons.shell;
  const ResultIcon = result ? resultIcons[result] : null;
  const marks = [
    node.parent && row.condition.trim() && [GitBranch, `Runs only if ${row.condition.trim()}`],
    row.continueOnError === "yes" && [ShieldCheck, "Keeps going if it fails"],
    row.prompt?.trim() && [MessageSquareText, `Has its own prompt: ${row.prompt.trim().split("\n")[0].slice(0, 80)}`],
    row.task.trim() && [FileText, `Works on ${row.task.trim()}`],
    row.hide.trim() && [EyeOff, `Hides ${row.hide.trim().split("\n").join(", ")}`],
    row.image?.trim() && [Container, `Runs in ${row.image.trim()}`],
    row.services?.length > 0 && [Database, `Starts ${row.services.map(service => service.name.trim() || "a service").join(", ")}`],
  ].filter(Boolean);
  return <div className="canvas-node" data-kind={row.kind} data-selected={selected || undefined} data-loose={!node.wired || undefined} data-result={result || undefined} data-inner={node.parent ? true : undefined} data-base={baseState(row)}>
    {!node.parent && <Handle type="target" position={Position.Top} />}
    <span className="canvas-kind-icon" data-kind={row.kind}><KindIcon className="size-3.5" aria-hidden="true" /></span>
    <span className="canvas-node-text">
      <span className="canvas-node-name"><span className="canvas-node-label">{row.name || "unnamed"}</span>{!node.parent && <BaseTag row={row} />}</span>
      <span className="canvas-node-summary">{summary(row, blocks)}</span>
    </span>
    {problems.length > 0 && !simulating
      ? <span className="canvas-node-problem" title={problems.join("\n")}><CircleAlert className="size-3.5" aria-label={`${problems.length} ${problems.length === 1 ? "problem" : "problems"}`} /></span>
      : simulating && ResultIcon
      ? <span className="canvas-node-result" data-result={result} title={resultWords[result]}><ResultIcon className="size-3.5" aria-label={resultWords[result]} /></span>
      : marks.length > 0 && <span className="canvas-node-marks">{marks.map(([MarkIcon, label]) => <span key={label} title={label}><MarkIcon className="size-3" aria-label={label} /></span>)}</span>}
    {!node.parent && <Handle type="source" position={Position.Bottom} />}
  </div>;
}

// baseState says whether a step comes from the base pipeline, and whether
// this pipeline changes it.
function baseState(row) {
  if (!row.from) return undefined;
  return row.restore ? "changed" : "base";
}

function BaseTag({ row }) {
  if (!row.from) return null;
  if (row.restore) return <span className="canvas-node-tag" data-base="changed" title={`Changes ${row.from}'s step`}>changed</span>;
  return <span className="canvas-node-tag" data-base="base" title={`From ${row.from}`}><Lock className="size-2.5" aria-label={`From ${row.from}`} /></span>;
}

function ContainerNode({ data, selected }) {
  const { node, result, simulating, onAdd, problems } = data;
  const row = node.row;
  const KindIcon = kindIcons[row.kind];
  const ResultIcon = result ? resultIcons[result] : null;
  const full = !room(row);
  return <div className="canvas-container" data-kind={row.kind} data-selected={selected || undefined} data-loose={!node.wired || undefined} data-result={result || undefined} data-base={baseState(row)}>
    <Handle type="target" position={Position.Top} />
    <div className="canvas-container-head">
      <span className="canvas-kind-icon" data-kind={row.kind}><KindIcon className="size-3.5" aria-hidden="true" /></span>
      <span className="canvas-node-text">
        <span className="canvas-node-name"><span className="canvas-node-label">{row.name || "unnamed"}</span><BaseTag row={row} /></span>
        <span className="canvas-node-summary">{summary(row)}</span>
      </span>
      {simulating && ResultIcon && <span className="canvas-node-result" data-result={result}><ResultIcon className="size-3.5" aria-label={resultWords[result]} /></span>}
      {!simulating && problems.length > 0 && <span className="canvas-node-problem" title={problems.join("\n")}><CircleAlert className="size-3.5" aria-label={`${problems.length} ${problems.length === 1 ? "problem" : "problems"}`} /></span>}
    </div>
    {!simulating && !row.locked && <button type="button" className="canvas-container-add nodrag" onClick={event => { event.stopPropagation(); onAdd("agent"); }} disabled={full} title={full ? "Full" : undefined}>
      <Plus className="size-3" aria-hidden="true" />{row.kind === "loop" ? "Add a step" : "Add a branch"}
    </button>}
    <Handle type="source" position={Position.Bottom} />
  </div>;
}

// ConditionNode is an If: the job goes down to its step when the condition
// holds, and along the dashed wire past it when it does not.
function ConditionNode({ data, selected }) {
  const { node, result, simulating, problems } = data;
  const condition = conditionOf(node.row) || { text: "" };
  const base = node.row.locked && !node.row.change;
  return <div className="canvas-if" data-kind="if" data-selected={selected || undefined} data-open={!condition.text || undefined} data-result={result || undefined} data-base={base ? "base" : undefined} title={condition.text ? `If ${condition.text}` : "Write the condition"}>
    <Handle type="target" position={Position.Top} isConnectable={false} />
    <span className="canvas-if-mark"><Split className="size-3.5" aria-hidden="true" /></span>
    <span className="canvas-if-word">If</span>
    <code className="canvas-if-text">{condition.text || "write a condition"}</code>
    {base && <Lock className="size-2.5 canvas-if-lock" aria-label={`From ${node.row.from}`} />}
    {!simulating && problems.length > 0 && <CircleAlert className="size-3.5 canvas-if-problem" aria-label={problems.join(" ")} />}
    {simulating && result && <span className="canvas-if-result" data-result={result}>{result}</span>}
    <Handle type="source" id="yes" position={Position.Bottom} isConnectable={false} />
    <Handle type="source" id="no" position={Position.Right} isConnectable={false} />
  </div>;
}

// BranchEdge is a wire out of an If: yes, down to its step, or no, around
// the step to the one after.
function BranchEdge({ id, sourceX, sourceY, targetX, targetY, markerEnd, data }) {
  const no = data.wire.branch === "no";
  let path;
  let label;
  if (no) {
    const side = Math.max(sourceX + 24, sourceX - ifWidth / 2 + data.clear);
    path = `M ${sourceX},${sourceY} H ${side} V ${targetY - 18} H ${targetX} V ${targetY}`;
    label = { x: sourceX + 14, y: sourceY - 9 };
  } else {
    [path] = getSmoothStepPath({ sourceX, sourceY, targetX, targetY, sourcePosition: Position.Bottom, targetPosition: Position.Top, borderRadius: 10 });
    label = { x: sourceX + 16, y: sourceY + 10 };
  }
  return <>
    <BaseEdge id={id} path={path} markerEnd={markerEnd} className={no ? "canvas-edge-no" : "canvas-edge-yes"} />
    <EdgeLabelRenderer>
      <span className="canvas-edge-label nodrag nopan" data-branch={data.wire.branch} style={{ transform: `translate(-50%, -50%) translate(${label.x}px, ${label.y}px)` }}>{no ? "no" : "yes"}</span>
    </EdgeLabelRenderer>
  </>;
}

function InsertEdge({ id, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, markerEnd, data, selected }) {
  const [path, labelX, labelY] = getSmoothStepPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, borderRadius: 10 });
  const [open, setOpen] = useState(false);
  const kinds = data.inLoop ? loopStepKinds : withIf(stepKinds.filter(([kind]) => kind !== "block" || !data.inBlock));
  return <>
    <BaseEdge id={id} path={path} markerEnd={markerEnd} className={selected ? "canvas-edge-selected" : undefined} />
    {!data.disabled && <EdgeLabelRenderer>
      <div className="canvas-edge-add nodrag nopan" style={{ transform: `translate(-50%, -50%) translate(${labelX}px, ${labelY}px)` }}>
        <button type="button" aria-label={`Add a step here, after ${data.wire.after === startId ? "the start" : "this step"}`} aria-expanded={open} onClick={() => setOpen(value => !value)}><Plus className="size-3" aria-hidden="true" /></button>
        {open && <div className="canvas-edge-menu" role="menu" onMouseLeave={() => setOpen(false)}>
          {kinds.map(([kind, label]) => {
            const KindIcon = kindIcons[kind];
            return <button key={kind} type="button" role="menuitem" onClick={() => { setOpen(false); data.onInsert(kind); }}><KindIcon className="size-3.5" aria-hidden="true" />{kind === "group" ? "Parallel" : label}</button>;
          })}
        </div>}
      </div>
    </EdgeLabelRenderer>}
  </>;
}

const nodeTypes = { terminal: TerminalNode, step: StepNode, container: ContainerNode, condition: ConditionNode };
const edgeTypes = { insert: InsertEdge, branch: BranchEdge };

