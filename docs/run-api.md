# Run API

Any system can start a job with one HTTP call: a tracker, a webhook, a cron job or `curl`.
Every route needs a token from `machinist token create`.

## Start a job

```sh
curl -sS -X POST "$MACHINIST_URL/machinist/run" \
  -H "Authorization: Bearer $MACHINIST_TOKEN" \
  -d '{
    "key": "linear:ENG-142",
    "project": "storefront",
    "pipeline": "deploy",
    "vars": {"environment": "staging"},
    "prompt": "Deploy the latest release to staging."
  }'
```

| Field | Meaning |
| --- | --- |
| `key` | Your ID for the request, at most 200 bytes. The same key returns the same job, so retries are safe |
| `project` | The [project](projects.md) the job belongs to, by ID. Optional when `vars.repo` is given: the job then belongs to that repository's project |
| `pipeline` | Optional (legacy alias: `preset`). A pipeline's name. Without one, the job uses the default pipeline, which as shipped clones the repository, implements the change, opens one pull request, runs `merge-gate`, and merges when `github.auto_merge` is `true` |
| `base_branch` | Optional. Target base branch (for example `develop`, `staging`, or `release/1.2`) to fork the job's branch from and target with the pull request. Omit or leave empty to target the repository's default branch (`origin/HEAD`). Invalid git branch names, leading `-`, `..`, control characters, or whitespace return `400` |
| `kind` | Optional. `feature` (the default) or `bug`. Names the job's branch `feature/<title>-<id>` or `bug-fix/<title>-<id>`. Anything else returns `400` |
| `vars` | String key-value map. `vars.repo` is the job's repository. It is required without `project`, and must be a connected repository (in `github.repositories` or added on Settings → Repositories). With `project`, leave it out or give the project's repository. Pass any [pipeline inputs](factory.md#pipeline-inputs) declared by `pipeline` alongside `repo` (missing required inputs, undeclared names, or values over 1024 bytes return `400`) |
| `runs_on` | Optional. List of runner labels (e.g. `["macos", "arm64"]`) a runner must advertise to claim the job. Overrides the pipeline's `runs_on` when set |
| `prompt` | The work. Its first line is the job's title |

The reply is the job, with `201` when it was created and `200` when the key already had one.

Every job belongs to a project, so a request that finds none returns `400`: `project is required`,
`owner/repo has no project; create one for it first`, `project "x" does not exist`, or
`project "x" works on owner/a, not owner/b`. See [Projects](projects.md).

## Follow and decide a job

| Route | Does |
| --- | --- |
| `GET /machinist/jobs` | Lists the newest jobs. `?repo=owner/name` and `?source=linear` (or `?source=github`) filter them |
| `GET /machinist/jobs/{id}` | Returns one job, including any direct triggered `children` |
| `POST /machinist/jobs/{id}/approve` | Approves a job paused at a gate (`state: "waiting"`) so it resumes from the next step. Optional JSON body `{"reason": "..."}` (trimmed, max 1024 bytes). Requires `run` scope (`403` for `read` tokens or `viewer` users); returns `409` if the job is not `waiting` or the gate can no longer be resumed |
| `POST /machinist/jobs/{id}/deny` | Denies a job paused at a gate (`state: "waiting"`), cancelling it. Optional JSON body `{"reason": "..."}` (trimmed, max 1024 bytes). Requires `run` scope (`403` for `read` tokens or `viewer` users); returns `409` if the job is not `waiting` |
| `POST /machinist/jobs/{id}/pause` | Pauses a `queued` or `running` job. A queued job pauses at once. A running job finishes the step it is on, saves a checkpoint of its workspace, and stops before its next step; until then it stays `running` with `pausing: true`. Returns `409` unless the job is `queued` or `running` |
| `POST /machinist/jobs/{id}/resume` | Resumes a `paused` job from the step it stopped before, on any runner, with the work done so far. Returns `409` unless the job is `paused` |
| `POST /machinist/jobs/{id}/cancel` | Stops a `queued`, `running`, `waiting`, or `paused` job. Its pull request stays open |
| `POST /machinist/jobs/{id}/rerun` | Runs an ended job again, on the same branch, and returns it. Returns `409` while the job is `queued`, `running`, `waiting`, or `paused` |
| `PUT /machinist/jobs/{id}/waits-on` | Sets the issues or work items a `needs_input` job waits on, as `{"waits_on": [16674, 16679]}`: Machinist runs it again once they are all done. An empty list stops it waiting. Returns the job; `400` for a number that is not positive or more than 20 numbers, and `409` unless the job is `needs_input` |

```sh
# Approve or deny a job waiting at a gate
curl -sS -X POST "$MACHINIST_URL/machinist/jobs/$JOB_ID/approve" \
  -H "Authorization: Bearer $MACHINIST_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"reason": "Smoke tests look good."}'
```

A job looks like this:

```json
{
  "id": "t_cc205867de0efc0e",
  "key": "on_merge:t_aa104756cd9deb0d:0:deploy",
  "project": "storefront",
  "source": "trigger",
  "pipeline": "deploy",
  "preset": "deploy",
  "vars": {"repo": "owner/name", "environment": "staging"},
  "title": "Deploy the latest release to staging.",
  "state": "waiting",
  "gate": {
    "step": "approve-production",
    "message": "Promote to production?",
    "details": "All staging smoke checks passed.",
    "waiting_since": "2026-11-22T15:02:00Z",
    "timeout_at": "2026-11-23T15:02:00Z"
  },
  "parent_id": "t_aa104756cd9deb0d",
  "current_step": "",
  "tokens": 0,
  "cost_usd": null,
  "created_by": "trigger",
  "created_at": "2026-11-22T15:00:00Z",
  "updated_at": "2026-11-22T15:02:00Z"
}
```

| Field | Meaning |
| --- | --- |
| `id` | Machinist's ID for the job. Use it in the routes above |
| `key` | The key the job was started with. A job that came from somewhere else, such as a schedule or trigger, shows that source's key |
| `project` | The ID of the [project](projects.md) the job belongs to |
| `source` | Where the job came from: `web` for the web app, `api` for a call with a token such as `curl`, `mcp` for a bot calling the [MCP endpoint](mcp.md), `schedule` for an automation, `trigger` for a child job started by a [`trigger:` step or `on_merge`](factory.md#triggers-and-on_merge), or an issue tracker such as `github` ([GitHub Issues](github-issues.md)) or `linear` ([Linear](linear.md)). See [job sources](designs/issue-sources.md) |
| `source_url` | The original issue, parent job, or message, such as a GitHub issue, Linear issue, or parent Machinist job link. Left out when there is none, as for a job started with `curl` |
| `pipeline`, `vars`, `title` | What the job runs, as in the request (`vars` includes `repo` plus resolved pipeline inputs; `preset` is also returned as a backwards-compatible alias of `pipeline`) |
| `base_branch` | Target base branch when the job targets a non-default branch. Left out when targeting the repository's default branch |
| `state` | Where the job is. See the table below |
| `gate` | Present when a job is waiting at an [approval gate](factory.md#approval-gates) or has a recorded gate decision. While `waiting`, includes `step`, `message`, optional `details`, `waiting_since`, and optional `timeout_at`. Once decided, retains decision history (`decided_by`, `decided_at`, `decision`, and optional `reason`) |
| `parent_id` | The parent job's ID when this job was started by a `trigger:` step or `on_merge`. Left out otherwise |
| `children` | Returned by `GET /machinist/jobs/{id}` when this job triggered downstream child jobs. Each entry has `id`, `pipeline` (and alias `preset`), `state`, and `title` |
| `current_step` | The pipeline step a running job is on. Empty when the job is not running, or has not started a step yet |
| `pausing` | `true` while a running job someone paused finishes its current step. Left out otherwise |
| `tokens` | Tokens the job's runs used, added up. It counts a run once the run ends |
| `cost_usd` | What the job's runs cost in US dollars, added up as runs end. `null` until a run reports a cost. Some harnesses report tokens but no cost |
| `pr_number`, `pr_state` | The job's pull request, once it has one |
| `pr_fix` | `merge_conflict` or `check_failed` while [PR Steward](factory.md#pr-steward) has the job fixing its open pull request. Such a job runs before other queued ones. Left out otherwise |
| `hold_reason` | Why the job's own steps [hold its pull request](factory.md#conditions-outputs-and-early-stops) for a person, such as `Checks failed`. Left out otherwise |
| `merge_gate_decision`, `merge_gate_risk`, `merge_gate_reason` | The merge gate's judgment (`approve` or `human_review`, risk `low`/`medium`/`high`, and reason), when a merge gate ran. Left out when no merge gate ran |
| `created_by` | The token or source that started the job |
| `created_at` | When the job was made |
| `updated_at` | When the job last changed: it started running, paused at or left a gate, opened a pull request, ended, or its pull request merged or closed |

| State | Meaning |
| --- | --- |
| `queued` | Waiting for a runner |
| `running` | A runner holds it |
| `waiting` | Paused at a human approval gate (`gate` describes what it is waiting on). Approve it to resume from the next step, or deny/cancel it |
| `paused` | Someone paused it between two steps. It holds no runner. Resume it to go on from the step it stopped before, or cancel it |
| `done` | It finished. `pr_number` is set when it opened a pull request, and `pr_state` says whether that pull request is `open`, `merged` or `closed` |
| `failed` | It could not finish |
| `cancelled` | Someone cancelled or denied it, or a gate timed out |

Machinist checks each open pull request on the job's branch every minute, so `pr_state`
changes within about a minute of a merge or close. It stops checking once the pull request
has merged or closed.

Steps run headless without mid-step Q&A; a job stops on its own only at an explicit `gate:`
step in its pipeline, and otherwise when someone pauses it. A pause never cuts a step short:
the job stops between steps, and only after its `checkout` step, since what comes before
cannot be resumed. A paused job keeps what is left of its run timeout. If its workspace is too
large to save, the run goes on as if it had not been paused. Calling `approve` or `deny` on a job
that is not `waiting` returns `409`, pausing a job that is not `queued` or `running` or resuming
one that is not `paused` returns `409`, cancelling a job that has ended returns `409`, and running
a job again while it is `queued`, `running`, `waiting`, or `paused` returns `409`. Calling a write
route (`run`, `approve`, `deny`, `pause`, `resume`, `cancel`, `rerun`)
with a `read`-scoped token or `viewer` session returns `403`. A missing job returns `404`.

## Pipelines, agents, scripts and prompts

These routes read and change what jobs run. See [Pipelines and agents](factory.md) for what each
field means. Reads take any token. Writes need an admin user or a `full` operator token; other
users and scoped tokens get `403`. Request bodies are JSON.

| Route | Does |
| --- | --- |
| `GET /api/v1/pipelines` | Lists the pipelines, resolved as jobs run them. For admins, each also has `definition`: `{spec, version, updated_by, updated_at, used_by}` |
| `POST /api/v1/pipelines` | Creates a pipeline from `{"name", "spec"}`. Returns `201` and `{"name"}` |
| `PUT /api/v1/pipelines/{name}` | Saves a pipeline from `{"name", "version", "spec"}`. A different `name` renames it. Returns `200` and `{"name"}` |
| `DELETE /api/v1/pipelines/{name}` | Deletes a pipeline. Returns `204` |
| `GET /api/v1/pipelines/{name}/versions` | Lists the pipeline's kept versions, newest first: `{"versions": [{version, updated_by, updated_at}]}` |
| `GET /api/v1/pipelines/{name}/versions/{version}` | Reads one kept version: `{version, updated_by, updated_at, spec}` |
| `POST /api/v1/pipelines/dry-run` | Walks a pipeline without saving or running it, from `{"name", "spec", "inputs", "scenario"}`. `name` is the saved pipeline the spec stands in for, if any. `scenario` maps a step name, or `name#2` for one time round of a loop's step, to `{outcome, outputs, stop}`; any other step succeeds. Returns `{steps, end, at, detail, pipeline, inputs, needs}`, or `400` with why the pipeline or inputs are not valid |
| `PUT /api/v1/settings/default-pipeline` | Makes `{"name"}` the default pipeline |
| `GET /api/v1/agents` | Lists the agents, each with `mentions` (scripts and commands that run it by name), `version`, `updated_by` and `updated_at` |
| `POST /api/v1/agents` | Creates an agent from `{"name", "harness", "model", "command", "prompt"}` |
| `PUT /api/v1/agents/{name}` | Saves an agent from the same fields plus `version`. A different `name` renames it |
| `DELETE /api/v1/agents/{name}` | Deletes an agent |
| `GET /api/v1/blocks` | Lists blocks: `{"blocks": [{name, spec, used_by, version, updated_by, updated_at}]}`. `spec` is `{description, steps}` |
| `POST /api/v1/blocks` | Creates a block from `{"name", "spec"}`. Returns `201` and `{"name"}` |
| `PUT /api/v1/blocks/{name}` | Saves a block from `{"name", "version", "spec"}`. A different `name` renames it, and the pipelines that use it |
| `DELETE /api/v1/blocks/{name}` | Deletes a block no pipeline uses. Returns `204` |
| `GET /api/v1/recipes` | Lists the pipeline recipes Machinist comes with: `{"recipes": [{name, description, spec, agents, adds, needs}]}`. `adds` names the agents a recipe brings that the factory lacks; `needs` names what it refers to that neither has |
| `GET /api/v1/factory-files` | Lists scripts and prompts: `{"files": [{path, body, used_by, version, updated_by, updated_at}]}` |
| `POST /api/v1/factory-files` | Creates a script or prompt from `{"path", "body"}` |
| `PUT /api/v1/factory-files/{path}` | Saves one from `{"path", "version", "body"}`. A different `path` renames it |
| `DELETE /api/v1/factory-files/{path}` | Deletes one |

A script's path is `scripts/<name>` and a prompt's is `prompts/<name>.md`. Each must be under
1 MiB, and agents, scripts and prompts together under 4 MiB.

`spec` is a pipeline with the same keys as the YAML in [Pipelines and agents](factory.md#pipelines):

```sh
curl -sS -X POST "$MACHINIST_URL/api/v1/pipelines" \
  -H "Authorization: Bearer $MACHINIST_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "deploy",
    "spec": {
      "description": "Deploy to staging, then to production after approval.",
      "timeout": "60m",
      "runs_on": ["deploy"],
      "inputs": {"environment": {"description": "Where to deploy first", "default": "staging"}},
      "steps": [
        {"name": "checkout", "run": "checkout.sh"},
        {"name": "deploy-staging", "run": "deploy.sh \"$MACHINIST_INPUT_ENVIRONMENT\""},
        {"name": "approve-production", "gate": {"message": "Promote to production?", "timeout": "24h"}},
        {"name": "deploy-production", "run": "deploy.sh production"}
      ]
    }
  }'
```

| Key | Meaning |
| --- | --- |
| `description`, `extends`, `timeout`, `harness`, `model`, `runs_on` | The pipeline's own settings |
| `inputs` | A map of input name to `{description, default}`. Leave `default` out to make the input required |
| `on_merge` | A list of `{pipeline, vars}` to start when the job's pull request merges |
| `steps` | A list of steps, in order. Each has a `name` and one of `agent`, `run`, `gate` (`{message, timeout, details}`) or `trigger` (`{pipeline, vars}`), and optionally `timeout`, `idle_timeout`, `harness`, `model`, `prompt` (added to the system prompt of the agents the step runs), and `before` or `after` in a pipeline that extends another |
| `layout` | Where the web app's canvas draws each step: a map of step name to `{x, y}`, with `:start` and `:end` for the start and end. Optional, at most 1000 entries; no job reads it |

The control plane checks the whole pipeline, as a job would run it, before it saves anything.
A pipeline a job could not run returns `400` with the reason.

To change something, send back the `version` you read. If someone saved it since, the save
returns `409`; read it again and retry. A name that is already taken also returns `409`.

Deleting or renaming something still in use returns `409` with what uses it:

- A pipeline that is the default, that an automation runs, that `linear.pipeline` or
  `github_issues.pipeline` in `config.yaml` names, or that another pipeline extends or starts.
  Renaming a pipeline updates the default, automations and other pipelines; it is refused only
  when `config.yaml` names it.
- An agent that a step runs, or that a script or command names with `machinist agent <name>`.
  Renaming an agent updates the steps that run it; it is refused while a script or command names
  it.
- A script or prompt that a step's command, another script or prompt, or an agent's prompt names.

Each change is in the audit log: `pipeline.created`, `pipeline.updated`, `pipeline.renamed`,
`pipeline.deleted`, `pipeline.default_set`, `agent.created`, `agent.updated`, `agent.renamed`,
`agent.deleted`, `factory_file.created`, `factory_file.updated` and `factory_file.deleted`.
