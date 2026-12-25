# CLI

The `fullstacked` command bundles and runs a project from a terminal, with the same Go core the apps embed, loaded into Node as a native addon. Pages are served over HTTP on `localhost` and open in your browser.

```bash
curl -fsSL https://files.fullstacked.org/install.sh | bash
```

On Windows, in PowerShell:

```powershell
irm https://files.fullstacked.org/install.ps1 | iex
```

The CLI brings its own Node.js: there is nothing else to install. It ships for macOS, Linux and Windows on arm64 and x64, one archive per platform with the CLI, its core and the official Node.js it runs on. The installer checks the download's SHA-256, unpacks it in `~/.fullstacked` (`%LOCALAPPDATA%\fullstacked` on Windows) and adds `fullstacked` to your `PATH`; run it again to update. `--beta` installs the latest beta and `--version <V-N>` a given build (`$env:FULLSTACKED_BETA=1` and `$env:FULLSTACKED_VERSION` on Windows). See [Install the CLI](https://github.com/fullstackedorg/fullstacked#install-the-cli) for every option.

FullStacked was published to npm up to `1.0.2-1947`; releases since are only these archives.

## Usage

```text
fullstacked [options] [directory]
fullstacked [options] <script> [arguments]
fullstacked <command> …
```

What `fullstacked <name>` runs is the first of:

1. A command: `agent`, `docs`, `exec`, `git`, `npm` or `tsc`. These names are the CLI's: a folder named `docs` is `fullstacked ./docs`.
2. A directory, as a [project](#running-a-project). `directory` defaults to `.`, and options go before or after it.
3. A file, as a [script](#running-a-script): `<name>`, `<name>.ts`, `<name>.tsx` or `<name>.js`. Everything after it is the script's, even what looks like an option of the CLI: put those before.

So `fullstacked auth agent` runs `auth.ts` with the argument `agent`, unless there is a directory named `auth`. Anything else is an error that names what was tried.

The CLI starts the core with the **current directory as its root**, which is the [sandbox](node/system.md#the-project-sandbox) of everything it runs. The project must be the current directory or below it: `fullstacked ../other-app` and absolute paths outside it fail with `entry point not found`.

| Option                             | Effect                                                                                                                                                        |
| ---------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `-v`, `--version`                  | Print the version: `FullStacked v1.0.0 (build N), branch B, hash H`                                                                                           |
| `-h`, `--help`                     | Print the help                                                                                                                                                |
| `-b`, `--build`                    | Bundle only, for production: `NODE_ENV` is `"production"` and the output is minified ([details](api/bundle.md#build-options)). Exits with 1 on a build error. |
| `--transform`                      | Run without bundling first, in [transform mode](#transform-mode-experimental) (experimental). Ignored with `--build`.                                         |
| `-e`, `--env KEY=VALUE`            | Set an environment variable, over `.env`. Repeatable.                                                                                                         |
| `-p`, `--plugin <package or file>` | Load a [build plugin](api/plugin.md#build-plugins) before bundling. Repeatable.                                                                               |
| `--port <n>`                       | First port to serve on (default 9000). Each opened project takes the next free port.                                                                          |
| `-n`, `--no-open`                  | Serve without opening the browser                                                                                                                             |
| `--logs`, `--logs=<file>`          | Print what the page [logs](api/contexts.md#logs): its console, uncaught errors and failed requests. With a file, also write them there, in JSON.              |
| `-f`, `--file <script> [args…]`    | Run a script file, only: never a command nor a directory (see below)                                                                                          |
| `-s`, `--safe`                     | Ignore the project's `initialDirectory` [config](api/config.md#initialdirectory)                                                                              |
| `-l`, `--deeplink <url>`           | Deliver a `fullstacked://…` [deep link](api/plugin.md#deeplink) to the project once it runs                                                                   |

`--port` has no short form: `-p` is `--plugin`.

## Running a project

```bash
fullstacked ./my-app
```

1. Loads `./my-app/.env`, then applies the `-e` values.
2. Registers each `-p` plugin. It is resolved like a module from the project (`@fullstacked/sass` from its `node_modules`, or a path), bundled with `bundleFile`, imported, and its default export is registered.
3. [Bundles](api/bundle.md#bundle) the project into `out/`, printing warnings and errors. It stops here on errors, or with `--build`.
4. Starts the project in a new [context](architecture.md#contexts) ([`run`](api/run.md)), with the project directory as its root.
5. Serves the context at `http://localhost:9000` (or the next free port) and opens your browser, unless `--no-open`.

The process keeps running, serving the page, until you stop it. When the page opens another project ([`run`](api/run.md) + `fullstacked.open`), that project gets its own server on the next port, and its own browser tab.

The CLI's server answers on every network interface, not only `localhost`. Run it on networks you trust.

## Transform mode (experimental)

```bash
fullstacked --transform ./my-app
```

Starts the project without bundling it first. Nothing is written to `out/`:

1. Loads `.env`, applies `-e` and registers the `-p` plugins, as above.
2. [Prepares](api/bundle.md#prepare) the project: scans it from its entry point (its errors stop the CLI before the browser opens, with the same messages and exit code 1 as a bundle), pre-bundles its npm dependencies once (cached in `node_modules/.fullstacked/deps`, rebuilt when the lockfile changes), runs the build plugins and transforms its modules.
3. Runs it with [`run({ mode: "transform" })`](api/run.md#mode): the page loads each module of the project on its own, transformed.

A warm start (dependencies cached) does no dependency build, so projects with many packages start faster; the very first run builds the dependencies, which takes about as long as a bundle. Reloading the page picks up edited files: changed modules are transformed again, a package imported for the first time rebuilds the dependencies, and a build plugin runs again. A module that fails to transform after the start shows its error over the page and in the console instead of a blank page.

Transform mode is experimental: bundle mode stays the default, and `--build` always bundles. See [Architecture: transform mode](architecture.md#transform-mode) for how it works and how it differs.

## Running a script

```bash
fullstacked scripts/seed --count 10
```

`fullstacked --file scripts/seed.ts --count 10` is the same, and only looks for a file: the same names, then a package's module, resolved from the current directory. A script is one file, bundled with [`bundleFile`](api/bundle.md#bundlefile) and imports it **into the Node process**, so the script runs on Node's engine with the runtime's modules:

- `fs`, `net`, `crypto`, … and the runtime API (`fullstacked/git`, …) are the runtime's, calling the core in-process. The script sees the same sandbox as a project: `/` is the current directory.
- The globals are Node's (`process`, `setImmediate`, `fetch`). `WebSocket` is replaced by the core's, and `window` is set to `globalThis`. A `DOMParser` is installed.
- Arguments after the file become the `argv` of `node:process` (`import process from "node:process"`), verbatim: the CLI's own options end at the file, so `fullstacked script.ts -s token -e x` hands `-s token -e x` to the script. Put the CLI's options before it. The global `process` is Node's, with its own `argv`.
- `.env` is read from the current directory, `-e` (before the file) applies, and both are set on `process.env`.
- The script runs until nothing keeps it alive: open sockets, file streams, timers and readline interfaces hold the process, as in Node.
- Nothing is written next to the script: the bundle stays in the core's memory and is imported once from `<file>.fullstacked-<id>.js`, a path of its own next to the file (so `import.meta.url` and `import.meta.dirname` point next to the script). Two runs of the same script don't share anything, and a script runs from a read-only folder. On Node before 22.15 (no `module.registerHooks`), the bundle is written as `<file>.js` and deleted afterward, as before.

Scripts are how builds, migrations and other one-off tasks run with the runtime's modules on a desktop. In the app's shell, `node <file>` is an alias for `fullstacked -f <file>`.

## Scripts from a URL: fullstacked exec

```bash
fullstacked exec install.example.com
```

`fullstacked exec <url | file> [arguments]` downloads a script and runs it like one of the current directory, with the arguments after it. Without `http://` or `https://`, it is `https://`. It asks before it runs a script from a URL; `--yes` (`-y`) agrees beforehand, and is needed without a terminal. Only a command signed by FullStacked Cloud, arguments included, runs without asking. Nothing is written: the script runs from memory.

Unlike other scripts, a script of `exec` isn't kept inside the current directory: `/` is the computer's disk, so an installer can write where you tell it to. Run only what you trust. It asks questions with [`node:readline`](node/index.md), in a terminal as in the app's shell, whose `exec` is the same command, inside the app's own files.

## Docs: fullstacked docs

`fullstacked docs [path]` opens a folder's Markdown documents (default `.`) in the browser, with GitHub alerts, highlighted code, Mermaid diagrams, KaTeX formulas and live UI snippets, re-rendered as you edit. `fullstacked docs build [path]` writes a static site of them for GitHub Pages or any static host (`--out <dir>`, default `_site`); [docs.fullstacked.org](https://docs.fullstacked.org) is built with it. `fullstacked docs --help` lists the options. It is the docs tool of [fullstackedorg/docs](https://github.com/fullstackedorg/docs), shipped inside the CLI: there is no separate `docs` command.

## Type checking: fullstacked tsc

```bash
fullstacked tsc --noEmit
```

`fullstacked tsc` is TypeScript's compiler, with [tsc's own options](https://www.typescriptlang.org/docs/handbook/compiler-options.html), output and exit status, `--watch` and `--build` included. It is compiled into the core: neither Node.js nor the `typescript` package is needed. It has the types of `fullstacked/git` and the other [modules](api/index.md), with nothing to install. `fullstacked tsc --version` prints its version, the one of the FullStacked release rather than the one in the project's `package.json`. In the app's shell, `tsc` is short for `fullstacked tsc`.

It writes only in the current directory and below: an `--outDir` above it is an error. It does read above it, for the `tsconfig.json` and `node_modules` that a monorepo's packages share; in the app, and from a project, it doesn't. Projects run it with [`fullstacked/typescript`](api/typescript.md).

A folder named `tsc` is still a project: `fullstacked ./tsc`.

## Git: fullstacked git

```bash
fullstacked git clone https://github.com/fullstackedorg/demo.git
```

`fullstacked git` is the core's [git](api/git.md) behind git's own commands and options, for a computer without git. `fullstacked git help` lists them: `init`, `clone`, `status`, `add`, `restore`, `commit`, `log`, `show`, `diff`, `branch`, `checkout`, `switch`, `merge`, `reset`, `fetch`, `pull`, `push`, `remote`, `config`, `submodule update`, `tag`, `lfs` (`track`, `untrack`, `ls-files`) and `rev-parse`. A command or an option that isn't there is an error, never ignored. The differences with git:

- `origin` is the only remote, over `https://`: there is no SSH.
- `push` sends one branch at a time, the current one by default. `push origin --delete <branch>...`, or `push origin :<branch>`, deletes branches there.
- `merge` and `pull` only fast-forward, and there is no `rebase` or `stash`. `tag` only lists.
- `log` prints the last 20 commits, unless `-n` says otherwise.
- `restore` refuses a file that also has staged changes: `--staged --worktree` drops both.

When a host asks for a sign-in, the command asks for a username and a password (often a token) in a terminal, then offers to save them, in `fullstacked/git-credentials` of your config folder, that only you can read. Without a terminal, as when an agent runs it, it uses what was saved, or fails and says so.

In the app's shell, `git` is short for `fullstacked git`. The shell signs in its own way, GitHub's device flow included, and `git config` has no `--global` there.

## Packages and scripts: fullstacked npm

```bash
fullstacked npm install
fullstacked npm start
```

`fullstacked npm` is the core's [packages](api/packages.md) behind npm's own commands, for a computer without Node.js nor npm: `install`, `ci`, `uninstall`, `audit`, `init`, `run`, `start`, `test` and `exec`. Installing runs no script of the packages (`postinstall`).

Scripts run in the computer's shell, with the commands of the installed packages. `fullstacked` is the CLI that runs them, and `node`, `npm` and `npx` are the computer's when it has them, else the CLI's.

`npx fullstacked` is deprecated: FullStacked is no longer published on npm, so `npx` can run an old version. Write `fullstacked` in the scripts, which is always the CLI that runs them. `fullstacked npm run` still runs the old ones, with a warning.

In the app's shell, `npm` is short for `fullstacked npm`: the scripts run in that shell, with its own commands.

`fullstacked git` and `fullstacked npm` work from any folder. On Windows, their paths are on the current drive.

## Coding agents: fullstacked agent

_In development._ `fullstacked agent` runs coding agents (Claude Code, Codex, Antigravity, OpenCode…) on a computer, with your own subscriptions, and reaches them from any other FullStacked: another terminal, or the shell of the app.

On the computer the agents run on:

```bash
fullstacked agent setup
fullstacked agent serve
```

`setup` names the agent, picks its projects folder, and signs in the harnesses it finds. Install at least one from its provider, nothing else is needed: `setup` shows each provider's page, and fetches the small adapter Claude Code and Codex need to work with FullStacked. `serve` runs the agent at `http://localhost:9000` (or the next free port) until you stop it.

The harnesses find this very `fullstacked` first, with its `git`, `npm` and `tsc`: the computer needs none of them. [A container](docker.md) can be that computer.

From another terminal, or the app's shell:

```bash
fullstacked agent connect
```

It lists the conversations and starts or resumes one. Leaving with `/quit` doesn't stop the agent: `connect` comes back to the conversation. In the shell, `agent connect` does the same.

| Command           | Effect                                                                                                         |
| ----------------- | -------------------------------------------------------------------------------------------------------------- |
| `setup`           | Name the agent, pick its projects folder and default harness. `--name`, `--folder` and `--with` answer for you |
| `serve [folder]`  | Run the agent. `--port`, `--name`, `--host <address>`, `--plugin <file>`                                       |
| `list`            | The harnesses of this computer and their state                                                                 |
| `login <harness>` | Sign a harness in                                                                                              |
| `connect [url]`   | Talk with an agent: this computer's without a URL                                                              |
| `threads [url]`   | List an agent's conversations                                                                                  |

`connect` takes `--with <harness>` and `--project <project>` for a new conversation, `--thread <id>` for an earlier one, and `-p "<prompt>"` to send one prompt, print the answer and exit (with 1 if the turn failed).

To give the agent a file (an image, a video, a PDF, a spreadsheet...), type `/file <file>` before your message, or add `--file <file>` next to `-p`, once for each file. Dropping a file in the terminal types its path. In the app's shell, the file must be in the shell's folder. A file can have 200 MB. It is copied to the agent's computer, outside of the project, and the agent opens it with its own tools: what it can read depends on the harness and its model.

In the app's shell, `/logs <id>` gives it what a project running there logged, with the id that `ps` prints: its last logs go with your next message, as a file.

### From another computer

The agent server has **no login**, and agents start with full permission. It answers on its own computer only, unless you give an address to listen on:

```bash
fullstacked agent serve --host 0.0.0.0 --plugin secure.ts
```

Without a plugin, whoever reaches that address can do anything on the computer: only do it on a network you trust. A plugin decides who connects, and to what:

```ts
import type { AgentPlugin } from "fullstacked/agent";

const plugin: AgentPlugin<{ name: string }> = {
    // the request's url, headers and address; nothing refuses it
    authorize({ url }) {
        const token = new URL(url, "http://agent").searchParams.get("token");
        return token === process.env.AGENT_TOKEN ? { name: "me" } : null;
    },
    // optional: what is left out is allowed
    scope: () => ({ projects: ["my-app"] })
};

export default plugin;
```

```bash
fullstacked agent connect "http://192.168.1.20:9000/?token=…"
```

The plugin's file must be in the folder the command runs from. The connection isn't encrypted: across networks, put it behind a tunnel or a TLS proxy. See [Architecture: agents](architecture.md#agents) for how it works.

## From code

The CLI is the [`fullstacked`](api/fullstacked.md) module's `execute`. The app's shell runs the same command, with the same flags, inside the app.
