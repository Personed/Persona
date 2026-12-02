import { existsSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

export function ensureDockerPath() {
  if (process.platform !== "win32") return;
  const candidates = [
    process.env.LOCALAPPDATA
      ? join(
          process.env.LOCALAPPDATA,
          "Programs",
          "DockerDesktop",
          "resources",
          "bin",
        )
      : "",
    process.env.ProgramFiles
      ? join(process.env.ProgramFiles, "Docker", "Docker", "resources", "bin")
      : "",
    "C:\\Program Files\\Docker\\Docker\\resources\\bin",
  ].filter((dir): dir is string => Boolean(dir) && existsSync(dir));

  for (const dir of candidates) {
    const current = (process.env.PATH ?? "").split(";");
    if (!current.includes(dir)) {
      process.env.PATH = `${dir};${process.env.PATH ?? ""}`;
    }
  }
}

export function ensureKiriPath() {
  // The native Persona supervisor has already set a pinned embedded CLI
  // ahead of every other path. Never prefer a standalone installation.
  if (process.platform === "darwin" && process.env.PERSONA_EMBEDDED_KIRI)
    return;
  const candidates = [
    process.env.LOCALAPPDATA
      ? join(process.env.LOCALAPPDATA, "Kiri", "bin")
      : "",
    join(homedir(), ".kiri", "bin"),
  ].filter((dir): dir is string => Boolean(dir) && existsSync(dir));

  const separator = process.platform === "win32" ? ";" : ":";
  for (const dir of candidates) {
    const current = (process.env.PATH ?? "").split(separator);
    if (!current.includes(dir))
      process.env.PATH = `${dir}${separator}${process.env.PATH ?? ""}`;
  }
}
