#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
usage() {
  echo "usage: sh deploy/install.sh [node|go]" >&2
  exit 2
}

if [ "$#" -gt 1 ]; then
  usage
fi

# `install.sh go` deploys the opt-in Go image (deploy/go.Dockerfile); the Node
# service stays the default while the Go backend finishes the app RPCs.
case "${1:-node}" in
  node)
    compose=deploy/compose.yaml
    install="node apps/controller/src/install.ts /control /source"
    ;;
  go)
    compose=deploy/compose.go.yaml
    install="controller install /control /source"
    ;;
  *)
    usage
    ;;
esac

engine=${PERSONA_DEPLOY_ENGINE:-}
case "$engine" in
  ''|docker|kiri) ;;
  *) echo 'PERSONA_DEPLOY_ENGINE must be docker or kiri.' >&2; exit 2 ;;
esac

as_admin() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

docker_host=unix:///var/run/docker.sock

run_docker() {
  if [ -w /var/run/docker.sock ]; then
    env -u DOCKER_CONTEXT docker --host "$docker_host" "$@"
  else
    as_admin env -u DOCKER_CONTEXT \
      "PERSONA_ENGINE_SOCKET=${PERSONA_ENGINE_SOCKET:-/var/run/docker.sock}" \
      "PERSONA_CONTAINER_ENGINE=docker" docker --host "$docker_host" "$@"
  fi
}

find_compose_cli() {
  if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
    compose_cli=docker
  elif [ -x /usr/libexec/kiri/bin/docker ] &&
       /usr/libexec/kiri/bin/docker compose version >/dev/null 2>&1; then
    compose_cli=/usr/libexec/kiri/bin/docker
  else
    return 1
  fi
}

require_docker_compose() {
  if ! run_docker compose version >/dev/null 2>&1; then
    echo 'Docker Compose is required when targeting Docker.' >&2
    exit 1
  fi
}

literal_compose_project() {
  # Consider only an unambiguous single-line value when there is no unprivileged CLI.
  LC_ALL=C awk '
    { sub(/\r$/, "") }
    /^[[:blank:]]*(#|$)/ { next }
    {
      sub(/^[[:blank:]]*(export[[:blank:]]+)?/, "")
      if ($0 !~ /^[A-Za-z_][A-Za-z0-9_.-]*[[:blank:]]*([=:]|$)/) { invalid = 1; exit }
      key = $0
      sub(/[[:blank:]=:].*$/, "", key)
      if (!sub(/^[^=:]*[=:][[:blank:]]*/, "")) $0 = ""

      if ($0 ~ /^["\047]/) {
        quote = substr($0, 1, 1)
        $0 = substr($0, 2)
        closing = index($0, quote)
        if (!closing || substr($0, 1, closing - 1) ~ /\\/ ||
            substr($0, closing + 1) !~ /^[[:blank:]]*(#.*)?$/) { invalid = 1; exit }
        $0 = substr($0, 1, closing - 1)
      } else {
        # Compose can trim whitespace outside this grammar before a quote.
        if ($0 ~ /^[^[:print:]]/ && $0 ~ /["\047]/) { invalid = 1; exit }
        sub(/ #.*$/, "")
        sub(/[[:blank:]]+$/, "")
      }

      if (key == "COMPOSE_PROJECT_NAME") {
        if (++found != 1 || $0 !~ /^[a-z0-9][a-z0-9_-]*$/) { invalid = 1; exit }
        name = $0
      }
    }
    END { if (invalid || found != 1) exit 1; print name }
  ' "$1"
}

compose_env=
if [ -f deploy/.env ]; then
  # The existing Compose project directory is deploy/.
  compose_env=deploy/.env
elif [ -f .env ]; then
  compose_env=.env
fi
project=${COMPOSE_PROJECT_NAME:-}
if [ -z "$project" ] && [ -n "$compose_env" ]; then
  # Read dotenv through Compose, without using the Kiri wrapper: even
  # "kiri compose config" requires the daemon we have not selected yet.
  if ! find_compose_cli; then
    if [ "$engine" = docker ]; then
      require_docker_compose
      # An exported empty value still takes precedence over the dotenv value.
      if [ "${COMPOSE_PROJECT_NAME+x}" = x ] || ! project=$(literal_compose_project "$compose_env"); then
        echo 'Set COMPOSE_PROJECT_NAME explicitly when Compose needs sudo and the project cannot be inferred safely.' >&2
        exit 1
      fi
    else
      if ! command -v kiri >/dev/null 2>&1; then
        sh deploy/install-kiri.sh
      fi
      if ! find_compose_cli; then
        echo 'Docker Compose CLI not found. Install the full Kiri package or Docker Compose.' >&2
        exit 1
      fi
    fi
  fi
  if [ -z "$project" ]; then
    configuration=$("$compose_cli" compose --env-file "$compose_env" -f "$compose" config --no-env-resolution)
    project=$(printf '%s\n' "$configuration" | awk '
      /^name: / {
        name = substr($0, 7)
        gsub(/^[\047"]|[\047"]$/, "", name)
        print name
        exit
      }')
    unset configuration
  fi
  if [ -z "$project" ]; then
    echo 'Could not resolve the Compose project name.' >&2
    exit 1
  fi
fi
project=${project:-deploy}
case "$project" in
  [a-z0-9]*) ;;
  *) echo 'Invalid COMPOSE_PROJECT_NAME.' >&2; exit 2 ;;
esac
case "$project" in
  *[!a-z0-9_-]*) echo 'Invalid COMPOSE_PROJECT_NAME.' >&2; exit 2 ;;
esac
state_dir=data/deploy-engines
state_file=$state_dir/$project

run_kiri() {
  if [ -w /run/kiri/docker.sock ]; then
    KIRI_SOCKET=/run/kiri/docker.sock kiri "$@"
  else
    as_admin env KIRI_SOCKET=/run/kiri/docker.sock PERSONA_ENGINE_SOCKET=/run/kiri/docker.sock \
      PERSONA_CONTAINER_ENGINE=kiri kiri "$@"
  fi
}

project_has_data() {
  printf '%s\n' "$1" | grep -Fx -e "${project}_app-data" -e "${project}_control-data" >/dev/null
}

if [ -z "$engine" ] && [ -f "$state_file" ]; then
  engine=$(cat "$state_file")
  case "$engine" in
    docker|kiri) ;;
    *) echo "Invalid saved engine for project $project." >&2; exit 1 ;;
  esac
fi
if [ -z "$engine" ]; then
  docker_volumes=
  kiri_volumes=
  # Probe the two socket paths explicitly so a Docker alias to Kiri isn't
  # mistaken for a separate installation.
  if [ -S /var/run/docker.sock ] && [ ! /var/run/docker.sock -ef /run/kiri/docker.sock ]; then
    docker_volumes=$(run_docker volume ls --format '{{.Name}}')
  fi
  if [ -S /run/kiri/docker.sock ]; then
    kiri_volumes=$(run_kiri volume ls --format '{{.Name}}')
  fi
  engine=kiri
  if project_has_data "$docker_volumes"; then
    if project_has_data "$kiri_volumes"; then
      echo "Project $project has volumes on Docker and Kiri. Set PERSONA_DEPLOY_ENGINE=docker or kiri." >&2
      exit 1
    fi
    engine=docker
    echo 'Keeping the existing Persona deployment on Docker.'
  fi
fi
if [ "$engine" = docker ]; then
  if [ /var/run/docker.sock -ef /run/kiri/docker.sock ]; then
    echo 'Docker is unavailable at its original socket.' >&2
    exit 1
  fi
  require_docker_compose
fi
# Stage the selection before changing a service and publish it after Compose
# reports it healthy. The previous selection survives a failed migration.
(umask 077; mkdir -p "$state_dir")
pending=$(mktemp "$state_dir/.engine.XXXXXX")
owner_code_directory=
trap 'rm -f "$pending"; if [ -n "$owner_code_directory" ]; then rm -rf "$owner_code_directory"; fi' EXIT
printf '%s\n' "$engine" > "$pending"

case "$engine" in
  docker)
    PERSONA_ENGINE_SOCKET=/var/run/docker.sock
    ;;
  kiri)
    if ! command -v kiri >/dev/null 2>&1; then
      sh deploy/install-kiri.sh
    fi
    # Kiri ships the systemd unit without starting it during package installation.
    if [ ! -S /run/kiri/docker.sock ]; then
      as_admin systemctl enable --now kiri.service
      attempts=0
      until [ -S /run/kiri/docker.sock ]; do
        if [ "$attempts" -ge 30 ]; then
          echo 'Kiri did not create its socket. Check journalctl -u kiri.service.' >&2
          exit 1
        fi
        attempts=$((attempts + 1))
        sleep 1
      done
    fi
    PERSONA_ENGINE_SOCKET=/run/kiri/docker.sock
    ;;
esac
PERSONA_CONTAINER_ENGINE=$engine
export PERSONA_ENGINE_SOCKET PERSONA_CONTAINER_ENGINE

run_engine() {
  if [ "$engine" = docker ]; then
    run_docker "$@"
  else
    run_kiri "$@"
  fi
}

run_compose() {
  if [ -n "$compose_env" ]; then
    set -- --env-file "$compose_env" "$@"
  fi
  run_engine compose --project-name "$project" -f "$compose" "$@"
}

[ "$(run_engine info --format '{{.OSType}}')" = linux ]
run_compose build
run_compose run --rm --no-deps -v "$PWD:/source:ro" controller $install
run_compose up -d --wait --wait-timeout 120
# Compose has already started this stack. Keep targeting it on retries,
# even if the optional published-port check below reports a host problem.
mv -f "$pending" "$state_file"
if command -v curl >/dev/null 2>&1; then
  attempts=0
  until curl --noproxy '*' --fail --silent --max-time 2 http://127.0.0.1:4310/health >/dev/null; do
    if [ "$attempts" -ge 30 ]; then
      echo "Persona passed container health checks but did not respond on port 4310. Project $project remains on $engine." >&2
      exit 1
    fi
    attempts=$((attempts + 1))
    sleep 1
  done
fi
owner_code_directory=$(mktemp -d)
printf '%s\n' 'Persona: http://localhost:4310'
if run_compose cp app:/data/owner-code "$owner_code_directory" 2>/dev/null &&
   [ -s "$owner_code_directory/owner-code" ]; then
  owner_code_file=$owner_code_directory/owner-code
  if [ -r "$owner_code_file" ]; then
    owner_code=$(cat "$owner_code_file")
  else
    owner_code=$(as_admin cat "$owner_code_file")
  fi
  printf 'Código inicial do administrador: %s\n' "$owner_code"
fi
