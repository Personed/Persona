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
helper="$app/Contents/Helpers/PersonaKiri.app"
test "$(lipo -archs "$helper/Contents/MacOS/kiri")" = "$PACKAGE_ARCH"
test -x "$helper/Contents/Resources/bin/docker"
test -x "$helper/Contents/Resources/bin/cli-plugins/docker-compose"
codesign --verify --deep --strict "$app"
work="$(mktemp -d /tmp/persona-smoke.XXXXXX)"
# macOS presents the temporary root under /var, which is a symlink. Persona
# intentionally rejects symlinks in a synthetic profile's ancestry.
work="$(cd "$work" && pwd -P)"
mounted=0
cleanup() {
  if [ "$mounted" -eq 1 ]; then
    hdiutil detach "$work/mount" >/dev/null || return
  fi
  rm -rf "$work"
}
trap cleanup EXIT
mkdir -p "$work/home" target/preview
# Run directly from the same app bundle shipped in the DMG, with a disposable
# home, before validating the separate embedded-Kiri path against the DMG.
run_smoke() {
env HOME="$1" python3 - "$2" "$3" "$4" <<'PY'
import os, pathlib, signal, subprocess, sys, tempfile, time
with tempfile.TemporaryDirectory() as tmp:
    path = pathlib.Path(tmp) / "persona.log"
    with path.open("wb") as log, path.open("rb") as reader:
        with subprocess.Popen([sys.argv[1], sys.argv[2]],
                              stdout=log, stderr=subprocess.STDOUT,
                              start_new_session=True) as process:
            deadline = time.monotonic() + int(sys.argv[3])
            output = bytearray()
            def drain():
                chunk = reader.read()
                if chunk:
                    output.extend(chunk)
                    sys.stdout.buffer.write(chunk)
                    sys.stdout.buffer.flush()
            while process.poll() is None and time.monotonic() < deadline:
                drain()
                time.sleep(1)
            status = process.poll()
            if status is None:
                os.killpg(process.pid, signal.SIGKILL)
                process.wait()
                status = 124
            drain()
assert status == 0, f"Persona startup exited with {status}"
assert b"loopback navigation finished after native cookie verification" in output
PY
}
run_smoke "$work/home" "$app/Contents/MacOS/persona" --smoke-test 120
ditto "$app" "$work/Persona.app"
ln -s /Applications "$work/Applications"
mkdir "$work/distribution"
mv "$work/Persona.app" "$work/Applications" "$work/distribution/"
name="Persona_0.1.0_macos-${PACKAGE_ARCH}.dmg"
hdiutil create -volname "Persona" -srcfolder "$work/distribution" -format UDZO -ov "target/preview/$name"
hdiutil verify "target/preview/$name"
mkdir "$work/mount"
hdiutil attach -readonly -nobrowse -mountpoint "$work/mount" "target/preview/$name"
mounted=1
shipped="$work/mount/Persona.app"
codesign --verify --deep --strict "$shipped"
if [ "$PACKAGE_ARCH" = x86_64 ]; then
  # Start the actual desktop from a copy of the mounted DMG with a fresh home.
  # Intel runners advertise hardware virtualization; fail if that changes.
  test "$(sysctl -n kern.hv_support)" = 1
  ditto "$shipped" "$work/First Use.app"
  # Darwin's socket path has a length limit. Use a short private directory.
  mkdir -m 700 "$work/kiri"
  run_smoke "$work/kiri" "$work/First Use.app/Contents/MacOS/persona" --kiri-smoke-test 1920
  socket="$work/kiri/.kiri-persona/run/docker.sock"
  test -d "$work/kiri/.kiri-persona/data"
  test ! -e "$work/kiri/.kiri"
  test ! -e "$work/kiri/.docker"
  test ! -e "$work/kiri/Library/LaunchAgents"
  if /usr/bin/curl --noproxy '*' -fsS --max-time 1 --unix-socket "$socket" http://localhost/_ping; then
    echo "Persona left its embedded engine running" >&2
    exit 1
  fi
  echo "PERSONA_EMBEDDED_KIRI_FIRST_RUN_OK"
else
  echo "::notice::Apple Silicon app packaged; real Kiri first use requires a Mac with virtualization."
fi
(cd target/preview && shasum -a 256 "$name" > SHA256SUMS.txt)
