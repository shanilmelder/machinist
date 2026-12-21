# Teams

Teams let several groups share one Machinist without working on each other's issues. Each
team has a label, such as `team:video`. An issue starts a job only when it carries one team's
label and someone in that team hands it to Machinist. Members see only their teams' jobs.

Teams are optional and off by default. While they are off, Machinist works as it always has:
anyone allowed can hand any issue to Machinist, and everyone sees every job.

They work the same way on [GitHub Issues](github-issues.md) and on
[Azure Boards](azure-devops.md#azure-boards). On Azure Boards, a team's label is a work item
tag.

## Set them up

Only admins manage teams, on **Settings → Teams**:

1. **Make each team.** Give it a name, such as *Video*, and a label. The label starts as
   `team:` and the name, such as `team:video`. Change it to any label your issues already use.
   Names and labels must be unique, ignoring case. A label is at most 50 characters, with no
   `,` or `;`, so that it can be an Azure Boards tag.
2. **Add the people.** Pick each team's members from the people who can sign in
   (**Settings → Members**). One person can be in several teams.
3. **Make sure Machinist knows them on your tracker.** A person counts as a team member on
   GitHub through their GitHub sign-in. On Azure Boards, they must have linked their Azure
   DevOps account on **My Account** (see [Linked accounts](sign-in.md#linked-accounts)).
4. **Turn teams on.** Teams cannot be turned on before there is a team.

Teams can be renamed or relabelled at any time. A team with jobs going cannot be deleted.

### Jobs per hour

Each tracker (GitHub Issues, Azure Boards, Linear) starts at most its `max_jobs_per_hour` jobs
in any hour **for each team**, counted apart from every other team. A busy hour for one team
never holds up another's work: once Video has started its 10, Platform's issues still start.
Jobs of no team share one more budget of the same size.

To give a team a different limit, choose **Edit** on its card and set **Jobs per hour**. Leave
it empty to use each tracker's own `max_jobs_per_hour`. Every job start counts: a newly handed
over issue, an issue a plan filed, a reply that runs a job again, and a job whose
[blockers](factory.md#conditions-outputs-and-early-stops) are done. A job past the limit waits for a later poll. The counts
start again when the control plane restarts or its config reloads.
When a team is deleted, its ended jobs stay, and only admins see them.

The same is in the API, for admins:

| Request | Does |
| --- | --- |
| `GET /api/v1/teams` | Whether teams are on, and every team with its members and how many jobs it has going |
| `PUT /api/v1/settings/teams` | `{"enabled": true}` turns teams on, `false` turns them off |
| `POST /api/v1/teams` | `{"name": "Video", "label": "team:video"}` makes a team |
| `PATCH /api/v1/teams/{id}` | `{"name": …, "label": …, "jobs_per_hour": …}` renames or relabels it, or sets its [jobs per hour](#jobs-per-hour) (`0` for the tracker's own) |
| `DELETE /api/v1/teams/{id}` | Deletes it; `409` while it has jobs going |
| `POST /api/v1/teams/{id}/members` | `{"user_id": "usr_…"}` adds a member |
| `DELETE /api/v1/teams/{id}/members/{user}` | Takes a member out |

Anyone signed in can call `GET /api/v1/me/teams`. It says whether teams are on and lists the
teams they can start jobs for: their own, or every team for an admin.

## Which issues start

With teams on, an issue handed to Machinist (labelled on GitHub, tagged on Azure Boards) starts a
job only when all of these hold, on top of the usual checks such as `allowed_users`:

- **It carries exactly one team's label.** No team's label, or two, starts nothing.
- **The person who handed it over is in that team, or an admin.** On GitHub, that is whoever
  added the trigger label. On Azure Boards, it is whoever added the trigger tag.
- **Each team label on it was put on and taken off by a member of that team, or an admin.**
  Machinist reads the issue's history, so nobody moves another team's issue into their own team
  by relabelling it. If the history is too long to read in full, the issue does not start.

An issue that fails a check does not start. Machinist logs why. If the person who handed it
over is allowed to, it also comments once on the issue to say why, for example
*carol, who handed it to Machinist, is not in team Video*. Fix the labels and hand it over
again.

The job belongs to the issue's team. So only that team's members can see or work on the job,
whoever else has a free runner. An issue labelled `team:video` never becomes another team's
job, even when nobody in Video is online: it waits for them.

## Plans

A [plan](pipelines.md#plan-then-file-issues) belongs to the team of the job that wrote it, but
its tasks need not all be that team's. A task for another team says so on the line under its
`Blocked by:` line:

```markdown
## 4. Add the interview room
Blocked by: 2
Team: team:video
...
```

A task with no `Team:` line is the plan's team's. A task that needs another plan's work first
names those issues or work items on a `Waits on: #16674, #16679` line there too, and starts only
once they are done. A `Tags: mod-shared, pipeline:fast` line, there
too, gives that task's issue more labels, next to the template's. It may not name a team's label,
or more than one `pipeline:` label, and the label that hands work to Machinist is left off. The runner gets every team's label in
`$MACHINIST_TEAM_LABELS`, and the planner's brief asks it to give each task the team whose people
will do it. `plan-summary` fails, before anyone is asked to approve, when a task names a label no
team has.

**Approving.** The plan's gate says which tasks are each team's, and it opens once a person of
each of those teams has approved, or one admin has. A person in several of the teams approves for
all of them at once. Until every team has approved, the job keeps waiting, and its gate panel
shows who has approved for which team. Someone in none of the teams gets `403`. A token approves
as the person it belongs to, for that person's teams; a token with the `all` scope approves as an
admin. A token that belongs to no one, such as one made with the CLI, approves only gates that
name no team. To let CI approve plans, create its token as a CI user and add that user to each
team whose plans it may approve. A denial by
anyone who can see the job, or by an admin, cancels it, as before. In a plan filed in batches,
each batch's gate needs the teams of that batch's tasks.

**Who sees the plan.** Every team a plan's tasks are for sees the plan's job, from the moment its
gate first names that team, so its people can read the plan and approve it.

**Filing and starting.** `file-issues` puts each task's team label on its issue or work item, next
to the template's labels, and tells Machinist which team each one is for. Machinist then starts
each one for that team, with no one handing it over. Its job belongs to the person of that team
who approved the plan, or, when an admin approved for the team, to the person who started the
plan.

A filed issue waits, and does not start, while it carries another team's label than its task's,
or several. An issue `file-issues` reused because one with its title was already open is not
relabelled.

Plans from before teams were turned on, and plans an admin made for no team, belong to no team,
and so do the issues they file, unless a task names its team.

## Who sees what

| | Teams off | Teams on |
| --- | --- | --- |
| Admins | Every job | Every job, including jobs with no team |
| Members and viewers | Every job | Their teams' jobs only |

A job from another team, or with no team, is not found for a member or viewer. That holds for
its page, its runs and output, the API, MCP, the job lists, the dashboard figures, the ledger and
usage. On the Runners page such a job shows only as a busy slot, and an automation says only that
its last job is outside your teams. Viewers are scoped the same way as members. A member in no team sees no jobs.

Jobs that existed before teams were turned on have no team, so only admins see them.
Cron-scheduled automations and Linear issues start jobs with no team as well.

## Jobs started by hand

A job started from the web app, the [Run API](run-api.md), `POST /api/v1/tickets`, an automation's
**Run**, or MCP `run_job` belongs to a team:

- A member in one team: that team.
- A member in several teams: the one they pick. The web app asks. The API takes `"team"`,
  a team's ID, name or label. Without one, the request fails with `400`.
- A member in no team cannot start jobs.
- An admin may pick any team, or none.

Starting a job with a key, or for an issue, that already has a job returns that job. When it is
one you may not see, the request fails with `409` instead.

A step can read its job's team label from `MACHINIST_TEAM_LABEL`, which is not set when the job
has no team or teams are off.
