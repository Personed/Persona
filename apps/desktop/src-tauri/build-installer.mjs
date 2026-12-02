import { spawnSync } from "node:child_process";
import {
  access,
  cp,
  mkdir,
  mkdtemp,
  readFile,
  rm,
  writeFile,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import {
  buildPilotBundle,
  buildPilotContainerRuntime,
} from "./build-pilot-bundle.mjs";
import { buildRuntime } from "./build-runtime.mjs";

const mac = process.platform === "darwin";
if (
  !(mac || process.platform === "win32") ||
  Number(process.versions.node.split(".")[0]) < 24
)
  throw new Error("The installer requires Windows or macOS and Node >=24.");
const binaryName = mac ? "persona" : "persona.exe";
const nodeName = mac ? "node" : "node.exe";
const base = fileURLToPath(new URL("./", import.meta.url));
// NSIS cannot open deep dependency paths beneath a long checkout path.
// Legacy pnpm deploy also breaks when the stage and checkout are on different drives.
const temporary = join(process.env.RUNNER_TEMP ?? tmpdir(), "opencode");
await mkdir(temporary, { recursive: true });
const stage = await mkdtemp(join(temporary, "pi-"));
await buildRuntime(join(stage, "runtime"));
await buildPilotContainerRuntime(join(stage, "runtime"));
// The supervisor launches the Go service; bundle its binary and wire contract.
const serviceBin = process.env.PERSONA_SERVICE_BIN;
if (!serviceBin)
  throw new Error("PERSONA_SERVICE_BIN must point at the built persona binary");
await cp(serviceBin, join(stage, "runtime", binaryName));
await cp(
  join(base, "..", "..", "..", "contracts", "api"),
  join(stage, "runtime", "contracts", "api"),
  { recursive: true },
);
for (const entry of [
  "runtime/release.json",
  `runtime/${binaryName}`,
  "runtime/contracts/api/procedures.json",
  "runtime/hosting-stack.mjs",
  "runtime/hosting-install.mjs",
  "runtime/work/deploy/workspace.Dockerfile",
  "runtime/work/deploy/proxy.Dockerfile",
  "runtime/work/packages/agent/src/harness/worker.mjs",
])
  await access(join(stage, entry));
await cp(process.execPath, join(stage, nodeName));
for (const entry of [
  "layout.mjs",
  "supervisor.mjs",
  "docker-profile.mjs",
  "docker-service.mjs",
  "service.mjs",
  "service-child.mjs",
  "service-transport.mjs",
  "stop-child.mjs",
  "local-session.mjs",
  "remote-probe.mjs",
])
  await cp(join(base, entry), join(stage, entry));
await buildPilotBundle(
  join(base, "import-backup.mjs"),
  join(stage, "import-backup.mjs"),
);
await buildPilotBundle(
  join(base, "prepare-docker.mjs"),
  join(stage, "prepare-docker.mjs"),
);
await cp(
  join(base, "maintenance-worker.mjs"),
  join(stage, "maintenance-worker.mjs"),
);
await cp(
  join(base, "maintenance-protocol.mjs"),
  join(stage, "maintenance-protocol.mjs"),
);
await buildPilotBundle(
  join(base, "maintenance-operation.mjs"),
  join(stage, "maintenance-operation.mjs"),
);
await writeFile(
  join(stage, "installer.json"),
  JSON.stringify({ pilot: true, node: process.versions.node }),
);
const runtimeSmoke = spawnSync(
  join(stage, nodeName),
  [
    "--input-type=module",
    "-e",
    'const { loadPilotDockerRuntime } = await import("./docker-service.mjs"); await loadPilotDockerRuntime();',
  ],
  { cwd: stage, stdio: "inherit", timeout: 20_000, windowsHide: true },
);
if (runtimeSmoke.error || runtimeSmoke.status !== 0)
  throw (
    runtimeSmoke.error ?? new Error("Installed Kiri runtime could not load.")
  );
const cli = fileURLToPath(
  new URL("../../../node_modules/@tauri-apps/cli/tauri.js", import.meta.url),
);
const config = mac
  ? {
      bundle: {
        active: true,
        targets: ["app"],
        icon: ["icons/128x128@2x.png"],
        macOS: { minimumSystemVersion: "15.0", signingIdentity: "-" },
      },
    }
  : JSON.parse(await readFile(join(base, "tauri.installer.conf.json"), "utf8"));
config.bundle.resources = { [`${stage}/`]: "./" };
// Tauri checks frontendDist before Cargo runs build.rs to populate it.
await mkdir(join(base, "target", "setup-assets"), { recursive: true });
const configPath = join(base, "target", "installer-config.json");
await writeFile(configPath, JSON.stringify(config));
const result = spawnSync(
  process.execPath,
  [
    cli,
    "build",
    "--bundles",
    mac ? "app" : "nsis",
    "--config",
    configPath,
    "--",
    "--locked",
    "--offline",
  ],
  { cwd: base, stdio: "inherit" },
);
if (result.error || result.status !== 0)
  throw result.error ?? new Error("Pilot installer build failed.");

if (mac) {
  const bundled = spawnSync(
    "/bin/bash",
    [
      join(base, "bundle-kiri-macos.sh"),
      join(base, "target", "release", "bundle", "macos", "Persona.app"),
    ],
    { cwd: base, stdio: "inherit" },
  );
  if (bundled.error || bundled.status !== 0)
    throw bundled.error ?? new Error("Embedded Kiri bundling failed.");
  await rm(stage, { recursive: true, force: true });
} else {
  const executable = join(stage, "persona.exe");
  const appData = await mkdtemp(join(base, "target", "installer-smoke-data-"));
  await cp(join(base, "target", "release", "persona.exe"), executable);
  const env = Object.fromEntries(
    ["PATH", "SystemRoot", "WINDIR", "SystemDrive"]
      .filter((key) => process.env[key])
      .map((key) => [key, process.env[key]]),
  );
  env.LOCALAPPDATA = appData;
  const smoke = spawnSync(executable, ["--smoke-test"], {
    cwd: stage,
    env,
    stdio: "inherit",
    timeout: 120_000,
    windowsHide: true,
  });
  if (smoke.error || smoke.status !== 0)
    throw (
      smoke.error ??
      new Error(
        `Installed-resource smoke failed; retain evidence at ${appData}.`,
      )
    );
  await rm(executable, { force: true });
  await rm(appData, { recursive: true, force: true });
  await rm(stage, { recursive: true, force: true });
  console.log(
    "Installed-resource lifecycle smoke passed with isolated LocalAppData.",
  );
}
