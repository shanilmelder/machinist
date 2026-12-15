import React, { useCallback, useEffect, useRef, useState } from "react";
import { ArrowLeft, Container, FolderGit2, FolderPlus, LoaderCircle, Pencil, Play, Plus, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { api, SignedOutError } from "./api.js";
import { relativeTime } from "./display.jsx";
import { JobsPage } from "./jobs-page.jsx";
import { NewJobDialog } from "./new-job-dialog.jsx";
import { activeJobsLabel, freeRepositories, maxProjectImageLength, maxProjectNameLength, projectBody, projectHref, projectProblem, projectsHref, suggestedName } from "./projects.js";
import { useProjects } from "./projects-data.js";
import { repoURL } from "./repos.js";
import { settingsHref } from "./routes.js";

// ProjectDialog makes a project, or renames one and changes its description.
// A project's repository is chosen once: jobs find their project by it.
export function ProjectDialog({ project = null, isAdmin = false, onClose, onSaved, onSignedOut }) {
  const editing = Boolean(project);
  const [repositories, setRepositories] = useState(editing ? [] : null);
  const [loadError, setLoadError] = useState("");
  const [name, setName] = useState(project?.name || "");
  const [named, setNamed] = useState(editing);
  const [repo, setRepo] = useState(project?.repo || "");
  const [description, setDescription] = useState(project?.description || "");
  const [image, setImage] = useState(project?.image || "");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [touched, setTouched] = useState(false);
  const mounted = useRef(true);
  const nameRef = useRef(null);
  useEffect(() => () => { mounted.current = false; }, []);
  useEffect(() => { nameRef.current?.focus(); }, []);

  const loadRepositories = useCallback(async () => {
    try {
      const [connected, existing] = await Promise.all([api("/api/v1/repositories"), api("/api/v1/projects")]);
      if (!mounted.current) return;
      const free = freeRepositories(connected?.repositories, existing?.projects);
      setRepositories(free);
      setLoadError("");
      setRepo(current => current || free[0] || "");
      setName(current => current || suggestedName(free[0] || ""));
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setLoadError(failure.message);
    }
  }, [onSignedOut]);
  useEffect(() => { if (!editing) loadRepositories(); }, [editing, loadRepositories]);

  function changeRepo(next) {
    setRepo(next);
    if (!named) setName(suggestedName(next));
  }

  const problem = projectProblem({ name, repo, description, image }, { requireRepo: !editing });
  const ready = !problem && !pending;

  async function submit(event) {
    event.preventDefault();
    setTouched(true);
    if (!ready) return;
    setPending(true);
    setError("");
    try {
      const saved = await api(editing ? `/api/v1/projects/${encodeURIComponent(project.id)}` : "/api/v1/projects", {
        method: editing ? "PATCH" : "POST",
        body: projectBody({ name, repo: editing ? "" : repo, description, image }),
      });
      if (!mounted.current) return;
      onSaved?.(saved);
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setError(failure.message);
      setPending(false);
    }
  }

  const noRepositories = !editing && repositories && repositories.length === 0;
  return <Dialog
    id="project-dialog-title"
    title={editing ? `Edit ${project.name}` : "New project"}
    meta={editing ? "Its repository stays the same." : "A project works on one repository. Its jobs start from the project's page."}
    busy={pending}
    onClose={onClose}
  >
    <form className="modal-body" onSubmit={submit}>
      {loadError && <ErrorBanner message={loadError} onRetry={loadRepositories} />}
      {noRepositories && <div className="page-warning" role="status">
        <p>Every connected repository already belongs to a project.</p>
        <p>{isAdmin
          ? <>Connect another on the <a href={settingsHref("repositories")}>Repositories</a> page first.</>
          : "Ask an admin to connect another repository first."}</p>
      </div>}
      <div>
        <label className="field-label" htmlFor="project-name">Name</label>
        <input
          ref={nameRef}
          id="project-name"
          className="field-control"
          value={name}
          maxLength={maxProjectNameLength}
          onChange={event => { setName(event.target.value); setNamed(true); }}
          placeholder="Storefront"
          autoComplete="off"
          disabled={pending}
        />
      </div>
      <div>
        <label className="field-label" htmlFor="project-repo">Repository</label>
        {editing
          ? <p className="field-static" id="project-repo"><FolderGit2 className="size-4" aria-hidden="true" />{project.repo}</p>
          : repositories === null && !loadError
            ? <span className="skeleton skeleton-control" aria-hidden="true" />
            : <Select id="project-repo" value={repo} onChange={changeRepo} disabled={pending || !repositories?.length}>
              {!repositories?.length && <option value="">No free repository</option>}
              {(repositories || []).map(item => <option key={item} value={item}>{item}</option>)}
            </Select>}
        {!editing && <p className="field-hint">A repository belongs to one project, so jobs from automations, trackers and the API find their project by it.</p>}
      </div>
      <div>
        <label className="field-label" htmlFor="project-description">Description <span className="field-optional">(optional)</span></label>
        <textarea
          id="project-description"
          className="field-control project-description-field"
          rows={3}
          value={description}
          onChange={event => setDescription(event.target.value)}
          placeholder="What this project is for."
          disabled={pending}
        />
      </div>
      <div>
        <label className="field-label" htmlFor="project-image">Image <span className="field-optional">(optional)</span></label>
        <input
          id="project-image"
          className="field-control field-mono"
          value={image}
          maxLength={maxProjectImageLength}
          onChange={event => setImage(event.target.value)}
          placeholder="registry.example.com/machinist/runner-go:0.1.40"
          autoComplete="off"
          spellCheck={false}
          aria-describedby="project-image-hint"
          disabled={pending}
        />
        <p className="field-hint" id="project-image-hint">The container its jobs run in, for the languages and tools the repository needs. Build it on the Machinist runner image. Only Docker runners whose <code>allowed_images</code> include it take these jobs. Leave it empty to use the runner&rsquo;s own image.</p>
      </div>
      {touched && problem && <p className="form-error" role="alert">{problem}</p>}
      {error && <p className="form-error" role="alert">{error}</p>}
      <footer className="modal-foot">
        <div className="modal-foot-actions">
          <Button type="button" variant="outline" onClick={onClose} disabled={pending}>Cancel</Button>
          <Button type="submit" disabled={!ready} aria-busy={pending || undefined}>
            {pending && <LoaderCircle className="size-4 state-working" aria-hidden="true" />}
            {pending ? "Saving" : (editing ? "Save changes" : "Create project")}
          </Button>
        </div>
      </footer>
    </form>
  </Dialog>;
}

function DeleteProjectDialog({ project, onClose, onDeleted, onSignedOut }) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const mounted = useRef(true);
  useEffect(() => () => { mounted.current = false; }, []);

  async function confirm() {
    setPending(true);
    setError("");
    try {
      await api(`/api/v1/projects/${encodeURIComponent(project.id)}`, { method: "DELETE" });
      if (mounted.current) onDeleted?.();
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setError(failure.message);
      setPending(false);
    }
  }

  return <Dialog id="project-delete-title" title={`Delete ${project.name}?`} busy={pending} onClose={onClose}>
    <div className="modal-body">
      <p className="page-note">Its past jobs stay in Jobs. Until {project.repo} has a project again, no new jobs can start on it, from here, automations, trackers or the API.</p>
      {error && <p className="form-error" role="alert">{error}</p>}
      <footer className="modal-foot">
        <div className="modal-foot-actions">
          <Button type="button" variant="outline" onClick={onClose} disabled={pending}>Cancel</Button>
          <Button type="button" variant="destructive" onClick={confirm} disabled={pending} aria-busy={pending || undefined}>
            {pending ? <LoaderCircle className="size-4 state-working" aria-hidden="true" /> : <Trash2 className="size-4" aria-hidden="true" />}
            {pending ? "Deleting" : "Delete project"}
          </Button>
        </div>
      </footer>
    </div>
  </Dialog>;
}

function ProjectCard({ project }) {
  return <li>
    <a className="project-card" href={projectHref(project.id)}>
      <span className="project-card-name">{project.name}</span>
      <span className="project-card-repo"><FolderGit2 className="size-3.5" aria-hidden="true" />{project.repo}</span>
      {project.description && <span className="project-card-description">{project.description}</span>}
      <span className="project-card-foot" data-active={project.active_jobs > 0 || undefined}>{activeJobsLabel(project.active_jobs)}</span>
    </a>
  </li>;
}

function ProjectsSkeleton({ count = 3 }) {
  return <div className="project-grid" role="status" aria-busy="true">
    <span className="sr-only">Loading projects</span>
    {Array.from({ length: count }, (_, index) => <div key={index} className="project-card project-card-skeleton" aria-hidden="true">
      <span className="skeleton skeleton-title" style={{ width: `${56 + (index % 2) * 18}%` }} />
      <span className="skeleton skeleton-meta" style={{ width: "48%" }} />
      <span className="skeleton skeleton-meta" style={{ width: "32%" }} />
    </div>)}
  </div>;
}

function ProjectsEmpty({ canRun, onCreate }) {
  return <section className="panel empty-panel projects-empty" aria-labelledby="projects-empty-title">
    <div className="empty-panel-head">
      <FolderGit2 className="size-5" aria-hidden="true" />
      <h2 id="projects-empty-title" className="chart-title">No projects yet</h2>
    </div>
    <p className="page-note">
      {canRun
        ? "A project works on one connected repository. Every job belongs to a project, so make one to start jobs."
        : "Every job belongs to a project. Projects appear here once a member or admin makes one."}
    </p>
    {canRun && <div className="empty-panel-actions">
      <Button type="button" onClick={onCreate}><FolderPlus className="size-4" aria-hidden="true" />New project</Button>
    </div>}
  </section>;
}

// ProjectList shows projects as cards with a New project button. The
// dashboard and the Projects page both use it.
function ProjectList({ role, onSignedOut, heading }) {
  const canRun = role !== "viewer";
  const { projects, error, retrying, retry } = useProjects(onSignedOut);
  const [creating, setCreating] = useState(false);
  const Heading = heading === "page" ? "h1" : "h2";

  return <>
    <header className={heading === "page" ? "page-head" : "section-head"}>
      <Heading id={heading === "page" ? undefined : "projects-title"} className={heading === "page" ? undefined : "section-title"}>Projects</Heading>
      {canRun && projects?.length > 0 && <Button type="button" variant={heading === "page" ? "default" : "outline"} size={heading === "page" ? "default" : "sm"} onClick={() => setCreating(true)}>
        <Plus className="size-4" aria-hidden="true" />New project
      </Button>}
    </header>
    {error && <ErrorBanner message={error} onRetry={retry} retrying={retrying} />}
    {!projects && !error && <ProjectsSkeleton />}
    {projects && projects.length === 0 && <ProjectsEmpty canRun={canRun} onCreate={() => setCreating(true)} />}
    {projects && projects.length > 0 && <ul className="project-grid" aria-label="Projects">{projects.map(project => <ProjectCard key={project.id} project={project} />)}</ul>}
    {creating && <ProjectDialog
      isAdmin={role === "admin"}
      onClose={() => setCreating(false)}
      onSaved={saved => { window.location.hash = projectHref(saved.id); }}
      onSignedOut={onSignedOut}
    />}
  </>;
}

// ProjectsSection is the dashboard's list of projects.
export function ProjectsSection({ role = "admin", onSignedOut }) {
  return <section className="projects-section" aria-labelledby="projects-title">
    <ProjectList role={role} onSignedOut={onSignedOut} heading="section" />
  </section>;
}

// ProjectsPage lists every project. Jobs start from a project's own page.
export function ProjectsPage({ role = "admin", onSignedOut }) {
  return <div className="page projects-page">
    <ProjectList role={role} onSignedOut={onSignedOut} heading="page" />
  </div>;
}

function ProjectHeadSkeleton() {
  return <div className="page-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Loading project</span>
    <span className="skeleton skeleton-page-title" aria-hidden="true" />
    <span className="skeleton skeleton-meta" style={{ width: "220px" }} aria-hidden="true" />
  </div>;
}

// ProjectPage is one project: what it is, its jobs, and New job, which opens
// a dialog to start one in it.
export function ProjectPage({ projectID, runners = [], role = "admin", onSignedOut }) {
  const canRun = role !== "viewer";
  const isAdmin = role === "admin";
  const [project, setProject] = useState(null);
  const [error, setError] = useState("");
  const [missing, setMissing] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [starting, setStarting] = useState(false);
  const mounted = useRef(true);
  useEffect(() => () => { mounted.current = false; }, []);

  const load = useCallback(async () => {
    try {
      const found = await api(`/api/v1/projects/${encodeURIComponent(projectID)}`);
      if (!mounted.current) return;
      setProject(found);
      setError("");
      setMissing(false);
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof SignedOutError) onSignedOut?.();
      else if (failure.status === 404) setMissing(true);
      else setError(failure.message);
    }
  }, [projectID, onSignedOut]);
  useEffect(() => { load(); }, [load]);

  async function retry() {
    setRetrying(true);
    try { await load(); } finally { if (mounted.current) setRetrying(false); }
  }

  return <div className="page project-page">
    <a className="back-link" href={projectsHref}><ArrowLeft className="size-3.5" aria-hidden="true" />Projects</a>
    {error && <ErrorBanner message={error} onRetry={retry} retrying={retrying} />}
    {missing && <section className="panel empty-panel" aria-labelledby="project-missing-title">
      <div className="empty-panel-head">
        <FolderGit2 className="size-5" aria-hidden="true" />
        <h1 id="project-missing-title" className="chart-title">This project does not exist</h1>
      </div>
      <p className="page-note">It may have been deleted. Its jobs still open from their own links.</p>
    </section>}
    {!project && !error && !missing && <ProjectHeadSkeleton />}
    {project && <>
      <header className="page-head project-head">
        <div className="page-head-main">
          <h1>{project.name}</h1>
          <p className="page-sub project-meta">
            <span className="project-meta-repo"><FolderGit2 className="size-3.5" aria-hidden="true" /><a href={repoURL(project.repo)} target="_blank" rel="noreferrer">{project.repo}</a></span>
            {project.created_by && project.created_by !== "upgrade" && <span>Made by {project.created_by} {relativeTime(project.created_at)}</span>}
            {project.created_by === "upgrade" && <span>Made for jobs from before projects</span>}
            {project.image && <span className="project-meta-image" title="The image this project's jobs run in"><Container className="size-3.5" aria-hidden="true" /><code>{project.image}</code></span>}
          </p>
        </div>
        {(canRun || isAdmin) && <div className="page-actions">
          {canRun && <Button type="button" variant="outline" size="sm" onClick={() => setEditing(true)}><Pencil className="size-3.5" aria-hidden="true" />Edit</Button>}
          {isAdmin && <Button type="button" variant="ghost" size="sm" onClick={() => setDeleting(true)} aria-label={`Delete ${project.name}`}><Trash2 className="size-3.5" aria-hidden="true" />Delete</Button>}
          {canRun && <Button type="button" id="new-job-open" onClick={() => setStarting(true)} title="Start a job in this project (n)"><Play className="size-4" aria-hidden="true" />New job</Button>}
        </div>}
      </header>
      {project.description && <p className="page-note project-description">{project.description}</p>}
      <JobsPage project={project.id} runners={runners} role={role} onSignedOut={onSignedOut} />
    </>}
    {starting && project && <NewJobDialog project={project} onClose={() => setStarting(false)} onSignedOut={onSignedOut} />}
    {editing && project && <ProjectDialog
      project={project}
      isAdmin={isAdmin}
      onClose={() => setEditing(false)}
      onSaved={saved => { setProject(saved); setEditing(false); }}
      onSignedOut={onSignedOut}
    />}
    {deleting && project && <DeleteProjectDialog
      project={project}
      onClose={() => setDeleting(false)}
      onDeleted={() => { window.location.hash = projectsHref; }}
      onSignedOut={onSignedOut}
    />}
  </div>;
}
