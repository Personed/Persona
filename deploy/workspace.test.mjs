import assert from "node:assert/strict";
import { execFile, spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync, watch } from "node:fs";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const run = promisify(execFile);
const workspaceScript = fileURLToPath(new URL("./workspace.mjs", import.meta.url));

async function fixture(t, probeCommand) {
  const root = await mkdtemp(join(tmpdir(), "persona-workspace-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const started = join(root, "desktop-started");
  const probePid = join(root, "probe.pid");
  for (const [name, command] of Object.entries({
    "dbus-daemon": "exec sleep 60",
    Xvfb: "exec sleep 60",
    xdpyinfo: probeCommand,
    openbox: ': > "$WORKSPACE_TEST_STARTED"; exit 1',
    xcompmgr: "exec sleep 60",
    pcmanfm: "exec sleep 60",
  })) {
    await writeFile(join(root, name), `#!/bin/sh\n${command}\n`, { mode: 0o700 });
  }
  return {
    root,
    started,
    probePid,
    env: {
      ...process.env,
      PATH: `${root}:${process.env.PATH}`,
      DISPLAY: ":99",
      AT_SPI_BUS: "",
      DBUS_SESSION_BUS_ADDRESS: `unix:path=${root}/bus`,
      XDG_RUNTIME_DIR: join(root, "runtime"),
      WORKSPACE_TEST_STARTED: started,
      WORKSPACE_TEST_PROBE_PID: probePid,
    },
  };
}

test("a stuck X readiness probe cannot start the desktop after the deadline", async (t) => {
  const { started, env } = await fixture(t, "exec sleep 12");
  await assert.rejects(
    run(process.execPath, [workspaceScript], { timeout: 20_000, env }),
    { code: 1 },
  );
  assert.equal(existsSync(started), false);
});

test("a wall-clock adjustment does not shorten the X readiness deadline", async (t) => {
  const { root, started, env } = await fixture(
    t,
    'if [ -f "$WORKSPACE_TEST_PROBE_PID" ]; then exit 0; fi\n' +
      ': > "$WORKSPACE_TEST_PROBE_PID"\nexit 1',
  );
  const clock = join(root, "clock.mjs");
  await writeFile(
    clock,
    'import { existsSync } from "node:fs";\n' +
      'const originalNow = Date.now;\n' +
      'Date.now = () => originalNow() + (existsSync(process.env.WORKSPACE_TEST_PROBE_PID) ? 60_000 : 0);\n',
  );
  await assert.rejects(
    run(process.execPath, ["--import", clock, workspaceScript], { timeout: 20_000, env }),
    { code: 1 },
  );
  assert.equal(existsSync(started), true);
});

test("workspace shutdown waits for its active readiness probe", { timeout: 10_000 }, async (t) => {
  const { root, probePid, env } = await fixture(
    t,
    'printf "%s\\n" "$$" > "$WORKSPACE_TEST_PROBE_PID.tmp"\n' +
      'mv "$WORKSPACE_TEST_PROBE_PID.tmp" "$WORKSPACE_TEST_PROBE_PID"\n' +
      "exec sleep 5",
  );
  const probeStarted = new Promise((resolve) => {
    const watcher = watch(root, (_event, filename) => {
      if (filename === "probe.pid") resolve();
    });
    t.after(() => watcher.close());
  });
  const workspace = spawn(process.execPath, [workspaceScript], { env, stdio: "ignore" });
  const exited = once(workspace, "exit");
  t.after(() => workspace.kill("SIGTERM"));
  await probeStarted;

  const pid = Number(await readFile(probePid, "utf8"));
  workspace.kill("SIGTERM");
  assert.deepEqual(await exited, [0, null]);
  assert.throws(() => process.kill(pid, 0), { code: "ESRCH" });
});
