#!/bin/sh
# Entrypoint for the compose image (deploy/docker/Dockerfile).
#
#   setup [init flags]   write a configuration for compose into /config
#   anything else        run machinist with those arguments, from /config
#
# State is split so agent steps never see the control plane's database:
#   /config/.machinist   control plane: database (the `state` volume)
#   /runner              runner: its token and run workspaces (the `runner` volume)
set -eu

config_dir=/config
config=$config_dir/config.yaml
runner_config=$config_dir/runner.yaml
state_token=$config_dir/.machinist/runner.token
runner_dir=/runner
runner_token=$runner_dir/runner.token

fail() {
  echo "machinist-docker: $*" >&2
  exit 1
}

warn() {
  echo "machinist-docker: warning: $*" >&2
}

# init writes a configuration for one machine. In compose the runner is another
# container: the control plane listens on every interface of its own container
# (compose.yaml decides which host addresses publish it), the runner reaches it
# by service name, and the runner keeps its token and workspaces in its own
# volume. Only the untouched defaults are rewritten.
configure_compose() {
  sed -i 's|^  listen: 127\.0\.0\.1:7331$|  listen: 0.0.0.0:7331|' "$config"
  sed -i \
    -e 's|^control_plane: http://127\.0\.0\.1:7331$|control_plane: http://control-plane:7331|' \
    -e "s|^token_file: \.machinist/runner\.token\$|token_file: $runner_token|" \
    -e "s|^data_directory: \.machinist/runner\$|data_directory: $runner_dir/data|" \
    "$runner_config"
  if ! grep -q "^token_file: $runner_token\$" "$runner_config" ||
    ! grep -q "^data_directory: $runner_dir/data\$" "$runner_config"; then
    warn "runner.yaml was customized; set token_file: $runner_token and data_directory: $runner_dir/data in it by hand."
  fi
}

setup() {
  # init makes a new runner token only when its file is missing, and revokes
  # the old one. Put an existing token back first so running setup again keeps
  # the runner signed in.
  if [ -f "$runner_token" ] && [ ! -e "$state_token" ]; then
    cp "$runner_token" "$state_token"
  fi
  # init's own next steps are for a host install; compose has its own below.
  output=$(machinist init "$config_dir" "$@")
  printf '%s\n' "$output" | sed '/^Next steps:/,$d'
  # The runner token belongs to the runner alone: the control plane keeps only
  # its hash in the database.
  install -m 0600 "$state_token" "$runner_token"
  rm -f "$state_token"
  configure_compose
  cat <<'EOF'

Configured for Docker Compose. Next:
  1. docker compose up -d
     (if Machinist is already running: docker compose up -d --force-recreate runner)
  2. docker compose exec control-plane machinist token create admin
  3. Open http://127.0.0.1:7331 and sign in with that token.
EOF
}

if [ "${1:-}" = "setup" ]; then
  shift
  setup "$@"
  exit 0
fi

# The control plane reads config.yaml; a runner reads only runner.yaml, so a
# runner whose control plane is on another machine needs no config.yaml.
case "${1:-}" in
  start)
    if [ ! -f "$config" ]; then
      fail "no config.yaml in the configuration directory.
Create one first: docker compose run --rm setup --repo owner/name --handle <github-login>"
    fi
    ;;
  runner)
    if [ ! -f "$runner_config" ]; then
      fail "no runner.yaml in the configuration directory.
Create one first: docker compose run --rm setup --repo owner/name --handle <github-login>"
    fi
    ;;
esac

exec machinist "$@"
