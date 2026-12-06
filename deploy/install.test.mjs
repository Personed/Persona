import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
	existsSync,
	mkdirSync,
	mkdtempSync,
	readFileSync,
	rmSync,
	writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

function fixture(t) {
	const dir = mkdtempSync(join(tmpdir(), "persona-deploy-"));
	t.after(() => rmSync(dir, { recursive: true, force: true }));

	mkdirSync(join(dir, "deploy"));
	mkdirSync(join(dir, "bin"));
	const log = join(dir, "calls");
	const state = join(dir, "data/deploy-engines/persona-prod");
	const script = readFileSync(new URL("./install.sh", import.meta.url), "utf8")
		// Stub host sockets with files, so this never needs a daemon or privileges.
		.replaceAll("[ -S ", "[ -f ")
		.replaceAll("/run/kiri/docker.sock", join(dir, "kiri.sock"))
		.replaceAll("/var/run/docker.sock", join(dir, "docker.sock"))
		.replaceAll(
			"/usr/libexec/kiri/bin/docker",
			join(dir, "bin/bundled-compose"),
		);
	writeFileSync(join(dir, "deploy/install.sh"), script);
	writeFileSync(
		join(dir, "deploy/.env"),
		"COMPOSE_PROJECT_NAME='persona-prod'\n",
	);
	writeFileSync(
		join(dir, "compose-cli"),
		`
printf '%s %s\\n' "$engine" "$*" >>"$TEST_ROOT/calls"
case "$*" in
  'compose version') exit 0 ;;
  "compose --env-file deploy/.env -f deploy/compose.yaml config --no-env-resolution")
    if grep -Fx 'COMPOSE_PROJECT_NAME=persona-\${USER}' "$TEST_ROOT/deploy/.env" >/dev/null; then
      printf 'name: persona-%s\\n' "$USER"
    else
      printf 'name: persona-prod\\n'
    fi
    exit 0 ;;
  'info --format {{.OSType}}') printf 'linux\\n'; exit 0 ;;
  *' compose '*) exit 2 ;;
  'compose --project-name persona-'*' -f deploy/compose.yaml --env-file deploy/.env '*)
    case "$*" in
      *' up -d --wait --wait-timeout 120') exit "\${UP_STATUS:-0}" ;;
      *' cp app:/data/owner-code '*) exit 1 ;;
    esac
    exit 0 ;;
  *) exit 2 ;;
esac
`,
	);
	const shim = (name, body) =>
		writeFileSync(join(dir, "bin", name), `#!/bin/sh\n${body}\n`, {
			mode: 0o700,
		});
	shim("id", `printf '%s\\n' "\${TEST_UID:-0}"`);
	shim("sudo", 'USER=root TEST_SUDO=1 exec "$@"');
	shim("sleep", "exit 0");
	shim("curl", `exit "\${HTTP_STATUS:-0}"`);
	shim("systemctl", ': > "$TEST_ROOT/kiri.sock"');
	const docker = `
if [ "\${TEST_UID:-0}" != 0 ] && [ "\${TEST_SUDO:-0}" != 1 ]; then exit 1; fi
if [ "$1" = "--host" ]; then shift 2; fi
engine=docker; . "$TEST_ROOT/compose-cli"`;
	const kiri =
		'[ -f "$TEST_ROOT/kiri.sock" ] || exit 1; engine=kiri; . "$TEST_ROOT/compose-cli"';
	writeFileSync(
		join(dir, "deploy/install-kiri.sh"),
		`
printf 'install-kiri\\n' >>"$TEST_ROOT/calls"
printf '#!/bin/sh\\n%s\\n' '${docker}' >"$TEST_ROOT/bin/docker"
printf '#!/bin/sh\\n%s\\n' '${kiri}' >"$TEST_ROOT/bin/kiri"
chmod +x "$TEST_ROOT/bin/docker" "$TEST_ROOT/bin/kiri"
`,
	);
	// Avoid consulting any preinstalled container CLI in the test runner.
	for (const name of [
		"awk",
		"cat",
		"dirname",
		"env",
		"grep",
		"chmod",
		"mkdir",
		"mktemp",
		"mv",
		"rm",
		"sh",
	]) {
		const location = spawnSync("sh", ["-c", `command -v ${name}`], {
			encoding: "utf8",
		});
		assert.equal(location.status, 0, location.stderr);
		shim(name, `exec "${location.stdout.trim()}" "$@"`);
	}
	const run = (env = {}, args = []) =>
		spawnSync("sh", ["deploy/install.sh", ...args], {
			cwd: dir,
			encoding: "utf8",
			timeout: 10_000,
			env: { ...env, PATH: join(dir, "bin"), TEST_ROOT: dir },
		});
	const install = () => {
		shim("docker", docker);
		shim("kiri", kiri);
	};
	const installBundledCompose = () =>
		shim("bundled-compose", 'engine=bundled; . "$TEST_ROOT/compose-cli"');
	const dotenv = (contents) =>
		writeFileSync(join(dir, "deploy/.env"), contents);
	const interpolateUser = () =>
		dotenv("COMPOSE_PROJECT_NAME=persona-${USER}\n");
	return {
		dir,
		run,
		install,
		installBundledCompose,
		dotenv,
		interpolateUser,
		state,
		calls: () => readFileSync(log, "utf8"),
	};
}

test("first Kiri install resolves a dotenv project before starting the daemon", (t) => {
	const f = fixture(t);
	const result = f.run();
	assert.equal(result.status, 0, result.stderr);
	assert.match(
		f.calls(),
		/^install-kiri\ndocker compose version\ndocker compose --env-file deploy\/\.env .* config --no-env-resolution\nkiri info/m,
	);
	assert.equal(readFileSync(f.state, "utf8"), "kiri\n");
	assert.equal(existsSync(join(f.dir, "data/deploy-engines/deploy")), false);
});

test("an invalid engine exits before installing a Compose CLI", (t) => {
	const f = fixture(t);
	const result = f.run({ PERSONA_DEPLOY_ENGINE: "invalid" });
	assert.equal(result.status, 2, result.stderr);
	assert.match(result.stderr, /PERSONA_DEPLOY_ENGINE must be docker or kiri/);
	assert.equal(existsSync(join(f.dir, "calls")), false);
});

test("unexpected installer arguments return a usage error before any deployment work", (t) => {
	const f = fixture(t);
	const result = f.run({}, ["node", "unexpected"]);
	assert.equal(result.status, 2, result.stderr);
	assert.match(result.stderr, /usage: sh deploy\/install.sh/);
	assert.equal(existsSync(join(f.dir, "calls")), false);
});

test("explicit Docker deployment does not install Kiri when Compose is missing", (t) => {
	const f = fixture(t);
	const result = f.run({ PERSONA_DEPLOY_ENGINE: "docker" });
	assert.equal(result.status, 1, result.stderr);
	assert.match(result.stderr, /Docker Compose is required/);
	assert.equal(existsSync(join(f.dir, "calls")), false);
});

test("bundled Compose resolves dotenv before Docker deploys through sudo", (t) => {
	const f = fixture(t);
	f.install();
	f.installBundledCompose();
	f.interpolateUser();
	const result = f.run({
		PERSONA_DEPLOY_ENGINE: "docker",
		TEST_UID: "1000",
		USER: "prod",
	});
	assert.equal(result.status, 0, result.stderr);
	assert.match(
		f.calls(),
		/^bundled compose version\nbundled compose --env-file deploy\/\.env .*config --no-env-resolution\ndocker compose version\ndocker info/m,
	);
	assert.equal(readFileSync(f.state, "utf8"), "docker\n");
	assert.equal(
		existsSync(join(f.dir, "data/deploy-engines/persona-root")),
		false,
	);
});

test("Docker Compose through sudo accepts a literal project from dotenv", async (t) => {
	const env = { PERSONA_DEPLOY_ENGINE: "docker", TEST_UID: "1000" };
	for (const [name, dotenv] of [
		["plain", "COMPOSE_PROJECT_NAME=persona-prod # existing project\n"],
		["accented comment", "COMPOSE_PROJECT_NAME=persona-prod # implantação\n"],
		["exported", "export COMPOSE_PROJECT_NAME='persona-prod'\r\n"],
		["colon separator", 'COMPOSE_PROJECT_NAME: "persona-prod"\n'],
	]) {
		await t.test(name, (t) => {
			const f = fixture(t);
			f.install();
			f.dotenv(dotenv);
			const result = f.run(env);
			assert.equal(result.status, 0, result.stderr);
			assert.match(f.calls(), /docker compose --project-name persona-prod/);
			assert.doesNotMatch(f.calls(), /config --no-env-resolution/);
			assert.equal(readFileSync(f.state, "utf8"), "docker\n");
		});
	}
});

test("Docker Compose through sudo rejects ambiguous dotenv projects", async (t) => {
	const env = { PERSONA_DEPLOY_ENGINE: "docker", TEST_UID: "1000" };
	for (const [name, dotenv, overrides] of [
		[
			"duplicate assignments",
			"COMPOSE_PROJECT_NAME=persona-prod\nCOMPOSE_PROJECT_NAME=persona-other\n",
		],
		[
			"multiline value",
			"OTHER='first line\nCOMPOSE_PROJECT_NAME=persona-prod\nlast line'\n",
		],
		[
			"non-ASCII whitespace before a quoted value",
			"LABEL=\u00a0'first line\nCOMPOSE_PROJECT_NAME=persona-prod\nTAIL=last line'\n",
		],
		[
			"empty environment override",
			"COMPOSE_PROJECT_NAME=persona-prod\n",
			{ COMPOSE_PROJECT_NAME: "" },
		],
		[
			"tab before inline comment",
			"COMPOSE_PROJECT_NAME=persona-prod\t# note\n",
		],
	]) {
		await t.test(name, (t) => {
			const f = fixture(t);
			f.install();
			f.dotenv(dotenv);
			const result = f.run({ ...env, ...overrides });
			assert.equal(result.status, 1, result.stderr);
			assert.match(result.stderr, /Set COMPOSE_PROJECT_NAME/);
			assert.doesNotMatch(f.calls(), /config --no-env-resolution|\bbuild\b/);
			assert.equal(existsSync(f.state), false);
		});
	}
});

test("Docker Compose through sudo needs an explicit project when no unprivileged CLI can parse dotenv", (t) => {
	const f = fixture(t);
	f.install();
	f.interpolateUser();
	const env = {
		PERSONA_DEPLOY_ENGINE: "docker",
		TEST_UID: "1000",
		USER: "prod",
	};
	const result = f.run(env);
	assert.equal(result.status, 1, result.stderr);
	assert.match(result.stderr, /Set COMPOSE_PROJECT_NAME/);
	assert.doesNotMatch(f.calls(), /config --no-env-resolution|\bbuild\b/);
	assert.equal(
		existsSync(join(f.dir, "data/deploy-engines/persona-root")),
		false,
	);

	const explicit = f.run({ ...env, COMPOSE_PROJECT_NAME: "persona-prod" });
	assert.equal(explicit.status, 0, explicit.stderr);
	assert.match(f.calls(), /docker compose --project-name persona-prod/);
	assert.equal(readFileSync(f.state, "utf8"), "docker\n");
});

test("bundled Compose alone does not qualify Docker for deployment", (t) => {
	const f = fixture(t);
	f.installBundledCompose();
	const result = f.run({ PERSONA_DEPLOY_ENGINE: "docker" });
	assert.equal(result.status, 1, result.stderr);
	assert.match(result.stderr, /Docker Compose is required/);
	assert.equal(existsSync(f.state), false);
	assert.doesNotMatch(f.calls(), /install-kiri|\bbuild\b/);
});

test("a healthy Kiri stack stays selected if only the host HTTP check fails", (t) => {
	const f = fixture(t);
	f.install();
	assert.equal(f.run({ PERSONA_DEPLOY_ENGINE: "docker" }).status, 0);
	assert.equal(readFileSync(f.state, "utf8"), "docker\n");

	const unhealthy = f.run({ PERSONA_DEPLOY_ENGINE: "kiri", UP_STATUS: "17" });
	assert.equal(unhealthy.status, 17, unhealthy.stderr);
	assert.equal(readFileSync(f.state, "utf8"), "docker\n");

	const unreachable = f.run({
		PERSONA_DEPLOY_ENGINE: "kiri",
		HTTP_STATUS: "22",
	});
	assert.equal(unreachable.status, 1, unreachable.stderr);
	assert.match(unreachable.stderr, /did not respond on port 4310/);
	assert.equal(readFileSync(f.state, "utf8"), "kiri\n");

	const retry = f.run();
	assert.equal(retry.status, 0, retry.stderr);
	assert.equal(f.calls().match(/^docker info/gm)?.length, 1);
	assert.equal(f.calls().match(/^kiri info/gm)?.length, 3);
});
