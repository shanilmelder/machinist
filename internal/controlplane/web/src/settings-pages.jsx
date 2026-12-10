import React, { Fragment, useCallback, useEffect, useRef, useState } from "react";
import { Blocks, Check, ChevronRight, CircleAlert, CirclePause, Columns3, Copy, ExternalLink, FileCode2, FileText, GitFork, LoaderCircle, Pencil, Plug, Plus, RefreshCw, Repeat, ShieldCheck, ShieldOff, Star, Terminal, Trash2, X, Zap } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { copyText } from "@/lib/clipboard";
import { cn } from "@/lib/utils";
import { api, SignedOutError } from "./api.js";
import { AgentBadge, AgentBadges } from "./agent-badge.jsx";
import { agentSummary, harnessLabel } from "./agents.js";
import { relativeTime } from "./display.jsx";
import { HarnessMark } from "./harness-mark.jsx";
import { pipelineInputs } from "./new-job.js";
import { agentFrontMatter, agentOverridden, budgetText, dayLabel, durationShort, githubLine, groupAgents, pollLabel, roleLabel, scopeLabel, sortedEntries, stepKind, stepKindLabel, stepNodePreview, tokenKind, tokenKinds, tokenLine, tokenPrefixLabel, validateTokenName } from "./settings.js";
import { sentence, SettingsHead } from "./setup-page.jsx";
import { AgentDialog, ConfirmDialog, FileDialog, McpServerDialog } from "./factory-dialogs.jsx";
import { bodyVariables, discoveryBusy, discoveryStatus, isMcpPath, mcpName, serverSummary } from "./mcp-servers.js";
import { PipelineEditor } from "./pipeline-editor-page.jsx";
import { BlockEditor } from "./block-editor-page.jsx";
import { copyName, fileKind, newPipelineHref, pipelineEditHref, blockEditHref, newBlockHref } from "./pipeline-editor.js";

// resourceCache keeps the last loaded response per API key so switching
// Settings tabs renders immediately while revalidating in the background.
const resourceCache = new Map();
let cacheGeneration = 0;

export function clearSettingsCache() {
  cacheGeneration++;
  resourceCache.clear();
}

// useResource loads what a page shows from one or more API routes.
export function useResource(paths, onSignedOut, { formatError = sentence } = {}) {
  const key = paths.join(" ");
  const [data, setDataState] = useState(() => resourceCache.get(key) ?? null);
  const [error, setError] = useState("");
  const [refreshing, setRefreshing] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const version = useRef(0);
  const mounted = useRef(true);
  const onSignedOutRef = useRef(onSignedOut);
  onSignedOutRef.current = onSignedOut;
  const formatErrorRef = useRef(formatError);
  formatErrorRef.current = formatError;

  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  const setData = useCallback(next => {
    version.current += 1;
    setDataState(prev => {
      const value = typeof next === "function" ? next(prev) : next;
      if (value === null || value === undefined) resourceCache.delete(key);
      else resourceCache.set(key, value);
      return value;
    });
    setRefreshing(false);
  }, [key]);

  const fetchAll = useCallback(async ({ manual = false, bumpVersion = false } = {}) => {
    const generation = cacheGeneration;
    if (bumpVersion) version.current += 1;
    const requestVersion = version.current;
    if (manual) setRetrying(true);
    else setRefreshing(true);
    try {
      const found = await Promise.all(key.split(" ").map(path => api(path)));
      if (!mounted.current || generation !== cacheGeneration || requestVersion !== version.current) return;
      resourceCache.set(key, found);
      setDataState(found);
      setError("");
    } catch (failure) {
      if (!mounted.current || generation !== cacheGeneration || requestVersion !== version.current) return;
      if (failure instanceof SignedOutError) onSignedOutRef.current?.();
      else setError(formatErrorRef.current(failure.message));
    } finally {
      if (manual && mounted.current) setRetrying(false);
      else if (mounted.current && generation === cacheGeneration && requestVersion === version.current) setRefreshing(false);
    }
  }, [key]);

  useEffect(() => {
    fetchAll();
  }, [fetchAll]);

  const retry = useCallback(() => fetchAll({ manual: true }), [fetchAll]);
  const reload = useCallback(() => fetchAll({ manual: false, bumpVersion: true }), [fetchAll]);

  return { data, error, refreshing, retrying, retry, reload, setData };
}

function FactsSkeleton({ rows }) {
  return <dl className="list settings-facts" aria-hidden="true">
    {rows.map(([labelWidth, valueWidth, hintWidth], index) => <div key={index} className="settings-fact">
      <dt><span className="skeleton skeleton-label" style={{ width: labelWidth }} /></dt>
      <dd className="skeleton-stack">
        <span className="skeleton skeleton-title" style={{ width: valueWidth }} />
        {hintWidth && <span className="skeleton skeleton-text" style={{ width: hintWidth }} />}
      </dd>
    </div>)}
  </dl>;
}

function GitHubSkeleton() {
  return <div className="settings-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Asking GitHub</span>
    <FactsSkeleton rows={[
      ["64px", "124px", "72%"],
      ["88px", "184px", "60%"],
      ["82px", "54px", "68%"],
    ]} />
    <section className="settings-section" aria-hidden="true">
      <span className="skeleton skeleton-heading" />
      <span className="skeleton skeleton-text" style={{ width: "68%" }} />
      <ul className="list">
        {[["152px", "48px"], ["132px", "56px"]].map(([repoWidth, branchWidth], index) => <li key={index} className="settings-row">
          <div className="settings-row-main">
            <span className="skeleton skeleton-title" style={{ width: repoWidth }} />
            <span className="skeleton skeleton-label" style={{ width: branchWidth }} />
          </div>
          <span className="skeleton skeleton-pill" />
        </li>)}
      </ul>
    </section>
  </div>;
}

function LinearSkeleton() {
  return <div className="settings-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Loading Linear</span>
    <FactsSkeleton rows={[
      ["76px", "136px", "64%"],
      ["96px", "172px", "54%"],
      ["64px", "96px", ""],
      ["88px", "112px", ""],
    ]} />
  </div>;
}

function TokensSkeleton() {
  return <div className="settings-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Loading tokens</span>
    <ul className="list" aria-hidden="true">
      {[["92px", "64px"], ["116px", "72px"], ["84px", "68px"]].map(([nameWidth, pillWidth], index) => <li key={index} className="settings-row token-row">
        <div className="settings-row-main">
          <span className="skeleton skeleton-title" style={{ width: nameWidth }} />
          <span className="skeleton skeleton-pill" style={{ width: pillWidth }} />
        </div>
        <div className="token-actions">
          <span className="skeleton skeleton-button-sm" />
          <span className="skeleton skeleton-button-sm" style={{ width: "64px" }} />
        </div>
        <div className="token-times">
          <span className="skeleton skeleton-meta" style={{ width: "104px" }} />
          <span className="skeleton skeleton-meta" style={{ width: "124px" }} />
          <span className="skeleton skeleton-meta" style={{ width: "112px" }} />
        </div>
      </li>)}
    </ul>
  </div>;
}

function PipelinesSkeleton() {
  return <div className="settings-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Loading pipelines</span>
    <section className="settings-section" aria-hidden="true">
      <span className="skeleton skeleton-heading" style={{ width: "76px" }} />
      <ul className="preset-cards">
        {[["88px", "58%"], ["108px", "48%"]].map(([nameWidth, descWidth], cardIndex) => <li key={cardIndex} className="panel preset-card">
          <div className="preset-card-head">
            <div className="settings-row-main">
              <span className="skeleton skeleton-title" style={{ width: nameWidth }} />
              <span className="skeleton skeleton-pill" style={{ width: "62px" }} />
            </div>
            <span className="skeleton skeleton-text" style={{ width: descWidth }} />
          </div>
          <div className="pipeline preset-pipeline">
            <div className="skeleton-pipeline-nodes">
              {[0, 1, 2].map(stepIndex => <Fragment key={stepIndex}>
                {stepIndex > 0 && <span className="pipeline-edge" />}
                <div className="skeleton-pipeline-node">
                  <span className="skeleton skeleton-title" style={{ width: stepIndex === 1 ? "78px" : "64px" }} />
                  <span className="skeleton skeleton-meta" style={{ width: "56px" }} />
                </div>
              </Fragment>)}
            </div>
          </div>
        </li>)}
      </ul>
    </section>
    <section className="settings-section" aria-hidden="true">
      <span className="skeleton skeleton-heading" style={{ width: "68px" }} />
      <ul className="list">
        {[["96px", "148px"], ["84px", "132px"], ["112px", "120px"]].map(([nameWidth, summaryWidth], index) => <li key={index} className="skeleton-agent-row">
          <span className="skeleton skeleton-dot" />
          <span className="skeleton skeleton-dot" />
          <span className="skeleton skeleton-title" style={{ width: nameWidth }} />
          <span className="skeleton skeleton-meta" style={{ width: summaryWidth }} />
        </li>)}
      </ul>
    </section>
  </div>;
}

function OnOff({ on, labels = ["On", "Off"] }) {
  return <span className={`pill ${on ? "pill-success" : ""}`}>{on ? labels[0] : labels[1]}</span>;
}

// Facts is a list of settings, a name beside each value.
function Facts({ label, children }) {
  return <dl className="list settings-facts" aria-label={label}>{children}</dl>;
}

function Fact({ name, children, hint }) {
  return <div className="settings-fact">
    <dt>{name}</dt>
    <dd>{children}{hint && <p className="ticket-meta">{hint}</p>}</dd>
  </div>;
}

function DocsLink({ href, children }) {
  return <a className="settings-link" href={href} target="_blank" rel="noreferrer">{children}<ExternalLink className="size-3" aria-hidden="true" /></a>;
}

const docs = "https://github.com/owainlewis/machinist/blob/main/docs/";

export function GitHubPage({ onSignedOut }) {
  const { data, error, refreshing, retrying, retry } = useResource(["/api/v1/settings/github"], onSignedOut);
  const settings = data?.[0];
  const issues = settings?.github_issues;
  const loading = !settings && !error;
  return <>
    <SettingsHead title="GitHub" sub={settings && githubLine(settings)} loading={loading} refreshing={Boolean(settings && refreshing)} />
    {error && <ErrorBanner message={error} onRetry={retry} retrying={retrying} />}
    {loading && <GitHubSkeleton />}
    {settings && <>
      <Facts label="GitHub settings">
        <Fact name="Handle" hint={settings.app
          ? "github.handle: jobs' commits are authored as this login. The app pushes and comments as its bot."
          : "github.handle: the login that owns the token. Jobs commit and comment under it."}><code>{settings.handle}</code></Fact>
        {settings.app
          ? <Fact name="GitHub App" hint={settings.app.error ? "" : `github.app.id ${settings.app.id}. The private key stays in its file.`}>
            {settings.app.error
              ? <span className="form-error">{sentence(`Machinist cannot reach the GitHub App: ${settings.app.error}`)}</span>
              : <span className="settings-inline">{settings.app.name}{settings.app.install_url && <DocsLink href={settings.app.install_url}>Install on more repositories</DocsLink>}</span>}
          </Fact>
          : <Fact name="GitHub App" hint="Set github.app in config.yaml so each run gets a token for its repository alone, and commits as the app.">
            <span className="settings-inline"><OnOff on={false} labels={["Set", "Not set"]} /><DocsLink href={`${docs}github-app.md`}>Read how</DocsLink></span>
          </Fact>}
        <Fact name="Auto-merge" hint={settings.auto_merge ? "github.auto_merge: merges low-risk pull requests once checks, review, and the merge gate pass." : "github.auto_merge is false (observe mode): the merge gate still evaluates and comments on every pull request, and nothing merges automatically."}>
          <OnOff on={settings.auto_merge} labels={["On", "Observe mode"]} />
        </Fact>
      </Facts>
      <section className="settings-section" aria-labelledby="github-issues-title">
        <div className="section-head">
          <h2 id="github-issues-title" className="chart-title">GitHub Issues</h2>
          <OnOff on={Boolean(issues?.enabled)} />
        </div>
        {issues?.enabled
          ? <>
            <p className="page-note">Open GitHub issues with the trigger label start jobs when labeled by an allowed user.</p>
            <Facts label="GitHub Issues settings">
              <Fact name="Trigger label" hint="github_issues.label: applying this label to an open issue queues a job."><code>{issues.label}</code></Fact>
              {issues.in_progress_label && <Fact name="In-progress label" hint="github_issues.in_progress_label: applied while a job is running."><code>{issues.in_progress_label}</code></Fact>}
              <Fact name="Watched repositories" hint="Open issues in these repositories are polled.">
                <ul className="settings-values">{(issues.repositories || []).map(repo => <li key={repo}><code>{repo}</code></li>)}</ul>
              </Fact>
              <Fact name="Allowed users" hint="Only their label applications and follow-up comments start jobs.">
                <ul className="settings-values">{(issues.allowed_users || []).map(user => <li key={user}><code>{user}</code></li>)}</ul>
              </Fact>
              {(issues.pipeline || issues.preset) && <Fact name="Pipeline"><code>{issues.pipeline || issues.preset}</code></Fact>}
              {issues.poll_seconds > 0 && <Fact name="Poll interval">{pollLabel(issues.poll_seconds)}</Fact>}
              {issues.max_jobs_per_hour > 0 && <Fact name="Limit">{issues.max_jobs_per_hour} jobs an hour</Fact>}
            </Facts>
          </>
          : <p className="page-note">
            Off. Add a <code>github_issues</code> section to config.yaml with <code>allowed_users</code> and run <code>machinist reload</code> to start jobs from labeled GitHub issues.{" "}
            <DocsLink href={issues?.docs || `${docs}github-issues.md#set-it-up`}>Read the setup guide</DocsLink>
          </p>}
      </section>
      <section className="settings-section" aria-labelledby="branches-title">
        <h2 id="branches-title" className="chart-title">Default branches</h2>
        <p className="page-note">Branch protection is what stops a pull request merging before its checks pass. Machinist does not change it.</p>
        {settings.repositories.length
          ? <ul className="list">{settings.repositories.map(repo => <BranchRow key={repo.repo} repo={repo} />)}</ul>
          : <p className="empty">No repositories yet. Connect one on the <a href="#/settings/repositories">Repositories</a> page.</p>}
      </section>
    </>}
  </>;
}

function BranchRow({ repo }) {
  const Icon = repo.protected ? ShieldCheck : ShieldOff;
  return <li className="settings-row">
    <div className="settings-row-main">
      <strong>{repo.repo}</strong>
      {repo.default_branch && <span className="ticket-meta"><code>{repo.default_branch}</code></span>}
    </div>
    {!repo.problem && (repo.empty
      ? <span className="pill pill-info">No commits yet</span>
      : <span className={`pill ${repo.protected ? "pill-success" : "pill-warning"}`}><Icon className="size-3.5" aria-hidden="true" />{repo.protected ? "Protected" : "Not protected"}</span>)}
    {(repo.problem || repo.warnings.length > 0) && <ul className="settings-warnings">
      {repo.problem && <li className="form-error">{sentence(repo.problem)}</li>}
      {repo.warnings.map(warning => <li key={warning}><CircleAlert className="size-3.5" aria-hidden="true" />{warning}</li>)}
    </ul>}
  </li>;
}

export function LinearPage({ onSignedOut }) {
  const { data, error, refreshing, retrying, retry } = useResource(["/api/v1/settings/linear"], onSignedOut);
  const linear = data?.[0];
  const loading = !linear && !error;
  const projects = linear?.projects || [];
  const teams = linear?.teams || [];
  return <>
    <SettingsHead
      title="Linear"
      sub={linear && (linear.enabled ? "Issues assigned to the Machinist app start jobs." : "Off. Jobs start from the web app, the API and schedules.")}
      loading={loading}
      refreshing={Boolean(linear && refreshing)}
      actionPlaceholder={<span className="skeleton skeleton-pill" aria-hidden="true" />}
    >
      {linear && <OnOff on={linear.enabled} />}
    </SettingsHead>
    {error && <ErrorBanner message={error} onRetry={retry} retrying={retrying} />}
    {loading && <LinearSkeleton />}
    {linear && !linear.enabled && <section className="panel settings-howto" aria-labelledby="linear-howto">
      <h2 id="linear-howto" className="chart-title">Turn on Linear</h2>
      <ol>
        <li>Make a Linear app for Machinist with client credentials on, and note its user ID.</li>
        <li>Set <EnvNames names={linear.credential_env} /> where the control plane runs. Machinist gets and renews its own access token. They never go in config.yaml.</li>
        <li>In config.yaml, add a <code>linear</code> section with <code>app_user_id</code>, <code>allowed_users</code> and <code>projects</code> or <code>teams</code>, which maps each project or team key to a repository.</li>
        <li>Restart the control plane if you changed environment variables, or run <code>machinist reload</code>, and assign a test issue to the app.</li>
      </ol>
      <DocsLink href={linear.docs}>Read the setup guide</DocsLink>
    </section>}
    {linear?.enabled && <>
      <Facts label="Linear settings">
        <Fact name="App user" hint="Assigning an issue to this Linear user starts a job."><code>{linear.app_user_id}</code></Fact>
        <Fact name="Allowed users" hint="Only their assignments start jobs.">
          <ul className="settings-values">{linear.allowed_users.map(user => <li key={user}><code>{user}</code></li>)}</ul>
        </Fact>
        <Fact name="Pipeline"><code>{linear.pipeline || linear.preset}</code></Fact>
        <Fact name="Poll interval">{pollLabel(linear.poll_seconds)}</Fact>
        <Fact name="Limit">{linear.max_jobs_per_hour} jobs an hour</Fact>
        <Fact name="Sign-in" hint={linear.renews ? "Machinist gets and renews its own access token. The secret is never shown." : "A fixed access token, read from the environment. It is never shown."}><EnvNames names={linear.credential_env} /></Fact>
      </Facts>
      {projects.length > 0 && <section className="settings-section" aria-labelledby="linear-projects-title">
        <h2 id="linear-projects-title" className="chart-title">Projects</h2>
        <p className="page-note">{teams.length > 0 ? "An issue works in its project's repository. Project mappings take precedence over team mappings." : "An issue works in its project's repository. Issues from other projects are ignored."}</p>
        <ul className="list">{projects.map(project => <li key={project.project} className="settings-row settings-map"><strong>{project.project}</strong><span aria-hidden="true">→</span><span>{project.repo}</span></li>)}</ul>
      </section>}
      {teams.length > 0 && <section className="settings-section" aria-labelledby="teams-title">
        <h2 id="teams-title" className="chart-title">Teams</h2>
        <p className="page-note">{projects.length > 0 ? "An issue whose project is not mapped above works in its team's repository. Issues matching neither are ignored." : "An issue works in its team's repository. Issues from other teams are ignored."}</p>
        <ul className="list">{teams.map(team => <li key={team.team} className="settings-row settings-map"><strong>{team.team}</strong><span aria-hidden="true">→</span><span>{team.repo}</span></li>)}</ul>
      </section>}
      {projects.length === 0 && teams.length === 0 && <section className="settings-section" aria-labelledby="teams-title">
        <h2 id="teams-title" className="chart-title">Projects and teams</h2>
        <p className="empty">No projects or teams are mapped. Add <code>projects</code> or <code>teams</code> to the <code>linear</code> section of config.yaml, mapping each project or team key to its repository.</p>
      </section>}
    </>}
  </>;
}

function EnvNames({ names }) {
  return names.map((name, index) => <Fragment key={name}>{index > 0 && " and "}<code>{name}</code></Fragment>);
}

export function TokensPage({ onSignedOut }) {
  const { data, error, refreshing, retrying, retry, setData } = useResource(["/api/v1/tokens"], onSignedOut);
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [kind, setKind] = useState("operator");
  const [revealed, setRevealed] = useState(null);
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState("");
  const [confirming, setConfirming] = useState(null);
  const [showRevoked, setShowRevoked] = useState(false);
  const [busyAction, setBusyAction] = useState(null);
  const [failure, setFailure] = useState("");
  const copyTimer = useRef(null);
  const busy = Boolean(busyAction);
  const creatingBusy = busyAction?.kind === "create";
  const tokens = data?.[0].tokens;
  const activeTokens = tokens ? tokens.filter(token => !token.revoked_at) : null;
  const revokedTokens = tokens ? tokens.filter(token => Boolean(token.revoked_at)) : [];
  const nameCheck = validateTokenName(name);
  const selectedKind = tokenKind(kind);

  useEffect(() => () => { window.clearTimeout(copyTimer.current); }, []);

  function openCreate() {
    setCreating(true);
    setConfirming(null);
    setFailure("");
  }

  function closeCreate() {
    setCreating(false);
    setName("");
    setKind("operator");
    setFailure("");
  }

  function dismissRevealed() {
    window.clearTimeout(copyTimer.current);
    setRevealed(null);
    setCopied(false);
    setCopyError("");
  }

  async function copyToken() {
    if (!revealed) return;
    setCopyError("");
    try {
      await copyText(revealed.token);
      setCopied(true);
      window.clearTimeout(copyTimer.current);
      copyTimer.current = window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
      setCopyError("Could not copy automatically. Select the token and copy it.");
    }
  }

  async function create(event) {
    event.preventDefault();
    if (!nameCheck.name || nameCheck.error || busy) return;
    setBusyAction({ kind: "create" });
    setFailure("");
    try {
      const body = { name: nameCheck.name, role: selectedKind.role };
      if (selectedKind.scope) body.scope = selectedKind.scope;
      const created = await api("/api/v1/tokens", { method: "POST", body });
      setData([{ tokens: created.tokens }]);
      window.clearTimeout(copyTimer.current);
      setRevealed({ token: created.token, name: created.name, role: created.role, scope: created.scope, action: "created" });
      setCopied(false);
      setCopyError("");
      setCreating(false);
      setName("");
      setKind("operator");
      setConfirming(null);
      setFailure("");
    } catch (problem) {
      if (problem instanceof SignedOutError) onSignedOut();
      else setFailure(sentence(problem.message));
    } finally {
      setBusyAction(null);
    }
  }

  async function regenerate(token) {
    setBusyAction({ kind: "regenerate", name: token.name });
    setFailure("");
    try {
      const next = await api(`/api/v1/tokens/${encodeURIComponent(token.name)}/regenerate`, { method: "POST" });
      setData([{ tokens: next.tokens }]);
      window.clearTimeout(copyTimer.current);
      setRevealed({ token: next.token, name: next.name, role: next.role, scope: next.scope, action: "regenerated" });
      setCopied(false);
      setCopyError("");
      setConfirming(null);
      setFailure("");
    } catch (problem) {
      if (problem instanceof SignedOutError) onSignedOut();
      else setFailure(sentence(problem.message));
    } finally {
      setBusyAction(null);
    }
  }

  async function revoke(token) {
    setBusyAction({ kind: "revoke", name: token.name });
    setFailure("");
    try {
      const next = await api(`/api/v1/tokens/${encodeURIComponent(token.name)}`, { method: "DELETE" });
      if (!next) { onSignedOut(); return; }
      setData([next]);
      if (revealed?.name === token.name) dismissRevealed();
      setFailure("");
      setConfirming(null);
    } catch (problem) {
      if (problem instanceof SignedOutError) onSignedOut();
      else setFailure(sentence(problem.message));
    } finally {
      setBusyAction(null);
    }
  }

  const loading = !tokens && !error;
  return <>
    <SettingsHead
      title="Tokens"
      sub={tokens && tokenLine(tokens)}
      loading={loading}
      refreshing={Boolean(tokens && refreshing)}
      actionPlaceholder={<span className="skeleton skeleton-button" aria-hidden="true" />}
    >
      {tokens && !creating && <Button size="sm" onClick={openCreate} disabled={busy}><Plus className="size-4" aria-hidden="true" />New token</Button>}
    </SettingsHead>
    <p className="page-note">People, bots, and runners authenticate with tokens. Only a token's hash and short prefix are kept, so each full token is shown once, when it is made.</p>
    {creating && <form className="panel token-form" aria-label="New token" onSubmit={create}>
      <div className="token-form-fields">
        <div>
          <label className="field-label" htmlFor="token-name">Name</label>
          <input id="token-name" className="field-control" value={name} onChange={event => setName(event.target.value)} placeholder="e.g. owain, grokbot, or mac-mini" autoComplete="off" autoFocus disabled={busy} />
          {nameCheck.error && <p className="form-error">{nameCheck.error}</p>}
        </div>
        <div>
          <label className="field-label" htmlFor="token-role">Role</label>
          <Select id="token-role" value={kind} onChange={setKind} disabled={busy}>
            {tokenKinds.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </Select>
          <p className="ticket-meta token-role-hint">{selectedKind.hint}</p>
        </div>
      </div>
      <div className="token-form-actions">
        <Button type="submit" size="sm" disabled={!nameCheck.name || Boolean(nameCheck.error) || busy} aria-busy={creatingBusy || undefined}>
          {creatingBusy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {creatingBusy ? "Creating" : "Create token"}
        </Button>
        <Button type="button" variant="ghost" size="sm" onClick={closeCreate} disabled={busy}>Cancel</Button>
      </div>
    </form>}
    {revealed && <section className="panel token-reveal" aria-label="New token value">
      <div className="token-reveal-head">
        <div>
          <strong>{revealed.action === "regenerated" ? `Regenerated token for ${revealed.name}` : `Token created for ${revealed.name}`}</strong>
          <p className="ticket-meta">Copy this token now. It won't be shown again.</p>
        </div>
        <Button type="button" variant="ghost" size="sm" onClick={dismissRevealed} aria-label="Dismiss token"><X className="size-3.5" aria-hidden="true" />Done</Button>
      </div>
      <div className="token-reveal-value">
        <code className="token-secret">{revealed.token}</code>
        <Button type="button" variant="outline" size="sm" onClick={copyToken}>
          {copied ? <><Check className="size-3.5" aria-hidden="true" />Copied</> : <><Copy className="size-3.5" aria-hidden="true" />Copy</>}
        </Button>
      </div>
      {copyError && <p className="form-error" role="alert">{copyError}</p>}
    </section>}
    {error && <ErrorBanner message={error} onRetry={retry} retrying={retrying} />}
    {failure && <ErrorBanner message={failure} />}
    {loading && <TokensSkeleton />}
    {activeTokens && (activeTokens.length
      ? <ul className="list" aria-label="Tokens">{activeTokens.map(token => <TokenRow key={`${token.name}-${token.created_at}`} token={token} busy={busy} activeAction={busyAction?.name === token.name ? busyAction.kind : ""} confirming={confirming?.name === token.name ? confirming.kind : ""} onAskRegenerate={() => setConfirming({ kind: "regenerate", name: token.name })} onAskRevoke={() => setConfirming({ kind: "revoke", name: token.name })} onCancel={() => setConfirming(null)} onRegenerate={() => regenerate(token)} onRevoke={() => revoke(token)} />)}</ul>
      : <p className="empty">No active tokens.</p>)}
    {revokedTokens.length > 0 && <div className="token-revoked-section">
      <Button type="button" variant="ghost" size="sm" className="token-revoked-toggle" aria-expanded={showRevoked} onClick={() => setShowRevoked(open => !open)}>
        <ChevronRight className={cn("size-3.5 token-revoked-chevron", showRevoked && "token-revoked-chevron-open")} aria-hidden="true" />
        {showRevoked ? `Hide revoked (${revokedTokens.length})` : `Show revoked (${revokedTokens.length})`}
      </Button>
      {showRevoked && <ul className="list" aria-label="Revoked tokens">{revokedTokens.map((token, index) => <TokenRow key={`${token.name}-${token.created_at}-${index}`} token={token} />)}</ul>}
    </div>}
  </>;
}

function TokenRow({ token, busy, activeAction = "", confirming, onAskRegenerate, onAskRevoke, onCancel, onRegenerate, onRevoke }) {
  const [role, about] = roleLabel(token.role, token.scope);
  const scope = scopeLabel(token.scope);
  const revoked = Boolean(token.revoked_at);
  const regenerating = activeAction === "regenerate";
  const revoking = activeAction === "revoke";
  return <li className="settings-row token-row" data-revoked={revoked || undefined}>
    <div className="settings-row-main">
      <strong>{token.name}</strong>
      {token.current && <span className="pill pill-info">You</span>}
      <span className="pill" title={about}>{role}</span>
      {scope && <span className="pill" title={scope[1]}>{scope[0]}</span>}
      {token.owner_login && <span className="pill" title={token.role === "runner" ? `@${token.owner_login}'s own runner` : `Acts for @${token.owner_login}: the jobs it starts are theirs`}>@{token.owner_login}</span>}
      {token.shareable && <span className="pill pill-info" title="Also runs jobs for people who have no runner of their own">Shareable</span>}
    </div>
    <div className="token-actions">
      {revoked && <span className="pill pill-danger">Revoked</span>}
      {!revoked && !confirming && <>
        <Button variant="ghost" size="sm" onClick={onAskRegenerate} disabled={busy} aria-label={`Regenerate ${token.name}`}><RefreshCw className="size-3.5" aria-hidden="true" />Regenerate</Button>
        <Button variant="ghost" size="sm" onClick={onAskRevoke} disabled={busy} aria-label={`Revoke ${token.name}`}><Trash2 className="size-3.5" aria-hidden="true" />Revoke</Button>
      </>}
      {confirming === "regenerate" && <span className="token-confirm" role="group" aria-label={`Regenerate ${token.name}?`}>
        <span className="ticket-meta">{token.current ? "Your old token stops working. This browser stays signed in." : token.role === "runner" ? "Its old token stops working; update the runner." : "Its old token stops working."}</span>
        <Button variant="ghost" size="sm" onClick={onCancel} disabled={busy}>Cancel</Button>
        <Button variant="outline" size="sm" onClick={onRegenerate} disabled={busy} aria-busy={regenerating || undefined}>
          {regenerating && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {regenerating ? "Regenerating" : "Regenerate"}
        </Button>
      </span>}
      {confirming === "revoke" && <span className="token-confirm" role="group" aria-label={`Revoke ${token.name}?`}>
        <span className="ticket-meta">{token.current ? "This signs you out." : token.role === "runner" ? "Its runner stops." : token.scope ? "Its API and MCP access ends." : "Its sign-ins end."}</span>
        <Button variant="ghost" size="sm" onClick={onCancel} disabled={busy}>Keep</Button>
        <Button variant="outline" size="sm" className="text-danger" onClick={onRevoke} disabled={busy} aria-busy={revoking || undefined}>
          {revoking && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {revoking ? "Revoking" : "Revoke"}
        </Button>
      </span>}
    </div>
    <dl className="token-times">
      <div><dt>Prefix</dt><dd>{token.prefix ? <code className="token-prefix">{tokenPrefixLabel(token.prefix)}</code> : <span className="token-no-prefix">No prefix</span>}</dd></div>
      <div><dt>Created</dt><dd><time dateTime={token.created_at}>{dayLabel(token.created_at)}</time></dd></div>
      <div><dt>Last used</dt><dd>{token.last_used_at ? <time dateTime={token.last_used_at}>{relativeTime(token.last_used_at)}</time> : "Never"}</dd></div>
      {revoked && <div><dt>Revoked</dt><dd><time dateTime={token.revoked_at}>{dayLabel(token.revoked_at)}</time></dd></div>}
    </dl>
  </li>;
}

function PipelineCard({ pipeline, isDefault, agentsByName, actions = null }) {
  const [selectedIndex, setSelectedIndex] = useState(null);
  const selectedStep = selectedIndex !== null ? pipeline.steps[selectedIndex] : null;
  const timeout = durationShort(pipeline.timeout_millis);
  const runsOn = pipeline.runs_on || [];
  const inputs = pipelineInputs(pipeline);
  const onMerge = pipeline.on_merge || [];
  const toggleStep = index => setSelectedIndex(current => (current === index ? null : index));

  return <li className="panel preset-card">
    <div className="preset-card-head">
      <div className="settings-row-main">
        <strong>{pipeline.name}</strong>
        {isDefault && <span className="pill pill-info">Default</span>}
        {pipeline.extends && <span className="pill preset-extends"><GitFork className="size-3" aria-hidden="true" />extends <code>{pipeline.extends}</code></span>}
        {(pipeline.harness || pipeline.model) && <span className="agent-badge preset-override-badge" data-harness={pipeline.harness || undefined}>
          {pipeline.harness && <HarnessMark harness={pipeline.harness} className="agent-badge-mark" />}
          <span>{pipeline.harness ? harnessLabel(pipeline.harness) : "Model override"}</span>
          {pipeline.model && <span className="agent-badge-model">{pipeline.model}</span>}
        </span>}
        {timeout && <span className="pill">{timeout}</span>}
        {pipeline.budget && <span className="pill" title="What one run may spend on agents">Budget {budgetText(pipeline.budget)}</span>}
        {runsOn.length > 0 && <span className="preset-runs-on" aria-label={`Runs on ${runsOn.join(", ")}`}>
          <span className="ticket-meta">Runs on</span>
          {runsOn.map(label => <span key={label} className="runner-label">{label}</span>)}
        </span>}
      </div>
      {pipeline.description && <p className="ticket-meta">{pipeline.description}</p>}
      {actions && <div className="preset-card-actions">{actions}</div>}
    </div>
    <section className="pipeline preset-pipeline" aria-label={`Pipeline for ${pipeline.name}`}>
      <ol className="preset-step-list" aria-label={`Steps of ${pipeline.name}`}>{pipeline.steps.map((step, index) => {
        const kind = stepKind(step);
        const kindText = stepKindLabel(step);
        const stepTimeout = durationShort(step.timeout_millis || step.gate?.timeout_millis);
        const preview = stepNodePreview(step);
        const selected = selectedIndex === index;
        const overridden = (step.agents || []).some(agent => agentOverridden(agent, agentsByName.get(agent.name)));
        return <li key={`${step.name}-${index}`} data-kind={kind} data-selected={selected || undefined}>
          {index > 0 && <span className="pipeline-edge" aria-hidden="true" />}
          <button type="button" className="pipeline-node preset-pipeline-node" aria-expanded={selected} onClick={() => toggleStep(index)} aria-label={`Inspect step ${index + 1}, ${step.name} (${kindText})`}>
            <span className="preset-step-number" aria-hidden="true">{index + 1}</span>
            <span className="pipeline-name step-name">{step.name}</span>
            <span className="pipeline-meta">
              {kind === "shell" && <Terminal className="size-3 inline-icon" aria-hidden="true" />}
              {kind === "gate" && <CirclePause className="size-3 inline-icon" aria-hidden="true" />}
              {kind === "trigger" && <Zap className="size-3 inline-icon" aria-hidden="true" />}
              {kind === "group" && <Columns3 className="size-3 inline-icon" aria-hidden="true" />}
              {kind === "loop" && <Repeat className="size-3 inline-icon" aria-hidden="true" />}
              {kindText}
              {stepTimeout ? ` · ${stepTimeout}` : ""}
              {step.if ? " · conditional" : ""}
              {overridden ? " · overridden" : ""}
            </span>
            {step.agents?.length > 0 && kind !== "group" && kind !== "loop"
              ? <AgentBadges agents={step.agents} step={step.name} compact className="pipeline-agents" />
              : preview && <span className="pipeline-shell-cmd" title={preview}>{preview}</span>}
          </button>
        </li>;
      })}</ol>
    </section>
    {(inputs.length > 0 || onMerge.length > 0) && <dl className="preset-meta" aria-label={`Metadata for ${pipeline.name}`}>
      {inputs.length > 0 && <div className="preset-meta-row">
        <dt>Inputs</dt>
        <dd>
          <ul className="preset-meta-list">{inputs.map(input => <li key={input.name} className="preset-meta-item">
            <code>{input.name}</code>
            {input.required
              ? <span className="pill pill-warning">Required</span>
              : input.default !== ""
                ? <span className="ticket-meta">default <code>{input.default}</code></span>
                : <span className="ticket-meta">optional</span>}
            {input.description && <span className="ticket-meta">{input.description}</span>}
          </li>)}</ul>
        </dd>
      </div>}
      {onMerge.length > 0 && <div className="preset-meta-row">
        <dt>On merge</dt>
        <dd>
          <ul className="preset-meta-list">{onMerge.map((spec, index) => {
            const target = spec.pipeline || spec.preset;
            const vars = sortedEntries(spec.vars);
            return <li key={`${target}-${index}`} className="preset-meta-item">
              <Zap className="size-3" aria-hidden="true" />
              <code>{target}</code>
              {vars.length > 0 && <span className="preset-meta-vars">{vars.map(([name, value]) => <code key={name}>{name}={value}</code>)}</span>}
            </li>;
          })}</ul>
        </dd>
      </div>}
    </dl>}
    {selectedStep && <StepInspector step={selectedStep} index={selectedIndex} agentsByName={agentsByName} onClose={() => setSelectedIndex(null)} />}
  </li>;
}

function StepInspector({ step, index, agentsByName, onClose }) {
  const kind = stepKind(step);
  const timeout = durationShort(step.timeout_millis || step.gate?.timeout_millis);
  const idleTimeout = durationShort(step.idle_timeout_millis);
  const scripts = step.scripts || [];
  const triggerVars = sortedEntries(step.trigger?.vars);
  const uniqueAgents = [];
  const seen = new Set();
  for (const agent of step.agents || []) {
    const key = `${agent.name}\u0000${agent.harness}\u0000${agent.model || ""}`;
    if (!seen.has(key)) {
      seen.add(key);
      uniqueAgents.push(agent);
    }
  }
  const kindPillClass = kind === "gate" ? "pill pill-warning" : kind === "trigger" ? "pill pill-info" : "pill";
  return <section className="inspector step-inspector" aria-label={`Details for step ${step.name}`}>
    <div className="inspector-head">
      <div className="settings-row-main">
        <span className="preset-step-number" aria-hidden="true">{index + 1}</span>
        <strong className="step-name">{step.name}</strong>
        <span className={kindPillClass}>
          {kind === "gate" && <CirclePause className="size-3" aria-hidden="true" />}
          {kind === "trigger" && <Zap className="size-3" aria-hidden="true" />}
          {stepKindLabel(step)}
        </span>
        {timeout && <span className="ticket-meta">Timeout {timeout}</span>}
        {idleTimeout && <span className="ticket-meta">Idle timeout {idleTimeout}</span>}
        {step.continue_on_error && <span className="pill">Keeps going if it fails</span>}
      </div>
      <Button type="button" variant="ghost" size="sm" onClick={onClose} aria-label="Close step details"><X className="size-3.5" aria-hidden="true" />Close</Button>
    </div>
    {step.if && <div className="inspector-block">
      <h3 className="label">Runs only if</h3>
      <pre className="inspector-code">{step.if}</pre>
    </div>}
    {kind === "loop" && <div className="inspector-block">
      <h3 className="label">Runs in turn until</h3>
      <pre className="inspector-code">{step.loop.until}</pre>
      <p className="field-hint">At most {step.loop.max} {step.loop.max === 1 ? "time" : "times"}. Each step gets <code>MACHINIST_ITERATION</code>, from 1.{step.continue_on_error ? " Running out lets the job go on." : " Running out fails the job."}</p>
    </div>}
    {(kind === "group" || kind === "loop") && <div className="inspector-block">
      <h3 className="label">{kind === "loop" ? "Each time round" : "Runs side by side"}</h3>
      <ul className="inspector-branches">{(kind === "loop" ? step.loop.steps : step.parallel).map(branch => {
        const branchPreview = stepNodePreview(branch);
        return <li key={branch.name}>
          <span className="step-name">{branch.name}</span>
          <span className="ticket-meta">{stepKindLabel(branch)}</span>
          {branch.agents?.length > 0
            ? <AgentBadges agents={branch.agents} step={branch.name} compact />
            : branchPreview && <code className="inspector-branch-cmd" title={branchPreview}>{branchPreview}</code>}
          {branch.if && <span className="ticket-meta">only if <code>{branch.if}</code></span>}
          {branch.task && <span className="ticket-meta">task <code>{branch.task}</code></span>}
          {branch.continue_on_error && <span className="pill">Keeps going if it fails</span>}
        </li>;
      })}</ul>
      {kind === "group" && <p className="field-hint">A branch that fails stops the others, unless it keeps going. Each branch has its own outputs, and later steps can read them.</p>}
    </div>}
    {step.task && <div className="inspector-block">
      <h3 className="label">Task file</h3>
      <pre className="inspector-code">$MACHINIST_DIR/{step.task}</pre>
    </div>}
    {step.hide?.length > 0 && <div className="inspector-block">
      <h3 className="label">Hidden while it runs</h3>
      <pre className="inspector-code">{step.hide.join("\n")}</pre>
    </div>}
    {step.gate && <>
      {step.gate.message && <div className="inspector-block">
        <h3 className="label">Gate message</h3>
        <pre className="inspector-prompt">{step.gate.message}</pre>
      </div>}
      {step.gate.details && <div className="inspector-block">
        <h3 className="label">Details file</h3>
        <span className="inspector-file-label"><FileCode2 className="size-3.5" aria-hidden="true" /><code>{step.gate.details}</code></span>
      </div>}
    </>}
    {step.trigger && <>
      <div className="inspector-block">
        <h3 className="label">Target pipeline</h3>
        <span className="inspector-file-label"><Zap className="size-3.5" aria-hidden="true" /><code>{step.trigger.pipeline || step.trigger.preset}</code></span>
      </div>
      {triggerVars.length > 0 && <div className="inspector-block">
        <h3 className="label">Variables</h3>
        <dl className="inspector-vars">
          {triggerVars.map(([name, value]) => <div key={name} className="inspector-var">
            <dt><code>{name}</code></dt>
            <dd><code>{value}</code></dd>
          </div>)}
        </dl>
      </div>}
    </>}
    {step.run && <div className="inspector-block">
      <h3 className="label">{kind === "agent" ? "Invocation" : "Command"}</h3>
      <pre className="inspector-code">{step.run}</pre>
    </div>}
    {scripts.map(script => <div key={script.path} className="inspector-block">
      <h3 className="inspector-file-label"><FileCode2 className="size-3.5" aria-hidden="true" /><code>{script.path}</code></h3>
      <pre className="inspector-code">{script.content.replace(/\n$/, "")}</pre>
    </div>)}
    {uniqueAgents.map((stepAgent, agentIndex) => {
      const fileAgent = agentsByName.get(stepAgent.name);
      const overridden = agentOverridden(stepAgent, fileAgent);
      const frontMatter = agentFrontMatter(fileAgent);
      return <div key={`${stepAgent.name}-${agentIndex}`} className="inspector-agent">
        <div className="inspector-agent-head">
          <span className="inspector-file-label"><code>{stepAgent.name}</code></span>
          <AgentBadge agent={stepAgent} />
          {overridden && <span className="pill pill-info">Overridden</span>}
          {overridden && fileAgent && <span className="ticket-meta">Agent default: {harnessLabel(fileAgent.harness)}{fileAgent.model ? ` · ${fileAgent.model}` : " default"}</span>}
        </div>
        {frontMatter && <div className="inspector-block">
          <h4 className="label">Front matter</h4>
          <pre className="inspector-code">{`---\n${frontMatter}\n---`}</pre>
        </div>}
        <div className="inspector-block">
          <h4 className="label">Prompt</h4>
          {fileAgent?.prompt
            ? <pre className="inspector-prompt">{fileAgent.prompt}</pre>
            : <p className="ticket-meta">Prompt not available.</p>}
        </div>
      </div>;
    })}
    {!step.run && !step.gate && !step.trigger && !scripts.length && !uniqueAgents.length && <p className="ticket-meta">No command or script details available.</p>}
  </section>;
}

function AgentGroupRow({ group, fileAgentsByName, agentActions = null }) {
  const [open, setOpen] = useState(false);
  const { primary, variants, pipelines, uses, harnesses, prompt } = group;
  const multi = variants.length > 1;
  const usageLabel = !pipelines.length
    ? "No pipeline"
    : pipelines.length <= 3
      ? pipelines.join(", ")
      : `${pipelines.length} pipelines`;

  return <li className="agent-row" data-expanded={open || undefined}>
    <button type="button" className="agent-row-toggle" aria-expanded={open} onClick={() => setOpen(value => !value)}>
      <ChevronRight className="size-4 step-chevron" aria-hidden="true" />
      <span className="agent-row-marks">
        {harnesses.map(harness => <HarnessMark key={harness} harness={harness} className="size-4" />)}
      </span>
      <span className="agent-row-name">
        <strong>{primary.name}</strong>
        {multi && <span className="pill">{variants.length} variants · same prompt</span>}
      </span>
      <span className="agent-row-summary">
        {multi
          ? <span className="ticket-meta">{variants.map(v => v.name).join(", ")}</span>
          : primary.model
            ? <span className="ticket-meta">{harnessLabel(primary.harness)} · <code>{primary.model}</code></span>
            : <span className="ticket-meta">{agentSummary(primary)}</span>}
        <span className="ticket-meta agent-row-usage">{usageLabel}</span>
      </span>
    </button>
    {open && <div className="inspector agent-inspector">
      {multi
        ? <div className="inspector-block">
          <h3 className="label">Variants sharing this prompt</h3>
          <ul className="inspector-variants">{variants.map(variant => {
            const frontMatter = agentFrontMatter(variant);
            const variantPipelines = variant.pipelines || variant.presets || [];
            const variantUses = variant.uses?.length
              ? variant.uses.map(use => ({ ...use, pipeline: use.pipeline || use.preset || "" }))
              : variantPipelines.map(pipeline => ({ pipeline, step: "", harness: variant.harness, model: variant.model || "" }));
            return <li key={variant.name} className="inspector-variant">
              <div className="inspector-agent-head">
                <HarnessMark harness={variant.harness} className="size-4" />
                <code>{variant.name}</code>
                <span className="ticket-meta">{variant.model ? `${harnessLabel(variant.harness)} · ${variant.model}` : agentSummary(variant)}</span>
                {agentActions?.(variant)}
              </div>
              {frontMatter && <pre className="inspector-code">{`---\n${frontMatter}\n---`}</pre>}
              {variantUses.length > 0 && <ul className="inspector-uses">{variantUses.map((use, idx) => <li key={`${use.pipeline}-${use.step}-${idx}`}>
                <span className="inspector-use-target"><code>{use.pipeline}</code>{use.step && <><span>→</span><code>{use.step}</code></>}</span>
                <AgentBadge agent={{ name: variant.name, harness: use.harness, model: use.model }} step={use.step || variant.name} />
                {agentOverridden(use, variant) && <span className="pill pill-info">Overridden</span>}
              </li>)}</ul>}
            </li>;
          })}</ul>
        </div>
        : <>
          <div className="inspector-agent-head">
            <span className="inspector-file-label"><code>{primary.name}</code></span>
            <span className="ticket-meta">{harnessLabel(primary.harness)}{primary.model ? ` · ${primary.model}` : " default"}</span>
            {agentActions?.(primary)}
          </div>
          {agentFrontMatter(primary) && <div className="inspector-block">
            <h3 className="label">Front matter</h3>
            <pre className="inspector-code">{`---\n${agentFrontMatter(primary)}\n---`}</pre>
          </div>}
          {uses.length > 0 && <div className="inspector-block">
            <h3 className="label">Used by</h3>
            <ul className="inspector-uses">{uses.map((use, idx) => {
              const fileAgent = fileAgentsByName.get(use.agent) || primary;
              const usePipeline = use.pipeline || use.preset || "";
              return <li key={`${usePipeline}-${use.step}-${idx}`}>
                <span className="inspector-use-target"><code>{usePipeline}</code>{use.step && <><span>→</span><code>{use.step}</code></>}</span>
                <AgentBadge agent={{ name: fileAgent.name, harness: use.harness, model: use.model }} step={use.step || fileAgent.name} />
                {agentOverridden(use, fileAgent) && <span className="pill pill-info">Overridden</span>}
              </li>;
            })}</ul>
          </div>}
        </>}
      <div className="inspector-block">
        <h3 className="label">{multi ? "Shared prompt" : "Prompt"}</h3>
        {prompt
          ? <pre className="inspector-prompt">{prompt}</pre>
          : <p className="ticket-meta">No prompt body.</p>}
      </div>
    </div>}
  </li>;
}

// PipelinesPage shows the pipelines, agents, scripts and prompts jobs run.
// Admins make, change and delete them here; everyone else reads them.
export function PipelinesPage({ item = null, isAdmin = false, onSignedOut }) {
  const paths = isAdmin ? ["/api/v1/pipelines", "/api/v1/agents", "/api/v1/factory-files", "/api/v1/blocks"] : ["/api/v1/pipelines", "/api/v1/agents"];
  const { data, error, refreshing, retrying, retry, reload } = useResource(paths, onSignedOut);
  const [pipelinesRes, agents, filesRes, blocksRes] = data || [];
  const [showPipelineSpecific, setShowPipelineSpecific] = useState(false);
  const [showUnused, setShowUnused] = useState(false);
  const [dialog, setDialog] = useState(null);
  const [busy, setBusy] = useState("");
  const [actionError, setActionError] = useState("");
  const editing = Boolean(isAdmin && item);
  const wasEditing = useRef(editing);
  useEffect(() => {
    // Coming back from the editor, show what it saved.
    if (wasEditing.current && !editing) reload();
    wasEditing.current = editing;
  }, [editing, reload]);
  // While a runner lists an MCP server's tools, look again every few seconds.
  const discovering = (filesRes?.files || []).some(file => discoveryBusy(file.discovery));
  useEffect(() => {
    if (!discovering || editing) return undefined;
    const timer = window.setTimeout(reload, 3000);
    return () => window.clearTimeout(timer);
  }, [discovering, editing, reload, data]);

  if (editing && item.kind === "block") return <BlockEditor key={item.isNew ? "new-block" : `block:${item.name}`} item={item} onSignedOut={onSignedOut} />;
  if (editing) return <PipelineEditor key={item.isNew ? "new" : `edit:${item.name}`} item={item} onSignedOut={onSignedOut} />;

  const pipelineList = pipelinesRes?.pipelines || pipelinesRes?.presets || [];
  const allFiles = filesRes?.files || [];
  const files = allFiles.filter(file => !isMcpPath(file.path));
  const servers = allFiles.filter(file => isMcpPath(file.path));
  const blocks = blocksRes?.blocks || [];
  const agentsByName = new Map((agents?.agents || []).map(agent => [agent.name, agent]));
  const grouped = groupAgents(agents?.agents || []);
  const pipelineSpecificCount = grouped.pipelineGroups.reduce((sum, entry) => sum + entry.groups.length, 0);
  const hasActiveAgents = grouped.primary.length > 0 || pipelineSpecificCount > 0;
  const loading = !data && !error;
  const closeDialog = () => setDialog(null);
  const saved = () => { setDialog(null); reload(); };

  async function act(key, work) {
    setBusy(key);
    setActionError("");
    try {
      await work();
      await reload();
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut();
      else setActionError(sentence(failure.message));
    } finally {
      setBusy("");
    }
  }

  const makeDefault = name => act(`default:${name}`, () => api("/api/v1/settings/default-pipeline", { method: "PUT", body: { name } }));
  const duplicate = pipeline => act(`copy:${pipeline.name}`, async () => {
    const name = copyName(pipeline.name, pipelineList.map(other => other.name));
    await api("/api/v1/pipelines", { method: "POST", body: { name, spec: pipeline.definition.spec } });
    window.location.hash = pipelineEditHref(name);
  });

  const pipelineActions = pipeline => {
    if (!isAdmin || !pipeline.definition) return null;
    const isDefault = pipeline.name === pipelinesRes.default;
    const usedBy = pipeline.definition.used_by || [];
    return <>
      <Button asChild variant="outline" size="sm"><a href={pipelineEditHref(pipeline.name)} aria-label={`Edit ${pipeline.name}`}><Pencil className="size-3.5" aria-hidden="true" />Edit</a></Button>
      <Button type="button" variant="ghost" size="sm" onClick={() => duplicate(pipeline)} disabled={Boolean(busy)} aria-label={`Duplicate ${pipeline.name}`}>{busy === `copy:${pipeline.name}` ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Copy className="size-3.5" aria-hidden="true" />}Duplicate</Button>
      {!isDefault && <Button type="button" variant="ghost" size="sm" onClick={() => makeDefault(pipeline.name)} disabled={Boolean(busy)} aria-label={`Make ${pipeline.name} the default`}>{busy === `default:${pipeline.name}` ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Star className="size-3.5" aria-hidden="true" />}Make default</Button>}
      <Button type="button" variant="ghost" size="sm" className="preset-card-delete" onClick={() => setDialog({ type: "delete-pipeline", target: pipeline, usedBy })} disabled={Boolean(busy) || isDefault} title={isDefault ? "Make another pipeline the default first" : undefined} aria-label={`Delete ${pipeline.name}`}><Trash2 className="size-3.5" aria-hidden="true" />Delete</Button>
    </>;
  };

  const agentActions = isAdmin ? agent => {
    const full = agentsByName.get(agent.name) || agent;
    return <span className="inspector-agent-actions">
      <Button type="button" variant="outline" size="sm" onClick={() => setDialog({ type: "agent", target: full })} aria-label={`Edit agent ${agent.name}`}><Pencil className="size-3.5" aria-hidden="true" />Edit</Button>
      <Button type="button" variant="ghost" size="sm" onClick={() => setDialog({ type: "delete-agent", target: full })} aria-label={`Delete agent ${agent.name}`}><Trash2 className="size-3.5" aria-hidden="true" />Delete</Button>
    </span>;
  } : null;

  const count = (n, one, many) => `${n} ${n === 1 ? one : many}`;
  const sub = data && `${count(pipelineList.length, "pipeline", "pipelines")} and ${count(agents.agents.length, "agent", "agents")}${isAdmin ? `${servers.length ? `, ${count(servers.length, "MCP server", "MCP servers")}` : ""}, ${count(files.length, "script or prompt", "scripts and prompts")}` : ""}.`;

  return <>
    <SettingsHead title="Pipelines and agents" sub={sub} loading={loading} refreshing={Boolean(data && refreshing)}>
      {isAdmin && data && <Button asChild size="sm"><a href={newPipelineHref}><Plus className="size-3.5" aria-hidden="true" />New pipeline</a></Button>}
    </SettingsHead>
    <p className="page-note">{isAdmin
      ? "Click any step or agent to inspect it. Changes apply to the next job; jobs already running keep the steps they started with."
      : "Click any step or agent to inspect its script or prompt. An admin can change them."}</p>
    {error && <ErrorBanner message={error} onRetry={retry} retrying={retrying} />}
    {actionError && <p className="form-error" role="alert">{actionError}</p>}
    {loading && <PipelinesSkeleton />}
    {data && <>
      <section className="settings-section" aria-labelledby="pipelines-title">
        <h2 id="pipelines-title" className="chart-title">Pipelines</h2>
        {pipelineList.length
          ? <ul className="preset-cards">{pipelineList.map(pipeline => <PipelineCard key={pipeline.name} pipeline={pipeline} isDefault={pipeline.name === pipelinesRes.default} agentsByName={agentsByName} actions={pipelineActions(pipeline)} />)}</ul>
          : <p className="empty">No pipelines yet.{isAdmin ? <> <a href={newPipelineHref}>Make one</a>.</> : ""}</p>}
      </section>
      <section className="settings-section" aria-labelledby="agents-title">
        <div className="section-head">
          <h2 id="agents-title" className="chart-title">Agents</h2>
          {isAdmin && <Button type="button" variant="outline" size="sm" onClick={() => setDialog({ type: "agent" })}><Plus className="size-3.5" aria-hidden="true" />New agent</Button>}
        </div>
        {agents.agents.length
          ? <>
            {grouped.primary.length > 0 && <div className="agent-section-group">
              {grouped.hasShared && <h3 className="label">Reusable roles</h3>}
              <ul className="list" aria-label={grouped.hasShared ? "Reusable agents" : "Agents"}>
                {grouped.primary.map(group => <AgentGroupRow key={group.key} group={group} fileAgentsByName={agentsByName} agentActions={agentActions} />)}
              </ul>
            </div>}
            {grouped.pipelineGroups.length > 0 && (grouped.hasShared
              ? <div className="token-revoked-section">
                <Button type="button" variant="ghost" size="sm" className="token-revoked-toggle" aria-expanded={showPipelineSpecific} onClick={() => setShowPipelineSpecific(open => !open)}>
                  <ChevronRight className={cn("size-3.5 token-revoked-chevron", showPipelineSpecific && "token-revoked-chevron-open")} aria-hidden="true" />
                  {showPipelineSpecific ? `Hide pipeline-specific (${pipelineSpecificCount})` : `Show pipeline-specific (${pipelineSpecificCount})`}
                </Button>
                {showPipelineSpecific && <div className="agent-preset-groups">{grouped.pipelineGroups.map(({ pipeline, groups }) => <div key={pipeline} className="agent-section-group">
                  <h3 className="label">Only in {pipeline}</h3>
                  <ul className="list" aria-label={`Agents only in ${pipeline}`}>
                    {groups.map(group => <AgentGroupRow key={group.key} group={group} fileAgentsByName={agentsByName} agentActions={agentActions} />)}
                  </ul>
                </div>)}</div>}
              </div>
              : <div className="agent-preset-groups">{grouped.pipelineGroups.map(({ pipeline, groups }) => <div key={pipeline} className="agent-section-group">
                <h3 className="label">{pipeline}</h3>
                <ul className="list" aria-label={`Agents in ${pipeline}`}>
                  {groups.map(group => <AgentGroupRow key={group.key} group={group} fileAgentsByName={agentsByName} agentActions={agentActions} />)}
                </ul>
              </div>)}</div>)}
            {grouped.unused.length > 0 && (hasActiveAgents
              ? <div className="token-revoked-section">
                <Button type="button" variant="ghost" size="sm" className="token-revoked-toggle" aria-expanded={showUnused} onClick={() => setShowUnused(open => !open)}>
                  <ChevronRight className={cn("size-3.5 token-revoked-chevron", showUnused && "token-revoked-chevron-open")} aria-hidden="true" />
                  {showUnused ? `Hide unused (${grouped.unused.length})` : `Show unused (${grouped.unused.length})`}
                </Button>
                {showUnused && <ul className="list" aria-label="Unused agents">
                  {grouped.unused.map(group => <AgentGroupRow key={group.key} group={group} fileAgentsByName={agentsByName} agentActions={agentActions} />)}
                </ul>}
              </div>
              : <ul className="list" aria-label="Unused agents">
                {grouped.unused.map(group => <AgentGroupRow key={group.key} group={group} fileAgentsByName={agentsByName} agentActions={agentActions} />)}
              </ul>)}
          </>
          : <p className="empty">No agents yet.{isAdmin ? " Make one, then pick it in a pipeline's agent step." : ""}</p>}
      </section>
      {isAdmin && <section className="settings-section" aria-labelledby="blocks-title">
        <div className="section-head">
          <div>
            <h2 id="blocks-title" className="chart-title">Blocks</h2>
            <p className="ticket-meta">Steps to use in many pipelines, with a Block step. Change a block once, and every pipeline that uses it changes.</p>
          </div>
          <Button asChild variant="outline" size="sm"><a href={newBlockHref}><Plus className="size-3.5" aria-hidden="true" />New block</a></Button>
        </div>
        {blocks.length
          ? <ul className="list" aria-label="Blocks">{blocks.map(block => {
            const usedBy = block.used_by || [];
            return <li key={block.name} className="factory-file-row">
              <Blocks className="size-4 factory-file-icon" aria-hidden="true" />
              <span className="factory-file-main">
                <span><code>{block.name}</code> <span className="ticket-meta">{block.spec.steps.map(step => step.name).join(" → ")}</span></span>
                <span className="ticket-meta">{block.spec.description} {usedBy.length ? `Used by ${usedBy.slice(0, 3).join(", ")}${usedBy.length > 3 ? ` and ${usedBy.length - 3} more` : ""}.` : "Not used by any pipeline."}</span>
              </span>
              <span className="inline-actions">
                <Button asChild variant="outline" size="sm"><a href={blockEditHref(block.name)} aria-label={`Edit block ${block.name}`}><Pencil className="size-3.5" aria-hidden="true" />Edit</a></Button>
                <Button type="button" variant="ghost" size="sm" onClick={() => setDialog({ type: "delete-block", target: block })} aria-label={`Delete block ${block.name}`}><Trash2 className="size-3.5" aria-hidden="true" />Delete</Button>
              </span>
            </li>;
          })}</ul>
          : <p className="empty">No blocks yet. Make one when several pipelines share the same steps, such as a review and fix loop.</p>}
      </section>}
      {isAdmin && <section className="settings-section" aria-labelledby="mcp-title">
        <div className="section-head">
          <div>
            <h2 id="mcp-title" className="chart-title">MCP servers</h2>
            <p className="ticket-meta">Servers a Claude Code agent can be given. An agent gets only the servers ticked on it, and no others.</p>
          </div>
          <Button type="button" variant="outline" size="sm" onClick={() => setDialog({ type: "mcp" })}><Plus className="size-3.5" aria-hidden="true" />New MCP server</Button>
        </div>
        {servers.length
          ? <ul className="list" aria-label="MCP servers">{servers.map(server => {
            const usedBy = server.used_by || [];
            const needs = bodyVariables(server.body);
            const name = mcpName(server.path);
            const status = discoveryStatus(server.discovery);
            const listing = busy === `discover:${name}` || discoveryBusy(server.discovery);
            return <li key={server.path} className="factory-file-row">
              <Plug className="size-4 factory-file-icon" aria-hidden="true" />
              <span className="factory-file-main">
                <span className="mcp-row-title"><code>{mcpName(server.path)}</code> <span className="ticket-meta mcp-row-summary">{serverSummary(server.body)}</span></span>
                <span className="ticket-meta">
                  {usedBy.length ? `Used by ${usedBy.slice(0, 3).join(", ")}${usedBy.length > 3 ? ` and ${usedBy.length - 3} more` : ""}.` : "No agent uses it."}
                  {needs.length > 0 && <> Runners need {needs.map((name, index) => <Fragment key={name}>{index > 0 && ", "}<code>{name}</code></Fragment>)}.</>}
                </span>
                <span className={`ticket-meta mcp-discovery discovery-${status.tone}`} role="status">
                  {status.tone === "busy" && <LoaderCircle className="size-3.5 animate-spin" aria-hidden="true" />}
                  {status.tone === "error" && <CircleAlert className="size-3.5" aria-hidden="true" />}
                  {status.text}
                </span>
              </span>
              <span className="inline-actions">
                <Button type="button" variant="ghost" size="sm" onClick={() => act(`discover:${name}`, () => api(`/api/v1/mcp-servers/${encodeURIComponent(name)}/discover`, { method: "POST" }))} disabled={listing} aria-label={`List the tools of ${name}`}><RefreshCw className="size-3.5" aria-hidden="true" />{server.discovery?.tools_at ? "List again" : "List tools"}</Button>
                <Button type="button" variant="outline" size="sm" onClick={() => setDialog({ type: "mcp", target: server })} aria-label={`Edit MCP server ${mcpName(server.path)}`}><Pencil className="size-3.5" aria-hidden="true" />Edit</Button>
                <Button type="button" variant="ghost" size="sm" onClick={() => setDialog({ type: "delete-file", target: server })} aria-label={`Delete MCP server ${mcpName(server.path)}`}><Trash2 className="size-3.5" aria-hidden="true" />Delete</Button>
              </span>
            </li>;
          })}</ul>
          : <p className="empty">No MCP servers yet. Add one, such as Linear or Sentry, then tick it on the agents that need it.</p>}
      </section>}
      {isAdmin && <section className="settings-section" aria-labelledby="files-title">
        <div className="section-head">
          <div>
            <h2 id="files-title" className="chart-title">Scripts and prompts</h2>
            <p className="ticket-meta">Scripts are on the PATH of every step. Shared prompts are in <code>prompts/</code> for agents and scripts to read.</p>
          </div>
          <div className="inline-actions">
            <Button type="button" variant="outline" size="sm" onClick={() => setDialog({ type: "file", kind: "script" })}><Plus className="size-3.5" aria-hidden="true" />New script</Button>
            <Button type="button" variant="outline" size="sm" onClick={() => setDialog({ type: "file", kind: "prompt" })}><Plus className="size-3.5" aria-hidden="true" />New prompt</Button>
          </div>
        </div>
        {files.length
          ? <ul className="list" aria-label="Scripts and prompts">{files.map(file => {
            const Icon = fileKind(file.path) === "script" ? FileCode2 : FileText;
            const usedBy = file.used_by || [];
            return <li key={file.path} className="factory-file-row">
              <Icon className="size-4 factory-file-icon" aria-hidden="true" />
              <span className="factory-file-main">
                <code>{file.path}</code>
                <span className="ticket-meta">{usedBy.length ? `Used by ${usedBy.slice(0, 3).join(", ")}${usedBy.length > 3 ? ` and ${usedBy.length - 3} more` : ""}` : "Not used by any step"}</span>
              </span>
              <span className="inline-actions">
                <Button type="button" variant="outline" size="sm" onClick={() => setDialog({ type: "file", target: file })} aria-label={`Edit ${file.path}`}><Pencil className="size-3.5" aria-hidden="true" />Edit</Button>
                <Button type="button" variant="ghost" size="sm" onClick={() => setDialog({ type: "delete-file", target: file })} aria-label={`Delete ${file.path}`}><Trash2 className="size-3.5" aria-hidden="true" />Delete</Button>
              </span>
            </li>;
          })}</ul>
          : <p className="empty">No scripts or prompts.</p>}
      </section>}
    </>}
    {dialog?.type === "agent" && <AgentDialog agent={dialog.target || null} servers={servers} onClose={closeDialog} onSaved={saved} onSignedOut={onSignedOut} />}
    {dialog?.type === "mcp" && <McpServerDialog server={dialog.target || null} onClose={closeDialog} onSaved={saved} onSignedOut={onSignedOut} />}
    {dialog?.type === "file" && <FileDialog file={dialog.target || null} kind={dialog.kind} onClose={closeDialog} onSaved={saved} onSignedOut={onSignedOut} />}
    {dialog?.type === "delete-pipeline" && <ConfirmDialog id="delete-pipeline-title" title={`Delete ${dialog.target.name}?`} confirmLabel="Delete pipeline" onClose={closeDialog} onSignedOut={onSignedOut} onConfirm={async () => { await api(`/api/v1/pipelines/${encodeURIComponent(dialog.target.name)}`, { method: "DELETE" }); reload(); }}>
      {dialog.usedBy.length
        ? <p className="page-warning">It is still used by {dialog.usedBy.join(", ")}. Change those first; deleting it now will be refused.</p>
        : <p>New jobs can no longer use it. Jobs already running on it finish as they started.</p>}
    </ConfirmDialog>}
    {dialog?.type === "delete-agent" && <ConfirmDialog id="delete-agent-title" title={`Delete agent ${dialog.target.name}?`} confirmLabel="Delete agent" onClose={closeDialog} onSignedOut={onSignedOut} onConfirm={async () => { await api(`/api/v1/agents/${encodeURIComponent(dialog.target.name)}`, { method: "DELETE" }); reload(); }}>
      {(dialog.target.uses?.length || dialog.target.mentions?.length)
        ? <p className="page-warning">Steps still run it: {[...(dialog.target.uses || []).map(use => `${use.pipeline || use.preset} → ${use.step}`), ...(dialog.target.mentions || [])].join(", ")}. Change those first; deleting it now will be refused.</p>
        : <p>No step runs it, so nothing else changes.</p>}
    </ConfirmDialog>}
    {dialog?.type === "delete-block" && <ConfirmDialog id="delete-block-title" title={`Delete block ${dialog.target.name}?`} confirmLabel="Delete block" onClose={closeDialog} onSignedOut={onSignedOut} onConfirm={async () => { await api(`/api/v1/blocks/${encodeURIComponent(dialog.target.name)}`, { method: "DELETE" }); reload(); }}>
      {dialog.target.used_by?.length
        ? <p className="page-warning">Pipelines still use it: {dialog.target.used_by.join(", ")}. Change those first; deleting it now will be refused.</p>
        : <p>No pipeline uses it, so nothing else changes.</p>}
    </ConfirmDialog>}
    {dialog?.type === "delete-file" && <ConfirmDialog id="delete-file-title" title={`Delete ${dialog.target.path}?`} confirmLabel="Delete" onClose={closeDialog} onSignedOut={onSignedOut} onConfirm={async () => { await api(`/api/v1/factory-files/${dialog.target.path.split("/").map(encodeURIComponent).join("/")}`, { method: "DELETE" }); reload(); }}>
      {dialog.target.used_by?.length
        ? <p className="page-warning">It is still used by {dialog.target.used_by.join(", ")}. Change those first; deleting it now will be refused.</p>
        : <p>No step, script or agent names it.</p>}
    </ConfirmDialog>}
  </>;
}
