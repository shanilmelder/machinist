import React, { useCallback, useEffect, useId, useRef, useState } from "react";
import { Check, Copy, Download } from "lucide-react";
import { api, SignedOutError } from "./api.js";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { copyText } from "@/lib/clipboard";

// The guide to setting up a runner: in Docker, from files the control plane
// writes and offers as a ZIP, or straight on a machine with its own logins.

// runnerSignIns are the ways a Docker runner's agents sign in, by the name the
// sample API takes. where says how to get the variable's value.
export const runnerSignIns = [
  { key: "claude", label: "Claude subscription", where: <>Run <code>claude setup-token</code> on any machine with Claude Code, sign in, and copy the token it prints. It uses your own subscription, so for a runner the whole team shares, use an API key.</> },
  { key: "anthropic", label: "Anthropic API key", where: <>Make a key in the Claude Console. Its owner is billed for every job.</> },
  { key: "openai", label: "OpenAI API key (Codex)", where: <>Make a key in the OpenAI dashboard. Its owner is billed for every job.</> },
];

// name is the runner's, which keeps two on one machine apart.
export function runnerSampleURL(signIn, { name, zip = false } = {}) {
  const query = new URLSearchParams({ agent: signIn, ...(name ? { name } : {}) });
  return `/api/v1/runners/sample${zip ? ".zip" : ""}?${query}`;
}

// onlyThisMachine is true for an address such as 127.0.0.1, which inside a
// container means the container itself.
export function onlyThisMachine(controlPlane) {
  try {
    const { hostname } = new URL(controlPlane);
    return hostname === "localhost" || hostname.endsWith(".localhost") || hostname === "[::1]" || hostname.startsWith("127.");
  } catch {
    return false;
  }
}

const tokenPlaceholder = "<runner token>";

export const copyEnvCommand = "cp .env.example .env";

// dockerStartCommands starts the runner. It pulls the job images itself, the
// first time a job needs each.
export function dockerStartCommands() {
  return ["docker compose up -d", "docker compose logs -f runner"].join("\n");
}

// machineRunnerSetup runs the machinist binary itself, with the logins already
// on the machine.
export function machineRunnerSetup(controlPlane, token) {
  return {
    config: [
      `control_plane: ${controlPlane}`,
      "token_file: .machinist/runner.token",
      "slots: 2",
      "# Run agents with this machine's own logins (claude, codex).",
      "login: true",
    ].join("\n"),
    save: `(umask 077; mkdir -p .machinist && printf '%s' '${token || tokenPlaceholder}' > .machinist/runner.token)`,
    start: "machinist runner start",
  };
}

export function CopyBlock({ label, code }) {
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
      setCopied(false);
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

function Step({ title, children }) {
  return <li className="runner-step">
    <h3 className="runner-step-title">{title}</h3>
    {children}
  </li>;
}

function TokenStep({ token }) {
  return token
    ? <CopyBlock label="Runner token, for .env" code={`MACHINIST_RUNNER_TOKEN=${token}`} />
    : <p className="ticket-meta"><code>MACHINIST_RUNNER_TOKEN</code> is the token shown once when you add a runner.</p>;
}

function DockerSetup({ name, token, status, onSignedOut }) {
  const [signIn, setSignIn] = useState(runnerSignIns[0].key);
  const [sample, setSample] = useState(null);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const id = useId();
  const signedOut = useRef(onSignedOut);
  signedOut.current = onSignedOut;
  useEffect(() => {
    const request = new AbortController();
    setError("");
    api(runnerSampleURL(signIn, { name }), { signal: request.signal }).then(setSample, failure => {
      if (request.signal.aborted) return;
      if (failure instanceof SignedOutError) signedOut.current?.();
      else setError(failure.message);
    });
    return () => request.abort();
  }, [signIn, name, attempt]);
  const retry = useCallback(() => setAttempt(count => count + 1), []);
  if (error) return <ErrorBanner message={error} onRetry={retry} />;
  if (!sample) return <div role="status" aria-busy="true" className="runner-setup-loading"><span className="sr-only">Loading the setup</span><span className="skeleton skeleton-title" aria-hidden="true" /><span className="skeleton skeleton-meta" aria-hidden="true" /></div>;

  const chosen = runnerSignIns.find(option => option.key === signIn);
  return <>
    <p className="ticket-meta">Each job runs in a fresh container of its own. You need Docker Desktop, or Docker Engine with Compose.</p>
    <ol className="runner-steps">
      <Step title="Download the files">
        <div>
          <label className="field-label" htmlFor={`${id}-sign-in`}>How its agents sign in</label>
          <Select id={`${id}-sign-in`} className="runner-sign-in" value={signIn} onChange={setSignIn}>
            {runnerSignIns.map(option => <option key={option.key} value={option.key}>{option.label}</option>)}
          </Select>
        </div>
        <div>
          <Button asChild size="sm"><a href={runnerSampleURL(signIn, { name, zip: true })} download="machinist-runner.zip"><Download className="size-4" aria-hidden="true" />Download sample runner</a></Button>
        </div>
        <p className="ticket-meta">Unzip it into a folder of its own on the machine that will do the jobs. It holds <code>.env.example</code>, <code>compose.yaml</code>, <code>runner.yaml</code> and a README with these steps.</p>
        <details className="runner-files">
          <summary>See the files</summary>
          <div className="empty-panel-snippets">{sample.files.filter(file => file.name !== "README.md").map(file => <CopyBlock key={file.name} label={file.name} code={file.content} />)}</div>
        </details>
        {!sample.images_known && <p className="page-warning">This control plane doesn&rsquo;t say where its runner images are. Replace <code>registry.example.com/machinist</code> and <code>VERSION</code> in <code>compose.yaml</code> and <code>runner.yaml</code>, or ask an admin to set <code>server.runner_image</code>.</p>}
        {onlyThisMachine(sample.control_plane) && <p className="page-warning">A container can&rsquo;t reach <code>{sample.control_plane}</code>. Set <code>control_plane</code> in <code>runner.yaml</code> to an address other machines can use, or set the runner up on this machine without Docker.</p>}
      </Step>
      <Step title="Fill in .env">
        <CopyBlock label="In that folder" code={copyEnvCommand} />
        <TokenStep token={token} />
        <p className="ticket-meta"><code>{sample.variable}</code>: {chosen.where}</p>
        <p className="ticket-meta">Keep <code>.env</code> private and out of Git.</p>
      </Step>
      <Step title="Start it">
        <p className="ticket-meta">On a Mac, first change <code>{sample.data_directory}</code> to a folder under <code>/Users</code> in both YAML files.</p>
        <CopyBlock label="Start the runner" code={dockerStartCommands()} />
      </Step>
      <ConnectedStep status={status} logs={<><code>docker compose logs runner</code> says why, such as a variable that is empty</>} />
    </ol>
    <p className="ticket-meta">After changing <code>.env</code>, run <code>docker compose up -d</code> again; after changing <code>runner.yaml</code>, run <code>docker compose restart</code>. Both interrupt its jobs.</p>
  </>;
}

function MachineSetup({ token, controlPlane, status }) {
  const setup = machineRunnerSetup(controlPlane, token);
  return <>
    <p className="ticket-meta">Jobs run as you, with this machine&rsquo;s tools and logins, and no container around them. You need macOS or Linux, the <code>machinist</code> binary, and <code>claude</code> or <code>codex</code> signed in. Projects that name an image need a Docker runner.</p>
    <ol className="runner-steps">
      <Step title="Save the configuration in a folder of its own"><CopyBlock label="runner.yaml" code={setup.config} /></Step>
      <Step title="Save the token">
        <CopyBlock label="In that folder" code={setup.save} />
        {!token && <p className="ticket-meta">The token is shown once when you add a runner.</p>}
      </Step>
      <Step title="Start it"><CopyBlock label="Start the runner" code={setup.start} /></Step>
      <ConnectedStep status={status} logs="the runner's output says why" />
    </ol>
  </>;
}

function ConnectedStep({ status, logs }) {
  return <Step title="Check that it connects">
    {status && <div>{status}</div>}
    <p className="ticket-meta">It shows as online on this page within a minute. If it doesn&rsquo;t, {logs}.</p>
  </Step>;
}

const setupKinds = [["docker", "In Docker"], ["machine", "On this machine"]];

// RunnerSetup is the guide. name and token are the runner's, when it was just made,
// and status shows whether that runner has connected.
export function RunnerSetup({ name, token, controlPlane, status, onSignedOut }) {
  const [kind, setKind] = useState("docker");
  const id = useId();
  const address = controlPlane || (typeof window !== "undefined" && window.location?.origin) || "http://localhost:7331";
  return <div className="runner-setup">
    <div className="dashboard-tabs" role="tablist" aria-label="Where the runner runs">
      {setupKinds.map(([key, label]) => <button key={key} type="button" role="tab" id={`${id}-${key}`} aria-selected={kind === key} aria-controls={`${id}-panel`}
        className={kind === key ? "dashboard-tab dashboard-tab-active" : "dashboard-tab"} onClick={() => setKind(key)}>{label}</button>)}
    </div>
    <div role="tabpanel" id={`${id}-panel`} aria-labelledby={`${id}-${kind}`} className="runner-setup-panel">
      {kind === "docker"
        ? <DockerSetup name={name} token={token} status={status} onSignedOut={onSignedOut} />
        : <MachineSetup token={token} controlPlane={address} status={status} />}
    </div>
  </div>;
}
