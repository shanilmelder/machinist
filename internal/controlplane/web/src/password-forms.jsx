import React, { useEffect, useState } from "react";
import { ArrowLeft, LoaderCircle, MailCheck, ShieldCheck } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { codeReady, minPasswordLength, passwordProblem, passwordReady, resetSecret } from "./accounts.js";
import { api, SignedOutError } from "./api.js";

// NewPasswordFields asks for a new password twice, and says what is wrong as
// the person types.
export function NewPasswordFields({ password, confirm, onPassword, onConfirm, disabled, label = "Password", autoFocus = false }) {
  const problem = passwordProblem(password, confirm);
  return <>
    <label className="field-label" htmlFor="new-password">{label}</label>
    <input id="new-password" className="field-control" type="password" autoComplete="new-password" value={password} onChange={event => onPassword(event.target.value)} disabled={disabled} autoFocus={autoFocus} aria-describedby="new-password-hint" aria-invalid={problem && !confirm ? true : undefined} />
    <label className="field-label sign-in-field-gap" htmlFor="confirm-password">Confirm password</label>
    <input id="confirm-password" className="field-control" type="password" autoComplete="new-password" value={confirm} onChange={event => onConfirm(event.target.value)} disabled={disabled} aria-describedby="new-password-hint" aria-invalid={problem && confirm ? true : undefined} />
    <p id="new-password-hint" className={problem ? "field-hint field-hint-problem" : "field-hint"} aria-live="polite">
      {problem || `At least ${minPasswordLength} characters. A few unrelated words make a strong one.`}
    </p>
  </>;
}

function SubmitButton({ pending, ready, idle, working }) {
  return <Button type="submit" disabled={pending || !ready} aria-busy={pending || undefined}>
    {pending && <LoaderCircle className="size-4 state-working" aria-hidden="true" />}
    {pending ? working : idle}
  </Button>;
}

// useSubmit runs a form's request, keeping its pending state and error.
function useSubmit() {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  async function run(work, describe = failure => failure.message) {
    setPending(true);
    setError("");
    try {
      return await work();
    } catch (failure) {
      setError(describe(failure));
      return undefined;
    } finally {
      setPending(false);
    }
  }
  return { pending, error, setError, run };
}

// PasswordSignInForm signs a member in with their email address and password.
export function PasswordSignInForm({ resetByEmail, onForgot, onSignedIn, onTwoFactor, autoFocus }) {
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const { pending, error, run } = useSubmit();

  async function submit(event) {
    event.preventDefault();
    const done = await run(
      () => api("/api/v1/auth/password", { method: "POST", body: { email: email.trim(), password } }),
      failure => failure instanceof SignedOutError ? "That email and password do not match an account here." : failure.message,
    );
    if (done?.two_factor_required) onTwoFactor();
    else if (done) onSignedIn();
  }

  return <form onSubmit={submit} aria-label="Sign in with email">
    <label className="field-label" htmlFor="email">Email</label>
    <input id="email" className="field-control" type="email" autoComplete="username" value={email} onChange={event => setEmail(event.target.value)} disabled={pending} autoFocus={autoFocus} required />
    <div className="sign-in-label-row sign-in-field-gap">
      <label className="field-label" htmlFor="password">Password</label>
      {resetByEmail && <button type="button" className="sign-in-link" onClick={() => onForgot(email.trim())}>Forgot password?</button>}
    </div>
    <input id="password" className="field-control" type="password" autoComplete="current-password" value={password} onChange={event => setPassword(event.target.value)} disabled={pending} required aria-describedby={resetByEmail ? undefined : "password-help"} />
    {!resetByEmail && <p id="password-help" className="field-hint sign-in-hint">Forgot it? Ask an admin for a reset link.</p>}
    <SubmitButton pending={pending} ready={Boolean(email.trim() && password)} idle="Sign in" working="Signing in" />
    {error && <p className="form-error" role="alert">{error}</p>}
  </form>;
}

// ForgotPasswordForm asks for a reset link by email.
export function ForgotPasswordForm({ initialEmail = "", onBack }) {
  const [email, setEmail] = useState(initialEmail);
  const [sentTo, setSentTo] = useState("");
  const { pending, error, run } = useSubmit();

  async function submit(event) {
    event.preventDefault();
    const address = email.trim();
    const done = await run(() => api("/api/v1/auth/password/forgot", { method: "POST", body: { email: address } }));
    if (done) setSentTo(address);
  }

  return <div className="sign-in-panel">
    <h1 className="sign-in-title">Reset your password</h1>
    {sentTo
      ? <p className="linked-notice" role="status"><MailCheck className="size-4" aria-hidden="true" />If {sentTo} signs in here, a reset link is on its way. It works for an hour.</p>
      : <form onSubmit={submit}>
        <p className="field-hint sign-in-lead">Enter the email you sign in with, and Machinist emails you a link to choose a new password.</p>
        <label className="field-label" htmlFor="forgot-email">Email</label>
        <input id="forgot-email" className="field-control" type="email" autoComplete="username" value={email} onChange={event => setEmail(event.target.value)} disabled={pending} autoFocus required />
        <SubmitButton pending={pending} ready={Boolean(email.trim())} idle="Send reset link" working="Sending" />
        {error && <p className="form-error" role="alert">{error}</p>}
      </form>}
    <button type="button" className="sign-in-link sign-in-back" onClick={onBack}><ArrowLeft className="size-3.5" aria-hidden="true" />Back to sign in</button>
  </div>;
}

// InvitePasswordForm accepts an email invite with a password for its address.
export function InvitePasswordForm({ invite, onSignedIn }) {
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const { pending, error, run } = useSubmit();

  async function submit(event) {
    event.preventDefault();
    const done = await run(() => api("/api/v1/invites/accept-password", { method: "POST", body: { name: name.trim(), password } }));
    if (done) onSignedIn();
  }

  return <form onSubmit={submit} aria-label="Create your account">
    <label className="field-label" htmlFor="invite-email">Email</label>
    <input id="invite-email" className="field-control" type="email" autoComplete="username" value={invite.email || ""} readOnly aria-describedby="invite-email-hint" />
    <p id="invite-email-hint" className="field-hint">You sign in with this address. Link GitHub or Azure DevOps on My Account later, whatever email they use.</p>
    <label className="field-label sign-in-field-gap" htmlFor="invite-name">Name</label>
    <input id="invite-name" className="field-control" autoComplete="name" value={name} onChange={event => setName(event.target.value)} disabled={pending} autoFocus />
    <div className="sign-in-field-gap" />
    <NewPasswordFields password={password} confirm={confirm} onPassword={setPassword} onConfirm={setConfirm} disabled={pending} />
    <SubmitButton pending={pending} ready={passwordReady(password, confirm)} idle="Create account" working="Creating account" />
    {error && <p className="form-error" role="alert">{error}</p>}
  </form>;
}

// ResetPasswordForm sets a new password with a reset link's secret, read from
// the address and taken out of it at once.
export function ResetPasswordForm({ onSignedIn, onTwoFactor, onDone }) {
  const [secret] = useState(() => resetSecret(window.location.hash));
  const [email, setEmail] = useState("");
  const [checking, setChecking] = useState(true);
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const { pending, error, setError, run } = useSubmit();

  useEffect(() => {
    window.history.replaceState(null, "", "#/sign-in");
    let cancelled = false;
    api("/api/v1/auth/password/reset/check", { method: "POST", body: { token: secret } })
      .then(found => { if (!cancelled) setEmail(found.email); })
      .catch(failure => { if (!cancelled) setError(failure.message || "This reset link is invalid or has expired."); })
      .finally(() => { if (!cancelled) setChecking(false); });
    return () => { cancelled = true; };
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  async function submit(event) {
    event.preventDefault();
    const done = await run(() => api("/api/v1/auth/password/reset", { method: "POST", body: { token: secret, password } }));
    if (done?.two_factor_required) onTwoFactor();
    else if (done) onSignedIn();
  }

  return <div className="sign-in-panel">
    <h1 className="sign-in-title">Choose a new password</h1>
    {checking && <p className="field-hint" role="status">Checking reset link…</p>}
    {email && <form onSubmit={submit}>
      <p className="field-hint sign-in-lead">For <strong>{email}</strong>. Setting it signs you out everywhere else.</p>
      <NewPasswordFields label="New password" password={password} confirm={confirm} onPassword={setPassword} onConfirm={setConfirm} disabled={pending} autoFocus />
      <SubmitButton pending={pending} ready={passwordReady(password, confirm)} idle="Set password and sign in" working="Saving" />
    </form>}
    {error && <ErrorBanner message={error} />}
    {!checking && !email && <button type="button" className="sign-in-link sign-in-back" onClick={onDone}><ArrowLeft className="size-3.5" aria-hidden="true" />Back to sign in</button>}
  </div>;
}

// TwoFactorForm finishes a sign-in that waits for a code from the member's
// authenticator app, or one of their recovery codes.
export function TwoFactorForm({ onSignedIn, onBack }) {
  const [code, setCode] = useState("");
  const [recovery, setRecovery] = useState(false);
  // expired is set once the sign-in cannot take a code any more.
  const [expired, setExpired] = useState(false);
  const { pending, error, setError, run } = useSubmit();

  async function verify(value) {
    const done = await run(
      () => api("/api/v1/auth/two-factor", { method: "POST", body: { code: value } }),
      failure => {
        if (failure.status === 410) setExpired(true);
        return failure.message;
      },
    );
    if (!done) {
      setCode("");
      return;
    }
    if (done.return_to && done.return_to !== "/") window.history.replaceState(null, "", done.return_to);
    onSignedIn();
  }

  function submit(event) {
    event.preventDefault();
    verify(code.trim());
  }

  function type(value) {
    setCode(value);
    if (error) setError("");
    // Six digits are the whole code: there is nothing more to wait for.
    if (!recovery && !pending && /^\d{6}$/.test(value.replace(/\s/g, ""))) verify(value);
  }

  function switchKind() {
    setRecovery(!recovery);
    setCode("");
    setError("");
  }

  return <div className="sign-in-panel">
    <div className="two-factor-mark" aria-hidden="true"><ShieldCheck className="size-5" /></div>
    <h1 className="sign-in-title">Two-factor authentication</h1>
    {!expired && <form onSubmit={submit}>
      <p className="field-hint sign-in-lead">{recovery
        ? "Enter one of the recovery codes you saved when you turned this on. Each works once."
        : "Enter the six-digit code your authenticator app shows for Machinist."}</p>
      <label className="field-label" htmlFor="two-factor-code">{recovery ? "Recovery code" : "Authentication code"}</label>
      <input
        key={recovery ? "recovery" : "app"}
        id="two-factor-code"
        className={recovery ? "field-control two-factor-input two-factor-input-recovery" : "field-control two-factor-input"}
        type="text"
        inputMode={recovery ? "text" : "numeric"}
        autoComplete={recovery ? "off" : "one-time-code"}
        autoCapitalize="none"
        spellCheck={false}
        maxLength={recovery ? 20 : 7}
        placeholder={recovery ? "xxxx-xxxx-xxxx" : "123456"}
        value={code}
        onChange={event => type(event.target.value)}
        disabled={pending}
        aria-invalid={error ? true : undefined}
        autoFocus
        required
      />
      <SubmitButton pending={pending} ready={codeReady(code, recovery)} idle="Verify" working="Verifying" />
      {error && <p className="form-error" role="alert">{error}</p>}
      <button type="button" className="sign-in-link sign-in-field-gap two-factor-switch" onClick={switchKind} disabled={pending}>
        {recovery ? "Use your authenticator app" : "Use a recovery code"}
      </button>
    </form>}
    {expired && <p className="form-error" role="alert">{error}</p>}
    <button type="button" className="sign-in-link sign-in-back" onClick={onBack}><ArrowLeft className="size-3.5" aria-hidden="true" />Back to sign in</button>
  </div>;
}
