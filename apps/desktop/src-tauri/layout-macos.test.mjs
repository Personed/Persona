import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cp, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

test("installed macOS resources never read/write a Windows data folder", async () => {
  const root = await mkdtemp(join(tmpdir(), "persona-mac-layout-"));
  try {
    await cp(
      new URL("./layout.mjs", import.meta.url),
      join(root, "layout.mjs"),
    );
    await writeFile(join(root, "installer.json"), "{}");
    const result = spawnSync(
      process.execPath,
      [
        "--input-type=module",
        "-e",
        `Object.defineProperty(process, "platform", {value: "darwin"}); const l = await import(${JSON.stringify(pathToFileURL(join(root, "layout.mjs")).href)}); console.log(l.dataDirectory);`,
      ],
      {
        env: { ...process.env, HOME: root, LOCALAPPDATA: join(root, "wrong") },
        encoding: "utf8",
      },
    );
    assert.equal(result.status, 0, result.stderr);
    assert.equal(
      result.stdout.trim(),
      join(root, "Library", "Application Support", "app.persona.desktop"),
    );
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});
