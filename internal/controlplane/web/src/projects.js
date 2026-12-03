// Projects: a name and a description around exactly one repository. Every job
// belongs to one, and a repository belongs to at most one project. Kept apart
// from the pages so it can be tested.

export const projectsHref = "#/projects";
export const maxProjectNameLength = 80;
export const maxProjectDescriptionLength = 2000;

export function projectHref(id) {
  return `${projectsHref}/${encodeURIComponent(id)}`;
}

// freeRepositories are the connected repositories that no project works on
// yet, in their given order. A repository can belong to one project only.
export function freeRepositories(repositories = [], projects = []) {
  const taken = new Set((projects || []).map(project => String(project.repo || "").toLowerCase()));
  return (repositories || []).filter(repo => !taken.has(String(repo).toLowerCase()));
}

// suggestedName is a project name for a repository: the part after the owner.
export function suggestedName(repo = "") {
  const name = String(repo).split("/").pop() || "";
  return name.trim();
}

// projectNames maps each project's ID to its name, for labelling jobs.
export function projectNames(projects = []) {
  return new Map((projects || []).map(project => [project.id, project.name]));
}

// projectLabel is what a job shows for its project: the project's name, or the
// repository for a job whose project was deleted or is still loading.
export function projectLabel(ticket, names = new Map()) {
  return names.get(ticket?.project_id) || ticket?.repo || "";
}

// projectForRepo finds the project that works on repo, matched without regard
// to case, as the server does.
export function projectForRepo(projects = [], repo = "") {
  const wanted = String(repo).toLowerCase();
  return (projects || []).find(project => String(project.repo).toLowerCase() === wanted) || null;
}

// activeJobsLabel says how many of a project's jobs are under way.
export function activeJobsLabel(count = 0) {
  if (!count) return "No active jobs";
  return count === 1 ? "1 active job" : `${count} active jobs`;
}

// projectProblem is why a project form cannot be saved yet, or "".
export function projectProblem({ name = "", repo = "", description = "" }, { requireRepo = true } = {}) {
  const trimmed = name.trim();
  if (!trimmed) return "Give the project a name.";
  if (Array.from(trimmed).length > maxProjectNameLength) return `Keep the name to ${maxProjectNameLength} characters.`;
  if (requireRepo && !repo) return "Choose a repository.";
  if (Array.from(description.trim()).length > maxProjectDescriptionLength) return `Keep the description to ${maxProjectDescriptionLength} characters.`;
  return "";
}

// projectBody is the body of POST or PATCH /api/v1/projects.
export function projectBody({ name = "", repo = "", description = "" }) {
  const body = { name: name.trim(), description: description.trim() };
  if (repo) body.repo = repo;
  return body;
}
