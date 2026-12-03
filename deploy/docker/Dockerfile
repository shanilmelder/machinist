# One image for running Machinist entirely in Docker with compose.yaml: the
# control plane and a local runner share it. The runner runs agent steps inside
# its own container, so the host needs nothing but Docker. Works the same on
# Linux, macOS and Windows (Docker Desktop).
#
# Distinct from deploy/kubernetes/*.Dockerfile (cluster images) and
# deploy/cloudrun/Dockerfile (lean control plane), this image rebuilds the web
# app from source, so a checkout with local frontend changes runs as written.
# Keep the tool versions in step with deploy/kubernetes/runner.Dockerfile.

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

FROM golang:1.26.6-bookworm AS target-toolchain

FROM node:22.22.2-bookworm-slim
ARG TARGETARCH
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl git python3 build-essential procps \
    && rm -rf /var/lib/apt/lists/*
ARG CODEX_VERSION=0.157.1
RUN npm install -g "@openai/codex@${CODEX_VERSION}"
ARG CLAUDE_CODE_VERSION=2.1.319
RUN npm install -g "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}"
ARG GH_VERSION=2.102.0
RUN cd /tmp \
    && curl -fsSLO "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_${TARGETARCH}.tar.gz" \
    && curl -fsSLo gh_checksums.txt "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_checksums.txt" \
    && grep "  gh_${GH_VERSION}_linux_${TARGETARCH}.tar.gz$" gh_checksums.txt | sha256sum --check \
    && tar -xzf "gh_${GH_VERSION}_linux_${TARGETARCH}.tar.gz" \
    && install -m 0755 "gh_${GH_VERSION}_linux_${TARGETARCH}/bin/gh" /usr/local/bin/gh \
    && rm -rf gh_*
# Agents build and test Go repositories, Machinist included.
COPY --from=target-toolchain /usr/local/go /usr/local/go
RUN ln -s /usr/local/go/bin/go /usr/local/bin/go && ln -s /usr/local/go/bin/gofmt /usr/local/bin/gofmt
RUN command -v ps >/dev/null && ps axeww -o pid=,command= >/dev/null
COPY --from=build /machinist /usr/local/bin/machinist
COPY --chmod=0755 deploy/docker/entrypoint.sh /usr/local/bin/machinist-docker
# /config holds config.yaml, runner.yaml and factory/ (a bind mount from the
# host). /config/.machinist (control plane database), /runner (runner token and
# workspaces) and /home/agent are named volumes. Creating them here owned by
# the default user makes fresh volumes writable without root.
RUN install -d -o 1000 -g 1000 /config /config/.machinist /runner /home/agent /home/agent/.codex
ENV PATH="/usr/local/go/bin:${PATH}" HOME=/home/agent CODEX_HOME=/home/agent/.codex GIT_TERMINAL_PROMPT=0
USER 1000:1000
WORKDIR /config
EXPOSE 7331
ENTRYPOINT ["machinist-docker"]
CMD ["start"]
