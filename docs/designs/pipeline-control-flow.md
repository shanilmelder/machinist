# Pipeline control flow

* **Status:** All six stages implemented
* **Date:** 2026-12-10
* **Baseline:** `main` at `0024a87`

## Summary

A pipeline is a straight list of steps. Real workflows need more than that, and today they
build it out of shell: the `orchestrated` pipeline uses `.skip` files to skip steps, a `STOP`
file checked by every script to end early, `|| status=$?` to keep going after a failing check,
background jobs to run reviewers side by side, and a fixed fix → rereview → final-fix chain
where a loop belongs.

This design makes those patterns part of the pipeline itself, in stages, while keeping what
makes Machinist simple and safe: one run is one workspace on one runner, the runner decides
what runs next, and the control plane never runs a step.

## Goals

* Let users build workflows that choose, skip, repeat and run steps side by side without
  writing shell plumbing for it.
* Keep every pipeline that exists today valid and unchanged in behaviour.
* Check every new field when a pipeline is saved, as triggers and gates are checked now.
* Work the same on local, Docker and Kubernetes runners.

## Non-goals

* A general workflow engine (Temporal or similar), or runs that span runners.
* Expressions that run code. Conditions only compare values.
* Changing how gates, triggers, checkpoints or leases work.

## Stages

| Stage | Adds | Replaces in `orchestrated` |
| --- | --- | --- |
| **1** | Step outputs, `if:` conditions, early stop, `continue_on_error` | `orch/mode`, `.skip` files, `STOP`, `orch-check.sh`'s own error handling |
| 2 | Agent task files and hidden paths (`task:`, `hide:`) | `briefed.sh`, `run_agent`, the sparse-checkout trick |
| 3 | Parallel groups | Background jobs in `orch-review.sh` |
| 4 | Bounded loops, with a token or cost budget per job | The fixed fix → rereview → final-fix chain |
| 5 | Graph view, version history and dry run in the editor | — |
| 6 | Reusable step groups (`uses:`) and a recipe gallery | Copying steps between pipelines |

The rest of this document specifies stage 1. Later stages get their own sections when they
start.

## Stage 1

### Pipeline syntax

```yaml
steps:
  - name: plan
    agent: planner              # writes "mode=small" to $MACHINIST_OUTPUT

  - name: spec
    if: steps.plan.outputs.mode == 'full'
    agent: spec-writer

  - name: test
    continue_on_error: true     # a failure is recorded, and the run goes on
    run: go test ./...

  - name: fix
    if: steps.test.outcome == 'failure'
    agent: implement
```

Two new step fields:

* `if`: a condition. When it is false the step does not run, and it shows as skipped with
  the reason "condition was false". Allowed on every kind of step: `run`, `agent`, `gate` and
  `trigger`. A gate whose condition is false does not pause the job, and a trigger whose
  condition is false starts nothing.
* `continue_on_error`: `true` on a `run` or `agent` step. When the step fails or times out,
  the step is recorded as failed, its outcome is `failure`, and the run goes on. A cancelled
  run still stops.

In a pipeline that `extends` another, a step that changes a base step by name can set or
replace `if` and `continue_on_error`. `if: ""` clears an inherited condition.

### Step outputs

Every `run` and `agent` step gets `MACHINIST_OUTPUT`, the path of an empty file. The step
appends `name=value` lines to it, the way GitHub Actions' `GITHUB_OUTPUT` works:

```sh
echo "mode=small" >> "$MACHINIST_OUTPUT"
```

Rules, checked by the runner after the step ends:

* Names match `^[a-z][a-z0-9_]*$`. Values are one line of valid UTF-8, at most 1 KiB.
* At most 32 outputs per step, and the file at most 64 KiB. The last value for a name wins.
* A malformed file fails the step, with the line that is wrong, so mistakes are not silent.

Outputs are read even when the step fails, so a `continue_on_error` step can say why.

### Early stop

Every `run` and `agent` step also gets `MACHINIST_STOP`, the path of a file that does not
exist. A step that writes a reason to it and succeeds ends the run successfully there:

```sh
echo "The request needs a product decision; questions are in result.md." > "$MACHINIST_STOP"
```

Every later step is skipped with the reason "stopped by <step>". The run's report is
`result.md` when the step wrote one, and the stop reason otherwise. The job then follows the
usual rules: with no pull request it is done, and with an open one it waits in review.

### Conditions

A small expression language. It compares strings and combines the comparisons; it calls
nothing and reads nothing but the run's own state.

```
expression := or
or         := and ( "||" and )*
and        := not ( "&&" not )*
not        := "!" not | compare
compare    := value ( ( "==" | "!=" ) value )?
value      := "(" expression ")" | string | "true" | "false" | reference
string     := '...'                       (single quotes; '' is a quote inside one)
reference  := steps.<step>.outputs.<name>
            | steps.<step>.outcome        (success, failure or skipped)
            | inputs.<name>
```

* Every value is a string. `true` and `false` are the strings `"true"` and `"false"`.
* An output that was not set, or a step that has not run, reads as the empty string.
* A value standing alone (not compared) is true unless it is empty or `"false"`.
* Comparisons are exact and case-sensitive.

When a pipeline is saved, after `extends` is expanded, every condition is parsed, every
`steps.<step>` must name a step **earlier** in the pipeline, and every `inputs.<name>` must
be an input the pipeline declares. A condition is at most 1 KiB.

### Run state and resuming

The runner keeps each step's outcome and outputs in `$MACHINIST_DIR/steps.json`:

```json
{"steps": {"plan": {"outcome": "success", "outputs": {"mode": "small"}}}}
```

Steps may read it, for example with `jq`. It is one of the control files saved in a
checkpoint, so a job that resumes after a gate or from a failed step still sees the outputs
and outcomes of the steps before it.

Each step's outputs are also sent to the control plane in its stage result and shown on the
job page under the step.

### Stage results

`protocol.StageResult` gains `Outputs map[string]string` and two new outcomes:

| State | Outcome | Meaning |
| --- | --- | --- |
| `skipped` | `condition_false` | The step's `if` was false |
| `skipped` | `stopped` | An earlier step wrote `MACHINIST_STOP` |
| `failed` / `timed_out` | `continued` | The step failed, and `continue_on_error` let the run go on |

`FailedStep` and the job's failure message only consider a step that ended the run, so a
`continued` failure never fails the job.

### Older runners

A runner from before this change would ignore `if` and `continue_on_error` and run every
step. To stop that, a runner now lists the features it supports in its poll
(`features: ["control-flow"]`), and the control plane gives a run whose pipeline uses
`if` or `continue_on_error` only to a runner that lists `control-flow`. Outputs and
`MACHINIST_STOP` are written by a step's own commands, so they cannot be seen on save; on an
older runner the variables are simply unset. Settings
already warns about pipelines that no online runner can take.

A Docker or Kubernetes runner runs steps with the `machinist` inside its image. The runner
reports its own features, so keep the image on the same release as the runner, as now.

### Editor

Each `run` or `agent` step in the pipeline editor gets **Run only if** (a condition) and
**Keep going if it fails**. Gate and trigger steps get **Run only if**. Errors in a condition
are shown on save, from the same check the control plane runs.

### Tests

* `internal/flow`: parsing, evaluation, error positions, and reference checks.
* `internal/factory`: the new fields, `extends` overrides, and every save-time error.
* `internal/runner`: conditions, outputs, stop, `continue_on_error`, `steps.json` across a
  checkpoint and resume.
* `internal/engine`: a run is only assigned to a runner with `control-flow` when it needs it.
* Web: the editor round-trips the new fields.

## Where stage 1 landed

Branch `feature/pipeline-control-flow`.

| Area | Files |
| --- | --- |
| Conditions and outputs | `internal/flow/` (parser, evaluator, `ParseOutputs`) |
| Runner | `internal/runner/flow.go`, the step loop in `RunSteps` (`workspace.go`), `Step.If` and `Step.ContinueOnError` (`request.go`) |
| Pipelines | `if` and `continue_on_error` in `parsePreset`, the `extends` merge and `validateConditions` (`internal/factory/factory.go`), `StepSpec` (`spec.go`) |
| Wire and storage | `StageResult.Outputs` and `.Detail`, new outcomes, `PollRequest.Features`, `StepsFile` (`internal/protocol`); `run_stages.outputs` and `.detail` (SQLite and PostgreSQL v16) |
| Assignment | `Engine.Assign` takes the runner's features (`internal/engine/engine.go`) |
| Web | Editor fields (`pipeline-editor.js`, `pipeline-editor-page.jsx`), job page outcomes and outputs (`job-page.jsx`, `step-log.js`), step inspector (`settings-pages.jsx`) |

Two test failures are known on this machine and also fail on `main`: `TestConformance/docker`
(git `safe.directory` when tests run as root in a container) and `TestAllDocLinksResolve`
when the git-ignored local `graft/` index is present.

## Stage 2

### Pipeline syntax

```yaml
steps:
  - name: implement
    agent: implementor
    task: orch/briefs/implement.md      # the agent's whole task, instead of the job's prompt
    hide: [.machinist/orchestrator]     # out of the working tree while the step runs
```

* `task`: on an `agent` step, a file in `$MACHINIST_DIR` that the agent works on instead of
  the job's prompt. The step runs `machinist agent <name> --task-file "$MACHINIST_DIR/<task>"`,
  which fails the step when the file is missing or empty, so a step that should have written
  the task cannot run an agent on nothing. The path is relative: segments of letters, digits,
  `.`, `_` and `-`, separated by `/`, with no `..`, at most 256 bytes.
* `hide`: on a `run` or `agent` step, paths in the repository that are taken out of the working
  tree while the step runs and put back after it, whether it passed or not. Paths are relative
  to the workspace, use the same characters as `task`, and at most 16 are allowed.

In a pipeline that `extends` another, a step that changes a base step can set `task` and
`hide`; `task: ""` and `hide: []` clear the base step's. Changing a base agent step into a
`run` step drops its task.

### How hiding works

The runner hides paths with git's sparse checkout, as `orch-lib.sh` did by hand:

1. The workspace must be a git checkout, so `hide` only works after `checkout`.
2. A path with changes that are not committed fails the step before it starts, since a sparse
   checkout would leave those files in place, or lose them.
3. `git sparse-checkout set --no-cone '/*' '!/<path>' ...` removes the files without staging
   their deletion, so a step's `git add -A` cannot delete them.
4. After the step, `git sparse-checkout disable` puts them back. If that fails, the step fails.

A workspace that already uses a sparse checkout cannot hide paths, and the step fails saying
so. Hiding keeps files from an agent that reads the working tree; it is not a sandbox, and a
step can still read them from git history.

### Older runners

A runner that supports both lists `task-and-hide` in its features. A pipeline that uses
`task` or `hide` goes only to such a runner: an older one would give the agent the whole job
and hide nothing.

### Where stage 2 landed

`internal/runner/hide.go` (sparse checkout and restore, called around each command step in
`RunSteps`); `task` and `hide` in `parsePreset`, the `extends` merge and resolution
(`internal/factory/factory.go`, `spec.go`); `Step.RequiredFeatures` and
`Preset.RequiredFeatures` replace `UsesControlFlow`, and `protocol.Features` is what a runner
advertises; the editor's **Task file** and **Hide while it runs** fields.

## Stage 3

### Pipeline syntax

```yaml
steps:
  - name: review
    hide: [.machinist/orchestrator]   # hidden from every branch
    parallel:
      - name: blind
        agent: reviewer
        task: orch/briefs/blind.md
      - name: edge
        agent: edge-reviewer
        continue_on_error: true
      - name: gap
        run: orch-gap.sh
        if: inputs.depth == 'full'

  - name: triage
    if: steps.review.outcome == 'success' || steps.edge.outcome == 'failure'
    agent: orchestrator
```

A **group** is a step with `parallel`: 2 to 8 **branches** that run at the same time, in the
same workspace, on the same runner. A group has a `name` and may have `if` and `hide`. It has
none of the other fields.

A branch is an `agent` or `run` step. It may have `task`, `if`, `continue_on_error`,
`timeout`, `idle_timeout`, `harness` and `model`. It cannot be a gate or a trigger, cannot
hide paths (hiding changes the one working tree every branch shares; hide on the group), and
cannot hold another group. Branch names are unique across the whole pipeline.

### How a group runs

1. If the group's `if` is false, it and all its branches are skipped.
2. The group's `hide` paths are hidden once, around the whole group.
3. Each branch's `if` is read, against the steps before the group: a branch cannot read a
   sibling, which may not have finished. Branches whose condition holds start together.
4. Each branch has its own `MACHINIST_OUTPUT`, `MACHINIST_STOP` and usage file, and every event
   it logs carries its name, so its output, outputs, tokens and cost are its own.
5. A branch that fails without `continue_on_error` stops the others (they are cancelled and
   say why), and the run fails at the group. Otherwise the group waits for every branch.
6. A branch that succeeds after writing `MACHINIST_STOP` stops the run once the group ends.

Branches share the working tree. They should not edit the same files, and only one should
write `result.md`. Running agents side by side is for work that reads, such as reviews; work
that writes belongs in steps that run in turn.

### State and results

`steps.json` and conditions after the group see each branch as a step, with its outcome and
outputs, and the group itself with an outcome: `failure` if any branch failed (even one that
went on), `skipped` if every branch was, and `success` otherwise. A group has no outputs.

The run's stages list the group (kind `group`), then each branch, with `group` set to the
group's name. A run that fails in a branch reports the group as its failed step, so a retry
resumes from the group and runs every branch again.

### Older runners

A runner lists `parallel` in its features. A pipeline with a group goes only to such a runner.

### Editor

The editor has a **Parallel** kind, whose branches are edited like steps, with the kinds a
branch can be. In a pipeline that `extends` another, a group replaces the base step of its
name whole, branches and all; changing one branch of a base group is not supported.

### Where stage 3 landed

`runGroup` and `runCommand` in `internal/runner/workspace.go` (each branch's files live in
`$MACHINIST_DIR/branches/<name>/`, and `MACHINIST_USAGE` points `machinist agent` at its usage
file); events carry `step` and `group` (`eventLog.forStep`, `forBranch`); `parseStep` and
`parseGroup` in `internal/factory/factory.go`; `runner.Flatten` and `runner.FindStep` for code
that must see branches; `StageResult.Group` and `run_stages.stage_group`; the job page's
`Pipeline` draws a group as one box, and `steps()` in `step-log.js` splits output by the
event's step.

## Stage 4

### Pipeline syntax

```yaml
budget:
  cost: 5.00            # dollars a run may spend on agents
  tokens: 2000000

steps:
  - name: implement
    agent: implement

  - name: polish
    loop:
      max: 3                                              # at most 3 times
      until: steps.rereview.outputs.verdict == 'accepted'  # read after each time
      steps:
        - name: fix
          if: steps.rereview.outputs.verdict != 'accepted'
          agent: implement
          task: briefs/fix.md
        - name: check
          run: check.sh
          continue_on_error: true
        - name: rereview
          agent: verifier
    continue_on_error: true    # running out of tries does not fail the job

  - name: publish
    if: steps.polish.outcome == 'success'
    agent: publish
```

### Loops

A **loop** is a step with `loop`. Its `steps` run in order, then `until` is read; while it is
false, and fewer than `max` times have run, the steps run again. `max` is 1 to 10 and required;
`until` is a condition, also required. The steps run at least once; put `if` on the loop to
skip it.

* A loop has a `name`, and may have `if` and `continue_on_error`. A loop that runs `max`
  times without `until` holding **fails**: the run fails at the loop, unless the loop has
  `continue_on_error`, which lets the run go on with the loop's outcome `failure`.
* A loop's steps are `agent` or `run` steps, with every field such a step can have. They cannot
  be gates, triggers, groups or loops. Their names are unique across the pipeline.
* A step in the loop that fails without `continue_on_error` fails the loop and the run.
* Conditions: a loop step's `if`, and `until`, can read the steps before the loop and any step
  of the loop. A step of the loop reads the latest values: in the second time round, `fix`
  reads what `rereview` wrote the first time. `steps.<loop>.outputs.iteration` is how many
  times the loop has started, from 1. After the loop, its steps read as they ended.
* Each step of the loop gets `MACHINIST_ITERATION`, from 1.
* `MACHINIST_STOP` from a loop step ends the loop and the run, as anywhere.
* The loop records outcome `success` when `until` held, `failure` otherwise, and the output
  `iteration`.

The run's stages list the loop (kind `loop`), then its steps each time round, with `group` set
to the loop's name and `iteration` to the time, from 1. Events a loop step logs carry the same
`group` and `iteration`. A run that fails in a loop reports the loop as its failed step, and a
retry runs the loop again from its first time.

### Budget

`budget` sets what one run may spend on agents: `cost` in dollars, `tokens`, or both. The
runner adds up what each step reports. Before it starts a step, a loop step, or a group, it
checks the total, and a run that has reached its budget fails there, saying what it spent.
A step that is running is never cut short, so a run can end a little over its budget. A harness
that reports no cost counts only its tokens. A retry starts with the whole budget again.

A pipeline that `extends` another inherits its budget, and can change either field.

### Older runners

A runner lists `loops` when it runs loops and keeps budgets. A pipeline with a loop or a budget
goes only to such a runner.

### Editor

The editor has a **Loop** step kind with **At most** and **Until** fields and a list of its
steps, and the pipeline settings have **Budget** fields.

### Where stage 4 landed

`runLoop` in `internal/runner/workspace.go`, which keeps the run's stages per step
(`stages [][]protocol.StageResult`) since a loop adds its own as it goes, and `overBudget`
there; `runner.Loop`, `runner.Budget` and `Step.Body` (`request.go`); `parseLoop`, the `budget`
fields and `stepPlace` in `internal/factory/factory.go`; `StageResult.Iteration`,
`run_stages.iteration` and events' `iteration`; `stepKey` in `step-log.js`, which tells a loop
step's times round apart; the editor's `InnerStepsEditor`, shared by groups and loops.

## Stage 5

### Preview and dry run

The editor's preview is one panel: the graph and the dry run share it, since a graph of a
pipeline is most useful when it shows which way a job would go. The control plane does both.
`POST /api/v1/pipelines/dry-run` builds the factory with the unsaved spec in place of the saved
one, exactly as saving would check it, so a pipeline that `extends` another shows whole and an
invalid one says why. `runner.DryRun` then walks the resolved steps with the same rules as
`RunSteps`: conditions read the same `flow.State`, a group's branches read the state from before
it, a failing branch stops the others, and a loop goes round until `until` holds or it runs out.
Nothing runs: a scenario supposes each step's outcome, outputs and stop, by name or `name#2` for
one time round. A gate is approved unless the scenario denies it. Timeouts, budgets and hidden
paths are not simulated.

The answer carries the resolved pipeline for the graph, and what a runner needs: harnesses and
labels, checked against the runners online now, and the runner features the pipeline uses.
Runners do not report their features to the store, so the preview names them rather than
checking them.

### Versions

`factory_item_versions` keeps each saved body of every factory item, keyed by kind, name and
version, the last 50 of each. `WriteFactory` copies an item in as it saves it, and drops an
item's versions when it deletes the item, so a pipeline made again under the name starts
fresh. A rename is a delete and a put, so it starts a new history too. Restoring is client
side: the editor loads an old spec into the form, and saving it is an ordinary save, checked
and versioned like any other.

### Where stage 5 landed

`internal/runner/dryrun.go`; `internal/controlplane/pipeline_dryrun_http.go`; the versions table
and `FactoryVersions` in `internal/tickets/factory.go` (PostgreSQL migration 17); the history
handlers in `factory_http.go`; `pipeline-preview.js` and `pipeline-preview.jsx` in the web app.

## Stage 6

### Blocks

A block is a factory item, like an agent: `description` and `steps`, stored as kind `block` and
read from `blocks/*.yaml` in a factory folder. A pipeline step `uses: <block>` is laid out into
the block's steps when the factory is built (`expandBlocks`), before the pipeline is parsed, so
everything after that (extends, checks, the engine, runners, the job page) sees ordinary steps.
No runner changes, and no runner feature, are needed.

The block's steps are renamed `<using step>-<block step>`, and their conditions and `until`
with them (`flow.RenameSteps`, which rewrites step names in a condition's references and
leaves the rest as written). Renaming lets one block be used twice. The using step's `if` is
joined to each step's own as `(using) && (own)`; it can only read steps before the block,
which do not change while the block runs, so this is the same as skipping the block whole.
`before` or `after` on the using step goes on each block step; steps placed at the same base
step keep their order.

A block's conditions read only its own steps and the job's inputs. That keeps a block's meaning
the same in every pipeline, and lets it be checked alone: `checkBlock` builds its steps as a
pipeline of their own, which declares every input they read, and resolves it beside the real
pipelines, so triggers find their targets. A block cannot use another block, which keeps
expansion one level deep and names short.

Considered and set aside: a block as a runner-side container step, with its own outcome. It
would have needed a new runner feature, stage results and job page drawing for a gain (a
single `steps.<block>.outcome`) that a block's own last step already gives.

### Recipe gallery

The recipes in `examples/pipelines` are embedded in the binary (`factory.Recipes`), with the
agents in `examples/pipelines/agents` that they use. `GET /api/v1/recipes` says, for each, which
of those agents the factory lacks (`adds`) and what it refers to that neither has (`needs`, for
example a pipeline it starts). Picking one in the editor adds its missing agents and fills in
the form; creating the pipeline is an ordinary save. `review-until-accepted` is the first
recipe to use the control flow of stages 1 to 4.

### Where stage 6 landed

`internal/factory/blocks.go` and `recipes.go`; `flow.RenameSteps`; `blocks_http.go` and
`recipes_http.go` in the control plane, and the block kind in `factory_store.go`, whose
`changeSteps` also made agent renames reach branches and loop steps; `block-editor-page.jsx`,
the **Block** step kind and `RecipePicker` in the web app.

## Next

The six stages are done. The `orchestrated` pipeline is still to be rewritten with them: outputs
and `if` replace `orch/mode`, the `.skip` files and `STOP`; `continue_on_error` replaces
`orch-check.sh`'s error handling; `task` and `hide` replace `briefed.sh`, `run_agent` and the
sparse checkout in `orch-lib.sh`; a parallel group replaces `orch-review.sh`; a loop replaces the
fix, rereview and final-fix steps. Its preview is the first check of the rewrite, and its review
and fix loop is a natural first block.
