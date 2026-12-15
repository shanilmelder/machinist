# Projects

Every job belongs to a project. A project is a named piece of work on one connected
repository, such as "Storefront" on `owner/storefront`. You start jobs from a project's page,
and its page is where its jobs are listed: the web app has no separate Jobs page.

## Repositories and projects

A repository is connected when it is in `github.repositories` or added on
**Settings → Repositories**. A project works on exactly one connected repository, and a
repository belongs to at most one project. So Machinist can always find a job's project from
its repository.

| Field | Meaning |
| --- | --- |
| `id` | Made from the name: lower-case words joined by dashes, at most 48 characters. `-2`, `-3` and so on are added when the ID is taken. It never changes, even when you rename the project |
| `name` | Up to 80 characters |
| `repo` | The project's repository, as `owner/name`. It cannot change. To move work to another repository, make a new project |
| `description` | Optional, up to 2000 characters |
| `image` | Optional. The container image the project's jobs run in, such as `registry.example.com/machinist/runner-go:0.1.40`. Only a Docker runner that allows it takes them. See [Project images](runners.md#project-images) |
| `created_by`, `created_at`, `updated_at` | Who made it, and when it was made and last changed |

You cannot remove a repository while a project uses it. Delete the project first.

## In the web app

Open **Projects** in the side nav, or the Projects section of the Dashboard, and select
**New project**. Pick a connected repository and give it a name.

A project's page shows its repository and description, and its jobs as a board or a list.
**New job** opens a dialog to start one; once it starts, its page opens. Admins and members can
edit a project. Only admins can delete one. Press `n` to open Projects, or, on a project's page,
to open New job.

## How each source finds a job's project

A job's project is the one the request names. Otherwise it is the project of the job's
repository.

| Source | Project |
| --- | --- |
| Web app | The project whose page you start the job from |
| [Run API](run-api.md) | `project`, or the project of `vars.repo` |
| `POST /api/v1/tickets` | `project`, or the project of `repo` |
| [MCP](mcp.md) `run_job` | `project`, or the project of `repo` |
| [Automations](factory.md#automations) | The project of the automation's `repo` |
| [Triggers and `on_merge`](factory.md#triggers-and-on_merge) | The project of the child job's repository, which is the parent's |
| [GitHub Issues](github-issues.md), [Linear](linear.md) | The project of the issue's repository |

A request that finds no project is refused with `400`:

| Error | Cause |
| --- | --- |
| `project is required` | It names neither a project nor a repository |
| `owner/repo has no project; create one for it first` | The repository has no project |
| `project "x" does not exist` | No project has that ID |
| `project "x" works on owner/a, not owner/b` | It names a project and a different repository |
| `repository "owner/repo" is not connected` | The repository is not connected |

An automation needs a repository with a project when it is saved, and is checked again each time
it fires. An issue from GitHub Issues or Linear on a
repository with no project is ignored, and the control plane logs
`machinist: <source> issue <id> ignored: invalid request: <reason>`.

## API

| Route | Scope | Does |
| --- | --- | --- |
| `GET /api/v1/projects` | `read` | Lists projects by name, as `{"projects": [...]}`. Each has `active_jobs` |
| `GET /api/v1/projects/{id}` | `read` | Returns one project with `active_jobs`. `404` if there is none |
| `POST /api/v1/projects` | `run` | Makes a project from `{"name", "repo", "description", "image"}` and returns it with `201` |
| `PATCH /api/v1/projects/{id}` | `run` | Changes `name`, `description` and `image`. Leaving `image` out keeps it, and `""` clears it. `repo` cannot change |
| `DELETE /api/v1/projects/{id}` | admin | Deletes it and returns `204` |

`run` scope means admins, members and `run` tokens.

```sh
curl -sS -X POST "$MACHINIST_URL/api/v1/projects" \
  -H "Authorization: Bearer $MACHINIST_TOKEN" \
  -d '{"name": "Storefront", "repo": "owner/storefront", "description": "The shop front end."}'
```

`POST` returns `400` when the name is missing or too long or the repository is not connected,
and `409` when the repository already belongs to a project
(`owner/repo already belongs to project "X"`).

`DELETE` returns `409` while the project has active jobs (working, waiting at a gate, or with a
pull request ready), or while any automation, from a file or the web app, uses its
repository. Ended jobs keep their `project_id`.

Creating, editing and deleting a project write the audit events `project.created`,
`project.updated` and `project.deleted`.

Jobs carry their project too: `project` in the [run API](run-api.md), and `project_id` in
`GET /api/v1/tickets`, which `?project=<id>` filters.

## Upgrading

On first start after an upgrade, Machinist makes one project for each repository that already
has jobs or automations. It names each after the part of the repository after `owner/`, sets
`created_by` to `upgrade`, and puts the existing jobs in it. It does this once; later starts
change nothing. Rename the projects whenever you like.

The old `projects` table, which listed connected repositories, is renamed `repositories`
(SQLite when it opens, PostgreSQL in migration v12).
