import React, { useEffect, useState } from "react";
import { Boxes, CheckCircle2, ExternalLink, KeyRound, Link2, LoaderCircle, Mail, Plug, Unlink } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { accountNotice, azureTokenLink, githubTokenLink, passwordReady, providerNames, smtpPorts } from "./accounts.js";
import { api, SignedOutError } from "./api.js";
import { accountLine, connectHref, mcpNotice } from "./mcp-servers.js";
import { NewPasswordFields } from "./password-forms.jsx";
import { dayLabel } from "./settings.js";
import { useMcpAccounts, useResource } from "./settings-pages.jsx";
import { ProviderMark } from "./sign-in.jsx";

const rows = [
  ["password", "Email and password", "Sign in with an email address and a password of your own."],
  ["github", "GitHub", "Sign in with GitHub, or add a token so your jobs act as you on GitHub."],
  ["microsoft", "Microsoft", "Sign in with your work or personal Microsoft account."],
  ["auth0", "Auth0", "Sign in through your organization's Auth0. Your role and teams come from it."],
  ["azure_devops", "Azure DevOps", "Your jobs on Azure Repos sign in as you, and work items you tag on Azure Boards are yours."],
];

function AccountMark({ provider }) {
  if (provider === "azure_devops") return <Boxes className="size-4 linked-mark-azure" aria-hidden="true" />;
  if (provider === "password") return <Mail className="size-4" aria-hidden="true" />;
  return <ProviderMark provider={provider} />;
}

// accountLineOf is the line under a linked account's name.
function accountLineOf(provider, account) {
  const parts = [account.login && `@${account.login}`, account.name, account.email];
  if (provider === "github" && account.token) parts.push(account.token_email ? `Token for ${account.token_email}` : "Token added");
  const when = provider === "password" ? "Set" : "Linked";
  return parts.filter(Boolean).join(" · ") + (account.linked_at ? ` · ${when} ${dayLabel(account.linked_at)}` : "");
}

// TokenForm takes a personal access token, and the email of the account it is
// for when that differs from the one the member signs in with. Given
// organizations, it asks which Azure DevOps organization the token is for,
// offering those, and children is a function of the one chosen.
function TokenForm({ id, provider, organizations, organization: initialOrganization = "", working, onSubmit, onCancel, children }) {
  const [token, setToken] = useState("");
  const [email, setEmail] = useState("");
  const [organization, setOrganization] = useState(initialOrganization);
  const name = providerNames[provider];
  const asksOrganization = Array.isArray(organizations);
  const ready = token.trim() && (!asksOrganization || organization.trim());
  return <form className="linked-token-form" onSubmit={event => {
    event.preventDefault();
    if (ready) onSubmit({ token: token.trim(), email: email.trim(), ...(asksOrganization ? { organization: organization.trim() } : {}) });
  }}>
    {asksOrganization && <>
      <label className="field-label" htmlFor={`${id}-organization`}>Organization</label>
      <input id={`${id}-organization`} className="field-control" list={`${id}-organizations`} autoComplete="off" spellCheck="false" value={organization} onChange={event => setOrganization(event.target.value)} disabled={working} autoFocus aria-describedby={`${id}-organization-hint`} />
      <datalist id={`${id}-organizations`}>{organizations.map(known => <option key={known} value={known} />)}</datalist>
      <p id={`${id}-organization-hint`} className="field-hint">As in dev.azure.com/<em>organization</em>. Add a token for each organization you work in: each is a different account there.</p>
    </>}
    <label className="field-label" htmlFor={`${id}-token`}>Personal access token</label>
    <input id={`${id}-token`} className="field-control" type="password" autoComplete="off" spellCheck="false" value={token} onChange={event => setToken(event.target.value)} disabled={working} autoFocus={!asksOrganization} aria-describedby={`${id}-token-hint`} />
    <p id={`${id}-token-hint`} className="field-hint">{typeof children === "function" ? children(organization.trim()) : children}</p>
    <label className="field-label" htmlFor={`${id}-email`}>{name} account email <span className="field-optional">optional</span></label>
    <input id={`${id}-email`} className="field-control" type="email" autoComplete="off" placeholder="If it differs from the one you sign in with" value={email} onChange={event => setEmail(event.target.value)} disabled={working} aria-describedby={`${id}-email-hint`} />
    <p id={`${id}-email-hint`} className="field-hint">Machinist asks {name} whose token this is, and refuses it if that account does not have this email.</p>
    <div className="linked-token-actions">
      <Button type="submit" size="sm" disabled={working || !ready} aria-busy={working || undefined}>
        {working && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
        {working ? "Checking" : `Link ${asksOrganization && organization.trim() ? organization.trim() : name}`}
      </Button>
      <Button type="button" variant="ghost" size="sm" onClick={onCancel} disabled={working}>Cancel</Button>
    </div>
  </form>;
}

// PasswordForm sets the member's password, or changes it and the email they
// sign in with.
function PasswordForm({ account, profileEmail, working, onSubmit, onCancel }) {
  const changing = Boolean(account.linked);
  const [email, setEmail] = useState(account.email || profileEmail || "");
  const [current, setCurrent] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const emailChanged = changing && email.trim().toLowerCase() !== (account.email || "");
  // Changing only the email keeps the password, which still needs proving.
  const ready = email.trim() && (changing ? current && (passwordReady(password, confirm) || (!password && emailChanged)) : passwordReady(password, confirm));
  return <form className="linked-token-form" onSubmit={event => { event.preventDefault(); if (ready) onSubmit({ email: email.trim(), current_password: current, password }); }}>
    <label className="field-label" htmlFor="password-email">Email to sign in with</label>
    <input id="password-email" className="field-control" type="email" autoComplete="username" value={email} onChange={event => setEmail(event.target.value)} disabled={working} autoFocus={!changing} required />
    {changing && <>
      <label className="field-label" htmlFor="current-password">Current password</label>
      <input id="current-password" className="field-control" type="password" autoComplete="current-password" value={current} onChange={event => setCurrent(event.target.value)} disabled={working} autoFocus />
    </>}
    <NewPasswordFields label={changing ? "New password" : "Password"} password={password} confirm={confirm} onPassword={setPassword} onConfirm={setConfirm} disabled={working} />
    {changing && <p className="field-hint">Leave the new password empty to change only the email. Saving signs you out of your other browsers.</p>}
    <div className="linked-token-actions">
      <Button type="submit" size="sm" disabled={working || !ready} aria-busy={working || undefined}>
        {working && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
        {working ? "Saving" : changing ? "Save" : "Set password"}
      </Button>
      <Button type="button" variant="ghost" size="sm" onClick={onCancel} disabled={working}>Cancel</Button>
    </div>
  </form>;
}

// nextOrganization is the Azure DevOps organization the token form starts on:
// the first Machinist knows of that the member has no token for yet.
export function nextOrganization(account) {
  const linked = new Set((account.organizations || []).map(item => item.organization.toLowerCase()));
  const known = account.known_organizations || [];
  return known.find(organization => !linked.has(organization.toLowerCase())) ?? (known.length ? "" : account.organization || "");
}

const savedMessages = {
  password: "Your password is saved. You can sign in with it.",
  github: "Your GitHub token is linked. Your jobs on GitHub now act as you.",
  azure_devops: "Your Azure DevOps token is linked. Your jobs on Azure Repos in that organization now sign in as you.",
};

// LinkedAccountsPanel lists the accounts a member can link to theirs, and
// links and unlinks them.
export function LinkedAccountsPanel({ profileEmail = "", onSignedOut }) {
  const { data, error: loadError, retrying, retry, reload } = useResource(["/api/v1/me/linked-accounts"], onSignedOut, { formatError: msg => msg });
  const accounts = data?.[0] || null;
  const [notice, setNotice] = useState(() => accountNotice(window.location.hash));
  const [busy, setBusy] = useState("");
  const [actionError, setActionError] = useState("");
  // editing is the row whose form is open, if any.
  const [editing, setEditing] = useState("");

  useEffect(() => {
    // The notice is shown once: keep it out of history.
    if (window.location.hash.includes("?")) window.history.replaceState(null, "", window.location.hash.split("?")[0]);
  }, []);

  const signIns = accounts ? ["password", "github", "microsoft", "auth0"].filter(provider => accounts[provider]?.linked && accounts[provider]?.sign_in).length : 0;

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

  async function save(provider, path, method, body) {
    if (await act(provider, () => api(path, { method, body }))) {
      setEditing("");
      setNotice({ ok: true, message: savedMessages[provider] });
    }
  }

  const unlink = path => act(path, () => api(`/api/v1/me/linked-accounts/${path}`, { method: "DELETE" }));
  const open = provider => { setActionError(""); setNotice(null); setEditing(provider); };
  const close = () => setEditing("");

  return <section className="panel" aria-labelledby="account-linked-heading">
    <h2 id="account-linked-heading" className="label"><Link2 className="size-3.5" aria-hidden="true" /> Sign-in and linked accounts</h2>
    {notice && <p className={notice.ok ? "linked-notice" : "form-error"} role={notice.ok ? "status" : "alert"}>
      {notice.ok && <CheckCircle2 className="size-4" aria-hidden="true" />}{notice.message}
    </p>}
    {loadError && <ErrorBanner message={loadError} onRetry={retry} retrying={retrying} />}
    {actionError && <ErrorBanner message={actionError} />}
    {!accounts && !loadError && <p className="page-note" role="status">Loading linked accounts…</p>}
    {accounts && <ul className="list linked-list">
      {rows.filter(([provider]) => accounts[provider]).map(([provider, name, purpose]) => {
        const account = accounts[provider] || {};
        const path = provider === "azure_devops" ? "azure-devops" : provider;
        const working = busy === provider || busy === path || (provider === "github" && busy === "github-token");
        const lastSignIn = account.sign_in && account.linked && signIns <= 1;
        const isEditing = editing === provider;
        return <li key={provider} className="linked-item">
          <div className="linked-mark"><AccountMark provider={provider} /></div>
          <div className="linked-info">
            <div className="session-title">
              <strong>{name}</strong>
              {account.linked && <span className="pill pill-success">{provider === "password" ? "Set" : "Linked"}</span>}
              {provider === "github" && account.token && <span className="pill">Token</span>}
            </div>
            {account.linked && provider !== "azure_devops"
              ? <p className="ticket-meta">{accountLineOf(provider, account)}</p>
              : <p className="ticket-meta">{account.available ? purpose : account.reason}</p>}
            {provider === "azure_devops" && account.organizations?.length > 0 && <ul className="linked-organizations">
              {account.organizations.map(linked => {
                const organizationPath = `azure-devops?organization=${encodeURIComponent(linked.organization)}`;
                return <li key={linked.organization}>
                  <div>
                    <strong>{linked.organization}</strong>
                    <span className="ticket-meta">{[linked.name, linked.email].filter(Boolean).join(" · ")}{linked.linked_at ? ` · Linked ${dayLabel(linked.linked_at)}` : ""}</span>
                  </div>
                  <Button variant="ghost" size="sm" onClick={() => unlink(organizationPath)} disabled={Boolean(busy)} aria-busy={busy === organizationPath || undefined} aria-label={`Unlink ${linked.organization}`}>
                    {busy === organizationPath ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Unlink className="size-3.5" aria-hidden="true" />}
                    Unlink
                  </Button>
                </li>;
              })}
            </ul>}
          </div>
          <div className="linked-actions">
            {provider === "password" && account.available && !isEditing && <Button variant="outline" size="sm" onClick={() => open(provider)} disabled={Boolean(busy)}>
              <KeyRound className="size-3.5" aria-hidden="true" />{account.linked ? "Change" : "Set password"}
            </Button>}
            {provider === "github" && account.token && <Button variant="outline" size="sm" onClick={() => unlink("github-token")} disabled={Boolean(busy)} aria-busy={busy === "github-token" || undefined}>
              {busy === "github-token" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Unlink className="size-3.5" aria-hidden="true" />}
              Remove token
            </Button>}
            {provider === "github" && account.token_available && !account.token && !isEditing && <Button variant="outline" size="sm" onClick={() => open(provider)} disabled={Boolean(busy)}>
              <KeyRound className="size-3.5" aria-hidden="true" />Add token
            </Button>}
            {provider === "azure_devops" && account.available && !isEditing && <Button variant="outline" size="sm" onClick={() => open(provider)} disabled={Boolean(busy)}>
              <KeyRound className="size-3.5" aria-hidden="true" />{account.linked ? "Add organization" : "Add token"}
            </Button>}
            {account.linked && provider !== "azure_devops" && <Button variant="outline" size="sm" onClick={() => unlink(path)} disabled={Boolean(busy) || lastSignIn} aria-busy={busy === path || undefined} title={lastSignIn ? "This is how you sign in. Add another way first." : undefined}>
              {busy === path ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Unlink className="size-3.5" aria-hidden="true" />}
              {provider === "password" ? "Remove" : "Unlink"}
            </Button>}
            {!account.linked && account.sign_in && ["github", "microsoft", "auth0"].includes(provider) && account.available && <a className="btn-link-account" href={`/auth/${provider}/start?link=1`}>
              <Link2 className="size-3.5" aria-hidden="true" />Link {name}
            </a>}
          </div>
          {isEditing && provider === "password" && <PasswordForm account={account} profileEmail={profileEmail} working={working} onCancel={close}
            onSubmit={body => save(provider, "/api/v1/me/password", "PUT", body)} />}
          {isEditing && provider === "github" && <TokenForm id="github" provider="github" working={working} onCancel={close}
            onSubmit={body => save(provider, "/api/v1/me/linked-accounts/github", "POST", body)}>
            Make a <a href={githubTokenLink} target="_blank" rel="noreferrer">fine-grained token <ExternalLink className="inline size-3" aria-hidden="true" /></a> for the repositories Machinist works on, with
            {" "}<strong>Contents</strong>, <strong>Pull requests</strong> and <strong>Issues</strong> (Read &amp; write). Machinist checks it with GitHub and keeps it encrypted; your jobs then commit and open pull requests as you.
          </TokenForm>}
          {isEditing && provider === "azure_devops" && <TokenForm id="azure" provider="azure_devops" working={working} onCancel={close}
            organizations={account.known_organizations || []} organization={nextOrganization(account)}
            onSubmit={body => save(provider, "/api/v1/me/linked-accounts/azure-devops", "POST", body)}>
            {organization => <>
              Make one in <a href={azureTokenLink(organization)} target="_blank" rel="noreferrer">{organization || "Azure DevOps"} → Personal access tokens <ExternalLink className="inline size-3" aria-hidden="true" /></a>, signed in as the account you use there, with
              {" "}<strong>Code (Read &amp; write)</strong> and <strong>Work Items (Read &amp; write)</strong>. Machinist checks it with Azure DevOps and keeps it encrypted; when it expires, add a new one.
            </>}
          </TokenForm>}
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
