# Images for running Machinist entirely in Docker with compose.yaml. Every
# target shares one build of the binary:
#
#   control-plane  the web app and API: the binary, gh and CA certificates
#   runner         runs agent steps in its own container: adds Git and the
#                  agent CLIs (claude, codex), and no language toolchain
#   runner-node    the runner plus Node 22 and build tools
#   runner-python  the runner plus Python 3 and build tools
#   runner-go      the runner plus Go and build tools
#   runner-dotnet  the runner plus the .NET 11 SDK
#   runner-docker  the runner plus the Docker CLI, for a Docker runner that
#                  itself runs in a container
#
#   docker build -f deploy/docker/Dockerfile --target control-plane .
#   docker build -f deploy/docker/Dockerfile --target runner .
#   docker build -f deploy/docker/Dockerfile --target runner-go .
#
# The host needs nothing but Docker. Works the same on Linux, macOS and
# Windows (Docker Desktop).
#
# Distinct from deploy/kubernetes/*.Dockerfile (cluster images) and
# deploy/cloudrun/Dockerfile (Cloud Run), these images rebuild the web app from
# source, so a checkout with local frontend changes runs as written. Keep the
# agent CLI versions in step with deploy/kubernetes/runner.Dockerfile.

FROM --platform=$BUILDPLATFORM node:22.22.2-bookworm-slim AS web
WORKDIR /web
COPY internal/controlplane/web/package.json internal/controlplane/web/package-lock.json ./
RUN npm ci
COPY internal/controlplane/web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26.6-bookworm AS build
ARG TARGETARCH
ARG VERSION=development
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /web/dist ./internal/controlplane/web/dist
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags="-X main.version=${VERSION}" -o /machinist ./cmd/machinist
# The GitHub CLI, downloaded and verified once for both images. The control
# plane and the runner both call GitHub through it.
ARG TARGETARCH
ARG GH_VERSION=2.102.0
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
RUN cd /tmp \
    && curl -fsSLO "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_${TARGETARCH}.tar.gz" \
    && curl -fsSLo gh_checksums.txt "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_checksums.txt" \
    && grep "  gh_${GH_VERSION}_linux_${TARGETARCH}.tar.gz$" gh_checksums.txt | sha256sum --check \
    && tar -xzf "gh_${GH_VERSION}_linux_${TARGETARCH}.tar.gz" \
    && install -m 0755 "gh_${GH_VERSION}_linux_${TARGETARCH}/bin/gh" /gh \
    && rm -rf gh_*

# The control plane runs no agent steps, so it carries no agent CLIs,
# toolchains or build tools. curl is for the compose health check.
FROM debian:bookworm-slim AS control-plane
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /machinist /usr/local/bin/machinist
COPY --from=build /gh /usr/local/bin/gh
COPY --chmod=0755 deploy/docker/entrypoint.sh /usr/local/bin/machinist-docker
# /config holds config.yaml and runner.yaml (a bind mount from the host), and
# /config/.machinist the database (the `state` volume). setup also writes the
# runner's token to /runner (the `runner` volume). Creating them here owned by
# the default user makes fresh volumes writable without root.
RUN install -d -o 1000 -g 1000 /config /config/.machinist /runner /home/machinist
ENV HOME=/home/machinist GIT_TERMINAL_PROMPT=0
USER 1000:1000
WORKDIR /config
EXPOSE 7331
ENTRYPOINT ["machinist-docker"]
CMD ["start"]

# The runner: Git, gh, machinist and the agent CLIs, and no language. A job
# runs in it unless its project names an image; a project that needs Node,
# Python or Go names runner-node, runner-python or runner-go, or an image of
# its own built FROM one of these (see docs/runners.md#project-images).
#
# The agent CLIs are native builds, so the runner needs no Node: Claude Code's
# from Anthropic's release bucket, and Codex's from its GitHub release. Both
# are pinned by version and checked against a SHA-256 recorded here; raise the
# version and its checksums together.
FROM debian:bookworm-slim AS runner
ARG TARGETARCH
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl git procps \
    && rm -rf /var/lib/apt/lists/*
# The checksums are in each version's manifest.json, under linux-x64 and
# linux-arm64.
ARG CLAUDE_CODE_VERSION=2.1.319
ARG CLAUDE_CODE_SHA256_AMD64=dabafec82ca1319fa43d8be36a10fc61b1d11821cb98ad5df04ad95e199b8eed
ARG CLAUDE_CODE_SHA256_ARM64=a7e687fd1cb054d651c7588223de3786c99d4c682365e3c3ae1e59ce7f3a591f
RUN case "$TARGETARCH" in \
      amd64) platform=linux-x64 sum=$CLAUDE_CODE_SHA256_AMD64 ;; \
      arm64) platform=linux-arm64 sum=$CLAUDE_CODE_SHA256_ARM64 ;; \
      *) echo "no Claude Code build for $TARGETARCH" >&2; exit 1 ;; \
    esac \
    && curl -fsSLo /usr/local/bin/claude "https://downloads.claude.ai/claude-code-releases/${CLAUDE_CODE_VERSION}/${platform}/claude" \
    && echo "$sum  /usr/local/bin/claude" | sha256sum --check \
    && chmod 0755 /usr/local/bin/claude
# The checksums are the digests GitHub records for the release's assets.
ARG CODEX_VERSION=0.157.1
ARG CODEX_SHA256_AMD64=e98c1e8e028e8137fa2d2415c82ec58e7b3701a627e3554aace5b3ca31454af2
ARG CODEX_SHA256_ARM64=4c6b1c17c1c5fd0d4fb2951b7481867b95ea732b1feab269c98588b15db16253
RUN case "$TARGETARCH" in \
      amd64) triple=x86_64-unknown-linux-musl sum=$CODEX_SHA256_AMD64 ;; \
      arm64) triple=aarch64-unknown-linux-musl sum=$CODEX_SHA256_ARM64 ;; \
      *) echo "no Codex build for $TARGETARCH" >&2; exit 1 ;; \
    esac \
    && cd /tmp \
    && curl -fsSLo codex.tar.gz "https://github.com/openai/codex/releases/download/rust-v${CODEX_VERSION}/codex-${triple}.tar.gz" \
    && echo "$sum  codex.tar.gz" | sha256sum --check \
    && tar -xzf codex.tar.gz \
    && install -m 0755 "codex-${triple}" /usr/local/bin/codex \
    && rm -rf /tmp/codex*
COPY --from=build /gh /usr/local/bin/gh
RUN command -v ps >/dev/null && ps axeww -o pid=,command= >/dev/null
COPY --from=build /machinist /usr/local/bin/machinist
COPY --chmod=0755 deploy/docker/entrypoint.sh /usr/local/bin/machinist-docker
# /config holds runner.yaml (a read-only bind mount from the host). /runner
# (the runner's token and workspaces) and /home/agent (agent CLI logins) are
# named volumes. Creating them here owned by the default user makes fresh
# volumes writable without root. The agent CLIs never update themselves: the
# image pins them.
RUN install -d -o 1000 -g 1000 /config /runner /home/agent /home/agent/.codex
ENV HOME=/home/agent CODEX_HOME=/home/agent/.codex GIT_TERMINAL_PROMPT=0 DISABLE_AUTOUPDATER=1
USER 1000:1000
WORKDIR /config
ENTRYPOINT ["machinist-docker"]
CMD ["runner", "start"]

# Language images: the runner plus one toolchain, and the C compiler and make
# that native packages build with. A project names one as its image, or builds
# its own FROM one; a runner can also run in one as its own image.
FROM runner AS runner-node
USER root
RUN apt-get update \
    && apt-get install -y --no-install-recommends build-essential \
    && rm -rf /var/lib/apt/lists/*
COPY --from=node:22.22.2-bookworm-slim /usr/local/bin/node /usr/local/bin/node
COPY --from=node:22.22.2-bookworm-slim /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx \
    && ln -s ../lib/node_modules/corepack/dist/corepack.js /usr/local/bin/corepack \
    && node --version && npm --version
USER 1000:1000

FROM runner AS runner-python
USER root
RUN apt-get update \
    && apt-get install -y --no-install-recommends build-essential python3 python3-dev python3-pip python3-venv \
    && rm -rf /var/lib/apt/lists/* \
    && python3 --version
USER 1000:1000

FROM golang:1.26.6-bookworm AS go-toolchain

FROM runner AS runner-go
USER root
RUN apt-get update \
    && apt-get install -y --no-install-recommends build-essential \
    && rm -rf /var/lib/apt/lists/*
COPY --from=go-toolchain /usr/local/go /usr/local/go
RUN ln -s /usr/local/go/bin/go /usr/local/bin/go \
    && ln -s /usr/local/go/bin/gofmt /usr/local/bin/gofmt \
    && go version
ENV PATH="/usr/local/go/bin:${PATH}"
USER 1000:1000

FROM mcr.microsoft.com/dotnet/sdk:11.0.101 AS dotnet-sdk

# The SDK is Microsoft's portable build, so it runs on the runner's Debian
# given the libraries it loads: ICU for globalization, OpenSSL, zlib and the
# C++ runtime. NuGet's cache and the CLI's first-run files go in the job's
# home, since the container's root is read-only.
FROM runner AS runner-dotnet
USER root
RUN apt-get update \
    && apt-get install -y --no-install-recommends libicu72 libssl3 libstdc++6 tzdata zlib1g \
    && rm -rf /var/lib/apt/lists/*
COPY --from=dotnet-sdk /usr/share/dotnet /usr/share/dotnet
RUN ln -s /usr/share/dotnet/dotnet /usr/local/bin/dotnet
ENV DOTNET_ROOT=/usr/share/dotnet \
    DOTNET_CLI_TELEMETRY_OPTOUT=1 \
    DOTNET_NOLOGO=1 \
    DOTNET_SKIP_FIRST_TIME_EXPERIENCE=1 \
    DOTNET_GENERATE_ASPNET_CERTIFICATE=false
RUN dotnet --info >/dev/null && dotnet --version
USER 1000:1000

# A Docker runner (docker: in runner.yaml) starts each job in a container of
# its own by running the docker CLI against the host's daemon. This is the
# runner for that, run in a container with the host's Docker socket mounted:
# the runner plus the CLI, and no toolchain, since jobs run in their own images.
# The CLI stays out of the runner and language images, which are job images:
# a job gets no socket, so a docker command there could only fail.
FROM docker:29.10.2-cli AS docker-cli

FROM runner AS runner-docker
COPY --from=docker-cli /usr/local/bin/docker /usr/local/bin/docker
RUN docker --version
