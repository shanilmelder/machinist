#!/usr/bin/env bash
# runner-changed.sh BASE [HEAD]
#
# Says whether the runner images need building again: prints "true" when a
# file the runner images are made from changed between BASE and HEAD (HEAD by
# default), and "false" when only the control plane, documentation or tests
# did. publish-image.yml passes the commit the published runner image was
# built from, so a change is never missed, even after a failed publish.
#
# The runner images hold the same machinist binary as the control plane, but
# run only its runner side: the Go packages the runner, the sandboxes and the
# commands steps run import. A change to any other package, such as the
# control plane, the engine or the web app, leaves what a runner does alone.
# So does a test. When in doubt, it says "true".
#
# RUNNER_PACKAGE_DIRS, one directory a line relative to the repository, stands
# in for the go list call, so the tests need no Go toolchain.
set -euo pipefail

base=${1:?usage: runner-changed.sh BASE [HEAD]}
head=${2:-HEAD}

# The packages a runner runs: the runner and its sandboxes, the step-side
# commands (agent, ship, pull requests) and the CLI that holds them, and
# everything they import. The CLI also holds the control plane's commands,
# so a change to it counts, to be safe.
runner_roots=(
  ./cmd/machinist
  ./internal/cli
  ./internal/agentrunner
  ./internal/dockerrunner
  ./internal/kuberunner
  ./internal/runner
  ./internal/harness
  ./internal/ship
  ./internal/updater
)

if ! git cat-file -e "$base^{commit}" 2>/dev/null; then
  echo "runner-changed: $base is not a commit here; building the runner" >&2
  echo true
  exit 0
fi

if [ -n "${RUNNER_PACKAGE_DIRS+set}" ]; then
  package_dirs=$RUNNER_PACKAGE_DIRS
else
  root=$(git rev-parse --show-toplevel)
  module=$(go list -m)
  # cmd/machinist and internal/cli import the control plane, its engine and
  # store for its own commands, and the starter factory for machinist init;
  # follow everything else they import. A runner package that imports one of
  # those brings it back in.
  package_dirs=$(
    {
      go list -f '{{.Dir}}' "${runner_roots[@]}"
      go list -f '{{join .Imports "\n"}}' "${runner_roots[@]}" \
        | grep -E "^$module(/|$)" \
        | grep -vE "^$module/(internal/(cli|controlplane|engine|tickets)|cmd/machinist|examples)$" \
        | sort -u \
        | xargs go list -deps -f '{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}'
    } | sed "s#^$root/\{0,1\}##" | sort -u
  )
fi

runner_file() {
  local path=$1 dir
  case $path in
    *_test.go | */testdata/* | *.md) return 1 ;;
    go.mod | go.sum | deploy/docker/* | .dockerignore | .github/workflows/publish-image.yml) return 0 ;;
  esac
  dir=$(dirname "$path")
  while IFS= read -r package; do
    # The module's root package would match every file; skip it.
    [ -z "$package" ] || [ "$package" = "." ] && continue
    # A package's own files, and files it embeds from below it.
    case $dir/ in
      "$package"/*) return 0 ;;
    esac
  done <<< "$package_dirs"
  return 1
}

while IFS= read -r path; do
  [ -z "$path" ] && continue
  if runner_file "$path"; then
    echo "runner-changed: $path changes the runner" >&2
    echo true
    exit 0
  fi
done < <(git diff --name-only "$base" "$head")

echo false
