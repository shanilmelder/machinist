// Teams: the words and choices behind the Teams settings page and the team
// a new job is for, kept apart from the pages so they can be tested.

// suggestTeamLabel is the label a new team gets unless the admin types one:
// team: and its name, lower case, with dashes for spaces.
export function suggestTeamLabel(name = "") {
  const slug = name.trim().toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "");
  return slug ? `team:${slug}` : "";
}

// teamsStatus says what turning teams on or off does, and whether it can be
// done yet: turning teams on with no team would hide every job from everyone
// but admins.
export function teamsStatus(enabled, teams = []) {
  if (enabled) {
    return {
      canToggle: true,
      blocked: "",
      note: "Each job belongs to one team. Members and viewers see only their teams' jobs, and admins see every job. An issue starts only with one team's label, put on and handed to Machinist by that team's members.",
    };
  }
  if (teams.length === 0) {
    return {
      canToggle: false,
      blocked: "Make a team first",
      note: "Everyone sees every job, and anyone allowed can hand any issue to Machinist. Make your teams and add their people before you turn teams on.",
    };
  }
  return {
    canToggle: true,
    blocked: "",
    note: "Everyone sees every job, and anyone allowed can hand any issue to Machinist. Turn teams on once each team has its people: jobs with no team are then for admins only.",
  };
}

// jobTeamChoice is how the new-job form asks for a job's team, from GET
// /api/v1/me/teams: not at all with teams off, or when the person has one
// team; a choice among their teams otherwise, which for an admin may be no
// team. none says they cannot start a job, being in no team. initial is the
// team the form starts with.
export function jobTeamChoice(mine) {
  const teams = mine?.teams || [];
  if (!mine?.enabled) return { ask: false, teams: [], initial: "", none: false, optional: false };
  if (mine.admin) return { ask: teams.length > 0, teams, initial: "", none: false, optional: true };
  if (teams.length === 0) return { ask: false, teams: [], initial: "", none: true, optional: false };
  return { ask: teams.length > 1, teams, initial: teams[0].id, none: false, optional: false };
}

// teamName names a job's team for the job page, or empty when it has none
// or the team is not one the viewer knows.
export function teamName(teamID, teams = []) {
  if (!teamID) return "";
  return teams.find(team => team.id === teamID)?.name || "";
}

// maxTeamJobsPerHour matches the control plane's bound on a team's own
// hourly limit.
export const maxTeamJobsPerHour = 1000;

// jobsPerHourText says how many jobs trackers start for a team in an hour:
// its own limit, or each tracker's max_jobs_per_hour when it has none.
export function jobsPerHourText(perHour = 0) {
  if (!(perHour > 0)) return "Tracker's hourly limit";
  return `${perHour} job${perHour === 1 ? "" : "s"} an hour`;
}

// parseJobsPerHour reads the Jobs per hour field: empty is 0, the tracker's
// own limit; anything else must be a whole number from 1 to
// maxTeamJobsPerHour. It returns the number, or an error to show.
export function parseJobsPerHour(text = "") {
  const trimmed = String(text).trim();
  if (trimmed === "") return { value: 0, error: "" };
  if (!/^\d+$/.test(trimmed)) return { value: 0, error: "Jobs per hour is a whole number." };
  const value = Number(trimmed);
  if (value < 1 || value > maxTeamJobsPerHour) {
    return { value: 0, error: `Jobs per hour is from 1 to ${maxTeamJobsPerHour}, or empty for the tracker's own limit.` };
  }
  return { value, error: "" };
}
