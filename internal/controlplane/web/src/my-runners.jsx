import React, { useCallback, useEffect, useRef, useState } from "react";
import { Check, Copy, LoaderCircle, Plus, Trash2, X } from "lucide-react";
import { api, SignedOutError } from "./api.js";
import { relativeTime } from "./display.jsx";
import { RunnerStatusPill, runnerStatus } from "./runners.jsx";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { copyText } from "@/lib/clipboard";

// Personal runners. A person's runner runs their jobs, and only theirs unless
// it is shareable. Once someone has a runner, their jobs wait for it and run
// nowhere else, so their own machine and logins do their work.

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

export function personalRunnerSetup(controlPlane, token) {
  return {
    config: [
      `control_plane: ${controlPlane}`,
      "token_file: .machinist/runner.token",
      "slots: 2",
      "# Run agents with this machine's own logins (claude, codex).",
      "login: true",
    ].join("\n"),
    save: `mkdir -p .machinist && printf '%s' '${token}' > .machinist/runner.token`,
    start: "machinist runner start",
  };
}

// runnerImagePlaceholder stands in for the runner image when the control plane
// does not name one in server.runner_image.
export const runnerImagePlaceholder = "<runner image>";

// personalRunnerDockerSetup runs the runner as a container. Its token comes
// from .env as MACHINIST_RUNNER_TOKEN, which steps never see, and the agents'
// logins live in the home volume, so they survive upgrades.
export function personalRunnerDockerSetup(controlPlane, token, image) {
  return {
    compose: [
      "name: machinist-runner",
      "services:",
      "  runner:",
      `    image: ${image || runnerImagePlaceholder}`,
      '    command: ["runner", "start"]',
      "    init: true",
      "    environment:",
      "      MACHINIST_RUNNER_TOKEN: ${MACHINIST_RUNNER_TOKEN}",
      "    volumes:",
      "      - ./runner.yaml:/config/runner.yaml:ro",
      "      - runner:/runner        # run workspaces",
      "      - home:/home/agent      # the agents' logins",
      "    restart: unless-stopped",
      "volumes:",
      "  runner:",
      "  home:",
    ].join("\n"),
    config: [
      `control_plane: ${controlPlane}`,
      "# The token comes from MACHINIST_RUNNER_TOKEN in .env.",
      "slots: 2",
      "# Run agents with the logins made in the container (claude, codex).",
      "login: true",
    ].join("\n"),
    env: `MACHINIST_RUNNER_TOKEN=${token}`,
    start: ["docker compose up -d", "docker compose exec runner claude"].join("\n"),
  };
}

const setupKinds = [["docker", "In Docker"], ["machine", "On this machine"]];

const shareableHint = "Also runs jobs for teammates who have no runner of their own, and jobs no one started, such as Linear issues.";

function CopyBlock({ label, code }) {
  const [copied, setCopied] = useState(false);
  const [failed, setFailed] = useState(false);
  const timer = useRef(null);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  async function copy() {
    setFailed(false);
    try {
      await copyText(code);
      setCopied(true);
      window.clearTimeout(timer.current);
      timer.current = window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setFailed(true);
    }
  }
  return <div className="empty-panel-snippet">
    <div className="empty-panel-snippet-head">
      <span className="inspector-file-label">{label}</span>
      <Button type="button" variant="outline" size="sm" onClick={copy} aria-label={copied ? `${label} copied` : `Copy ${label}`}>
        {copied ? <Check className="size-3.5" aria-hidden="true" /> : <Copy className="size-3.5" aria-hidden="true" />}
        {copied ? "Copied" : "Copy"}
      </Button>
    </div>
    <pre className="inspector-code">{code}</pre>
    {failed && <p className="form-error" role="alert">Could not copy automatically. Select the text and copy it.</p>}
  </div>;
}

function NewRunnerReveal({ created, onDone }) {
  const [kind, setKind] = useState("docker");
  const setup = personalRunnerSetup(created.control_plane, created.token);
  const docker = personalRunnerDockerSetup(created.control_plane, created.token, created.runner_image);
  return <section className="panel token-reveal" aria-label="New runner setup">
    <div className="token-reveal-head">
      <div>
        <strong>Runner {created.name} is ready to connect</strong>
        <p className="ticket-meta">Its token is in the setup below and won't be shown again. Set it up on the machine that will do your jobs.</p>
      </div>
      <Button type="button" variant="ghost" size="sm" onClick={onDone} aria-label="Dismiss runner setup"><X className="size-3.5" aria-hidden="true" />Done</Button>
    </div>
    <div className="dashboard-tabs" role="tablist" aria-label="Where the runner runs">
      {setupKinds.map(([key, label]) => <button key={key} type="button" role="tab" id={`runner-setup-${key}`} aria-selected={kind === key} aria-controls="runner-setup-panel"
        className={kind === key ? "dashboard-tab dashboard-tab-active" : "dashboard-tab"} onClick={() => setKind(key)}>{label}</button>)}
    </div>
    <div role="tabpanel" id="runner-setup-panel" aria-labelledby={`runner-setup-${kind}`} className="empty-panel-snippets">
      {kind === "docker"
        ? <>
          <p className="ticket-meta">Make a folder with these three files, then run the commands in it. Sign in to Claude once with the last command; for Codex, run <code>docker compose exec runner codex</code> too.</p>
          {!created.runner_image && <p className="form-error">This control plane names no runner image. Replace <code>{runnerImagePlaceholder}</code> with your registry's runner image, or ask an admin to set <code>server.runner_image</code>.</p>}
          <CopyBlock label="compose.yaml" code={docker.compose} />
          <CopyBlock label="runner.yaml" code={docker.config} />
          <CopyBlock label=".env" code={docker.env} />
          <CopyBlock label="Start the runner" code={docker.start} />
          <p className="ticket-meta"><code>.env</code> holds the runner's token: keep it out of git and readable only by you. Never run <code>docker compose down -v</code>: it deletes the agents' logins.</p>
        </>
        : <>
          <p className="ticket-meta">With the <code>machinist</code> binary installed, in a folder of its own, using this machine's logins.</p>
          <CopyBlock label="runner.yaml" code={setup.config} />
          <CopyBlock label="Save the token" code={setup.save} />
          <CopyBlock label="Start the runner" code={setup.start} />
        </>}
    </div>
    <p className="ticket-meta">From now on your jobs wait for this runner and run nowhere else.</p>
  </section>;
}

function MyRunnerRow({ runner, status, busy, activeAction, confirming, onToggleShareable, onAskRemove, onCancel, onRemove }) {
  const removing = activeAction === "remove";
  const sharing = activeAction === "share";
  const contact = runner.last_contact || runner.last_used_at;
  return <li className="settings-row">
    <div className="settings-row-main">
      <strong>{runner.name}</strong>
      <RunnerStatusPill status={status} />
      {runner.shareable && <span className="pill pill-info" title={shareableHint}>Shareable</span>}
    </div>
    <div className="token-actions">
      <label className="editor-check my-runner-share" title={shareableHint}>
        <input type="checkbox" checked={runner.shareable} onChange={event => onToggleShareable(event.target.checked)} disabled={busy} aria-busy={sharing || undefined} />
        Share with teammates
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
    const data = await act({ kind: "create" }, () => api("/api/v1/me/runners", { method: "POST", body: { name: nameCheck.name, shareable } }));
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
          ? "Your jobs run only on your own runners, with your machine's logins."
          : "Connect a machine of your own, and your jobs run on it, with its logins, and nowhere else."}</p>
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
          Share with teammates
        </label>
        <p className="ticket-meta token-role-hint">{shareableHint}</p>
      </div>
      <div className="token-form-actions">
        <Button type="submit" size="sm" disabled={!nameCheck.name || Boolean(nameCheck.error) || busy} aria-busy={creatingBusy || undefined}>
          {creatingBusy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {creatingBusy ? "Creating" : "Create runner"}
        </Button>
        <Button type="button" variant="ghost" size="sm" onClick={() => { setCreating(false); setFailure(""); }} disabled={busy}>Cancel</Button>
      </div>
    </form>}
    {created && <NewRunnerReveal created={created} onDone={() => setCreated(null)} />}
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
      onAskRemove={() => setConfirming(runner.name)}
      onCancel={() => setConfirming("")}
      onRemove={() => act({ kind: "remove", name: runner.name }, () => api(`/api/v1/me/runners/${encodeURIComponent(runner.name)}`, { method: "DELETE" }))}
    />)}</ul>}
  </section>;
}
