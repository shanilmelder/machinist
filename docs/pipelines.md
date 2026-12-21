# Pipeline recipes

Machinist starts with one pipeline, `default`
([`default.yaml`](../examples/factory/pipelines/default.yaml)), so every new install starts
simple. When a workflow needs different models, human approval gates, parameterized inputs,
linked deploys, or human-only pull requests, add a pipeline built from one of these recipes.

Each recipe in [`examples/pipelines/`](../examples/pipelines/) is written as YAML, to show every
field at once. `go test ./examples/...` checks that each one loads.

## Adding a recipe

As an admin, open **Settings → Pipelines and agents**, click **New pipeline**, and pick the
recipe under **Start from a recipe**. The editor opens with the recipe filled in, and adds the
agents the recipe comes with that your factory does not have yet, such as `spec`. Look it over
in the editor's **Preview**, rename it if you like, and click **Create pipeline**. The pipeline
is ready for the next job; no restart or reload is needed.

You can also **Duplicate** a pipeline that is close, or start from **Blank**.

To add one from a script, send it to `POST /api/v1/pipelines` as JSON with the same keys. See
[Run API](run-api.md#pipelines-agents-scripts-and-prompts). The API takes the full forms only:
`on_merge` is a list, and `gate` and `trigger` are objects.

See [Pipelines and agents](factory.md) for what each field means and the rules, and
[Merge policies](merge-policies.md) for tuning `.machinist/merge-policy.md`.

## Recipe gallery

| Recipe | Best for | Features used | Also needs |
| --- | --- | --- | --- |
| [`cross-model-review.yaml`](../examples/pipelines/cross-model-review.yaml) | Catching blind spots with a second model family | `extends: default`, `after`, step `harness` / `model` and `run` override | Nothing (requires `codex` or `agy` on runners) |
| [`spec-and-build.yaml`](../examples/pipelines/spec-and-build.yaml) | Larger features where a person signs off on the plan first | `extends: default`, `before`, gate with `details` and `timeout` | A `spec` agent, from [`agents/spec.md`](../examples/pipelines/agents/spec.md) |
| [`ship-and-deploy.yaml`](../examples/pipelines/ship-and-deploy.yaml) | Automatically deploying once a PR merges | `extends: default`, `on_merge` with `vars` | The [`staged-deploy.yaml`](../examples/pipelines/staged-deploy.yaml) pipeline |
| [`staged-deploy.yaml`](../examples/pipelines/staged-deploy.yaml) | Staged rollouts with isolated deploy credentials | `runs_on: [deploy]`, `inputs`, `MACHINIST_MERGE_SHA`, gate | Your `deploy.sh` and `smoke-test.sh` scripts |
| [`release-cut.yaml`](../examples/pipelines/release-cut.yaml) | Parameterized release cuts with downstream handoff | Required & optional `inputs`, gate, trigger step | The [`staged-deploy.yaml`](../examples/pipelines/staged-deploy.yaml) pipeline |
| [`pr-only-observe.yaml`](../examples/pipelines/pr-only-observe.yaml) | High-sensitivity repos or trial runs that never auto-merge | `extends: default`, step `run` override (`MACHINIST_AUTO_MERGE=false`) | Nothing |
| [`review-until-accepted.yaml`](../examples/pipelines/review-until-accepted.yaml) | Changes that should pass a fresh review before a pull request opens | `extends: default`, `loop`, step outputs, `if`, gate, `budget` | Nothing |
| [`plan-to-issues.yaml`](../examples/pipelines/plan-to-issues.yaml) | Goals too large for one pull request | `inputs`, `loop` with a gate, `keep`, agent `tools`, `machinist file-issues`, issue templates | A `planner` agent, from [`agents/planner.md`](../examples/pipelines/agents/planner.md), and [GitHub Issues](github-issues.md) or [Azure Boards](azure-devops.md#azure-boards) set up to start jobs |

## Plan, then file issues

**Files:** [`examples/pipelines/plan-to-issues.yaml`](../examples/pipelines/plan-to-issues.yaml) and
[`agents/planner.md`](../examples/pipelines/agents/planner.md)

Turns a goal too large for one pull request into small GitHub issues that Machinist then
works one by one. On an Azure DevOps repository, the tasks become Azure Boards work items
instead, linked as predecessors: see [Plans on Azure Boards](azure-devops.md#plans). The job
itself changes no code:

1. `checkout` clones the repository so the planner can read it.
2. The `batches` [loop](factory.md#loops) approves and files the plan a batch at a time, so the
   first tasks start long before the last are written, and you read about `batch_size` tasks
   (the input, default 20) at a time. Each time round:
   1. `next-batch` runs `machinist plan-batch`, which chooses the tasks after those already
      filed and writes the planner's brief, `batch.md`. It grows a batch past `batch_size` when
      the tasks left would not otherwise fit in the loop's ten rounds.
   2. `plan` runs the `planner` agent, which may only read files and write its plan. The first
      time it writes `plan.md`: the whole goal in one plan, up to 300 tasks, with the first batch
      written in full, each one small pull request with the whole prompt for the agent that
      will do it, and every later task outlined in a sentence or two. Each later time it writes
      the next batch in full to `batch-plan.md`, and may revise the outline after it, keeping the
      whole plan within 300 tasks, as its brief says. Because the
      whole backlog is one plan, any task can wait on any earlier one.
   3. `plan-summary` runs `machinist plan-summary --batch`, which puts `batch-plan.md` into
      `plan.md`, checks that the plan will file, so a malformed plan fails here rather than after
      you approve it, and writes `plan-summary.md` for the gate: the plan's introduction, this
      batch's tasks in full, and the later tasks by title. A later batch that changes a task
      already filed fails here too, and so do a later batch that takes the plan past 300 tasks and
      a later batch with no `batch-plan.md`. A job that failed at `plan-summary` goes on with
      **Retry round N**, which plans the batch again: retrying from `plan-summary` itself would
      find no `batch-plan.md`, since the pipeline does not keep it.
   4. `approve-plan` pauses the job. Read the batch in the job's **Gate** panel and approve it,
      or deny it and start again with a clearer goal. With [teams](teams.md#plans) on, a task
      may name another team on a `Team:` line, and the gate waits for a person of each team the
      batch's tasks are for, or an admin.
   5. `file-issues` runs `machinist file-issues --batch`, which files the batch's tasks as
      issues in the job's repository, in order, with the step's own GitHub token. Each issue says
      which issues block it, earlier batches' included, and is linked to them as GitHub's
      "blocked by" relation where the repository has issue dependencies. A task whose title an
      open issue already has keeps that issue, so running it again files nothing twice. The
      job's result is a checklist of every batch's issues, which Machinist posts on the GitHub
      issue the job came from, and each issue says it is part of that one. Its `remaining`
      output is how many tasks are left, and the loop ends at none.

   The pipeline keeps `plan.md`, `batch.json` (the batch being approved), `filed-issues.json`
   (each batch's issues) and `issue-template.md` across each gate. Set `batch_size` to 100 to
   read and approve the whole plan at once.

A batch's issues start once the job reaches its next gate, or ends: while the planner writes
the next batch, the last one waits.

Machinist then works the issues in order, with no labeling from you. The step hands the
issues it filed to Machinist as its `filed_issues` output (spread over `filed_issues_2` and
on when the list is longer than one output holds), and on each poll the GitHub
Issues source starts every issue whose blockers have all closed: the unblocked ones at once,
then each blocked one as the pull requests it waits on merge. Issues with no blockers between
them run side by side. Each runs the pipeline its `pipeline:<name>` label names, or
`github_issues.pipeline`, belongs to the person whose plan filed it (with teams on, to the
person who approved for its task's team), and counts against
`max_jobs_per_hour`. Starting it adds the trigger label, as for any job, so the issue shows
Machinist has it.

A task can also wait on issues or work items from outside the plan, such as another plan's
foundations, with a `Waits on: #16674, #16679` line under its `Blocked by:` line. Its issue says
so, is linked to them as predecessors on Azure Boards, and starts only once they are done, as it
does for the plan's own.

A closed issue counts as done, whoever closed it: close one to skip it, and a blocked issue
closed before its turn never starts. A job that fails leaves its issue open, so the issues
waiting on it wait until you finish or close it. An issue you hand to Machinist yourself
before its turn keeps that job.

This needs no change to `github_issues.allowed_users`: a person approved the plan at its
gate, so its issues start without a label from an allowed user. Machinist only takes the
list from a step that runs no agent, in a job whose gate a person approved, and only for a
repository the GitHub Issues source watches. A plan filed in any other repository waits
until it is added to `github_issues`.

Start it from a GitHub issue that states the goal, with the `pipeline:plan-to-issues` label
alongside the trigger label, or from **New job** with the pipeline `plan-to-issues`. The
token needs permission to write issues, which the GitHub App's **Issues: Read and write**
gives.

### Following an issue template

To file the issues from a template, set the `template` input to its name, such as `feature`
or `bug_report.yml`. A name is the repository's own template of that file name in
`.github/ISSUE_TEMPLATE`, with or without the extension, or else Machinist's shared prompt
`prompts/<name>.md`. So you can keep one template for every repository in Machinist, and a
repository with its own template of that name still uses its own. `prompts/<name>` names only
the shared prompt, and any other path is a file in the repository.

To keep a template in Machinist, add a prompt in **Settings → Pipelines and agents →
Prompts**, such as `feature`, in the form of a GitHub Markdown issue template: optional front
matter with `title`, `labels` and `assignees`, then the sections to fill in:

```markdown
---
title: "[Feature]: "
labels: enhancement
---

## Summary

<!-- What should change, and why? -->

## Acceptance criteria

<!-- How we know it is done. -->
```

The prompt lists each pipeline whose input names it under **Used by**, and cannot be deleted
or renamed while one does. Then:

- An `issue-template` step runs `machinist issue-template`, which writes the template's body
  to `issue-template.md` in the control directory. An issue form's fields become the
  `### <label>` sections GitHub files a form as, with each field's description as a comment.
- The planner writes each task in those sections, so the plan you approve already reads like
  the issues it files. `machinist plan-summary` fails, before the gate, when a task it would
  have you approve (the batch's, or every task without batches) leaves out one of the
  template's headings, and names the tasks and headings.
- `machinist file-issues --template` files each issue with the template's `title` prefix,
  `labels` and `assignees`. It logs each task that leaves out one of the template's sections,
  and leaves your trigger label off even if the template carries it, so blocked tasks do not
  start early. If your trigger label (`github_issues.label`) is not `machinist`, pass it as
  `--label` in the `file-issues` step.

A template's other settings, such as an issue form's required fields, are checked only by
GitHub's web form, not by the API that files the issues.

## Cross-model review

**File:** [`examples/pipelines/cross-model-review.yaml`](../examples/pipelines/cross-model-review.yaml)

Extends the single-agent `default` pipeline, inserts `review` (running the shipped `review.sh`
on a second model family: harness `codex`, model `gpt-5-codex`) and `revise` (`revise.sh`)
after `implement`, and changes the base `merge` step to `machinist merge --require-gate` so
`review.json` is enforced, without duplicating any scripts or agent prompts.

To review with Google Antigravity instead of Codex, set the `review` step's harness to `agy` and
its model to `gemini-4-neon-high`. See
[Extending pipelines and overriding harness or model](factory.md#extending-pipelines-and-overriding-harness-or-model).

## Spec with approval gate

**Files:** [`examples/pipelines/spec-and-build.yaml`](../examples/pipelines/spec-and-build.yaml) and
[`examples/pipelines/agents/spec.md`](../examples/pipelines/agents/spec.md)

Extends `default` and places two steps, in order, before `implement`, so they run before any
code is written:

1. `spec` runs the `spec` agent to write `$MACHINIST_DIR/spec.md`. Create the agent first, with
   the harness and prompt from `agents/spec.md`.
2. `approve-spec` checkpoints the workspace, frees the runner slot, and moves the job to
   `Waiting` (in the Board's **Review** column with a `Gate` badge).

A reviewer reads `spec.md` in the job's **Gate** panel and clicks **Approve** (or calls
`POST /machinist/jobs/{id}/approve`) to resume at `implement`, or **Deny** to cancel. Time spent
waiting never consumes the pipeline's `timeout`, and a 72h wait on the gate also makes the
pipeline safe for scheduled automations. See [Approval gates](factory.md#approval-gates).

## `on_merge` staged deploy with `runs_on`

**Files:** [`examples/pipelines/ship-and-deploy.yaml`](../examples/pipelines/ship-and-deploy.yaml)
and [`examples/pipelines/staged-deploy.yaml`](../examples/pipelines/staged-deploy.yaml)

Splits coding and deployment across two pipelines for credential isolation. Add `staged-deploy`
first, since `ship-and-deploy` starts it:

- `ship-and-deploy` extends `default` and starts `staged-deploy` on merge, with `environment`
  set to `staging`. Once the pull request merges (auto-merged or merged by a person), Machinist
  idempotently starts a linked `staged-deploy` child job with `MACHINIST_PARENT_JOB_ID` and
  `MACHINIST_MERGE_SHA` set.
- `staged-deploy` sets runner labels to `deploy`, so only dedicated deploy runners holding
  deployment credentials can claim it. It checks out `${MACHINIST_MERGE_SHA:-origin/HEAD}`,
  deploys and smoke-tests `$MACHINIST_INPUT_ENVIRONMENT`, pauses at `approve-production` showing
  `smoke.md`, and promotes that exact pinned commit to production once approved.

Because `staged-deploy` only declares an optional `environment` input (default `staging`), it
can also be run standalone from **New job**, the [run API](run-api.md), or an automation. See
[Triggers and `on_merge`](factory.md#triggers-and-on_merge).

## Parameterized `inputs` workflow with `trigger`

**Files:** [`examples/pipelines/release-cut.yaml`](../examples/pipelines/release-cut.yaml) and
[`examples/pipelines/staged-deploy.yaml`](../examples/pipelines/staged-deploy.yaml)

Shows how to parameterize a pipeline with both required and optional inputs and chain a
mid-pipeline trigger step:

- `release_tag` has no default, making it **required** (callers must supply it in **New job**,
  `vars` in `POST /machinist/run`, MCP `run_job`, or an automation's `vars`; omitting it returns
  `400`).
- `environment` defaults to `staging`.
- Steps read inputs as `$MACHINIST_INPUT_RELEASE_TAG` and `$MACHINIST_INPUT_ENVIRONMENT`.
- After `approve-release` passes, the `start-deploy` trigger step starts `staged-deploy`,
  forwarding matching parent inputs (`environment`) without needing network access from the
  runner sandbox.

> [!NOTE]
> A pipeline that declares required inputs (inputs with no default) cannot be the default
> pipeline or the one `linear.pipeline` or `github_issues.pipeline` names, because issue trackers
> cannot prompt for custom inputs.

See [Pipeline inputs](factory.md#pipeline-inputs).

## PR-only / observe workflow

**File:** [`examples/pipelines/pr-only-observe.yaml`](../examples/pipelines/pr-only-observe.yaml)

Extends `default` and changes the base `merge` step's command to
`MACHINIST_AUTO_MERGE=false machinist merge --without-review --require-gate`. Even when
`github.auto_merge: true` is enabled globally in `config.yaml`, jobs on this pipeline:

1. Run `implement`, `publish`, and `merge-gate` as usual.
2. Post the merge-gate judgment comment and outcome label (`merge-gate:observe`,
   `merge-gate:human-review`, or `merge-gate:tripwire`) on the pull request.
3. Always leave the pull request open in **Review** (`Needs you`) for a person to merge.

Use this recipe for sensitive repositories, new team rollouts, or when you want observe mode
per job instead of turning off `github.auto_merge` globally. If you do not want merge-gate
evaluation or comments at all, define a pipeline whose steps end at `publish`.

## Review until accepted

**File:** [`examples/pipelines/review-until-accepted.yaml`](../examples/pipelines/review-until-accepted.yaml)

Extends `default` with a [loop](factory.md#loops) after `implement`. Each time round, the
`revise` agent fixes what the last review found (skipped the first time, when there is no
review yet), and a fresh `review` writes its verdict as the step's `verdict` output. The loop
ends once the verdict is anything but `revision_needed`, at most three times; if the reviewer
still wants changes after the third, the job fails before a pull request opens. A reviewer
that answers `human_decision_needed` pauses the job at the `decide` gate. A `budget` of $15
caps what the agents spend.

It uses the `review` and `revise` agents every factory starts with, so it needs nothing else.
Open it in the editor's **Preview** and set `review`'s `verdict` output for each time round to
see which way a job goes.
