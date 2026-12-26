# Architecture

FullStacked runs JavaScript projects with Node's APIs on any device, including iOS and Android, where neither Node nor a JavaScript engine of your own may run. It has three parts:

```mermaid
flowchart TD
    code["<b>Project code</b><br/>TypeScript, JSX, npm packages"]
    webview["<b>Webview</b>: the system's engine<br/>WKWebView, Android WebView, WebView2, WebKitGTK, QtWebEngine<br/><br/><b>+ runtime lib</b> (TypeScript)<br/>Node's modules, the runtime API, the bridge"]
    host["<b>Host</b>: native app or Node<br/>Swift, Kotlin, C#, C++, Node addon"]
    core["<b>Core</b>: Go, one library<br/>fs, net, dns, crypto, zlib, fetch, WebSocket,<br/>esbuild, npm installer, git, tunnels"]

    code -- "bundled by esbuild in the core" --> webview
    webview <-- "the bridge: HTTP requests,<br/>message channels, a frame stream" --> host
    host <-- "C ABI" --> core
```

- **The core** (`core/`) is a Go library with a C ABI, built as a static or shared library for each platform. It does everything that needs the system or heavy computation: files, sockets, DNS, HTTP, TLS, compression, cryptography, bundling (esbuild), package installs and git (go-git). One core serves every project open in the app.
- **The host** (`platform/`) is a thin native app: a window with a webview, which serves the page's requests to the core and relays the page's calls. It's about 220 lines of bridge per platform. See [Platforms](#platforms).
- **The runtime lib** (`core/internal/bundle/lib`) is TypeScript embedded in the core. The bundler injects it into every project: Node's built-ins, written for the webview ([Node.js compatibility](node/index.md)), the runtime API ([Runtime API](api/index.md)) and the bridge client ([The bridge](bridge.md)).

JavaScript always runs on the platform's own engine: JavaScriptCore on Apple and WebKitGTK, V8 on Android, WebView2 and QtWebEngine. FullStacked doesn't ship a JavaScript engine. That's what lets it run on iOS, and it keeps the apps small.

## Contexts

A **context** is one running project in the core. Every bridge call carries its context id (one byte), and the core resolves everything against it:

| Field                | Meaning                                                                      |
| -------------------- | ---------------------------------------------------------------------------- |
| `Directories.Root`   | The project directory. `/` for `fs`, `path` and `process.cwd()`.             |
| `Directories.Build`  | Where the page is served from first: `<root>/out`                            |
| `Cwd`                | `process.cwd()`, relative to the root (starts at `/`)                        |
| `Env`                | `process.env`                                                                |
| Streams              | Open sockets, file streams, fetches, and the [frame queue](bridge.md#frames) |
| Crypto, zlib handles | Hash, cipher and compressor states                                           |
| Plugins              | Registered [plugins](api/plugin.md), queued deep links                       |
| Git credentials      | Cached per host                                                              |

A host creates the first context at startup (`start(root, build)`). For the apps, that context runs the shell. The contexts a host starts with `start` for windows of its own are shells; each open link from the OS (a pin opened) starts one of its own (see [Links and params](links.md)). For the CLI, it's the CLI's own process. New contexts come from [`run`](api/run.md). A page and its workers share one context. Ids are one byte, which caps the number of contexts open at once at 256.

A context ends when its window closes, or a second after it calls `process.exit()`. Then the core closes every stream it opened (sockets, reads, fetches, WebSockets) and frees its handles.

The core also keeps a registry of the contexts (`core/internal/store/registry.go`, the [`contexts`](api/contexts.md) module):

- **Parent and children.** A context started with `run` records the context that ran it as its parent. When a parent ends, its children are released: they keep running without one. Only a recursive close (`kill -r`, `exit --all`) takes them along.
- **Serials.** Ids are reused, so every context also gets a serial that is never reused. A link between contexts, and a close or reload by `{ id, serial }`, never reaches a context that took the id of one that ended.
- **Lookup by directory.** `find(directory)` returns the running contexts of a project, released ones included and safe mode excluded: how the shell resumes a [pinned project](pin-a-project.md) instead of starting it twice.
- **Control stream.** Each page opens one stream on which the core sends `exit` (close the window), `reload` (load the page again in place) and `styles` (load only its stylesheets again).

A context sees and acts on the contexts of its root and below only, the same rule as `run`.

### The sandbox

Every path a project passes to the core is resolved inside its context's root: `/` is the project directory, and a path that climbs above it is clamped to it. A project can read and write its own files and nothing else on the device through `fs`, `git`, `packages` or `bundle` (a build also reads the [packages above the project](api/bundle.md#what-a-build-reads)). The core records where the root really is when the context starts, and follows the links of every path it opens: a [link](node/system.md#links) that leads outside is refused, also one put in place of the root later, and so is a [repository](node/system.md#repositories) outside, whether a remote or the `.git` folder names it. [`run`](api/run.md) follows the same rule without clamping: a context only starts contexts in its root or a directory under it, and the core refuses any other directory. The project's own [`initialDirectory`](api/config.md#initialdirectory) can't move its root outside either, and its [settings](api/config.md#storage) are in its folder. The app's shell is the context whose root is the app's projects directory, which is how it manages every project.

A call runs in the context of the page or worker that made it. The host passes its web view's context with each call, and the core refuses a call that names another context, so a project cannot borrow the shell's root.

The sandbox applies to files. Network access (`net`, `fetch`, `dgram`) is unrestricted.

## A project's lifecycle

1. **Bundle.** [`bundle`](api/bundle.md) runs esbuild in the core on the project's entrypoint. Built-in imports resolve to the embedded lib, and npm imports to `node_modules`. The output goes to `out/`, with a generated `index.html`. In [transform mode](#transform-mode) (experimental), [`prepare`](api/bundle.md#prepare) takes this step's place and nothing is written to `out/`.
2. **Run.** [`run`](api/run.md) creates a context with the project as its root.
3. **Open.** The host opens a window on a URL of its own (`fs://localhost`, `http://localhost`, or `http://localhost:<port>` for the CLI) and binds it to the context.
4. **Load.** The page fetches `out/index.html` and the bundle. The bundle's first import (`fullstacked`) initializes the bridge: it reads its context id from `GET /ctx`, detects the host's transports, attaches the frame stream, replaces `fetch` and `WebSocket`, installs `process`, `Buffer` and `setImmediate`, and restores the window size. Then the project's code runs. A bundle the page loads later uses the same bridge (see [Several bundles in a page](bridge.md#several-bundles-in-a-page)).
5. **Run.** Each core-backed call crosses [the bridge](bridge.md): a sync call blocks the page like Node's sync APIs do, and an async call resolves when the core answers. Data that flows over time comes back as [streams](bridge.md#streams).
6. **Exit.** Closing the window, or `process.exit()`, ends the context.

## Transform mode

_Experimental._ Bundle mode builds the whole project, its npm packages included, before the page opens: every start pays for bundling packages that never changed. **Transform mode** serves the project from its sources instead. The page asks for each module, the core builds that file on its own, and the npm dependencies are built once and cached. A context runs in one mode, chosen at [`run`](api/run.md#mode). Bundle mode stays the default, and [`bundle`](api/bundle.md#bundle) and `fullstacked --build` are unchanged.

```mermaid
flowchart LR
    Page["Page"] -->|"GET /"| HTML["Generated index.html<br/>modulepreload"]
    Page -->|"GET /@fullstacked/entry.js"| Entry["The lib's prelude,<br/>then the project's entry"]
    Page -->|"GET /index.tsx, /src/App.tsx"| T["esbuild, one file at a time<br/>cached by mtime and size"]
    Page -->|"GET /@lib/fs/index.js"| L["The lib: one prelude file<br/>and facades, cached per lib"]
    Page -->|"GET /@deps/react.js"| D["Dependencies, bundled once<br/>node_modules/.fullstacked/deps"]
    Page -->|"GET /@fullstacked/style.css"| C["The project's stylesheets,<br/>bundled in import order"]
```

**Prepare.** [`prepare`](api/bundle.md#prepare) (the CLI's `--transform`, the app's `run --transform`) runs before the page opens:

1. **The lib.** The runtime lib as ES modules, built once per lib and kept in the user's cache folder. Every page loads the lib's prelude (the `fullstacked` module: the bridge, `process`, `Buffer`, timers…). It is one file, `/@lib/fullstacked/index.js`, which also exports a namespace of each lib file it holds. A lib module among them (`fs`, `path`, `events`…) is a facade over that namespace. The other modules (`crypto`, `zlib`, `git`…) are built split, and read what they share with the prelude from it. Every importer gets the same URLs, so there's one bridge per page.
2. **The scan.** One esbuild build of the project from its entry, with every package, lib module and file left external. It lists the project's modules and the packages it imports, with the names it imports from each. Its errors are the ones a bundle would report, with the same messages. It also reads the project's stylesheets (so build plugins see what CSS imports, like `@import "tailwindcss"`), and its CSS output is a bundle's `index.css`.
3. **The dependencies.** One esbuild build with an entry per package specifier the project imports, split so that packages share chunks and each package loads once per page. Each entry is a facade that imports only the names the project uses, so esbuild tree-shakes the package as in a bundle. A namespace import used other than as `ns.name`, `import()`, `export *` or `require()` keeps the whole package. A module imports an ES module package as an ES module that exports these names, so a default import gets the package's default export; a CommonJS package (by extension, its package's `"type"`, else its syntax, as esbuild reads it) as its `module.exports`, through the same interop as a bundle, so in a `"type": "module"` project a default import gets the whole of it (Node's rule). The output is cached in `node_modules/.fullstacked/deps` (creating it leaves `node_modules`' modification time as it was, so the next [install](api/packages.md) still trusts what is installed), keyed by `package.json`, the lockfile (or npm's `node_modules/.package-lock.json`), the core, esbuild, the specifiers and the names. A warm start does no dependency build.
4. **The build plugins** run with the scan's files, and their outputs are linked in the page.
5. **The modules.** Every module the scan found is transformed in parallel, so the page's requests are memory reads. On the Node CLI, where requests are answered on Node's event loop, nothing is built while the page loads.

**A module** is built by esbuild alone, with bundling on and every import left external, rewritten to its page path. esbuild resolves imports exactly as in a bundle (extensions, index files, `tsconfig.json` `paths`, `exports` and `browser` fields) and applies the project's `tsconfig.json`. Each import goes to:

| Import                         | Page path                                                                         |
| ------------------------------ | --------------------------------------------------------------------------------- |
| A module of the project        | `/src/App.tsx`, transformed                                                       |
| A lib module (`fs`, `node:fs`) | `/@lib/fs/index.js`                                                               |
| An npm package                 | `/@deps/<specifier>.js`, through a CommonJS proxy                                 |
| CSS                            | Already in `/@fullstacked/style.css`. The import's value is the file's URL.       |
| JSON                           | `/@import/data.json`: `export default` its value                                  |
| An image or another file       | `/@import/logo.png`: `export default "/logo.png"`, as the file loader of a bundle |

A package hoisted above the project (npm workspaces put a workspace's packages in the `node_modules` of the folder above) is addressed as the project's own `/node_modules/<path>`: a page path under `/node_modules/` the project doesn't have is looked up in the `node_modules` of each folder above it, the way Node's resolution finds it. Its CSS, and the fonts and images that CSS points to, load like a local package's.

A module outside of the project that it imports by path (`../shared/greet.ts`, which a bundle includes) is built with the dependencies, and an edit of that file builds them again. The context that runs the project decides what it includes: on a reload, the page reads the modules outside that `prepare` found, and a new import of another one is an error until the project is run again. The page never reads a file outside of the project directly.

**CommonJS packages** keep a bundle's interop. Each dependency facade's default export is the package as a bundle's interop sees it, marked `__esModule`. A module of the project reaches it through a tiny CommonJS proxy (`module.exports = require(<esm proxy>).default`), so esbuild writes the same interop code it writes in a bundle: `import { useState } from "react"`, `import cx from "classnames"` (`module.exports = fn`), `import * as R`, `import()` and `require()` all get what they get in a bundle. No `require` runs in the page.

**The page** is a generated `index.html`. It links the dependencies' and the project's stylesheets, then the plugins' outputs. It preloads (`modulepreload`) the lib and, in the Android and Windows apps, every other module it will load, so the browser asks for them at once instead of one level of imports after the other. WebKit (iOS, macOS, Linux with GTK, Safari) keeps answering a module it preloaded from its memory, so a reload would run the code from before an edit: there, the project's modules and its dependencies are never preloaded. Then it loads `/@fullstacked/entry.js`, which imports the lib's prelude, waits for it (the bridge initializes with a top-level await), then imports the project's entry. Only the entry waits for the [first paint](project-structure.md#first-paint). A worker created with `worker_threads` loads `/@fullstacked/worker/<path>`, the same prelude around its module.

**Edits.** A request transforms a module again when its file changed. Reloading the page scans the project again if one of its files changed: an import of a package or name not seen yet rebuilds the dependencies, and the build plugins run again while the context that registered them runs. A module that fails to build is served as a module that logs its errors and shows them over the page, instead of a blank page.

**Differences with bundle mode.** The entry's code is run like every other module, so `tsconfig.json` applies to it too: a bundle reads its entry through esbuild's stdin, which ignores `tsconfig.json` (`jsx`, decorators, `paths`) and the `"type": "module"` of `package.json` (in a bundle, a default import of a CommonJS package marked `__esModule` gets its `default` in the entry, the whole `module.exports` in other files; transform mode follows the second rule in every file). Error lines in the entry are exact, where a bundle's are one line off (it prepends `import "fullstacked"`). A project file that is CommonJS (`module.exports` in a `.js`) is served with a default export only.

## Agents

_In development._ The [CLI](cli.md#coding-agents-fullstacked-agent) runs coding agents on a computer, and every terminal and app reaches them through its agent server. FullStacked ships no model and no agent of its own: it starts the **harness** the user installed (the agent's own program), and talks to it over the [Agent Client Protocol](https://agentclientprotocol.com) (ACP): JSON-RPC over the harness's stdin and stdout. Every harness below speaks ACP, by itself or through a small adapter, so the core has one client for all of them, and another ACP agent is one more catalog entry, not new code.

An **agent** is a computer that runs the server, with a name and a projects folder. It has **harnesses**, and each harness has **threads**: conversations, each in a project of the folder.

```mermaid
flowchart LR
    Terminal["Terminal:<br/>agent connect"] --> Server
    App["App's shell:<br/>agent connect"] --> Server
    Code["Any project:<br/>fullstacked/agent"] --> Server
    subgraph cli["CLI: fullstacked agent serve"]
        Server["Agent server<br/>(WebSocket)"] --> Sessions["Threads and sessions:<br/>events, answers"]
        Plugin["Plugin: authorize,<br/>scope, expose, note"] -.-> Server
        Sessions --> ACP["ACP client<br/>(acp-go-sdk)"]
        ACP --> Proc["process: start, stdio, pty,<br/>kill, tree cleanup"]
    end
    Proc -->|"stdio, JSON-RPC"| H["Harness"]
    H -->|"edits on disk,<br/>with its own tools"| Root[("Project")]
    H -->|"model calls, on the<br/>user's own plan"| Provider["Model provider"]
```

### Harnesses

| Harness      | The user's program | Speaks ACP with                                  | Its asking mode                              | Sign-in                                                                               |
| ------------ | ------------------ | ------------------------------------------------ | -------------------------------------------- | ------------------------------------------------------------------------------------- |
| Claude Code  | `claude`           | Adapter: `@agentclientprotocol/claude-agent-acp` | `default`                                    | Claude plan: terminal method `claude-ai-login`                                        |
| Codex        | `codex`            | Adapter: `@agentclientprotocol/codex-acp`        | `read-only`                                  | ChatGPT: agent method `chat-gpt`, or device code                                      |
| Antigravity  | `agy`              | `agy acp --process-per-session`                  | `default`                                    | Google: `oauth-personal`, or `terminal-login`                                         |
| Grok Build   | `grok`             | `grok agent stdio`                               | `default`                                    | SuperGrok or X Premium+: agent method `grok.com`                                      |
| Muse Code    | `muse`             | `muse acp`                                       | to be checked                                | Muse Code plan: agent method `muse-login`                                             |
| Mistral Vibe | `vibe-acp`         | `vibe-acp`                                       | to be checked                                | Mistral: `browser-auth`, or terminal `vibe-setup`                                     |
| OpenCode     | `opencode`         | `opencode acp`                                   | `build`, with edits set to ask in its config | Any of its providers, or none: OpenCode Zen's free models, or Ollama on this computer |

Every harness also offers an API-key method; FullStacked never shows one. **Free-local** is OpenCode with Ollama: a model on this computer, no account.

### Hosts

A harness is a native program that the user installs, so the CLI is the only host, on macOS, Windows and Linux (`process.Available`). The apps start no program, on any platform: app stores forbid it or sandbox what they start. They connect to an agent instead, on the same computer or another one.

### The agent server

`fullstacked agent serve` listens on the first free port from 9000, on this computer only (`127.0.0.1` and `::1`), or on the address given with `--host`.

- **`GET /`** answers what it is, without its paths: `{ "fullstacked": "agent", "protocol": 1, "id", "name" }`. A client without a URL looks for one on the ports 9000 to 9019 of its computer. (No address file: a sandboxed app couldn't read it.)
- **A WebSocket** carries JSON messages: `{ id, method, params }`, answered `{ id, result }` or `{ id, error }`, and the events of the threads followed, `{ thread, session, event }`. The methods are `agent`, `harnesses`, `projects`, `threads`, `start`, `follow`, `unfollow`, `attach`, `write`, `detach`, `prompt`, `answer`, `cancel`, `mode` and `close`: no terminal or process access, and no file but those attached to a prompt. A project is a folder inside the agent's, never a path out of it.
- **No login.** Whoever reaches the server can have an agent do anything on the computer, so it isn't opened to a network by default. Requests with an `Origin` header are refused: only web pages send one, and any page open in a browser could otherwise drive the agents through `localhost`.
- **A plugin** secures it (`--plugin <file>`, or `serve({ plugin })`): `authorize(request)` tells who connects or refuses, `scope(identity)` limits the projects, harnesses and threads that identity reaches, and with `source` names the program it is: the threads it starts carry that name, it reaches those only, and the harness is told that a program writes the prompts, `expose(server)` carries the server elsewhere, and `note({ thread, project })` tells the harness something ahead of a prompt, such as what changed in the project since the last one: the user doesn't see it. With `serve({ briefing })` it also adds what the harnesses should know about the host to what they are told at the start of a thread, and with `serve({ mcpServers })` it gives them its own servers of tools (MCP over HTTP), on top of those their user set up.
- **Threads are kept** in the user's config folder (`fullstacked/agent`, or `FULLSTACKED_AGENT_DIR`), with the harness's own session id. A thread goes on when its clients leave. After the server restarts, following or prompting a thread starts its harness again and loads the conversation (`session/load`), in the mode the thread was last switched to.
- **Files go with a prompt.** `attach` names one and its size, `write` sends its parts in order (base64; its answer tells how much was received, so a lost connection picks up from there), and `prompt` takes their ids. They are kept in the config folder, by thread: in the project, git would pick them up. One that was never sent goes when the server starts again. The harness is told their paths, whatever they are, and opens them with its own tools: harnesses don't take the same kinds of content over ACP, and an image too large for a model would fail every turn after it. Clients see them as `resource_link` blocks, also in a conversation loaded again.
- **Clients share a thread.** Each follows it from the last event it read, so one that lost its connection misses nothing. A question goes to all of them: the first answer wins.

Stopping the server ends its harnesses, with everything they started.

### Sessions

A **session** is one harness process working on one project root: its transcript, its mode and its checkpoints. Sessions belong to the core, not to a window, so several readers can attach to one. A thread of the agent server has one session at a time.

- **Events** are ACP's own `session/update` notifications (message and thought chunks, tool calls and their updates, plans, modes, usage), in order, each with an id, so a reader that drops resumes from the last id it saw.
- **Requests from the harness** become events that wait for an answer: `session/request_permission`, `elicitation/create`, and any method the core doesn't know, passed on with a generic answer, never dropped. The first answer wins, and the other readers see it answered.
- **Modes.** A session starts in the harness's full-permission mode: it works without asking. The user switches a thread to another one (`/mode`), and the harness then asks.
- **Restarts.** Every harness supports `session/load`: after a crash the core starts the harness again and loads the session, which replays its history.

### Harness processes

In the CLI, every context may start a session of its own with `fullstacked/agent`: a script, and any project, a context started with [`run`](api/run.md) included. Only the CLI's own context runs the agent server and changes its settings. In the apps these calls fail with "agents can't run on this device"; `connect` and `discover` work everywhere. [`agent.prompt`](api/agent.md) is made of these calls, or of `connect` when the environment names an agent server. A project that starts a session reads its events and answers its permissions like the shell does, so it can drive an installed agent on its own. A session belongs to the context that started it: no other context lists it, reads its events, answers it, prompts, cancels or closes it, even knowing its id (contexts are told apart by id and serial, so a reused id is another context). A session that outlives its context goes to the next context of the same project folder that asks for it, the project reopened, and is then that context's alone. A session's folder resolves inside the calling context's root. The `process` module starts only a harness from the catalog, by its id. It never runs a command the caller writes.

A harness starts in the session's project root with the environment its catalog entry gives it, its stdio as streams, and it is killed with its whole process tree when its session or its context ends (a process group on macOS and Linux, a job object on Windows). A terminal sign-in runs the harness's own command with the method's arguments in a pseudo-terminal, which the shell shows.

### The sandbox, for harnesses

A harness runs with the user's rights on the computer. It reads and writes files and runs commands with its own tools: Claude Code, Codex, Antigravity and OpenCode all edit on disk even when the client offers `fs/write_text_file`, and only Mistral Vibe routes its file tools through the client. What keeps a harness in its project is its own permission system, which the user can switch to an asking mode, and the user's answers. In full-permission mode, nothing does. The core's sandbox still applies to everything the core does for a harness: `fs/*` requests and the core's tools are resolved inside the session's root.

### The catalog

Each harness is an entry of `core/internal/agents/catalog.json`: its program, what makes it speak ACP (arguments, or an adapter), its full-permission mode, its environment and its provider's install page. It is tested with each FullStacked release.

- **The user installs the harness**, and nothing else. FullStacked installs none: `fullstacked agent setup` shows the provider's page. Its program is looked for on `PATH`, then in the folders the providers' installers use (`~/.local/bin`, `~/.opencode/bin`…), which a terminal opened before the install doesn't have on its `PATH`.
- **Adapters.** Claude Code and Codex don't speak ACP. An adapter translates: a script that starts the user's own program (`CLAUDE_CODE_EXECUTABLE`, `CODEX_PATH`), with its sign-in. `setup` fetches it from npm, or the first start does, with the core's npm client, at the version pinned in the catalog, and without its optional dependencies, which are a second copy of the harness. It is kept in `<cache>/fullstacked/adapters/<name>/<version>`, and a new version replaces it. It runs on the Node that runs the CLI, so the computer needs neither Node nor npm.
- **Versions.** The harness is the user's to update; its self-update is turned off in the processes FullStacked starts (`DISABLE_AUTOUPDATER`, `AGY_CLI_DISABLE_AUTO_UPDATE`, OpenCode's `"update": "disable"`). An adapter may need a minimum version of its harness: `setup` and `list` tell when it is older.
- **Sign-in.** The client advertises terminal authentication (`auth.terminal`), which Claude Code, OpenCode and Mistral Vibe require before they list their subscription sign-in. An agent method makes the harness open the browser on the computer it runs on. Each harness keeps its sign-in where it always does (the Keychain, `~/.codex`, `~/.grok`…); the core never reads or stores it.

## Platforms

| Platform                | Webview             | Page origin                       | Projects directory           | Calls                              |
| ----------------------- | ------------------- | --------------------------------- | ---------------------------- | ---------------------------------- |
| macOS, iOS, iPadOS      | WKWebView (SwiftUI) | `fs://localhost` (scheme handler) | The app's Documents          | WebKit message handler + requests  |
| Android, ChromeOS       | Android WebView     | `http://localhost` (intercepted)  | `filesDir/projects`          | JavascriptInterface + web messages |
| Windows 10/11           | WebView2 (WinUI)    | `http://localhost` (intercepted)  | `%LOCALAPPDATA%\fullstacked` | Shared buffer + web messages       |
| Linux                   | WebKitGTK           | `fs://` (scheme)                  | `~/FullStacked`              | WebKit message handler + requests  |
| Linux                   | QtWebEngine         | `fs://` (scheme handler)          | `~/FullStacked`              | QWebChannel + messages             |
| Node.js ([CLI](cli.md)) | your browser        | `http://localhost:9000+`          | the current directory        | HTTP requests                      |

Every platform starts in _safe mode_ on request, which ignores `initialDirectory`: <kbd>Cmd+Shift+T</kbd> on Apple, <kbd>Ctrl+Shift+T</kbd> elsewhere, a three-finger hold on touch screens, `--safe` on Linux and in the CLI. See [Safe mode](getting-started.md#safe-mode).

The native apps ship the shell, the project in `shell/` built to `shell/out`, as their main page. The shell is a terminal (xterm.js) with commands for git, npm, bundling and running projects, all of it written in TypeScript over the runtime API.

### Back navigation

On Android and ChromeOS, the system back button and back gesture call `globalThis.back()` in the window on top. A project binds back by defining it:

```ts
globalThis.back = () => {
    // close a dialog, go up a view…
};
```

- A fullscreen element (a `<video>`'s fullscreen, `requestFullscreen()`) is left first, and `back` is not called for that press.
- Without `back`, the press does nothing: it doesn't go back in the page's history, close the window or leave the app. To follow the history, define `globalThis.back = () => history.back()`.
- The other platforms never call `back`.

## Repository layout

| Path                    | Contents                                                                                                                                                                 |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `core/`                 | The Go core: `main.go` (C ABI), `internal/<module>` (one package per bridge module), `internal/bundle/lib` (the runtime lib, TypeScript), `build/` (per-platform builds) |
| `core/types/`, `types/` | Shared Go types and the generator of their TypeScript mirrors (`npm run generate-types`)                                                                                 |
| `platform/`             | Hosts: `apple`, `android`, `windows`, `linux`, `node` (CLI and addon), `@fullstacked/*` (prebuilt core packages)                                                         |
| `shell/`                | The app's terminal UI, itself a FullStacked project (git submodule)                                                                                                      |
| `plugins/`              | The `@fullstacked/tailwindcss` and `@fullstacked/sass` build plugins, and the shell's onboarding (git submodules)                                                        |
| `test/`                 | Node test runner suites: unit, end-to-end in Node, and integration in a real webview (Puppeteer)                                                                         |
| `docs/`                 | This site                                                                                                                                                                |
