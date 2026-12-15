import React, { useEffect, useState } from "react";
import { Boxes, CheckCircle2, ExternalLink, KeyRound, Link2, LoaderCircle, Mail, Plug, Unlink } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { accountNotice, azureTokenLink, smtpPorts } from "./accounts.js";
import { api, SignedOutError } from "./api.js";
import { accountLine, connectHref, mcpNotice } from "./mcp-servers.js";
import { dayLabel } from "./settings.js";
import { useMcpAccounts, useResource } from "./settings-pages.jsx";
import { ProviderMark } from "./sign-in.jsx";

const rows = [
  ["github", "GitHub", "Sign in with GitHub, and use your own GitHub App if one is set up for you."],
  ["microsoft", "Microsoft", "Sign in with your work or personal Microsoft account."],
  ["azure_devops", "Azure DevOps", "Your jobs on Azure Repos sign in as you, and work items you tag on Azure Boards are yours."],
];

function AccountMark({ provider }) {
  return provider === "azure_devops" ? <Boxes className="size-4 linked-mark-azure" aria-hidden="true" /> : <ProviderMark provider={provider} />;
}

// LinkedAccountsPanel lists the accounts a member can link to theirs, and
// links and unlinks them.
export function LinkedAccountsPanel({ onSignedOut }) {
  const { data, error: loadError, retrying, retry, reload } = useResource(["/api/v1/me/linked-accounts"], onSignedOut, { formatError: msg => msg });
  const accounts = data?.[0] || null;
  const [notice, setNotice] = useState(() => accountNotice(window.location.hash));
  const [busy, setBusy] = useState("");
  const [actionError, setActionError] = useState("");
  const [token, setToken] = useState("");
  const [addingToken, setAddingToken] = useState(false);

  useEffect(() => {
    // The notice is shown once: keep it out of history.
    if (window.location.hash.includes("?")) window.history.replaceState(null, "", window.location.hash.split("?")[0]);
  }, []);

  const signIns = accounts ? ["github", "microsoft"].filter(provider => accounts[provider]?.linked).length : 0;

  async function act(provider, work) {
    setBusy(provider);
    setActionError("");
    setNotice(null);
    try {
      await work();
      await reload();
      return true;
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setActionError(failure.message);
      return false;
    } finally {
      setBusy("");
    }
  }

  async function linkToken(event) {
    event.preventDefault();
    if (!token.trim()) return;
    const linked = await act("azure_devops", () => api("/api/v1/me/linked-accounts/azure-devops", { method: "POST", body: { token: token.trim() } }));
    if (linked) {
      setToken("");
      setAddingToken(false);
      setNotice({ ok: true, message: "Azure DevOps is linked. Your jobs on Azure Repos now sign in as you." });
    }
  }

  const unlink = provider => act(provider, () => api(`/api/v1/me/linked-accounts/${provider === "azure_devops" ? "azure-devops" : provider}`, { method: "DELETE" }));

  return <section className="panel" aria-labelledby="account-linked-heading">
    <h2 id="account-linked-heading" className="label"><Link2 className="size-3.5" aria-hidden="true" /> Linked accounts</h2>
    {notice && <p className={notice.ok ? "linked-notice" : "form-error"} role={notice.ok ? "status" : "alert"}>
      {notice.ok && <CheckCircle2 className="size-4" aria-hidden="true" />}{notice.message}
    </p>}
    {loadError && <ErrorBanner message={loadError} onRetry={retry} retrying={retrying} />}
    {actionError && <ErrorBanner message={actionError} />}
    {!accounts && !loadError && <p className="page-note" role="status">Loading linked accounts…</p>}
    {accounts && <ul className="list linked-list">
      {rows.map(([provider, name, purpose]) => {
        const account = accounts[provider] || {};
        const working = busy === provider;
        const lastSignIn = account.sign_in && account.linked && signIns <= 1;
        return <li key={provider} className="linked-item">
          <div className="linked-mark"><AccountMark provider={provider} /></div>
          <div className="linked-info">
            <div className="session-title">
              <strong>{name}</strong>
              {account.linked && <span className="pill pill-success">Linked</span>}
            </div>
            {account.linked
              ? <p className="ticket-meta">
                {[account.login && `@${account.login}`, account.name, account.email].filter(Boolean).join(" · ")}
                {account.linked_at ? ` · Linked ${dayLabel(account.linked_at)}` : ""}
              </p>
              : <p className="ticket-meta">{account.available ? purpose : account.reason}</p>}
          </div>
          <div className="linked-actions">
            {account.linked && <Button variant="outline" size="sm" onClick={() => unlink(provider)} disabled={Boolean(busy) || lastSignIn} aria-busy={working || undefined} title={lastSignIn ? "This is how you sign in. Link another account first." : undefined}>
              {working ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Unlink className="size-3.5" aria-hidden="true" />}
              Unlink
            </Button>}
            {!account.linked && account.available && provider !== "azure_devops" && <a className="btn-link-account" href={`/auth/${provider}/start?link=1`}>
              <Link2 className="size-3.5" aria-hidden="true" />Link {name}
            </a>}
            {!account.linked && account.available && provider === "azure_devops" && !addingToken && <Button variant="outline" size="sm" onClick={() => setAddingToken(true)} disabled={Boolean(busy)}>
              <KeyRound className="size-3.5" aria-hidden="true" />Add token
            </Button>}
          </div>
          {provider === "azure_devops" && addingToken && !account.linked && <form className="linked-token-form" onSubmit={linkToken}>
            <label className="field-label" htmlFor="azure-token">Personal access token</label>
            <input id="azure-token" className="field-control" type="password" autoComplete="off" spellCheck="false" value={token} onChange={event => setToken(event.target.value)} disabled={working} autoFocus aria-describedby="azure-token-hint" />
            <p id="azure-token-hint" className="field-hint">
              Make one in <a href={azureTokenLink(account.organization)} target="_blank" rel="noreferrer">{account.organization || "Azure DevOps"} → Personal access tokens <ExternalLink className="inline size-3" aria-hidden="true" /></a> with
              {" "}<strong>Code (Read &amp; write)</strong> and <strong>Work Items (Read &amp; write)</strong>. Machinist checks it with Azure DevOps and keeps it encrypted; when it expires, add a new one.
            </p>
            <div className="linked-token-actions">
              <Button type="submit" size="sm" disabled={working || !token.trim()} aria-busy={working || undefined}>
                {working && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
                {working ? "Checking" : "Link Azure DevOps"}
              </Button>
              <Button type="button" variant="ghost" size="sm" onClick={() => { setAddingToken(false); setToken(""); }} disabled={working}>Cancel</Button>
            </div>
          </form>}
        </li>;
      })}
    </ul>}
  </section>;
}

// mcpAccountStatus says what a member's jobs sign in to an OAuth MCP server
// with.
export function mcpAccountStatus(server) {
  if (server.own) return accountLine({ ...server.own, connected_by: "" });
  if (server.own_only) return "Connect your account: your jobs cannot use this server without it.";
  if (server.shared) return "Your jobs use the shared account. Connect yours to have them sign in as you.";
  return "No account is connected yet, so agents cannot use this server. Connect yours.";
}

// McpAccountsPanel lists the MCP servers that sign in with OAuth, and connects
// and disconnects the member's own account on each.
export function McpAccountsPanel({ onSignedOut }) {
  const [loads, setLoads] = useState(1);
  const accounts = useMcpAccounts(true, loads, onSignedOut);
  const [notice, setNotice] = useState(() => mcpNotice(window.location.hash));
  const [busy, setBusy] = useState("");
  const [actionError, setActionError] = useState("");

  useEffect(() => {
    if (notice) window.history.replaceState(null, "", window.location.hash.split("?")[0]);
  }, []);

  // A Machinist with no such servers, or one this panel cannot reach, has
  // nothing to show here; a notice from connecting still shows.
  if (!notice && !accounts?.servers?.length) return null;

  async function disconnect(name) {
    setBusy(name);
    setActionError("");
    setNotice(null);
    try {
      await api(`/api/v1/mcp-accounts/${encodeURIComponent(name)}/own`, { method: "DELETE" });
      setLoads(count => count + 1);
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setActionError(failure.message);
    } finally {
      setBusy("");
    }
  }

  return <section className="panel" aria-labelledby="account-mcp-heading">
    <h2 id="account-mcp-heading" className="label"><Plug className="size-3.5" aria-hidden="true" /> MCP server accounts</h2>
    <p className="page-note">Agents sign in to these servers with your account when they run your jobs.</p>
    {notice && <p className={notice.ok ? "linked-notice" : "form-error"} role={notice.ok ? "status" : "alert"}>
      {notice.ok && <CheckCircle2 className="size-4" aria-hidden="true" />}{notice.message}
    </p>}
    {actionError && <ErrorBanner message={actionError} />}
    {accounts && !accounts.available && <p className="page-note">{accounts.reason}</p>}
    {accounts?.available && <ul className="list linked-list">
      {accounts.servers.map(server => {
        const working = busy === server.name;
        return <li key={server.name} className="linked-item">
          <div className="linked-mark"><Plug className="size-4" aria-hidden="true" /></div>
          <div className="linked-info">
            <div className="session-title">
              <strong className="mono">{server.name}</strong>
              {server.own && !server.own.stale && <span className="pill pill-success">Connected</span>}
            </div>
            <p className="ticket-meta">{mcpAccountStatus(server)}</p>
          </div>
          <div className="linked-actions">
            {server.own
              ? <span className="inline-actions">
                {server.own.stale && <a className="btn-link-account" href={connectHref(server.name, "own")}><Link2 className="size-3.5" aria-hidden="true" />Reconnect</a>}
                <Button variant="outline" size="sm" onClick={() => disconnect(server.name)} disabled={Boolean(busy)} aria-busy={working || undefined}>
                  {working ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Unlink className="size-3.5" aria-hidden="true" />}
                  Disconnect
                </Button>
              </span>
              : <a className="btn-link-account" href={connectHref(server.name, "own")} aria-label={`Connect your account to ${server.name}`}><Link2 className="size-3.5" aria-hidden="true" />Connect</a>}
          </div>
        </li>;
      })}
    </ul>}
  </section>;
}

// EmailSetupForm asks an admin for the mail server to send invites through,
// and calls onSaved once it is saved.
export function EmailSetupForm({ onSaved, onCancel, onSignedOut }) {
  const [form, setForm] = useState({ smtp_host: "", smtp_port: 587, from: "", username: "", password: "" });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const set = name => event => setForm(current => ({ ...current, [name]: event.target.value }));

  async function save(event) {
    event.preventDefault();
    setSaving(true);
    setError("");
    try {
      const saved = await api("/api/v1/settings/email", { method: "PUT", body: { ...form, smtp_port: Number(form.smtp_port) } });
      await onSaved?.(saved);
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setError(failure.message);
    } finally {
      setSaving(false);
    }
  }

  return <form className="email-setup" onSubmit={save} aria-labelledby="email-setup-heading">
    <p id="email-setup-heading" className="email-setup-title"><Mail className="size-4" aria-hidden="true" /><strong>Email this invite</strong></p>
    <p className="field-hint">Machinist has no mail server yet. Give it one, such as your email provider's SMTP server, and it sends invite links itself.</p>
    <div className="email-setup-grid">
      <div>
        <label className="field-label" htmlFor="smtp-host">SMTP server</label>
        <input id="smtp-host" className="field-control" placeholder="smtp.office365.com" value={form.smtp_host} onChange={set("smtp_host")} disabled={saving} required autoFocus />
      </div>
      <div>
        <label className="field-label" htmlFor="smtp-port">Port</label>
        <Select id="smtp-port" value={String(form.smtp_port)} onChange={value => setForm(current => ({ ...current, smtp_port: Number(value) }))} disabled={saving}>
          {smtpPorts.map(([port, label]) => <option key={port} value={String(port)}>{label}</option>)}
        </Select>
      </div>
      <div className="email-setup-wide">
        <label className="field-label" htmlFor="smtp-from">Send from</label>
        <input id="smtp-from" className="field-control" placeholder="Machinist <machinist@example.com>" value={form.from} onChange={set("from")} disabled={saving} required />
      </div>
      <div>
        <label className="field-label" htmlFor="smtp-username">User name</label>
        <input id="smtp-username" className="field-control" autoComplete="off" placeholder="machinist@example.com" value={form.username} onChange={set("username")} disabled={saving} />
      </div>
      <div>
        <label className="field-label" htmlFor="smtp-password">Password</label>
        <input id="smtp-password" className="field-control" type="password" autoComplete="new-password" value={form.password} onChange={set("password")} disabled={saving} />
      </div>
    </div>
    <p className="field-hint">Leave the user name empty if the server takes mail without signing in. The password is kept encrypted. Some providers need an app password here.</p>
    {error && <p className="form-error" role="alert">{error}</p>}
    <div className="linked-token-actions">
      <Button type="submit" size="sm" disabled={saving || !form.smtp_host.trim() || !form.from.trim()} aria-busy={saving || undefined}>
        {saving && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
        {saving ? "Saving" : "Save and send invite"}
      </Button>
      {onCancel && <Button type="button" variant="ghost" size="sm" onClick={onCancel} disabled={saving}>Not now</Button>}
    </div>
  </form>;
}
