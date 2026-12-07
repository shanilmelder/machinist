# Images for running Machinist entirely in Docker with compose.yaml. Two
# targets share one build of the binary:
#
#   control-plane  the web app and API: the binary, gh and CA certificates
#   runner         runs agent steps in its own container: adds Git, Node, Go,
#                  build tools and the agent CLIs (claude, codex)
#
#   docker build -f deploy/docker/Dockerfile --target control-plane .
#   docker build -f deploy/docker/Dockerfile --target runner .
#
# The host needs nothing but Docker. Works the same on Linux, macOS and
# Windows (Docker Desktop).
#
# Distinct from deploy/kubernetes/*.Dockerfile (cluster images) and
# deploy/cloudrun/Dockerfile (Cloud Run), these images rebuild the web app from
# source, so a checkout with local frontend changes runs as written. Keep the
# tool versions in step with deploy/kubernetes/runner.Dockerfile.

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

FROM golang:1.26.6-bookworm AS target-toolchain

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

FROM node:22.22.2-bookworm-slim AS runner
ARG TARGETARCH
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl git python3 build-essential procps \
    && rm -rf /var/lib/apt/lists/*
ARG CODEX_VERSION=0.157.1
RUN npm install -g "@openai/codex@${CODEX_VERSION}"
ARG CLAUDE_CODE_VERSION=2.1.319
RUN npm install -g "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}"
COPY --from=build /gh /usr/local/bin/gh
# Agents build and test Go repositories, Machinist included.
COPY --from=target-toolchain /usr/local/go /usr/local/go
RUN ln -s /usr/local/go/bin/go /usr/local/bin/go && ln -s /usr/local/go/bin/gofmt /usr/local/bin/gofmt
RUN command -v ps >/dev/null && ps axeww -o pid=,command= >/dev/null
COPY --from=build /machinist /usr/local/bin/machinist
COPY --chmod=0755 deploy/docker/entrypoint.sh /usr/local/bin/machinist-docker
# /config holds runner.yaml (a read-only bind mount from the host). /runner
# (the runner's token and workspaces) and /home/agent (agent CLI logins) are
# named volumes. Creating them here owned by the default user makes fresh
# volumes writable without root.
RUN install -d -o 1000 -g 1000 /config /runner /home/agent /home/agent/.codex
ENV PATH="/usr/local/go/bin:${PATH}" HOME=/home/agent CODEX_HOME=/home/agent/.codex GIT_TERMINAL_PROMPT=0
USER 1000:1000
WORKDIR /config
ENTRYPOINT ["machinist-docker"]
CMD ["runner", "start"]
