import { pipelineItem, pipelineItemHref } from "./pipeline-editor.js";
import { defaultSettingsPage, settingsPages, visibleSettingsPages } from "./settings.js";

const pages = new Set(["dashboard", "projects", "automations", "runners"]);
const settingsPageNames = new Set(settingsPages.map(([page]) => page));

// #/dashboard shows the numbers and is where the app opens, #/projects lists projects, #/projects/<id> opens one
// and lists and starts its jobs, #/jobs/<id> opens a job, #/automations lists automations, #/runners lists
// runners and #/settings/<page> shows one page of settings. An admin edits a
// pipeline at #/settings/pipelines/edit/<name>.
export function routeFromHash(hash, role = "admin") {
  // A query, as in #/settings/account?linked=github, tells the page what just
  // happened; it does not change where the route goes.
  const value = hash.replace(/^#\//, "").split("?")[0];
  if (value.startsWith("projects/") && value.slice(9)) {
    try {
      return { view: "project", jobID: "", projectID: decodeURIComponent(value.slice(9)) };
    } catch {
      return { view: "projects", jobID: "" };
    }
  }
  if (value.startsWith("jobs/") && value.slice(5)) {
    try {
      return { view: "job", jobID: decodeURIComponent(value.slice(5)) };
    } catch {
      return { view: "projects", jobID: "" };
    }
  }
  if (value === "settings" || value.startsWith("settings/")) {
    const rawPage = value.slice("settings/".length);
    const slash = rawPage.indexOf("/");
    const first = slash < 0 ? rawPage : rawPage.slice(0, slash);
    const page = first === "presets" ? "pipelines" : first;
    const allowed = new Set(visibleSettingsPages(role).map(([name]) => name));
    const fallback = defaultSettingsPage(role);
    const resolved = settingsPageNames.has(page) && allowed.has(page) ? page : fallback;
    const route = { view: "settings", jobID: "", page: resolved };
    if (resolved === "pipelines" && page === "pipelines" && slash >= 0 && role === "admin") {
      const item = pipelineItem(rawPage.slice(slash + 1));
      if (item) route.item = item;
    }
    return route;
  }
  return { view: pages.has(value) ? value : "dashboard", jobID: "" };
}

// redirectFor is the hash a route moved to, or "" when it has not moved. The
// old setup page is now the Settings overview, #/settings/presets moved to
// #/settings/pipelines, the connected repositories moved from
// #/settings/projects to #/settings/repositories, and jobs live in a project
// now, so #/new and the old #/jobs list open the projects.
export function redirectFor(hash, role = "admin") {
  const value = hash.replace(/^#\/?/, "");
  if (value === "setup" || value.startsWith("setup/")) return settingsHref(defaultSettingsPage(role));
  if (value === "settings/presets") return settingsHref("pipelines");
  if (value === "settings/projects") return role === "admin" ? settingsHref("repositories") : settingsHref(defaultSettingsPage(role));
  if (value === "new" || value === "jobs" || value === "jobs/" || value === "projects/") return "#/projects";
  const route = routeFromHash(hash, role);
  if (route.view === "settings") {
    const canonical = route.item ? pipelineItemHref(route.item) : settingsHref(route.page);
    const [path, query] = hash.split("?");
    if (path !== canonical) return canonical;
    if (query !== undefined && !query) return canonical;
  }
  return "";
}

export { projectHref } from "./projects.js";

export function jobHref(id) {
  return `#/jobs/${encodeURIComponent(id)}`;
}

export function settingsHref(page) {
  return `#/settings/${page}`;
}
