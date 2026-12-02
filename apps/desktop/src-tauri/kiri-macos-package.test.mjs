import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const read = (file) => readFile(new URL(file, import.meta.url), "utf8");

test("macOS installer includes the private Kiri helper before assembling the DMG", async () => {
  const installer = await read("./build-installer.mjs");
  assert.match(installer, /bundle-kiri-macos\.sh/);
  const workflow = await read("../../../.github/workflows/desktop-macos.yml");
  assert.match(workflow, /verify-macos-dmg\.sh/);
  const verify = await read("./verify-macos-dmg.sh");
  assert.match(verify, /--kiri-smoke-test/);
});
