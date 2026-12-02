import { createRequire } from "node:module";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../../../", import.meta.url));
const require = createRequire(join(root, "apps/desktop/package.json"));
const { build } = require("esbuild");

export async function buildPilotBundle(entry, output) {
  await build({
    entryPoints: [entry],
    outfile: output,
    bundle: true,
    platform: "node",
    format: "esm",
    target: "node24",
    sourcemap: false,
    logLevel: "warning",
  });
}

export async function buildPilotContainerRuntime(directory) {
  await buildPilotBundle(
    join(root, "packages/hosting/src/stack.ts"),
    join(directory, "hosting-stack.mjs"),
  );
  await buildPilotBundle(
    join(root, "packages/hosting/src/install.ts"),
    join(directory, "hosting-install.mjs"),
  );
}
