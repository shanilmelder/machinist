# Changelog

Every release of Machinist, newest first. `just release-notes vX.Y.Z` adds each new section.

## Unreleased

### Breaking changes
- The runner image has no language toolchain any more: Git, `gh`, `machinist`, `claude`,
  `codex`, `curl` and `ps` only. Node 22, Python 3, Go and the build tools moved to the new
  `runner-node`, `runner-python` and `runner-go` images. Run a local runner in the language image
  its jobs need, or give each project an image. `claude` and `codex` are now native builds, not
  npm packages. See [Project images](docs/runners.md#project-images)
- Agents no longer read `prompts/rules.md` on their own. A pipeline's agents follow only the
  prompts its `rules` name, and none when it names none. The starter pipelines and recipes set
  `rules: [rules]`; add it to your own pipelines (Settings → Rules) to keep their rules. See
  [Rules](docs/factory.md#rules)
- Every job belongs to a project. Jobs from the web app, the run API, `POST /api/v1/tickets`,
  MCP `run_job`, automations, triggers, `on_merge`, GitHub Issues and Linear join the project
  they name, or the project of their repository. A repository with no project starts no job
  (`owner/repo has no project; create one for it first`). See [Projects](docs/projects.md)
- Settings → Projects is now Settings → Repositories (`#/settings/repositories`; the old link
  redirects). It lists connected repositories, as before
- `/api/v1/projects` now means projects. Connect and remove repositories with
  `POST /api/v1/repositories` (`{"repo": "owner/name"}`) and
  `DELETE /api/v1/repositories/{owner}/{name}`. The old repository routes under
  `/api/v1/projects` are gone. `GET /api/v1/setup` returns `repositories` instead of `projects`
- Removing a repository that a project works on returns `409`. Delete the project first
- Saving an automation in the web app or API needs a project for its repository
- In the web app, jobs start and are listed only on a project's page. The Jobs page is gone:
  `#/new` and `#/jobs` redirect to `#/projects`, and a job's page links back to its project
- Pipelines, agents, scripts and shared prompts live in the control plane's database. The
  factory folder (`server.factory`) is read once, on the first start, and never again: edit
  them in Settings → Pipelines and agents or with the API. See
  [Moving from a factory folder](docs/factory.md#moving-from-a-factory-folder)
- Automations in `factory/automations/` become database automations on that first start. Files
  added there later do nothing
- The default pipeline is kept in the database. `server.default_pipeline` in `config.yaml` only
  sets it on the first start
- New jobs work on `feature/<title>-<id>`, or `bug-fix/<title>-<id>` for a bug fix, instead of
  `machinist/<job id>`. Jobs made before keep their branch. Scripts and checks that match
  `machinist/*` branches need the new prefixes
- `machinist factory upgrade` is removed, with the "factory files out of date" warnings. A new
  Machinist version no longer changes your pipelines, agents or scripts
- `machinist reload` reloads `config.yaml` only. Pipeline changes take effect when you save them
- `machinist init` no longer writes a `factory/` folder
- `GET /api/v1/pipelines` no longer returns `updates`

### Features
- A step can hold the job's pull request for a person and say why, with the output
  `hold_reason`. The reason shows in amber next to "succeeded" on the job page, and on the job
  in the list and on the board, so a job that went on after failed checks no longer looks as if
  all went well. See [Conditions, outputs and early stops](docs/factory.md#conditions-outputs-and-early-stops)
- Two-factor authentication with an authenticator app. On My Account, people scan a QR code
  with Google Authenticator, 1Password or any other app, and get ten one-time recovery codes.
  Then every sign-in (password, GitHub, Microsoft or a password reset link) asks for a code.
  Admins reset someone who lost their phone with **Reset 2FA** in Settings → Members or
  `machinist user reset-two-factor`. Admins can **Require** it of everyone in Settings → Members:
  anyone without an app then sets one up before anything else. Needs `MACHINIST_SECRET_KEY`. See
  [Two-factor authentication](docs/sign-in.md#two-factor-authentication)
- A Docker runner lends job containers its own `machinist` and agent CLIs, mounted read-only, so
  a project's image needs only its toolchain and no rebuild for a new Machinist release; set
  `docker.lend_tools: false` to use the image's own. The runner also pulls a missing image itself
  and says so in its log, so setting it up no longer starts with `docker pull`. See
  [Lent tools](docs/runners.md#lent-tools)
- A job that stops to ask because it needs other work first can name that work: a step writes
  the issue or work item numbers to `MACHINIST_WAIT_ON` beside its question in `MACHINIST_ASK`.
  On a job from GitHub issues or Azure Boards, Machinist runs it again by itself once they are
  all done, answering that they are. The job's page shows what it waits on and how far along
  each one is, and a person can name, change or stop the wait there, or with
  `PUT /machinist/jobs/{id}/waits-on`. See [Pipelines and agents](docs/factory.md)
- A plan's task can wait on issues or work items from before the plan, such as another plan's,
  with a `Waits on: #16674` line. Its issue starts only once they are done
- Teams: several groups can share one Machinist without working on each other's issues. An
  admin makes teams on **Settings → Teams**, each with a label such as `team:video`, and puts
  people in them; one person can be in several. With teams on, an issue on GitHub or Azure
  Boards starts only when it carries one team's label, handed over by someone in that team,
  and its history shows that only that team's members (or admins) put on or took off team
  labels. A plan's filed issues get its team's label and stay its team's. Members and viewers
  see only their teams' jobs, everywhere including MCP and the figures; admins see every job,
  and only admins see jobs with no team. A job started by hand belongs to the person's team,
  or the one they pick (`"team"` in the API). Teams are off by default, and while off nothing
  changes. See [Teams](docs/teams.md)
- A plan's tasks can be for different teams. A task's `Team: <label>` line, under its
  `Blocked by:` line, names its team; a task without one is the plan's team's. The plan's gate
  opens once a person of each team its tasks are for has approved, or one admin has, and shows
  who has approved for which team. Those teams see the plan's job. `file-issues` labels each
  issue or work item with its task's team, and Machinist starts it for that team, owned by the
  person who approved for the team, or the plan's starter when an admin approved. The runner
  gets every team's label in `$MACHINIST_TEAM_LABELS`. A task's `Tags: a, b` line labels its
  own issue or work item, next to the template's, such as a module tag or `pipeline:<name>`.
  See [Teams](docs/teams.md#plans)
- Settings → Team is now **Settings → Members**, so it is not mistaken for Teams. Its route is
  unchanged
- A new `runner-docker` image, the runner with the Docker CLI, for a Docker runner that runs in
  a container with the host's Docker socket. No Dockerfile of your own is needed any more. See
  [Running the runner in a container](docs/runners.md#running-the-runner-in-a-container)
- A queued or running job can be paused: **Pause** on its page, `POST /machinist/jobs/{id}/pause`,
  `POST /api/v1/tickets/{id}/pause` or MCP `pause_job`. A running job finishes its step, saves
  its work and stops before the next one, freeing its runner. **Resume** (or `/resume`,
  `resume_job`) goes on from that step on any runner, with the time left on its timeout. Pausing
  a running job needs a runner of this version; older runners finish the job. See
  [Run API](docs/run-api.md)
- The `plan-to-issues` recipe approves and files a plan a batch at a time, round a loop: the
  planner outlines the whole goal and writes the first `batch_size` tasks (default 20) in full,
  a person approves them and they are filed and start, then the planner writes the next batch.
  A later batch's tasks can wait on an earlier batch's issues, even closed ones, and a plan
  filed in batches may have 300 tasks, not 100. New
  `machinist plan-batch`, and `--batch` on `plan-summary` and `file-issues`. See
  [Plan, then file issues](docs/pipelines.md#plan-then-file-issues)
- A job that fails in a loop can be retried the time round it failed in: **Retry round N**
  from that round's first step, or **Retry from `<step>`, round N** from the step that failed,
  not from the first time round. See [Loops](docs/factory.md#loops)
- A loop's steps can include a gate: the job waits for a person each time round, and approval
  resumes the loop at the step after the gate. It needs a runner of this version. See
  [Loops](docs/factory.md#loops)
- A new `runner-dotnet` image, the runner with the .NET 11 SDK, for .NET projects and steps.
  See [Project images](docs/runners.md#project-images)
- A project can name the container image its jobs run in (`image`), for the languages and
  tools its repository needs. A Docker runner runs them in that image when it matches its
  `docker.allowed_images`; other runners leave them, and the Runners page and the job's page say
  which image a job waits for. See [Project images](docs/runners.md#project-images)
- A pipeline can name the image its jobs run in, and an `agent` or `run` step can run in an
  `image` of its own, such as a .NET SDK for the backend while the job runs in Node. A step can
  also start `services` beside it, such as a database or the backend for end-to-end tests, on a
  network only the job reaches; the step waits for each service's `port`. Only Docker runners
  run them, when `docker.allowed_images` covers every image. The pipeline editor has Image and
  Services on each step. See [Images and services](docs/factory.md#images-and-services)
- The job's page and the Runners page name every image a waiting job needs that no online
  runner allows. The job detail's `waiting_for_image` is now `waiting_for_images`, a list, and a
  blocked queue entry's `image` is now `images`
- PR Steward's fixes go first: a queued job that resolves a merge conflict or a failed check on
  its open pull request runs before every other queued job. It shows **Conflict fix** or
  **Check fix** while it waits, and the run API gives the reason as `pr_fix`. Runners need no
  update. See [PR Steward](docs/factory.md#pr-steward)
- PR Steward keeps a pull request that waits for a person mergeable. Once its checks pass, a
  pull request held by the merge gate or by `github.auto_merge: false` is watched for a merge
  conflict with its base branch, which PR Steward resolves as it does for one waiting to merge.
  Machinist still never merges such a pull request. See [PR Steward](docs/factory.md#pr-steward)

- GitHub Issues watches the repositories added on **Settings → Repositories** as well as
  those in `github.repositories`, and reads the list at each poll, so a repository connected or
  removed in the web app is followed without a reload. `github.repositories` may now be empty,
  and `github_issues.repositories` may name any connected repository; the setup check says when
  there is nothing to watch, and names a listed repository that is not connected.
- `plan-to-issues` works on Azure DevOps repositories: `machinist file-issues` files each task
  as an Azure Boards work item in the repository's project (a User Story, Product Backlog
  Item, Requirement or Issue, as the process has, or the new `work_item_type` input), linked
  to the work items it waits on as predecessors and to the job's work item as its parent.
  Azure Boards then starts each one once those are done, as GitHub Issues does. The plan's
  approval now asks "File these tasks?".
- Sign in with Microsoft: people sign in with a work account in Microsoft Entra ID, or a
  personal Microsoft account, beside GitHub. Turn it on with `auth.microsoft` and an app
  registration; `auth.microsoft.tenants` limits which organizations may sign in. See
  [docs/sign-in.md](docs/sign-in.md).
- Linked accounts: on My Account, each person links GitHub and Microsoft to sign in with either,
  and an Azure DevOps personal access token, which Machinist checks and keeps encrypted under
  `MACHINIST_SECRET_KEY`. Their jobs on Azure Repos then sign in as them, and work items they
  tag on Azure Boards start jobs that are theirs, on their runner. `azure_devops.own_tokens_only`
  runs every job on its owner's token, with no shared one.
- Invite emails: an email invite's link goes out by email. The first time it is needed,
  Settings → Team asks for a mail server, or set one in `config.yaml` under `email`. An email
  invite's link now lets its person sign in with any account, even one with another address.
- Azure DevOps: Machinist works on Azure Repos in dev.azure.com organizations, beside GitHub.
  It signs in with a personal access token or an Entra ID service principal, opens pull
  requests, waits for their build and status policies, and completes them as it merges on
  GitHub. Configure `azure_devops` in `config.yaml`. Factories imported before this need the
  new `scripts/checkout.sh`, `scripts/checkout-worktree.sh`, `scripts/publish.sh` and
  `agents/publish-azure-devops.md`. See [Azure DevOps](docs/azure-devops.md)
- Azure Boards starts jobs: a work item an allowed person tags `machinist` runs in the
  repository its area path or project maps to, and moves along its process as the job goes.
  Configure `azure_devops.boards`
- `azure_devops.user_pats` gives each person's Azure DevOps jobs their own personal access
  token, and nothing else
- Settings → Repositories connects Azure DevOps repositories from their Azure Repos link, and
  `machinist runner check` reaches them with `AZURE_DEVOPS_PAT`
- `machinist open-pull-request` opens an Azure DevOps job's pull request from inside a step
- A `plan-to-issues` recipe breaks a goal too large for one pull request into small tasks,
  waits for a person to approve the plan, then files each task as a GitHub issue with
  `machinist file-issues`, linked to the issues that block it, with a checklist on the issue
  the job came from. Machinist then starts each issue once the issues it is blocked by have
  closed, with no labeling. See
  [Plan, then file issues](docs/pipelines.md#plan-then-file-issues)
- `plan-to-issues` can follow one of the repository's GitHub issue templates, Markdown or
  issue form: set its `template` input. The planner writes each task in the template's
  sections (`machinist issue-template`), and `machinist file-issues --template` files each
  issue with the template's title prefix, labels and assignees. See
  [Following an issue template](docs/pipelines.md#following-an-issue-template)
- An issue template for `plan-to-issues` can be a shared prompt, kept in Settings → Pipelines
  and agents → Prompts for every repository: `template: feature` uses `prompts/feature.md`
  when the repository has no `.github/ISSUE_TEMPLATE/feature` of its own. The prompt shows
  the pipelines whose input names it under **Used by**
- A pipeline chooses the rules its agents follow: set `rules` (Settings → Rules in the
  editor) to any shared prompts, read in that order. A pipeline that extends another keeps its
  rules. Needs runners with the `rules` feature. See [Rules](docs/factory.md#rules)- Agents on Claude Code can be limited to some built-in tools and given MCP servers. Add MCP
  servers in Settings → Pipelines and agents → MCP servers, then tick the tools and servers on
  each agent (`tools:` and `mcp:` in its file). A server names its secrets as `${NAME}`, which
  each runner fills in from `env` in its `runner.yaml`, so no secret reaches the control plane.
  Pipelines that use them need runners from this version. An agent can be given only some of
  a server's tools (`mcp: {linear: [get_issue]}`), picked from the tools a runner with the
  server's secrets lists, with each tool's read-only and destructive hints. See
  [Tools and MCP servers](docs/factory.md#tools-and-mcp-servers)
- Pipelines can choose their path. A step writes outputs to `$MACHINIST_OUTPUT`, a later step
  runs only `if` a condition on earlier outputs, outcomes and inputs holds, `continue_on_error`
  lets a run go on after a failing step, and `$MACHINIST_STOP` ends a run early. Conditions are
  checked when a pipeline is saved, the editor has **Run only if** and **Keep going if it
  fails**, and the job page shows each step's outputs and why it was skipped. Runners now say
  which features they support, and a pipeline that uses these goes only to a runner that has
  them. See [Conditions, outputs and early stops](docs/factory.md#conditions-outputs-and-early-stops)
- An agent step can work on a brief instead of the whole job (`task: briefs/implement.md`),
  and any step can run with repository paths hidden from its working tree (`hide:`). The
  editor has **Task file** and **Hide while it runs**. See
  [Task files and hidden paths](docs/factory.md#task-files-and-hidden-paths)
- Steps can run side by side. A step with `parallel` is a group of 2 to 8 agent or shell
  branches that run at once in the same workspace; a branch that fails stops the others unless
  it has `continue_on_error`. Each branch keeps its own output, outputs, tokens and cost, and the
  job page and Settings draw a group as one box. The editor has a **Parallel** step kind. See
  [Parallel groups](docs/factory.md#parallel-groups)
- Steps can repeat. A step with `loop` runs its steps in turn until `until` holds, at most
  `max` times, so a fix and a review can repeat until the review passes. Running out fails the
  job unless the loop has `continue_on_error`. The job page numbers each time round, and the
  editor has a **Loop** step kind. See [Loops](docs/factory.md#loops)
- The pipeline editor previews the pipeline as a graph, with groups, loops and conditions, and
  walks it as a dry run: pick what each step does, and see which steps run, which are skipped,
  and how the job ends. Nothing is saved or run. See
  [Previewing a pipeline](docs/factory.md#previewing-a-pipeline)
- The pipeline editor is a canvas: drag steps from a palette onto the flow, into a parallel group
  or loop, or onto an arrow; wire them by dragging between their dots; and set each one up in a
  side panel that shows what it needs, with the rest under More options. **Simulate** paints a
  dry run on the canvas. The settings sit in one panel, closed until needed. **List view**
  keeps the step list. See [The canvas](docs/factory.md#the-canvas)
- A step's `prompt` is added to the system prompt of the agents it runs, for that step alone,
  so an agent's own prompt can stay generic and one agent can do a different job in each step.
  It goes on `agent` and `run` steps, and the step's panel has a **Prompt** box. Needs a
  runner from this release. See [Step prompts](docs/factory.md#step-prompts)
- A step's condition is an **If** on the canvas, in front of the step, with a **yes** arrow
  into it and a dashed **no** arrow past it. Drop it from the palette onto an arrow; it is
  saved as the step's `if`, and Simulate marks which way each If went
- A pipeline that extends another is built on the canvas too: its base's steps are drawn locked,
  in the order a job runs them, with its own steps wired among them, and a base step's
  settings change with **Change this step**
- Pipelines and blocks keep where the canvas draws each step, as `layout`, so it is the same in
  every browser. No job reads it
- Blocks: steps kept apart for many pipelines to use. A step with `uses: <block>` puts the
  block's steps in its place, named after the step. Edit blocks under **Blocks** in Pipelines
  and agents, and add one to a pipeline with the editor's **Block** step. See
  [Blocks](docs/factory.md#blocks)
- **New pipeline** offers the recipe gallery: pick a recipe to fill in the editor, with the
  agents it comes with. A new `review-until-accepted` recipe reviews and revises in a loop. See
  [Pipeline recipes](docs/pipelines.md)
- Renaming an agent now also renames it in a group's branches and a loop's steps
- Each save of a pipeline is kept. The editor's **History** lists the versions and restores
  one. See [Versions](docs/factory.md#versions)
- A pipeline can set a `budget` in dollars or tokens. A run that reaches it stops before its
  next step. See [Budgets](docs/factory.md#budgets)
- A job is a feature or a bug fix: a Type field on the New job form, `kind` in the run API and
  MCP `run_job`, and a `bug` label on a Linear or GitHub issue. The job page shows its branch
- The default pipeline checks out with `scripts/checkout-worktree.sh`: a git worktree of a copy
  of the repository the local runner keeps in `$MACHINIST_CACHE_DIR`, so a job fetches only what
  changed instead of cloning. Sandboxed runners fall back to `checkout.sh`
- `scripts/merge.sh` runs the default pipeline's merge step
- Edit pipelines in the web app. Settings → Pipelines and agents (admins) can create, edit,
  duplicate, delete and make a pipeline the default. The pipeline editor sets the name,
  description, base pipeline, timeout, harness, model, runner labels, inputs, merge triggers and
  steps (agent, shell, gate or trigger), which you reorder by dragging. It checks the pipeline
  before saving, and the control plane refuses one a job could not run
- Create, edit and delete agents, scripts and shared prompts in the web app
- Renaming a pipeline updates the default pipeline, automations and the pipelines that extend or
  start it. Renaming an agent updates the steps that run it. Deleting anything still in use is
  refused with what uses it
- Saving a pipeline takes effect for the next job. Jobs already running keep their steps.
  Control planes that share a PostgreSQL database pick up each other's changes within about 5
  seconds
- Add `POST /api/v1/pipelines`, `PUT` and `DELETE /api/v1/pipelines/{name}`,
  `PUT /api/v1/settings/default-pipeline`, `POST /api/v1/agents`, `PUT` and
  `DELETE /api/v1/agents/{name}`, and `GET`, `POST`, `PUT` and `DELETE /api/v1/factory-files`.
  `GET /api/v1/pipelines` gives admins each pipeline's `definition`. Edits carry a `version` and a
  stale one gets `409`. See [Run API](docs/run-api.md#pipelines-agents-scripts-and-prompts)
- Audit pipeline, agent, script and prompt changes (`pipeline.*`, `agent.*`, `factory_file.*`)
- Store the factory in the `factory_items` and `factory_state` tables (PostgreSQL migration v13)
- Add projects: a name, one connected repository and an optional description. Create, edit and
  delete them in the web app (**Projects** in the side nav, and on the Dashboard) or with
  `/api/v1/projects`. A project's page has a **New job** form and the project's jobs
- Add `project` to `POST /machinist/run`, `POST /api/v1/tickets` and MCP `run_job`. `repo` is
  optional when `project` is given. Jobs return their project, and `GET /api/v1/tickets?project=<id>`
  filters by it
- Show each job's project on job lists and job pages
- Add a required **Projects** setup check
- On upgrade, make one project for each repository that already has jobs or automations, and
  put its jobs in it. The `projects` table of connected repositories is renamed `repositories`
  (PostgreSQL migration v12)
- In the pipeline canvas, hide or show the **Add a step** and settings panels with the buttons at
  either end of the toolbar, to give the canvas more room. Each panel stays as you left it
- Pipeline cards in Settings → Pipelines and agents no longer show a strip of their steps. Open a
  pipeline in the editor to see and inspect its steps

### Fixes

- A job with an open pull request that asks a question now shows as **Needs input**, with the
  question and a place to answer it, and comments it on its issue or work item. It showed as in
  review before, so nobody saw the question, and PR Steward stopped resolving the pull request's
  merge conflicts. Once answered, the job works on the same pull request, which is watched again
- A plan filed in batches now starts a later batch's issues that wait on an earlier batch's.
  Machinist refused the whole batch's list before, so none of them started on their own
- An issue a plan filed that waits on one no plan filed starts once that one is closed. Before,
  it waited for good
- Cancelling a job no longer throws away what it did. A run cancelled after checkout saves a
  checkpoint as it stops, and the job keeps it, so its page offers **Retry from `<step>`**
  (in a loop, **Retry round N**) as a failed job's does. A job cancelled at a gate or while
  paused keeps the checkpoint it had. A Docker runner now stops a cancelled run's container with
  `docker stop` (30 seconds' grace) instead of removing it at once, so the run can save its
  checkpoint. Checkpoints of cancelled jobs are pruned after `checkpoint_retention_days`. See
  [Keeping control files across a resume](docs/factory.md#keeping-control-files-across-a-resume)
- A runner that shuts down cleanly, such as on `docker compose stop` or Ctrl-C, tells the control
  plane, and shows as **Stopped** at once instead of online for up to 90 seconds. A stopped
  runner can be removed straight away. A runner that dies without saying so still shows as not
  responding after 90 seconds (PostgreSQL migration v28)
- A Claude Code step no longer looks hung, and is no longer stopped by its `idle_timeout`, while
  the model spends a long turn thinking or writing a large file. Once a minute its log says what
  it is doing and how far it has got: `Still preparing: Write plan.md (48,210 characters, 6m0s so
  far)`. See [Pipelines](docs/factory.md#pipelines)
- A later batch of a plan filed in batches tells the planner the plan may have at most 300 tasks
  and where a rewritten outline must end. Planners rewriting the outline of a plan near the
  limit used to add a few tasks, and every retry failed with "the plan has 303 tasks". A batch
  that still goes past the limit, or does not fit into `plan.md` for another reason, now says to
  retry the round, which plans the batch again
- `machinist plan-summary --batch` fails when a later batch has no `batch-plan.md`, and says to run
  the round again from its plan step. A job retried from `plan-summary` after it failed used to
  find only the pipeline's kept files, approve the batch's one-line outlines and file them as issues
- `machinist plan-summary` fails, before the gate, when a task it would have you approve leaves out
  a heading of the issue template the planner was given (`issue-template.md`), and names the tasks
  and headings. Such tasks used to be approved and filed, with only a line in `file-issues`'s log
- The pipeline editor no longer fails to show a trigger step that passes input values: its
  remove button's icon was missing
- Claude Code agents no longer load the runner user's own settings, plugins or MCP servers on a
  `login: true` runner, nor MCP servers from the repository's `.mcp.json`. Claude now runs with
  `--setting-sources project --strict-mcp-config`, as the design always said
- Jobs work on an empty repository: the factory's checkout step pushes an empty `Initial` commit to
  its default branch first (or uses another job's, if one got there first), instead of the publish
  step failing on a missing `origin/HEAD`

## v0.5.0 (2026-11-22)

### Features

- Add the run API ([#593](https://github.com/owainlewis/machinist/pull/593))
- Add the coding preset ([#595](https://github.com/owainlewis/machinist/pull/595))
- Add a hello preset and a local quick start for v1 ([#598](https://github.com/owainlewis/machinist/pull/598))
- Show each job as a pipeline and let it run again ([#606](https://github.com/owainlewis/machinist/pull/606))
- Add VISION.md: what Machinist is for and what comes next ([#610](https://github.com/owainlewis/machinist/pull/610))
- Show what a running job is doing, and what each preset does ([#612](https://github.com/owainlewis/machinist/pull/612))
- Add a product explainer video with sound to the README ([#621](https://github.com/owainlewis/machinist/pull/621))
- Add a Setup page with a checklist and projects ([#630](https://github.com/owainlewis/machinist/pull/630))
- Add agy (Antigravity CLI) as a harness ([#631](https://github.com/owainlewis/machinist/pull/631))
- Show the supported harnesses with their logos ([#632](https://github.com/owainlewis/machinist/pull/632))
- Show which agent, harness and model runs each step ([#637](https://github.com/owainlewis/machinist/pull/637))
- Show true cost, outcome and model on a finished job ([#644](https://github.com/owainlewis/machinist/pull/644))
- Show key, current step, tokens and cost in the run API ([#654](https://github.com/owainlewis/machinist/pull/654))

### Fixes

- fix: cancel native runs cleanly and show only real subagents ([#547](https://github.com/owainlewis/machinist/pull/547))
- fix(factory): recover native PR delivery and retries ([#549](https://github.com/owainlewis/machinist/pull/549))
- fix(agentrunner): require JSON in setup check (ENG-59) ([#589](https://github.com/owainlewis/machinist/pull/589))
- Fix elapsed time, no-PR label and default preset wording ([#660](https://github.com/owainlewis/machinist/pull/660))

### Other

- Link the GitHub follow-up guide in README ([#545](https://github.com/owainlewis/machinist/pull/545))
- Run native Claude and Codex agents with clear progress ([#546](https://github.com/owainlewis/machinist/pull/546))
- feat(deploy): publish verified factory releases to GKE after CI ([#553](https://github.com/owainlewis/machinist/pull/553))
- feat(ui): make the dashboard a useful multi-project work queue ([#559](https://github.com/owainlewis/machinist/pull/559))
- feat(automations): show useful outcomes and distinguish smoke checks ([#560](https://github.com/owainlewis/machinist/pull/560))
- feat(factory): make multi-project work visible and manageable ([#561](https://github.com/owainlewis/machinist/pull/561))
- feat(queue): schedule projects fairly and explain capacity limits ([#562](https://github.com/owainlewis/machinist/pull/562))
- feat(projects): save useful defaults for repeated agent jobs ([#563](https://github.com/owainlewis/machinist/pull/563))
- Run Claude Code on the Kubernetes runner ([#572](https://github.com/owainlewis/machinist/pull/572))
- build(deps): bump the github-actions group across 1 directory with 5 updates ([#580](https://github.com/owainlewis/machinist/pull/580))
- Machinist redesign: tickets, runners, jobs with stages and a new UI ([#585](https://github.com/owainlewis/machinist/pull/585))
- feat(runner): warn about excess GitHub token scopes (ENG-46) ([#590](https://github.com/owainlewis/machinist/pull/590))
- Write the generic runner design ([#591](https://github.com/owainlewis/machinist/pull/591))
- Delete GitHub intake, follow-ups, reviewers and MCP ([#592](https://github.com/owainlewis/machinist/pull/592))
- Run presets: a job is a list of shell steps ([#594](https://github.com/owainlewis/machinist/pull/594))
- Reduce the web app to a job list and a job page with step logs ([#596](https://github.com/owainlewis/machinist/pull/596))
- Log why a finished run cannot be recorded ([#600](https://github.com/owainlewis/machinist/pull/600))
- Keep the config in the repo, as YAML, with prompts and scripts as files ([#601](https://github.com/owainlewis/machinist/pull/601))
- Run every job in one go, with no mid-job questions ([#602](https://github.com/owainlewis/machinist/pull/602))
- build(deps): bump the go-minor-and-patch group across 1 directory with 2 updates ([#603](https://github.com/owainlewis/machinist/pull/603))
- Start jobs from Linear when an issue is assigned to the Machinist app ([#604](https://github.com/owainlewis/machinist/pull/604))
- Open on a dashboard, use the full width, and show jobs as a board ([#605](https://github.com/owainlewis/machinist/pull/605))
- Start a job from the web app ([#607](https://github.com/owainlewis/machinist/pull/607))
- Give each run a short-lived GitHub token from a GitHub App ([#608](https://github.com/owainlewis/machinist/pull/608))
- Run one-off jobs without choosing a preset ([#609](https://github.com/owainlewis/machinist/pull/609))
- Point VISION.md at agent runner infrastructure ([#611](https://github.com/owainlewis/machinist/pull/611))
- Take Linear work by polling instead of a webhook ([#613](https://github.com/owainlewis/machinist/pull/613))
- Track each job's pull request until it merges or closes ([#614](https://github.com/owainlewis/machinist/pull/614))
- Make the GitHub App and VM guides match what Machinist does ([#615](https://github.com/owainlewis/machinist/pull/615))
- Make the web app dark only ([#616](https://github.com/owainlewis/machinist/pull/616))
- Reject non-loopback Host headers when the control plane listens on loopback ([#617](https://github.com/owainlewis/machinist/pull/617))
- Bound the stream wait after a timeout or cancel ([#618](https://github.com/owainlewis/machinist/pull/618))
- Ship jobs on their own: ready PR, wait for checks, merge ([#619](https://github.com/owainlewis/machinist/pull/619))
- Pick each step's agent, harness and model in a file ([#620](https://github.com/owainlewis/machinist/pull/620))
- Review each job's change and merge only on a clean review ([#622](https://github.com/owainlewis/machinist/pull/622))
- Make agents check a reported bug against real behaviour ([#623](https://github.com/owainlewis/machinist/pull/623))
- Keep the conversation with Machinist on the Linear issue ([#624](https://github.com/owainlewis/machinist/pull/624))
- Record Claude Code usage whatever order event keys come in ([#625](https://github.com/owainlewis/machinist/pull/625))
- Rebrand the website and README to the web app's look ([#626](https://github.com/owainlewis/machinist/pull/626))
- Count jobs that merge their own PR as merged ([#627](https://github.com/owainlewis/machinist/pull/627))
- Commit as the GitHub App's bot account ([#628](https://github.com/owainlewis/machinist/pull/628))
- Rewrite the site copy in plain words ([#629](https://github.com/owainlewis/machinist/pull/629))
- Document upgrading and rolling back Machinist on a VM ([#633](https://github.com/owainlewis/machinist/pull/633))
- Replace the M tile with the stacked-runs logo ([#634](https://github.com/owainlewis/machinist/pull/634))
- Make the merge decision code, not an agent ([#635](https://github.com/owainlewis/machinist/pull/635))
- Give tokens roles and check that a runner owns its run ([#636](https://github.com/owainlewis/machinist/pull/636))
- Give each step a fresh GitHub token ([#638](https://github.com/owainlewis/machinist/pull/638))
- Keep the run's GitHub token out of the Kubernetes init container ([#639](https://github.com/owainlewis/machinist/pull/639))
- Polish the web UI: live states, slot meters and sparklines ([#640](https://github.com/owainlewis/machinist/pull/640))
- Stop a step that has printed nothing for its idle timeout ([#641](https://github.com/owainlewis/machinist/pull/641))
- Say how to move a VM runner to a runner-role token on upgrade ([#642](https://github.com/owainlewis/machinist/pull/642))
- Give jobs only to runners that have the agents they need ([#643](https://github.com/owainlewis/machinist/pull/643))
- Split the site into Home, How it works and Get started pages ([#645](https://github.com/owainlewis/machinist/pull/645))
- Merge with a method the repository allows ([#646](https://github.com/owainlewis/machinist/pull/646))
- Record token use at most once a minute ([#648](https://github.com/owainlewis/machinist/pull/648))
- Require checks on the new head commit after updating a PR branch ([#649](https://github.com/owainlewis/machinist/pull/649))
- Fail the job when the publish step cannot push ([#650](https://github.com/owainlewis/machinist/pull/650))
- Warn at runner start when a classic token lacks workflow scope ([#651](https://github.com/owainlewis/machinist/pull/651))
- Explain a rejected runner token once and back off ([#653](https://github.com/owainlewis/machinist/pull/653))
- Wait on ticket state, not a fixed 30s, in e2e tests ([#655](https://github.com/owainlewis/machinist/pull/655))
- Clear staticcheck warnings and run staticcheck in CI ([#656](https://github.com/owainlewis/machinist/pull/656))
- Keep a job's work when publishing fails ([#658](https://github.com/owainlewis/machinist/pull/658))
- Generate the changelog and release notes from merged pull requests ([#662](https://github.com/owainlewis/machinist/pull/662))
- Start a job when a Linear issue is delegated to Machinist ([#663](https://github.com/owainlewis/machinist/pull/663))
- Turn Setup into a Settings area with one page per topic ([#665](https://github.com/owainlewis/machinist/pull/665))

## v0.4.0 (2026-08-31)

### Other

- chore(deps-dev): bump @vitejs/plugin-react from 6.1.0 to 6.1.1 in /internal/controlplane/web in the npm-development group across 1 directory ([#436](https://github.com/owainlewis/machinist/pull/436))
- feat: refresh Machinist product identity ([#438](https://github.com/owainlewis/machinist/pull/438))
- chore(deps): bump the npm-production group across 1 directory with 3 updates ([#439](https://github.com/owainlewis/machinist/pull/439))
- Revise Machinist description in README ([#440](https://github.com/owainlewis/machinist/pull/440))

**Full changelog:** https://github.com/owainlewis/machinist/compare/v0.3.0...v0.4.0

## v0.3.0 (2026-08-29)

### Other

- feat!: replace pipelines with opaque commands ([#422](https://github.com/owainlewis/machinist/pull/422))

**Full changelog:** https://github.com/owainlewis/machinist/compare/v0.2.0...v0.3.0

## v0.2.0 (2026-08-29)

### Fixes

- fix(runner): collect Claude token usage ([#413](https://github.com/owainlewis/machinist/pull/413))

### Other

- feat(deploy): add complete remote VM setup ([#420](https://github.com/owainlewis/machinist/pull/420))

**Full changelog:** https://github.com/owainlewis/machinist/compare/v0.1.1...v0.2.0

## v0.1.1 (2026-08-29)

### Fixes

- fix(deploy): expose agent CLIs to services ([#419](https://github.com/owainlewis/machinist/pull/419))

**Full changelog:** https://github.com/owainlewis/machinist/compare/v0.1.0...v0.1.1

## v0.1.0 (2026-08-29)

### Features

- Add pluggable AgentRuntime abstraction with Claude Code support ([#108](https://github.com/owainlewis/machinist/pull/108))
- Add fleet configuration and multi-repository --once evaluation ([#124](https://github.com/owainlewis/machinist/pull/124))
- Add centrally routed GitHub issue triggers ([#167](https://github.com/owainlewis/machinist/pull/167))
- Show Codex weekly limit in Factory overview ([#198](https://github.com/owainlewis/machinist/pull/198))

### Fixes

- fix(cli): report daemon startup progress ([#29](https://github.com/owainlewis/machinist/pull/29))
- fix(init): quote workflow staging command ([#30](https://github.com/owainlewis/machinist/pull/30))
- fix: support sha2 0.11 digest encoding ([#92](https://github.com/owainlewis/machinist/pull/92))
- fix: retry cleanup for orphaned worktrees ([#110](https://github.com/owainlewis/machinist/pull/110))
- fix: restore GitHub issue source polling ([#112](https://github.com/owainlewis/machinist/pull/112))
- fix(v2): stabilize control plane UI ([#153](https://github.com/owainlewis/machinist/pull/153))
- fix(ui): summarize agent progress events ([#178](https://github.com/owainlewis/machinist/pull/178))
- Fix malformed sentence in worker prompt ([#179](https://github.com/owainlewis/machinist/pull/179))
- fix: classify schedule catch-up by minute ([#193](https://github.com/owainlewis/machinist/pull/193))
- fix: harden legacy migration recovery ([#195](https://github.com/owainlewis/machinist/pull/195))
- fix(worker): coordinate repositories independently ([#204](https://github.com/owainlewis/machinist/pull/204))
- fix: protect sqlite database files ([#217](https://github.com/owainlewis/machinist/pull/217))
- fix: stabilize macOS worker cleanup and update dependencies ([#247](https://github.com/owainlewis/machinist/pull/247))
- fix: run real worker tests under the race detector ([#320](https://github.com/owainlewis/machinist/pull/320))
- fix: stop timeUntil over-rounding across unit boundaries ([#331](https://github.com/owainlewis/machinist/pull/331))
- fix: default the primary worker runtime from runtimes ([#332](https://github.com/owainlewis/machinist/pull/332))
- fix(controlplane): return 413 for oversized JSON requests ([#378](https://github.com/owainlewis/machinist/pull/378))
- fix: report control-plane listening after bind ([#379](https://github.com/owainlewis/machinist/pull/379))
- fix: keep latest Analytics status authoritative ([#381](https://github.com/owainlewis/machinist/pull/381))
- fix: make foreman resume existing work ([#383](https://github.com/owainlewis/machinist/pull/383))
- fix(web): refine navigation logo sizing ([#387](https://github.com/owainlewis/machinist/pull/387))
- fix: remove Foreman repair-attempt cap ([#398](https://github.com/owainlewis/machinist/pull/398))
- fix(runner): collect usage from legacy Codex configs ([#400](https://github.com/owainlewis/machinist/pull/400))
- fix: remove Foreman repair-attempt cap ([#401](https://github.com/owainlewis/machinist/pull/401))

### Other

- feat: bootstrap config validation (#1) ([#11](https://github.com/owainlewis/machinist/pull/11))
- feat: load and validate workflows (#2) ([#12](https://github.com/owainlewis/machinist/pull/12))
- feat: run workflows with Codex ([#13](https://github.com/owainlewis/machinist/pull/13))
- feat: persist task and run ledger (#3) ([#14](https://github.com/owainlewis/machinist/pull/14))
- feat: poll GitHub ready tickets (#4) ([#16](https://github.com/owainlewis/machinist/pull/16))
- feat: dispatch ready tickets to Codex (#6) ([#18](https://github.com/owainlewis/machinist/pull/18))
- feat(cli): inspect and cancel Factory runs (#7) ([#19](https://github.com/owainlewis/machinist/pull/19))
- feat(supervision): recover interrupted agent runs (#8) ([#20](https://github.com/owainlewis/machinist/pull/20))
- docs: strengthen ticket verification workflow ([#21](https://github.com/owainlewis/machinist/pull/21))
- feat: run scheduled workflows through durable queue ([#22](https://github.com/owainlewis/machinist/pull/22))
- docs: prove reliable local v1 ([#25](https://github.com/owainlewis/machinist/pull/25))
- feat(cli): add safe repository initialization ([#27](https://github.com/owainlewis/machinist/pull/27))
- docs(readme): explain global installation ([#28](https://github.com/owainlewis/machinist/pull/28))
- feat(daemon): report task lifecycle progress ([#32](https://github.com/owainlewis/machinist/pull/32))
- Separate workflow creation from repository initialization ([#33](https://github.com/owainlewis/machinist/pull/33))
- docs(workflow): structure ticket delivery steps ([#34](https://github.com/owainlewis/machinist/pull/34))
- docs(design): define single-repository Factory v1 ([#35](https://github.com/owainlewis/machinist/pull/35))
- docs: add software factory article diagrams ([#36](https://github.com/owainlewis/machinist/pull/36))
- feat(cli): make Factory repository-local ([#44](https://github.com/owainlewis/machinist/pull/44))
- feat(github): require exact ticket approval ([#45](https://github.com/owainlewis/machinist/pull/45))
- feat: make Factory own task worktrees ([#46](https://github.com/owainlewis/machinist/pull/46))
- feat: add effect-scoped agent commands ([#47](https://github.com/owainlewis/machinist/pull/47))
- refactor: delegate GitHub work to agents ([#49](https://github.com/owainlewis/machinist/pull/49))
- feat: run workflows from GitHub Project states ([#51](https://github.com/owainlewis/machinist/pull/51))
- feat: run project tasks in Docker sandboxes ([#52](https://github.com/owainlewis/machinist/pull/52))
- feat: support implementation review re-entry ([#53](https://github.com/owainlewis/machinist/pull/53))
- docs: explain idle poll verification ([#55](https://github.com/owainlewis/machinist/pull/55))
- feat: prove sandboxed Factory v1 end to end ([#57](https://github.com/owainlewis/machinist/pull/57))
- chore: configure Factory for its own repository ([#58](https://github.com/owainlewis/machinist/pull/58))
- feat: support configurable execution modes ([#59](https://github.com/owainlewis/machinist/pull/59))
- feat(cli): run the continuous daemon ([#60](https://github.com/owainlewis/machinist/pull/60))
- feat: simplify Factory around explicit triggers ([#61](https://github.com/owainlewis/machinist/pull/61))
- docs: strengthen default factory workflows ([#62](https://github.com/owainlewis/machinist/pull/62))
- docs: align repository with Factory vision ([#63](https://github.com/owainlewis/machinist/pull/63))
- feat: add repeatable Factory demo ([#64](https://github.com/owainlewis/machinist/pull/64))
- chore: prepare repository for open source ([#66](https://github.com/owainlewis/machinist/pull/66))
- chore(deps): bump sha2 from 0.10.9 to 0.11.0 ([#67](https://github.com/owainlewis/machinist/pull/67))
- chore(deps): bump serde_json from 1.0.150 to 1.0.151 ([#68](https://github.com/owainlewis/machinist/pull/68))
- chore(deps): bump cron from 0.15.0 to 0.17.0 ([#69](https://github.com/owainlewis/machinist/pull/69))
- chore(deps): bump anyhow from 1.0.103 to 1.0.104 ([#70](https://github.com/owainlewis/machinist/pull/70))
- chore(deps): bump tokio from 1.53.0 to 1.53.1 ([#71](https://github.com/owainlewis/machinist/pull/71))
- feat: add command-backed issue sources ([#72](https://github.com/owainlewis/machinist/pull/72))
- feat: add jiractrl source adapter ([#74](https://github.com/owainlewis/machinist/pull/74))
- Store runtime state under ~/.factory ([#75](https://github.com/owainlewis/machinist/pull/75))
- chore(config): remove unreachable legacy tests ([#76](https://github.com/owainlewis/machinist/pull/76))
- feat: schedule Dependabot merges ([#77](https://github.com/owainlewis/machinist/pull/77))
- feat: label merge-ready pull requests ([#79](https://github.com/owainlewis/machinist/pull/79))
- feat: add Docker Sandbox development template ([#83](https://github.com/owainlewis/machinist/pull/83))
- feat: use Docker Sandboxes for secure workers ([#84](https://github.com/owainlewis/machinist/pull/84))
- feat: run scheduled workflows directly ([#85](https://github.com/owainlewis/machinist/pull/85))
- docs: keep the README focused on Factory's model ([#88](https://github.com/owainlewis/machinist/pull/88))
- feat: add safe state reset command ([#89](https://github.com/owainlewis/machinist/pull/89))
- feat: show safe worker progress ([#90](https://github.com/owainlewis/machinist/pull/90))
- refactor(source): decouple GitHub polling from Projects, drop author/creator trust checks ([#94](https://github.com/owainlewis/machinist/pull/94))
- docs: redraw development lifecycle as cycle ([#95](https://github.com/owainlewis/machinist/pull/95))
- feat(cli): format human-readable tables ([#96](https://github.com/owainlewis/machinist/pull/96))
- docs: adopt AI-native lifecycle terms ([#97](https://github.com/owainlewis/machinist/pull/97))
- docs: simplify lifecycle diagram ([#98](https://github.com/owainlewis/machinist/pull/98))
- feat: flatten default workflows ([#99](https://github.com/owainlewis/machinist/pull/99))
- feat: add configurable ticket classification workflow ([#101](https://github.com/owainlewis/machinist/pull/101))
- test: isolate workflow fixture data home ([#103](https://github.com/owainlewis/machinist/pull/103))
- docs: redraw README workflow diagrams ([#113](https://github.com/owainlewis/machinist/pull/113))
- chore(deps): bump clap from 4.6.2 to 4.6.4 ([#115](https://github.com/owainlewis/machinist/pull/115))
- chore(deps): bump tokio-util from 0.7.18 to 0.7.19 ([#116](https://github.com/owainlewis/machinist/pull/116))
- chore(deps): bump toml_edit from 0.23.10+spec-1.0.0 to 0.25.13+spec-1.1.0 ([#118](https://github.com/owainlewis/machinist/pull/118))
- chore(deps): bump toml from 0.9.12+spec-1.1.0 to 1.1.3+spec-1.1.0 ([#119](https://github.com/owainlewis/machinist/pull/119))
- Make fleet execution and recovery repository-safe ([#125](https://github.com/owainlewis/machinist/pull/125))
- feat: add continuous fleet supervision ([#126](https://github.com/owainlewis/machinist/pull/126))
- feat(fleet): add operator lifecycle controls ([#127](https://github.com/owainlewis/machinist/pull/127))
- docs: define the Factory V2 MVP architecture ([#128](https://github.com/owainlewis/machinist/pull/128))
- feat: serve V2 coordination through the Go control plane ([#134](https://github.com/owainlewis/machinist/pull/134))
- chore(deps): bump modernc.org/sqlite from 1.38.2 to 1.55.0 ([#135](https://github.com/owainlewis/machinist/pull/135))
- feat: add the V2 control-plane UI ([#137](https://github.com/owainlewis/machinist/pull/137))
- feat(worker): add V2 local Codex execution ([#138](https://github.com/owainlewis/machinist/pull/138))
- feat(worker): make V2 execution crash-safe ([#139](https://github.com/owainlewis/machinist/pull/139))
- feat: ship the local V2 control plane workflow ([#140](https://github.com/owainlewis/machinist/pull/140))
- build: separate V2 UI and operator builds ([#146](https://github.com/owainlewis/machinist/pull/146))
- refactor(ui): split V2 control-plane views ([#147](https://github.com/owainlewis/machinist/pull/147))
- refactor(worker): split manager lifecycle files ([#148](https://github.com/owainlewis/machinist/pull/148))
- feat(controlplane): paginate task and event history ([#149](https://github.com/owainlewis/machinist/pull/149))
- feat(controlplane): add safe history deletion ([#150](https://github.com/owainlewis/machinist/pull/150))
- feat(v2): add Claude Code workers ([#151](https://github.com/owainlewis/machinist/pull/151))
- docs(v2): design GitHub issue ingest ([#152](https://github.com/owainlewis/machinist/pull/152))
- docs(v2): define reusable workflow contract ([#154](https://github.com/owainlewis/machinist/pull/154))
- docs: design unified Factory CLI ([#155](https://github.com/owainlewis/machinist/pull/155))
- feat(ui): polish control plane design ([#156](https://github.com/owainlewis/machinist/pull/156))
- feat: add Factory metrics and retire Rust prototype ([#157](https://github.com/owainlewis/machinist/pull/157))
- chore(deps): bump actions/setup-node from 6 to 7 ([#158](https://github.com/owainlewis/machinist/pull/158))
- chore(deps): bump golang.org/x/sys from 0.46.0 to 0.47.0 ([#159](https://github.com/owainlewis/machinist/pull/159))
- chore(deps): bump actions/upload-artifact from 6 to 7 ([#160](https://github.com/owainlewis/machinist/pull/160))
- docs: consolidate architecture documentation ([#161](https://github.com/owainlewis/machinist/pull/161))
- feat: add issue queue polling ([#163](https://github.com/owainlewis/machinist/pull/163))
- docs: propose global reusable phases ([#164](https://github.com/owainlewis/machinist/pull/164))
- docs: add Jira design review use case ([#165](https://github.com/owainlewis/machinist/pull/165))
- Isolate worker attempts from remote base branches ([#168](https://github.com/owainlewis/machinist/pull/168))
- Rebuild the control plane UI as one minimal layer ([#170](https://github.com/owainlewis/machinist/pull/170))
- Centre the delegate dialog instead of sliding it in ([#171](https://github.com/owainlewis/machinist/pull/171))
- feat: add centrally managed repository fleet ([#172](https://github.com/owainlewis/machinist/pull/172))
- docs: define reusable Workflows and typed Automations ([#176](https://github.com/owainlewis/machinist/pull/176))
- feat(worker): default data directory from config ([#181](https://github.com/owainlewis/machinist/pull/181))
- feat(control-plane): manage repositories in UI ([#188](https://github.com/owainlewis/machinist/pull/188))
- feat: add versioned reusable workflows ([#189](https://github.com/owainlewis/machinist/pull/189))
- feat: add GitHub issue automations ([#190](https://github.com/owainlewis/machinist/pull/190))
- feat: add GitHub pull-request automations ([#191](https://github.com/owainlewis/machinist/pull/191))
- feat: add scheduled workflow automations ([#192](https://github.com/owainlewis/machinist/pull/192))
- feat: consolidate Factory configuration ([#194](https://github.com/owainlewis/machinist/pull/194))
- refactor: use titles for workflows and automations ([#196](https://github.com/owainlewis/machinist/pull/196))
- feat(worker): support configurable agent pools ([#205](https://github.com/owainlewis/machinist/pull/205))
- chore: add focused staticcheck gate ([#216](https://github.com/owainlewis/machinist/pull/216))
- ci: enforce patched Go toolchains ([#218](https://github.com/owainlewis/machinist/pull/218))
- docs: define main branch protection policy ([#219](https://github.com/owainlewis/machinist/pull/219))
- ci: harden dependency update automation ([#220](https://github.com/owainlewis/machinist/pull/220))
- feat: add safe sqlite backup and restore ([#221](https://github.com/owainlewis/machinist/pull/221))
- feat: add reproducible release pipeline ([#223](https://github.com/owainlewis/machinist/pull/223))
- feat: add macOS CI coverage ([#224](https://github.com/owainlewis/machinist/pull/224))
- feat: improve automation runbook experience ([#225](https://github.com/owainlewis/machinist/pull/225))
- docs: define software factory direction ([#226](https://github.com/owainlewis/machinist/pull/226))
- docs: simplify software factory v1 ([#248](https://github.com/owainlewis/machinist/pull/248))
- feat: add multi-runtime local runners ([#250](https://github.com/owainlewis/machinist/pull/250))
- Define the v1 project workflow and labels ([#251](https://github.com/owainlewis/machinist/pull/251))
- feat: add shared agent definitions ([#252](https://github.com/owainlewis/machinist/pull/252))
- feat: run a definition once against one repository ([#253](https://github.com/owainlewis/machinist/pull/253))
- feat: run one prompt across multiple repositories ([#254](https://github.com/owainlewis/machinist/pull/254))
- feat: track Run health and engineering metrics ([#255](https://github.com/owainlewis/machinist/pull/255))
- feat: run Definitions on a schedule ([#256](https://github.com/owainlewis/machinist/pull/256))
- feat: run jobs on remote VMs ([#257](https://github.com/owainlewis/machinist/pull/257))
- feat: run Definitions from GitHub webhooks ([#258](https://github.com/owainlewis/machinist/pull/258))
- chore(deps): bump modernc.org/sqlite from 1.55.0 to 1.56.0 in the go-minor-and-patch group ([#260](https://github.com/owainlewis/machinist/pull/260))
- chore(deps): bump lucide-react from 1.28.0 to 1.29.0 in /web in the npm-production group ([#261](https://github.com/owainlewis/machinist/pull/261))
- chore(deps-dev): bump the npm-development group in /web with 2 updates ([#262](https://github.com/owainlewis/machinist/pull/262))
- chore(deps-dev): bump globals from 16.5.0 to 17.9.0 in /web ([#265](https://github.com/owainlewis/machinist/pull/265))
- feat: upgrade existing Factory data without losing history ([#266](https://github.com/owainlewis/machinist/pull/266))
- docs: define optional Temporal orchestration direction ([#267](https://github.com/owainlewis/machinist/pull/267))
- refactor: align worker and work terminology ([#268](https://github.com/owainlewis/machinist/pull/268))
- docs: add GitHub project setup guides ([#270](https://github.com/owainlewis/machinist/pull/270))
- docs: design routines product model ([#271](https://github.com/owainlewis/machinist/pull/271))
- feat: replace product model with routines ([#273](https://github.com/owainlewis/machinist/pull/273))
- feat: add durable Cloud Run agent experiment ([#275](https://github.com/owainlewis/machinist/pull/275))
- docs: design elastic Cloud Run agents ([#276](https://github.com/owainlewis/machinist/pull/276))
- docs: define Cloud Run authentication ([#277](https://github.com/owainlewis/machinist/pull/277))
- docs: add visual Cloud Run agent design ([#288](https://github.com/owainlewis/machinist/pull/288))
- docs: add developer preview disclaimer ([#289](https://github.com/owainlewis/machinist/pull/289))
- feat: restore dashboard run metrics ([#290](https://github.com/owainlewis/machinist/pull/290))
- feat: add execution profile routing ([#291](https://github.com/owainlewis/machinist/pull/291))
- feat: rename the operator model to Task, Run, and Session ([#321](https://github.com/owainlewis/machinist/pull/321))
- test: cover the worker supervisor and event upload paths ([#323](https://github.com/owainlewis/machinist/pull/323))
- feat: add Factory open-source front door ([#334](https://github.com/owainlewis/machinist/pull/334))
- feat: make Work the primary software view ([#335](https://github.com/owainlewis/machinist/pull/335))
- docs: design agent-directed software factory ([#337](https://github.com/owainlewis/machinist/pull/337))
- feat: add unified Factory CLI ([#346](https://github.com/owainlewis/machinist/pull/346))
- feat: persist Work lifecycle ([#347](https://github.com/owainlewis/machinist/pull/347))
- feat: add sequential pipeline templates ([#348](https://github.com/owainlewis/machinist/pull/348))
- feat: add scoped agent updates ([#349](https://github.com/owainlewis/machinist/pull/349))
- feat: add multi-item build admission ([#350](https://github.com/owainlewis/machinist/pull/350))
- feat: run procedures across repository fleets ([#351](https://github.com/owainlewis/machinist/pull/351))
- feat: resume Work from durable checkpoints ([#352](https://github.com/owainlewis/machinist/pull/352))
- feat: replace Factory with Machinist ([#368](https://github.com/owainlewis/machinist/pull/368))
- chore(deps): bump the npm-production group in /internal/controlplane/web with 2 updates ([#369](https://github.com/owainlewis/machinist/pull/369))
- chore(deps): bump lucide-react from 0.544.0 to 1.33.0 in /internal/controlplane/web ([#370](https://github.com/owainlewis/machinist/pull/370))
- docs: present Machinist as a software factory ([#371](https://github.com/owainlewis/machinist/pull/371))
- docs: improve README diagram readability ([#372](https://github.com/owainlewis/machinist/pull/372))
- docs: explain the extensible software factory ([#373](https://github.com/owainlewis/machinist/pull/373))
- feat: add local startup recipes ([#374](https://github.com/owainlewis/machinist/pull/374))
- feat: add portable Machinist agent skill ([#385](https://github.com/owainlewis/machinist/pull/385))
- feat: collect and report Codex token usage ([#389](https://github.com/owainlewis/machinist/pull/389))
- feat: add board view to runs ([#390](https://github.com/owainlewis/machinist/pull/390))
- feat: add task-level analytics KPIs ([#393](https://github.com/owainlewis/machinist/pull/393))
- feat: add scheduled Shepherd for opt-in merges ([#394](https://github.com/owainlewis/machinist/pull/394))
- feat(site): rebuild product landing page ([#395](https://github.com/owainlewis/machinist/pull/395))
- feat(control-plane): show connected workers ([#399](https://github.com/owainlewis/machinist/pull/399))
- feat(control-plane): compact run cards and show models ([#402](https://github.com/owainlewis/machinist/pull/402))
- feat(control-plane): limit concurrent managed jobs ([#403](https://github.com/owainlewis/machinist/pull/403))
- feat: add managed job triggers ([#404](https://github.com/owainlewis/machinist/pull/404))
- feat(control-plane): improve run lifecycle UI ([#405](https://github.com/owainlewis/machinist/pull/405))
- feat(control-plane): show GitHub issue titles on runs ([#415](https://github.com/owainlewis/machinist/pull/415))
- feat(cli): add release installer and updater ([#418](https://github.com/owainlewis/machinist/pull/418))
