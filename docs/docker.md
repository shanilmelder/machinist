# Run Machinist in Docker

Run the control plane and a local runner with Docker Compose. The host needs only Docker:
Git, the GitHub CLI and the agent CLIs (`claude`, `codex`) are inside the image, and a
language image adds Node, Python or Go.
This works the same on Linux, macOS and Windows with Docker Desktop, and it is the way to run
Machinist on Windows, where the `machinist` binary does not run natively.

[`compose.yaml`](../compose.yaml) at the root of this repository starts two containers, each
from its own image built from [`deploy/docker/Dockerfile`](../deploy/docker/Dockerfile):

| Service | Image | Runs | Storage |
| --- | --- | --- | --- |
| `control-plane` | `control-plane` target: the binary, `gh` and CA certificates | `machinist start`, on `http://127.0.0.1:7331` | the configuration directory, and the `state` volume for the database |
| `runner` | `runner` target: adds Git, `claude` and `codex`. Set `MACHINIST_RUNNER_TARGET` to `runner-node`, `runner-python`, `runner-go` or `runner-dotnet` to add a language | `machinist runner start`, a local runner whose steps run inside its own container | the configuration directory read-only, the `runner` volume for its token and run workspaces, and the `home` volume for agent CLI logins |

The control plane runs no agent steps, so its image carries no agent CLIs or toolchains. A
runner needs only `runner.yaml`, so it can run on another machine than the control plane.

Agent steps run in the runner container, which never mounts the `state` volume, so a step cannot
read or change the database or the other tokens in it, and cannot edit the configuration.
`setup` gives the runner its token in the `runner` volume and keeps it there when you run it
again.

This differs from the [Docker runner](runners.md#docker-runner), which starts a fresh
container for every run. Here every run shares the runner's one container. A Docker runner can
also run in a container, from the `runner-docker` image: see
[Running the runner in a container](runners.md#running-the-runner-in-a-container).

## Set it up

You need Docker with Compose v2, a GitHub token for the bot (for your own testing,
`gh auth token` after `gh auth refresh -s workflow`), and agent credentials.

1. Put secrets in a `.env` file next to `compose.yaml`. Git ignores it.

   ```sh
   GH_TOKEN=ghp_...
   ANTHROPIC_API_KEY=sk-ant-...
   ```

   For a Claude subscription instead of an API key, set `CLAUDE_CODE_OAUTH_TOKEN` (from
   `claude setup-token`) and replace `ANTHROPIC_API_KEY` with it in `env:` in `runner.yaml`. For
   Codex, set `OPENAI_API_KEY` and add it to `env:`.

2. Write the configuration. Replace `owner/name` with a repository you control:

   ```sh
   docker compose run --rm setup --repo owner/name --handle <github-login>
   ```

   This runs `machinist init` into `./machinist-config`, points the runner at the control plane
   container, and moves the runner's token and workspaces to the `runner` volume. Set `MACHINIST_CONFIG_DIR` in `.env` to keep the configuration somewhere
   else, such as its own git repository.

3. Start Machinist and create a token to sign in:

   ```sh
   docker compose up -d
   docker compose exec control-plane machinist token create admin
   ```

4. Open `http://127.0.0.1:7331` and paste the token. Open **Projects**, select
   **New project**, and pick your repository. Start a job from the **New job** form on the
   project's page.

The first `docker compose up` builds the image, which takes a few minutes. After you change
Machinist's source, rebuild with `docker compose up -d --build`.

## Use it

| Task | Command |
| --- | --- |
| Follow the logs | `docker compose logs -f` |
| Apply changes to `config.yaml` | `docker compose exec control-plane machinist reload` |
| Edit pipelines, agents, scripts and prompts | Settings → Pipelines and agents in the web app; no command needed |
| Apply changes to `runner.yaml` or `.env` | `docker compose up -d` |
| Run any CLI command | `docker compose exec control-plane machinist <command>` |
| Check the runner can reach a repository | `docker compose exec runner machinist runner check --repo owner/name` |
| Stop | `docker compose down` |
| Delete the database, tokens and logins too | `docker compose down -v` |

To use a CLI login instead of API keys, run `docker compose run --rm setup --login`, or set
`env: []` and `login: true` in `runner.yaml`. Then sign in once inside the runner, for example
`docker compose exec runner claude`. The `home` volume keeps the login across restarts.

## Share it with your team

The web app answers only on your own machine until you publish it on your network. Add this to
`.env`, then run `docker compose up -d`:

```sh
MACHINIST_BIND=0.0.0.0
```

People open `http://<your-machine's-address>:7331`, such as `http://192.168.1.5:7331`. Give each
person their own token to sign in with, so you can take access away from one person without
affecting the rest:

```sh
docker compose exec control-plane machinist token create alice
docker compose exec control-plane machinist token revoke alice
```

Every web app token can do everything. Tokens made with `--scope run` or `--scope read` are for
bots and scripts using the API: they cannot sign in to the web app.

This serves plain HTTP, so tokens and sign-in cookies cross the network unencrypted. Use it on a
network you trust, such as an office network or a VPN like Tailscale, and do not forward the port
from the internet. If others cannot connect on Windows, allow the port through the firewall
from an administrator PowerShell:

```powershell
New-NetFirewallRule -DisplayName Machinist -Direction Inbound -Protocol TCP -LocalPort 7331 -Action Allow -Profile Private
```

## Run the runner on another machine

The control plane can run on a server while the runner stays on your own machine, where your
agent logins are. The runner only dials out, so your machine needs no open ports.

1. On the server, run only the control plane, behind HTTPS (a reverse proxy or a tunnel), with
   `server.public_url` set to its address. Create a runner token there:
   `machinist token create <name> --runner`.
2. On your machine, set `control_plane:` in `runner.yaml` to that address, and save the token
   in the runner's volume:
   `docker compose run --rm --no-deps -T --entrypoint sh runner -c 'cat > /runner/runner.token'`.
   Or set `MACHINIST_RUNNER_TOKEN` in the runner's environment instead, such as from `.env`.
3. Start only the runner: `docker compose up -d --no-deps runner`.

To run published images instead of building them, set `MACHINIST_CONTROL_PLANE_IMAGE` or
`MACHINIST_RUNNER_IMAGE` in `.env`, then `docker compose pull`.

## Settings

Set these in `.env` or the environment:

| Variable | Default | Meaning |
| --- | --- | --- |
| `MACHINIST_CONFIG_DIR` | `./machinist-config` | Host directory with `config.yaml` and `runner.yaml` (and, before the first start only, a `factory/` folder to import) |
| `MACHINIST_PORT` | `7331` | Host port for the web app |
| `MACHINIST_BIND` | `127.0.0.1` | Host address the web app is published on; `0.0.0.0` [shares it with your network](#share-it-with-your-team) |
| `MACHINIST_CONTROL_PLANE_IMAGE`, `MACHINIST_RUNNER_IMAGE` | `machinist-control-plane:local`, `machinist-runner:local` | Images to run; set them to [published images](#run-the-runner-on-another-machine) to skip the build |
| `GH_TOKEN` | | GitHub token for both services, unless the control plane has a [GitHub App](github-app.md) |
| `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`, `OPENAI_API_KEY` | | Agent credentials, passed to steps only when listed in `env:` in `runner.yaml` |
| `LINEAR_CLIENT_ID`, `LINEAR_CLIENT_SECRET` | | [Linear](linear.md) app credentials for the control plane |

## Limits

- **One container for every run.** Runs are kept away from the control plane's state, but they
  share the runner container, its `home` volume and its environment (`GH_TOKEN` and agent
  credentials), as with a local runner on a laptop. For a fresh, hardened container per run, use
  a [Docker runner](runners.md#docker-runner) or a
  [Kubernetes runner](runners.md#kubernetes-runner); with a [GitHub App](github-app.md), each run
  gets a short-lived token for its own repository instead of `GH_TOKEN`.
- **Toolchains.** Steps can use what the image has: Git, plus the language of the
  `MACHINIST_RUNNER_TARGET` image. For other languages, or a different one for each project,
  see [Project images](runners.md#project-images).
- **Harnesses.** The image has `claude` and `codex`. `pi` and `agy` are not installed.
- **Plain HTTP and tokens.** People sign in with tokens over HTTP. For HTTPS and GitHub sign-in
  with invites and roles, follow [VM deployment](vm-deployment.md) and
  [Configuration](configuration.md).
- **File ownership.** The containers run as user `1000`. On Docker Desktop this needs nothing.
  On Linux, make the configuration directory writable by user `1000`.
- **Line endings.** The repository's `.gitattributes` keeps every file at LF, because the image
  embeds the factory scripts. If you cloned on Windows with `core.autocrlf=true` before it
  existed, commit or stash your work, then run `git rm -r --cached -q . && git reset --hard` to
  check the files out again with LF. Otherwise shell steps fail with
  `$'\r': command not found`.
