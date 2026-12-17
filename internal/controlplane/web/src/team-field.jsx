import React, { useEffect, useState } from "react";
import { Select } from "@/components/ui/select";
import { api, SignedOutError } from "./api.js";
import { jobTeamChoice } from "./teams.js";

// loadTeamChoice asks which teams the person may start a job for. With teams
// off, or a control plane from before them, the form asks for no team.
export async function loadTeamChoice() {
  try {
    return jobTeamChoice(await api("/api/v1/me/teams"));
  } catch (failure) {
    if (failure instanceof SignedOutError) throw failure;
    return jobTeamChoice(null);
  }
}

// useTeamChoice loads the team choice for a form, and the team picked, which
// starts as the person's only team.
export function useTeamChoice(onSignedOut) {
  const [choice, setChoice] = useState(() => jobTeamChoice(null));
  const [team, setTeam] = useState("");
  useEffect(() => {
    let cancelled = false;
    loadTeamChoice()
      .then(next => {
        if (cancelled) return;
        setChoice(next);
        setTeam(next.initial);
      })
      .catch(failure => { if (!cancelled && failure instanceof SignedOutError) onSignedOut?.(); });
    return () => { cancelled = true; };
  }, [onSignedOut]);
  return [choice, team, setTeam];
}

// TeamWarning says why someone in no team cannot start the job.
export function TeamWarning({ choice }) {
  if (!choice.none) return null;
  return <p className="page-warning" role="status">
    You are in no team, so you cannot start jobs. Ask an admin to add you to one.
  </p>;
}

// TeamField picks the team a job is for, when there is a choice to make.
export function TeamField({ id, choice, value, onChange, disabled }) {
  if (!choice.ask) return null;
  return <div>
    <label className="field-label" htmlFor={id}>Team</label>
    <Select id={id} value={value} onChange={onChange} disabled={disabled}>
      {choice.optional && <option value="">No team (only admins see the job)</option>}
      {choice.teams.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
    </Select>
    <p className="field-hint">The job is this team's: its members see it, and the issues it files get the team's label.</p>
  </div>;
}
