import React, { useCallback, useEffect, useRef, useState } from "react";
import { Check, Container, Copy, KeyRound, LoaderCircle, Server, Trash2 } from "lucide-react";
import { api, SignedOutError } from "./api.js";
import { AgentBadges } from "./agent-badge.jsx";
import { harnessLabel, harnessList, labelList, listOf } from "./agents.js";
import { HarnessMark } from "./harness-mark.jsx";
import { relativeTime } from "./display.jsx";
import { formatDuration } from "./jobs.js";
import { jobHref } from "./routes.js";
import { canHaveRunners, MyRunners } from "./my-runners.jsx";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { copyText } from "@/lib/clipboard";

// A runner sends a heartbeat every 30 seconds while it is running work. One
// that shuts down cleanly says so, and is offline at once.
const onlineWindowMillis = 90_000;
const kinds = { local: "Local", kubernetes: "Kubernetes", docker: "Docker" };

export function runnerConfigSnippet(origin) {
  const controlPlane = origin && origin !== "null" ? origin : "http://localhost:7331";
  return [
    `control_plane: ${controlPlane}`,
    "token_file: .machinist/runner.token",
    "slots: 2",
    "env: [ANTHROPIC_API_KEY]",
  ].join("\n");
}

export const runnerStartCommand = "machinist runner start";

export function runnerKindLabel(kind) {
  if (!kind) return "";
  if (kinds[kind]) return kinds[kind];
  if (kind.startsWith("docker (") && kind.endsWith(")")) {
    return "Docker" + kind.slice("docker".length);
  }
  return "";
}

// runnerHarnesses is the agent harnesses a runner reported, without the steps
// every runner runs.
export function runnerHarnesses(runner) {
  return (runner.harnesses || []).filter(name => name !== "steps");
}

// runnerLabels is the host labels a runner advertised in runner.yaml.
export function runnerLabels(runner) {
  return runner.labels || [];
}

// runnerImages is the images a Docker runner lets projects run their jobs in,
// from docker.allowed_images.
export function runnerImages(runner) {
  return runner.images || [];
}

export function runnerOnline(runner, now = Date.now()) {
  return !runner.stopped_at && now - Date.parse(runner.last_contact) < onlineWindowMillis;
}

// runnerStatus is the pill a runner shows: online, stopped when it said it was
// shutting down, or not responding when it went quiet without saying so.
export function runnerStatus(runner, now = Date.now()) {
  if (runnerOnline(runner, now)) return { label: "Online", tone: "pill pill-success", live: true };
  if (runner.stopped_at) return { label: "Stopped", tone: "pill", live: false };
  return { label: "Not responding", tone: "pill pill-warning", live: false };
}

export function RunnerStatusPill({ status }) {
  return <span className={status.tone}><span className="live-dot" data-live={status.live || undefined} aria-hidden="true" />{status.label}</span>;
}

export function elapsed(since, now = Date.now()) {
  return formatDuration(Math.max(0, now - Date.parse(since)));
}

// Runs wait when no runner has a free slot for them.
export function queueLine(queue, now = Date.now()) {
  if (!queue?.waiting) return "";
  const wait = queue.oldest_queued_at ? elapsed(queue.oldest_queued_at, now) : "";
  if (queue.waiting === 1) return wait ? `1 run has waited ${wait} for a runner` : "1 run is waiting for a runner";
  return `${queue.waiting} runs are waiting for a runner${wait ? `, the oldest for ${wait}` : ""}`;
}

// harnessWaits says which queued runs no online runner can take, because none
// has the harnesses or host labels they require.
export function harnessWaits(queue) {
  return requirementWaits(queue).map(wait => {
    const parts = [];
    if (wait.harnesses?.length) parts.push(harnessList(wait.harnesses));
    if (wait.labels?.length) parts.push(labelList(wait.labels));
    return `${wait.waiting === 1 ? "1 run is" : `${wait.waiting} runs are`} waiting for a runner with ${parts.join(" and ")}`;
  });
}

// requirementWaits are the blocked runs that wait for harnesses or labels,
// rather than for a particular person's runner or a project's image.
function requirementWaits(queue) {
  return (queue?.blocked || []).filter(wait => !wait.owner && !wait.shared && !wait.images?.length);
}

// imageWaits says which queued runs wait because no online runner allows
// every image they need, from their project and pipeline.
export function imageWaits(queue) {
  return (queue?.blocked || []).filter(wait => wait.images?.length).map(wait =>
    `${wait.waiting === 1 ? "1 run is" : `${wait.waiting} runs are`} waiting for a runner that allows ${listOf(wait.images)}`);
}

// ownerWaits says which queued runs wait because of whose they are: a person's
// runs wait for their own runner, and runs no one started, or of people with
// no runner, wait for a shared or shareable one.
export function ownerWaits(queue) {
  return (queue?.blocked || []).filter(wait => wait.owner || wait.shared).map(wait => {
    const runs = wait.waiting === 1 ? "1 run is" : `${wait.waiting} runs are`;
    return wait.owner
      ? `${runs} waiting for @${wait.owner}'s own runner, which is offline`
      : `${runs} waiting for a shared runner: no online runner is shared or shareable`;
  });
}

// missingHarnesses lists, once each, the harnesses queued runs wait for.
export function missingHarnesses(queue) {
  return [...new Set((queue?.blocked || []).flatMap(wait => wait.harnesses || []))];
}

// missingLabels lists, once each, the host labels queued runs wait for.
export function missingLabels(queue) {
  return [...new Set((queue?.blocked || []).flatMap(wait => wait.labels || []))];
}

// A runner can be removed while it is out of contact and holds no job. One
// that asks for work again comes back.
export function removable(runner, now = Date.now()) {
  return !runnerOnline(runner, now) && !(runner.jobs || []).length;
}

// Waiting runs cannot start while no runner is making contact.
export function stalled(runners, queue, now = Date.now()) {
  return Boolean(queue?.waiting) && !runners.some(runner => runnerOnline(runner, now));
}

export function slotWord(count) {
  return count === 1 ? "slot" : "slots";
}

// What the runners in contact can hold, and what they hold now.
export function fleet(runners, now = Date.now()) {
  const online = runners.filter(runner => runnerOnline(runner, now));
  return {
    online: online.length,
    slots: online.reduce((total, runner) => total + (runner.slots || 1), 0),
    busy: online.reduce((total, runner) => total + (runner.jobs || []).length, 0),
  };
}

function fleetSummary(runners, now = Date.now()) {
  const { online, slots, busy } = fleet(runners, now);
  return `${online} of ${runners.length} online, ${busy} of ${slots} ${slotWord(slots)} busy`;
}

// SlotMeter draws one segment per slot, lit while a job holds it. A large
// runner gets a single bar instead, so the row keeps its width.
const maxSegments = 12;

export function SlotMeter({ busy, slots }) {
  const label = `${busy} of ${slots} ${slotWord(slots)} busy`;
  if (slots > maxSegments) return <span className="slot-meter slot-meter-bar" role="img" aria-label={label}><span style={{ width: `${Math.min(1, busy / slots) * 100}%` }} /></span>;
  return <span className="slot-meter" role="img" aria-label={label}>{Array.from({ length: slots }, (_, index) => <span key={index} data-busy={index < busy || undefined} />)}</span>;
}

// RemoveRunner asks before it forgets a runner, since the fleet shows it
// again only once it asks for work.
function RemoveRunner({ runner, onRemoved, onSignedOut }) {
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function remove() {
    setBusy(true);
    setError("");
    try {
      await api(`/api/v1/runners/${encodeURIComponent(runner.name)}`, { method: "DELETE" });
      setConfirming(false);
      await onRemoved?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setError(failure.message);
    } finally {
      setBusy(false);
    }
  }
  return <div className="runner-actions">
    {error && <span className="form-error" role="alert">{error}</span>}
    {!confirming && <Button variant="ghost" size="sm" onClick={() => { setError(""); setConfirming(true); }} disabled={busy} aria-label={`Remove ${runner.name}`}><Trash2 className="size-3.5" aria-hidden="true" />Remove</Button>}
    {confirming && <span className="token-confirm" role="group" aria-label={`Remove ${runner.name}?`}>
      <span className="ticket-meta">It comes back if it asks for work again.</span>
      <Button variant="ghost" size="sm" onClick={() => { setError(""); setConfirming(false); }} disabled={busy}>Keep</Button>
      <Button variant="outline" size="sm" className="text-danger" onClick={remove} disabled={busy} aria-busy={busy || undefined}>
        {busy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
        {busy ? "Removing" : "Remove"}
      </Button>
    </span>}
  </div>;
}

function Runner({ runner, canRemove, onChange, onSignedOut }) {
  const jobs = runner.jobs || [];
  const slots = runner.slots || 1;
  const kindLabel = runnerKindLabel(runner.kind);
  const labels = runnerLabels(runner);
  const images = runnerImages(runner);
  return <li>
    <div className="runner-row">
      <span className="runner-name"><strong>{runner.name}</strong>{kindLabel && <span className="ticket-meta">{kindLabel}</span>}{runnerHarnesses(runner).length > 0 && <span className="runner-harnesses">{runnerHarnesses(runner).map(name => <span key={name} className="runner-harness"><HarnessMark harness={name} /><span>{harnessLabel(name)}</span></span>)}</span>}{labels.length > 0 && <span className="runner-labels" aria-label="Runner labels">{labels.map(label => <span key={label} className="runner-label">{label}</span>)}</span>}{images.length > 0 && <span className="runner-labels" aria-label="Images projects may use">{images.map(image => <span key={image} className="runner-image" title="A project may run its jobs in this image"><Container className="size-3" aria-hidden="true" />{image}</span>)}</span>}<RunnerOwner runner={runner} /></span>
      <span className="runner-slots"><SlotMeter busy={jobs.length} slots={slots} /><span className="ticket-meta">{jobs.length} of {slots} {slotWord(slots)} busy</span></span>
      <time className="ticket-meta" dateTime={runner.last_contact}>Last contact {relativeTime(runner.last_contact)}</time>
      <RunnerStatusPill status={runnerStatus(runner)} />
    </div>
    {canRemove && removable(runner) && <RemoveRunner runner={runner} onRemoved={onChange} onSignedOut={onSignedOut} />}
    {jobs.length > 0 && <ul className="runner-jobs">{jobs.map((job, index) => <li key={job.run_id || `hidden-${index}`}>
      {job.hidden
        ? <span className="ticket-meta">A job outside your teams</span>
        : <a href={jobHref(job.ticket_id)}>{job.title || job.ticket_id}</a>}
      {job.step && <span className="ticket-meta runner-job-step">{job.step}</span>}
      <AgentBadges agents={job.agents} />
      <time className="ticket-meta" dateTime={job.started_at}>{elapsed(job.started_at)}</time>
    </li>)}</ul>}
  </li>;
}

// RunnerOwner says whose runner it is: a person's runs only their jobs, unless
// they share it.
export function runnerOwnerLabel(runner) {
  if (!runner.owner_user_id) return { label: "Shared", about: "Runs anyone's jobs, and jobs no one started." };
  const who = runner.owner_login ? `@${runner.owner_login}` : "a person";
  return runner.shareable
    ? { label: `${who} · shareable`, about: `Runs ${who}'s jobs, and helps people who have no runner of their own.` }
    : { label: who, about: `Runs only ${who}'s jobs.` };
}

function RunnerOwner({ runner }) {
  const { label, about } = runnerOwnerLabel(runner);
  return <span className="pill" title={about}>{label}</span>;
}

const runnerSkeletonRows = [
  ["132px", "54px", "124px", "112px"],
  ["156px", "68px", "116px", "98px"],
  ["118px", "48px", "130px", "108px"],
];

function RunnersSkeleton() {
  return <div className="page-skeleton runners-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Loading runners</span>
    <ul className="list" aria-hidden="true">
      {runnerSkeletonRows.map(([nameWidth, kindWidth, slotsWidth, contactWidth], index) => <li key={index} className="skeleton-runner-row">
        <div className="runner-name">
          <span className="skeleton skeleton-title" style={{ width: nameWidth }} />
          <span className="skeleton skeleton-meta" style={{ width: kindWidth }} />
          <span className="skeleton skeleton-pill" style={{ width: "68px" }} />
        </div>
        <span className="skeleton skeleton-meta" style={{ width: slotsWidth }} />
        <span className="skeleton skeleton-meta" style={{ width: contactWidth }} />
        <span className="skeleton skeleton-pill" />
      </li>)}
    </ul>
  </div>;
}

function CopySnippet({ label, code, copyLabel }) {
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState("");
  const timerRef = useRef(null);
  useEffect(() => () => { window.clearTimeout(timerRef.current); }, []);

  async function handleCopy() {
    setCopyError("");
    try {
      await copyText(code);
      setCopied(true);
      window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
      setCopyError("Could not copy automatically. Select the text and copy it.");
    }
  }

  return <div className="empty-panel-snippet">
    <div className="empty-panel-snippet-head">
      <span className="inspector-file-label">{label}</span>
      <Button type="button" variant="outline" size="sm" onClick={handleCopy} aria-label={copied ? `${copyLabel} copied` : copyLabel}>
        {copied ? <Check className="size-3.5" aria-hidden="true" /> : <Copy className="size-3.5" aria-hidden="true" />}
        {copied ? "Copied" : "Copy"}
      </Button>
    </div>
    <pre className="inspector-code">{code}</pre>
    {copyError && <p className="form-error" role="alert">{copyError}</p>}
  </div>;
}

function RunnersEmpty({ isAdmin }) {
  const origin = typeof window !== "undefined" ? window.location?.origin : "";
  return <section className="panel empty-panel runners-empty" aria-labelledby="runners-empty-title">
    <div className="empty-panel-head">
      <Server className="size-5" aria-hidden="true" />
      <h2 id="runners-empty-title" className="chart-title">No runners connected</h2>
    </div>
    <p className="page-note">
      {isAdmin
        ? <>Runners poll this control plane and execute job steps. Create a runner token on <a href="#/settings/tokens">Tokens</a> (or run <code>machinist token create &lt;name&gt; --runner</code>), save it to <code>.machinist/runner.token</code>, then start a runner.</>
        : <>Runners poll this control plane and execute job steps. Ask an admin to create a runner token and connect a runner before jobs can start.</>}
    </p>
    {isAdmin && <div className="empty-panel-actions">
      <Button asChild>
        <a href="#/settings/tokens">
          <KeyRound className="size-4" aria-hidden="true" />
          Create runner token
        </a>
      </Button>
    </div>}
    <div className="empty-panel-snippets">
      <CopySnippet label={<>Minimal <code>runner.yaml</code></>} code={runnerConfigSnippet(origin)} copyLabel="Copy runner.yaml" />
      <CopySnippet label="Start the runner" code={runnerStartCommand} copyLabel="Copy start command" />
    </div>
  </section>;
}

export function RunnersPage({ runners = [], queue, loaded, error, role = "admin", me, onChange, onSignedOut }) {
  const [retrying, setRetrying] = useState(false);
  const retry = useCallback(async () => {
    if (!onChange) return;
    setRetrying(true);
    try {
      await onChange();
    } finally {
      setRetrying(false);
    }
  }, [onChange]);
  const canRemove = role === "admin";
  const loading = !loaded && !error;
  const waiting = queueLine(queue);
  const waits = harnessWaits(queue);
  const ownership = ownerWaits(queue);
  const imageWaiting = imageWaits(queue);
  const missingH = missingHarnesses(queue);
  const missingL = missingLabels(queue);
  const totalMissing = missingH.length + missingL.length;
  const blockedHint = missingH.length > 0 && missingL.length > 0
    ? "Install the harness or add the label in runner.yaml and restart the runner, or update the pipelines."
    : missingL.length > 0
      ? "Add the label to a runner in runner.yaml and restart the runner, or update the pipeline's runs_on."
      : "Install the harness on a runner and restart the runner, or change the pipelines' agents.";
  return <div className="page runners-page">
    <header className="page-head runners-head">
      <div className="page-head-main">
        <h1>Runners</h1>
        {runners.length > 0
          ? <p className="page-sub">{fleetSummary(runners)}{waiting && `. ${waiting}`}</p>
          : loading
            ? <p className="page-sub" aria-hidden="true"><span className="skeleton skeleton-sub" /></p>
            : <p className="page-sub settings-sub-spacer" aria-hidden="true">&nbsp;</p>}
      </div>
    </header>
    {error && <ErrorBanner message={error} onRetry={onChange ? retry : undefined} retrying={retrying} />}
    {loading && <RunnersSkeleton />}
    {canHaveRunners(me) && <MyRunners me={me} fleet={runners} onFleetChange={onChange} onSignedOut={onSignedOut} />}
    {loaded && !runners.length && (canRemove || !canHaveRunners(me)) && <RunnersEmpty isAdmin={canRemove} />}
    {runners.length > 0 && canHaveRunners(me) && <h2 className="chart-title runners-fleet-title">All runners</h2>}
    {stalled(runners, queue) && <p className="page-warning" role="status">No runner is online, so waiting runs cannot start.</p>}
    {ownership.length > 0 && <p className="page-warning" role="status">{ownership.join(". ")}.</p>}
    {imageWaiting.length > 0 && <div className="page-warning" role="status">
      <p>{imageWaiting.join(". ")}.</p>
      <p>One Docker runner must allow every image a job needs, its project&rsquo;s or pipeline&rsquo;s and those its steps and services name. Add them to <code>docker.allowed_images</code> in its runner.yaml and restart it, or change the images on the project or pipeline.</p>
    </div>}
    {waits.length > 0 && <div className="page-warning" role="status">
      <p>{waits.join(". ")}. No online runner has {totalMissing === 1 ? "it" : "them"}.</p>
      <p>{blockedHint}</p>
    </div>}
    {runners.length > 0 && <ul className="list">{runners.map(runner => <Runner key={runner.name} runner={runner} canRemove={canRemove} onChange={onChange} onSignedOut={onSignedOut} />)}</ul>}
  </div>;
}
