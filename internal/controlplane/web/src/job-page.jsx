import React, { Fragment, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { ArrowLeft, ArrowUpRight, Ban, Check, CircleCheck, ChevronRight, CircleAlert, CircleDashed, CirclePause, Copy, Download, LoaderCircle, MessageCircleQuestion, Minus, Pause, Play, Repeat, RotateCcw, Send, ShieldAlert, ShieldCheck, Trash2, X, Zap } from "lucide-react";
import { copyText } from "@/lib/clipboard";
import { api, SignedOutError } from "./api.js";
import { AgentBadges } from "./agent-badge.jsx";
import { harnessList, labelList, listOf, waitingForRunner } from "./agents.js";
import { State, relativeTime, useNow } from "./display.jsx";
import { blockerLink, blockerStateLabel, failureReason, formatDuration, formatWaitsOn, isFinished, jobState, linkParts, mergeGate, noPullRequest, prLink, prState, sourceLink, sourceLinkText, stateLabels, parseWaitsOn, waitedOnce } from "./jobs.js";
import { HoldBadge } from "./hold-badge.jsx";
import { PRFixBadge } from "./pr-fix-badge.jsx";
import { RiskBadge } from "./risk-badge.jsx";
import { projectsHref } from "./projects.js";
import { jobHref, projectHref } from "./routes.js";
import { Source } from "./source-mark.jsx";
import { executionDuration, gateDecisionNote, groupExecutions, latestAction, noStepsNote, pipeline, pollEvents, runHold, runSpend, spend, spendTitle, stepKey, stepTime, steps, stitchExecution } from "./step-log.js";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { teamName } from "./teams.js";

const pollMillis = 2000;
const eventPage = 128;

// useProject loads the project a job belongs to: its name once loaded, and
// whether it has been deleted.
function useProject(id) {
  const [project, setProject] = useState({ id, name: "", gone: false });
  useEffect(() => {
    if (!id) return undefined;
    let cancelled = false;
    api(`/api/v1/projects/${encodeURIComponent(id)}`)
      .then(found => { if (!cancelled) setProject({ id, name: found.name, gone: false }); })
      .catch(failure => { if (!cancelled && failure.status === 404) setProject({ id, name: "", gone: true }); });
    return () => { cancelled = true; };
  }, [id]);
  return project.id === id ? project : { id, name: "", gone: false };
}

// useTeamName names the job's team, once the teams the viewer knows load.
// Until then, or when the team is gone, it is empty.
function useTeamName(id) {
  const [teams, setTeams] = useState([]);
  useEffect(() => {
    if (!id) return undefined;
    let cancelled = false;
    api("/api/v1/me/teams")
      .then(found => { if (!cancelled) setTeams(found?.teams || []); })
      .catch(() => {});
    return () => { cancelled = true; };
  }, [id]);
  return teamName(id, teams);
}

// ProjectLink names the project a job belongs to and links to it. It shows the
// project's ID until the name loads, and stays plain text once the project is
// deleted.
function ProjectLink({ project }) {
  if (project.gone) return <span title="This project was deleted">{project.id}</span>;
  return <a href={projectHref(project.id)}>{project.name || project.id}</a>;
}

// BackLink returns to the job's project, where its jobs are listed, or to
// Projects when the job has none, or its project was deleted.
function BackLink({ project }) {
  const home = project?.id && !project.gone;
  return <a className="back-link" href={home ? projectHref(project.id) : projectsHref}>
    <ArrowLeft className="size-3.5" aria-hidden="true" />{home ? project.name || "Project" : "Projects"}
  </a>;
}

// PullRequest links the job's pull request and says whether it is open,
// merged or closed, and since when.
function PullRequest({ ticket, link }) {
  const state = prState(ticket);
  return <span className="job-pr-value">
    <a href={link} target="_blank" rel="noreferrer">#{ticket.pr_number}</a>
    {state && <> · {state}{ticket.pr_state_at && <> <time dateTime={ticket.pr_state_at}>{relativeTime(ticket.pr_state_at)}</time></>}</>}
  </span>;
}

// useRunsEvents reads events for every run in one logical execution, preserving
// already-loaded pre-gate logs when a continuation run starts and doing one
// final fetch when a live run finishes.
export function useRunsEvents(runs = [], onSignedOut) {
  const [byRun, setByRun] = useState({});
  const stateRef = useRef(new Map());
  const cursorsRef = useRef(new Map());
  const onSignedOutRef = useRef(onSignedOut);
  onSignedOutRef.current = onSignedOut;
  const runsKey = runs.map(run => `${run.id}:${pollEvents(run) ? 1 : 0}`).join("|");

  useEffect(() => {
    const active = new Map(runs.map(run => [run.id, pollEvents(run)]));
    for (const [id, entry] of stateRef.current.entries()) {
      if (!active.has(id) || entry.live !== active.get(id)) {
        entry.stop();
        stateRef.current.delete(id);
      }
      if (!active.has(id)) {
        cursorsRef.current.delete(id);
      }
    }

    for (const run of runs) {
      if (stateRef.current.has(run.id)) continue;
      const runID = run.id;
      const live = pollEvents(run);
      let stopped = false;
      let cursor = cursorsRef.current.get(runID) || 0;
      let timer;
      const controller = new AbortController();
      const entry = {
        live,
        stop: () => { stopped = true; window.clearTimeout(timer); controller.abort(); },
      };
      stateRef.current.set(runID, entry);

      async function poll() {
        let retry = false;
        try {
          let more = true;
          while (more && !stopped) {
            const page = await api(`/api/v1/runs/${encodeURIComponent(runID)}/events?after=${cursor}`, { signal: controller.signal });
            if (stopped) return;
            cursor = page.cursor;
            cursorsRef.current.set(runID, cursor);
            setByRun(previous => {
              const prior = previous[runID] || { events: [], error: "", loaded: false };
              return {
                ...previous,
                [runID]: { events: [...prior.events, ...page.events], error: "", loaded: true },
              };
            });
            more = page.events.length === eventPage;
          }
        } catch (failure) {
          if (stopped || failure?.name === "AbortError") return;
          if (failure instanceof SignedOutError) {
            onSignedOutRef.current?.();
            return;
          }
          retry = true;
          setByRun(previous => {
            const prior = previous[runID] || { events: [], error: "", loaded: false };
            return { ...previous, [runID]: { ...prior, error: failure.message } };
          });
        }
        if (!stopped && (retry || live)) timer = window.setTimeout(poll, pollMillis);
      }
      poll();
    }
  }, [runsKey]);

  useEffect(() => () => {
    for (const entry of stateRef.current.values()) entry.stop();
    stateRef.current.clear();
  }, []);

  const eventsByRun = {};
  let error = "";
  let loaded = runs.length > 0;
  for (const run of runs) {
    const snap = byRun[run.id];
    eventsByRun[run.id] = snap?.events || [];
    if (snap?.error) error = snap.error;
    if (!snap?.loaded) loaded = false;
  }
  return { eventsByRun, error, loaded };
}

const stepIcons = {
  succeeded: [Check, "text-success"],
  approved: [Check, "text-success"],
  held: [CircleAlert, "text-warning"],
  waiting: [CirclePause, "text-warning"],
  paused: [Pause, "text-warning"],
  running: [LoaderCircle, "text-info state-working"],
  failed: [CircleAlert, "text-danger"],
  denied: [X, "text-danger"],
  timed_out: [CircleAlert, "text-danger"],
  cancelled: [Minus, "text-muted-foreground"],
  skipped: [Minus, "text-faint"],
  pending: [CircleDashed, "text-faint"],
  unknown: [Minus, "text-faint"],
};

// stepLook is a step's icon and tone. A step that failed but let the run go
// on (continue_on_error) is a warning, not a failure.
function stepLook(step) {
  if (step.outcome === "continued") return [CircleAlert, "text-warning"];
  return stepIcons[step.state] || stepIcons.unknown;
}

// stepOutputs lists what a step wrote to $MACHINIST_OUTPUT, by name.
function stepOutputs(step) {
  return Object.entries(step.outputs || {}).sort(([a], [b]) => a.localeCompare(b));
}

const stateWords = { succeeded: "Passed", approved: "Approved", held: "Held", waiting: "Waiting", paused: "Paused", running: "Running", failed: "Failed", denied: "Denied", timed_out: "Timed out", cancelled: "Cancelled", skipped: "Skipped", pending: "Pending", unknown: "" };

function stepStatusText(step, now, fallbackToWord = false) {
  if (step.state === "approved") return "Approved";
  if (step.state === "denied") return "Denied";
  if (step.state === "held") return "Held";
  if (step.state === "waiting") return "Waiting";
  if (step.state === "paused") return "Paused";
  if (step.state === "pending") return "Pending";
  if (step.state === "skipped") return step.outcome === "resumed" ? "Resumed" : step.outcome === "stopped" ? "Stopped" : "Skipped";
  if (step.state === "timed_out") return stepTime(step, now) || "Timed out";
  if (step.state === "cancelled") return stepTime(step, now) || "Cancelled";
  const timed = stepTime(step, now);
  return timed || (fallbackToWord ? stateWords[step.state] || "" : "");
}

// Pipeline draws the pipeline's steps left to right, joined in the order they
// run. Each node shows how far the latest attempt got. Choosing one opens its
// output below.
// A group shows as one box whose branches are stacked inside it, since they
// run at the same time. A loop shows the same way, with its steps as they
// last ran and how many times round it has gone.
function Pipeline({ nodes, onChoose, now = Date.now(), compact = false, ariaLabel = "Pipeline" }) {
  const node = step => {
    const [Icon, tone] = stepLook(step);
    const empty = !onChoose || (!step.output && !step.error && stepOutputs(step).length === 0);
    const meta = stepStatusText(step, now, true);
    return <button key={step.name} type="button" className="pipeline-node" data-state={step.state} disabled={empty} onClick={onChoose ? () => onChoose(stepKey(step)) : undefined} aria-label={`${step.name}: ${stateWords[step.state] || step.state}${step.detail ? `. ${step.detail}` : ""}`} title={step.detail || undefined}>
      <Icon className={`size-4 shrink-0 ${tone}`} aria-hidden="true" />
      <span className="pipeline-name">{step.name}</span>
      <span className="pipeline-meta">{meta}</span>
      {!compact && <AgentBadges agents={step.agents} step={step.name} compact className="pipeline-agents" />}
    </button>;
  };
  const top = nodes.filter(step => !step.group);
  return <section className={compact ? "pipeline pipeline-compact" : "pipeline"} aria-label={ariaLabel}>
    <ol>{top.map((step, index) => {
      const branches = nodes.filter(other => other.group === step.name);
      const [Icon, tone] = stepLook(step);
      const loop = step.kind === "loop";
      const round = Math.max(0, ...branches.map(branch => branch.iteration || 0));
      const what = loop ? `loop of ${branches.length} ${branches.length === 1 ? "step" : "steps"}${round ? `, round ${round}` : ""}` : `${branches.length} branches side by side`;
      return <li key={step.name} data-state={step.state}>
        {index > 0 && <span className="pipeline-edge" aria-hidden="true" />}
        {branches.length > 0
          ? <div className="pipeline-group" data-kind={loop ? "loop" : "group"} role="group" aria-label={`${step.name}: ${what}, ${stateWords[step.state] || step.state}`} title={step.detail || undefined}>
            <span className="pipeline-group-name">
              <Icon className={`size-3.5 shrink-0 ${tone}`} aria-hidden="true" />{step.name}
              {loop && <span className="pipeline-round"><Repeat className="size-3" aria-hidden="true" />{round ? `round ${round}` : "loop"}</span>}
              <span className="pipeline-meta">{stepStatusText(step, now, true)}</span>
            </span>
            {branches.map(node)}
          </div>
          : node(step)}
      </li>;
    })}</ol>
  </section>;
}

// The output pane follows new lines while the reader is at its end.
function StepOutput({ text }) {
  const pane = useRef(null);
  const following = useRef(true);
  useLayoutEffect(() => {
    if (pane.current && following.current) pane.current.scrollTop = pane.current.scrollHeight;
  }, [text]);
  const scrolled = () => {
    const node = pane.current;
    following.current = node.scrollHeight - node.scrollTop - node.clientHeight < 24;
  };
  return <pre ref={pane} className="step-output" onScroll={scrolled}>{text}</pre>;
}

// WorkspaceRestore tucks behind-the-scenes checkpoint restore (resumed checkout)
// output into a collapsed detail/note below the approved gate, only
// auto-expanding if the restore itself fails.
function WorkspaceRestore({ restore, now }) {
  const failed = restore.state === "failed" || restore.state === "timed_out";
  const running = restore.state === "running";
  const [open, setOpen] = useState(failed);
  useEffect(() => { if (failed) setOpen(true); }, [failed]);
  const hasOutput = Boolean(restore.output || restore.error);
  const duration = stepTime(restore, now);
  const label = failed
    ? `Workspace restore failed${restore.runner ? ` on ${restore.runner}` : ""}`
    : running
      ? `Restoring workspace${restore.runner ? ` on ${restore.runner}` : ""}`
      : `Workspace restored${restore.runner ? ` on ${restore.runner}` : ""}`;
  const [Icon, tone] = failed
    ? [CircleAlert, "text-danger"]
    : running
      ? [LoaderCircle, "text-info state-working"]
      : [Check, "text-muted-foreground"];

  if (!hasOutput) {
    return <div className="step-restore step-restore-note" data-state={restore.state}>
      <Icon className={`size-3.5 shrink-0 ${tone}`} aria-hidden="true" />
      <span className="step-restore-label">{label}</span>
      {duration && <span className="step-restore-time">{duration}</span>}
    </div>;
  }

  return <details className="step-restore" data-state={restore.state} open={open}>
    <summary className="step-restore-summary" onClick={event => { event.preventDefault(); setOpen(value => !value); }}>
      <ChevronRight className="step-restore-chevron size-3.5 shrink-0" aria-hidden="true" />
      <Icon className={`size-3.5 shrink-0 ${tone}`} aria-hidden="true" />
      <span className="step-restore-label">{label}</span>
      {restore.error && <span className="step-restore-error">{restore.error}</span>}
      {duration && <span className="step-restore-time">{duration}</span>}
    </summary>
    {open && <StepOutput text={restore.output || restore.error} />}
  </details>;
}

function StepOutputSkeleton() {
  return <div className="step-output-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Loading step output</span>
    <span className="skeleton skeleton-code-line" style={{ width: "68%" }} aria-hidden="true" />
    <span className="skeleton skeleton-code-line" style={{ width: "84%" }} aria-hidden="true" />
    <span className="skeleton skeleton-code-line" style={{ width: "52%" }} aria-hidden="true" />
  </div>;
}

const stepSkeletonWidths = ["78px", "96px", "68px", "88px", "74px"];

function StepListSkeleton({ count = 3, standalone = true }) {
  const rows = Array.from({ length: count }, (_, index) => (
    <div key={index} className="skeleton-step-row" aria-hidden="true">
      <span className="skeleton skeleton-dot" />
      <span className="skeleton skeleton-title" style={{ width: stepSkeletonWidths[index % stepSkeletonWidths.length] }} />
      <span />
      <span className="skeleton skeleton-meta" style={{ width: "44px" }} />
      <span className="skeleton skeleton-dot" />
    </div>
  ));
  if (!standalone) return <div className="steps" aria-hidden="true">{rows}</div>;
  return <div className="steps steps-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Loading steps</span>
    {rows}
  </div>;
}

function JobDetailSkeleton() {
  return <div className="page-skeleton job-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Loading job</span>
    <div className="job-head" aria-hidden="true">
      <div className="job-head-title">
        <span className="skeleton skeleton-page-title" style={{ width: "320px", maxWidth: "70%" }} />
        <span className="skeleton skeleton-meta" style={{ width: "160px" }} />
      </div>
      <div className="job-actions">
        <span className="skeleton skeleton-pill" style={{ width: "78px" }} />
        <span className="skeleton skeleton-button-sm" style={{ width: "84px" }} />
      </div>
    </div>
    <dl className="job-facts" aria-hidden="true">
      {[["48px", "88px"], ["68px", "124px"], ["44px", "72px"], ["72px", "96px"], ["64px", "76px"], ["52px", "82px"]].map(([dtWidth, ddWidth], index) => (
        <div key={index}>
          <dt><span className="skeleton skeleton-meta" style={{ width: dtWidth }} /></dt>
          <dd><span className="skeleton skeleton-title" style={{ width: ddWidth }} /></dd>
        </div>
      ))}
    </dl>
    <div className="run" aria-hidden="true">
      <div className="run-head">
        <span className="skeleton skeleton-heading" style={{ width: "84px" }} />
        <span className="skeleton skeleton-meta" style={{ width: "128px" }} />
        <span className="skeleton skeleton-meta" style={{ width: "54px" }} />
      </div>
      <div className="pipeline">
        <div className="skeleton-pipeline-nodes">
          {[0, 1, 2, 3].map(stepIndex => <Fragment key={stepIndex}>
            {stepIndex > 0 && <span className="pipeline-edge" />}
            <div className="skeleton-pipeline-node">
              <span className="skeleton skeleton-title" style={{ width: stepIndex % 2 === 0 ? "68px" : "84px" }} />
              <span className="skeleton skeleton-meta" style={{ width: "52px" }} />
            </div>
          </Fragment>)}
        </div>
      </div>
      <StepListSkeleton count={4} standalone={false} />
    </div>
  </div>;
}

function Step({ step, chosen, now, eventsLoaded = true }) {
  const [Icon, tone] = stepLook(step);
  const outputs = stepOutputs(step);
  const empty = !step.output && !step.error && outputs.length === 0;
  const [open, setOpen] = useState(step.state === "failed" || step.state === "running");
  const item = useRef(null);
  useEffect(() => { if (step.state === "failed" || step.state === "running") setOpen(true); }, [step.state]);
  useEffect(() => {
    if (!chosen) return;
    setOpen(true);
    item.current?.scrollIntoView?.({ block: "nearest", behavior: "smooth" });
  }, [chosen]);
  const note = gateDecisionNote(step) || step.detail;
  const loadingOutput = open && empty && !eventsLoaded && (step.state === "running" || step.state === "failed");
  return <li ref={item} className={step.group ? "step step-branch" : "step"} data-state={step.state} data-outcome={step.outcome || undefined}>
    <button type="button" className="step-row" aria-expanded={open} disabled={empty} onClick={() => setOpen(value => !value)}>
      <Icon className={`size-4 shrink-0 ${tone}`} aria-hidden="true" />
      <span className="step-name">{step.name}{step.iteration > 0 && <span className="step-round" aria-label={`, round ${step.iteration}`}>#{step.iteration}</span>}</span>
      {step.error
        ? <span className="step-error" title={step.detail || undefined}>{step.error}</span>
        : note
          ? <span className="step-note" title={note}>{note}</span>
          : <span className="step-error" />}
      <span className="step-spend" title={spendTitle(step.cost_unknown)}>{spend(step)}</span>
      <span className="step-time">{stepStatusText(step, now, false)}</span>
      <ChevronRight className="step-chevron size-4" aria-hidden="true" />
    </button>
    {open && outputs.length > 0 && <dl className="step-outputs" aria-label={`Outputs of ${step.name}`}>
      {outputs.map(([name, value]) => <div key={name}><dt>{name}</dt><dd>{value || <span className="step-outputs-empty">empty</span>}</dd></div>)}
    </dl>}
    {open && (step.output || step.error) && <StepOutput text={step.output || step.error} />}
    {loadingOutput && <StepOutputSkeleton />}
    {step.restore && <WorkspaceRestore restore={step.restore} now={now} />}
  </li>;
}

// When the merge gate holds a pull request for human review (needs_you), the
// merge step exited 0 by leaving the PR open rather than merging it. Marking
// that step as held avoids showing a misleading green checkmark on merge while
// keeping auto-merging PRs waiting on CI (waiting_for_ci) unheld.
function markHeldMerge(list, held) {
  if (!held) return list;
  return list.map(step => step.name === "merge" && step.state === "succeeded" ? { ...step, state: "held" } : step);
}

// actingAs says whom a run acted as, when a teammate's runner took the job
// and ran it with its owner's accounts.
function actingAs(run, acting) {
  if (!run.acting_user_id) return "";
  return ` as ${acting[run.acting_user_id] || "its owner"}`;
}

function Run({ runs, number, presetSteps, waitingFor, waitingForLabels = [], waitingForImages = [], held = false, ticket = null, entries = [], isLatest = false, nextExecutionStartedAt = "", acting = {}, onSignedOut }) {
  const { eventsByRun, error, loaded } = useRunsEvents(runs, onSignedOut);
  const stitched = stitchExecution(runs, eventsByRun, { ticket, entries, isLatest, nextExecutionStartedAt });
  const list = markHeldMerge(stitched.list, held);
  const firstRun = runs[0];
  const lastRun = runs[runs.length - 1];
  const now = useNow(stitched.status === "running");
  const current = stitched.status === "running" ? list.find(step => step.state === "running") : null;
  const pausing = lastRun.status === "running" && lastRun.pause_requested && !lastRun.cancel_requested;
  const action = current ? latestAction(current.output) : "";
  const nodes = presetSteps ? markHeldMerge(pipeline(presetSteps, list, stitched.status), held) : [];
  const allStages = runs.flatMap(run => run.stages || []);
  const duration = executionDuration(runs, now);
  const patchRun = [...runs].reverse().find(run => run.patch);
  const statusText = stitched.status === "queued"
    ? waitingForRunner(waitingFor, waitingForLabels, waitingForImages)
    : stitched.status === "denied"
      ? "denied"
      : stitched.status === "timed_out"
        ? "timed out"
        : stitched.status === "cancelled" || stitched.status === "paused"
          ? stitched.status
          : `${stitched.status.replaceAll("_", " ")} on ${lastRun.runner || "a runner"}${actingAs(lastRun, acting)}`;
  // chosen counts each choice, so choosing the same step twice still opens it.
  const [chosen, setChosen] = useState({ name: "", times: 0 });
  const choose = name => setChosen(previous => ({ name, times: previous.times + 1 }));
  return <section className="run" aria-label={`Attempt ${number}`}>
    <div className="run-head">
      <h2>Attempt {number}</h2>
      <span>{statusText}</span>
      {stitched.status === "succeeded" && <HoldBadge reason={runHold(allStages)} />}
      {firstRun.resume_from_step && <span>resumed from {firstRun.resume_from_step}</span>}
      {duration && <span>{duration}</span>}
      {runSpend(allStages) && <span title={spendTitle(allStages.some(stage => stage.cost_unknown))}>{runSpend(allStages)}</span>}
    </div>
    {patchRun && <p className="run-patch">
      <a href={`/api/v1/runs/${encodeURIComponent(patchRun.id)}/patch`} download><Download className="size-3.5" aria-hidden="true" />Download the change as a patch</a>
      <span>This attempt could not push its work. Apply it with <code>git am</code>.</span>
    </p>}
    {pausing && <p className="run-pausing" role="status"><Pause className="size-3.5" aria-hidden="true" />Pausing: the job stops once {current ? <code>{current.name}</code> : "this step"} finishes.</p>}
    {current
      ? <p className="run-now" aria-live="polite"><span className="run-now-step">{current.name}</span>{action || "Working"}</p>
      : stitched.activeRestore && <p className="run-now" aria-live="polite"><span className="run-now-step">restore</span>Restoring workspace</p>}
    {error && <ErrorBanner message={error} />}
    {nodes.length > 0 && <Pipeline nodes={nodes} onChoose={choose} now={now} />}
    {stitched.orphanRestores?.map(restore => <WorkspaceRestore key={restore.run_id} restore={restore} now={now} />)}
    {list.length > 0
      ? <ol className="steps">{list.map(step => <Step key={stepKey(step)} step={step} chosen={chosen.name === stepKey(step) ? chosen.times : 0} now={now} eventsLoaded={loaded} />)}</ol>
      : (!loaded && stitched.status !== "queued")
        ? (!error && <StepListSkeleton count={Math.max(2, Math.min(presetSteps?.length || 3, 5))} />)
        : <p className="page-note">{noStepsNote(stitched.status, loaded)}</p>}
  </section>;
}

// Linked shows text with its web links made into links.
function Linked({ text }) {
  return linkParts(text).map((part, index) => part.href
    ? <a key={index} href={part.href} target="_blank" rel="noreferrer">{part.href}</a>
    : <Fragment key={index}>{part.text}</Fragment>);
}

function History({ entries }) {
  const shown = entries.filter(entry => entry.kind !== "request");
  if (!shown.length) return null;
  return <section className="panel history" aria-labelledby="job-history">
    <h2 id="job-history" className="label">History</h2>
    <ol>{shown.map(entry => <li key={entry.id}>
      <div className="history-meta"><strong>{entry.author}</strong><time dateTime={entry.created_at}>{relativeTime(entry.created_at)}</time></div>
      <p>{entry.body}</p>
    </li>)}</ol>
  </section>;
}

// stoppedStates are the states a run's stage stops in that it can be retried
// from: it failed, ran out of time, was cancelled, or waited at a gate.
const stoppedStates = new Set(["failed", "timed_out", "cancelled", "waiting"]);

// checkpointRun is the run a retry would resume from: the latest one, unless
// it was cancelled before it started, when it is the one before.
export function checkpointRun(runs = []) {
  return runs.findLast(run => !(run.status === "cancelled" && !run.started_at));
}

// resumableStep returns the step a failed or cancelled job can be retried
// from, when its latest run stopped past checkout and saved a workspace
// checkpoint.
export function resumableStep(state, latestRun, presetSteps = []) {
  if ((state !== "failed" && state !== "cancelled") || !latestRun || !latestRun.checkpoint) return "";
  const stages = latestRun.stages || [];
  const step = latestRun.failed_step || latestRun.paused_step || stages.find(stage => stoppedStates.has(stage.state))?.name || "";
  if (!step || step === "checkout") return "";
  const ordered = presetSteps.length
    ? presetSteps.map(entry => typeof entry === "string" ? entry : entry.name)
    : stages.map(stage => stage.name);
  if (ordered.length > 0) {
    const index = ordered.indexOf(step);
    const checkoutIndex = ordered.indexOf("checkout");
    if (index <= 0) return "";
    if (checkoutIndex >= 0 && index <= checkoutIndex) return "";
  }
  return step;
}

// retryOptions lists where a failed or cancelled job can be retried from its
// saved checkpoint, each as { step, label }. A job that stopped in a loop goes
// on the time round it stopped in: from that round's first step, or from the
// step it stopped in. Otherwise it is the step it stopped in, if any.
export function retryOptions(state, latestRun, presetSteps = []) {
  const step = resumableStep(state, latestRun, presetSteps);
  if (!step) return [];
  const loopSteps = presetSteps
    .filter(entry => typeof entry === "object" && entry.group === step)
    .map(entry => entry.name);
  const failed = (latestRun.stages || [])
    .filter(stage => stage.group === step && stoppedStates.has(stage.state) && stage.iteration > 0)
    .at(-1);
  if (loopSteps.length === 0 || !failed || !loopSteps.includes(failed.name)) {
    return [{ step, label: `Retry from ${step}` }];
  }
  const round = failed.iteration;
  const options = [{ step: loopSteps[0], label: `Retry round ${round}` }];
  if (failed.name !== loopSteps[0]) {
    options.push({ step: failed.name, label: `Retry from ${failed.name}, round ${round}` });
  }
  return options;
}

// RunAgain starts the pipeline again from its first step, or resumes from a
// failed step when a saved checkpoint is available.
function RunAgain({ ticketID, retries = [], onDone, onSignedOut }) {
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  async function rerun(step = "") {
    setBusy(step || "full");
    setError("");
    try {
      const options = step ? { method: "POST", body: { from_step: step } } : { method: "POST" };
      await api(`/api/v1/tickets/${encodeURIComponent(ticketID)}/rerun`, options);
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy("");
    }
  }
  return <div className="run-again">
    <div className="run-again-buttons">
      {retries.map((retry, index) => <Button key={retry.step} variant={index === 0 ? "default" : "outline"} size="sm" onClick={() => rerun(retry.step)} disabled={Boolean(busy)} aria-busy={busy === retry.step || undefined}>
        {busy === retry.step ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Play className="size-3.5" aria-hidden="true" />}
        {busy === retry.step ? "Starting" : retry.label}
      </Button>)}
      <Button variant="outline" size="sm" onClick={() => rerun("")} disabled={Boolean(busy)} aria-busy={busy === "full" || undefined}>
        {busy === "full" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <RotateCcw className="size-3.5" aria-hidden="true" />}
        {busy === "full" ? "Starting" : "Run again"}
      </Button>
    </div>
    {error && <p className="form-error" role="alert">{error}</p>}
  </div>;
}

// JobAction is a button that posts one action on a job, such as cancel or
// pause, and says why it failed.
function JobAction({ ticketID, action, label, busyLabel, icon: Icon, variant = "outline", className = "", disabled = false, title, onDone, onSignedOut }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function act() {
    setBusy(true);
    setError("");
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticketID)}/${action}`, { method: "POST" });
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy(false);
    }
  }
  return <div className={`job-action ${action}-job`}>
    <Button variant={variant} size="sm" className={className} onClick={act} disabled={busy || disabled} aria-busy={busy || undefined} title={title}>
      {busy ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Icon className="size-3.5" aria-hidden="true" />}
      {busy ? busyLabel : label}
    </Button>
    {error && <p className="form-error" role="alert">{error}</p>}
  </div>;
}

// CancelJob stops an active or needs_you job.
function CancelJob(props) {
  return <JobAction {...props} action="cancel" label="Cancel" busyLabel="Cancelling" icon={Ban} className="text-danger" />;
}

// PauseJob pauses a queued or running job. A running one finishes the step
// it is on first, so the button says so until it has stopped.
function PauseJob({ pausing, ...props }) {
  return <JobAction
    {...props}
    action="pause"
    label={pausing ? "Pausing" : "Pause"}
    busyLabel="Pausing"
    icon={Pause}
    disabled={pausing}
    title={pausing ? "The job stops once its current step finishes" : "Stop the job before its next step, keeping its work"}
  />;
}

// PausedPanel shows where a paused job stopped, and resumes it from there.
function PausedPanel({ ticket, runs, canRun, onDone, onSignedOut }) {
  const step = [...runs].reverse().find(run => run.status === "paused")?.paused_step || "";
  return <section className="panel gate-panel paused-panel" aria-labelledby="job-paused">
    <div className="gate-panel-head">
      <div className="gate-panel-title">
        <h2 id="job-paused" className="label"><Pause className="size-3.5" aria-hidden="true" />Paused</h2>
        {step && <code className="gate-panel-step">{step}</code>}
      </div>
      <div className="gate-panel-timing"><span>Paused <time dateTime={ticket.updated_at}>{relativeTime(ticket.updated_at)}</time></span></div>
    </div>
    <p className="prose gate-panel-message">
      {step
        ? <>The job stopped before <code>{step}</code> and holds no runner. Resuming runs it from there, with the work done so far, on any runner.</>
        : "The job was paused before its run started. Resuming queues it again."}
    </p>
    {canRun && <div className="gate-panel-buttons">
      <JobAction ticketID={ticket.id} action="resume" label="Resume" busyLabel="Resuming" icon={Play} variant="default" onDone={onDone} onSignedOut={onSignedOut} />
    </div>}
  </section>;
}

// DeleteJob permanently removes an ended or needs_you job after inline
// confirmation, then returns to its project, where its jobs are listed.
function DeleteJob({ ticketID, back, onSignedOut }) {
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function remove() {
    setBusy(true);
    setError("");
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticketID)}`, { method: "DELETE" });
      window.location.hash = back;
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
      setConfirming(false);
    } finally {
      setBusy(false);
    }
  }
  return <div className="delete-job">
    {confirming
      ? <div className="delete-job-confirm">
        <Button type="button" variant="destructive" size="sm" onClick={remove} disabled={busy} aria-busy={busy || undefined}>
          {busy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {busy ? "Deleting" : "Confirm delete"}
        </Button>
        <Button type="button" variant="outline" size="sm" onClick={() => setConfirming(false)} disabled={busy}>Cancel</Button>
      </div>
      : <Button type="button" variant="outline" size="sm" className="text-danger" onClick={() => { setError(""); setConfirming(true); }}><Trash2 className="size-3.5" aria-hidden="true" />Delete</Button>}
    {error && <p className="form-error" role="alert">{error}</p>}
  </div>;
}

// formatCountdown formats the remaining time until a gate timeout expires.
export function formatCountdown(value, now = Date.now()) {
  const time = Date.parse(value);
  if (!Number.isFinite(time)) return "";
  const remaining = time - now;
  if (remaining <= 0) return "Timed out";
  const seconds = Math.ceil(remaining / 1000);
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ${seconds % 60}s`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours}h ${minutes % 60}m`;
  const days = Math.floor(hours / 24);
  const remHours = hours % 24;
  return remHours ? `${days}d ${remHours}h` : `${days}d`;
}

// GateTeams lists the teams a plan's gate waits for: a person of each, or an
// admin, approves it. Each shows who approved for it so far.
export function GateTeams({ teams }) {
  if (!Array.isArray(teams) || teams.length === 0) return null;
  const waiting = teams.filter(team => !team.approved_by).map(team => team.name);
  return <div className="gate-teams">
    <p className="gate-teams-note">
      {waiting.length
        ? `Waits for a person of ${waiting.join(", ")}, or an admin.`
        : "Every team has approved."}
    </p>
    <ul className="gate-teams-list" aria-label="Teams that approve">
      {teams.map(team => <li key={team.team_id} className={team.approved_by ? "gate-team gate-team-approved" : "gate-team"}>
        {team.approved_by ? <Check className="size-3.5 text-success" aria-hidden="true" /> : <CirclePause className="size-3.5" aria-hidden="true" />}
        <span className="gate-team-name">{team.name}</span>
        <span className="gate-team-state">{team.approved_by ? `approved by ${team.approved_by}` : "waiting"}</span>
      </li>)}
    </ul>
  </div>;
}

// AskPanel shows what a job stopped to ask a person, and takes the answer.
// The answer goes into the job's log and runs the job again, as a reply on
// its issue or work item would.
function AskPanel({ ticket, question, canRun, onDone, onSignedOut }) {
  const [answer, setAnswer] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function reply(event) {
    event.preventDefault();
    const message = answer.trim();
    if (!message) return;
    setBusy(true);
    setError("");
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticket.id)}/rerun`, { method: "POST", body: { message } });
      setAnswer("");
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy(false);
    }
  }

  return <section className="panel gate-panel ask-panel" aria-labelledby="job-ask">
    <h2 id="job-ask" className="label"><MessageCircleQuestion className="size-3.5" aria-hidden="true" />Needs your input</h2>
    <p className="prose"><Linked text={question || "The job stopped to ask a person something."} /></p>
    <WaitsOn ticket={ticket} canRun={canRun} onDone={onDone} onSignedOut={onSignedOut} />
    {canRun && <form className="ask-panel-form" onSubmit={reply}>
      <textarea
        className="field-control ask-panel-answer"
        rows={4}
        value={answer}
        onChange={event => setAnswer(event.target.value)}
        onKeyDown={event => { if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) reply(event); }}
        placeholder="Your answer. The job runs again with it."
        aria-label="Your answer"
        disabled={busy}
      />
      <div className="gate-panel-buttons">
        <Button type="submit" variant="default" size="sm" disabled={busy || !answer.trim()} aria-busy={busy || undefined}>
          {busy ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Send className="size-3.5" aria-hidden="true" />}
          {busy ? "Sending" : "Answer and run again"}
        </Button>
      </div>
      {error && <p className="form-error" role="alert">{error}</p>}
    </form>}
  </section>;
}

// WaitsOn shows the issues or work items a job's question waits on, how far
// along each is, and that Machinist runs the job again once all are done. A
// person can name them, change them, or stop the job waiting.
function WaitsOn({ ticket, canRun, onDone, onSignedOut }) {
  const numbers = ticket.waits_on || [];
  const states = ticket.waits_on_state || {};
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function save(next) {
    setBusy(true);
    setError("");
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticket.id)}/waits-on`, { method: "PUT", body: { waits_on: next } });
      setEditing(false);
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy(false);
    }
  }

  function submit(event) {
    event.preventDefault();
    const parsed = parseWaitsOn(text);
    if (parsed.error) {
      setError(parsed.error);
      return;
    }
    save(parsed.numbers);
  }

  function edit() {
    setText(formatWaitsOn(numbers));
    setError("");
    setEditing(true);
  }

  if (editing) {
    return <form className="waits-on-form" onSubmit={submit}>
      <label className="label" htmlFor="waits-on-input">Wait on</label>
      <input
        id="waits-on-input"
        className="field-control waits-on-input"
        value={text}
        onChange={event => setText(event.target.value)}
        placeholder="#16674, #16679"
        disabled={busy}
        autoFocus
      />
      <p className="waits-on-note">Issue or work item numbers. Machinist runs the job again once they are all done. Leave it empty to wait for your answer.</p>
      <div className="gate-panel-buttons">
        <Button type="submit" variant="default" size="sm" disabled={busy} aria-busy={busy || undefined}>
          {busy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {busy ? "Saving" : "Save"}
        </Button>
        <Button type="button" variant="ghost" size="sm" onClick={() => setEditing(false)} disabled={busy}>Cancel</Button>
      </div>
      {error && <p className="form-error" role="alert">{error}</p>}
    </form>;
  }

  if (numbers.length === 0) {
    return canRun ? <div className="waits-on">
      <Button type="button" variant="outline" size="sm" onClick={edit}>Wait on work items</Button>
    </div> : null;
  }

  const once = waitedOnce(ticket);
  return <div className="waits-on">
    <p className="waits-on-note">
      {once
        ? "It ran again once these were done, and asked again, so it waits for your answer."
        : "Machinist runs this job again by itself once these are all done."}
    </p>
    <ul className="waits-on-list" aria-label="Waits on">
      {numbers.map(number => {
        const state = states[String(number)] || "";
        const link = blockerLink(ticket, number);
        return <li key={number} className={state === "done" ? "waits-on-item waits-on-done" : "waits-on-item"}>
          {state === "done" ? <CircleCheck className="size-3.5 text-success" aria-hidden="true" /> : <CircleDashed className="size-3.5" aria-hidden="true" />}
          {link ? <a className="waits-on-number" href={link} target="_blank" rel="noreferrer">#{number}</a> : <span className="waits-on-number">#{number}</span>}
          {blockerStateLabel(state) && <span className="waits-on-state">{blockerStateLabel(state)}</span>}
        </li>;
      })}
    </ul>
    {canRun && <div className="gate-panel-buttons">
      <Button type="button" variant="outline" size="sm" onClick={edit} disabled={busy}>{once ? "Wait on these again" : "Edit"}</Button>
      <Button type="button" variant="ghost" size="sm" onClick={() => save([])} disabled={busy} aria-busy={busy || undefined}>Stop waiting</Button>
    </div>}
    {error && <p className="form-error" role="alert">{error}</p>}
  </div>;
}

// GatePanel shows a waiting job's approval gate, its details in a safe
// scrollable <pre> block, wait/timeout timing, and Approve/Deny controls.
function GatePanel({ ticket, canRun, onDone, onSignedOut }) {
  const gate = ticket.gate || {};
  const now = useNow(Boolean(gate.waiting_since || gate.timeout_at));
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");

  async function decide(action) {
    setBusy(action);
    setError("");
    try {
      const trimmed = reason.trim();
      const options = trimmed ? { method: "POST", body: { reason: trimmed } } : { method: "POST" };
      await api(`/api/v1/tickets/${encodeURIComponent(ticket.id)}/${action}`, options);
      setReason("");
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy("");
    }
  }

  const countdown = gate.timeout_at ? formatCountdown(gate.timeout_at, now) : "";
  return <section className="panel gate-panel" aria-labelledby="job-gate">
    <div className="gate-panel-head">
      <div className="gate-panel-title">
        <h2 id="job-gate" className="label"><CirclePause className="size-3.5" aria-hidden="true" />Gate</h2>
        {gate.step && <code className="gate-panel-step">{gate.step}</code>}
      </div>
      {(gate.waiting_since || countdown) && <div className="gate-panel-timing">
        {gate.waiting_since && <span>Paused <time dateTime={gate.waiting_since}>{relativeTime(gate.waiting_since, now)}</time></span>}
        {countdown && <span className="gate-panel-timeout">{countdown === "Timed out" ? "Timed out" : <>Times out in <time dateTime={gate.timeout_at}>{countdown}</time></>}</span>}
      </div>}
    </div>
    {gate.message && <p className="prose gate-panel-message">{gate.message}</p>}
    <GateTeams teams={gate.team_status} />
    {gate.details && <pre className="gate-details">{gate.details}</pre>}
    {canRun && <div className="gate-panel-controls">
      <input
        type="text"
        className="field-control gate-reason-input"
        value={reason}
        onChange={event => setReason(event.target.value)}
        placeholder="Optional reason"
        aria-label="Reason"
        disabled={Boolean(busy)}
      />
      <div className="gate-panel-buttons">
        <Button type="button" variant="default" size="sm" onClick={() => decide("approve")} disabled={Boolean(busy)} aria-busy={busy === "approve" || undefined}>
          {busy === "approve" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Check className="size-3.5" aria-hidden="true" />}
          {busy === "approve" ? "Approving" : "Approve"}
        </Button>
        <Button type="button" variant="destructive" size="sm" onClick={() => decide("deny")} disabled={Boolean(busy)} aria-busy={busy === "deny" || undefined}>
          {busy === "deny" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <X className="size-3.5" aria-hidden="true" />}
          {busy === "deny" ? "Denying" : "Deny"}
        </Button>
      </div>
    </div>}
    {error && <p className="form-error" role="alert">{error}</p>}
  </section>;
}

// MergeGatePanel shows the merge gate's decision, risk badge, and explanation
// when the ticket carries a persisted merge-gate verdict.
function MergeGatePanel({ ticket }) {
  const gate = mergeGate(ticket);
  if (!gate) return null;
  const approved = gate.decision?.value === "approve";
  const DecisionIcon = approved ? ShieldCheck : ShieldAlert;
  return <section className="panel merge-gate" data-decision={gate.decision?.value || undefined} data-risk={gate.risk?.level || undefined} aria-labelledby="job-merge-gate">
    <div className="merge-gate-head">
      <h2 id="job-merge-gate" className="label">Merge gate</h2>
      <div className="merge-gate-verdict">
        {gate.decision && <span className={`merge-gate-decision${approved ? " merge-gate-decision-approved" : " merge-gate-decision-review"}`}>
          <DecisionIcon className="size-3.5" aria-hidden="true" />
          <span>{gate.decision.label}</span>
        </span>}
        <RiskBadge ticket={ticket} />
      </div>
    </div>
    {gate.reason && <p className="prose merge-gate-reason"><Linked text={gate.reason} /></p>}
  </section>;
}

// ChainedPipelines renders direct downstream child jobs connected directly
// below the parent pipeline, showing each child's pipeline, live state, runner,
// inline step pipeline nodes, concise summary or gate prompt, and a link to
// open the full child job page.
function ChainedPipelines({ children = [], parentTitle = "" }) {
  if (!children.length) return null;
  return <section className="chained-pipelines" aria-labelledby="job-chained">
    <div className="chained-connector" aria-hidden="true" />
    <h2 id="job-chained" className="label chained-heading"><Zap className="size-3.5" aria-hidden="true" />Chained pipelines</h2>
    <ol className="chained-list">{children.map(child => {
      const childState = stateLabels[child.state] ? child.state : jobState(child);
      const childPipeline = child.pipeline || child.preset;
      const childSteps = Array.isArray(child.steps) ? child.steps : [];
      const originLabel = child.trigger_origin === "on_merge"
        ? "on merge"
        : child.trigger_origin
          ? <>from <code>{child.trigger_origin}</code></>
          : null;
      const waitingAtGate = childState === "waiting";
      const distinctTitle = child.title && child.title !== parentTitle ? child.title : "";
      return <li key={child.id} className="chained-card" data-state={childState}>
        <div className="chained-card-head">
          <div className="chained-card-meta">
            {childPipeline && <span className="preset-badge">{childPipeline}</span>}
            <State value={childState} />
            {originLabel && <span className="chained-origin">{originLabel}</span>}
            {child.runner && <span className="chained-runner">on {child.runner}</span>}
          </div>
          <a className="chained-job-link" href={jobHref(child.id)} title={child.title || child.id}>
            <span>Open job</span>
            <ArrowUpRight className="size-3.5" aria-hidden="true" />
          </a>
        </div>
        {distinctTitle && <p className="chained-title">{distinctTitle}</p>}
        {childSteps.length > 0 && <Pipeline nodes={childSteps} compact ariaLabel={`${childPipeline || child.id} pipeline`} />}
        {waitingAtGate && <div className="chained-gate">
          <CirclePause className="size-3.5 shrink-0 text-warning" aria-hidden="true" />
          <span className="chained-gate-text">
            {child.gate_step && <>Waiting at <code>{child.gate_step}</code>{child.gate_message ? " — " : ""}</>}
            {child.gate_message || (!child.gate_step ? "Waiting for approval" : "")}
          </span>
          <a className="chained-gate-link" href={jobHref(child.id)}>Review gate</a>
        </div>}
        {!waitingAtGate && child.summary && <p className={`chained-summary${childState === "failed" ? " chained-summary-failed" : ""}`}>{child.summary}</p>}
      </li>;
    })}</ol>
  </section>;
}

// CopyJobID shows the raw job ID beside a compact button that copies it to the
// clipboard and confirms with brief "Copied" feedback.
function CopyJobID({ jobID }) {
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState("");
  const timerRef = useRef(null);

  useEffect(() => {
    window.clearTimeout(timerRef.current);
    setCopied(false);
    setCopyError("");
  }, [jobID]);

  useEffect(() => () => { window.clearTimeout(timerRef.current); }, []);

  async function handleCopy() {
    setCopyError("");
    try {
      await copyText(jobID);
      setCopied(true);
      window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
      setCopyError("Could not copy job ID");
    }
  }

  return <div className="job-id-row">
    <code className="job-id-value">{jobID}</code>
    <button
      type="button"
      className={`job-id-copy${copied ? " job-id-copy-copied" : ""}`}
      onClick={handleCopy}
      aria-label={copied ? `Copied job ID ${jobID}` : `Copy job ID ${jobID}`}
      title={copied ? "Copied" : "Copy job ID"}
    >
      {copied ? <Check className="size-3" aria-hidden="true" /> : <Copy className="size-3" aria-hidden="true" />}
      <span>{copied ? "Copied" : "Copy"}</span>
    </button>
    <span className="sr-only" role="status" aria-live="polite">{copied ? "Copied job ID" : ""}</span>
    {copyError && <span className="job-id-copy-error" role="alert">{copyError}</span>}
  </div>;
}

// runnerWaitText says which runner a queued job waits for when no online
// runner may take it: its owner's own, or a shared one. Teammates whose
// runners are shared with the team, but whom Machinist cannot run the job
// as, are named, with how to fix it.
export function runnerWaitText({ owner = "", shared = false, no_accounts: noAccounts = [] }) {
  const waits = owner
    ? `This job waits for ${owner}'s own runner, which is offline or busy.`
    : shared
      ? "No online runner may take this job: it waits for a shared runner, or one shared with its team."
      : "No online runner may take this job.";
  if (!noAccounts.length) return waits;
  const them = noAccounts.length === 1 ? "them" : "each of them";
  return `${waits} ${listOf(noAccounts)} ${noAccounts.length === 1 ? "shares a runner" : "share runners"} with the job's team, but Machinist has no account for this repository to run it as ${them}. Link one on My Account.`;
}

export function JobView({ detail, role = "admin", error = "", onRetry, retrying = false, onChange, onSignedOut }) {
  const canRun = role !== "viewer";
  const isAdmin = role === "admin";
  const { ticket, entries = [], runs = [], figures = null, steps: presetSteps = [], waiting_for: waitingFor = [], waiting_for_labels: waitingForLabels = [], waiting_for_images: waitingForImages = [], waiting_for_runner: runnerWait = null, acting = {}, runs_on: detailRunsOn = [], parent_id: detailParentID = "", children = [] } = detail;
  const parentID = ticket.parent_ticket_id || detailParentID || "";
  const project = useProject(ticket.project_id || "");
  const team = useTeamName(ticket.team_id || "");
  const runsOn = detailRunsOn.length ? detailRunsOn : (ticket.runs_on || []);
  const jobInputs = Object.entries(ticket.vars || {})
    .filter(([name, value]) => name !== "repo" && value !== "" && value != null)
    .sort(([a], [b]) => a.localeCompare(b));
  const state = jobState(ticket, runs.some(run => run.status === "running"));
  const finished = isFinished(state);
  const canCancel = !finished || state === "needs_you";
  const canPause = state === "queued" || state === "running";
  const pausing = runs.some(run => run.status === "running" && run.pause_requested && !run.cancel_requested);
  const pr = prLink(ticket);
  const original = sourceLink(ticket);
  const prompt = entries.find(entry => entry.kind === "request")?.body || "";
  const result = [...runs].reverse().find(run => run.report?.summary)?.report.summary || "";
  const failure = state === "failed" ? failureReason(entries) : "";
  const grouped = groupExecutions(runs);
  const executions = grouped
    .map((group, idx) => ({
      ...group,
      nextExecutionStartedAt: grouped[idx + 1]?.runs[0]?.started_at || "",
    }))
    .reverse();
  const retries = retryOptions(state, checkpointRun(runs), presetSteps);
  const elapsedMillis = typeof figures?.elapsed === "number" && figures.elapsed > 0 ? figures.elapsed / 1e6 : 0;
  const totalElapsed = elapsedMillis > 0 ? formatDuration(elapsedMillis) : "";
  const totalCostUnknown = runs.some(run => (run.stages || []).some(stage => stage.cost_unknown));
  const totalSpend = figures ? spend({ tokens: figures.tokens, cost: figures.cost, cost_unknown: totalCostUnknown }) : "";
  const waitingWarning = runnerWait
    ? runnerWaitText(runnerWait)
    : waitingForImages.length > 0
    ? `No online runner allows ${listOf(waitingForImages)}, ${waitingForImages.length === 1 ? "an image" : "images"} this job runs in, from its project or pipeline, so it cannot start. Add ${waitingForImages.length === 1 ? "it" : "them"} to docker.allowed_images on one Docker runner and restart the runner, or change the project's or pipeline's images.`
    : waitingFor.length > 0 && waitingForLabels.length > 0
    ? `No online runner has ${harnessList(waitingFor)} and ${labelList(waitingForLabels)}, which this job requires, so it cannot start. Configure a runner with them and restart the runner.`
    : waitingFor.length > 0
      ? `No online runner has ${harnessList(waitingFor)}, which this job's agents run, so it cannot start. Install ${waitingFor.length === 1 ? "it" : "them"} on a runner and restart the runner.`
      : waitingForLabels.length > 0
        ? `No online runner has ${labelList(waitingForLabels)}, which this job targets, so it cannot start. Add ${waitingForLabels.length === 1 ? "it" : "them"} to a runner in runner.yaml and restart the runner.`
        : "";
  return <div className="page job-page">
    <BackLink project={project} />
    {error && <ErrorBanner message={error} onRetry={onRetry} retrying={retrying} />}
    <header className="job-head">
      <div className="job-head-title">
        <h1>{ticket.title || ticket.id}</h1>
        {ticket.id && <CopyJobID jobID={ticket.id} />}
      </div>
      <div className="job-actions">
        <State value={state} />
        <PRFixBadge ticket={ticket} state={state} />
        {canRun && finished && <RunAgain ticketID={ticket.id} retries={retries} onDone={onChange} onSignedOut={onSignedOut} />}
        {canRun && canPause && <PauseJob ticketID={ticket.id} pausing={pausing} onDone={onChange} onSignedOut={onSignedOut} />}
        {canRun && canCancel && <CancelJob ticketID={ticket.id} onDone={onChange} onSignedOut={onSignedOut} />}
        {isAdmin && finished && <DeleteJob ticketID={ticket.id} back={project.id && !project.gone ? projectHref(project.id) : projectsHref} onSignedOut={onSignedOut} />}
      </div>
    </header>
    <dl className="job-facts">
      <div><dt>Source</dt><dd className="job-source"><Source source={ticket.source} />{original && <a href={original} target="_blank" rel="noreferrer">{sourceLinkText(original)}<ArrowUpRight className="size-3.5" aria-hidden="true" /></a>}</dd></div>
      {parentID && <div><dt>Parent job</dt><dd><a className="job-parent-link" href={jobHref(parentID)}>{parentID}</a></dd></div>}
      {ticket.project_id && <div><dt>Project</dt><dd><ProjectLink project={project} /></dd></div>}
      <div><dt>Repository</dt><dd>{ticket.repo}</dd></div>
      {team && <div><dt>Team</dt><dd>{team}</dd></div>}
      {ticket.id && <div><dt>Branch</dt><dd><code>{ticket.branch || `machinist/${ticket.id}`}</code>{ticket.kind === "bug" && <span className="pill job-kind">Bug fix</span>}</dd></div>}
      {ticket.base_branch && <div><dt>Base branch</dt><dd><code>{ticket.base_branch}</code></dd></div>}
      <div><dt>Pipeline</dt><dd>{ticket.pipeline || ticket.preset || ticket.agent}</dd></div>
      {runsOn.length > 0 && <div><dt>Runs on</dt><dd><span className="runner-labels">{runsOn.map(label => <span key={label} className="runner-label">{label}</span>)}</span></dd></div>}
      {jobInputs.length > 0 && <div><dt>Inputs</dt><dd><span className="job-inputs">{jobInputs.map(([name, value]) => <span key={name} className="job-input"><code>{name}</code><span>{value}</span></span>)}</span></dd></div>}
      <div><dt>Pull request</dt><dd>{pr ? <PullRequest ticket={ticket} link={pr} /> : noPullRequest(state)}</dd></div>
      {totalElapsed && <div><dt>Run time</dt><dd title="Combined run time across attempts, excluding wait time">{totalElapsed}</dd></div>}
      {totalSpend && <div><dt>Spend</dt><dd title={spendTitle(totalCostUnknown)}>{totalSpend}</dd></div>}
      <div><dt>Started by</dt><dd>{ticket.created_by}</dd></div>
      <div><dt>Created</dt><dd><time dateTime={ticket.created_at}>{relativeTime(ticket.created_at)}</time></dd></div>
    </dl>
    {waitingWarning && <p className="page-warning" role="status">{waitingWarning}</p>}
    {state === "paused" && <PausedPanel ticket={ticket} runs={runs} canRun={canRun} onDone={onChange} onSignedOut={onSignedOut} />}
    {state === "needs_input" && <AskPanel ticket={ticket} question={result} canRun={canRun} onDone={onChange} onSignedOut={onSignedOut} />}
    {state === "waiting" && <GatePanel key={`${ticket.id}:${ticket.gate?.step || ""}`} ticket={ticket} canRun={canRun} onDone={onChange} onSignedOut={onSignedOut} />}
    {failure && <section className="panel job-failure" aria-labelledby="job-failure">
      <h2 id="job-failure" className="label"><CircleAlert className="size-3.5" aria-hidden="true" />Why it failed</h2>
      <p className="prose"><Linked text={failure} /></p>
    </section>}
    <MergeGatePanel ticket={ticket} />
    {result && !failure && isFinished(state) && state !== "needs_input" && <section className="panel" aria-labelledby="job-result"><h2 id="job-result" className="label">Result</h2><p className="prose"><Linked text={result} /></p></section>}
    {prompt && <details className="panel prompt"><summary className="label">Prompt</summary><p className="prose">{prompt}</p></details>}
    {executions.length ? executions.map(({ runs: execRuns, number, nextExecutionStartedAt }, index) => (
      <Fragment key={execRuns[0].id}>
        <Run
          runs={execRuns}
          number={number}
          presetSteps={index === 0 ? presetSteps : null}
          waitingFor={index === 0 ? waitingFor : []}
          waitingForLabels={index === 0 ? waitingForLabels : []}
          waitingForImages={index === 0 ? waitingForImages : []}
          held={index === 0 && state === "needs_you"}
          ticket={ticket}
          entries={entries}
          isLatest={index === 0}
          nextExecutionStartedAt={nextExecutionStartedAt}
          acting={acting}
          onSignedOut={onSignedOut}
        />
        {index === 0 && <ChainedPipelines children={children} parentTitle={ticket.title} />}
      </Fragment>
    )) : <>
      {presetSteps.length > 0 && <Pipeline nodes={pipeline(presetSteps, [], "")} onChoose={() => {}} />}
      <p className="page-note">Waiting for a runner.</p>
      <ChainedPipelines children={children} parentTitle={ticket.title} />
    </>}
    <History entries={entries} />
  </div>;
}

// pollJob says whether a job can still change on its own, so JobPage should
// keep polling its detail. A job in done, needs_input, failed or cancelled with no active
// run and no open or shipping pull request has reached a terminal state.
export function pollJob(detail) {
  if (!detail?.ticket) return true;
  const { ticket, runs = [], children = [] } = detail;
  if (!["done", "needs_input", "failed", "cancelled"].includes(ticket.state)) return true;
  if (runs.some(run => pollEvents(run))) return true;
  if (ticket.pr_state === "open" || Boolean(ticket.shipping)) return true;
  if (children.some(child => !isFinished(stateLabels[child.state] ? child.state : jobState(child)))) return true;
  return false;
}

// The app keys this by job, so a reply for a job someone has left never shows under another.
export function JobPage({ jobID, role = "admin", onSignedOut }) {
  const [detail, setDetail] = useState(null);
  const [error, setError] = useState("");
  const [retrying, setRetrying] = useState(false);
  const loop = useRef(null);

  useEffect(() => {
    let stopped = false;
    let timer;
    let requestID = 0;
    let controller;

    const load = async () => {
      window.clearTimeout(timer);
      timer = undefined;
      controller?.abort();
      const currentController = new AbortController();
      controller = currentController;
      const currentID = ++requestID;
      let keepPolling = false;
      try {
        const next = await api(`/api/v1/tickets/${encodeURIComponent(jobID)}`, { signal: currentController.signal });
        if (stopped || currentID !== requestID) return;
        setDetail(next);
        setError("");
        keepPolling = pollJob(next);
      } catch (failure) {
        if (stopped || currentID !== requestID || failure?.name === "AbortError") return;
        if (failure instanceof SignedOutError) {
          onSignedOut?.();
          return;
        }
        setError(failure.message);
        keepPolling = true;
      }
      if (!stopped && currentID === requestID && keepPolling) {
        timer = window.setTimeout(load, pollMillis);
      }
    };

    loop.current = load;
    load();
    return () => {
      stopped = true;
      loop.current = null;
      window.clearTimeout(timer);
      controller?.abort();
    };
  }, [jobID, onSignedOut]);

  const refresh = useCallback(() => loop.current?.(), []);
  const retry = useCallback(async () => {
    if (!loop.current) return;
    setRetrying(true);
    try {
      await loop.current();
    } finally {
      setRetrying(false);
    }
  }, []);
  if (!detail) return <div className="page job-page">
    <BackLink />
    {error ? <ErrorBanner message={error} onRetry={retry} retrying={retrying} /> : <JobDetailSkeleton />}
  </div>;
  return <JobView detail={detail} role={role} error={error} onRetry={retry} retrying={retrying} onChange={refresh} onSignedOut={onSignedOut} />;
}
