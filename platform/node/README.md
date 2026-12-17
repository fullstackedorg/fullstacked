# FullStacked

### Build in JavaScript. Run it on every device you own.

Run JavaScript and TypeScript projects with Node.js and browser APIs in the same file. Written by you or your coding agent and running in the browser already built into your devices. Build at the speed of thought.

![FullStacked on a computer: clone a project, install it and run it](https://files.fullstacked.org/fullstacked.png)

This is the FullStacked CLI for macOS, Windows and Linux (x64, arm64). Use it to run a project on your computer, then pull and run the same project in FullStacked on iPhone, iPad, Android, Mac, Windows and Linux.

## Get started

**1. Install the CLI.** It brings its own Node.js. On macOS and Linux:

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

**3. Run it.** Bundle and run with one command. No server to start, no build to configure.

```sh
fullstacked
```

**4. Run it on every device.** Push to any Git host, then open FullStacked on your phone, tablet or computer, pull and run.

```sh
git clone https://github.com/you/my-project
cd my-project
npm install
fullstacked
```

## What's inside

- **Node.js and the browser together.** Import React next to `node:fs`, `node:net` and `node:crypto`. Call your functions directly: no REST layer, no local server.
- **Zero-config bundling.** TypeScript and JSX are bundled by esbuild every time you run.
- **fetch without CORS.** `fetch` and `WebSocket` run in the native core, so any URL works from your UI.
- **Database drivers work as-is.** `pg`, `ioredis` and `mongodb` connect over real sockets.

`http`, `child_process` and `vm` aren't available: FullStacked runs projects on your devices, not servers. See the [Node.js compatibility table](https://docs.fullstacked.org/node/) for every module.

## Get FullStacked on your devices

| Platform                       | Where                                                                        |
| :----------------------------- | :--------------------------------------------------------------------------- |
| iPhone, iPad and Mac           | [App Store](https://apps.apple.com/us/app/fullstacked/id6827837091)          |
| Windows 10 and 11              | [Microsoft Store](https://apps.microsoft.com/detail/9P1TF0N0VHNC)            |
| Android and ChromeOS           | [Google Play](https://play.google.com/store/apps/details?id=org.fullstacked) |
| Linux (x64, arm64 · GTK or Qt) | [All Linux builds](https://fullstacked.org/download)                         |

Add `--beta` to the installer (`curl … | bash -s -- --beta`, or `$env:FULLSTACKED_BETA=1` before `irm … | iex`) for the latest beta. FullStacked was published to npm up to `1.0.2-1947`; releases since are CLI archives only.

## Links

[Website](https://fullstacked.org) · [Docs](https://docs.fullstacked.org) · [GitHub](https://github.com/fullstackedorg/fullstacked) · [Issues](https://github.com/fullstackedorg/fullstacked/issues)

## License

[MIT](https://github.com/fullstackedorg/fullstacked/blob/main/LICENSE) © FullStacked
