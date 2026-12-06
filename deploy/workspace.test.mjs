import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const run = promisify(execFile);

test("a stuck X readiness probe cannot start the desktop after the deadline", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "persona-workspace-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const started = join(root, "desktop-started");
  for (const [name, command] of Object.entries({
    "dbus-daemon": "exec sleep 60",
    Xvfb: "exec sleep 60",
    xdpyinfo: "exec sleep 12",
    openbox: ': > "$WORKSPACE_TEST_STARTED"; exit 1',
    pcmanfm: "exec sleep 60",
  })) {
    await writeFile(join(root, name), `#!/bin/sh\n${command}\n`, { mode: 0o700 });
  }

  await assert.rejects(
    run(process.execPath, [fileURLToPath(new URL("./workspace.mjs", import.meta.url))], {
      timeout: 20_000,
      env: {
        ...process.env,
        PATH: `${root}:${process.env.PATH}`,
        DISPLAY: ":99",
        DBUS_SESSION_BUS_ADDRESS: `unix:path=${root}/bus`,
        XDG_RUNTIME_DIR: join(root, "runtime"),
        WORKSPACE_TEST_STARTED: started,
      },
    }),
    { code: 1 },
  );
  assert.equal(existsSync(started), false);
});
