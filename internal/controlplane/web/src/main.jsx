import React, { useCallback, useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import "@fontsource-variable/inter";
import { CalendarClock, ChartColumn, FolderGit2, LoaderCircle, LogOut, Server, Settings2 } from "lucide-react";
import { Brand } from "@/components/ui/brand";
import { cn } from "@/lib/utils";
import { redirectFor, routeFromHash, settingsHref } from "@/routes";
import { createStatusLoader } from "@/status-loader";
import { memberName, resetSecret } from "./accounts.js";
import { api, SignedOutError } from "./api.js";
import { AutomationsPage } from "./automations-view.jsx";
import { DashboardPage } from "./dashboard-page.jsx";
import { JobPage } from "./job-page.jsx";
import { ProjectPage, ProjectsPage } from "./projects-page.jsx";
import { projectsHref } from "./projects.js";
import { RunnersPage } from "./runners.jsx";
import { defaultSettingsPage } from "./settings.js";
import { settingsNeedAttention, shouldOpenSetup } from "./setup.js";
import { SettingsPage } from "./settings-page.jsx";
import { clearSettingsCache } from "./settings-pages.jsx";
import { isNewJobShortcut } from "./shortcuts.js";
import { SignIn } from "./sign-in.jsx";
import { TwoFactorGate } from "./two-factor.jsx";
import "./styles.css";

const pollMillis = 2000;
const emptyStatus = { runners: [], queue: null };
const defaultAuthStatus = { methods: [], token_signin_enabled: true };
const navigation = [["dashboard", ChartColumn, "Dashboard"], ["projects", FolderGit2, "Projects"], ["automations", CalendarClock, "Automations"], ["runners", Server, "Runners"], ["settings", Settings2, "Settings"]];

// followRedirect moves an old address, such as #/setup, to where it lives now,
// in place, so Back does not return to it. It returns the hash to show.
function followRedirect(role = "admin") {
  const moved = redirectFor(window.location.hash, role);
  if (moved) window.history.replaceState(null, "", moved);
  return window.location.hash;
}

async function loadStatus() {
  const runners = await api("/api/v1/runners");
  return { runners: runners.runners, queue: runners.queue };
}

const bootNavWidths = ["74px", "60px", "86px", "60px", "58px"];

function AppBootSkeleton() {
  return <div className="app-shell">
    <aside className="app-sidebar" aria-hidden="true">
      <Brand />
      <div className="primary-nav">
        {bootNavWidths.map((width, index) => <div key={index} className="boot-nav-item">
          <span className="skeleton skeleton-nav-icon" />
          <span className="skeleton skeleton-label" style={{ width }} />
        </div>)}
      </div>
      <div className="sidebar-foot">
        <div className="boot-user">
          <span className="skeleton skeleton-avatar-sm" />
          <span className="skeleton skeleton-label" style={{ width: "84px" }} />
        </div>
        <div className="boot-nav-item">
          <span className="skeleton skeleton-nav-icon" />
          <span className="skeleton skeleton-label" style={{ width: "56px" }} />
        </div>
      </div>
    </aside>
    <main className="app-main">
      <div className="page page-skeleton boot-skeleton" role="status" aria-busy="true">
        <span className="sr-only">Loading Machinist</span>
        <div className="page-head" aria-hidden="true">
          <span className="skeleton skeleton-page-title" />
          <div className="page-actions">
            <span className="skeleton skeleton-button" style={{ width: "120px" }} />
            <span className="skeleton skeleton-button" />
          </div>
        </div>
        <div className="board" aria-hidden="true">
          {[2, 2, 1, 2].map((count, colIndex) => <div key={colIndex} className="board-column">
            <div className="board-column-head">
              <span className="skeleton skeleton-label" style={{ width: "68px" }} />
              <span className="skeleton skeleton-dot" />
            </div>
            <div className="board-cards">
              {Array.from({ length: count }, (_, cardIndex) => <div key={cardIndex} className="skeleton-board-card">
                <div className="board-card-top">
                  <span className="skeleton skeleton-meta" style={{ width: "96px" }} />
                  <span className="skeleton skeleton-meta" style={{ width: "36px" }} />
                </div>
                <span className="skeleton skeleton-title" style={{ width: cardIndex % 2 === 0 ? "88%" : "72%" }} />
                <div className="board-card-foot">
                  <span className="skeleton skeleton-pill" style={{ width: "58px" }} />
                </div>
              </div>)}
            </div>
          </div>)}
        </div>
      </div>
    </main>
  </div>;
}

function App() {
  const [session, setSession] = useState({ checked: false, signedIn: false, me: null });
  const [authStatus, setAuthStatus] = useState(defaultAuthStatus);
  const [status, setStatus] = useState(emptyStatus);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [bootError, setBootError] = useState("");
  const role = session.me?.role || "admin";
  const isAdmin = role === "admin";
  const [route, setRoute] = useState(() => routeFromHash(followRedirect("admin"), "admin"));
  const [setup, setSetup] = useState(null);
  const [signingOut, setSigningOut] = useState(false);
  // resetting is whether this page opened on a password reset link.
  const [resetting, setResetting] = useState(() => Boolean(resetSecret(window.location.hash)));
  const signedOut = useCallback(() => {
    clearSettingsCache();
    setSetup(null);
    setSession({ checked: true, signedIn: false, me: null });
    setStatus(emptyStatus);
    setLoaded(false);
    setBootError("");
  }, []);
  const loader = useRef(null);
  if (!loader.current) loader.current = createStatusLoader({
    request: loadStatus,
    apply: result => {
      if (result.kind === "success") {
        setStatus(result.status);
        setError("");
        setLoaded(true);
      } else if (result.message === new SignedOutError().message) signedOut();
      else setError(result.message);
    },
  });

  const checkSession = useCallback(async () => {
    setBootError("");
    try {
      const found = await api("/api/v1/auth/status");
      setAuthStatus({
        methods: Array.isArray(found.methods) ? found.methods : [],
        token_signin_enabled: Boolean(found.token_signin_enabled),
        password_reset_email: Boolean(found.password_reset_email),
      });
      if (!found.authenticated) {
        signedOut();
        return;
      }
      const me = await api("/api/v1/me");
      const nextRole = me?.role || "admin";
      // An admin requires two-factor authentication, and this member has no
      // app yet: nothing else works until they set one up.
      if (me?.two_factor_setup_required) {
        setSession({ checked: true, signedIn: false, settingUpTwoFactor: true, me });
        return;
      }
      setSession({ checked: true, signedIn: true, me });
      setRoute(routeFromHash(followRedirect(nextRole), nextRole));
    } catch (failure) {
      if (failure instanceof SignedOutError) signedOut();
      else { setSession({ checked: true, signedIn: false, me: null }); setBootError(failure.message); }
    }
  }, [signedOut]);
  useEffect(() => { checkSession(); }, [checkSession]);

  useEffect(() => {
    const update = () => {
      setRoute(routeFromHash(followRedirect(role), role));
      document.documentElement.scrollTop = 0;
    };
    window.addEventListener("hashchange", update);
    return () => window.removeEventListener("hashchange", update);
  }, [role]);

  useEffect(() => {
    if (!session.signedIn || role === "viewer") return undefined;
    // n starts a job: on a project's page it opens New job, elsewhere it opens
    // the projects, since every job starts in one.
    const onKeyDown = event => {
      if (!isNewJobShortcut(event, document)) return;
      const newJob = document.getElementById("new-job-open");
      event.preventDefault();
      if (newJob) newJob.click();
      else if (window.location.hash !== projectsHref) window.location.hash = projectsHref;
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [session.signedIn, role]);

  useEffect(() => {
    if (!session.signedIn) return undefined;
    let stopped = false;
    let timer;
    const load = async () => {
      await loader.current.refresh();
      if (!stopped) timer = window.setTimeout(load, pollMillis);
    };
    load();
    return () => { stopped = true; loader.current.cancel(); window.clearTimeout(timer); };
  }, [session.signedIn]);

  // A new install opens on the setup checklist until every required step is done.
  // Only admins can read /api/v1/setup.
  useEffect(() => {
    if (!session.signedIn || !isAdmin) return;
    let cancelled = false;
    api("/api/v1/setup").then(found => {
      if (cancelled) return;
      setSetup(found);
      if (shouldOpenSetup(found, window.location.hash)) window.location.hash = settingsHref("overview");
    }).catch(() => {});
    return () => { cancelled = true; };
  }, [session.signedIn, isAdmin]);

  async function signOut() {
    if (signingOut) return;
    setSigningOut(true);
    try {
      await api("/api/v1/session", { method: "DELETE" }).catch(() => {});
      signedOut();
    } finally {
      setSigningOut(false);
    }
  }

  if (!session.checked) return <AppBootSkeleton />;
  if (session.settingUpTwoFactor && !resetting) return <TwoFactorGate onDone={checkSession} onSignOut={signOut} signingOut={signingOut} />;
  // A reset link opens on the sign-in card even in a browser signed in as
  // someone: whoever follows it chooses that account's password.
  if (!session.signedIn || resetting) return <SignIn authStatus={authStatus} error={bootError} onRetry={checkSession} onSignedIn={() => { setResetting(false); return checkSession(); }} onResetDone={() => setResetting(false)} />;
  const active = route.view === "job" || route.view === "project" ? "projects" : route.view;
  const user = session.me?.user;
  const handle = user ? (user.github_login ? `@${user.github_login}` : memberName(user)) : session.me?.token_name;

  return <div className="app-shell">
    <aside className="app-sidebar">
      <Brand />
      <nav className="primary-nav" aria-label="Primary">
        {navigation.map(([page, Icon, label]) => <a key={page} href={page === "settings" ? settingsHref(defaultSettingsPage(role)) : `#/${page}`} aria-current={active === page ? "page" : undefined} className={cn("nav-item", active === page && "nav-item-active")}><Icon aria-hidden="true" /><span>{label}</span>{page === "settings" && isAdmin && settingsNeedAttention(setup) && <span className="nav-dot" aria-label="Settings need attention" />}</a>)}
      </nav>
      <div className="sidebar-foot">
        {handle && <a className="sidebar-user" href={settingsHref("account")}>
          {user?.avatar_url && <img className="sidebar-avatar" src={user.avatar_url} alt="" width="20" height="20" />}
          <span className="sidebar-user-name">{handle}</span>
          <span className="sidebar-user-role">{role}</span>
        </a>}
        <button type="button" className="nav-item" onClick={signOut} disabled={signingOut} aria-busy={signingOut || undefined} aria-label={signingOut ? "Signing out" : "Sign out"}>
          {signingOut ? <LoaderCircle className="state-working" aria-hidden="true" /> : <LogOut aria-hidden="true" />}
          <span>{signingOut ? "Signing out" : "Sign out"}</span>
        </button>
      </div>
    </aside>
    <main className="app-main">
      {route.view === "automations" && <AutomationsPage runners={status.runners} role={role} onSignedOut={signedOut} />}
      {route.view === "projects" && <ProjectsPage role={role} onSignedOut={signedOut} />}
      {route.view === "project" && <ProjectPage key={route.projectID} projectID={route.projectID} runners={status.runners} role={role} onSignedOut={signedOut} />}
      {route.view === "job" && <JobPage key={route.jobID} jobID={route.jobID} role={role} onSignedOut={signedOut} />}
      {route.view === "dashboard" && <DashboardPage role={role} onSignedOut={signedOut} />}
      {route.view === "settings" && <SettingsPage page={route.page} item={route.item || null} setup={setup} me={session.me} role={role} onSignedOut={signedOut} onSetupChange={setSetup} />}
      {route.view === "runners" && <RunnersPage runners={status.runners} queue={status.queue} loaded={loaded} error={error} role={role} me={session.me} onChange={() => loader.current.refresh()} onSignedOut={signedOut} />}
    </main>
  </div>;
}

export const appRoot = createRoot(document.getElementById("root"));
appRoot.render(<App />);
