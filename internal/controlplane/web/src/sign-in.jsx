import React, { useEffect, useRef, useState } from "react";
import { KeyRound, LoaderCircle } from "lucide-react";
import { Brand } from "@/components/ui/brand";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { resetSecret, signInMethods } from "./accounts.js";
import { api, SignedOutError } from "./api.js";
import { ForgotPasswordForm, InvitePasswordForm, PasswordSignInForm, ResetPasswordForm } from "./password-forms.jsx";

const oauthErrorMessages = {
  disabled: "Your account has been disabled. Contact an administrator to regain access.",
  not_invited: "That account is not invited to this Machinist instance. Ask an admin for an invite link, then open it to sign in.",
  oauth_denied: "Sign-in was cancelled.",
  oauth_failed: "Sign-in could not be completed. Please try again.",
  tenant: "Your Microsoft account's organization is not allowed to sign in to this Machinist instance.",
  microsoft_refused: "Microsoft did not let you sign in. Your organization may need an admin to approve Machinist first.",
  auth0_refused: "Your organization's sign-in did not let you in. Ask your administrator for access to Machinist.",
  no_role: "Your account has no Machinist role yet. Ask your administrator to give you one, then sign in again.",
};

function parseHashError(hash) {
  const queryIndex = hash.indexOf("?");
  if (queryIndex < 0) return "";
  const params = new URLSearchParams(hash.slice(queryIndex + 1));
  const code = params.get("error") || "";
  return oauthErrorMessages[code] || "";
}

function parseInviteSecret(hash) {
  if (!hash.startsWith("#/invite#")) return "";
  // Auth0 may add a query to the address it returns to after someone
  // chooses a password; the secret never has one.
  return hash.slice("#/invite#".length).split(/[?&]/)[0].trim();
}

function buildOAuthStartURL(base, hash) {
  if (!hash || hash.startsWith("#/sign-in") || hash.startsWith("#/invite")) return base;
  const sep = base.includes("?") ? "&" : "?";
  return `${base}${sep}return_to=${encodeURIComponent("/" + hash)}`;
}

// ProviderMark is a provider's logo, drawn small beside its name.
export function ProviderMark({ provider, className = "size-4" }) {
  if (provider === "microsoft") {
    return <svg className={className} viewBox="0 0 16 16" aria-hidden="true">
      <rect x="0" y="0" width="7.5" height="7.5" fill="#F25022" />
      <rect x="8.5" y="0" width="7.5" height="7.5" fill="#7FBA00" />
      <rect x="0" y="8.5" width="7.5" height="7.5" fill="#00A4EF" />
      <rect x="8.5" y="8.5" width="7.5" height="7.5" fill="#FFB900" />
    </svg>;
  }
  if (provider === "auth0") return <KeyRound className={className} aria-hidden="true" />;
  if (provider === "github") {
    return <svg className={className} viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
      <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0016 8c0-4.42-3.58-8-8-8z" />
    </svg>;
  }
  return null;
}

// goTo leaves the app for another page, such as a sign-in provider's.
function goTo(url) {
  window.location.assign(url);
}

export function SignIn({ authStatus = { methods: [], token_signin_enabled: true }, error: initialError = "", onRetry, onSignedIn, onResetDone, navigate = goTo }) {
  const [token, setToken] = useState("");
  const [error, setError] = useState(() => parseHashError(window.location.hash) || initialError);
  const [showingBootError, setShowingBootError] = useState(() => !parseHashError(window.location.hash) && Boolean(initialError));
  const [retrying, setRetrying] = useState(false);
  const [invite, setInvite] = useState(null);
  // An invite link is read before anything else happens.
  const [preparingInvite, setPreparingInvite] = useState(() => Boolean(parseInviteSecret(window.location.hash)));
  const [pending, setPending] = useState(false);
  // view is what the card shows: signing in, asking for a reset link, or
  // choosing a new password through one.
  const [view, setView] = useState(() => resetSecret(window.location.hash) ? "reset" : "sign-in");
  const [forgotEmail, setForgotEmail] = useState("");

  const tokenEnabled = Boolean(authStatus.token_signin_enabled);
  const passwordEnabled = Array.isArray(authStatus.methods) && authStatus.methods.includes("password");

  // Re-sync the banner only when the boot error prop itself changes. Local
  // errors (token or invite failures) clear showingBootError and must not be
  // overwritten by a boot error the user has already moved past.
  const lastInitialError = useRef(initialError);
  useEffect(() => {
    if (lastInitialError.current === initialError) return;
    lastInitialError.current = initialError;
    if (initialError) {
      setError(initialError);
      setShowingBootError(true);
    } else if (showingBootError) {
      setError("");
      setShowingBootError(false);
    }
  }, [initialError]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    const secret = parseInviteSecret(window.location.hash);
    if (!secret) return;
    // Strip the secret from browser history immediately so it cannot linger.
    window.history.replaceState(null, "", "#/sign-in");
    let cancelled = false;
    setPreparingInvite(true);
    setShowingBootError(false);
    setError("");
    api("/api/v1/invites/prepare", { method: "POST", body: { token: secret } })
      .then(prepared => {
        if (!cancelled) setInvite(prepared);
      })
      .catch(failure => {
        if (!cancelled) setError(failure.message || "This invite link is invalid or has expired.");
      })
      .finally(() => {
        if (!cancelled) setPreparingInvite(false);
      });
    return () => { cancelled = true; };
  }, []);

  async function retry() {
    if (!onRetry) return;
    setRetrying(true);
    try {
      await onRetry();
    } finally {
      setRetrying(false);
    }
  }

  async function submit(event) {
    event.preventDefault();
    setPending(true);
    setShowingBootError(false);
    setError("");
    try {
      await api("/api/v1/session", { method: "POST", body: { token: token.trim() } });
      onSignedIn();
    } catch (failure) {
      setError(failure instanceof SignedOutError ? "That token is not valid. Check it, or create one with machinist token create <name>." : failure.message);
    } finally {
      setPending(false);
    }
  }

  const methods = signInMethods(authStatus, invite);
  const accountsEnabled = methods.length > 0;
  // An email invite may be accepted with a password for its address.
  const invitePassword = Boolean(invite?.password);
  const passwordForm = passwordEnabled && !invite;
  const anyAccount = accountsEnabled || passwordForm || invitePassword;
  // With Auth0 the only way in, its login page is the sign-in page: go
  // straight there. An error stays on this page, with its button to try
  // again, so a refusal cannot send the browser round in a loop.
  const auth0Only = methods.length === 1 && methods[0].method === "auth0" && !tokenEnabled && !passwordEnabled && !invitePassword;
  const goToAuth0 = auth0Only && view === "sign-in" && !error && !preparingInvite;
  useEffect(() => {
    if (goToAuth0) navigate(buildOAuthStartURL(methods[0].start, window.location.hash));
  }, [goToAuth0]); // eslint-disable-line react-hooks/exhaustive-deps

  if (goToAuth0 || (auth0Only && preparingInvite)) {
    return <main className="sign-in">
      <div className="sign-in-card">
        <Brand />
        <p className="sign-in-invite sign-in-redirect" role="status">
          <LoaderCircle className="size-4 state-working" aria-hidden="true" />
          {preparingInvite ? "Checking invite link…" : "Taking you to sign in…"}
        </p>
      </div>
    </main>;
  }

  if (view === "reset") {
    return <main className="sign-in">
      <div className="sign-in-card">
        <Brand />
        <ResetPasswordForm onSignedIn={onSignedIn} onDone={() => { setView("sign-in"); onResetDone?.(); }} />
      </div>
    </main>;
  }
  if (view === "forgot") {
    return <main className="sign-in">
      <div className="sign-in-card">
        <Brand />
        <ForgotPasswordForm initialEmail={forgotEmail} onBack={() => setView("sign-in")} />
      </div>
    </main>;
  }

  return <main className="sign-in">
    <div className="sign-in-card">
      <Brand />
      {preparingInvite && <p className="sign-in-invite">Checking invite link…</p>}
      {invite && <p className="sign-in-invite" role="status">
        {invite.roles_managed ? "You have been invited." : <>You have been invited as <strong>{invite.role}</strong>.</>}{" "}
        {invitePassword
          ? `Choose a password to accept${accountsEnabled ? ", or use an account you already have" : ""}.`
          : `Sign in to accept${methods.length > 1 ? ", with whichever account you like" : ""}.`}
      </p>}
      {invitePassword && <InvitePasswordForm invite={invite} onSignedIn={onSignedIn} />}
      {passwordForm && <PasswordSignInForm resetByEmail={Boolean(authStatus.password_reset_email)} onForgot={email => { setForgotEmail(email); setView("forgot"); }} onSignedIn={onSignedIn} autoFocus />}
      {(invitePassword || passwordForm) && accountsEnabled && <div className="sign-in-divider"><span>or continue with</span></div>}
      {accountsEnabled && <div className="sign-in-accounts">
        {methods.map(({ method, label, start }) => <a key={method} className={`sign-in-oauth-btn sign-in-oauth-${method}`} href={buildOAuthStartURL(start, window.location.hash)}>
          <ProviderMark provider={method} />{label}
        </a>)}
      </div>}
      {anyAccount && tokenEnabled && <div className="sign-in-divider"><span>or sign in with a token</span></div>}
      {tokenEnabled && <form onSubmit={submit}>
        <label className="field-label" htmlFor="token">Token</label>
        <input id="token" className="field-control" type="password" autoComplete="current-password" autoFocus={!anyAccount} aria-describedby="token-hint" value={token} onChange={event => setToken(event.target.value)} disabled={pending} />
        <p id="token-hint" className="field-hint sign-in-hint">Create a token with <code>machinist token create &lt;name&gt;</code>.</p>
        <Button type="submit" disabled={pending || !token.trim()} aria-busy={pending || undefined}>
          {pending && <LoaderCircle className="size-4 state-working" aria-hidden="true" />}
          {pending ? "Signing in" : "Sign in"}
        </Button>
      </form>}
      {error && <ErrorBanner message={error} onRetry={showingBootError && onRetry ? retry : undefined} retrying={retrying} />}
    </div>
  </main>;
}
