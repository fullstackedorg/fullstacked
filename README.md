<p align="center">
  <a href="https://fullstacked.org">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset=".github/readme/lockup-fullstacked-dark.png">
      <img alt="FullStacked" src=".github/readme/lockup-fullstacked-light.png" height="72">
    </picture>
  </a>
</p>

<h3 align="center">Build in JavaScript. Run it on every device you own.</h3>

<p align="center">
  Run JavaScript and TypeScript projects with Node.js and browser APIs in the same file.<br>
  Written by you or your coding agent and running in the browser already built into your devices.<br>
  Build at the speed of thought.
</p>

<p align="center">
  <a href="#install-the-cli"><img alt="CLI" src="https://img.shields.io/badge/dynamic/json?url=https%3A%2F%2Ffiles.fullstacked.org%2Freleases%2Findex.json&query=%24.releases%5B0%5D.version&label=cli&color=38BDF8"></a>
  <a href="LICENSE"><img alt="MIT license" src="https://img.shields.io/badge/license-MIT-38BDF8"></a>
  <img alt="Platforms" src="https://img.shields.io/badge/platforms-iOS%20%C2%B7%20Android%20%C2%B7%20macOS%20%C2%B7%20Windows%20%C2%B7%20Linux-0B1328">
</p>

<p align="center">
  <a href="https://fullstacked.org">Website</a> ·
  <a href="https://docs.fullstacked.org">Docs</a> ·
  <a href="#download">Download</a>
</p>

Use it for dashboards, trackers, team tools and anything you want on your phone as much as on your computer. No separate frontend, no API layer, no server, and nothing to deploy: push a change, pull it, and it runs on iPhone, iPad, Android, Mac, Windows and Linux.

![FullStacked on a computer: clone a project, install it and run it, right in FullStacked](https://files.fullstacked.org/fullstacked.png)

## Writing software is cheap now. Running it is too.

Your agent writes a tool in minutes. FullStacked takes care of everything after that: no build to configure, no server to host, nothing to deploy. Make software for this week, change it every day, and start over when you need something else.

## One file. Both worlds.

Your UI and your logic run in the same JavaScript context, bridged to a native core.

- **Node.js and the browser together.** Import React next to `node:fs`, `node:net` and `node:crypto`. Call your functions directly: no REST layer, no local server.
- **Zero-config bundling.** TypeScript and JSX are bundled by esbuild every time you run. No HTML file to write, no config to keep in sync.
- **fetch without CORS.** `fetch` and `WebSocket` run in the native core, so any URL works from your UI. No proxy, no preflight.
- **Commands you already know.** `git`, `npm`, `ssh`, `curl` and `vi` are built in. Like a terminal on Linux, the shell is where you start, not where you stop.
- **Local-first.** Projects live on the device. Nothing leaves it unless you push it.
- **Tunnels to private services.** Reach databases and internal APIs behind a firewall from any device. Drivers like `pg` work unchanged. No port forwarding, no VPN.

## Get started

From your editor to your phone: build locally, push to Git, run it on every device.

**1. Install the CLI.** It brings its own Node.js: nothing else to install. On macOS and Linux:

```sh
curl -fsSL https://files.fullstacked.org/install.sh | bash
```

On Windows, in PowerShell:

```powershell
irm https://files.fullstacked.org/install.ps1 | iex
```

**2. Write `index.tsx`.** Use Node.js and browser APIs in the same file.

```tsx
import React from "react";
import { createRoot } from "react-dom/client";
import fs from "node:fs";

function App() {
    const message = fs.readFileSync("message.txt", "utf8");
    return <h1>{message}</h1>;
}

const root = document.createElement("div");
document.body.append(root);
createRoot(root).render(<App />);
```

**3. Run it.** Bundle and run with one command.

```sh
fullstacked
```

**4. Push.** Any Git host works. No CI, no deploy step.

```sh
git commit -am "first version"
git push
```

**5. Run it on every device.** Open FullStacked on any device, pull and run.

```sh
git clone https://github.com/you/my-project
cd my-project
npm install
fullstacked
```

### Build with your coding agent

A FullStacked project is a normal JavaScript project, so Claude Code, Cursor or any coding agent works in it as is. Ask for what you want, mention FullStacked and `index.tsx`, then run `fullstacked` to see the result. The [docs](https://docs.fullstacked.org) list every Node.js module that's available, so point your agent there before it reaches for one.

## When FullStacked isn't the right fit

- **A public website for everyone.** FullStacked runs projects for you and the people you share them with, on their own devices. To serve the open web, use a web host.
- **A server.** `http`, `child_process` and `vm` aren't available. Use `fetch` to call servers, and Node.js, Deno or Bun to write them.
- **Heavy native work.** Projects run in the webview with a Go core underneath. Games pushing the GPU or video editing belong in a native toolkit.

## Download

Install the CLI on your computer and get the app on every device. The app opens on a shell: clone a repository and run it.

**Stable** releases are the ones to use.

| Platform                                 | Stable                                                                       |
| :--------------------------------------- | :--------------------------------------------------------------------------- |
| CLI (macOS, Linux, Windows · x64, arm64) | [Install the CLI](#install-the-cli)                                          |
| iPhone, iPad and Mac                     | [App Store](https://apps.apple.com/us/app/fullstacked/id6827837091)          |
| Windows 10 and 11                        | [Microsoft Store](https://apps.microsoft.com/detail/9P1TF0N0VHNC)            |
| Android and ChromeOS                     | [Google Play](https://play.google.com/store/apps/details?id=org.fullstacked) |
| Linux (x64, arm64 · GTK or Qt)           | [All Linux builds](https://fullstacked.org/download)                         |

**Beta** builds ship from every change to `main`, to try what's next before it's released.

| Platform             | Beta                                                                                                                                                               |
| :------------------- | :----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| CLI                  | [Install the CLI](#install-the-cli) with `--beta`                                                                                                                  |
| iPhone, iPad and Mac | [TestFlight](https://testflight.apple.com/join/aZx98BHH)                                                                                                           |
| Windows 10 and 11    | [Microsoft Store (beta)](https://apps.microsoft.com/detail/9N9BCQSWWZ79)                                                                                           |
| Android and ChromeOS | [Join the tester program](https://play.google.com/apps/testing/org.fullstacked), then [Google Play](https://play.google.com/store/apps/details?id=org.fullstacked) |
| Linux                | [All Linux builds](https://fullstacked.org/download)                                                                                                               |

See [Releases](https://docs.fullstacked.org/contributing/releases) for how versions and channels work.

### Install the CLI

```sh
curl -fsSL https://files.fullstacked.org/install.sh | bash
```

```powershell
irm https://files.fullstacked.org/install.ps1 | iex
```

Each release of the CLI is one archive per platform: the CLI with the official Node.js it runs on and the `fullstacked docs` tool. The installer picks yours, checks its SHA-256, unpacks it in `~/.fullstacked` (`%LOCALAPPDATA%\fullstacked` on Windows) and adds its `bin` to your `PATH`. Run it again to update.

- **Beta:** `curl -fsSL https://files.fullstacked.org/install.sh | bash -s -- --beta`, or `$env:FULLSTACKED_BETA=1` before `irm … | iex`.
- **A version:** `--version 1.0.2-1953`, or `$env:FULLSTACKED_VERSION`.
- **Leave your `PATH` alone:** `--no-modify-path`, or `$env:FULLSTACKED_NO_MODIFY_PATH=1`.
- **By hand:** every archive and its `.sha256` are listed in [releases/index.json](https://files.fullstacked.org/releases/index.json).

On Windows the CLI's own files aren't code-signed yet; the Node.js in it is signed by the OpenJS Foundation. The installer downloads with PowerShell, so the files carry no "downloaded from the internet" mark and SmartScreen doesn't stop them. A `.zip` opened by hand does carry it: unblock it (`Unblock-File`) before you extract it.

FullStacked 1.0.2-1947 is the last version published to npm. `npm i fullstacked` still installs it, and releases since are CLI archives only.

If a project takes over FullStacked, <kbd>Cmd+Shift+T</kbd> (Apple), <kbd>Ctrl+Shift+T</kbd> (Windows, Linux, Android) or holding three fingers on a touch screen for 1.5s restarts it on the shell in [safe mode](https://docs.fullstacked.org/getting-started#safe-mode).

## The Node.js you know, on every device

Projects import Node's built-in modules as they would in Node (`node:` prefix or not). The runtime serves them from `core/internal/bundle/lib`, TypeScript written for the webview, with no npm shim: what needs the system or heavy computation calls the Go core. Database drivers like `pg`, `ioredis` and `mongodb` work as-is.

| Module                                                                                                                                                                                                                           | Runs in                                                                                                                                                                          |
| -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `assert`, `buffer`, `console`, `constants`, `diagnostics_channel`, `events`, `perf_hooks`, `querystring`, `stream` (+ `/promises`, `/web`, `/consumers`), `string_decoder`, `timers` (+ `/promises`), `url`, `util` (+ `/types`) | the page, in TypeScript                                                                                                                                                          |
| `fs` (+ `/promises`), `net`, `dgram`, `dns` (+ `/promises`), `os`, `path`, `process`                                                                                                                                             | the core: files, sockets and the system                                                                                                                                          |
| `crypto`                                                                                                                                                                                                                         | MD5, SHA-1, SHA-2, HMAC, AES-CTR, ChaCha20 and random bytes in TypeScript; other ciphers (GCM, CBC, ChaCha20-Poly1305, 3DES), keys, signatures, DH/ECDH and the KDFs in the core |
| `zlib`                                                                                                                                                                                                                           | the core (deflate, gzip, brotli; the callback forms and streams off the page's thread); `crc32` in TypeScript                                                                    |
| `worker_threads`, `readline` (+ `/promises`), `tty`                                                                                                                                                                              | the page (`worker_threads` over the webview's web workers)                                                                                                                       |
| `http`, `https`, `http2`, `tls`                                                                                                                                                                                                  | not available (use `fetch`)                                                                                                                                                      |
| `child_process`, `async_hooks`, `module`, `vm`, `v8`, `sqlite`                                                                                                                                                                   | not available                                                                                                                                                                    |

`fetch` and `WebSocket` go through the core as well, and `DOMParser` is provided in workers, where the webview has none. More in the [docs](https://docs.fullstacked.org).

## FullStacked Cloud

Want to jumpstart your development? [FullStacked Cloud](https://fullstacked.cloud) gives you and your AI agent every resource to build any tool you imagine: Git hosting, managed databases, private network access and an MCP server. One click connects FullStacked.

- Postgres, Redis, MongoDB and S3 in one click
- Share a project and it's on your team's devices instantly
- Let Claude or Cursor build it for you

## Build from source

Requirements: [Go](https://go.dev) `>=1.26` and [Node.js](https://nodejs.org) `>=20`. On Windows, also [llvm-mingw](https://github.com/mstorsjo/llvm-mingw) `=20250613`.

```sh
git clone https://github.com/fullstackedorg/fullstacked.git
cd fullstacked
git submodule update --init
git -C shell submodule update --init
npm install
npm start
```

## Contributing

FullStacked is built in the open. Issues, ideas and pull requests are welcome: [open an issue](https://github.com/fullstackedorg/fullstacked/issues) or send a pull request.

Star it, fork it, build with it.

## License

[MIT](LICENSE) © FullStacked
