#!/bin/sh
set -eu

# Match the version and checksums published by libracoder/kiri.
case "$(uname -m)" in
  x86_64|amd64)
    deb=amd64
    rpm=x86_64
    deb_sha=0faaa0ed2f8af21c4bf37684061978403c97385bfd23a1515239caa210197afc
    rpm_sha=6415525aeeec8a43649c1b807ece0618f0e64eccc00dfa69bcc5001828efabd1
    ;;
  aarch64|arm64)
    deb=arm64
    rpm=aarch64
    deb_sha=82eec4003843ec8804df6891871cc94f48f3315d3573da58c4a31820ea95ad1a
    rpm_sha=33713c2f78869b9fd96c5e18fc8a698c01f0db260318ac0a36dc65df6c5f5a39
    ;;
  *) echo 'Kiri requires x86-64 or ARM64.' >&2; exit 1 ;;
esac

as_admin() {
  if [ "$(id -u)" -eq 0 ]; then "$@"; else sudo "$@"; fi
}

if command -v apt-get >/dev/null 2>&1; then
  file=kiri_0.3.0_$deb.deb
  sha=$deb_sha
  set -- apt-get install -y
elif command -v dnf >/dev/null 2>&1; then
  file=kiri-0.3.0-1.$rpm.rpm
  sha=$rpm_sha
  set -- dnf install -y
elif command -v zypper >/dev/null 2>&1; then
  file=kiri-0.3.0-1.$rpm.rpm
  sha=$rpm_sha
  set -- zypper --non-interactive install --allow-unsigned-rpm
elif command -v yum >/dev/null 2>&1; then
  file=kiri-0.3.0-1.$rpm.rpm
  sha=$rpm_sha
  set -- yum install -y
else
  echo 'Persona needs apt-get, dnf, zypper, or yum to install Kiri.' >&2
  exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl --proto '=https' --proto-redir '=https' --fail --silent --show-error --location \
  --max-time 300 "https://github.com/libracoder/kiri/releases/download/v0.3.0/$file" -o "$tmp/$file"
(cd "$tmp" && printf '%s  %s\n' "$sha" "$file" | sha256sum -c -)
chmod 755 "$tmp"
as_admin "$@" "$tmp/$file"
