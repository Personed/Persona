import assert from "node:assert/strict";
import { test } from "vitest";
import {
  managedEngineInstall,
  resolveDefaultEngineCommand,
} from "../src/harness/engine-command.ts";

const provider = {
  id: "pi",
  command: "pi",
  package: "@earendil-works/pi-coding-agent@1.4.0",
} as const;
const ready = Promise.resolve({
  home: "/private/bot",
  cwd: "/private/bot/work",
  url: "http://127.0.0.1",
});

test("resolve falls back to npm's versioned installer path on the same worker", async () => {
  const installed = "/private/bot/runtime/pi/1.4.0/node_modules/.bin/pi";
  assert.equal(
    managedEngineInstall("/private/bot", provider).command,
    installed,
  );
  const checked: string[] = [];
  const result = await resolveDefaultEngineCommand(
    {
      ready,
      async resolve(command) {
        checked.push(command);
        return command === installed ? installed : null;
      },
    },
    provider,
  );
  assert.equal(result, installed);
  assert.deepEqual(checked, ["pi", installed]);
});

test("resolve keeps the existing native default if it is present", async () => {
  const checked: string[] = [];
  const result = await resolveDefaultEngineCommand(
    {
      ready,
      async resolve(command) {
        checked.push(command);
        return "/usr/local/bin/pi";
      },
    },
    provider,
  );
  assert.equal(result, "/usr/local/bin/pi");
  assert.deepEqual(checked, ["pi"]);
});

test("resolve does not invent an installation directory for custom engines", async () => {
  const checked: string[] = [];
  const result = await resolveDefaultEngineCommand(
    {
      ready,
      async resolve(command) {
        checked.push(command);
        return null;
      },
    },
    { id: "acp", command: "custom-agent", package: "" },
  );
  assert.equal(result, null);
  assert.deepEqual(checked, ["custom-agent"]);
});
