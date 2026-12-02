import { randomBytes } from "node:crypto";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { z } from "zod";
import {
  allocatePort,
  type ContainerEngine,
  type InstallProgress,
  prepareWorkImages,
  type Release,
  requestLocalJson,
  runCommand,
  waitForService,
  workComputer,
  writeConfiguration,
} from "./install.ts";

const stackSchema = z.object({
  id: z.string().regex(/^persona-[a-f0-9]{12}$/),
  port: z.number().int().min(1).max(65535),
  directory: z.string(),
});
const sessionSchema = z.object({
  token: z.string().min(32),
  expires: z.number(),
});
const operationTimeout = 20 * 60_000;

function composeContainers(
  output: string,
): { Service?: string; State?: string }[] {
  const text = output.trim();
  if (!text) return [];
  if (text.startsWith("["))
    return z
      .array(
        z.object({
          Service: z.string(),
          State: z.string(),
        }),
      )
      .parse(JSON.parse(text));
  return text.split(/\r?\n/).map((line) => JSON.parse(line));
}

export class LocalStack {
  readonly directory: string;
  readonly release: Release;
  private readonly execute: typeof runCommand;
  private readonly ready: typeof waitForService;
  private readonly engine: ContainerEngine;
  private starting?: Promise<{ origin: string; url: string }>;
  private pending: Promise<unknown> = Promise.resolve();
  private active = false;
  private uncertain = false;
  private origin?: string;

  constructor(
    directory: string,
    release: Release,
    execute = runCommand,
    ready = waitForService,
    engine: ContainerEngine = "kiri",
  ) {
    this.directory = directory;
    this.release = release;
    this.execute = execute;
    this.ready = ready;
    this.engine = engine;
  }

  get running() {
    return this.active || this.uncertain;
  }

  get stateUncertain() {
    return this.uncertain;
  }

  start(progress: (value: InstallProgress) => void, signal: AbortSignal) {
    this.starting ??= this.startNow(progress, signal).finally(() => {
      this.starting = undefined;
    });
    return this.starting;
  }

  private async startNow(
    progress: (value: InstallProgress) => void,
    signal: AbortSignal,
  ) {
    await this.pending.catch(() => {});
    if (this.uncertain)
      throw new Error(
        "O estado do ambiente Kiri é incerto. Confirme o encerramento antes de tentar novamente.",
      );
    const image = this.release.serviceImage;
    if (!image)
      throw new Error(
        "Arquivos de instalação não contêm a imagem do serviço. Reinstale o Persona.",
      );
    await prepareWorkImages(
      this.release,
      progress,
      signal,
      this.execute,
      this.engine,
    );
    await this.execute(this.engine, ["compose", "version"], {
      signal,
      timeout: 30_000,
    });
    const stack = await this.prepare(signal);
    signal.throwIfAborted();
    progress({
      phase: "image",
      message: "A preparação inicial pode levar alguns minutos…",
    });
    const build = this.release.serviceBuild;
    try {
      await this.execute(this.engine, ["image", "inspect", image], {
        signal,
        timeout: 30_000,
      });
    } catch {
      signal.throwIfAborted();
      await this.execute(
        this.engine,
        build
          ? [
              "build",
              "--file",
              resolve(build.context, build.dockerfile),
              "--tag",
              image,
              build.context,
            ]
          : ["pull", image],
        { signal, timeout: operationTimeout },
      );
    }
    progress({ phase: "starting", message: "Iniciando Persona…" });
    try {
      this.active = true;
      await this.compose(
        ["up", "--detach", "--wait", "--wait-timeout", "120"],
        signal,
      );
      const origin = `http://127.0.0.1:${stack.port}`;
      await this.ready(
        origin,
        AbortSignal.any([signal, AbortSignal.timeout(120_000)]),
      );
      this.origin = origin;
      progress({ phase: "ready", message: "Persona iniciado." });
      return { origin, url: origin };
    } catch (error) {
      try {
        await this.stopOwnedStack();
      } catch (cleanupError) {
        throw new AggregateError(
          [error, cleanupError],
          "A inicialização falhou e não foi possível confirmar o encerramento do ambiente Kiri.",
        );
      }
      throw error;
    }
  }

  private async stopOwnedStack() {
    try {
      await this.compose(["stop", "--timeout", "30"], undefined, 40_000);
      const remaining = await this.compose(
        ["ps", "--format", "json"],
        undefined,
        10_000,
      );
      if (composeContainers(remaining).length)
        throw new Error("O Compose ainda informa contêineres em execução.");
      this.active = false;
      this.uncertain = false;
      this.origin = undefined;
    } catch (error) {
      this.uncertain = true;
      throw new Error(
        "Não foi possível confirmar que os contêineres do Persona foram encerrados; o perfil deve permanecer bloqueado.",
        { cause: error },
      );
    }
  }

  private async secret(name: string) {
    const filename = join(this.directory, name);
    try {
      const value = (await readFile(filename, "utf8")).trim();
      if (!/^[a-f0-9]{64}$/.test(value))
        throw new Error("Credencial local inválida.");
      return value;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
      const value = randomBytes(32).toString("hex");
      await writeFile(filename, value, { mode: 0o600, flag: "wx" });
      return value;
    }
  }

  private async prepare(signal: AbortSignal) {
    await mkdir(join(this.directory, "data"), { recursive: true, mode: 0o700 });
    const filename = join(this.directory, "stack.json");
    let stack: z.infer<typeof stackSchema>;
    let relocated = false;
    try {
      stack = stackSchema.parse(JSON.parse(await readFile(filename, "utf8")));
      if (stack.directory !== this.directory) {
        relocated = true;
        stack = {
          id: `persona-${randomBytes(6).toString("hex")}`,
          port: await allocatePort(),
          directory: this.directory,
        };
        await writeConfiguration(filename, stack);
      }
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
      stack = {
        id: `persona-${randomBytes(6).toString("hex")}`,
        port: await allocatePort(),
        directory: this.directory,
      };
      await writeConfiguration(filename, stack);
    }
    await this.secret("desktop-token");
    await this.secret("controller-token");
    const configFile = join(this.directory, "persona.config.json");
    let config: Record<string, unknown>;
    try {
      config = JSON.parse(await readFile(configFile, "utf8"));
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
      const template = workComputer(this.release);
      const work = {
        kind: "controller",
        id: template.id,
        endpoint: "http://controller:4311",
        credentialFile: "/control/controller-token",
        network: template.network,
        timeoutSeconds: template.timeoutSeconds,
      };
      config = {
        host: "127.0.0.1",
        port: stack.port,
        dataDir: join(this.directory, "data"),
        deployment: "container",
        computer: { kind: "process" },
        workComputer: work,
      };
      await writeConfiguration(join(this.directory, "controller.json"), {
        host: "0.0.0.0",
        port: 4311,
        credentialFile: "controller-token",
        computer: template,
      });
      await writeConfiguration(configFile, config);
    }
    if (
      this.engine === "kiri" &&
      this.release.workImage === "persona-workspace:4"
    ) {
      const path = join(this.directory, "controller.json");
      const controller: unknown = JSON.parse(await readFile(path, "utf8"));
      const template = z
        .object({
          computer: z
            .object({
              kind: z.literal("docker"),
              id: z.string().regex(/^team-[a-f0-9]{12}$/),
              image: z.literal("persona-workspace:3"),
              volume: z.string(),
            })
            .passthrough(),
        })
        .passthrough()
        .safeParse(controller);
      if (template.success) {
        const computer = template.data.computer;
        const work = config.workComputer as
          | { kind?: unknown; id?: unknown; endpoint?: unknown }
          | undefined;
        if (
          work?.kind !== "controller" ||
          work.id !== computer.id ||
          work.endpoint !== "http://controller:4311" ||
          computer.volume !== `persona-${computer.id}-work`
        ) {
          throw new Error(
            "A atualização do computador isolado não reconheceu o perfil anterior.",
          );
        }
        const previous = await this.execute(
          this.engine,
          [
            "ps",
            "--all",
            "--filter",
            "ancestor=persona-workspace:3",
            "--quiet",
          ],
          { signal, timeout: 30_000 },
        );
        if (previous.trim()) {
          throw new Error(
            "O Kiri ainda tem contêineres da versão anterior. Nenhum dado foi alterado.",
          );
        }
        signal.throwIfAborted();
        await writeConfiguration(path, {
          ...template.data,
          computer: { ...computer, image: this.release.workImage },
        });
      }
    }
    if (relocated) {
      config.port = stack.port;
      await writeConfiguration(configFile, config);
    }
    await writeConfiguration(join(this.directory, "service.json"), {
      ...config,
      host: "0.0.0.0",
      port: 4310,
      publicUrl: `http://127.0.0.1:${stack.port}`,
      dataDir: "/data",
      staticDir: "/app/apps/web/dist",
      desktopCredentialFile: "/control/desktop-token",
    });
    await writeConfiguration(
      join(this.directory, "compose.json"),
      this.specification(stack),
    );
    return stack;
  }

  private specification(stack: z.infer<typeof stackSchema>) {
    const control = {
      type: "bind",
      source: this.directory,
      target: "/control",
      read_only: true,
    };
    const common = {
      image: this.release.serviceImage,
      init: true,
      read_only: true,
      cap_drop: ["ALL"],
      security_opt: ["no-new-privileges:true"],
      tmpfs: ["/tmp"],
      stop_grace_period: "30s",
    };
    return {
      name: stack.id,
      services: {
        app: {
          ...common,
          user: `${process.getuid?.() ?? 1000}:${process.getgid?.() ?? 1000}`,
          ports: [`127.0.0.1:${stack.port}:4310`],
          environment: {
            PERSONA_CONFIG: "/control/service.json",
            PERSONA_PUBLIC_URL: `http://127.0.0.1:${stack.port}`,
          },
          volumes: [
            control,
            {
              type: "bind",
              source: join(this.directory, "data"),
              target: "/data",
            },
          ],
          networks: ["default", "control"],
          depends_on: { controller: { condition: "service_healthy" } },
        },
        controller: {
          ...common,
          user: "0:0",
          cap_add: ["DAC_READ_SEARCH"],
          command: [
            "node",
            "apps/controller/src/main.ts",
            "/control/controller.json",
          ],
          volumes: [
            control,
            {
              type: "bind",
              source:
                this.engine === "kiri" && process.platform !== "win32"
                  ? "/run/kiri/docker.sock"
                  : "/var/run/docker.sock",
              target: "/var/run/docker.sock",
            },
          ],
          environment: {
            PERSONA_CONTAINER_ENGINE_CLIENT: "docker",
            PERSONA_CONTAINER_ENGINE: this.engine,
            DOCKER_HOST: "unix:///var/run/docker.sock",
          },
          networks: ["control"],
          healthcheck: {
            test: [
              "CMD",
              "node",
              "apps/controller/src/health.ts",
              "/control/controller.json",
            ],
            interval: "2s",
            timeout: "5s",
            retries: 30,
          },
        },
      },
      networks: { control: { internal: true } },
    };
  }

  private compose(
    args: string[],
    signal?: AbortSignal,
    timeout = operationTimeout,
  ) {
    return this.execute(
      this.engine,
      ["compose", "--file", join(this.directory, "compose.json"), ...args],
      { signal, timeout },
    );
  }

  async containersRunning() {
    const output = await this.compose(
      ["ps", "--all", "--format", "json"],
      undefined,
      10_000,
    );
    const containers = composeContainers(output);
    return (
      containers.length === 2 &&
      ["app", "controller"].every((service) =>
        containers.some(
          (container) =>
            container.Service === service && container.State === "running",
        ),
      )
    );
  }

  async pair() {
    if (!this.origin || !this.active)
      throw new Error("Inicie o Persona primeiro.");
    const token = await this.secret("desktop-token");
    const response = await requestLocalJson(this.origin, "/hosting/desktop", {
      method: "POST",
      token,
      signal: AbortSignal.timeout(10_000),
    });
    if (response.status < 200 || response.status >= 300)
      throw new Error(
        "Conexão com a área de trabalho não concluída. Tente novamente.",
      );
    return sessionSchema.parse(response.body);
  }

  stop() {
    const starting = this.starting;
    this.pending = this.pending
      .catch(() => {})
      .then(async () => {
        await starting?.catch(() => {});
        if (this.active || this.uncertain) await this.stopOwnedStack();
      });
    return this.pending;
  }
}
