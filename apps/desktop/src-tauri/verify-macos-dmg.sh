#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
app=target/release/bundle/macos/Persona.app
test -x "$app/Contents/MacOS/persona"
test -x "$app/Contents/Resources/node"
test -x "$app/Contents/Resources/runtime/persona"
test -f "$app/Contents/Resources/installer.json"
test -f "$app/Contents/Resources/runtime/server.mjs"
test "$(lipo -archs "$app/Contents/MacOS/persona")" = "$PACKAGE_ARCH"
test "$(lipo -archs "$app/Contents/Resources/node")" = "$PACKAGE_ARCH"
codesign --verify --strict "$app"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/home" target/preview
# Run directly from the same app bundle shipped in the DMG, with a disposable
# home. The existing smoke selects direct mode; hosted runners do not prove Kiri.
env HOME="$work/home" python3 - "$app/Contents/MacOS/persona" <<'PY'
import subprocess, sys
result = subprocess.run([sys.argv[1], "--smoke-test"], text=True, capture_output=True, timeout=120)
print(result.stdout)
print(result.stderr, file=sys.stderr)
result.check_returncode()
assert "loopback navigation finished after native cookie verification" in result.stdout
PY
ditto "$app" "$work/Persona.app"
ln -s /Applications "$work/Applications"
mkdir "$work/distribution"
mv "$work/Persona.app" "$work/Applications" "$work/distribution/"
name="Persona_0.1.0_macos-${PACKAGE_ARCH}.dmg"
hdiutil create -volname "Persona" -srcfolder "$work/distribution" -format UDZO -ov "target/preview/$name"
hdiutil verify "target/preview/$name"
(cd target/preview && shasum -a 256 "$name" > SHA256SUMS.txt)
