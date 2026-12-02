#!/usr/bin/env bash
set -euo pipefail

# Use the original release's kernel, guest image, tools, and license notices.
version=0.3.0
arch="$(uname -m)"
case "$arch" in
  arm64) sha=efa89acd6fa0223b417a23d36e86eaa3f03c32f5ec348b15ab9a0ac703ef1282 ;;
  x86_64) sha=3e5edd4b944a5de487cdecf3c3900e5c072e4744a58cb121817aeb9b6953e03d ;;
  *) echo "Unsupported Kiri architecture: $arch" >&2; exit 1 ;;
esac
app="${1:?missing Persona.app}"
test -x "$app/Contents/MacOS/persona"
work="$(mktemp -d /tmp/persona-kiri-build.XXXXXX)"
mounted=0
cleanup() {
  if [ "$mounted" -eq 1 ]; then
    hdiutil detach "$work/mount" >/dev/null || return
  fi
  rm -rf "$work"
}
trap cleanup EXIT
dmg="$work/Kiri.dmg"
curl -fsSL --retry 3 --max-time 120 \
  "https://github.com/libracoder/kiri/releases/download/v${version}/Kiri-${version}-${arch}.dmg" -o "$dmg"
printf '%s  %s\n' "$sha" "$dmg" | shasum -a 256 -c -
mkdir "$work/mount"
hdiutil attach -readonly -nobrowse -mountpoint "$work/mount" "$dmg"
mounted=1
source="$work/mount/Kiri.app"
codesign --verify --deep --strict "$source"
for name in LICENSE NOTICE KERNEL_SOURCE_OFFER.md; do
  test -s "$source/Contents/Resources/$name"
done
helper="$app/Contents/Helpers/PersonaKiri.app"
test ! -e "$helper"
mkdir -p "$(dirname "$helper")"
ditto "$source" "$helper"
/usr/libexec/PlistBuddy -c 'Set :CFBundleIdentifier dev.kiri.app.persona' "$helper/Contents/Info.plist"
/usr/libexec/PlistBuddy -c 'Set :CFBundleName Persona Kiri' "$helper/Contents/Info.plist"
# The distinct Kiri flavor prevents collisions with standalone Kiri's state,
# Finder and local domains. Persona invokes the daemon, not the GUI or setup.
printf '%s\n' '<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>com.apple.security.virtualization</key><true/></dict></plist>' > "$work/virtualization.plist"
codesign --force --sign - --entitlements "$work/virtualization.plist" "$helper"
codesign --verify --deep --strict "$helper"
test "$("$helper/Contents/MacOS/kiri" --version)" = "kiri $version"
# Sign inside-out. Deep signing the whole app would strip the helper entitlement.
codesign --force --sign - "$app"
codesign --verify --deep --strict "$app"
