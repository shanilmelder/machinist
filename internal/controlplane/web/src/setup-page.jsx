import React, { useCallback, useEffect, useRef, useState } from "react";
import { Check, ChevronRight, CircleAlert, ExternalLink, LoaderCircle, Play, Plus, RefreshCw, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { api, SignedOutError } from "./api.js";
import { checkLink } from "./settings.js";
import { azureConnected, repoName, setupLine } from "./setup.js";

const refreshMillis = 10_000;

// sentence starts a server message with a capital letter and ends it with a stop.
export const sentence = text => text.charAt(0).toUpperCase() + text.slice(1).replace(/([^.])$/, "$1.");

// SettingsHead keeps the heading, subtitle line and right-side action geometry
// steady across cold skeleton loads, background refreshes, and resolved states.
export function SettingsHead({ title, sub, loading = false, refreshing = false, actionPlaceholder = null, children }) {
  const actions = loading ? actionPlaceholder : children;
  return <header className="page-head settings-head">
    <div className="settings-head-main">
      <div className="settings-head-title">
        <h1>{title}</h1>
        {refreshing && <span className="settings-refresh" role="status" aria-label={`Refreshing ${title}`} title="Refreshing"><RefreshCw className="size-3.5 state-working" aria-hidden="true" /></span>}
      </div>
      {sub
        ? <p className="page-sub">{sub}</p>
        : loading
          ? <p className="page-sub" aria-hidden="true"><span className="skeleton skeleton-sub" /></p>
          : <p className="page-sub settings-sub-spacer" aria-hidden="true">&nbsp;</p>}
    </div>
    {actions && <div className="settings-head-actions">{actions}</div>}
  </header>;
}

const overviewSkeletonRows = [
  ["76px", "64%"],
  ["70px", "54%"],
  ["84px", "72%"],
  ["68px", "48%"],
];

function OverviewSkeleton() {
  return <div className="settings-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Checking setup</span>
    <ul className="list setup-checks" aria-hidden="true">
      {overviewSkeletonRows.map(([titleWidth, detailWidth], index) => <li key={index} className="setup-check">
        <span className="skeleton skeleton-pill" />
        <div className="skeleton-stack">
          <span className="skeleton skeleton-title" style={{ width: titleWidth }} />
          <span className="skeleton skeleton-text" style={{ width: detailWidth }} />
        </div>
        <span className="skeleton skeleton-icon" />
      </li>)}
    </ul>
  </div>;
}

function RepositoriesSkeleton() {
  return <div className="settings-skeleton setup-repositories" role="status" aria-busy="true">
    <span className="sr-only">Loading repositories</span>
    <div className="skeleton-stack" aria-hidden="true">
      <span className="skeleton skeleton-text" style={{ width: "74%" }} />
    </div>
    <div className="repository-add" aria-hidden="true">
      <span className="skeleton skeleton-label skeleton-field-label" />
      <div className="repository-add-row">
        <span className="skeleton skeleton-input" />
        <span className="skeleton skeleton-button skeleton-add-button" />
      </div>
    </div>
    <ul className="list" aria-hidden="true">
      {[["180px", "132px"], ["144px", "116px"]].map(([titleWidth, metaWidth], index) => <li key={index} className="repository-row">
        <div className="skeleton-stack skeleton-grow">
          <span className="skeleton skeleton-title" style={{ width: titleWidth }} />
          <span className="skeleton skeleton-text" style={{ width: metaWidth }} />
        </div>
        <span className="skeleton skeleton-button-sm" />
      </li>)}
    </ul>
  </div>;
}

function CheckRow({ check }) {
  const tone = check.ok ? "pill-success" : (check.required || check.warning) ? "pill-warning" : "";
  const Icon = check.ok ? Check : CircleAlert;
  const [href, label] = checkLink(check.name);
  const badge = check.ok ? "Done" : check.required ? "Needed" : check.warning ? "Out of date" : "Optional";
  return <li className="setup-check">
    <span className={`pill ${tone}`}><Icon className="size-3.5" aria-hidden="true" />{badge}</span>
    <div>
      <strong>{check.name}</strong>
      <p className="ticket-meta">{check.detail}</p>
      {!check.ok && check.fix && <p className="setup-fix">{check.fix}{check.link && <> <a href={check.link} target="_blank" rel="noreferrer">Read how<ExternalLink className="size-3" aria-hidden="true" /></a></>}</p>}
      {check.ok && check.fix && check.link && <p className="ticket-meta"><a href={check.link} target="_blank" rel="noreferrer">{check.fix}</a></p>}
    </div>
    {href && <a className="setup-check-open" href={href} aria-label={label}><ChevronRight className="size-4" aria-hidden="true" /></a>}
  </li>;
}

function RepositoryRow({ repository, onRemove, busy, removing = false }) {
  return <li className="repository-row">
    <div>
      <strong>{repository.repo}</strong>
      <p className="ticket-meta">{repository.source === "config" ? "From config.yaml" : `Added by ${repository.added_by}`}</p>
      {repository.problem && <p className="form-error">{sentence(repository.problem)}</p>}
    </div>
    {repository.source === "app"
      ? <Button variant="ghost" size="sm" onClick={() => onRemove(repository.repo)} disabled={busy} aria-busy={removing || undefined} aria-label={`Remove ${repository.repo}`}>
        {removing
          ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />
          : <Trash2 className="size-3.5" aria-hidden="true" />}
        {removing ? "Removing" : "Remove"}
      </Button>
      : <span className="ticket-meta">Edit config.yaml to remove</span>}
  </li>;
}

// useSetup loads the checklist and the repositories. Runners start and the app
// gets installed outside the app, so it checks again every few seconds while
// a page is open, and when the window comes back into focus.
function useSetup({ initialSetup = null, onSignedOut, onChange }) {
  const [setup, setSetup] = useState(initialSetup);
  const [loadError, setLoadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [busyAction, setBusyAction] = useState("");
  const [refreshing, setRefreshing] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const version = useRef(0);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  useEffect(() => {
    if (initialSetup) setSetup(current => current ?? initialSetup);
  }, [initialSetup]);

  const handle = useCallback(async (action, request) => {
    setBusyAction(action);
    setActionError("");
    try {
      const next = await request();
      version.current += 1;
      setSetup(next);
      setLoadError("");
      setActionError("");
      setRefreshing(false);
      onChange?.(next);
      return true;
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut();
      else setActionError(sentence(failure.message));
      return false;
    } finally {
      setBusyAction("");
    }
  }, [onSignedOut, onChange]);

  const retry = useCallback(async () => {
    const requestVersion = version.current;
    setRetrying(true);
    try {
      const next = await api("/api/v1/setup");
      if (!mounted.current || requestVersion !== version.current) return;
      setSetup(next);
      setLoadError("");
      onChange?.(next);
    } catch (failure) {
      if (!mounted.current || requestVersion !== version.current) return;
      if (failure instanceof SignedOutError) onSignedOut();
      else setLoadError(sentence(failure.message));
    } finally {
      if (mounted.current) setRetrying(false);
    }
  }, [onChange, onSignedOut]);

  useEffect(() => {
    let cancelled = false;
    const requestVersion = version.current;
    setRefreshing(true);
    api("/api/v1/setup")
      .then(next => {
        if (cancelled || requestVersion !== version.current) return;
        setSetup(next);
        setLoadError("");
        onChange?.(next);
      })
      .catch(failure => {
        if (cancelled || requestVersion !== version.current) return;
        if (failure instanceof SignedOutError) onSignedOut();
        else setLoadError(sentence(failure.message));
      })
      .finally(() => {
        if (!cancelled && requestVersion === version.current) setRefreshing(false);
      });
    const timer = window.setInterval(refresh, refreshMillis);
    window.addEventListener("focus", refresh);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
      window.removeEventListener("focus", refresh);
    };
    async function refresh() {
      const refreshVersion = version.current;
      try {
        const next = await api("/api/v1/setup");
        if (cancelled || refreshVersion !== version.current) return;
        setSetup(next);
        setLoadError("");
        onChange?.(next);
      } catch (failure) {
        if (cancelled || refreshVersion !== version.current) return;
        if (failure instanceof SignedOutError) onSignedOut();
      }
    }
  }, [onChange, onSignedOut]);
  return { setup, loadError, actionError, busy: Boolean(busyAction), busyAction, refreshing, retrying, retry, handle };
}

// OverviewPage is the setup checklist. A new install opens here until every
// required step is done.
export function OverviewPage({ setup: initialSetup = null, onSignedOut, onChange }) {
  const { setup, loadError, refreshing, retrying, retry } = useSetup({ initialSetup, onSignedOut, onChange });
  const loading = !setup && !loadError;
  return <>
    <SettingsHead title="Overview" sub={setup && setupLine(setup)} loading={loading} refreshing={Boolean(setup && refreshing)} />
    {loadError && <ErrorBanner message={loadError} onRetry={retry} retrying={retrying} />}
    {loading && <OverviewSkeleton />}
    {setup?.ready && <section className="panel setup-ready" aria-label="Ready to start">
      <div className="setup-ready-copy">
        <strong>All required setup steps are complete</strong>
        <p className="ticket-meta">Everything is connected and ready for your first run.</p>
      </div>
      <Button asChild>
        <a href="#/projects">
          <Play className="size-4" aria-hidden="true" />
          Start your first job
        </a>
      </Button>
    </section>}
    {setup && <ul className="list setup-checks" aria-label="Checklist">{setup.checks.map(check => <CheckRow key={check.name} check={check} />)}</ul>}
  </>;
}

// RepositoriesPage lists the repositories Machinist can work on, and connects
// and removes them. Projects are made from these on the dashboard.
export function RepositoriesPage({ setup: initialSetup = null, onSignedOut, onChange }) {
  const { setup, loadError, actionError, busy, busyAction, refreshing, retrying, retry, handle } = useSetup({ initialSetup, onSignedOut, onChange });
  const [repo, setRepo] = useState("");

  async function add(event) {
    event.preventDefault();
    if (await handle("add", () => api("/api/v1/repositories", { method: "POST", body: { repo: repoName(repo) } }))) setRepo("");
  }
  const remove = name => handle(`remove:${name}`, () => api(`/api/v1/repositories/${name.split("/").map(encodeURIComponent).join("/")}`, { method: "DELETE" }));
  const name = repoName(repo);
  const count = setup?.repositories.length || 0;
  const loading = !setup && !loadError;
  const adding = busyAction === "add";
  const azure = azureConnected(setup);

  return <>
    <SettingsHead
      title="Repositories"
      sub={setup && (count ? `${count} ${count === 1 ? "repository" : "repositories"} connected.` : "No repository is connected yet.")}
      loading={loading}
      refreshing={Boolean(setup && refreshing)}
    >
      {setup?.install_url && <a className="settings-link" href={setup.install_url} target="_blank" rel="noreferrer">Install the GitHub App on more repositories<ExternalLink className="size-3" aria-hidden="true" /></a>}
    </SettingsHead>
    {loadError && <ErrorBanner message={loadError} onRetry={retry} retrying={retrying} />}
    {loading && <RepositoriesSkeleton />}
    {setup && <section className="setup-repositories" aria-label="Repositories">
      <p className="page-note">These are the repositories Machinist can work on. Each one can belong to one project, made on the <a href="#/projects">Projects</a> page. {setup.install_url ? "The GitHub App must be installed on a repository first." : ""}</p>
      <form className="repository-add" onSubmit={add}>
        <label className="field-label" htmlFor="repository-repo">Repository</label>
        <div className="repository-add-row">
          <input id="repository-repo" className="field-control" value={repo} onChange={event => setRepo(event.target.value)} placeholder={azure ? "owner/name, or a GitHub or Azure Repos link" : "owner/name or a GitHub link"} autoComplete="off" disabled={busy} />
          <Button type="submit" disabled={!name || busy} aria-busy={adding || undefined}>
            {adding
              ? <LoaderCircle className="size-4 state-working" aria-hidden="true" />
              : <Plus className="size-4" aria-hidden="true" />}
            {adding ? "Connecting" : "Connect"}
          </Button>
        </div>
        {repo && !name && <p className="field-hint">{azure
          ? "Type a GitHub repository as owner/name, such as octocat/hello-world, or paste an Azure Repos link, such as https://dev.azure.com/contoso/Platform/_git/api."
          : "Type it as owner/name, such as octocat/hello-world."}</p>}
      </form>
      {actionError && <ErrorBanner message={actionError} />}
      {count > 0
        ? <ul className="list">{setup.repositories.map(repository => <RepositoryRow key={repository.repo} repository={repository} onRemove={remove} busy={busy} removing={busyAction === `remove:${repository.repo}`} />)}</ul>
        : <p className="empty">No repositories yet. Connect one above.</p>}
    </section>}
  </>;
}
