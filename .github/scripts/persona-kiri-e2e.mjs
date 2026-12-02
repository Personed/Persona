import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdir, mkdtemp, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "@playwright/test";
import { LocalStack } from "../../packages/hosting/src/stack.ts";
import { releaseSchema } from "../../packages/hosting/src/install.ts";

const release = releaseSchema.parse(JSON.parse(await readFile("deploy/release.json", "utf8")));
for (const key of ["serviceBuild", "workBuild", "proxyBuild"])
  if (release[key]) release[key].context = resolve(release[key].context);
const evidence = resolve("test-results/persona-kiri-e2e");
await mkdir(evidence, { recursive: true });
const dir = await mkdtemp(join(tmpdir(), "persona-kiri-e2e-"));
const stack = new LocalStack(dir, release, undefined, undefined, "kiri");
const modelLabel = "Persona E2E";
const marker = "PERSONA_KIRI_E2E_REPLY";
let browser;
let context;
let container;

function execKiri(args, input) {
  return execFileSync("kiri", args, { input, encoding: "utf8", timeout: 30_000 });
}

try {
  const { origin } = await stack.start(({ phase }) => console.log(phase), AbortSignal.timeout(20 * 60_000));
  const { token } = await stack.pair();
  async function rpc(path, json) {
    const response = await fetch(`${origin}/rpc/${path}`, {
      method: "POST",
      headers: { "Content-Type": "application/json", Origin: origin, Cookie: `persona_session=${token}` },
      body: JSON.stringify({ json }),
      signal: AbortSignal.timeout(360_000),
    });
    const payload = await response.json();
    assert.equal(response.status, 200, `${path}: ${response.status} ${payload.json?.code ?? ""} ${payload.json?.message ?? ""}`);
    return payload.json;
  }
  const [bot] = await rpc("bots/list", {});
  assert.ok(bot?.id > 0);
  const binding = await rpc("computer/get", { botId: bot.id });
  const provisioned = await rpc("computer/prepare", {
    botId: bot.id, mode: "dedicated", revision: binding.revision, requestId: crypto.randomUUID(),
  });
  assert.equal(provisioned.computer.scope.kind, "dedicated");
  assert.equal(provisioned.computer.state, "running");
  assert.equal(provisioned.computer.authorized, true);
  container = `persona-${provisioned.computer.id}`;
  assert.equal(execKiri(["inspect", "--format", "{{.Config.Image}}", container]).trim(), release.workImage);

  // Synthetic API sits inside this one Kiri workspace. No external model key.
  execKiri(["exec", "-i", "--user", "1000:1000", container, "node", "--input-type=module"], `
    import { mkdir, writeFile } from "node:fs/promises";
    await mkdir("/home/persona/.pi/agent", { recursive: true });
    await writeFile("/home/persona/.pi/agent/models.json", JSON.stringify({
      providers: { "persona-e2e": { baseUrl: "http://127.0.0.1:31415/v1",
        api: "openai-completions", apiKey: "synthetic-test-key", models: [{ id: "fixture", name: "${modelLabel}" }] } }
    }));
    await writeFile("/home/persona/persona-e2e-endpoint.mjs", \`
      import { createServer } from "node:http";
      import { appendFile } from "node:fs/promises";
      const id = "chatcmpl-fixture";
      const separator = String.fromCharCode(10, 10);
      createServer(async (req, res) => {
        if (req.url === "/health") { res.end("ok"); return; }
        await appendFile("/home/persona/persona-e2e-http.log", "model request" + String.fromCharCode(10));
        if (req.url !== "/v1/chat/completions") { res.writeHead(404).end(); return; }
        for await (const _ of req) {}
        const common = { id, model: "fixture", created: 1, object: "chat.completion.chunk" };
        res.writeHead(200, { "Content-Type": "text/event-stream" });
        for (const choice of [
          { index: 0, delta: { role: "assistant", content: "${marker}" }, finish_reason: null },
          { index: 0, delta: {}, finish_reason: "stop" },
        ]) res.write("data: " + JSON.stringify({ ...common, choices: [choice] }) + separator);
        res.end("data: [DONE]" + separator);
      }).listen(31415, "127.0.0.1");
    \`);
  `);
  execKiri(["exec", "--user", "1000:1000", container, "node", "--check", "/home/persona/persona-e2e-endpoint.mjs"]);
  execKiri(["exec", "-d", "--user", "1000:1000", container, "node", "/home/persona/persona-e2e-endpoint.mjs"]);
  for (let i = 0; i < 20; i++) {
    try {
      execKiri(["exec", container, "curl", "--noproxy", "127.0.0.1", "-fsS", "http://127.0.0.1:31415/health"]);
      break;
    } catch (error) {
      if (i === 19) throw error;
      await delay(300);
    }
  }
  for (const provider of ["pi", "codex", "claude", "opencode"]) {
    const status = await rpc("engines/inspect", { botId: bot.id, config: { provider, model: null }, refresh: true });
    assert.equal(typeof status.ready, "boolean");
    assert.ok(Array.isArray(status.models));
    console.log("catalog endpoint:", provider, status.ready, status.models.length);
  }
  const installation = await rpc("engines/install", { botId: bot.id, config: { provider: "pi", model: null } });
  assert.ok(installation.connection.models.some((model) => model.id === "persona-e2e/fixture"));
  console.log("real Pi installed; synthetic model exposed");

  browser = await chromium.launch({ headless: true });
  context = await browser.newContext({ viewport: { width: 1366, height: 900 }, locale: "pt-BR", recordVideo: { dir: evidence } });
  await context.addCookies([{ name: "persona_session", value: token, url: origin, httpOnly: true, sameSite: "Strict" }]);
  const page = await context.newPage();
  const errors = [];
  page.on("response", (r) => { if (r.url().includes("/rpc/") && r.status() >= 500) errors.push(new URL(r.url()).pathname); });
  await page.goto(origin);
  await page.getByRole("combobox", { name: "Modelos", exact: true }).click({ timeout: 30_000 });
  await page.getByRole("option", { name: `Pi · ${modelLabel}` }).waitFor({ timeout: 45_000 });
  await page.screenshot({ path: join(evidence, "01-model-selector.png") });
  await page.getByRole("option", { name: `Pi · ${modelLabel}` }).click();
  await page.getByRole("button", { name: "Iniciar", exact: true }).click({ timeout: 60_000 });
  const input = page.getByPlaceholder(/Enviar mensagem para/);
  await input.fill("Teste sintético do Persona no Kiri.", { timeout: 30_000 });
  const sent = page.waitForResponse((r) => new URL(r.url()).pathname === "/rpc/send", { timeout: 25_000 });
  await page.getByRole("button", { name: "Enviar", exact: true }).click({ timeout: 20_000 });
  const admitted = await sent;
  console.log("task submission HTTP", admitted.status());
  assert.ok(admitted.ok(), "Persona did not accept the task");
  const reply = page.getByRole("article", { name: "Resposta de Persona" }).getByText(marker, { exact: true });
  const aborted = page.getByText("引擎连接未完成。请检查工作电脑。", { exact: true });
  await reply.or(aborted).first().waitFor({ timeout: 120_000 });
  assert.equal(await reply.isVisible(), true, "The Bot reported that its engine connection failed");
  await page.screenshot({ path: join(evidence, "02-task-response.png") });
  await page.reload();
  await reply.waitFor({ timeout: 45_000 });
  assert.match(execKiri(["exec", container, "cat", "/home/persona/persona-e2e-http.log"]), /^model request$/m);
  await page.screenshot({ path: join(evidence, "03-task-after-reload.png") });
  assert.deepEqual(errors, []);
  console.log("PERSONA_KIRI_BROWSER_TASK_E2E_OK");
} catch (error) {
  if (typeof error.cause?.stderr === "string") console.error(error.cause.stderr.slice(-1800));
  if (container) {
    try { console.log("Synthetic endpoint:", execKiri(["exec", container, "cat", "/home/persona/persona-e2e-http.log"]).trim()); }
    catch { console.log("Synthetic endpoint: no non-health request recorded"); }
  }
  if (context) {
    const page = context.pages()[0];
    if (page) {
      console.error("Browser status:", (await page.locator("body").innerText().catch(() => "")).slice(-1800));
      await page.screenshot({ path: join(evidence, "failure.png") }).catch(() => {});
    }
  }
  throw error;
} finally {
  await context?.close();
  await browser?.close();
  await stack.stop();
}
