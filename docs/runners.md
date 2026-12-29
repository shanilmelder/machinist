# Runners

A runner takes jobs from the control plane and runs their steps. Add as many as you like. The
control plane makes no decision based on where a run happens. Each runner needs its own
token and network access to the control plane. It needs no inbound route.

```sh
machinist token create mac-mini --runner
```

A runner's token can take runs and report on its own runs, and nothing else. It cannot sign
in to the web app or use the API. Save the printed token in the file `token_file` names, readable only by the runner's user.

Upgrade the control plane and runners together.

## Local runner

Each step is a process on that machine, in a private workspace, with a private home for each
run and an environment built from an allowlist. Use a dedicated OS account.

```yaml
control_plane: http://10.0.0.5:7331
token_file: .machinist/runner.token
data_directory: .machinist/runner
slots: 2
labels: [macos, arm64]   # optional; target this host with runs_on
env: [ANTHROPIC_API_KEY]
```

`slots` is how many jobs it runs at once. Set `GH_TOKEN` to a token for the bot, then:

```sh
machinist runner check --repo owner/name
```

```sh
machinist runner start
```

`runner check` runs one step that reaches the repository with the runner's token. On Linux,
use `deploy/systemd/machinist-runner.service` so that a crashed runner's steps stop with it.

### What steps can use

A step gets `PATH`, `LANG`, `TMPDIR`, the proxy and CA variables, `GH_TOKEN`, the variables
Machinist sets (see [Pipelines and agents](factory.md#what-a-step-gets)) and the variables named in
`env`. Nothing else from the runner's environment reaches a step. The runner refuses to
start when a variable in `env` is unset.

`HOME` is a private directory that is removed after the job. With `login: true`, steps get
the OS user's own `HOME`, `USER` and `LOGNAME` instead, so a tool such as Claude Code can use
a login made on that machine. See [Credentials](credentials.md).

### Which jobs a runner takes

When a local runner starts, it looks for `agy`, `claude`, `codex` and `pi` on its `PATH`.
It takes only jobs whose pipeline's agents all use a harness it found, so a job that needs
Antigravity waits for a runner that has it instead of failing on one that doesn't. An agent
with its own `command` is not checked. Install a harness and restart the runner for it to
count.

A Docker runner probes its image at startup for `agy`, `claude`, `codex` and `pi` (unless
`docker.harnesses` lists them explicitly), so it reports the image's harnesses on the Runners
page and only takes jobs its image can run.

A Kubernetes runner takes any job whose `runs_on` labels it advertises, because its image decides which harnesses exist.

### Targeting hosts with labels

Set `labels:` in `runner.yaml` to advertise host capabilities such as `macos`, `gpu`, `vpc`, or `k8s`. Labels are trimmed, lowercased, deduplicated, and validated to `[a-z0-9][a-z0-9._-]*`.

```yaml
control_plane: http://10.0.0.5:7331
labels: [macos, arm64, xcode-16]
```

A pipeline (via its runner labels, `runs_on`) or a job or automation (via `runs_on` in the API or the automation) can require one or more labels. A runner claims a job only when it advertises **every** label in the job's `runs_on` list. Jobs with no `runs_on` match any runner.

The Runners page shows each runner's harnesses and label pills. When no online runner can run a pipeline,
the Settings overview says which harness or label is missing. Queued jobs that wait for one are
named on the Runners page and on the job's page, with the harnesses or labels they wait for. A
`machinist agent <name>` call in a shell comment does not count.

### Personal runners

With [GitHub sign-in](configuration.md), each person can connect a machine of their own:
on the Runners page, **My runners → Add runner** makes a runner token that belongs to them,
shown once along with the steps to set it up. Their jobs then run on their own runners and
nowhere else.

The setup comes two ways:

- **In Docker**: a [Docker runner](#docker-runner) that runs in a container itself.
  **Download sample runner** gives a ZIP with a `compose.yaml`, a `runner.yaml`, a
  `.env.example` and a README, made for this control plane and for how the agents sign in: a
  Claude subscription, an Anthropic API key or an OpenAI API key. The ZIP never holds the
  token: copy `.env.example` to `.env`, put the token and the agents' credential in it, and
  run `docker compose up -d`. Keep `.env` out of Git. Set
  [`server.runner_image`](configuration.md) so the files name your images; without it, they
  hold stand-ins to replace.
- **On this machine**: a `runner.yaml` and commands for the `machinist` binary, using the
  logins already on the machine (`login: true`).

**Setup guide** on the Runners page shows the same steps at any time, without a token, such as
for a shared runner whose token was made on Tokens. The API serves the files too:
`GET /api/v1/runners/sample` and `GET /api/v1/runners/sample.zip`, with `?agent=claude`,
`anthropic` or `openai`, and `&name=` to name the Compose project and data directory after the
runner, so two runners on one machine stay apart.

A runner takes a job when:

| The runner is | It takes |
|---|---|
| Someone's own | only that person's jobs |
| Someone's own, **Help people without a runner** on | that person's jobs, jobs of people who have no runner of their own, and jobs no one started |
| Someone's own, **Share with my teams** on | that person's jobs, and their teams' jobs when the job owner's own runners can't take them now, run as the runner's owner |
| Shared (made on Tokens or with `machinist token create --runner`) | jobs of people who have no runner of their own, and jobs no one started |

Once someone has a runner of their own, their jobs never run with their accounts on anyone
else's machine. They wait for their own runner, even while it is offline, unless a teammate's
runner shared with the job's team takes them. Remove the runner to send their jobs back to
shared runners.

#### Sharing a runner with your teams

With [teams](teams.md) on, **Share with my teams** on a runner in **My runners** lets it run
the jobs of every team its owner is in. A job of the team goes to:

1. its owner's own runner, when one is online with a free slot and can run the job;
2. otherwise the first free runner shared with the team that can run it.

A runner only asks for work when it has a free slot, so a busy runner never takes a job. The
labels, images, harnesses and features a job needs still decide which runners can take it.

A teammate's runner runs the job **as its own owner**, never as the job's:

- the token for the repository, the git identity and MCP sign-ins are the runner owner's, so
  the job owner's credentials never leave the control plane. The commits and the pull request
  show the runner's owner. Machinist only lets the runner take the job when it has an account
  for the repository to run it as the runner's owner: their own linked token, or one
  Machinist uses for anyone. If it has none, the job page names the teammate and says to link
  one on **My Account**;
- the agents use the runner's own logins, such as its Claude subscription;
- on [Azure Boards](azure-devops.md), the work item is assigned to the runner's owner, with a
  comment saying so, while it is still assigned to whoever Machinist gave it to. Someone who
  reassigned it by hand keeps it. A retry that runs on another runner moves the work item to
  that runner's owner.

The job itself stays its owner's and its team's: it stays in their list, and Machinist keeps
reading its pull request with the job owner's accounts. The job page says which runner ran
each attempt, and as whom.

A job belongs to whoever started it:

| Job | Belongs to |
|---|---|
| Started in the web app | the person signed in |
| Started with an API or MCP token | the person who made the token in the web app (a token from the CLI belongs to no one) |
| An automation run by hand | the person who ran it |
| An automation on its schedule | the person who made it in the web app |
| A GitHub issue | the Machinist user with the GitHub login that added the label |
| A trigger or on-merge job | the job that started it |
| A Linear issue | no one: Linear names a Linear user, not a Machinist account |

Replies, reruns and CI fixes keep the job's owner. Runners made before personal runners, and
every runner on an install without GitHub sign-in, are shared, so nothing changes until
someone adds a runner of their own. The Runners page shows whose each runner is and whether
it is shared, and says when queued runs wait for a person's runner or for a shared one.

## Docker runner

Run each job in an ephemeral, hardened container on a single Linux or macOS host, without
Kubernetes. Add a `docker:` block to `runner.yaml` (leaving out `docker:` and `kubernetes:`
keeps the bare-metal local runner unchanged).

```yaml
control_plane: http://10.0.0.5:7331
token_file: .machinist/runner.token
data_directory: .machinist/runner
slots: 2

docker:
  image: ghcr.io/owainlewis/machinist-runner:latest
  runtime: ""            # default vanilla Docker (runc); set "runsc" for gVisor
  network: ""            # optional Docker network (e.g. internal bridge with egress proxy)
  proxy_url: ""          # optional HTTP egress proxy URL
  memory: "4g"           # default container memory limit
  cpus: 2                # default CPU limit
  pids_limit: 512        # prevent fork bombs
  env: [ANTHROPIC_API_KEY]
  # harnesses: [claude, codex]  # optional; probed from the image when omitted
  # allowed_images: [registry.example.com/machinist/*]  # images projects may use
```

### Hardened defaults

Every Docker run starts a fresh container with:

- `--rm` so containers are removed as soon as the run finishes
- non-root `--user` matching the runner user (or `1000:1000` if started as root)
- `--read-only` root filesystem
- `--cap-drop=ALL` and `--security-opt=no-new-privileges`
- `--pids-limit` (default `512`), `--memory` (default `4g`), and `--cpus` (default `2`)
- isolated per-run mounts for workspace, control directory, home, `/tmp`, and exchange (never
  mounting the host user's home directory)
- secret values (`GH_TOKEN` and `env` variables) passed through process environment (`-e NAME`),
  never on the command line or in `request.json`

Step output and progress stream live to the control plane as `events.jsonl` is written inside
the run's mounted exchange directory, just like the local runner. Cancelling a job or hitting
the run timeout runs `docker rm -f` so no orphan container remains.

Docker runners do not support `login: true`.

### 1-line gVisor upgrade (`runtime: runsc`)

By default, Docker uses its standard OCI runtime (`runc`). On Linux, Machinist logs a note at
startup when `runtime` is unset to remind operators that `runc` is active and `runtime: runsc`
is available for untrusted repositories.

To run containers under gVisor:

1. Install `runsc` and register it in `/etc/docker/daemon.json` (`runsc install && systemctl reload docker`).
2. Set one line in `runner.yaml`:

   ```yaml
   docker:
     image: ghcr.io/owainlewis/machinist-runner:latest
     runtime: runsc
   ```

`machinist runner check` and `machinist runner start` verify via `docker info` that Docker
reports the configured runtime installed before taking work, and report `Docker (runsc)` on
the Runners page (or `Docker` with the default runtime).

### Checking and starting

Set `GH_TOKEN` (unless the control plane uses a GitHub App) and any variables listed in `env`,
then run:

```sh
machinist runner check --repo owner/name --config runner.yaml
```

```sh
machinist runner start --config runner.yaml
```

To restrict outbound traffic, attach the container to an internal Docker bridge with `network:`
and point `proxy_url:` at an HTTP CONNECT egress proxy.

### Running the runner in a container

A Docker runner can itself run in a container, beside the jobs it starts, so the host needs
only Docker (Docker Desktop on Windows included). Use the `runner-docker` image: the runner
plus the Docker CLI it starts jobs with. The runner and language images have no Docker CLI,
since jobs get no Docker socket.

```yaml
# compose.yaml
services:
  runner:
    image: registry.example.com/machinist/runner-docker:${MACHINIST_RUNNER_VERSION}
    command: ["runner", "start"]
    init: true
    user: "0:0"                     # to use the Docker socket; jobs still run as 1000:1000
    environment:
      MACHINIST_RUNNER_TOKEN: ${MACHINIST_RUNNER_TOKEN}
      CLAUDE_CODE_OAUTH_TOKEN: ${CLAUDE_CODE_OAUTH_TOKEN}
    volumes:
      - ./runner.yaml:/config/runner.yaml:ro
      - /var/run/docker.sock:/var/run/docker.sock
      - /var/lib/machinist-runner:/var/lib/machinist-runner
    restart: unless-stopped
```

```yaml
# runner.yaml
control_plane: https://machinist.example.com
data_directory: /var/lib/machinist-runner
docker:
  image: registry.example.com/machinist/runner:0.1.40   # for jobs whose project names no image
  env: [CLAUDE_CODE_OAUTH_TOKEN]
  harnesses: [claude]
  allowed_images: [registry.example.com/machinist/*]
```

- **The data directory has the same path inside and out.** The runner starts each job's
  container through the host's daemon and mounts the run's directories by path, so the path
  the runner writes to must be the path the daemon sees. Bind `data_directory` at the same
  path on both sides, as above, not a named volume.
- **The runner needs the socket.** Run it as root, as above, or as a user in the group that
  owns the socket. Jobs run as `1000:1000` either way, with no socket.
- **Credentials come from the environment.** `MACHINIST_RUNNER_TOKEN` takes the place of
  `token_file`. A Docker runner cannot use `login: true`, so give Claude a token from
  `claude setup-token` as `CLAUDE_CODE_OAUTH_TOKEN`, and list it in `docker.env`.
- **Keep the versions in step.** Give `runner-docker` and `docker.image` the same version, and
  use the same version in the images projects name.

## Project images

The runner image has Git, the GitHub CLI and the agent CLIs (`claude`, `codex`), and no
language toolchain. A project names the image its jobs run in, with the languages and tools
its repository needs: set **Image** when you make or edit the project, or `image` in the
[projects API](projects.md#api).

Machinist publishes one image for each common language, built on the runner image:

| Image | Adds to the runner |
| --- | --- |
| `runner` | Nothing: Git, `gh`, `machinist`, `claude`, `codex`, `curl` and `ps` |
| `runner-node` | Node 22 with npm and corepack, and `gcc`, `g++` and `make` |
| `runner-python` | Python 3 with pip and venv, and `gcc`, `g++` and `make` |
| `runner-go` | Go 1.26, and `gcc`, `g++` and `make` |
| `runner-dotnet` | The .NET 11 SDK (`dotnet`), with ASP.NET Core |

They are built from the targets of the same name in
[`deploy/docker/Dockerfile`](../deploy/docker/Dockerfile) and share a version.

### Which runners run them

Only a [Docker runner](#docker-runner) starts a new container for each job, so only it can run a
job in its project's image. It takes such a job when the image matches one of its
`docker.allowed_images`:

```yaml
docker:
  image: registry.example.com/machinist/runner:0.1.40
  allowed_images:
    - registry.example.com/machinist/*          # every image under machinist/
    - registry.example.com/team/dotnet-node:3   # this image exactly
```

| Pattern | Allows |
| --- | --- |
| `registry.example.com/team/rust:1.92` | that image, with that tag, only |
| `registry.example.com/team/*` | every image whose name starts with `registry.example.com/team/` |
| `*` | any image at all. Anyone who can edit a project could then run any image on this host |

A runner checks the image against its own list again before it starts the container. Local and
Kubernetes runners allow no image: a job whose project names one waits for a Docker runner that
allows it, and the Runners page and the job's page say which image it waits for. A job whose
project names no image runs on any runner, in that runner's own image.

The job's container starts `machinist`, and the agents need `claude`, `gh` and `git`. The
runner lends the image its own `machinist` and agent CLIs (see [Lent tools](#lent-tools)), so
the image needs `git`, `gh`, `curl`, `ps` and its toolchain, on a glibc Linux such as Debian or
Ubuntu. Building on the runner image or a language image gives it all of these.

The runner pulls an image the first time a job needs it, and says so in its log
(`machinist: pulling ...`). The pull counts against the job's timeout. A private registry needs
`docker login` on the machine first.

### Lent tools

A Docker runner copies its own `machinist` and the agent CLIs it has (`claude`, and `codex` in the
published images; only those in `docker.harnesses` when it names some) into
`<data_directory>/tools/` when it starts, and mounts them read-only at `/usr/local/bin` in every
job, step and harness-probe container, over any copies the image has. So:

- A job image never needs rebuilding for a new Machinist release. Upgrading the runner upgrades
  `machinist` and the agent CLIs in every job.
- An image built on an older runner image keeps working: the runner's copies replace its own.
- Services, such as a database, get nothing lent.

The runner lends only when it is a Linux binary of the Docker daemon's architecture, as it is in
the published `runner-docker` image; otherwise it says why in its log, and the image's own copies
run. Set `docker.lend_tools: false` to always use the image's own. A job in an image that then
has no `machinist` fails with `build the image FROM the Machinist runner image`.

### An image of your own

For a language Machinist does not publish, or for two at once, build on the runner image or a
language image. A .NET backend with a Node front end:

```dockerfile
FROM registry.example.com/machinist/runner-dotnet:0.1.40
USER root
COPY --from=node:22-bookworm-slim /usr/local/bin/node /usr/local/bin/node
COPY --from=node:22-bookworm-slim /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx
USER 1000:1000
```

Or keep the two apart: run the job in `runner-node`, and give the backend's steps
`image: registry.example.com/machinist/runner-dotnet:0.1.40` (see
[Step images and services](#step-images-and-services)).

Rust:

```dockerfile
FROM registry.example.com/machinist/runner:0.1.40
USER root
ENV RUSTUP_HOME=/usr/local/rustup CARGO_HOME=/usr/local/cargo PATH=/usr/local/cargo/bin:$PATH
RUN apt-get update && apt-get install -y --no-install-recommends build-essential \
    && rm -rf /var/lib/apt/lists/* \
    && curl -fsSL https://sh.rustup.rs | sh -s -- -y --no-modify-path --profile minimal \
       --component clippy,rustfmt --default-toolchain 1.92.0 \
    && chown -R 1000:1000 "$RUSTUP_HOME" "$CARGO_HOME"
USER 1000:1000
# The container's root is read-only: Cargo keeps its registry in the job's home.
ENV CARGO_HOME=/home/agent/.cargo
```

End as user `1000`, keep the image's entrypoint, and install tools outside `/home/agent`: a job
gets a fresh home there, which hides whatever the image put in it. Push the image to a registry
the runner can pull from. The runner [lends](#lent-tools) it `machinist` and the agent CLIs, so
rebuild it only to change its toolchain, not for each Machinist release.

### Step images and services

A pipeline can name an image for its jobs, in place of the project's, and a step can run in an
image of its own beside containers it needs, such as a database for end-to-end tests: see
[Images and services](factory.md#images-and-services). A Docker runner takes such a job only when
its `allowed_images` covers every image the job needs: the job's, each step's and each service's.
Allow public images by name, such as `postgres:*`, or mirror them to your registry.

The job's container asks the runner for these containers through the run's exchange directory,
naming only the step. The runner starts what the run's pipeline says for that step, checks each
image against `allowed_images` again, and gives a step's container the job's credentials itself,
so no token is written to disk:

- A step in its own image gets the job's mounts, user, limits and hardening (`--read-only`,
  `--cap-drop=ALL`, `no-new-privileges`), and the same network as the job's container.
- Services go on a Docker network of the job's own, made with `--internal`: they reach each
  other and the job's containers, and nothing else. The job's container joins it when a step
  first starts services. Services get the job's limits and `no-new-privileges`, and run as their
  image says, so a database can set up its data.
- The runner removes a step's container when the step ends, is cancelled or times out, and a
  step's services after the step, along with the anonymous volumes their images declare, such as a
  database's data. It removes the job's network and anything left when the job
  ends, and `docker ps --filter label=machinist.role` shows what a run started.

The first step or service that needs an image waits while Docker pulls it, and the pull counts
against the step's timeout. Only Docker runners do this. A local or Kubernetes runner does not
take a job with step images or services; a pipeline that uses them runs only on Docker runners
from this release on.

### Local runners

A local runner runs every job in its own environment. When it runs in a container, as with
[Docker Compose](docker.md) or a personal runner's Docker setup, that environment is its image:
run it in a language image, such as `runner-go`, to give its jobs that language.

## Kubernetes runner

The runner is a process in the cluster that starts one gVisor Job per run, streaming
activity while it runs.

```yaml
control_plane: http://machinist-control-plane.machinist-system.svc:7341
token_file: /etc/machinist/token/token
data_directory: /var/lib/machinist-runner
slots: 4

kubernetes:
  context: my-cluster
  namespace: machinist-runners
  image: "registry.example/runner@sha256:..."
  secret: machinist-agent
  proxy_url: http://machinist-egress:3128
  # allowed_hosts: [registry.example.com]
```

The cluster needs a `gvisor` RuntimeClass and a CNI that enforces NetworkPolicy.

1.  Install the namespace, network policies and egress proxy:

    ```sh
    machinist kubernetes install --config runner.yaml
    ```

2.  Create the one Secret that each Job reads. It must hold `GH_TOKEN`, and every other
    variable in it reaches the steps. `env` is not used. The runner process never reads
    the Secret's values.

    ```sh
    kubectl -n machinist-runners create secret generic machinist-agent \
      --from-literal=GH_TOKEN=... --from-literal=ANTHROPIC_API_KEY=...
    ```

3.  Run the same check, then start the runner:

    ```sh
    machinist runner check --repo owner/name --config runner.yaml
    ```

Kubernetes runners have no `login` option. To allow more hosts, such as a private package
registry, add them to `allowed_hosts` and run `kubernetes install` again.

### Running the runner in the cluster

`deploy/kubernetes/runner-daemon` holds a Deployment, its RBAC and its `runner.yaml`. It uses
the control plane image. Before first use, apply the overlay and create these Secrets:

| Secret | Namespace | Holds |
| --- | --- | --- |
| `machinist-github` | `machinist-system` | `GH_TOKEN` for the control plane |
| `machinist-runner-token` | `machinist-system` | `token`, from `machinist token create <name> --runner` |
| `machinist-agent` | `machinist-runners` | `GH_TOKEN` and the variables steps need |

## Watching the fleet

The Runners page lists every runner that has asked for work, with where it runs, the
agent harnesses it has, how many of its slots are busy and the runs it holds. It also says how many
runs are waiting for a free slot and how long the oldest has waited. A runner that shuts down
cleanly, on Ctrl-C or `docker compose stop`, tells the control plane and shows as stopped at
once. One that has made no contact for 90 seconds without saying so, such as a machine that
crashed or lost its network, shows as not responding. Revoking a runner's token removes it
from the list.

A runner taken out of service, such as an old laptop, stays listed as not responding. Remove
it from the Runners page, or with `DELETE /api/v1/runners/{name}`, once it holds no running
job. Removing a runner that is online or still holds a run answers `409 Conflict`; a stopped
runner can be removed at once. A removed
runner that asks for work again comes back.

## When a runner is lost

A run has a 10-minute lease, renewed every 30 seconds. If a runner dies, the lease expires,
the run is marked interrupted, and the job starts again from the first step on any runner.
Until then the old steps can overlap with the new run. Git then rejects the push from
whichever falls behind. Unpushed work is lost.
