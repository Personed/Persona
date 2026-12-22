import { spawn } from "node:child_process";
import { access, mkdir } from "node:fs/promises";
import { setTimeout as delay } from "node:timers/promises";

await mkdir(process.env.XDG_RUNTIME_DIR, { recursive: true, mode: 0o700 });
const children = new Set();
let closing = false;
function close(code) {
  if (closing) return;
  closing = true;
  for (const child of children) child.kill("SIGTERM");
  const timer = setTimeout(() => process.exit(code), 3000);
  timer.unref();
  Promise.all(
    [...children].map(
      (child) =>
        new Promise((resolve) => {
          if (child.exitCode !== null || child.signalCode !== null) resolve();
          else child.once("close", resolve);
        }),
    ),
  ).then(() => process.exit(code));
}
function start(program, args) {
  const child = spawn(program, args, { stdio: "ignore" });
  children.add(child);
  child.once("error", () => close(1));
  child.once("exit", () => close(1));
  return child;
}
process.once("SIGTERM", () => close(0));
process.once("SIGINT", () => close(0));
start("dbus-daemon", [
  "--session",
  "--nofork",
  `--address=${process.env.DBUS_SESSION_BUS_ADDRESS}`,
]);
start("Xvfb", [
  process.env.DISPLAY,
  "-screen",
  "0",
  "1440x900x24",
  "-nolisten",
  "tcp",
  "-noreset",
  "-ac",
]);
const deadline = performance.now() + 10_000;
while (!closing) {
  const remaining = Math.ceil(deadline - performance.now());
  if (remaining <= 0) {
    close(1);
    break;
  }
  const ready = await new Promise((resolve) => {
    const check = spawn("xdpyinfo", [], {
      stdio: "ignore",
      timeout: remaining,
      killSignal: "SIGKILL",
    });
    children.add(check);
    check.once("error", () => resolve(false));
    check.once("close", (code) => {
      children.delete(check);
      resolve(code === 0);
    });
  });
  if (ready && performance.now() < deadline) break;
  await delay(100);
}
const atSpiBus = process.env.AT_SPI_BUS;
if (!closing && atSpiBus) {
  start("/usr/libexec/at-spi-bus-launcher", ["--launch-immediately"]);
  const busPath = atSpiBus.replace(/^unix:path=/, "").replace(/,.*/, "");
  for (let waited = 0; !closing && waited < 5000; waited += 100) {
    try {
      await access(busPath);
      break;
    } catch {
      await delay(100);
    }
  }
  if (!closing) start("/usr/libexec/at-spi2-registryd", []);
}
if (!closing) {
  start("openbox", []);
  start("xcompmgr", ["-c", "-C"]);
  start("pcmanfm", ["--desktop"]);
}
