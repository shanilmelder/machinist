import React, { useState } from "react";
import { Check, Gauge, LoaderCircle, Pencil, Plus, Tag, Trash2, UsersRound, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { memberHandle, memberName } from "./accounts.js";
import { api, SignedOutError } from "./api.js";
import { useResource } from "./settings-pages.jsx";
import { SettingsHead } from "./setup-page.jsx";
import { jobsPerHourText, maxTeamJobsPerHour, parseJobsPerHour, suggestTeamLabel, teamsStatus } from "./teams.js";

function TeamsSkeleton() {
  return <div className="settings-skeleton" role="status" aria-busy="true">
    <span className="sr-only">Loading teams</span>
    {[0, 1].map(index => <div key={index} className="panel" aria-hidden="true">
      <span className="skeleton skeleton-title" style={{ width: index ? "96px" : "132px" }} />
      <div className="skeleton-stack" style={{ marginTop: 10 }}>
        <span className="skeleton skeleton-meta" style={{ width: "220px" }} />
        <span className="skeleton skeleton-meta" style={{ width: "180px" }} />
      </div>
    </div>)}
  </div>;
}

// TeamsPage lets an admin turn teams on, make and change teams, and put
// people in them. A team's label marks its issues in GitHub and Azure Boards.
export function TeamsPage({ onSignedOut }) {
  const { data, error: loadError, refreshing, retrying, retry, reload } = useResource(
    ["/api/v1/teams", "/api/v1/team/members"],
    onSignedOut,
    { formatError: msg => msg },
  );
  const enabled = Boolean(data?.[0]?.enabled);
  const teams = data ? (data[0]?.teams || []) : null;
  // With Auth0 naming people's teams, membership is not changed here.
  const membersManaged = Boolean(data?.[0]?.members_managed);
  const people = data ? (data[1]?.members || []).filter(person => !person.disabled_at) : [];
  const [busy, setBusy] = useState("");
  const [actionError, setActionError] = useState("");

  // act runs one change, then reloads. key marks what is busy meanwhile.
  async function act(key, path, options) {
    if (busy) return false;
    setBusy(key);
    setActionError("");
    try {
      await api(path, options);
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

  const status = teamsStatus(enabled, teams || []);

  return <>
    <SettingsHead
      title="Teams"
      sub="Give each team its own work. A team plans, picks up and sees only the issues and jobs that carry its label."
      refreshing={Boolean(data && refreshing)}
    />

    {loadError && <ErrorBanner message={loadError} onRetry={retry} retrying={retrying} />}
    {actionError && <ErrorBanner message={actionError} />}
    {!data && !loadError && <TeamsSkeleton />}
    {membersManaged && <p className="page-note">Who is in each team comes from Auth0, again every time someone signs in. Make a team here, then name it, or its label, in Auth0.</p>}

    {teams && <>
      <section className="panel teams-switch" aria-labelledby="teams-switch-heading">
        <div className="teams-switch-text">
          <h2 id="teams-switch-heading" className="label">Teams are {enabled ? "on" : "off"}</h2>
          <p className="page-note">{status.note}</p>
        </div>
        <Button
          variant={enabled ? "outline" : "default"}
          disabled={Boolean(busy) || !status.canToggle}
          title={status.canToggle ? undefined : status.blocked}
          aria-busy={busy === "switch" || undefined}
          onClick={() => act("switch", "/api/v1/settings/teams", { method: "PUT", body: { enabled: !enabled } })}
        >
          {busy === "switch" && <LoaderCircle className="size-4 state-working" aria-hidden="true" />}
          {enabled ? "Turn teams off" : "Turn teams on"}
        </Button>
      </section>

      <NewTeamForm busy={busy} onCreate={(name, label) => act("create", "/api/v1/teams", { method: "POST", body: { name, label } })} />

      {teams.length === 0 && <p className="empty">No teams yet. Make one above, add its people, then turn teams on.</p>}
      {teams.map(team => <TeamCard
        key={team.id}
        team={team}
        people={people}
        busy={busy}
        membersManaged={membersManaged}
        onUpdate={change => act(`update:${team.id}`, `/api/v1/teams/${encodeURIComponent(team.id)}`, { method: "PATCH", body: change })}
        onDelete={() => act(`delete:${team.id}`, `/api/v1/teams/${encodeURIComponent(team.id)}`, { method: "DELETE" })}
        onAdd={userID => act(`add:${team.id}`, `/api/v1/teams/${encodeURIComponent(team.id)}/members`, { method: "POST", body: { user_id: userID } })}
        onRemove={userID => act(`remove:${team.id}:${userID}`, `/api/v1/teams/${encodeURIComponent(team.id)}/members/${encodeURIComponent(userID)}`, { method: "DELETE" })}
      />)}
    </>}
  </>;
}

function NewTeamForm({ busy, onCreate }) {
  const [name, setName] = useState("");
  const [label, setLabel] = useState("");
  const [labelTouched, setLabelTouched] = useState(false);
  const shownLabel = labelTouched ? label : suggestTeamLabel(name);
  const creating = busy === "create";

  async function submit(event) {
    event.preventDefault();
    if (!name.trim() || !shownLabel.trim() || busy) return;
    if (await onCreate(name.trim(), shownLabel.trim())) {
      setName("");
      setLabel("");
      setLabelTouched(false);
    }
  }

  return <section className="panel" aria-labelledby="teams-new-heading">
    <h2 id="teams-new-heading" className="label"><Plus className="size-3.5" aria-hidden="true" /> New team</h2>
    <form className="teams-form" onSubmit={submit}>
      <div>
        <label className="field-label" htmlFor="team-name">Name</label>
        <input id="team-name" className="field-control" placeholder="Video" value={name} disabled={creating} onChange={event => setName(event.target.value)} />
      </div>
      <div>
        <label className="field-label" htmlFor="team-label">Label</label>
        <input id="team-label" className="field-control" placeholder="team:video" value={shownLabel} disabled={creating}
          onChange={event => { setLabelTouched(true); setLabel(event.target.value); }} />
      </div>
      <Button type="submit" disabled={Boolean(busy) || !name.trim() || !shownLabel.trim()} aria-busy={creating || undefined}>
        {creating && <LoaderCircle className="size-4 state-working" aria-hidden="true" />}
        {creating ? "Creating" : "Create team"}
      </Button>
    </form>
    <p className="field-hint">The label marks the team's issues: a GitHub label, or a tag in Azure Boards.</p>
  </section>;
}

function TeamCard({ team, people, busy, membersManaged, onUpdate, onDelete, onAdd, onRemove }) {
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(team.name);
  const [label, setLabel] = useState(team.label);
  const [perHour, setPerHour] = useState(team.jobs_per_hour > 0 ? String(team.jobs_per_hour) : "");
  const [adding, setAdding] = useState("");
  const [confirmDelete, setConfirmDelete] = useState(false);
  const byID = new Map(people.map(person => [person.id, person]));
  const members = team.members.map(id => byID.get(id) || { id, name: "", github_login: "", email: id });
  const others = people.filter(person => !team.members.includes(person.id));
  const headingID = `team-${team.id}-heading`;
  const updating = busy === `update:${team.id}`;
  const deleting = busy === `delete:${team.id}`;
  const busyTeam = busy.includes(team.id);

  const parsedPerHour = parseJobsPerHour(perHour);

  function cancel() {
    setEditing(false);
    setName(team.name);
    setLabel(team.label);
    setPerHour(team.jobs_per_hour > 0 ? String(team.jobs_per_hour) : "");
  }

  async function save(event) {
    event.preventDefault();
    if (parsedPerHour.error) return;
    const change = {};
    if (name.trim() !== team.name) change.name = name.trim();
    if (label.trim() !== team.label) change.label = label.trim();
    if (parsedPerHour.value !== (team.jobs_per_hour || 0)) change.jobs_per_hour = parsedPerHour.value;
    if (Object.keys(change).length === 0 || await onUpdate(change)) setEditing(false);
  }

  async function add(event) {
    event.preventDefault();
    if (adding && await onAdd(adding)) setAdding("");
  }

  return <section className="panel team-card" aria-labelledby={headingID} data-team={team.id}>
    {editing
      ? <form className="teams-form teams-form-edit" onSubmit={save}>
        <div>
          <label className="field-label" htmlFor={`${team.id}-name`}>Name</label>
          <input id={`${team.id}-name`} className="field-control" value={name} disabled={updating} onChange={event => setName(event.target.value)} />
        </div>
        <div>
          <label className="field-label" htmlFor={`${team.id}-label`}>Label</label>
          <input id={`${team.id}-label`} className="field-control" value={label} disabled={updating} onChange={event => setLabel(event.target.value)} />
        </div>
        <div>
          <label className="field-label" htmlFor={`${team.id}-per-hour`}>Jobs per hour</label>
          <input id={`${team.id}-per-hour`} className="field-control" type="number" inputMode="numeric" min="1" max={maxTeamJobsPerHour} step="1"
            placeholder="Tracker's" value={perHour} disabled={updating}
            aria-invalid={parsedPerHour.error ? true : undefined} aria-describedby={`${team.id}-per-hour-hint`}
            onChange={event => setPerHour(event.target.value)} />
        </div>
        <div className="team-actions">
          <Button type="submit" size="sm" disabled={Boolean(busy) || !name.trim() || !label.trim() || Boolean(parsedPerHour.error)} aria-busy={updating || undefined}>
            {updating ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Check className="size-3.5" aria-hidden="true" />}
            Save
          </Button>
          <Button type="button" size="sm" variant="ghost" disabled={updating} onClick={cancel}>Cancel</Button>
        </div>
        <p id={`${team.id}-per-hour-hint`} className={parsedPerHour.error ? "field-hint teams-form-hint text-danger" : "field-hint teams-form-hint"}>
          {parsedPerHour.error || "The most jobs each tracker starts for this team in an hour, apart from other teams. Empty uses the tracker's max_jobs_per_hour."}
        </p>
      </form>
      : <div className="team-card-head">
        <div>
          <h2 id={headingID} className="team-card-name">{team.name}</h2>
          <div className="team-card-meta">
            <span className="pill"><Tag className="size-3" aria-hidden="true" /><code>{team.label}</code></span>
            <span className="pill" title="The most jobs each tracker starts for this team in an hour"><Gauge className="size-3" aria-hidden="true" />{jobsPerHourText(team.jobs_per_hour)}</span>
            <span className="ticket-meta">{team.active_jobs ? `${team.active_jobs} job${team.active_jobs === 1 ? "" : "s"} going` : "No jobs going"}</span>
          </div>
        </div>
        <div className="team-actions">
          <Button size="sm" variant="ghost" disabled={Boolean(busy)} onClick={() => setEditing(true)} aria-label={`Edit ${team.name}`}>
            <Pencil className="size-3.5" aria-hidden="true" /> Edit
          </Button>
          {confirmDelete
            ? <>
              <Button size="sm" variant="outline" className="text-danger" disabled={Boolean(busy)} aria-busy={deleting || undefined} onClick={onDelete}>
                {deleting && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
                {deleting ? "Deleting" : `Delete ${team.name}`}
              </Button>
              <Button size="sm" variant="ghost" disabled={deleting} onClick={() => setConfirmDelete(false)}>Keep</Button>
            </>
            : <Button size="sm" variant="ghost" className="text-danger" disabled={Boolean(busy) || team.active_jobs > 0}
              title={team.active_jobs > 0 ? "A team with jobs going cannot be deleted" : undefined}
              onClick={() => setConfirmDelete(true)}>
              <Trash2 className="size-3.5" aria-hidden="true" /> Delete
            </Button>}
        </div>
      </div>}
    {confirmDelete && !editing && <p className="field-hint">Its ended jobs stay, and only admins see them from then on.</p>}

    <h3 className="label team-card-members-label"><UsersRound className="size-3.5" aria-hidden="true" /> Members</h3>
    {members.length === 0 && <p className="page-note">{membersManaged
      ? <>Nobody yet. People join when Auth0 names this team, by its name or <code>{team.label}</code>, at their sign-in.</>
      : "Nobody yet. Only admins can start or see this team's work until you add people."}</p>}
    {members.length > 0 && <ul className="team-card-members">
      {members.map(person => {
        const removing = busy === `remove:${team.id}:${person.id}`;
        return <li key={person.id} className="team-member-cell">
          {person.avatar_url && <img className="team-avatar" src={person.avatar_url} alt="" width="24" height="24" />}
          <div className="team-card-person">
            <strong>{memberName(person)}</strong>
            <span className="ticket-meta">{memberHandle(person)}{person.role === "admin" ? " · Admin" : person.role === "viewer" ? " · Viewer" : ""}</span>
          </div>
          {!membersManaged && <Button size="sm" variant="ghost" disabled={Boolean(busy)} aria-busy={removing || undefined} aria-label={`Remove ${memberName(person)} from ${team.name}`} onClick={() => onRemove(person.id)}>
            {removing ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <X className="size-3.5" aria-hidden="true" />}
          </Button>}
        </li>;
      })}
    </ul>}
    {!membersManaged && others.length > 0 && <form className="team-card-add" onSubmit={add}>
      <label className="sr-only" htmlFor={`${team.id}-add`}>Add a member to {team.name}</label>
      <Select id={`${team.id}-add`} value={adding} onChange={setAdding} disabled={busyTeam}>
        <option value="">Add a member…</option>
        {others.map(person => <option key={person.id} value={person.id}>{memberName(person)} ({memberHandle(person)})</option>)}
      </Select>
      <Button type="submit" size="sm" variant="outline" disabled={Boolean(busy) || !adding} aria-busy={busy === `add:${team.id}` || undefined}>
        {busy === `add:${team.id}` && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
        Add
      </Button>
    </form>}
  </section>;
}
