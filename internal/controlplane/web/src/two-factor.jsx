import React, { useEffect, useState } from "react";
import { Check, Copy, Download, KeyRound, LoaderCircle, LogOut, RefreshCw, ShieldCheck, ShieldOff } from "lucide-react";
import { Brand } from "@/components/ui/brand";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { copyText } from "@/lib/clipboard";
import { codeReady, recoveryCodesText } from "./accounts.js";
import { api, SignedOutError } from "./api.js";
import { dayLabel } from "./settings.js";
import { useResource } from "./settings-pages.jsx";

// CodeField asks for a code from the member's authenticator app, or, when
// recoveryAllowed, one of their recovery codes as well.
function CodeField({ id, value, onChange, disabled, recoveryAllowed = false }) {
  return <input
    id={id}
    className="field-control two-factor-input"
    type="text"
    inputMode={recoveryAllowed ? "text" : "numeric"}
    autoComplete="one-time-code"
    autoCapitalize="none"
    spellCheck={false}
    maxLength={recoveryAllowed ? 20 : 7}
    placeholder={recoveryAllowed ? "123456 or a recovery code" : "123456"}
    value={value}
    onChange={event => onChange(event.target.value)}
    disabled={disabled}
    autoFocus
    required
  />;
}

// RecoveryCodes shows a member's new recovery codes, once, to copy or save.
function RecoveryCodes({ codes, onDone }) {
  const [copied, setCopied] = useState(false);
  const text = recoveryCodesText(codes, window.location.host);

  function download() {
    const link = document.createElement("a");
    link.href = URL.createObjectURL(new Blob([text], { type: "text/plain;charset=utf-8" }));
    link.download = "machinist-recovery-codes.txt";
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  }

  async function copy() {
    try {
      await copyText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
    }
  }

  return <div className="two-factor-codes" role="region" aria-labelledby="recovery-codes-heading">
    <h3 id="recovery-codes-heading" className="two-factor-step-title">Save your recovery codes</h3>
    <p className="field-hint">Each one signs you in once if you lose your phone. Keep them somewhere safe, such as your password manager: Machinist shows them only now.</p>
    <ol className="recovery-code-list">
      {codes.map(code => <li key={code}><code>{code}</code></li>)}
    </ol>
    <div className="linked-token-actions">
      <Button variant="outline" size="sm" onClick={copy}>
        {copied ? <Check className="size-3.5" aria-hidden="true" /> : <Copy className="size-3.5" aria-hidden="true" />}
        {copied ? "Copied" : "Copy"}
      </Button>
      <Button variant="outline" size="sm" onClick={download}><Download className="size-3.5" aria-hidden="true" />Download</Button>
      <Button size="sm" onClick={onDone}>I have saved them</Button>
    </div>
  </div>;
}

// Setup walks the member through adding Machinist to their authenticator app:
// scan the code, or type the key, then enter the code it shows.
function Setup({ setup, working, error, onEnable, onCancel, cancelLabel = "Cancel" }) {
  const [code, setCode] = useState("");
  const [copied, setCopied] = useState(false);

  async function copyKey() {
    try {
      await copyText(setup.secret.replace(/\s/g, ""));
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
    }
  }

  function submit(event) {
    event.preventDefault();
    onEnable(code.trim());
  }

  return <form className="two-factor-setup" onSubmit={submit} aria-label="Set up an authenticator app">
    {/* The control plane draws the code; the page's content policy keeps
        data: images out, so it goes in as markup. */}
    <div className="two-factor-qr" role="img" aria-label="QR code to add Machinist to your authenticator app" dangerouslySetInnerHTML={{ __html: setup.qr_svg }} />
    <div className="two-factor-setup-steps">
      <h3 className="two-factor-step-title">1. Scan this with your authenticator app</h3>
      <p className="field-hint">Google Authenticator, Microsoft Authenticator, 1Password, Authy and others all work. Can&apos;t scan it? Enter this key instead:</p>
      <div className="two-factor-key">
        <code>{setup.secret}</code>
        <Button type="button" variant="ghost" size="sm" onClick={copyKey} aria-label="Copy the key">
          {copied ? <Check className="size-3.5" aria-hidden="true" /> : <Copy className="size-3.5" aria-hidden="true" />}
        </Button>
      </div>
      <h3 className="two-factor-step-title"><label htmlFor="two-factor-setup-code">2. Enter the code it shows</label></h3>
      <CodeField id="two-factor-setup-code" value={code} onChange={setCode} disabled={working} />
      {error && <p className="form-error" role="alert">{error}</p>}
      <div className="linked-token-actions">
        <Button type="submit" size="sm" disabled={working || !codeReady(code, false)} aria-busy={working || undefined}>
          {working ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <ShieldCheck className="size-3.5" aria-hidden="true" />}
          {working ? "Turning on" : "Turn on"}
        </Button>
        <Button type="button" variant="ghost" size="sm" onClick={onCancel} disabled={working}>{cancelLabel}</Button>
      </div>
    </div>
  </form>;
}

// ConfirmWithCode asks for a code before changing two-factor authentication.
function ConfirmWithCode({ id, lead, action, icon: Icon, working, error, onSubmit, onCancel }) {
  const [code, setCode] = useState("");
  function submit(event) {
    event.preventDefault();
    onSubmit(code.trim());
  }
  const ready = codeReady(code, false) || codeReady(code, true);
  return <form className="linked-token-form two-factor-confirm" onSubmit={submit}>
    <label className="field-label" htmlFor={id}>{lead}</label>
    <CodeField id={id} value={code} onChange={setCode} disabled={working} recoveryAllowed />
    {error && <p className="form-error" role="alert">{error}</p>}
    <div className="linked-token-actions">
      <Button type="submit" variant="outline" size="sm" disabled={working || !ready} aria-busy={working || undefined}>
        {working ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Icon className="size-3.5" aria-hidden="true" />}
        {action}
      </Button>
      <Button type="button" variant="ghost" size="sm" onClick={onCancel} disabled={working}>Cancel</Button>
    </div>
  </form>;
}

// TwoFactorPanel is My Account's two-factor authentication: setting up an
// authenticator app, renewing recovery codes, and turning it off.
export function TwoFactorPanel({ onSignedOut }) {
  const { data, error: loadError, retrying, retry } = useResource(["/api/v1/me/two-factor"], onSignedOut, { formatError: msg => msg });
  const [state, setState] = useState(null);
  const view = state || data?.[0] || null;
  // step is what the panel asks for: "setup", "renew", "disable", or "" for
  // nothing; codes are recovery codes to show once.
  const [step, setStep] = useState("");
  const [setup, setSetup] = useState(null);
  const [codes, setCodes] = useState(null);
  const [working, setWorking] = useState(false);
  const [error, setError] = useState("");

  async function request(work) {
    setWorking(true);
    setError("");
    try {
      return await work();
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setError(failure.message);
      return null;
    } finally {
      setWorking(false);
    }
  }

  async function startSetup() {
    const reply = await request(() => api("/api/v1/me/two-factor/setup", { method: "POST" }));
    if (reply) {
      setSetup(reply);
      setStep("setup");
    }
  }

  async function enable(code) {
    const reply = await request(() => api("/api/v1/me/two-factor/enable", { method: "POST", body: { code } }));
    if (reply) {
      setState(reply.two_factor);
      setCodes(reply.recovery_codes);
      setSetup(null);
      setStep("");
    }
  }

  async function cancelSetup() {
    // Drop the half-added app, so it cannot be confirmed later by mistake.
    await request(() => api("/api/v1/me/two-factor/disable", { method: "POST", body: {} }).catch(failure => {
      if (failure.status !== 404) throw failure;
    }));
    setSetup(null);
    setStep("");
  }

  async function renew(code) {
    const reply = await request(() => api("/api/v1/me/two-factor/recovery-codes", { method: "POST", body: { code } }));
    if (reply) {
      setState(reply.two_factor);
      setCodes(reply.recovery_codes);
      setStep("");
    }
  }

  async function disable(code) {
    const reply = await request(() => api("/api/v1/me/two-factor/disable", { method: "POST", body: { code } }));
    if (reply) {
      setState(reply);
      setStep("");
    }
  }

  function open(next) {
    setError("");
    setStep(next);
  }


  const lowOnCodes = view?.enabled && view.recovery_codes_left <= 3;

  return <section className="panel" aria-labelledby="account-two-factor-heading">
    <h2 id="account-two-factor-heading" className="label"><ShieldCheck className="size-3.5" aria-hidden="true" /> Two-factor authentication</h2>
    {loadError && <ErrorBanner message={loadError} onRetry={retry} retrying={retrying} />}
    {!view && !loadError && <p className="page-note" role="status">Loading two-factor authentication…</p>}
    {view && <ul className="list linked-list">
      <li className="linked-item">
        <div className={view.enabled ? "linked-mark two-factor-mark-on" : "linked-mark"}><KeyRound className="size-4" aria-hidden="true" /></div>
        <div className="linked-info">
          <div className="session-title">
            <strong>Authenticator app</strong>
            {view.enabled
              ? <span className="pill pill-success">On</span>
              : <span className="pill">Off</span>}
          </div>
          <p className="ticket-meta">
            {!view.available && !view.enabled && view.reason}
            {view.available && !view.enabled && "Signing in asks for a code from an app on your phone too, whether you use a password, GitHub or Microsoft."}
            {view.enabled && <>
              On since {dayLabel(view.enabled_at)}
              {" · "}
              <span className={lowOnCodes ? "two-factor-low" : undefined}>{view.recovery_codes_left} recovery {view.recovery_codes_left === 1 ? "code" : "codes"} left</span>
              {view.required && " · Required by an admin"}
            </>}
          </p>
        </div>
        <div className="linked-actions">
          {!view.enabled && view.available && step !== "setup" && !codes && <Button variant="outline" size="sm" onClick={startSetup} disabled={working} aria-busy={working || undefined}>
            {working ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <ShieldCheck className="size-3.5" aria-hidden="true" />}
            Set up
          </Button>}
          {view.enabled && !step && !codes && <div className="two-factor-actions">
            <Button variant="outline" size="sm" onClick={() => open("renew")}><RefreshCw className="size-3.5" aria-hidden="true" />New recovery codes</Button>
            {!view.required && <Button variant="outline" size="sm" className="text-danger" onClick={() => open("disable")}><ShieldOff className="size-3.5" aria-hidden="true" />Turn off</Button>}
          </div>}
        </div>
        {step === "setup" && setup && <div className="two-factor-row-body">
          <Setup setup={setup} working={working} error={error} onEnable={enable} onCancel={cancelSetup} />
        </div>}
        {step === "renew" && <ConfirmWithCode id="two-factor-renew-code" lead="Enter a code from your app to replace all your recovery codes" action="Make new codes" icon={RefreshCw}
          working={working} error={error} onSubmit={renew} onCancel={() => setStep("")} />}
        {step === "disable" && <ConfirmWithCode id="two-factor-disable-code" lead="Enter a code from your app to turn two-factor authentication off" action="Turn off" icon={ShieldOff}
          working={working} error={error} onSubmit={disable} onCancel={() => setStep("")} />}
        {codes && <div className="two-factor-row-body"><RecoveryCodes codes={codes} onDone={() => setCodes(null)} /></div>}
      </li>
    </ul>}
    {error && !step && <ErrorBanner message={error} />}
  </section>;
}

// TwoFactorGate stands in for the whole app while an admin requires
// two-factor authentication and the member has no authenticator app yet:
// they set one up, save their recovery codes, and go on.
export function TwoFactorGate({ onDone, onSignOut, signingOut = false }) {
  const [setup, setSetup] = useState(null);
  const [codes, setCodes] = useState(null);
  const [working, setWorking] = useState(false);
  const [error, setError] = useState("");

  async function request(work) {
    setWorking(true);
    setError("");
    try {
      return await work();
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignOut?.();
      else setError(failure.message);
      return null;
    } finally {
      setWorking(false);
    }
  }

  async function start() {
    const reply = await request(() => api("/api/v1/me/two-factor/setup", { method: "POST" }));
    if (reply) setSetup(reply);
  }

  useEffect(() => { start(); }, []); // eslint-disable-line react-hooks/exhaustive-deps

  async function enable(code) {
    const reply = await request(() => api("/api/v1/me/two-factor/enable", { method: "POST", body: { code } }));
    if (reply) setCodes(reply.recovery_codes);
  }

  return <main className="sign-in">
    <div className="sign-in-card two-factor-gate">
      <Brand />
      <div className="two-factor-mark" aria-hidden="true"><ShieldCheck className="size-5" /></div>
      <h1 className="sign-in-title">Set up two-factor authentication</h1>
      {!codes && <p className="field-hint sign-in-lead">An admin requires a code from an authenticator app each time you sign in. Set one up to go on.</p>}
      {!setup && !codes && working && <p className="field-hint" role="status">Making your key…</p>}
      {!setup && !codes && !working && error && <ErrorBanner message={error} onRetry={start} />}
      {setup && !codes && <Setup setup={setup} working={working} error={error} onEnable={enable} onCancel={onSignOut} cancelLabel="Sign out" />}
      {codes && <RecoveryCodes codes={codes} onDone={onDone} />}
      {!setup && !codes && <button type="button" className="sign-in-link sign-in-back" onClick={onSignOut} disabled={signingOut}><LogOut className="size-3.5" aria-hidden="true" />Sign out</button>}
    </div>
  </main>;
}

// TwoFactorRulePanel lets admins require two-factor authentication of every
// member, on Settings → Members.
export function TwoFactorRulePanel({ onSignedOut }) {
  const { data, error: loadError, retrying, retry } = useResource(["/api/v1/team/two-factor"], onSignedOut, { formatError: msg => msg });
  const [state, setState] = useState(null);
  const rule = state || data?.[0] || null;
  const [working, setWorking] = useState(false);
  const [error, setError] = useState("");

  async function change(required) {
    setWorking(true);
    setError("");
    try {
      setState(await api("/api/v1/team/two-factor", { method: "PUT", body: { required } }));
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setError(failure.message);
    } finally {
      setWorking(false);
    }
  }

  const without = rule?.members_without || 0;
  const people = `${without} ${without === 1 ? "member has" : "members have"}`;
  return <section className="panel" aria-labelledby="team-two-factor-heading">
    <h2 id="team-two-factor-heading" className="label"><ShieldCheck className="size-3.5" aria-hidden="true" /> Two-factor authentication</h2>
    {loadError && <ErrorBanner message={loadError} onRetry={retry} retrying={retrying} />}
    {!rule && !loadError && <p className="page-note" role="status">Loading…</p>}
    {rule && <ul className="list linked-list">
      <li className="linked-item">
        <div className={rule.required ? "linked-mark two-factor-mark-on" : "linked-mark"}><ShieldCheck className="size-4" aria-hidden="true" /></div>
        <div className="linked-info">
          <div className="session-title">
            <strong>Require for everyone</strong>
            {rule.required ? <span className="pill pill-success">Required</span> : <span className="pill">Optional</span>}
          </div>
          <p className="ticket-meta">
            {!rule.available && !rule.required && rule.reason}
            {rule.available && !rule.required && `Everyone signs in with a code from an authenticator app, and anyone without one sets it up before going on. ${without ? `${people} no app yet.` : "Everyone has one already."}`}
            {rule.required && (without ? `${people} no app yet, and will set one up at their next visit.` : "Every member signs in with a code.")}
          </p>
        </div>
        <div className="linked-actions">
          {rule.required
            ? <Button variant="outline" size="sm" onClick={() => change(false)} disabled={working} aria-busy={working || undefined}>
              {working && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}Stop requiring
            </Button>
            : rule.available && <Button variant="outline" size="sm" onClick={() => change(true)} disabled={working} aria-busy={working || undefined}>
              {working ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <ShieldCheck className="size-3.5" aria-hidden="true" />}Require
            </Button>}
        </div>
        {error && <p className="form-error two-factor-row-body" role="alert">{error}{/yourself/.test(error) && <> <a href="#/settings/account">Open My Account</a></>}</p>}
      </li>
    </ul>}
  </section>;
}
