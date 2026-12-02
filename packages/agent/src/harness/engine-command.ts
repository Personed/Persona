import type { EngineProcess, EngineProvider } from "./types.ts";

type ProviderCommand = Pick<EngineProvider, "id" | "command" | "package">;

export function managedEngineInstall(home: string, provider: ProviderCommand) {
  const version = provider.package.slice(provider.package.lastIndexOf("@") + 1);
  const prefix = `${home}/runtime/${provider.id}/${version}`;
  return { prefix, command: `${prefix}/node_modules/.bin/${provider.command}` };
}

export async function resolveDefaultEngineCommand(
  worker: Pick<EngineProcess, "ready" | "resolve">,
  provider: ProviderCommand,
): Promise<string | null> {
  if (!provider.command) return null;
  if (!worker.resolve) return provider.command;
  const external = await worker.resolve(provider.command);
  if (external || !provider.package) return external;
  const { home } = await worker.ready;
  return worker.resolve(managedEngineInstall(home, provider).command);
}
