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

if ! command -v kiri >/dev/null 2>&1; then
  command -v curl >/dev/null 2>&1 || {
    echo 'Persona needs curl to install Kiri automatically.' >&2
    exit 1
  }
  command -v bash >/dev/null 2>&1 || {
    echo 'Persona needs bash to install Kiri automatically.' >&2
    exit 1
  }
  echo 'Installing Kiri with the official Linux installer…'
  kiri_installer=$(mktemp)
  trap 'rm -f "$kiri_installer"' EXIT
  curl -fsSL https://runkiri.com/install.sh -o "$kiri_installer"
  bash "$kiri_installer"
  rm -f "$kiri_installer"
  trap - EXIT
fi

as_admin() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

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

run_kiri() {
  if [ -w /run/kiri/docker.sock ]; then
    kiri "$@"
  else
    as_admin kiri "$@"
  fi
}

[ "$(run_kiri info --format '{{.OSType}}')" = linux ]
run_kiri compose -f "$compose" build
run_kiri compose -f "$compose" run --rm --no-deps -v "$PWD:/source:ro" controller $install
run_kiri compose -f "$compose" up -d
owner_code_directory=$(mktemp -d)
trap 'rm -rf "$owner_code_directory"' EXIT
run_kiri compose -f "$compose" cp app:/data/owner-code "$owner_code_directory"
owner_code_file=$owner_code_directory/owner-code
[ -s "$owner_code_file" ] || {
  echo 'Persona started, but its first-owner code could not be read.' >&2
  exit 1
}
owner_code=$(cat "$owner_code_file")
[ -n "$owner_code" ] || {
  echo 'Persona started, but its first-owner code is empty.' >&2
  exit 1
}
printf '%s\n' 'Persona: http://localhost:4310' "Código inicial do administrador: $owner_code"
