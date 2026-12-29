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
  default first. **New pipeline** can start from a recipe: see
  [Pipeline recipes](pipelines.md#adding-a-recipe).
- **Blocks:** **New block**, **Edit** and **Delete**: steps to use in many pipelines. See
  [Blocks](#blocks). A block in use cannot be deleted.
- **Agents:** **New agent**, **Edit** and **Delete**. An agent has a name, a harness (`agy`,
  `claude`, `codex` or `pi`), an optional model, a prompt, and optionally the program to run for
  the harness (`command`), if it is not the one on `PATH`. The page shows which steps use it.
- **Scripts and prompts:** **New script**, **New prompt**, **Edit** and **Delete**.

New and Edit on a pipeline open the pipeline editor, a page of its own
(`#/settings/pipelines/new` and `#/settings/pipelines/edit/<name>`). It has:

- The name, a one-sentence description, and the base pipeline it extends.
- **The canvas**, where you build the steps. See [The canvas](#the-canvas).
- **Settings**, closed until you open it: a timeout, a budget, a harness and model for every
  agent in the pipeline, runner labels, **Inputs** (a name and description for each, and
  either **Required** or a default value) and **On merge** (pipelines to start when the job's
  pull request merges, with input values). Its title line says what is set.
- **History:** each saved version of the pipeline. See [Versions](#versions).

### The canvas

The canvas draws the pipeline as boxes joined by arrows, from **Job starts** to **Job ends**. A
job runs the steps along the arrows. A **Parallel** group or a **Loop** is a box with its own
steps inside: a group's side by side, a loop's in turn.

- **Add a step** from the list on the left: **Agent**, **Shell**, **Parallel**, **Loop**,
  **Gate**, **Trigger** or **Block**. Drag it onto an arrow to put it there, into a group or
  loop box to run it there, or anywhere else to place it. Clicking it adds it at the end. The
  **+** on each arrow adds a step there too. A new step has a name, such as `agent-1`.
- **Click a step** to set it up in the panel on the right. It shows what the step needs: the
  agent, the command, the gate's message. Timeouts, the harness and model, **Run only if**,
  **Keep going if it fails**, the task file and hidden paths are under **More options**, which
  says how many are set. Icons on a step show that it has a condition, keeps going, works on a
  task file or hides paths.
- **Wire steps** by dragging from the dot under one step to the dot above another: the second
  then runs straight after the first. A step not wired in is drawn dashed, would not run, and
  keeps the pipeline from saving until you wire it in or delete it. **Disconnect** takes a
  step out of the order and joins its neighbours.
- **Move a step** anywhere by dragging it. **Tidy up** puts every step back in a column. Where
  you put steps is saved with the pipeline, as its `layout`, so it is the same in every
  browser. Moving a step is a change to save; no job reads it.
- **Delete** a selected step or arrow with the Delete key, or **Delete step** in the panel.
  Deleting an arrow disconnects the step it leads to.
- **If** puts a condition in front of a step: drag it onto the arrow into the step, choose it
  from an arrow's **+**, or select the step and click **If**. Write the condition in the panel,
  as in `steps.plan.outputs.mode == 'full'`. A **yes** arrow leads down to the step, and a
  dashed **no** arrow goes past it to the next step, which is what the job does when the
  condition does not hold. It is saved as the step's `if`; **Remove the If** runs the step
  every time. Inside a group or loop, a step's condition is set in its panel instead.
- A step in a group or loop moves with **Earlier** and **Later** (**Left** and **Right** in a
  group), and **Take out of** puts it straight after the box.
- A step with a problem has a red mark, and the panel says what is wrong.

**Simulate** walks the pipeline as a dry run on the canvas. Each step is marked with what it
would do, and the panel says how the job ends; click a step to choose what it does. See
[Previewing a pipeline](#previewing-a-pipeline).

A pipeline that **extends** another is drawn as a job runs it: the base pipeline's steps, each
with a lock, and the pipeline's own steps among them. A base step runs where it is, so it
cannot be moved in the order or deleted; wire your own steps before, after and between them,
and the editor saves each one `after` the base step before it, or `before` the first. Click a
base step and **Change this step** to change some of its settings, such as its If or
model, for this pipeline; it is then marked **changed**, and **Undo change** gives back the
base step as it is. A base group or loop takes no steps of its own unless you replace it, in
the list view.

**List view** shows the steps as a list instead, in order, with the **Preview** under it. It
suits the keyboard. In the list, drag a step by its handle to reorder it, or use the move up
and move down buttons, and a new step in an extending pipeline goes before or after a base
step. The editor remembers which view you used last. Blocks are edited on the same canvas.

The editor lists problems before you save. The control plane checks the whole pipeline again
and refuses one a job could not run, with the reason. If you leave with unsaved changes, it
asks first.

A saved change takes effect at once, for the next job. Jobs already queued or running keep the
steps they started with. Control planes that share a PostgreSQL database pick up each other's
changes within about 5 seconds. No restart or `machinist reload` is needed.

### Previewing a pipeline

**Simulate** on the canvas, and the list view's **Preview**, walk the pipeline as you edit it.
The Preview draws it: each step in order, a group's
branches side by side, a loop's steps in their box with its `until`, and each step's `if` above
it. It also walks the pipeline as a dry run, without saving it or running anything. Every step
succeeds and writes no outputs unless you say otherwise:

- **Select a step** to see why it runs, is skipped or is not reached. Choose whether it
  **Succeeds**, **Fails** or **Stops the run**, and the outputs it writes, one `key=value` a
  line. The editor lists the outputs the pipeline's conditions read. A gate is **Approved** or
  **Denied**.
- **A loop's step** can do something different on one time round: pick **Only round 2** to say
  that the reviewer accepts the second time, for example. The step shows how many times it ran.
- **Inputs** are the job's inputs; empty ones take their defaults.
- **Everything succeeds** clears what you chose.

Under the graph, the preview says how the job ends, and whether a runner online now has the
harnesses and labels it needs. Conditions, groups and loops follow the same rules as a real
run. Timeouts, budgets and hidden paths are not checked.

### Versions

Each save of a pipeline is kept, up to the last 50. The editor's **History** lists them, newest
first, with who saved each and when. **Restore** puts an older version in the editor without
saving it: look it over, then save to make it the current version, or cancel. A renamed
pipeline starts a new history, and a deleted one takes its history with it.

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
rules: [rules]        # optional; shared prompts every agent follows (omit for none)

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
that fails ends its step and the job, and the steps after it are skipped, unless the step has
`continue_on_error`. A step with `if` runs only when its condition holds, and a step can end
the run early. See [Conditions, outputs and early stops](#conditions-outputs-and-early-stops).
A [parallel group](#parallel-groups) runs several steps at once, and a [loop](#loops) runs
steps again until a condition holds. A [budget](#budgets) caps what a run spends on agents.

Each step is a new process. Steps hand work on through files in the workspace.

A step that prints nothing for its `idle_timeout`, 15 minutes unless the step sets one, is
stopped and the job fails saying so. So a hung agent frees its runner slot instead of
holding it until the run's deadline. An agent prints a line for each message and action, and
Claude Code also says once a minute what it is still writing, such as a large file. So only a
single tool call that runs that long stays quiet; give such a step a longer `idle_timeout`.
A step that hits either timeout gets SIGTERM and five seconds to exit cleanly before it is
killed. Usage a harness reported before then is kept; one that reports cost only when it
finishes, such as Claude Code, shows none.

Pipeline and step names are letters, digits, hyphens and underscores. Step names are unique in a
pipeline.

### Conditions, outputs and early stops

A step can choose what runs after it. It writes **outputs**, later steps run only **if** a
condition on them holds, and a step can **stop** the run early:

```yaml
steps:
  - name: plan
    agent: planner            # writes "mode=small" to $MACHINIST_OUTPUT

  - name: spec
    if: steps.plan.outputs.mode == 'full'
    agent: spec-writer

  - name: test
    continue_on_error: true   # a failure is recorded, and the run goes on
    run: go test ./...

  - name: fix
    if: steps.test.outcome == 'failure'
    agent: implement
```

**Outputs.** Every `run` and `agent` step gets `MACHINIST_OUTPUT`, the path of an empty file.
Append `name=value` lines to it, one per output:

```sh
echo "mode=small" >> "$MACHINIST_OUTPUT"
```

Names are lower case letters, digits and underscores, starting with a letter. A value is one
line, at most 1 KiB. A step sets at most 32 outputs, and the last value for a name wins. A
malformed file fails the step. Outputs are kept even when the step fails, and the job page
shows them under the step.

**Holding the pull request.** A step that sets the output `hold_reason` keeps the job's pull
request open for a person, whatever `github.auto_merge` says, and gives the reason:

```sh
echo "hold_reason=Checks failed" >> "$MACHINIST_OUTPUT"
```

Use it when a job goes on after a failure, so a run that succeeded does not look as if all went
well: the reason shows next to the attempt on the job page, and on the job in the list and on
the board while the pull request waits. A step that runs more than once counts as it last ran.
The pull request must be handed over by `machinist merge`. The hold works with every runner that
supports outputs.

**Conditions.** `if` is a condition. When it is false, the step is skipped and the job page
says why. It works on every kind of step: a gate whose condition is false does not pause, and
a trigger whose condition is false starts nothing. A condition reads:

| Value | Is |
| --- | --- |
| `steps.<step>.outputs.<name>` | An output of an earlier step, or empty |
| `steps.<step>.outcome` | `success`, `failure` or `skipped`, or empty for a step that has not run |
| `inputs.<name>` | One of the pipeline's inputs |
| `'text'`, `true`, `false` | A string. Write a quote inside one as `''` |

Compare values with `==` and `!=`, combine with `&&` and `||`, negate with `!`, and group with
parentheses. A value on its own is true unless it is empty or `false`. Comparisons are exact
and case-sensitive. When a pipeline is saved, every condition is checked: each `steps.<step>`
must be an earlier step and each `inputs.<name>` an input the pipeline declares.

**Going on after a failure.** `continue_on_error: true` on a `run` or `agent` step records its
failure or timeout, with outcome `failure`, and goes on to the next step. A cancelled run still
stops. The job page shows the step as a warning rather than a failure.

**Stopping early.** Every `run` and `agent` step also gets `MACHINIST_STOP`. A step that
succeeds after writing a reason to it ends the run there, successfully. The steps after it are
skipped, and the job's result is `result.md` if a step wrote one, or the reason:

```sh
echo "Nothing to review: the change only touches docs." > "$MACHINIST_STOP"
```

A stopped job is done. Use it when there is nothing left to do, not when the job needs a person.

**Asking a person.** When a step cannot go on without a person's answer, such as a product
decision or a story that waits on another, it writes the question to `MACHINIST_ASK`, which
every `run` and `agent` step also gets. The run ends there like a stop. The job does not count
as done, though. It shows as **Needs input** in the Review column, with the question and a box for
the answer. On a job from GitHub issues, Linear or Azure Boards, the question is posted on the
issue or work item too, which moves out of In Progress. A reply in Machinist or on the issue
runs the job again from the start, and the new run sees the answer in the job's log:

```sh
cat > "$MACHINIST_ASK" <<'EOF'
Should this story wait until the Platform foundations skeleton story is merged, or should it
build the skeleton itself?
EOF
```

**Waiting on other work.** When the question is only "this needs other work first", such as a
story whose foundations are not on the base branch yet, the step also writes the issues or work
items it waits on to `MACHINIST_WAIT_ON`, by number:

```sh
printf '#16674\n#16679\n' > "$MACHINIST_WAIT_ON"
cat > "$MACHINIST_ASK" <<'EOF'
This story builds on the Platform foundations skeleton (#16674, #16679), which is not on main yet.
EOF
```

The job still needs input, and its page shows what it waits on and how far along each one is.
On a job from GitHub issues or Azure Boards, Machinist checks them on each poll. Once every one
is done (closed, or, for an issue a plan filed, its pull request merged), it answers the
question itself, saying they are done, and runs the job again from the start, as a person's
reply would. That answer counts against `max_jobs_per_hour`, and is no person's touch.

It does so once for the same issues: if the job asks again, waiting on the same ones, it waits
for a person. A person's answer, or **Run again**, ends the wait. On the job's page a person can
also name what a job waits on when its question did not, change it, or **Stop waiting**, as can
`PUT /machinist/jobs/{id}/waits-on` with `{"waits_on": [16674, 16679]}`; an empty list stops the
wait. Machinist reads each number from what the step wrote (`#16674`, `AB#16674` or `16674`,
separated by commas, spaces or lines) and leaves anything else out; at most 20 count. A step that
writes `MACHINIST_WAIT_ON` without asking anything waits on nothing.

The question is the job's result, even if a step wrote `result.md`, so put what the person
needs to answer it in the question. A job with an open pull request needs input too: the pull
request stays open, and the job ends if a person merges or closes it. PR Steward does not work on
it until the question is answered. The run the answer starts works on the same pull request, which
is watched again afterwards.

**Reading state from a script.** The runner keeps each step's outcome and outputs in
`$MACHINIST_DIR/steps.json`, as `{"steps": {"plan": {"outcome": "success", "outputs":
{"mode": "small"}}}}`. A checkpoint saves it, so a job that resumes after a gate or from a
failed step still sees what the earlier steps wrote. To keep other files in `$MACHINIST_DIR`
too, see [Keeping control files across a resume](#keeping-control-files-across-a-resume).

In a pipeline that `extends` another, a step that changes a base step can set `if` or
`continue_on_error`, and `if: ""` clears the base step's condition.

A pipeline that uses `if` or `continue_on_error` runs only on runners from this release on,
which say so when they poll. An older runner would ignore both and run every step.

### Task files and hidden paths

An agent step can work on a brief an earlier step wrote, instead of the whole job, and a step
can run with some files out of sight:

```yaml
steps:
  - name: plan
    agent: planner              # writes $MACHINIST_DIR/briefs/implement.md
  - name: implement
    agent: implement
    task: briefs/implement.md   # the agent's whole task
    hide: [.machinist/notes]    # gone from the working tree while it runs
```

**`task`** on an `agent` step names a file in `$MACHINIST_DIR`. The agent works on it instead
of the job's prompt: the step runs `machinist agent <name> --task-file "$MACHINIST_DIR/<task>"`.
A missing or empty file fails the step, so an agent never runs on nothing.

**`hide`** on a `run` or `agent` step lists paths in the repository, at most 16. They are taken
out of the working tree with a sparse checkout just before the step and put back just after,
whether it passed or not. Their deletion is never staged, so the step's `git add -A` cannot
delete them. The step fails before it starts when the workspace is not a git checkout, already
uses a sparse checkout, or has changes to a hidden path that are not committed. If the paths
cannot be put back, the run ends there, even with `continue_on_error`. Hiding keeps files out
of an agent's sight; it is not a sandbox, and a step can still read them from git history.

Both are relative paths of letters, digits, `.`, `_` and `-`, separated by `/`, with no `..`.
In a pipeline that `extends` another, `task: ""` and `hide: []` clear the base step's, and
changing a base agent step into a `run` step drops its task.

A pipeline that uses `task` or `hide` runs only on runners from this release on.

### Step prompts

An agent's own prompt says who it is and how it works. What it is for in one step goes on the
step, as **`prompt`**, so one agent can do different jobs in different steps:

```yaml
steps:
  - name: plan
    agent: orchestrator
    prompt: |
      Read the issue and decide how big the change is. Write the plan to orch/plan.md and
      mode=small, full or followup to $MACHINIST_OUTPUT.
  - name: triage
    agent: orchestrator
    prompt: Read the three reviews and decide what to fix. Write the fixes to orch/briefs/fix.md.
```

`machinist agent` adds the step's prompt to the end of the agent's system prompt, under
`## This step`, after the pipeline's [rules](#rules) and the agent's own prompt. The job's prompt,
or the step's `task` file, stays the agent's task. On a `run` step, the prompt goes to every
agent the command runs with `machinist agent`, through `MACHINIST_STEP_PROMPT`. A gate,
trigger, group or loop has no prompt of its own; give it to a group's branches or a loop's
steps.

A step's prompt is at most 32 KiB. In a pipeline that `extends` another, a step's `prompt`
replaces the base step's, and `prompt: ""` clears it. A pipeline that uses `prompt` runs only
on runners from this release on.

In the web app, a step's panel has a **Prompt** box under the agent, with what the agent is
told already a click away. A step with a prompt shows a speech-bubble mark on the canvas.

### Images and services

A job runs in its project's [image](runners.md#project-images). A pipeline can name its own
image instead, and one step can run in another image, beside containers it needs, such as a
database or the backend for end-to-end tests:

```yaml
image: registry.example.com/team/node:22        # the job's image, in place of the project's
steps:
  - name: backend
    run: dotnet test
    image: registry.example.com/team/dotnet:9  # this step alone runs in .NET
  - name: e2e
    run: npm run e2e                            # reaches http://api:8080 and db:5432
    services:
      - name: db
        image: postgres:17
        env: { POSTGRES_PASSWORD: test }
        port: 5432                              # the step waits until it takes connections
      - name: api
        image: registry.example.com/team/dotnet:9
        run: dotnet run --project api --urls http://0.0.0.0:8080
        port: 8080
        ready_timeout: 3m                       # how long to wait for the port; 2m if unset
        workspace: true                         # runs in the job's workspace, read-only
```

**`image`** on an `agent` or `run` step runs that step in a container of its own, from that
image, with the job's workspace, `$MACHINIST_DIR`, home and `/tmp`, the same user and limits,
and the same environment and credentials. The image's own `PATH` is kept, with the pipeline's
scripts first. A `run` step needs only `sh` in the image. An `agent` step needs `machinist` and
the agent's CLI, so its image must be built `FROM` the runner image. A step whose image is the
job's runs in the job's container as usual.

**`services`** start before the step and stop after it, at most 8. Each is a container from
`image`, running `run` with `sh -c` if given, or else the image's own command, with `env` as its
environment. It is on a network of the job's own, which reaches nothing else, not even the
internet; the step reaches it by `name`, a host name of lower-case letters, digits and dashes. A
service gets no credentials, so keep secrets out of `env`, which is stored in the pipeline. With
a `port`, the step waits until the service takes connections on it, up to `ready_timeout`, and
fails if it never does. With `workspace: true`, the service sees the job's workspace read-only
as its working directory, so it can serve what an earlier step built. A service runs as its
image says, root included, so it can set up its data, and keeps Docker's default capabilities;
it cannot gain more. Branches of a group run at once, so each must give its services names of
their own.

Only a [Docker runner](runners.md#step-images-and-services) can do either, and only when its
`docker.allowed_images` covers every image the job needs: the job's, each step's and each
service's. Until one is online the job waits, and its page says which images. A gate, trigger,
group or loop has no image or services; give them to a group's branches or a loop's steps. In a
pipeline that `extends` another, `image: ""` puts the jobs or a step back in the project's
image, and `services: []` drops the base step's services.

In the web app, a step's panel has **Image** and **Services** below its other options, and the
pipeline's image is in **Settings**. On the canvas, a step in its own image shows a container
mark, and one with services a database mark.

### Parallel groups

A step with `parallel` is a **group**: 2 to 8 **branches** that run at the same time, in the
same workspace, on the same runner. Use one for work that reads, such as several reviews of one
change:

```yaml
steps:
  - name: review
    hide: [.machinist/notes]      # hidden from every branch while they run
    parallel:
      - name: blind
        agent: reviewer
        task: briefs/blind.md
      - name: edge
        agent: edge-reviewer
        continue_on_error: true
      - name: lint
        if: inputs.depth == 'full'
        run: make lint

  - name: triage
    if: steps.review.outcome == 'success' || steps.edge.outcome == 'failure'
    agent: triage
```

A group has a `name` and may have `if` and `hide`, nothing else. A branch is an `agent` or `run`
step, with any of `task`, `if`, `continue_on_error`, `timeout`, `idle_timeout`, `harness` and
`model`. A branch cannot be a gate or a trigger, hide paths, or hold a group. Its name must
differ from every other step's and branch's in the pipeline.

- **Conditions.** A group's `if` skips it and all its branches. A branch's `if` is read when
  the group starts, so it can read the steps before the group but not the other branches.
- **Failures.** A branch that fails without `continue_on_error` stops the others, which show
  as cancelled and say why, and the job fails at the group. Retrying it runs every branch
  again. Otherwise the group waits for every branch.
- **Outputs, stops and usage.** Each branch has its own `MACHINIST_OUTPUT`, `MACHINIST_STOP`
  and `MACHINIST_ASK`, and its own output, tokens and cost on the job page. A branch that
  succeeds after writing `MACHINIST_STOP` or `MACHINIST_ASK` ends the run once the group
  finishes.
- **After the group.** A later step reads each branch as a step, as in
  `steps.edge.outputs.verdict`, and the group by its outcome: `failure` if any branch failed,
  even one that went on; `skipped` if every branch was; `success` otherwise.

Branches share the working tree, so they should not change the same files, and only one should
write `result.md`. Put work that writes in steps that run in turn.

In a pipeline that `extends` another, a group replaces the base step of its name whole, with its
own branches, condition and hidden paths. A step with a group's name and only `if` or `hide`
changes those. Changing one branch of a base group is not supported. The editor's **Parallel**
kind edits a group and its branches.

A pipeline with a group runs only on runners from this release on.

### Loops

A step with `loop` runs its steps in turn, then reads `until`, and goes round again while it is
false, at most `max` times. Use one where a fix and a review repeat until the review passes:

```yaml
steps:
  - name: polish
    continue_on_error: true                    # running out does not fail the job
    loop:
      max: 3                                   # 1 to 10, required
      until: steps.rereview.outputs.verdict == 'accepted'
      steps:
        - name: fix
          if: steps.polish.outputs.iteration == '1' || steps.rereview.outputs.verdict != 'accepted'
          agent: implement
          task: briefs/fix.md
        - name: rereview
          agent: verifier

  - name: publish
    if: steps.polish.outcome == 'success'
    agent: publish
```

A loop has a `name`, its `loop`, and may have `if` and `continue_on_error`. Its steps are
`agent` or `run` steps with any of their fields, `hide` included, or gates; they cannot be
triggers, groups or loops, and their names are unique in the pipeline. The steps run at least
once: put `if` on the loop to skip it.

- **Ending.** `until` is read after each time round. Once it holds, the loop succeeds. A loop
  that runs `max` times without it holding fails, and so does the job, unless the loop has
  `continue_on_error`; then the job goes on with the loop's outcome `failure`.
- **Failures and stops.** A step that fails without `continue_on_error` ends the loop and the
  job. A step that writes `MACHINIST_STOP` and succeeds ends both, successfully. One that
  writes `MACHINIST_ASK` ends both and waits for a person's answer.
- **Conditions.** A loop step's `if`, and `until`, read the steps before the loop and any of
  the loop's steps, itself included, as they last ran: the second time round, `fix` reads what
  `rereview` wrote the first time. `steps.<loop>.outputs.iteration` is the time round, from 1,
  and each loop step also gets it as `MACHINIST_ITERATION`.
- **Gates.** A gate among a loop's steps pauses the job each time round it is reached, like any
  [gate](#approval-gates): approve it and the run resumes at the step after it, the same time round, with
  what `keep` saved. A gate cannot be a loop's last step, and the loop must come after
  `checkout`. Use one to have a person approve each batch of work as it is ready, as
  [`plan-to-issues`](pipelines.md#plan-then-file-issues) does. A pipeline with one runs only
  on runners of the version that added it.
- **On the job page**, the loop shows as one box with how many times it has gone round, and its
  steps are listed once for each time, numbered `#1`, `#2` and so on, each with its own output.
  A job that fails in a loop fails at the loop. **Retry round 2** (for the time round it failed in)
  goes on that time round from the loop's first step, and **Retry from `<step>`, round 2** from
  the step that failed, each with what the earlier time rounds did and `keep` saved. A job
  cancelled in a loop offers the same buttons for the time round it stopped in. Through the
  API, `from_step` may name any of the loop's steps, and the loop itself starts again from the
  first time round. Retrying from one of a loop's steps needs a runner of the version that added
  gates to loops.

In a pipeline that `extends` another, a loop replaces the base step of its name whole. A step
with a loop's name and only `if` or `continue_on_error` changes those.

### Budgets

`budget` caps what one run spends on agents, in dollars, tokens, or both:

```yaml
budget:
  cost: 5.00
  tokens: 2000000
```

The runner adds up what each step's agents report. Before each step, each time round a loop and
before a group, a run that has reached its budget fails, saying what it spent. A step that has
started is never cut short, so a run can end a little over. An agent whose harness reports no
cost counts only its tokens. A retry starts with the whole budget again. A pipeline that
`extends` another keeps its budget, and can change either amount.

A pipeline with a loop or a budget runs only on runners from this release on.

### Keeping control files across a resume

A job that is retried from a failed step, or goes on after a gate, starts in a new workspace.
So does a cancelled job: a run that is cancelled after checkout saves a checkpoint as it stops,
as a failed run does, and its job page offers **Retry from `<step>`** for the step it stopped
in. A job cancelled while waiting at a gate, or paused, can be retried from the checkpoint it
already had. A run from an older runner, or one cancelled during checkout, saves none, so its
job can only run again from the start. On a Docker runner, the run's container gets 30 seconds
to stop and save before it is killed.
Its checkout runs again, and Machinist puts back what the earlier steps left: the commits and
changes in the working tree, `steps.json`, and the [control files](#control-files) such as
`review.json` and `assumptions.md`. Anything else a step wrote to `$MACHINIST_DIR` is gone,
unless the pipeline keeps it:

```yaml
keep: [orch, notes/plan.md]   # folders or files in $MACHINIST_DIR
```

Each path follows the rules of a `task` file, at most 8 of them. A checkpoint saves the regular
files under each one; symlinks and anything else are left out, and so is a path that is not
there. After the checkout step runs again, the files come back as they were, replacing files of
the same name and leaving the rest. So a checkout that clears a kept folder and writes some of
it afresh still ends up with what the failed run had.

The kept files count, compressed, toward the checkpoint's limit of 4 MiB with the change itself.
A failed run whose checkpoint would be larger saves none, so it can only run again from the
start, and a gate with one fails. The runner writes `agents`, `prompts`, `scripts`, `mcp`,
`branches`, `prompt.md` and `steps.json` for every run, so none of them can be kept.

In a pipeline that `extends` another, `keep` replaces the base pipeline's paths, and `keep: []`
clears them. In the editor, it is **Settings → Keep on resume**. A pipeline that keeps paths
runs only on runners from this release on, so an older runner never resumes it without them.

### Blocks

A block is steps kept apart, for many pipelines to use. A step with `uses` puts a block's steps
in the pipeline in its place:

```yaml
# Block review-loop (Settings → Pipelines and agents → Blocks)
description: Review the change, then revise and review again until the reviewer is satisfied.
steps:
  - name: polish
    loop:
      max: 3
      until: steps.review.outputs.verdict != 'revision_needed'
      steps:
        - name: revise
          if: steps.polish.outputs.iteration != '1'
          agent: revise
        - name: review
          run: review-verdict.sh

# A pipeline that uses it
steps:
  - name: implement
    agent: implement
  - name: check
    uses: review-loop
  - name: publish
    if: steps.check-review.outputs.verdict == 'accepted'
    run: publish.sh
```

- **Names.** Where a pipeline uses a block, each of the block's steps is named
  `<step>-<block step>`: here `check-polish`, `check-revise` and `check-review`. The block's own
  conditions are rewritten to match, so one block can be used twice in a pipeline. Later steps
  read the block's steps by those names. The job page, the preview and the API show them so.
- **What a block holds.** Any steps a pipeline can have, groups, loops, gates and triggers
  included, but not a step that uses another block, and no `before` or `after`. A block has a
  description and at least one step, and at most 32 counting branches and loop steps.
- **Conditions.** A block's conditions read only its own steps and the job's inputs, so it means
  the same in every pipeline and is checked on its own when it is saved. A pipeline that uses a
  block reading `inputs.<name>` must declare that input.
- **The using step** has a `name`, `uses`, and may have `if`, which holds for each of the
  block's steps, and in a pipeline that extends another, `before` or `after`, which places all
  of them. It cannot have `agent`, `run` or any other field.
- **Changing a block** changes every pipeline that uses it, for their next job. A change that
  would break one of them is refused, with why. Renaming a block changes the pipelines that use
  it; deleting one is refused while any does.

Blocks run on any runner that runs what they hold: a block is laid out into its steps before a
job starts.

### Extending pipelines and overriding harness or model

To run the same steps on another harness or model without copying agent prompts or
scripts, set `extends`, `harness` and `model` in a pipeline, here one named `neon`:

```yaml
description: Default steps on Antigravity (Gemini 4 Neon).
extends: default
harness: agy
model: gemini-4-neon-high
```

`extends` inherits the base pipeline's steps, `timeout`, `harness`, `model`, `runs_on`, `rules`,
`keep`, `inputs`, `on_merge` and (when omitted) `description`. Set `runs_on` on the child pipeline to
replace the inherited runner labels (or an empty list to clear them and match any runner). Set
`rules` to replace the inherited rules (or an empty list for none). Set `on_merge` on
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
- A gate may be one of a [loop's](#loops) steps, but not its last; it pauses the job each time
  round, and approval resumes the loop at the step after it.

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
| `tools` | Optional, `claude` only. The built-in tools the agent may use, such as `[Read, Grep, Glob]`. All of the harness's tools otherwise. See [Tools and MCP servers](#tools-and-mcp-servers) |
| `mcp` | Optional, `claude` only. The [MCP servers](#tools-and-mcp-servers) the agent may use, by name. None otherwise |
| `prompt` | What the agent is told, such as "Review the change on this branch..." |

`machinist agent <name>` gives the agent a system prompt in three parts: where it is
working (the repository, the branch and the control directory), then its pipeline's
[rules](#rules), then the agent's prompt. The job's prompt is the work. It runs the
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
| `claude` | `claude --print --output-format stream-json --setting-sources project --strict-mcp-config` with the system prompt appended to Claude Code's own. It reads the repository's Claude settings but not the user's, and no MCP server but the agent's own, even on a runner with `login: true` |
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

### Tools and MCP servers

An agent on the `claude` harness can be limited to some of Claude Code's built-in tools, and
given MCP servers. Set them on the agent in Settings → Pipelines and agents, or in its front
matter:

```yaml
---
harness: claude
tools: [Read, Grep, Glob]   # leave out for all of Claude Code's tools
mcp: [linear]               # leave out for no MCP server
---
Triage the issue. Read the code it names, then comment on the Linear issue with what you found.
```

An agent with `tools` can use only those (`--tools`). Without `Bash` it cannot run commands;
without `Edit` and `Write` it cannot change files. An agent gets no MCP server it does not
list: not the user's, not a plugin's and not one the repository's `.mcp.json` names.

An MCP server is made in Settings → Pipelines and agents → MCP servers, and stored as
`mcp/<name>.json` in Claude Code's form for one server: `http` or `sse` with a `url` and
optional `headers`, or `stdio` with a `command`, `args` and `env`. An `http` or `sse` server
may [sign in with OAuth](#servers-that-sign-in-with-oauth) instead.

```json
{
  "type": "http",
  "url": "https://mcp.linear.app/mcp",
  "headers": { "Authorization": "Bearer ${LINEAR_API_KEY}" }
}
```

A secret is never written in the server. Write `${NAME}`, and give `NAME` to each runner
that runs the agent as a [credential](credentials.md): in `env` in its `runner.yaml`, or in
its Secret on Kubernetes:

```yaml
env: [ANTHROPIC_API_KEY, LINEAR_API_KEY]
```

When the agent starts, `machinist agent` fills in each `${NAME}` from the runner's
environment and writes the agent's servers to a file in the control directory that only the
runner's user can read, and deletes it when the agent exits. A variable the runner does not
have fails the step before the agent starts:
`MCP server linear: LINEAR_API_KEY is not set on this runner; add it to env in runner.yaml`.
A `stdio` server runs on the runner, so the runner needs its program.

#### Servers that sign in with OAuth

Some servers, such as Figma's, Linear's or Atlassian's, sign people in in a browser instead of
taking a key. Give such a server `oauth` in place of an `Authorization` header (in the dialog,
**Sign-in → OAuth**):

```json
{
  "type": "http",
  "url": "https://mcp.example.com/mcp",
  "oauth": {}
}
```

| Field | Meaning |
|---|---|
| `client_id` | Optional. A client already registered for Machinist with the server's authorization server. Without it, Machinist registers itself, which most servers allow |
| `scope` | Optional. The scopes to ask for, space-separated. The server's own otherwise |
| `own_only` | Optional. Jobs use only their owner's own account, never a shared one |

Once the server is saved, connect an account to it:

- **The shared account:** an admin chooses **Connect** on the server in Settings → Pipelines and
  agents → MCP servers. Every job uses it unless its owner connected their own, including jobs
  nobody owns, such as scheduled ones.
- **Your own account:** anyone chooses **Connect** on the server under **MCP server accounts**
  on My Account. Your jobs sign in as you.

Connecting follows the MCP authorization spec. Machinist asks the server where its
authorization server is, registers itself there, and sends the browser to sign in with
PKCE. The redirect address is `<server.public_url>/auth/mcp/callback`. Machinist keeps the
tokens encrypted with `MACHINIST_SECRET_KEY`, which must be set. When a run starts,
the control plane gives it an access token for each OAuth server its agents use, refreshing
the token first if it expires within 10 minutes. A local runner asks for fresh tokens before
each step. The refresh token never leaves the control plane. A job with no account to use
fails before the run starts, and says which server needs one.

`machinist agent` puts the token in the server's `Authorization` header in the agent's MCP
config, and takes it out of the environment the agent and its commands get. The control
plane lists an OAuth server's tools itself, with the account of whoever asks, since runners
never hold its tokens.

Some limits apply:

- Like a local run, a Docker run gets fresh tokens before each step. A step that runs past
  its token's expiry loses the server partway. Most access tokens last an hour or more.
- A Kubernetes runner does not take jobs whose agents use OAuth servers.
- A server that only accepts clients it approved does not work this way, unless you
  register Machinist there yourself and set `client_id`. Machinist registers itself as a public
  client and keeps no client secret.

#### Some of a server's tools

An agent may use only some of a server's tools. Map each server to `all`, or to the tools it
may use:

```yaml
mcp:
  linear: [get_issue, list_issues, create_comment]
  sentry: all
```

Such an agent runs in Claude Code's `dontAsk` permission mode with `--allowedTools`, instead
of skipping permission checks, so a tool it is not given is refused. It is given its built-in
`tools`, or Claude Code's usual ones when it lists none (`Bash`, `Edit`, `Glob`, `Grep`,
`NotebookEdit`, `Read`, `Write`, `WebFetch`, `WebSearch`, `Task`, `Skill`, `TodoWrite` and
`ToolSearch`), each tool listed for a limited server, and every tool of a server set to `all`.

To pick from a server's tools instead of typing their names, a runner lists them. Saving a
server, or choosing **List tools** on it, asks for a runner that has every `${NAME}` the
server names in its `env`. That runner connects to the server, as its agents would, and sends
back each tool's name, description, and whether the server says it is read-only or
destructive. Only the variables' names leave the runner, never their values. A runner on
Kubernetes does not list tools, because its secrets are in the cluster; a Docker runner lists
only `http` and `sse` servers, because its agents start `stdio` servers in their containers.
The agent dialog then shows the tools with their hints, can pick only the read-only ones, and
marks a tool the agent was given that the server no longer offers. A server that changed
since its tools were listed says so until they are listed again.

Only `claude` can do this so far. An agent with `tools` or `mcp` on another harness is
refused when it is saved, and so is a step or pipeline that switches one to another harness.
A job that does so fails at that step rather than run the agent with every tool. A pipeline
whose agents use `tools` or `mcp` runs only on runners from this version on; older runners
are not given it, and are not sent `mcp/` files.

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
- **Fixes go first:** a runner takes a queued PR Steward run before any other queued run it may
  take, however long the others have waited, so open pull requests merge before new work can
  conflict with them. Running jobs are not interrupted. The job shows **Conflict fix** or
  **Check fix** while it is queued, and keeps its place if it is paused or its runner is lost.
- **Pull requests waiting for a person:** a pull request that stays open for review, because
  the merge gate asked for a person or `github.auto_merge` is off, is still watched once its
  checks pass, for one thing only: a merge conflict with its base branch, such as after another
  pull request merges first. PR Steward resolves it the same way, and the pull request goes back
  to waiting for the person. Machinist never merges or updates such a pull request itself.
- **Safety guardrails:** PR Steward never runs if a person pushed commits to the branch after
  the last run's head commit, or if the pull request was already merged or closed. A push to a
  pull request that waits for a person ends the watch for conflicts.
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
- **Credential isolation & deterministic tripwire:** `scripts/merge-gate.sh` unsets `GH_TOKEN` and `GITHUB_TOKEN` before running the judge agent, skips branches with no commits or unaccepted reviews, and runs `machinist gate --tripwire` so plain Go code forces `human_review` (`high` risk) for workflow files (`.github/workflows/`), Azure Pipelines files (`azure-pipelines*.yml`, `.azure-pipelines/`), merge-policy edits, SQL migrations, or newly skipped tests, regardless of what the model returned.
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

`prompts/rules.md` holds the starter rules: run headless, record guesses in `assumptions.md`,
follow the repository's instructions. The starter pipelines follow it with `rules: [rules]`; a
pipeline follows only the prompts its own [rules](#rules) name. `scripts/checkout-worktree.sh` checks out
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
| `MACHINIST_OUTPUT` | A file the step appends `name=value` outputs to. See [Conditions, outputs and early stops](#conditions-outputs-and-early-stops) |
| `MACHINIST_STOP` | A file the step writes a reason to, to end the run early and successfully |
| `MACHINIST_ASK` | A file the step writes a question to, to end the run and wait for a person's answer |
| `MACHINIST_WAIT_ON` | A file the step writes the numbers of the issues or work items its question waits on to, so Machinist runs the job again once they are done |
| `MACHINIST_ITERATION` | In a [loop](#loops)'s steps only: the time round, from 1 |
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
| `steps.json` | Written by the runner: each step's outcome and outputs so far. Read it; do not write it |

Steps run headless and nothing can answer a question mid-step (use a [gate step](#approval-gates)
when a job should pause between steps for human approval). The starter `prompts/rules.md` tells the agent to
make the smallest reasonable choice and list each one in `assumptions.md` in the control directory.
The publish step adds that list to the pull request under **Assumptions**.

After a job ends, Machinist looks for an open pull request on `MACHINIST_BRANCH` and records
its number on the job.

The starter set has one pipeline, `default`: `checkout`, `implement`, `publish`, `merge-gate`,
and `merge`. Add a pipeline only when a job needs different steps, such as a cross-model review
step, separate test, approval gate, or deploy step. See [Pipeline recipes](pipelines.md) for
starter pipelines.

### Rules

Rules are the shared prompts every agent in a pipeline reads before its own prompt. Set `rules`
on the pipeline (in the editor, **Settings → Rules**) to a list of prompt names, which agents
read in that order:

```yaml
rules: [rules, security]   # prompts/rules.md, then prompts/security.md
```

A pipeline that sets no rules, or `rules: []`, gives its agents none: no prompt is read
implicitly. The starter pipelines set `rules: [rules]`. A pipeline that extends another keeps
its rules unless it sets its own, and `rules: []` there clears them.

Add a prompt in **Settings → Pipelines and agents → Prompts**, then tick it under the pipeline's
rules. Saving a pipeline whose rules name a prompt that is not there fails, and a prompt that a
pipeline's rules name lists it under **Used by** and cannot be deleted or renamed. The rules
reach each agent through `MACHINIST_RULES`. Only runners with the `rules` feature take a job
whose pipeline names rules, so an older runner never runs it without them. An older runner
still gives the agents of a pipeline with no rules `prompts/rules.md`.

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
`pipelines/*.yaml` (or `presets/`), `agents/*.md`, `blocks/*.yaml`, `scripts/`, `prompts/`,
`automations/*.md` and `manifest.yaml`.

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
