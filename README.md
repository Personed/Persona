# Persona

**Self-hosted AI teammates with their own memory, skills, and work computers.** Keep conversations going across desktop and browser, choose the engine for each Bot, and decide where it works.

[Quick start](#quick-start) · [Engines](#choose-an-engine) · [Self-hosting](#self-hosting-and-other-devices) · [Development](#development) · [简体中文](README.zh-CN.md)

![Persona desktop chat and Bot settings](docs/assets/persona-hero.jpg)

| Setup | Start here |
| --- | --- |
| Local desktop | [Run the Tauri desktop app](#desktop-app) and create a Bot with a Kiri work container. |
| Local browser | [Start the Node service](#browser) and connect at `127.0.0.1:4310`. |
| Server or another device | [Deploy the service and pair a client](#self-hosting-and-other-devices). |

## Quick Start

### Desktop app

To run from source, install **Git**, **Node.js 24+**, **pnpm 10.20.0**, and a **Rust toolchain** for Tauri. Then run:

```sh
git clone https://github.com/Personed/Persona.git
cd Persona
pnpm install --frozen-lockfile
pnpm desktop
```

The app guides you through setup:

1. **Choose where Persona runs.** Use this computer or connect to an existing service.
2. **Create a Bot.** Persona prepares a dedicated Kiri container with a lightweight desktop and Chromium browser.
3. **Connect an engine.** Choose Pi, Codex, Claude Code, or OpenCode. Connect an account, check the connection, and start chatting.

Persona prepares your first Bot. Later, you can create more Bots with their own names, avatars, instructions, and work computers. Existing setups open directly in chat.

Persona installs Kiri automatically when it prepares the first local work container, verifies the official installer with a pinned SHA-256 digest, and downloads or builds the desktop and browser image. On Windows, finish Kiri’s first-run setup and choose the included Kiri Linux distribution. Windows may ask for approval to enable WSL2 and require a restart; reopen Persona afterward and it will continue. Kiri’s current beta installer is unsigned, so Windows may also ask you to approve it. Each new Bot receives its own persistent container and work volume.

The packaged desktop installer currently targets Windows. macOS and Linux have build configurations but still need platform validation. To build an installer, see [Development](#development).

### Browser

From the cloned repository, install Node.js 24+ and pnpm 10.20.0, then run:

```sh
pnpm install --frozen-lockfile
pnpm build
pnpm start
```

Open **http://127.0.0.1:4310**. Enter the first administrator code from `data/owner-code`, then choose a work computer and connect an engine.

The default address works only on this computer. See [Self-Hosting and Other Devices](#self-hosting-and-other-devices) for remote access.

## Features

- **Your choice of engine.** Use Pi, Codex, Claude Code, OpenCode, or a configured ACP engine. Keep their native tools and sessions. Choose from the models and thinking options each engine provides.
- **Memory and skills.** Give each Bot its own memories and skills. View native skills with their source and read-only status when the engine reports them. Import and export ZIP skill packages with `SKILL.md`, references, scripts, and assets. Preview changes and restore saved versions.
- **Computer and browser tools.** Let your Bot use apps, browse pages, run commands, and work with files on its assigned computer. Set permissions, approve operations, or take control when needed.
- **Chat and Work.** Answer questions, approve requests, and open takeover cards in chat. Preview images and download files. Work shows each run's current activity and elapsed time. Open its full record or stop the run.
- **Scheduled tasks.** Create, change, pause, resume, run, or delete schedules from chat after confirmation. Review run states and open their Work records. Execution time and time waiting for your input are tracked separately. You can set an execution limit.

Questions, answers, and request states stay in chat history. Each Bot keeps its own identity and conversation. Reopen a chat to continue your work.

## Choose an Engine

An engine runs your Bot's tasks. Persona adds memories, skills, schedules, chat, and computer access.

| Engine | How to connect |
| :--- | :--- |
| **Pi** | Bundled with Persona. Connect a model provider and choose a model. |
| **Codex** | Use its native sign-in or supported API key setup. |
| **Claude Code** | Use its native sign-in or supported API key setup. |
| **OpenCode** | Connect a provider through its native account and model settings. |
| **Custom ACP** | Configure the program and arguments. Available features depend on that program. |

**Engines run on the Bot's work computer.** Connection checks, sign-in, and tasks use the same program and OS user. A login on your client device does not sign in a remote work computer.

Pi comes with Persona. For other engines, check the connection first. Persona uses an installed program when available. If it is missing, choose **Install on work computer**. Direct installations need Node.js 24+ and npm on that computer. The supplied work image includes them.

Switch engines while the Bot is idle. Chats stay in Persona. Each engine keeps its own native session. Model access, thinking options, and account charges depend on the selected engine and provider.

## Self-Hosting and Other Devices

**Where Persona runs and where your Bot works are separate choices.** Your desktop app or browser connects to the service. Each Bot uses its assigned work computer.

| Work environment | Where the Bot works |
| :--- | :--- |
| **Service environment** | On the computer or in the container that runs Persona, with the service account's access. |
| **Shared isolated computer** | In a Kiri work container shared with other Bots. They share its files and system access. |
| **Separate isolated computer** | In a Kiri work container reserved for that Bot, with its own persistent volume. |

On a remote service, these choices refer to the service's computer. Separate folders do not isolate Bots. Changing work environments does not copy files.

### Run on a server

Use the [browser setup](#browser) for native hosting. For Kiri hosting, install and start Kiri on a Linux server. From the project folder, run:

```sh
sh deploy/install.sh
```

The script builds images, prepares configuration, and starts the service at `127.0.0.1:4310`. It prints the command to read the first administrator code.

### Connect another device

1. Configure an **HTTPS address** that the device can reach.
2. Open **Settings → General → Use on other devices** as an administrator. Create a one-time pairing code.
3. In the desktop app, choose **Connect to an existing Persona** and enter the address. On a phone or tablet, open the address in a browser. Enter the pairing code.

You can revoke access later. Pairing grants access; it does not create a network route.

### Data and requirements

- Chats, memories, and published files stay in the service you deploy. Native engine accounts and sessions stay on the work computer. Cloud models receive the context needed for their requests.
- Service-stored credentials use encryption at rest. Chat history, memories, attachments, and native session files do not have whole-store encryption.
- Desktop tools need a logged-in graphical session that can provide captures. Linux native cursor effects need X11.
- Scheduled tasks run while the service is on and awake. Closing a client does not stop the service. After a restart, missed repeats are combined into one run.
- Desktop maintenance supports encrypted backups and manual restore. Kiri server deployments need a separate backup of their data volumes after writes stop.

See the [deployment guide](deploy/README.md) for networking, HTTPS, work computers, and backups.

## Development

[![Node](https://img.shields.io/badge/Node.js-%3E%3D24-brightgreen)](package.json)
[![pnpm](https://img.shields.io/badge/pnpm-10.20.0-orange)](package.json)

Rust is the primary target for new core and desktop work. The desktop already uses Tauri and Rust, and there is no Electron client. The existing web UI and default service still use React/TypeScript and Node; The [Go service](docs/go-hosting.md) is available for development while its application RPCs reach parity. Migrate those modules incrementally while preserving their API contracts. See [AGENTS.md](AGENTS.md) for module ownership and the development workflow.

<details>
<summary>Development and test commands</summary>

For web development, run `pnpm start` and `pnpm web` in separate terminals. Open the address shown by Vite. Use `pnpm chat` for terminal chat. With `pnpm start` running, `persona chat` and `persona tui` also connect to the service.

```sh
pnpm lint
pnpm typecheck
pnpm test
pnpm exec playwright install chromium --only-shell
pnpm test:e2e
```

On Linux, add `--with-deps` to the browser install command if system dependencies are needed. Standard tests use temporary data and test models. They need no model keys. Real container tests need Kiri and run separately.

Build a desktop installer:

```sh
pnpm --filter @persona/desktop dist
```

Output goes to `apps/desktop/src-tauri/target/release/bundle/nsis`. Local builds are unsigned.

</details>

- [Deployment and checks](deploy/README.md)
- [Native engines and context](docs/harness-context.md)
- [Browser control](docs/browser-use.md)
- [Memory, skills, and routines](docs/decisions/0001-bot-work.md)
- [Computer Use evaluations](docs/computer-evals.md)

## Contributing

Report problems and suggest features through [Issues](https://github.com/Personed/Persona/issues). Pull requests for code, documentation, and usability improvements are welcome.

## License

Persona is licensed under the [MIT License](LICENSE).
