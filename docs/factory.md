# Pipelines and agents

The factory is what jobs run: pipelines, the agents their steps call, shell scripts and the
prompts every agent shares. It lives in the control plane's database, beside jobs and
automations. Edit it in the web app under **Settings → Pipelines and agents**, or with the
[API](run-api.md#pipelines-agents-scripts-and-prompts).

- A **pipeline** is a list of steps. A job names one pipeline.
- An **agent** is a harness, a model and a prompt. A step runs it with `machinist agent <name>`.
- A **script** (`scripts/<name>`) is shell that steps run. Every step has the scripts on its
  `PATH`.
- A **prompt** (`prompts/<name>.md`) is text agents share, such as `prompts/rules.md`.

Keep what an agent is told in its prompt, shell in scripts, and pipelines to a short list of
steps that call them.

The first start imports a starter set: the `default` pipeline, the shipped agents, scripts and
prompts. See [Moving from a factory folder](#moving-from-a-factory-folder) if you have your own.

## Editing in the web app

Open **Settings → Pipelines and agents**. Everyone can see the pipelines, agents, scripts and
prompts. Only admins can change them.

- **Pipelines:** **New pipeline**, **Edit**, **Duplicate**, **Make default** and **Delete**.
  Delete asks you to confirm. You cannot delete the default pipeline; make another one the
  default first.
- **Agents:** **New agent**, **Edit** and **Delete**. An agent has a name, a harness (`agy`,
  `claude`, `codex` or `pi`), an optional model, a prompt, and optionally the program to run for
  the harness (`command`), if it is not the one on `PATH`. The page shows which steps use it.
- **Scripts and prompts:** **New script**, **New prompt**, **Edit** and **Delete**.

New and Edit on a pipeline open the pipeline editor, a page of its own
(`#/settings/pipelines/new` and `#/settings/pipelines/edit/<name>`). It has:

- The name, a one-sentence description, the base pipeline it extends, a timeout, a harness and
  model for every agent in it, and runner labels.
- **Inputs:** a name and description for each, and either **Required** or a default value.
- **On merge:** pipelines to start when the job's pull request merges, with input values.
- **Steps**, in order. Each step is an **Agent**, a **Shell** command, a **Gate** or a
  **Trigger**. In a pipeline that extends another, a step can also change a base step. Drag a
  step by its handle to reorder it, or use the move up and move down buttons. Each step can set
  a timeout, an idle timeout, a harness and a model. A new step in an extending pipeline goes
  before or after a base step.

The editor lists problems before you save. The control plane checks the whole pipeline again
and refuses one a job could not run, with the reason. If you leave with unsaved changes, it
asks first.

A saved change takes effect at once, for the next job. Jobs already queued or running keep the
steps they started with. Control planes that share a PostgreSQL database pick up each other's
changes within about 5 seconds. No restart or `machinist reload` is needed.

### Renaming and deleting

Renaming a pipeline updates the default pipeline, automations, and the other pipelines that
extend it, start it from a trigger step, or start it on merge. If `linear.pipeline` or
`github_issues.pipeline` in `config.yaml` names it, the rename is refused: change `config.yaml`
first.

Renaming an agent updates the steps that run it. If a script or command runs it by name
(`machinist agent <name>`), the rename is refused until you change those.

Deleting something still in use is refused, and the message lists what uses it:

- A pipeline that is the default, that an automation runs, that `config.yaml` names for Linear
  or GitHub Issues, or that another pipeline extends or starts.
- An agent that a step runs, or that a script or command names with `machinist agent <name>`.
- A script or prompt that a step's command, another script or prompt, or an agent's prompt names.

If someone else saved the same pipeline, agent, script or prompt after you opened it, your save
is refused. Reload to see their change.

## Pipelines

A pipeline is a list of shell steps. A job names one pipeline, and every job of that pipeline
runs the same steps in the same order. A job that names no pipeline uses the default pipeline.
Pick it with **Make default** in the web app.

The examples on this page show pipelines as YAML, to say what each field means. The editor has
a field for each, and the API takes the same keys as JSON.

```yaml
description: Clone the repository, run Claude Code on the prompt and open one pull request.
timeout: 60m          # all steps together; optional
runs_on: [macos]      # optional; require runner labels (omit to match any runner)

steps:
  - name: checkout
    timeout: 5m       # this step; optional
    run: checkout-worktree.sh

  - name: implement
    agent: implement   # runs the implement agent

  - name: test
    idle_timeout: 30m # stop it after this long with no output; optional
    run: go test ./...
```

`description` is required: one sentence on what a job on this pipeline does. The New job form
shows it, with the steps, under the pipeline picker.

A step has one of `run`, `agent`, `gate`, or `trigger`. `run` is shell, and can be more than one
line. `agent` names an agent, and the step runs `machinist agent <name>`. `gate` pauses the job
for human approval, and `trigger` starts a downstream pipeline as a linked child job.

Each command step runs with `sh -e` in one workspace on one runner. The workspace starts empty,
so cloning the repository is a step like any other. Steps run in order. The first command
that fails ends its step and the job, and the steps after it are skipped. There are no
branches, loops or parallel steps. To review and then fix, write the review step and then
the fix step.

Each step is a new process. Steps hand work on through files in the workspace.

A step that prints nothing for its `idle_timeout`, 15 minutes unless the step sets one, is
stopped and the job fails saying so. So a hung agent frees its runner slot instead of
holding it until the run's deadline. An agent prints a line for each message and action,
so only a single tool call that long stays quiet; give such a step a longer `idle_timeout`.
A step that hits either timeout gets SIGTERM and five seconds to exit cleanly before it is
killed. Usage a harness reported before then is kept; one that reports cost only when it
finishes, such as Claude Code, shows none.

Pipeline and step names are letters, digits, hyphens and underscores. Step names are unique in a
pipeline.

### Extending pipelines and overriding harness or model

To run the same steps on another harness or model without copying agent prompts or
scripts, set `extends`, `harness` and `model` in a pipeline, here one named `neon`:

```yaml
description: Default steps on Antigravity (Gemini 4 Neon).
extends: default
harness: agy
model: gemini-4-neon-high
```

`extends` inherits the base pipeline's steps, `timeout`, `harness`, `model`, `runs_on`, `inputs`,
`on_merge` and (when omitted) `description`. Set `runs_on` on the child pipeline to replace the
inherited runner labels (or an empty list to clear them and match any runner). Set `on_merge` on
the child pipeline to replace the inherited merge triggers (or an empty list to clear them).
Child `inputs` merge with inherited inputs (see [Pipeline inputs](#pipeline-inputs)). You can chain
`extends` across pipelines, change base steps by name, and insert new steps with `before`
or `after`. For example, to add a cross-model review and revise loop using the shipped
`review.sh` and `revise.sh`, extending `neon`:

```yaml
description: Default steps on Antigravity with Claude Opus review.
extends: neon

steps:
  - name: review
    after: implement
    timeout: 15m
    harness: claude
    model: opus
    run: review.sh
  - name: revise
    after: implement
    run: revise.sh
  - name: merge
    run: machinist merge --require-gate
```

To insert new steps at a specific point in an inherited pipeline, set `before: <step>` or
`after: <step>` on each new step. In the editor, this is the step's **Place**:

```yaml
description: Write a spec, wait for approval, then run the default steps.
extends: default

steps:
  - name: spec
    before: implement
    agent: spec
  - name: approve-spec
    before: implement
    gate:
      message: Build this spec?
      details: spec.md
      timeout: 72h
```

Step placement rules in `extends`:

- `before` and `after` are mutually exclusive and only allowed on pipelines that use `extends`.
- They can only be used on **new** steps (not when changing an existing step by name) and must
  name a step that exists in the base pipeline.
- Multiple new steps targeting the same anchor are inserted in order, so `spec` and
  `approve-spec` above land in order directly before `implement` (and consecutive
  `after: checkout` steps land in order directly after `checkout`).

Override precedence is **step > pipeline > agent**:

- Pipeline-level `harness` and `model` apply to every agent invoked inside the pipeline, whether
  the step uses `agent: <name>` or a script such as `review.sh`, `revise.sh` or `publish.sh`.
- Step-level `harness` and `model` override the pipeline for that step alone. The runner passes
  the effective values to the step as `MACHINIST_HARNESS` and `MACHINIST_MODEL`, which
  `machinist agent` reads.
- Switching `harness` without setting `model` drops any model inherited from the previous
  harness (and the agent's own `command`), so a model name from one harness is never passed to
  another.
- When extending a pipeline, a step whose `name` matches a base step changes that step in place
  (**Change base step** in the editor): command steps keep their `run`/`agent` and timeouts
  unless replaced; gate changes merge `message`, `timeout` and `details` onto the inherited gate;
  trigger changes merge `vars` when keeping the same target pipeline or replace them when
  changing `pipeline`. A new step must have `run`, `agent`, `gate`, or `trigger`, and is
  inserted at its `before`/`after` anchor or appended at the end.

The web app, runner routing and Dashboard model metrics all resolve and report the effective
`harness` and `model` for every step.

### Pipeline inputs

A pipeline can declare named string parameters beyond `repo` under `inputs`:

```yaml
description: Deploy the merged main branch to staging, then to production after approval.
runs_on: [deploy]
inputs:
  environment:
    description: Where to deploy first
    default: staging
  release_tag:
    description: Release tag to stamp
```

Rules for pipeline inputs:

- **Naming:** Input names must match `^[a-z][a-z0-9_]*$` (lowercase letters, digits and
  underscores, starting with a letter). `repo` is reserved and cannot be declared.
- **Required vs optional:** An input with no default is **required**: callers must supply a
  non-empty value, or the request fails with `400 Bad Request`. An input with a default
  (including an empty one) is optional and falls back to its default when omitted. Passing an
  undeclared input name also returns `400 Bad Request`.
- **Value limits:** Every default and runtime value must be valid UTF-8, contain no NUL bytes,
  and be at most `1024` bytes (`1 KiB`).
- **Environment variables:** Each declared input is injected into every step as
  `MACHINIST_INPUT_<UPPER(NAME)>` (for example `environment` becomes `MACHINIST_INPUT_ENVIRONMENT`),
  keeping a separate prefix from built-in `MACHINIST_*` variables.
- **Inheritance:** A pipeline using `extends` inherits its base pipeline's inputs and can add new
  inputs or override the `description` or `default` of an inherited input.
- **Non-interactive entrypoints:** The default pipeline and the pipelines named by
  `linear.pipeline` or `github_issues.pipeline` cannot declare required inputs, because issue
  trackers ([GitHub Issues](github-issues.md) and [Linear](linear.md)) cannot supply custom `vars`.
- **Where inputs are supplied:**
  - **Web app:** The **New job** form on a project's page renders one field per declared input
    on the selected pipeline (pre-filled with defaults and marking required fields). Non-empty
    inputs are displayed on the job page.
  - **Run API & MCP:** Pass pipeline inputs in `vars` on `POST /machinist/run` (alongside `repo`) or
    on the MCP `run_job` tool (where `project` and `repo` stay top-level arguments).
  - **Automations:** An automation stores `vars`, checked against the pipeline's inputs, and
    accepts per-run `vars` overrides when run from the web app or
    `POST /api/v1/automations/<name>/run`.
  - **Triggers:** `trigger` steps and `on_merge` pass matching parent inputs and explicit `vars`
    to child pipelines.

### Approval gates

A `gate` step pauses a job between steps so a person can review work (such as a spec or staging
smoke test) before continuing, without holding a runner slot while waiting.

```yaml
- name: approve-production
  gate:
    message: Promote to production?
    timeout: 24h
    details: smoke-test.md
```

In the editor these are the gate's **Message**, **Wait at most** and **Details file**.

Gate fields and rules:

- A gate step has no `run`, `agent` or `trigger`, and cannot set step-level `timeout`,
  `idle_timeout`, `harness`, or `model` (its wait goes in the gate's own `timeout`).
- `message` is required: a non-empty UTF-8 string (trimmed, no NUL bytes, at most `1024` bytes).
- `timeout` is optional: a positive Go duration such as `24h` or `72h`. When omitted on a manual,
  Run API, MCP, GitHub Issues, or Linear job, the job waits until someone approves, denies, or
  cancels it.
- `details` is optional: a single safe filename inside `$MACHINIST_DIR` matching
  `^[A-Za-z0-9][A-Za-z0-9_.-]*$` (no `/`, no `..`, no symlinks), read as a regular file up to
  `64 KiB`. If the file was not written, `details` is empty; if it is non-regular or over
  `64 KiB`, the run fails.

Placement rules (checked after `extends` expansion):

- A gate cannot be the **first** step of a pipeline.
- A gate cannot be the **last** step of a pipeline.
- If the pipeline has a `checkout` step, every gate must appear **after** `checkout`.

How pause and resume work:

1. **Checkpoint and pause:** When a runner reaches a `gate` step, it reads any configured
   `details` file and captures a workspace checkpoint containing the pinned base commit SHA,
   commits beyond that base, uncommitted worktree changes, Machinist control files, and the
   `details` file. Unlike failure checkpoints, if a gate checkpoint exceeds `4 MiB` or the git
   snapshot fails, the run fails immediately instead of parking an unresumable job. Otherwise the
   runner frees its slot, deletes its workspace, and the control plane moves the job to `waiting`.
2. **Notifications and visibility:** Waiting jobs appear in the Board's **Review** column with a
   `Gate` badge, increment the Dashboard's waiting count, and show a **Gate** panel on the job
   page (displaying `message`, `details` in a safe `<pre>` block, timeout info, and **Approve** /
   **Deny** controls with an optional reason). If `notify.webhook` is set, Machinist posts an alert
   with the static `gate.message` and job URL (never `details`). Jobs started from
   [GitHub Issues](github-issues.md) or [Linear](linear.md) also post a comment on the originating
   issue.
3. **Approve:** Approving (via the web UI, `POST /machinist/jobs/{id}/approve`, or MCP
   `approve_job`) requires `run` scope (`admin`/`member` users or `full`/`run` tokens). The control
   plane moves the job back to `working` and queues a resumed run starting at the step after the
   gate. Any online runner matching the pipeline's `runs_on` and harnesses runs `checkout`, restores
   the checkpoint against the exact pinned commit SHA so upstream pushes to `main` never swap the
   approved code, and continues from the next step. A job's overall timeout counts **running time
   only**: time spent waiting does not consume the timeout budget.
4. **Deny, timeout, or cancel:** Denying (with an optional reason), cancelling, or passing
   `gate.timeout` (swept automatically by the control plane) transitions the job from `waiting` to
   `cancelled` and queues no further runs.
5. **Automations and gates:** A job started by an automation can pause at a gate **only** when the
   gate declares a `timeout` (so a scheduled job cannot block its schedule indefinitely). If an
   automated job reaches a gate with no `timeout`, the control plane fails the job immediately.

### Triggers and `on_merge`

A pipeline can start downstream pipelines as independent, linked child jobs: mid-pipeline with a
`trigger` step, or automatically when its pull request merges with `on_merge`.

A trigger step names the pipeline to start and, optionally, input values for it:

```yaml
- name: start-deploy
  trigger:
    pipeline: deploy
    vars:
      environment: staging
```

`on_merge` is a list of pipelines to start, each with optional input values:

```yaml
on_merge:
  - pipeline: deploy
    vars:
      environment: staging
  - pipeline: notify-release
```

How triggers work:

- **Rules:** A trigger step has no `run`, `agent` or `gate`, and cannot set `timeout`,
  `idle_timeout`, `harness`, or `model`.
- **What the child job receives:** Each triggered child job inherits the parent's `repo` (and so
  its [project](projects.md)) and initial `prompt`, records `source: trigger` and `parent_id`
  (plus `source_url` linking to the parent job when `server.public_url` is set), and receives any
  parent `vars` whose names are declared in the child pipeline's `inputs`, overlaid with the
  trigger's explicit `vars`. Steps in the child job receive:
  - `MACHINIST_PARENT_JOB_ID`: the parent job's ID.
  - `MACHINIST_MERGE_SHA` (for `on_merge` triggers): the merge commit SHA landed on the base
    branch (works for merge commits, squash merges, and rebase merges).
- **Independent execution & credential isolation:** The child runs with its own `runs_on`,
  `timeout`, `harness`/`model`, and `steps` (for example, keeping deploy credentials only on
  `runs_on: [deploy]` runners). It can be inspected, rerun, or cancelled independently; cancelling
  a parent does not cancel already-started children.
- **Sandbox-safe execution:** `trigger` steps do not call back to the control plane mid-run, so
  they work identically on local, Docker, and Kubernetes runners with no network access inside
  sandboxes. The runner records triggered pipelines and reports them to the control plane when the
  run finishes or pauses at a gate, and the control plane creates each child idempotently.
- **When `on_merge` fires:** Fires once idempotently when the parent job's pull request transitions
  to merged (whether auto-merged by Machinist, merged by a person, or already merged when a run
  completes). It does not fire if the pull request stays open, closes without merging, was never
  opened, or if the parent job was `cancelled`.
- **Checks on save and cycle detection:** Checked when a pipeline is saved, after `extends`
  expansion: every target pipeline must exist, `vars` cannot set reserved `repo` or undeclared child
  inputs, every required child input must be supplied via `vars` or declared on the parent pipeline,
  and the combined graph of `trigger` steps and `on_merge` edges must contain no cycles (a save that
  makes a cycle such as `A -> B -> A` is refused).
- **Parent/child links and reruns:** The parent's job page lists its direct children (ID, pipeline,
  state, link), the child's job page links back to its parent, and Board cards display each job's
  pipeline badge. Rerunning a parent from scratch can fire its `trigger` steps again; resuming after
  a gate skips earlier steps and does not re-fire pre-gate triggers.

### Worked example: Issue to production

The starter set has only the `default` pipeline. To build an end-to-end issue-to-production
workflow with spec approval, PR auto-merge, and staged deploys on dedicated deploy runners, add
a `spec` agent that writes `$MACHINIST_DIR/spec.md`, `deploy.sh` and `smoke-test.sh` scripts,
and the two pipelines below. Each is shown as YAML, the form a factory folder held them in; enter
the same fields in the pipeline editor.

#### `factory/pipelines/feature.yaml`

```yaml
description: Write a spec and wait for approval, then build it with the default steps and deploy once it merges.
extends: default
on_merge:
  pipeline: deploy

steps:
  - name: spec
    before: implement
    agent: spec            # writes $MACHINIST_DIR/spec.md
  - name: approve-spec
    before: implement
    gate:
      message: Build this spec?
      details: spec.md
      timeout: 72h
```

#### `factory/pipelines/deploy.yaml`

```yaml
description: Deploy a merged commit to staging, test it, and promote it to production after approval.
runs_on: [deploy]
inputs:
  environment:
    description: Initial deployment environment
    default: staging

steps:
  - name: checkout
    run: |
      checkout.sh
      git checkout --detach "${MACHINIST_MERGE_SHA:-origin/HEAD}"
  - name: deploy-staging
    run: deploy.sh "$MACHINIST_INPUT_ENVIRONMENT"
  - name: smoke-staging
    run: smoke-test.sh "$MACHINIST_INPUT_ENVIRONMENT" > "$MACHINIST_DIR/smoke.md"
  - name: approve-production
    gate:
      message: Promote to production?
      details: smoke.md
      timeout: 24h
  - name: deploy-production
    run: deploy.sh production
  - name: smoke-production
    run: smoke-test.sh production
```

How a job flows through these two pipelines:

1. Start a `feature` job from [GitHub Issues](github-issues.md), [Linear](linear.md), the web
   app, Run API, or MCP. It checks out the repo, runs
   `spec` to write `$MACHINIST_DIR/spec.md`, saves a checkpoint, frees its runner slot, and pauses
   at `approve-spec`.
2. A reviewer reads `spec.md` in the job's Gate panel and clicks **Approve**. Machinist resumes on
   any matching runner at `implement`, runs `publish`, `merge-gate`, and `merge`, and opens (or
   auto-merges) the pull request.
3. Once the pull request merges, `on_merge` starts a linked `deploy` child job with
   `MACHINIST_PARENT_JOB_ID` and `MACHINIST_MERGE_SHA` set. Only a runner advertising the `deploy`
   label claims it.
4. `deploy` checks out the exact merged commit, deploys and smoke-tests `staging`, writes
   `$MACHINIST_DIR/smoke.md`, and pauses at `approve-production`. Approving promotes that exact
   pinned commit to `production` and runs production smoke tests.

### Agents

An agent says which harness runs it, which model to ask for, and what to tell it:

| Field | Meaning |
| --- | --- |
| `harness` | `agy`, `claude`, `codex` or `pi` |
| `model` | Optional. The harness's default otherwise |
| `command` | Optional. The program to run for the harness, if it is not the one on `PATH`, such as `/opt/codex` |
| `prompt` | What the agent is told, such as "Review the change on this branch..." |

`machinist agent <name>` gives the agent a system prompt in three parts: where it is
working (the repository, the branch and the control directory), then `prompts/rules.md`
if there is one, then the agent's prompt. The job's prompt is the work. It runs the
harness headless with every permission, prints its progress as it goes, and records the
tokens and cost the harness reports. The step fails when the agent exits non-zero.

To give an agent only part of the job, write its task to a file and run
`machinist agent <name> --task-file <file>`. The agent works on that file instead of the
job's prompt; a missing or empty file fails the step before any agent starts. A step can
run several agents side by side this way, each on its own brief, and each one's tokens,
cost and model are recorded:

```sh
machinist agent blind-hunter --task-file "$MACHINIST_DIR/briefs/blind.md" & blind=$!
machinist agent edge-case-hunter --task-file "$MACHINIST_DIR/briefs/edge.md" & edge=$!
failed=0
wait "$blind" || failed=1   # a bare `wait` returns 0 even when an agent failed
wait "$edge" || failed=1
exit "$failed"
```

| Harness | Runs |
| --- | --- |
| `claude` | `claude --print --output-format stream-json` with the system prompt appended to Claude Code's own |
| `codex` | `codex exec --json`, with the system prompt first in the message, since Codex takes no separate one |
| `pi` | `pi --print --mode json --no-session` with the system prompt appended to Pi's own |
| `agy` | Google's Antigravity CLI: `agy --print <prompt> --output-format stream-json --dangerously-skip-permissions`, with the system prompt first in the prompt, since agy takes no separate one. Gemini models such as `gemini-4-neon-high`. agy reports tokens but no cost |

The web app shows which agent runs each step, on which harness and model: on the New job
form, on the job page, and on running jobs on the board and the Runners page.
Machinist reads this from the step's `agent` or from `machinist agent <name>` in its command
or in a script it runs. Once a step has run, it shows what actually ran,
which `machinist agent` records.

Each harness must be installed and signed in on the runner. To use a different harness for a
step, change the agent's harness, or set `harness` on the step or pipeline. To change what a step
asks for, edit the agent's prompt.

The shipped agents:

| Agent | Step |
| --- | --- |
| `implement` | Inspect relevant code and outline a brief plan, make the change with tests (a failing test first for a bug), run the repository's own checks without claiming a check passed unless it ran, self-review the diff before finishing, and commit. Never push, open a pull request or merge |
| `review` | Shipped for opt-in review pipelines (such as `cross-model-review.yaml`): review the branch without changing it, run the checks, and write `review.json`: a verdict of `accepted`, `revision_needed` or `human_decision_needed`, and findings marked unambiguous or not |
| `revise` | Shipped for opt-in review pipelines: fix the unambiguous findings and mark them addressed. `scripts/revise.sh` runs it only when the verdict is `revision_needed`, then runs `review` again |
| `publish` | Open one ready pull request with a summary, testing, optional review (only when `review.json` exists), and assumptions. It never pushes or merges. `scripts/publish.sh` pushes the branch first with `machinist push`, and runs it only when the branch has commits |
| `merge-gate` | Judge the final diff against `.machinist/merge-policy.md` from `origin/HEAD` (or `prompts/merge-policy.md`), without changing files or GitHub credentials, and write `merge-gate.json` (`approve` + `low` risk, or `human_review`). `scripts/merge-gate.sh` skips branches with no commits or unaccepted reviews |

When you opt into a separate review step (see [`cross-model-review.yaml`](../examples/pipelines/cross-model-review.yaml)),
it is worth most from a different model family than the one that wrote the change. If Codex or agy
is on your runners, set the harness to `codex` or `agy` on the `review` step or on the `review`
agent.

The last step, `machinist merge`, is code, not an agent. The default pipeline runs it from
`scripts/merge.sh` as `machinist merge --without-review --require-gate`. It reads `review.json` (when present) and
`merge-gate.json`, posts the merge gate judgment as a comment on the pull request, hands the
pull request to the control plane and ends at once, so the run is over and its runner slot is
free while CI runs. The result says whether the pull request will merge or stays open, and
why. The job is `pr_ready` while the control plane watches the checks, about once a minute.
It merges the pull request with `gh pr merge` when all of these hold, and otherwise leaves it
open for a person:

- `github.auto_merge` is on. The control plane checks its own setting, whatever a step says.
- When a pipeline requires a review step (`machinist merge --require-gate`, without
  `--without-review`), `review.json` must be valid with verdict `accepted` (a missing review
  leaves the pull request open). The default single-agent pipeline passes `--without-review`,
  so no `review.json` is required.
- `merge-gate.json` (required by `--require-gate` in the default pipeline, and enforced whenever present) is valid with `decision: "approve"` and `risk: "low"`. Medium- or high-risk changes stay open for human review with the judgment commented on the pull request.
- Every check on the pull request passed. The control plane waits for them, and for checks
  to start, up to two and a half minutes, before it treats the repository as having none. A
  failed check fails the job, even when the pull request would have stayed open anyway.
- The pull request's head is still the commit the merge step saw, or the one
  the control plane's own branch update made from it. A commit pushed after the run
  leaves the pull request open for a person.

The merge names the head commit whose checks passed, so GitHub refuses any other. A branch
that fell behind its base is updated, up to three times, and every check must pass again on
the new head. It merges with the first of a merge commit, a squash and a rebase that the
repository allows, so squash-only and rebase-only repositories work without a setting. With a
GitHub App the control plane merges with the app's token, and otherwise with its own
`GH_TOKEN`, so that token needs to be able to merge.

### PR Steward

When a watched pull request fails a CI check (for example, a compile or test failure after a
parallel pull request merged) or hits a merge conflict (`DIRTY` merge state or a conflicting
branch update), **PR Steward** automatically shepherds the pull request back to green instead
of immediately failing or abandoning it:

- Up to `github.steward_retries` times per job (default `2`, `0` disables, max `5`, persisted
  in the database across control-plane restarts), the control plane clears the old check watch,
  records a timeline entry naming the failed check or conflict, and requeues a follow-up run on
  the **same branch**.
- The follow-up prompt tells the agent to fetch `origin`, merge the job's target base ref (`origin/<base_branch>` when `base_branch` is set, or `origin/HEAD` otherwise), resolve any
  conflicts, inspect and fix the failing check, run local checks, and commit on the branch so
  the run pushes the update and re-runs `merge-gate` (and `review`, when configured).
- **Safety guardrails:** PR Steward never runs if a person pushed commits to the branch after
  the last run's head commit, or if the pull request was already merged or closed.
- **Metrics:** Automatic steward retries are not counted as human `reruns` touches in Dashboard
  metrics. Once `github.steward_retries` is exhausted, Machinist falls back to marking the job
  `failed` (on CI failure) or leaving the pull request open (on merge conflict) and notifies
  a person.

In opt-in review pipelines (such as [`cross-model-review.yaml`](../examples/pipelines/cross-model-review.yaml)),
the reviser does not judge its own fixes. `scripts/review.sh` removes any `review.json`
before the review runs, and fails the step if the review writes none. `scripts/revise.sh`
keeps the first review as `first-review.json` and runs the review again on the fixed branch,
and only that verdict counts. When the first review accepted the change, no revise agent
runs.

`machinist verdict` prints the verdict, for scripts like these. `machinist gate` validates and prints `merge-gate.json`.

### Merge gate and policy

The default pipeline runs a read-only `merge-gate` step (`scripts/merge-gate.sh`) after `publish` and before `merge`:

- **Blast-radius judgment:** Code quality and tests are verified in `implement` (and any opt-in `review` step), and CI runs before merge. The `merge-gate` agent (pinned to `haiku` by default for low cost and latency) inspects `git diff "${MACHINIST_BASE_REF:-origin/HEAD}...HEAD"` and decides whether the change is reversible, low-risk work (`decision: "approve"`, `risk: "low"`) or needs a person (`decision: "human_review"`, `risk: "medium"` or `"high"`).
- **Default policy:** The shared prompt `prompts/merge-policy.md` approves normal, reversible engineering work (features, UI updates, bug fixes, refactors, tests, documentation) and requires human review for high-blast-radius or hard-to-revert changes (database migrations/schema changes, auth/session/token/secrets logic, billing or breaking public APIs, CI/deployment/dependency upgrades, or weakening tests/safety checks). Edit it in Settings → Pipelines and agents.
- **Per-repository override (security invariant):** Commit `.machinist/merge-policy.md` to a repository's default branch to override `prompts/merge-policy.md` for that repository. The agent **always** reads it from the repository's default branch via `git show origin/HEAD:.machinist/merge-policy.md`, never from the working tree, the PR branch, or a custom target `base_branch` (`$MACHINIST_BASE_REF`), so neither a pull request nor a target feature branch can weaken its own merge policy. See [Merge policies](merge-policies.md) for copy-paste starter policies (`conservative`, `balanced`, `fast-startup`, `strict-fintech`).
- **Credential isolation & deterministic tripwire:** `scripts/merge-gate.sh` unsets `GH_TOKEN` and `GITHUB_TOKEN` before running the judge agent, skips branches with no commits or unaccepted reviews, and runs `machinist gate --tripwire` so plain Go code forces `human_review` (`high` risk) for workflow files (`.github/workflows/`), merge-policy edits, SQL migrations, or newly skipped tests, regardless of what the model returned.
- **PR comments, outcome labels & observe mode:** `machinist merge` posts the Merge Gate judgment as a comment on the pull request via `gh pr comment` and applies an outcome label (`merge-gate:auto-merge`, `merge-gate:human-review`, `merge-gate:tripwire`, or `merge-gate:observe`). Setting `github.auto_merge: false` acts as **observe mode**: the gate still evaluates every pull request and comments its judgment without merging anything.
- **Opting out:** In a custom pipeline without a `merge-gate` step, use `machinist merge --without-review` (or `machinist merge` if you include a `review` step), without `--require-gate`.

`machinist push` pushes the job's branch. When GitHub rejects the push, for example because
the token cannot change workflow files, the step fails with GitHub's answer. The job fails,
says why, and the merge step never runs. A job whose branch has no commits pushes nothing
and is done without a pull request.

The runner removes the workspace when the run ends, so a rejected push first saves the
change: `git format-patch` of the commits beyond `$MACHINIST_BASE_REF` (defaulting to `origin/HEAD`), written to `change.patch` in
the control directory. `format-patch` skips merge commits, so when the branch has one, for
example where the job merged the base branch in to resolve a conflict, the patch is one commit
of everything the branch changed since it forked from `$MACHINIST_BASE_REF`, resolution included.
The control plane keeps it with the run, and the job page links to it. Download it and apply
it with `git am`, then push it yourself, without running the agent again. Any step can leave `change.patch` the same way. A patch over 4 MiB is not kept.

When any step fails, the job's result is the step's error and the last line the step wrote
to stderr.

### Prompts and scripts

Every run carries the agents, prompts and scripts to the runner, so they work on any runner,
local or Kubernetes. They are written under `$MACHINIST_DIR` (`agents/<name>.md`,
`prompts/<name>.md` and `scripts/<name>`), and `$MACHINIST_DIR/scripts` is first on `PATH`, so
a step runs a script by its name. Each script or prompt must be under 1 MiB, and agents, prompts
and scripts together under 4 MiB.

`prompts/rules.md` holds the rules for every agent: run headless, record guesses in
`assumptions.md`, follow the repository's instructions. `scripts/checkout-worktree.sh` checks out
the job's branch as a git worktree of a copy of the repository the runner keeps in
`$MACHINIST_CACHE_DIR`, so each job fetches only what changed instead of cloning. One job at a
time updates the copy. A sandboxed runner keeps nothing between jobs, so there, and for an empty
repository, it runs `scripts/checkout.sh`, which clones the repository and switches to the job's
branch.

A job is a **feature** or a **bug fix**: the Type field of the New job form, `kind` in the run
API and MCP, or a `bug` label (also `bugfix`, `bug-fix`, `type:bug`) on a Linear or GitHub issue.
It names the job's branch, `feature/<title>-<id>` or `bug-fix/<title>-<id>`, where `<title>` is
the title in lower case words joined by dashes and `<id>` the first six characters of the job's
ID. The branch is fixed when the job is made, so reruns and replies keep it.

### Live output from an agent

`machinist agent` turns each harness's event stream into one line per message or action
as it happens:

```
Claude Code started with <model>
▸ Read internal/server.go
▸ Run go test ./...
Finished after 12 turns in 3m10s, $0.42
```

Lines that start with `▸` are actions. The job page shows the latest one as what a running
job is doing. `machinist agent` also records the tokens and cost the agent reports, so the
job page and the dashboard can count them. Codex and agy report tokens but no cost, so their
steps show the cost as not reported, and a total that leaves them out ends in `+`. An agent
with no model shows the model its harness said it started with. To run some other command from
a `run` step with the same live lines, wrap it: `machinist agent-log -- <command>`. Output
that is not Claude Code's stream passes through unchanged.

### What a step gets

| Variable | Value |
| --- | --- |
| `MACHINIST_REPO` | The job's repository, as `owner/name` |
| `MACHINIST_BRANCH` | the branch for the job's work: `feature/<title>-<id>`, or `bug-fix/<title>-<id>` for a bug fix (jobs made before job types: `machinist/<job id>`) |
| `MACHINIST_CACHE_DIR` | a directory that outlives runs, on a local runner only, such as for a copy of the repository |
| `MACHINIST_BASE_BRANCH` | The job's optional target base branch (e.g. `develop`, `release/1.2`), or empty when targeting the repository's default branch |
| `MACHINIST_BASE_REF` | `origin/<base_branch>` when `base_branch` is set, otherwise `origin/HEAD` |
| `MACHINIST_JOB_ID` | The job's ID |
| `MACHINIST_PRESET` | The pipeline's name |
| `MACHINIST_DIR` | The control directory, outside the workspace |
| `MACHINIST_INPUT_<NAME>` | Value of each declared pipeline input (`<NAME>` upper-cased), such as `MACHINIST_INPUT_ENVIRONMENT` |
| `MACHINIST_PARENT_JOB_ID` | The parent job's ID, when the job was started by a `trigger` step or `on_merge` |
| `MACHINIST_MERGE_SHA` | The merge commit SHA landed on the base branch, when the job was started by `on_merge` |
| `MACHINIST_HARNESS` | Effective harness override for the step, when set by the pipeline or step; read by `machinist agent` |
| `MACHINIST_MODEL` | Effective model override for the step, when set by the pipeline or step; read by `machinist agent` |
| `MACHINIST_AUTO_MERGE` | `"true"` or `"false"`, from `github.auto_merge` in `config.yaml` |
| `GH_TOKEN` | The runner's GitHub token, for `gh` and `git` |
| `GIT_AUTHOR_*`, `GIT_COMMITTER_*` | The bot's name and email |

A step also gets the variables in the runner's `env` list. See
[Runners](runners.md#what-steps-can-use).

The prompt is the job's request. It is on stdin and
in `$MACHINIST_DIR/prompt.md`. A step need not read it.

### Control files

Steps talk to Machinist through files in `$MACHINIST_DIR`. It is outside the workspace,
so a commit never picks them up. Each file must be a regular file of at most 64 KiB.

| File | Effect |
| --- | --- |
| `result.md` | When every step passes, its text is the job's result. Without it the result is "Every step passed." |

Steps run headless and nothing can answer a question mid-step (use a [gate step](#approval-gates)
when a job should pause between steps for human approval). `prompts/rules.md` tells the agent to
make the smallest reasonable choice and list each one in `assumptions.md` in the control directory.
The publish step adds that list to the pull request under **Assumptions**.

After a job ends, Machinist looks for an open pull request on `MACHINIST_BRANCH` and records
its number on the job.

The starter set has one pipeline, `default`: `checkout`, `implement`, `publish`, `merge-gate`,
and `merge`. Add a pipeline only when a job needs different steps, such as a cross-model review
step, separate test, approval gate, or deploy step. See [Pipeline recipes](pipelines.md) for
starter pipelines.

## Automations

Automations are saved, and optionally scheduled, jobs. Create them on the **Automations** page
in the web app, or with `/api/v1/automations`. They are kept in the control plane's database.

| Field | Meaning |
| --- | --- |
| `name` | The automation's name |
| `schedule` | Optional cron line, such as `0 9 * * 1-5`. Omit it for an automation that runs only by hand or from the API |
| `timezone` | Optional; the schedule's time zone, such as `UTC` |
| `repo` | The repository, as `owner/name`. The web app picks a **Project** instead |
| `base_branch` | Optional; defaults to the repository's default branch |
| `pipeline` | The pipeline to run |
| `prompt` | The job's prompt |
| `harness`, `model` | Optional; override the pipeline's |
| `runs_on` | Optional; overrides the pipeline's runner labels |
| `vars` | Optional; pipeline input values, checked against the pipeline's inputs |

`repo` must be in `github.repositories` (or added in Settings → Repositories) and must belong
to a [project](projects.md): every job an automation starts belongs to its repository's project.
Saving an automation whose repository has no project fails with
`owner/repo has no project; create one for it first`. `pipeline` must name a pipeline, and `vars`
(when present) must satisfy that pipeline's declared inputs. Missed scheduled runs collapse into
one, and no job starts while the automation's last one is active (including while `waiting` at a
gate). An automated job can pause at a gate step only if that gate sets a `timeout`, so it cannot
stall its schedule indefinitely; reaching a gate with no `timeout` fails the automated job
immediately. To run one now, open **Automations** in the web app, or call
`POST /api/v1/automations/<name>/run` with a token and an optional JSON body (`prompt`, `repo`,
`pipeline`, `harness`, `model`, `runs_on`, `vars`) to override fields for that run only. Every run
appears as a normal job on its project's page.

## Moving from a factory folder

Earlier versions kept the factory as files: a `factory/` folder beside `config.yaml` with
`pipelines/*.yaml` (or `presets/`), `agents/*.md`, `scripts/`, `prompts/`, `automations/*.md`
and `manifest.yaml`.

The first time a new control plane starts on a database that has never imported a factory, it
imports one, once:

- If the folder `server.factory` names (normally `factory` beside `config.yaml`) exists, it
  imports its pipelines (and legacy presets), agents, scripts and prompts. Each file automation
  becomes an automation in the database, created by `import`. If one with the same name is
  already there, it is kept and the file is skipped with a warning.
- If there is no folder, it imports the starter set that ships with Machinist.
- `server.default_pipeline` in `config.yaml` becomes the default pipeline.

The control plane logs what it imported and that it no longer reads the folder. After that,
editing the folder does nothing. Check your pipelines in Settings → Pipelines and agents, then
delete the folder (and `manifest.yaml` with it).

Other changes:

- `machinist factory upgrade` is gone, and so are the "factory files out of date" warnings. A new
  Machinist version does not change your pipelines, agents or scripts.
- `machinist reload` reloads `config.yaml` only. Pipeline changes take effect when you save them.
- `machinist init` no longer writes a `factory/` folder.
- To change the default pipeline, use **Make default** in the web app or
  `PUT /api/v1/settings/default-pipeline`. Changing `server.default_pipeline` after the first
  start does nothing.
- Legacy `preset:` aliases in `trigger`, `on_merge` and automation front matter are still
  accepted when a folder is imported.
