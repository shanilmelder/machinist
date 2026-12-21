import React, { useCallback, useEffect, useState } from "react";
import { LoaderCircle, Plus, Trash2, X } from "lucide-react";
import { api, SignedOutError } from "./api.js";
import { relativeTime } from "./display.jsx";
import { RunnerSetup } from "./runner-setup.jsx";
import { RunnerStatusPill, runnerStatus } from "./runners.jsx";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";

// Personal runners. A person's runner runs their jobs, and only theirs unless
// it is shareable or shared with their teams. Once someone has a runner,
// their jobs never run with their logins on anyone else's machine: they wait
// for it, or a teammate's runner shared with the team runs them as the
// teammate.

const runnerNamePattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$/;

export function validateRunnerName(value) {
  const name = value.trim();
  if (!name) return { name, error: "" };
  if (!runnerNamePattern.test(name)) return { name, error: "Use up to 63 letters, digits, dots, dashes or underscores, starting with a letter or digit." };
  return { name, error: "" };
}

// suggestedRunnerName offers login-pc, or login-pc-2 and so on when taken.
export function suggestedRunnerName(login, taken = []) {
  const base = `${(login || "my").toLowerCase().replace(/[^a-z0-9._-]/g, "-")}-pc`;
  if (!taken.includes(base)) return base;
  for (let index = 2; ; index++) {
    if (!taken.includes(`${base}-${index}`)) return `${base}-${index}`;
  }
}

// canHaveRunners is true for people signed in with GitHub who can start jobs.
export function canHaveRunners(me) {
  return me?.auth_method === "github" && Boolean(me?.user?.id) && me?.role !== "viewer";
}

const shareableHint = "Also runs jobs for people who have no runner of their own, and jobs no one started, such as Linear issues.";
const teamSharedHint = "Also runs your teams' jobs when their owners' runners are busy or offline. They run as you: with your accounts and your Claude login, and their work items are assigned to you.";

function NewRunnerReveal({ created, status, onDone, onSignedOut }) {
  return <section className="panel token-reveal" aria-label="New runner setup">
    <div className="token-reveal-head">
      <div>
        <strong>Set up {created.name}</strong>
        <p className="ticket-meta">Its token is in the steps below and won't be shown again, so save it before you choose Done.</p>
      </div>
      <Button type="button" variant="ghost" size="sm" onClick={onDone} aria-label="Dismiss runner setup"><X className="size-3.5" aria-hidden="true" />Done</Button>
    </div>
    <RunnerSetup name={created.name} token={created.token} controlPlane={created.control_plane} status={<RunnerStatusPill status={status} />} onSignedOut={onSignedOut} />
    <p className="ticket-meta">From now on your jobs wait for this runner and run nowhere else.</p>
  </section>;
}

function MyRunnerRow({ runner, status, busy, activeAction, confirming, onToggleShareable, onToggleTeamShared, onAskRemove, onCancel, onRemove }) {
  const removing = activeAction === "remove";
  const sharing = activeAction === "share";
  const teamSharing = activeAction === "team";
  const contact = runner.last_contact || runner.last_used_at;
  return <li className="settings-row">
    <div className="settings-row-main">
      <strong>{runner.name}</strong>
      <RunnerStatusPill status={status} />
      {runner.shareable && <span className="pill pill-info" title={shareableHint}>Shareable</span>}
      {runner.team_shared && <span className="pill pill-info" title={teamSharedHint}>Shared with my teams</span>}
    </div>
    <div className="token-actions">
      <label className="editor-check my-runner-share" title={shareableHint}>
        <input type="checkbox" checked={runner.shareable} onChange={event => onToggleShareable(event.target.checked)} disabled={busy} aria-busy={sharing || undefined} />
        Help people without a runner
      </label>
      <label className="editor-check my-runner-share" title={teamSharedHint}>
        <input type="checkbox" checked={Boolean(runner.team_shared)} onChange={event => onToggleTeamShared(event.target.checked)} disabled={busy} aria-busy={teamSharing || undefined} />
        Share with my teams
      </label>
      {!confirming && <Button variant="ghost" size="sm" onClick={onAskRemove} disabled={busy} aria-label={`Remove ${runner.name}`}><Trash2 className="size-3.5" aria-hidden="true" />Remove</Button>}
      {confirming && <span className="token-confirm" role="group" aria-label={`Remove ${runner.name}?`}>
        <span className="ticket-meta">Its token stops working and the runner stops.</span>
        <Button variant="ghost" size="sm" onClick={onCancel} disabled={busy}>Keep</Button>
        <Button variant="outline" size="sm" className="text-danger" onClick={onRemove} disabled={busy} aria-busy={removing || undefined}>
          {removing && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {removing ? "Removing" : "Remove"}
        </Button>
      </span>}
    </div>
    <p className="ticket-meta">{contact ? <>Last contact <time dateTime={contact}>{relativeTime(contact)}</time></> : "Waiting for it to connect"}</p>
  </li>;
}

// MyRunners is the signed-in person's own runners, on the Runners page. fleet
// is every runner the control plane knows, for whether each is online.
export function MyRunners({ me, fleet = [], onFleetChange, onSignedOut }) {
  const [runners, setRunners] = useState(null);
  const [loadError, setLoadError] = useState("");
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [shareable, setShareable] = useState(false);
  const [teamShared, setTeamShared] = useState(false);
  const [created, setCreated] = useState(null);
  const [confirming, setConfirming] = useState("");
  const [busyAction, setBusyAction] = useState(null);
  const [failure, setFailure] = useState("");
  const busy = Boolean(busyAction);
  const nameCheck = validateRunnerName(name);
  const login = me?.user?.github_login;

  const fail = useCallback(problem => {
    if (problem instanceof SignedOutError) onSignedOut?.();
    else setFailure(problem.message);
  }, [onSignedOut]);

  const load = useCallback(async () => {
    setLoadError("");
    try {
      const data = await api("/api/v1/me/runners");
      setRunners(data.runners || []);
    } catch (problem) {
      if (problem instanceof SignedOutError) onSignedOut?.();
      else setLoadError(problem.message);
    }
  }, [onSignedOut]);
  useEffect(() => { load(); }, [load]);

  function openCreate() {
    setName(suggestedRunnerName(login, fleet.map(runner => runner.name).concat((runners || []).map(runner => runner.name))));
    setShareable(false);
    setTeamShared(false);
    setFailure("");
    setCreating(true);
  }

  async function act(action, request) {
    setBusyAction(action);
    setFailure("");
    try {
      const data = await request();
      setRunners(data.runners || []);
      setConfirming("");
      await onFleetChange?.();
      return data;
    } catch (problem) {
      fail(problem);
      return null;
    } finally {
      setBusyAction(null);
    }
  }

  async function create(event) {
    event.preventDefault();
    if (!nameCheck.name || nameCheck.error || busy) return;
    const data = await act({ kind: "create" }, () => api("/api/v1/me/runners", { method: "POST", body: { name: nameCheck.name, shareable, team_shared: teamShared } }));
    if (data) {
      setCreated(data);
      setCreating(false);
    }
  }

  const status = runner => {
    const known = fleet.find(entry => entry.name === runner.name);
    if (known) return runnerStatus(known);
    return runner.last_used_at
      ? { label: "Not responding", tone: "pill pill-warning", live: false }
      : { label: "Not connected yet", tone: "pill pill-warning", live: false };
  };
  const creatingBusy = busyAction?.kind === "create";
  return <section className="my-runners" aria-labelledby="my-runners-title">
    <div className="section-head">
      <div>
        <h2 id="my-runners-title" className="chart-title">My runners</h2>
        <p className="page-note">{runners?.length
          ? "Your jobs run on your own runners, or as a teammate on their runner shared with your team."
          : "Connect a machine of your own, and your jobs run on it and nowhere else."}</p>
      </div>
      {runners && !creating && <Button size="sm" onClick={openCreate} disabled={busy}><Plus className="size-4" aria-hidden="true" />Add runner</Button>}
    </div>
    {creating && <form className="panel token-form" aria-label="New runner" onSubmit={create}>
      <div>
        <label className="field-label" htmlFor="my-runner-name">Name</label>
        <input id="my-runner-name" className="field-control" value={name} onChange={event => setName(event.target.value)} autoComplete="off" autoFocus disabled={busy} />
        {nameCheck.error && <p className="form-error">{nameCheck.error}</p>}
        <label className="editor-check">
          <input type="checkbox" checked={shareable} onChange={event => setShareable(event.target.checked)} disabled={busy} />
          Help people without a runner
        </label>
        <p className="ticket-meta token-role-hint">{shareableHint}</p>
        <label className="editor-check">
          <input type="checkbox" checked={teamShared} onChange={event => setTeamShared(event.target.checked)} disabled={busy} />
          Share with my teams
        </label>
        <p className="ticket-meta token-role-hint">{teamSharedHint}</p>
      </div>
      <div className="token-form-actions">
        <Button type="submit" size="sm" disabled={!nameCheck.name || Boolean(nameCheck.error) || busy} aria-busy={creatingBusy || undefined}>
          {creatingBusy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {creatingBusy ? "Creating" : "Create runner"}
        </Button>
        <Button type="button" variant="ghost" size="sm" onClick={() => { setCreating(false); setFailure(""); }} disabled={busy}>Cancel</Button>
      </div>
    </form>}
    {created && <NewRunnerReveal key={created.name} created={created} status={status(created)} onSignedOut={onSignedOut} onDone={() => setCreated(null)} />}
    {loadError && <ErrorBanner message={loadError} onRetry={load} />}
    {failure && <ErrorBanner message={failure} />}
    {runners?.length > 0 && <ul className="list" aria-label="My runners">{runners.map(runner => <MyRunnerRow
      key={runner.name}
      runner={runner}
      status={status(runner)}
      busy={busy}
      activeAction={busyAction?.name === runner.name ? busyAction.kind : ""}
      confirming={confirming === runner.name}
      onToggleShareable={value => act({ kind: "share", name: runner.name }, () => api(`/api/v1/me/runners/${encodeURIComponent(runner.name)}`, { method: "PATCH", body: { shareable: value } }))}
      onToggleTeamShared={value => act({ kind: "team", name: runner.name }, () => api(`/api/v1/me/runners/${encodeURIComponent(runner.name)}`, { method: "PATCH", body: { team_shared: value } }))}
      onAskRemove={() => setConfirming(runner.name)}
      onCancel={() => setConfirming("")}
      onRemove={() => act({ kind: "remove", name: runner.name }, () => api(`/api/v1/me/runners/${encodeURIComponent(runner.name)}`, { method: "DELETE" }))}
    />)}</ul>}
  </section>;
}
