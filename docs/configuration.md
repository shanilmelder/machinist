# Configuration

There are three places to configure Machinist: the control plane's `config.yaml`, each runner's
`runner.yaml`, and the [pipelines and agents](factory.md), which you edit in the web app under
Settings → Pipelines and agents and which live in the database. Both files are YAML. An unknown key
stops startup and names the key and its line. A file left over in TOML stops startup too,
and says to rewrite it as YAML.

Machinist reads `config.yaml` or `runner.yaml` from the current directory, or the file
`--config` names. Keep that directory in git, and start Machinist from it.
`machinist init [directory]` writes commented copies there.

Relative paths in either file are read from the file's own directory. By default
everything Machinist writes goes under `.machinist/` beside the config: the database, the
runner token and run workspaces. `init` adds `.machinist/` to `.gitignore`. Point
`database` or `data_directory` elsewhere, such as `/var/lib/machinist`, to keep state off
the checkout. Secrets never go in these files: tokens come from the environment or a token
file.

```text
my-machinist/          a git repository
  config.yaml          the control plane
  runner.yaml          a runner
  .machinist/          state, ignored by git: the database and tokens
```

Pipelines, agents, scripts and shared prompts are not files here. They are in the control
plane's database, so back it up. A pipeline can extend another and override `harness` and
`model` at the pipeline or step level without duplicating agents or scripts. See
[Pipelines and agents](factory.md) and
[Extending pipelines and overriding harness or model](factory.md#extending-pipelines-and-overriding-harness-or-model).

## Control plane: config.yaml

The control plane reads its GitHub token from `GH_TOKEN`, unless `github.app` is set. Then
it makes short-lived tokens from the [GitHub App](github-app.md) for its own calls and for
each run, and needs no `GH_TOKEN`.

```yaml
server:
  listen: 127.0.0.1:7331
  # public_url: https://machinist.example.com
  database: .machinist/tickets.db
  factory: factory            # imported once, on the first start
  default_pipeline: default   # sets the default pipeline on the first start
  run_timeout: 60m
  # retention_days: 30
  # checkpoint_retention_days: 7
  # tls_cert: /etc/machinist/tls.crt
  # tls_key: /etc/machinist/tls.key

github:
  handle: machinist-bot
  repositories: [owner/name]
  auto_merge: true
  steward_retries: 2

# github_issues:
#   label: machinist
#   allowed_users: [your-github-login]
#   # repositories: [owner/name]
#   # pipeline: default
#   # in_progress_label: in-progress
#   # poll_seconds: 60
#   # max_jobs_per_hour: 10

# azure_devops:
#   organization: contoso
#   repositories: [Project/repository]
#   # pat_env: AZURE_DEVOPS_PAT

# notify:
#   webhook: https://hooks.slack.com/services/...
```

| Key | Meaning |
| --- | --- |
| `listen` | Address for the UI, API and runners. Defaults to `127.0.0.1:7331` (or `:$PORT` when `PORT` is set on Cloud Run or with `public_url`). On loopback, requests whose Host is not `localhost`, `127.0.0.1` or `[::1]` get 421, blocking DNS rebinding |
| `runner_image` | Optional. The runner image people pull to run a runner in Docker, such as `registry.example.com/machinist/runner`. The sample runner on the Runners page runs jobs in it, and runs the runner itself in the `runner-docker` image beside it. Both are tagged with the control plane's version unless this names a tag of its own. With a digest, or a name that doesn't end in `runner`, the sample can't tell the second image and leaves both to fill in |
| `public_url` | Base URL of the web app, such as `https://machinist.example.com`. Used for GitHub OAuth callbacks, invite links, and job links in webhook posts (`<public_url>/#/jobs/<id>`) |
| `trusted_proxy_hops` | Number of reverse proxies in front of the control plane (`0` to `10`, default `0`). Set `1` on Cloud Run, or `2` behind an HTTPS Load Balancer |
| `database` | SQLite file path (default `.machinist/tickets.db`) or a PostgreSQL URL (`postgres://` or `postgresql://`). Overridden by the `DATABASE_URL` environment variable. Back this up |
| `factory` | A factory folder to import on the first start (default `factory`). Read once, if it exists, when the database has never imported pipelines; otherwise the starter set is imported. Never read again. See [Moving from a factory folder](factory.md#moving-from-a-factory-folder) |
| `default_pipeline` | Sets the default pipeline on the first start only (legacy alias: `default_preset`). After that the default is kept in the database: change it with **Make default** in Settings → Pipelines and agents or `PUT /api/v1/settings/default-pipeline`. The default cannot declare required [pipeline inputs](factory.md#pipeline-inputs) (inputs with no default) |
| `run_timeout` | The deadline for one run, when its pipeline sets none |
| `retention_days` | Days to keep finished run activity events, saved patches, and progress rows for inactive tickets (`1` to `3650`, default `30`). Pruned hourly on the control plane leader while preserving tickets, runs, stages, and active jobs (`working`, `waiting`, `pr_ready`) |
| `checkpoint_retention_days` | Days to keep workspace checkpoints for terminal/non-waiting tickets (`1` to `3650`, default `7`). Superseded checkpoints are also cleaned up immediately when a ticket finishes or a newer run succeeds; a cancelled ticket keeps its latest one, so it can be retried from where it stopped, until this many days pass; active `waiting` gates and resumable active jobs are never pruned |
| `tls_cert`, `tls_key` | Serve HTTPS, and mark the sign-in cookie Secure |
| `auth.github.enabled` | Turn on GitHub OAuth sign-in for people. Needs `GITHUB_OAUTH_CLIENT_ID` and `GITHUB_OAUTH_CLIENT_SECRET` in the environment |
| `auth.disable_token_signin` | Turn off token sign-in at `POST /api/v1/session`. Defaults to `true` when people sign in with GitHub, Microsoft or a password, and `false` otherwise |
| `auth.allow_token_only_public` | Allow token-only sign-in when `public_url` is not loopback. Defaults to `false` |
| `auth.bootstrap_admin` | First admin account: `github:<login>`, or `email:<address>` for the first Auth0 sign-in with that verified email. Overridden by `MACHINIST_BOOTSTRAP_ADMIN`. Inert after the first admin signs in |
| `auth.auth0.enabled` | Turn on [Auth0 sign-in](sign-in.md#sign-in-with-auth0), as the only way people sign in: `auth.github`, `auth.microsoft` and `auth.password` must be off. Needs `AUTH0_CLIENT_ID` and `AUTH0_CLIENT_SECRET` in the environment |
| `auth.auth0.domain` | The Auth0 tenant's domain, such as `acme.eu.auth0.com`, or its custom domain |
| `auth.auth0.roles_claim` | The ID token claim listing the person's Auth0 roles. Default `https://machinist/roles` |
| `auth.auth0.roles` | Map of Auth0 role names to Machinist roles (`admin`, `member`, `viewer`). Empty: Auth0 roles named `admin`, `member` and `viewer` count. A person with several gets the greatest; one with none cannot sign in |
| `auth.auth0.teams_claim` | Optional. The ID token claim listing the person's Machinist teams, by name or label. Set, teams take their members from Auth0 alone, at each sign-in |
| `auth.auth0.manage_users` | Keep Machinist's people [in Auth0](sign-in.md#keep-people-in-auth0): an invite makes the Auth0 user, and roles, teams and disabling set on **Settings** are written to Auth0. Each Machinist role must then come from one Auth0 role in `roles`. The application needs the Management API |
| `auth.auth0.connection` | The Auth0 database connection invited people are made in. Default `Username-Password-Authentication` |
| `auth.auth0.management_domain` | The tenant's own domain, such as `acme.eu.auth0.com`, when `domain` is a custom domain: the Management API answers only there. Default `domain` |
| `auth.microsoft.enabled` | Turn on [Microsoft sign-in](sign-in.md#sign-in-with-microsoft) for people. Needs `MICROSOFT_OAUTH_CLIENT_ID` and `MICROSOFT_OAUTH_CLIENT_SECRET` in the environment. People join through an email invite's link |
| `auth.password.enabled` | Turn on [email and password sign-in](sign-in.md#sign-in-with-an-email-and-password). People choose a password through an email invite's link, or add one on My Account. Reset links go out by email when a mail server is set up, or come from `machinist user reset-password` |
| `auth.microsoft.tenants` | Optional. The tenant IDs whose accounts may sign in with Microsoft. `9188040d-6c67-4c5b-b112-36a304b66dad` stands for personal Microsoft accounts. Empty lets any account try |
| `email.smtp_host`, `email.smtp_port`, `email.from`, `email.username` | Optional. The mail server [invite links](sign-in.md#invite-emails) are sent through. Port `587` (the default) needs STARTTLS; `465` speaks TLS. The password goes in `MACHINIST_SMTP_PASSWORD`. Without this, an admin can set up a mail server on Settings → Members |
| `github.handle` | The bot's login. Use a dedicated account. With a GitHub App, runs commit as the app's bot account instead |
| `github.repositories` | Repositories Machinist works on. You can also add them on Settings → Repositories, with no restart. Automations and `linear.projects` / `linear.teams` can use repositories listed here or added on Settings → Repositories. A job also needs a [project](projects.md) for its repository |
| `github.auto_merge` | Controls auto-merge for pull requests. On (`true`) by default: the control plane merges low-risk pull requests once checks pass, `review` accepted the change, and `merge-gate` approved them as `low` risk. Medium- and high-risk pull requests stay open for a person. Set `false` for **observe mode**: `merge-gate` comments its verdict without merging. Steps see it as `MACHINIST_AUTO_MERGE` |
| `github.steward_retries` | Maximum automatic **PR Steward** retries per job when an open pull request fails CI or hits a merge conflict (`DIRTY` or a conflicting branch update). Defaults to `2`; `0` disables; max `5`. Never runs if a person pushed commits after the review |
| `github.app.id` | The [GitHub App](github-app.md)'s App ID. Gives each run a short-lived token |
| `github.app.private_key_file` | The app's private key file. Keep it out of git |
| `github.user_apps` | Optional. A [GitHub App for each person](github-app.md#an-app-for-each-person), by the GitHub login they sign in with, each with `id` and `private_key_file`. Their jobs use their app alone |
| `github_issues.label` | Optional trigger label on open GitHub issues that queues a job. Defaults to `machinist`. See [GitHub Issues](github-issues.md) |
| `github_issues.allowed_users` | Required non-empty list of GitHub logins when `github_issues` is configured. Machinist inspects each issue's timeline (`labeled` events) and only starts jobs for issues labeled by an allowed user (failing closed when the actor is unknown). Comments by allowed users after job start trigger follow-up runs |
| `github_issues.repositories` | Optional: poll only these of the connected GitHub repositories (from `github.repositories` or **Settings → Repositories**) for labeled issues. Defaults to every connected GitHub repository, read at each poll |
| `github_issues.pipeline` | Optional pipeline for GitHub Issues jobs (legacy alias: `github_issues.preset`). Defaults to the default pipeline. Cannot declare required [pipeline inputs](factory.md#pipeline-inputs) (inputs with no `default:`) |
| `github_issues.in_progress_label` | Optional label added while Machinist is actively working on an issue and removed when the job returns, fails, or finishes |
| `github_issues.poll_seconds` | How often Machinist polls GitHub Issues, in seconds. Minimum `10`, defaults to `60` |
| `github_issues.max_jobs_per_hour` | Maximum number of jobs GitHub Issues can start per hour, for each [team](teams.md#jobs-per-hour). Defaults to `10` |
| `azure_devops.organization` | The dev.azure.com organization Machinist connects to: its own sign-in, `user_pats` and Azure Boards are for it. Repositories in other organizations are reached with the token each job's owner links for that organization on My Account. Azure DevOps is off until it is set. Changing `azure_devops` needs a restart. See [Azure DevOps](azure-devops.md) |
| `azure_devops.repositories` | Optional. Azure Repos repositories Machinist works on, as `project/repository` or a clone address. Each is named in full, `dev.azure.com/<organization>/<project>/<repository>`. They can also be added on Settings → Repositories |
| `azure_devops.pat_env` | The environment variable holding a personal access token with Code read and write scope. Defaults to `AZURE_DEVOPS_PAT`. Set this or `service_principal`, not both. May be left unset with `user_pats` |
| `azure_devops.own_tokens_only` | Optional. Machinist has no Azure DevOps sign-in of its own: each job signs in with its owner's token, linked on My Account or in `user_pats`. Needs `MACHINIST_SECRET_KEY` unless `user_pats` is set |
| `azure_devops.user_pats` | Optional. [A token for each person](azure-devops.md#a-token-for-each-person): the environment variable holding it, by the GitHub login they sign in with. Their jobs use their token alone |
| `azure_devops.organizations.<name>.pat_env` | Optional. The environment variable holding Machinist's own token for another organization, for work there no one linked a token for. See [Repositories in other organizations](azure-devops.md#repositories-in-other-organizations) |
| `azure_devops.organizations.<name>.boards.*` | Optional. That organization's Azure Boards, read with its `pat_env` token; the same settings as `azure_devops.boards`. See [Another organization's Boards](azure-devops.md#another-organizations-boards) |
| `azure_devops.boards.*` | Start jobs from work items tagged in [Azure Boards](azure-devops.md#azure-boards): `allowed_users` (sign-in emails), `projects` and `area_paths` (each to a repository), and optional `tag`, `in_progress_tag`, `pipeline`, `poll_seconds` and `max_jobs_per_hour` |
| `azure_devops.service_principal` | Sign in as an Entra ID app registration: `tenant_id`, `client_id`, and `client_secret_env`, the environment variable holding its client secret. Each run gets a new token |
| `azure_devops.merge_strategy` | How pull requests complete: `squash` (default), `noFastForward`, `rebase` or `rebaseMerge` |
| `azure_devops.commit_name`, `commit_email` | Optional. Who Azure DevOps runs commit as. Set both or neither; without them, runs commit as `github.handle` |
| `linear.*` | Start jobs from Linear issues. Off unless `linear.projects` or `linear.teams` is set. See [Linear](linear.md) |
| `notify.webhook` | Optional HTTP or HTTPS URL (overridden by `NOTIFY_WEBHOOK_URL`) that gets one JSON `POST` when a job pauses at an approval gate (`waiting`), needs a person on a pull request, or fails. Sends a Slack-compatible `text` field plus `ticket_id`, `title`, `repo`, `state`, `created_by`, and `url` (when `server.public_url` is set). Gate alerts include the pipeline's static `gate.message` and job URL; `gate.details`, prompts, and agent output are never sent |

### Reloading without a restart

A restart is not needed after editing `config.yaml`. Run `machinist reload` from the
configuration directory (or pass `--config`) to ask the running control plane to re-read
`config.yaml` without interrupting queued or running jobs:

```sh
machinist reload
```

`machinist reload` prints what changed. If anything in `config.yaml` is invalid, or does not
fit the pipelines (for example `linear.pipeline` names one that does not exist), the control
plane rejects the reload, keeps what it had, and returns the error. Runs already queued or
running keep the job definition they started with; new jobs use the reloaded configuration.

`machinist reload` does not touch pipelines, agents, scripts or prompts. Those take effect when
you save them in the web app or API.

To reload a remote control plane, pass `--url` and `--token` (or set `MACHINIST_URL` and
`MACHINIST_TOKEN`), or call `POST /api/v1/reload` with a full operator token.

These settings still need a control plane restart to take effect (when they differ during a
reload, `machinist reload` names them and does not apply them):

- `server.listen`
- `server.public_url`
- `server.trusted_proxy_hops`
- `server.database`
- `server.tls_cert`
- `server.tls_key`
- `auth.*`
- `email.*`
- `notify.webhook`

Environment variables read by the control plane process (`DATABASE_URL`, `GH_TOKEN`,
`GITHUB_OAUTH_CLIENT_ID`, `GITHUB_OAUTH_CLIENT_SECRET`, `MICROSOFT_OAUTH_CLIENT_ID`,
`MICROSOFT_OAUTH_CLIENT_SECRET`, `MACHINIST_SECRET_KEY`, `MACHINIST_SMTP_PASSWORD`,
`MACHINIST_BOOTSTRAP_ADMIN`, `NOTIFY_WEBHOOK_URL`, `LINEAR_CLIENT_ID`, `LINEAR_CLIENT_SECRET`,
`LINEAR_API_TOKEN`) also need a restart when changed.

`MACHINIST_SECRET_KEY` (32 random bytes in base64 or hex, such as from
`openssl rand -base64 32`) encrypts the GitHub and Azure DevOps tokens people link on My Account, the
tokens of accounts connected to [MCP servers that sign in with OAuth](factory.md#servers-that-sign-in-with-oauth),
and a mail password saved in the web app. Keep it: without it, Machinist cannot open what it
encrypted.

### Merge gate, observe mode and per-repository policy

The `default` pipeline runs a read-only `merge-gate` step after `publish` and before `merge` to
triage each pull request's blast radius before handing it to the control plane:

- **`github.auto_merge: true` (default):** Enables auto-merge for low-risk approved pull
  requests. The control plane merges a pull request only when CI checks pass, `review`
  accepted the change, and `merge-gate` approved it as `low` risk. Medium- and high-risk
  changes stay open for human review with the gate's judgment posted as a PR comment.
- **`github.auto_merge: false` (observe mode):** Runs `merge-gate` in **observe mode**. The
  gate still evaluates every pull request and posts its judgment comment (`approve` or
  `human_review`, risk level, and reason) on GitHub, while the control plane never merges the
  pull request. Use observe mode to validate and tune your merge policy before enabling
  auto-merge.
- **Per-repository override:** By default, `merge-gate` applies
  the shared prompt `prompts/merge-policy.md`, which you edit in Settings → Pipelines and
  agents. Commit `.machinist/merge-policy.md` to a repository's
  default branch to override the policy for that repository. The gate reads it from
  `origin/HEAD` rather than the PR branch, so a pull request cannot weaken its own policy.

See [Merge gate and policy](factory.md#merge-gate-and-policy) for step details and
[Merge policies](merge-policies.md) for starter templates.

## Runner: runner.yaml

See [Runners](runners.md) for each type.

| Key | Meaning |
| --- | --- |
| `control_plane` | The control plane's address |
| `token_file` | A file holding this runner's token. `MACHINIST_RUNNER_TOKEN` in the runner's environment takes its place when set, such as from a compose `.env`; steps never see it, and `env:` may not name it |
| `data_directory` | Workspaces and activity, removed after each run |
| `slots` | How many runs at once |
| `env` | Variables passed from the runner's environment to every step. See [Runners](runners.md#what-steps-can-use) |
| `login` | Give steps the OS user's home, so a tool can use its login. Local runners only |
| `docker.*` | Makes this a hardened Docker container runner (with optional `runtime: runsc` for gVisor) |
| `docker.allowed_images` | The images this runner may run jobs, steps and services in, for projects and pipelines: exact references, or ones ending in `*`. See [Project images](runners.md#project-images) and [Step images and services](runners.md#step-images-and-services) |
| `docker.lend_tools` | On unless `false`: the runner mounts its own `machinist` and agent CLIs, read-only, into every job and step container, so a job image needs only its toolchain. See [Lent tools](runners.md#lent-tools) |
| `kubernetes.*` | Makes this a Kubernetes runner |

## Tokens, invites and users

```sh
machinist token create <name>                # full operator token: web app, API and MCP
machinist token create <name> --scope run    # scoped bot token: list, inspect, run, approve, deny and cancel jobs
machinist token create <name> --scope read   # read-only bot token: list and inspect jobs
machinist token create <name> --runner       # runner token: take runs and report on them
```

```sh
machinist token list
machinist token revoke <name>
```

Admins invite people and manage roles on **Settings → Members**, which can email invite links
(see [Signing in, linked accounts and invites](sign-in.md)). When using GitHub or Microsoft
sign-in, the CLI manages team invites and users too:

```sh
machinist invite create --github <login> --role member   # admin, member, or viewer
machinist invite list
machinist invite revoke <id>

machinist user list
machinist user set-role <id-or-login> <role>
machinist user disable <id-or-login>
machinist user enable <id-or-login>
```

These commands open the database directly (SQLite or `DATABASE_URL`), so they work before the
server starts. Revoking a token or disabling a user ends their active sessions.

A full operator token can do everything except take runs. A scoped token (`read` or `run`)
cannot sign in to the web app, manage tokens, or connect repositories. A runner token can poll for runs
and report on its own runs, and gets 403 anywhere else. `init` makes the `local` runner a
runner token. A token made before tokens had roles shows as `any` in `machinist token list`
and can do both; replace it with one of each.

## API

Every route needs `Authorization: Bearer <token>` or the sign-in cookie, except `GET /healthz`,
`GET /api/v1/auth/status`, `GET /auth/github/start`, `GET /auth/github/callback`,
`GET /auth/microsoft/start`, `GET /auth/microsoft/callback`, `GET /auth/auth0/start`,
`GET /auth/auth0/callback`, `POST /api/v1/invites/prepare`,
`POST /api/v1/session`, the password routes below, and static assets. See the [design](designs/machinist-redesign.md#access)
for the routes.

With `auth.password.enabled`, `POST /api/v1/auth/password` and `{"email", "password"}` signs
in; `POST /api/v1/invites/accept-password` and `{"name", "password"}` accepts the email invite
prepared on that browser; `POST /api/v1/auth/password/forgot` and `{"email"}` emails a reset
link; and `POST /api/v1/auth/password/reset/check` and `POST /api/v1/auth/password/reset`, with
`{"token"}` and `{"token", "password"}`, use one.

A signed-in person reads their linked accounts at `GET /api/v1/me/linked-accounts`, links a
token with `POST /api/v1/me/linked-accounts/{github|azure-devops}` and `{"token": "...",
"email": "..."}` (the email is optional, and must be the account's; an Azure DevOps token also
takes `"organization"`, which defaults to `azure_devops.organization`), sets or changes their
password with `PUT /api/v1/me/password` and `{"email", "current_password", "password"}`, and
removes one with `DELETE /api/v1/me/linked-accounts/{password|github|github-token|microsoft|auth0|azure-devops}`
(`azure-devops?organization=<name>` removes one organization's token; without it, all).
`GET /auth/github/start?link=1`, `GET /auth/microsoft/start?link=1` and
`GET /auth/auth0/start?link=1` link a GitHub, Microsoft or Auth0 account to the signed-in
person. With Auth0 on, `DELETE /api/v1/session` answers `{"logout_url"}` for a signed-in member:
the browser goes there to sign out of Auth0 too. Changing a role with
`PATCH /api/v1/team/members/{id}`, and a team's members with `POST /api/v1/teams/{id}/members`
and `DELETE /api/v1/teams/{id}/members/{user}`, answer `409` when Auth0 decides them. With
`manage_users` they write the change to Auth0 instead, and answer `502` with nothing changed when
Auth0 refuses it; so do creating, regenerating and revoking an invite. `GET /api/v1/team/members`
then also lists `without_auth0`, the members who have no Auth0 user yet, and
`POST /api/v1/team/members/auth0` moves them: it answers `{"moves": [...]}`, one per member, with
an `outcome` of `made`, `found`, `skipped` or `failed`.

An admin reads the mail server invites go through at `GET /api/v1/settings/email`, sets it
with `PUT /api/v1/settings/email` and `{"smtp_host", "smtp_port", "from", "username",
"password"}` (a blank password keeps the saved one), removes it with
`DELETE /api/v1/settings/email`, and sends a test with `POST /api/v1/settings/email/test` and
`{"to": "..."}`. Making an email invite answers with `emailed`, and `email_setup_needed` when
there is no mail server.

Connected repositories are at `GET /api/v1/repositories`. An admin connects one with
`POST /api/v1/repositories` and `{"repo": "owner/name"}`, and removes one with
`DELETE /api/v1/repositories/{repo}`, where `{repo}` is `owner/name` or an Azure DevOps repository's full name. Removing a repository that a project works on
returns `409`: delete the project first. `/api/v1/projects` is for [projects](projects.md).
