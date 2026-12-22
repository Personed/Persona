import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdir, readFile, rename, writeFile } from "node:fs/promises";
import { Agent, request } from "node:http";
import { createServer } from "node:net";
import { join, resolve } from "node:path";
import {
  ensureDockerPath,
  ensureKiriPath,
} from "@persona/agent/computer/docker-path";
import { computerSchema } from "@persona/agent/config";
import { z } from "zod";

export { ensureDockerPath };

export type ContainerEngine = "kiri" | "docker";

function selectedEngine(engine?: ContainerEngine): ContainerEngine {
  return (
    engine ??
    (process.env.PERSONA_CONTAINER_ENGINE_CLIENT === "docker"
      ? "docker"
      : "kiri")
  );
}

ensureKiriPath();

export type InstallProgress = { phase: string; message: string };
export const releaseSchema = z
  .object({
    version: z.string(),
    serviceImage: z.string().min(1).optional(),
    serviceBuild: z
      .object({ context: z.string(), dockerfile: z.string() })
      .optional(),
    workImage: z.string().min(1),
    proxyImage: z.string().min(1).optional(),
    proxyBuild: z
      .object({ context: z.string(), dockerfile: z.string() })
      .optional(),
    controllerEntry: z.string(),
    serverEntry: z.string(),
    bridgeEntry: z.string(),
    workerEntry: z.string().optional(),
    staticDir: z.string(),
    workBuild: z
      .object({ context: z.string(), dockerfile: z.string() })
      .optional(),
  })
  .strict();
export type Release = z.infer<typeof releaseSchema>;

export function workComputer(release: Release) {
  const id = `team-${randomBytes(6).toString("hex")}`;
  return computerSchema.options[1].parse({
    kind: "docker",
    id,
    image: release.workImage,
    volume: `persona-${id}-work`,
    network: release.proxyImage ? "web" : "none",
    ...(release.proxyImage ? { proxyImage: release.proxyImage } : {}),
  });
}

export async function runCommand(
  command: string,
  args: string[],
  options: {
    signal?: AbortSignal;
    cwd?: string;
    timeout?: number;
  } = {},
) {
  if (command === "kiri") ensureKiriPath();
  else ensureDockerPath();
  return new Promise<string>((resolve, reject) => {
    const child = spawn(command, args, {
      ...options,
      windowsHide: true,
      stdio: ["ignore", "pipe", "pipe"],
    });
    const chunks: Buffer[] = [];
    let size = 0;
    child.stdout.on("data", (chunk: Buffer) => {
      size += chunk.length;
      if (size <= 1024 * 1024) chunks.push(chunk);
    });
    const diagnostics: Buffer[] = [];
    let diagnosticSize = 0;
    child.stderr.on("data", (chunk: Buffer) => {
      diagnosticSize += chunk.length;
      if (diagnosticSize <= 1024 * 1024) diagnostics.push(chunk);
    });
    child.once("error", () =>
      reject(
        new Error(
          "Não foi possível executar o comando de instalação. Verifique o ambiente e as permissões.",
        ),
      ),
    );
    child.once("close", (code) =>
      code === 0
        ? resolve(Buffer.concat(chunks).toString("utf8").trim())
        : reject(
            (() => {
              const stderr = Buffer.concat(diagnostics).toString("utf8").trim();
              const detail = stderr
                .split(/\r?\n/)
                .map((line) => line.trim())
                .filter(Boolean)
                .at(-1)
                ?.slice(0, 240);
              return new Error(
                `A etapa de instalação não foi concluída. Verifique a rede e o ambiente e tente novamente.${detail ? ` Detalhes: ${detail}` : ""}`,
                { cause: { command, exitCode: code, stderr } },
              );
            })(),
          ),
    );
  });
}

export async function allocatePort() {
  const server = createServer();
  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", resolve);
  });
  const address = server.address();
  if (!address || typeof address === "string")
    throw new Error("Porta indisponível.");
  await new Promise<void>((resolve) => server.close(() => resolve()));
  return address.port;
}

export async function prepareLocalInstallation(
  directory: string,
  release: Release,
) {
  await mkdir(directory, { recursive: true, mode: 0o700 });
  const configFile = join(directory, "persona.config.json");
  const controllerFile = join(directory, "controller.json");
  try {
    return {
      configFile,
      controllerFile,
      config: JSON.parse(await readFile(configFile, "utf8")),
    };
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
  }
  const config = {
    host: "127.0.0.1",
    port: await allocatePort(),
    dataDir: join(directory, "data"),
    staticDir: release.staticDir,
    computer: { kind: "process" },
    workComputer: workComputer(release),
  };
  await writeConfiguration(configFile, config);
  return { configFile, controllerFile, config };
}

export async function writeConfiguration(filename: string, value: unknown) {
  const temporary = `${filename}.pending`;
  await writeFile(temporary, JSON.stringify(value, null, 2), { mode: 0o600 });
  await rename(temporary, filename);
}

export async function prepareWorkImages(
  release: Release,
  progress: (value: InstallProgress) => void,
  signal?: AbortSignal,
  execute: typeof runCommand = runCommand,
  engine?: ContainerEngine,
) {
  const cli = selectedEngine(engine);
  if (cli === "kiri") ensureKiriPath();
  else ensureDockerPath();
  const stage = (phase: string, message: string) => {
    signal?.throwIfAborted();
    progress({ phase, message });
  };
  stage("checking", "Verificando o Kiri e as permissões…");
  const system = await execute(cli, ["info", "--format", "{{json .OSType}}"], {
    signal,
    timeout: 30_000,
  }).catch(() => {
    signal?.throwIfAborted();
    throw new Error(
      "Não foi possível conectar ao Kiri. Instale e inicie o Kiri e tente novamente.",
    );
  });
  if (JSON.parse(system) !== "linux")
    throw new Error("O Kiri precisa executar imagens Linux.");
  stage("image", "Preparando imagens Kiri para os ambientes de trabalho…");
  for (const { image, build } of [
    { image: release.workImage, build: release.workBuild },
    ...(release.proxyImage
      ? [{ image: release.proxyImage, build: release.proxyBuild }]
      : []),
  ]) {
    try {
      await execute(cli, ["image", "inspect", image], {
        signal,
        timeout: 30_000,
      });
    } catch {
      signal?.throwIfAborted();
      if (build)
        await execute(
          cli,
          [
            "build",
            "-f",
            resolve(build.context, build.dockerfile),
            "-t",
            image,
            build.context,
          ],
          { signal, timeout: 20 * 60_000 },
        );
      else
        await execute(cli, ["pull", image], {
          signal,
          timeout: 20 * 60_000,
        });
    }
  }
}

export async function prepareInstallation(
  directory: string,
  release: Release,
  progress: (value: InstallProgress) => void,
  signal?: AbortSignal,
  execute: typeof runCommand = runCommand,
) {
  const stage = (phase: string, message: string) => {
    signal?.throwIfAborted();
    progress({ phase, message });
  };
  await prepareWorkImages(release, progress, signal, execute);
  await mkdir(directory, { recursive: true, mode: 0o700 });
  const configFile = join(directory, "persona.config.json");
  const controllerFile = join(directory, "controller.json");
  stage("configuration", "正在准备配置…");
  let existing: unknown;
  try {
    existing = JSON.parse(await readFile(configFile, "utf8"));
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
  }
  if (existing) return { configFile, controllerFile, config: existing };
  const servicePort = await allocatePort();
  let controlPort = await allocatePort();
  while (controlPort === servicePort) controlPort = await allocatePort();
  const credentialFile = join(directory, "controller-token");
  try {
    await writeFile(credentialFile, randomBytes(32).toString("base64url"), {
      flag: "wx",
      mode: 0o600,
    });
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
  }
  const id = randomBytes(6).toString("hex");
  await writeConfiguration(controllerFile, {
    host: "127.0.0.1",
    port: controlPort,
    credentialFile,
    computer: {
      kind: "docker",
      id,
      image: release.workImage,
      ...(release.proxyImage ? { proxyImage: release.proxyImage } : {}),
      volume: `persona-${id}-work`,
      network: release.proxyImage ? "web" : "none",
    },
  });
  const config = {
    host: "127.0.0.1",
    port: servicePort,
    dataDir: join(directory, "data"),
    staticDir: release.staticDir,
    computer: {
      kind: "controller",
      id,
      endpoint: `http://127.0.0.1:${controlPort}`,
      credentialFile,
      network: release.proxyImage ? "web" : "none",
    },
  };
  await writeConfiguration(configFile, config);
  return { configFile, controllerFile, config };
}

export async function requestLocalJson(
  origin: string,
  path: string,
  {
    method = "GET",
    token,
    signal = AbortSignal.timeout(10_000),
  }: {
    method?: string;
    token?: string;
    signal?: AbortSignal;
  } = {},
) {
  const url = new URL(origin);
  if (
    url.protocol !== "http:" ||
    url.hostname !== "127.0.0.1" ||
    !url.port ||
    url.pathname !== "/" ||
    url.search ||
    url.hash ||
    url.username ||
    url.password ||
    !path.startsWith("/") ||
    path.startsWith("//") ||
    path.includes("?") ||
    path.includes("#")
  )
    throw new Error("Invalid loopback request");
  const agent = new Agent({ proxyEnv: {} });
  try {
    return await new Promise<{ status: number; body: unknown }>(
      (resolve, reject) => {
        const req = request(
          new URL(path, url),
          {
            agent,
            method,
            signal,
            headers: token ? { authorization: `Bearer ${token}` } : undefined,
          },
          (response) => {
            let size = 0;
            const chunks: Buffer[] = [];
            response.on("error", reject);
            response.on("data", (chunk: Buffer) => {
              size += chunk.length;
              if (size > 64 * 1024) {
                response.destroy();
                reject(new Error("Invalid loopback response"));
              } else chunks.push(chunk);
            });
            response.on("end", () => {
              try {
                resolve({
                  status: response.statusCode ?? 0,
                  body: JSON.parse(Buffer.concat(chunks).toString("utf8")),
                });
              } catch {
                reject(new Error("Invalid loopback response"));
              }
            });
          },
        );
        req.on("error", reject);
        req.end();
      },
    );
  } finally {
    agent.destroy();
  }
}

export async function waitForService(origin: string, signal: AbortSignal) {
  while (!signal.aborted) {
    try {
      const response = await requestLocalJson(origin, "/hosting/info", {
        signal: AbortSignal.any([signal, AbortSignal.timeout(1500)]),
      });
      if (
        response.status >= 200 &&
        response.status < 300 &&
        typeof response.body === "object" &&
        response.body !== null &&
        "product" in response.body &&
        response.body.product === "persona"
      )
        return;
    } catch {
      signal.throwIfAborted();
    }
    await new Promise<void>((resolve) => {
      const abort = () => {
        clearTimeout(timer);
        resolve();
      };
      const timer = setTimeout(() => {
        signal.removeEventListener("abort", abort);
        resolve();
      }, 500);
      signal.addEventListener("abort", abort, { once: true });
    });
  }
  signal.throwIfAborted();
}
