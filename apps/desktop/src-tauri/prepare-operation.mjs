import { access, readFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { buildContextRoot, releaseEntry, runtimeDirectory } from "./layout.mjs";

export async function loadPreparationOperation({
  releaseFile = releaseEntry,
  contextRoot = buildContextRoot,
  execute,
} = {}) {
  const bundled = join(runtimeDirectory, "hosting-install.mjs");
  const source = join(runtimeDirectory, "packages/hosting/src/install.ts");
  let entry = source;
  try {
    await access(bundled);
    entry = bundled;
  } catch (error) {
    if (error.code !== "ENOENT") throw error;
  }
  const { prepareWorkImages } = await import(pathToFileURL(entry).href);
  let release;
  try {
    release = JSON.parse(await readFile(releaseFile, "utf8"));
    if (
      !release ||
      typeof release !== "object" ||
      typeof release.workImage !== "string" ||
      !release.workImage
    )
      throw new Error("invalid release");
  } catch {
    throw new Error("Não foi possível preparar as imagens Kiri.");
  }
  const normalized = { ...release };
  for (const key of ["workBuild", "proxyBuild", "serviceBuild"]) {
    const build = normalized[key];
    if (build && typeof build.context === "string")
      normalized[key] = {
        ...build,
        context: resolve(contextRoot, build.context),
      };
  }
  return {
    async run(signal, progress) {
      await prepareWorkImages(normalized, progress, signal, execute);
      return {
        image: normalized.workImage,
        ...(typeof normalized.proxyImage === "string"
          ? { proxyImage: normalized.proxyImage }
          : {}),
      };
    },
  };
}
