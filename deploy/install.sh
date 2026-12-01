#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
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
    echo "usage: sh deploy/install.sh [node|go]" >&2
    exit 2
    ;;
esac

as_admin() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

engine=${PERSONA_DEPLOY_ENGINE:-}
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

if [ -z "$engine" ]; then
  engine=kiri
  # The original Compose files used the deploy project and these named volumes.
  # Only check Docker's local socket, never whatever the user's context selects.
  if [ -S /var/run/docker.sock ] && [ ! /var/run/docker.sock -ef /run/kiri/docker.sock ] &&
     command -v docker >/dev/null 2>&1 &&
     { run_docker volume inspect deploy_app-data >/dev/null 2>&1 ||
       run_docker volume inspect deploy_control-data >/dev/null 2>&1; }; then
    engine=docker
    echo 'Keeping the existing Persona deployment on Docker.'
  fi
fi
case "$engine" in
  docker)
    if [ /var/run/docker.sock -ef /run/kiri/docker.sock ]; then
      echo 'Docker is unavailable at its original socket.' >&2
      exit 1
    fi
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
  *) echo 'PERSONA_DEPLOY_ENGINE must be docker or kiri.' >&2; exit 2 ;;
esac
PERSONA_CONTAINER_ENGINE=$engine
export PERSONA_ENGINE_SOCKET PERSONA_CONTAINER_ENGINE

run_engine() {
  if [ "$engine" = docker ]; then
    run_docker "$@"
  elif [ -w /run/kiri/docker.sock ]; then
    kiri "$@"
  else
    as_admin kiri "$@"
  fi
}

[ "$(run_engine info --format '{{.OSType}}')" = linux ]
run_engine compose -f "$compose" build
run_engine compose -f "$compose" run --rm --no-deps -v "$PWD:/source:ro" controller $install
run_engine compose -f "$compose" up -d --wait --wait-timeout 120
attempts=0
until curl --noproxy '*' --fail --silent --max-time 2 http://127.0.0.1:4310/health >/dev/null; do
  if [ "$attempts" -ge 30 ]; then
    echo 'Persona did not become ready on port 4310.' >&2
    exit 1
  fi
  attempts=$((attempts + 1))
  sleep 1
done
owner_code_directory=$(mktemp -d)
trap 'rm -rf "$owner_code_directory"' EXIT
printf '%s\n' 'Persona: http://localhost:4310'
if run_engine compose -f "$compose" cp app:/data/owner-code "$owner_code_directory" 2>/dev/null &&
   [ -s "$owner_code_directory/owner-code" ]; then
  owner_code_file=$owner_code_directory/owner-code
  if [ -r "$owner_code_file" ]; then
    owner_code=$(cat "$owner_code_file")
  else
    owner_code=$(as_admin cat "$owner_code_file")
  fi
  printf 'Código inicial do administrador: %s\n' "$owner_code"
fi
