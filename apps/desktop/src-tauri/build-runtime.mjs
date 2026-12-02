import { spawnSync } from "node:child_process";
import { access, cp, mkdir, readFile, writeFile } from "node:fs/promises";
import { createRequire, stripTypeScriptTypes } from "node:module";
import { homedir } from "node:os";
import { dirname, join, relative, sep } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { desktopBinary } from "../../../packages/agent/src/harness/desktop-driver.mjs";

const root = fileURLToPath(new URL("../../../", import.meta.url));
const require = createRequire(join(root, "apps/desktop/package.json"));
const { build } = require("esbuild");
const { build: buildWeb } = await import(
  pathToFileURL(
    createRequire(join(root, "apps/web/package.json")).resolve("vite"),
  ).href
);

export async function buildRuntime(runtime) {
  const pnpm = process.env.npm_execpath;
  if (!pnpm) throw new Error("Run this build through pnpm.");
  await access(pnpm);
  const javascript = /\.(c|m)?js$/i.test(pnpm);
  const deployed = spawnSync(
    javascript ? process.execPath : pnpm,
    [
      ...(javascript ? [pnpm] : []),
      "--config.node-linker=hoisted",
      "--filter",
      "@persona/api",
      "deploy",
      // Legacy deploy re-resolves direct dependencies; frozen CI installs have no metadata cache.
      "--prefer-offline",
      "--legacy",
      "--prod",
      runtime,
    ],
    {
      cwd: root,
      stdio: "inherit",
      windowsHide: true,
    },
  );
  if (deployed.error || deployed.status !== 0)
    throw new Error("Offline pilot dependency deployment failed");
  await buildWeb({
    root: join(root, "apps/web"),
    configFile: join(root, "apps/web/vite.config.ts"),
    cacheDir: join(runtime, "vite-cache"),
    build: { outDir: join(runtime, "web"), emptyOutDir: false },
  });
  for (const [entry, output] of [
    ["apps/api/src/main.ts", "server.mjs"],
    ["apps/controller/src/main.ts", "controller.mjs"],
    ["packages/agent/src/computer/bridge.ts", "bridge.mjs"],
  ])
    await build({
      entryPoints: [join(root, entry)],
      outfile: join(runtime, output),
      bundle: true,
      platform: "node",
      format: "esm",
      target: "node24",
      external: [
        "@earendil-works/*",
        "@hono/*",
        "@orpc/*",
        "hono",
        "hono/*",
        "undici",
        "zod",
      ],
      banner: {
        js: 'import { createRequire as createDesktopRequire } from "node:module"; const require = createDesktopRequire(import.meta.url);',
      },
    });
  const externalDependencies = {
    name: "persona-external-dependencies",
    setup(build) {
      build.onResolve({ filter: /^[^./]/ }, (args) =>
        args.path.startsWith("@persona/") || /^[a-zA-Z]:[\\/]/.test(args.path)
          ? undefined
          : { path: args.path, external: true },
      );
    },
  };
  for (const name of ["stack", "install"])
    await build({
      entryPoints: [join(root, `packages/hosting/src/${name}.ts`)],
      outfile: join(runtime, `hosting-${name}.mjs`),
      bundle: true,
      platform: "node",
      format: "esm",
      target: "node24",
      plugins: [externalDependencies],
    });
  await writeFile(
    join(runtime, "hosting-instance.mjs"),
    stripTypeScriptTypes(
      await readFile(join(root, "packages/hosting/src/instance.ts"), "utf8"),
    ),
    { flag: "wx" },
  );
  for (const name of ["NOTICE", "licenses"])
    await cp(join(root, "deploy", name), join(runtime, name), {
      recursive: true,
    });
  const release = JSON.parse(
    await readFile(join(root, "deploy/release.json"), "utf8"),
  );
  await mkdir(join(runtime, "work/deploy"), { recursive: true });
  await mkdir(join(runtime, "work/packages/agent/src/harness"), {
    recursive: true,
  });
  for (const name of [
    "worker.mjs",
    "account-environment.mjs",
    "pi-auth.mjs",
    "pi-tools.mjs",
    "http-service.mjs",
    "native-history.mjs",
    "native-mcp.mjs",
    "mcp-client.mjs",
    "gateway.mjs",
    "tool-results.mjs",
    "browser-service.mjs",
    "browser-tools.mjs",
    "browser-command.mjs",
    "browser-view.mjs",
    "desktop-view.mjs",
    "computer-service.mjs",
    "desktop-tools.mjs",
    "desktop-driver.mjs",
    "cursor-theme.mjs",
    "cursor.lottie",
  ])
    await cp(
      join(root, "packages/agent/src/harness", name),
      join(runtime, "work/packages/agent/src/harness", name),
    );
  for (const name of [
    "workspace.Dockerfile",
    "workspace.mjs",
    "proxy.Dockerfile",
    "squid.conf",
  ])
    await cp(join(root, "deploy", name), join(runtime, "work/deploy", name));
  for (const name of [
    "go.mod",
    "go.sum",
    "cmd",
    "internal",
    "crates/persona-evidence",
  ]) {
    const destination = join(runtime, "work", name);
    await mkdir(dirname(destination), { recursive: true });
    const sourceRoot = join(root, name);
    await cp(sourceRoot, destination, {
      recursive: true,
      filter: (source) =>
        relative(sourceRoot, source).split(sep)[0] !== "target",
    });
  }
  await cp(
    join(root, "deploy/licenses"),
    join(runtime, "work/deploy/licenses"),
    {
      recursive: true,
    },
  );
  // Stage only tracked build inputs; the Windows runtime contains native
  // dependencies and cannot be copied into a Linux service image.
  const serviceContext = join(runtime, "service-image");
  for (const name of [
    "package.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "persona.config.json",
    "patches",
    "deploy/Dockerfile",
    "deploy/release.json",
    "deploy/NOTICE",
    "deploy/licenses",
    ...["api", "cli", "controller", "desktop", "web"].map(
      (app) => `apps/${app}/package.json`,
    ),
    ...["api", "cli", "controller", "web"].map((app) => `apps/${app}/src`),
    "apps/web/index.html",
    "apps/web/vite.config.ts",
    "packages/ui/assets",
    ...["agent", "hosting", "ui"].flatMap((pkg) => [
      `packages/${pkg}/package.json`,
      `packages/${pkg}/src`,
    ]),
  ]) {
    const destination = join(serviceContext, name);
    await mkdir(dirname(destination), { recursive: true });
    await cp(join(root, name), destination, { recursive: true });
  }
  await writeFile(
    join(runtime, "release.json"),
    JSON.stringify({
      version: release.version,
      serviceImage: release.serviceImage,
      serviceBuild: {
        context: "service-image",
        dockerfile: "deploy/Dockerfile",
      },
      workImage: release.workImage,
      proxyImage: release.proxyImage,
      proxyBuild: {
        context: "work",
        dockerfile: "deploy/proxy.Dockerfile",
      },
      controllerEntry: "controller.mjs",
      serverEntry: "server.mjs",
      bridgeEntry: "bridge.mjs",
      workerEntry: "node_modules/@persona/agent/src/harness/worker.mjs",
      staticDir: "web",
      workBuild: {
        context: "work",
        dockerfile: "deploy/workspace.Dockerfile",
      },
    }),
  );
  const driver = join(
    runtime,
    "node_modules/@persona/agent/src/harness/cua-driver",
  );
  await mkdir(driver, { recursive: true });
  const binary = await desktopBinary(homedir());
  for (const name of ["cua-driver.exe", "cua-cursor-theme.exe"]) {
    const source = join(dirname(binary), name);
    await access(source);
    await cp(source, join(driver, name));
  }
}
