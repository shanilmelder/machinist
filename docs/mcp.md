# MCP

A bot or assistant can connect to Machinist over [Model Context Protocol](https://modelcontextprotocol.io) (Streamable HTTP, JSON-RPC 2.0) at `POST /mcp` on the control plane, using the same bearer tokens as the run API.

## Create a scoped token

Give each bot its own token so it can be revoked on its own. Create one in **Settings → Tokens** in the web app (`Bot — run & inspect (MCP / API)` or `Bot — read-only (MCP / API)`), or via the CLI:

```sh
# Can list jobs, list automations, read stats, inspect jobs and read output, plus run, approve, deny, pause, resume, rerun and cancel jobs.
machinist token create grokbot --scope run

# Read-only access: list jobs, list automations, read stats, inspect jobs and read output.
machinist token create watcher --scope read
```

Existing unscoped operator tokens keep full access, including MCP. Runner tokens cannot use MCP. Scoped tokens cannot sign in to the web app, manage tokens, or connect repositories.

Revoke one token without affecting any other:

```sh
machinist token revoke grokbot
```

## Connect

Send JSON-RPC 2.0 requests to `POST $MACHINIST_URL/mcp` with `Authorization: Bearer $TOKEN`:

```sh
curl -sS -X POST "$MACHINIST_URL/mcp" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

## Tools

| Tool | Scope | Purpose |
| --- | --- | --- |
| `list_jobs` | `read` | List jobs newest first, optionally filtered by `repo`, `state` (`queued`, `running`, `waiting`, `paused`, `waiting_for_ci`, `needs_you`, `done`, `failed`, `cancelled`), `source` (including `trigger`) and `limit`; includes optional `base_branch`, `gate`, `parent_id`, and `merge_gate` |
| `list_automations` | `read` | List automations with their optional `base_branch`, schedule, `next_due` and `last_job` |
| `run_job` | `run` | Start a job by `automation` name, or a custom job with a `project` and `prompt`. Pass `repo` instead of `project` to put the job in that repository's [project](projects.md). Optional: `base_branch` to fork from and target a non-default branch, `pipeline` (legacy alias `preset`), `vars` string map of pipeline inputs, `harness`, `model`, `key`. `repo` stays a top-level argument and is not passed inside `vars` |
| `get_job` | `read` | Get a job's `state` (including `waiting`, `waiting_for_ci` and `needs_you`), optional `base_branch`, `vars`, `steps`, `current_step`, `latest_action`, `gate` (`step`, `message`, `details`, `waiting_since`, `timeout_at`, plus decision fields once decided), `parent_id`, `children`, `pr_url`, optional `merge_gate` (`decision`, `risk`, `reason`) and summary |
| `get_job_output` | `read` | Read decoded run output, optionally filtered by `step` or tailed incrementally with `after` |
| `approve_job` | `run` | Approve a job paused at an approval gate (`id`, optional `reason`) so it resumes from the next step |
| `deny_job` | `run` | Deny a job paused at an approval gate (`id`, optional `reason`), cancelling the job |
| `pause_job` | `run` | Pause a `queued` or `running` job (`id`). A running job finishes its current step, saves a checkpoint, and stops before the next one |
| `resume_job` | `run` | Resume a `paused` job (`id`) from the step it stopped before |
| `cancel_job` | `run` | Cancel an active (`queued`, `running`, `waiting`, or `paused`) job; its pull request stays open |
| `rerun_job` | `run` | Start a new attempt for an ended job (`job_id`) |
| `get_stats` | `read` | Get Dashboard throughput, PR merge rate, cycle time and spend metrics (optional `days`, `repo`) |

Every job belongs to a project. `run_job` with neither `automation` nor a `project` (or `repo`)
and `prompt` fails with `provide either automation, or a project (or repo) and a prompt`. A
repository with no project, an unknown project, or a project and a different repository fail
with the errors listed in [Projects](projects.md#how-each-source-finds-a-jobs-project).
