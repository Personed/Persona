import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFile, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { buildPilotContainerRuntime } from "./build-pilot-bundle.mjs";

test("the installed supervisor loads the bundled container runtime using normal Node", async (t) => {
  const stage = await mkdtemp(join(tmpdir(), "persona-kiri-package-"));
  t.after(() => rm(stage, { recursive: true, force: true }));
  for (const filename of [
    "layout.mjs",
    "docker-profile.mjs",
    "docker-service.mjs",
  ])
    await copyFile(new URL(filename, import.meta.url), join(stage, filename));
  await writeFile(join(stage, "installer.json"), "{}");
  const runtime = join(stage, "runtime");
  const old = join(runtime, "node_modules", "@persona", "hosting", "src");
  await mkdir(old, { recursive: true });
  await copyFile(
    new URL("../../../deploy/release.json", import.meta.url),
    join(runtime, "release.json"),
  );
  await copyFile(
    new URL("../../../packages/hosting/src/stack.ts", import.meta.url),
    join(old, "stack.ts"),
  );
  await copyFile(
    new URL("../../../packages/hosting/src/install.ts", import.meta.url),
    join(old, "install.ts"),
  );
  await buildPilotContainerRuntime(runtime);
  const child = spawnSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      `
    import assert from "node:assert/strict";
    const { loadPilotDockerRuntime } = await import("./docker-service.mjs");
    const { LocalStack, release } = await loadPilotDockerRuntime();
    assert.equal(typeof LocalStack, "function");
    assert.equal(release.serviceImage, "persona-service:0.1.0-kiri.1");
  `,
    ],
    {
      cwd: stage,
      env: { ...process.env, LOCALAPPDATA: stage },
      encoding: "utf8",
    },
  );
  assert.equal(child.status, 0, child.stderr);
});
