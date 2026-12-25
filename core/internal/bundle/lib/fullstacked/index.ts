import "../bridge/index.ts";
import { Pins } from "../@types/index.ts";
import { Resolve as PinsResolve, type Resolved } from "../@types/pins.ts";
import { parseOpenLink } from "../pin/link.ts";
import { resume } from "../pin/index.ts";
import { bundle, bundleFile, prepare } from "../bundle/index.ts";
import run from "../run/index.ts";
import contexts from "../contexts/index.ts";
import plugin, { PluginBundleError } from "../plugin/index.ts";
import packages from "../packages/index.ts";
import path from "../path/index.ts";
import fs from "../fs/index.ts";
import { versions } from "../process/index.ts";
import os from "../os/index.ts";
import {
    getActiveInterfaces,
    waitForInterfaces
} from "../readline/interface.ts";
import WebSocketCore from "../websocket/index.ts";
import { agentCommand } from "../agent/cli.ts";
import { tscCommand } from "../typescript/cli.ts";
import { gitCommand } from "../git/cli.ts";
import { npmCommand } from "../packages/cli.ts";
import type { Computer, Scripts } from "./command.ts";
import { execCommand, type Script } from "./exec.ts";
import { findTarget } from "./target.ts";

export interface ExecuteOptions {
    stdio?: any[];
    // the script owns the process (the CLI's fullstacked --file): it runs on
    // after its module settled (timers, sockets) and keeps the globals it
    // ran with (the core's WebSocket, window...). Otherwise they are
    // restored once its module settled, for the next command.
    keepGlobals?: boolean;
    /** a script starts: it may run on once `execute` resolved */
    onScript?: () => void;
    // cancels the command (fullstacked agent, fullstacked tsc)
    signal?: AbortSignal;
    /** the CLI's: an app's shell has none */
    computer?: Computer;
    /** what runs package.json's scripts for `npm run`: an app's shell */
    scripts?: Scripts;
}

function createConsoleStream(consoleFn: (...args: any[]) => void) {
    let buffer = "";
    return {
        write(chunk: string | Uint8Array) {
            const str =
                typeof chunk === "string"
                    ? chunk
                    : new TextDecoder().decode(chunk);
            buffer += str;
            const lines = buffer.split("\n");
            buffer = lines.pop() || "";
            for (const line of lines) {
                consoleFn(line);
            }
        },
        writeln(msg: string) {
            if (buffer) {
                consoleFn(buffer + msg);
                buffer = "";
            } else {
                consoleFn(msg);
            }
        }
    };
}

function getWriter(stream: any) {
    if (!stream) return (msg: string) => console.log(msg);
    if (typeof stream.writeln === "function") {
        return (msg: string) => stream.writeln(msg);
    }
    if (typeof stream.write === "function") {
        return (msg: string) =>
            stream.write(
                typeof msg === "string" && !msg.endsWith("\n")
                    ? msg + "\n"
                    : msg
            );
    }
    return (msg: string) => console.log(msg);
}

function formatMessage(msg: any, isWarning = false): string {
    const color = isWarning ? "\x1b[33m" : "\x1b[31m";
    const label = isWarning ? "WARNING" : "ERROR";

    if (typeof msg === "string") {
        return `${color}${msg}\x1b[0m\n`;
    }

    const text = msg.Text || msg.text;
    if (text) {
        let out = `\x1b[1m${color}[${label}]\x1b[0m \x1b[1m${text}\x1b[0m`;

        const loc = msg.Location || msg.location;
        if (loc) {
            const file = loc.File || loc.file;
            const line = loc.Line || loc.line;
            const col = loc.Column || loc.column;
            if (file) {
                out += `\n  \x1b[90mat ${file}${line !== undefined ? `:${line}` : ""}${col !== undefined ? `:${col}` : ""}\x1b[0m`;
            }
            const lineText = loc.LineText || loc.lineText;
            if (lineText) {
                out += `\n    ${lineText}`;
                if (typeof col === "number" && col > 0) {
                    out += `\n    ${" ".repeat(col - 1)}\x1b[32m^\x1b[0m`;
                }
            }
        }

        const notes = msg.Notes || msg.notes;
        if (Array.isArray(notes)) {
            notes.forEach((note: any) => {
                const noteText = note.Text || note.text;
                if (noteText) {
                    out += `\n  \x1b[36mNote:\x1b[0m ${noteText}`;
                }
            });
        }
        return out + "\n";
    }
    return JSON.stringify(msg, null, 2) + "\n";
}

function findArgValues(aliases: string[], args: string[]): string[] {
    const values: string[] = [];
    for (let i = 0; i < args.length; i++) {
        const arg = args[i];
        if (aliases.includes(arg)) {
            const next = args[i + 1];
            if (next !== undefined && !next.startsWith("-")) {
                values.push(next);
                i++;
            } else {
                values.push("");
            }
        } else {
            for (const alias of aliases) {
                if (arg.startsWith(alias + "=")) {
                    values.push(arg.slice(alias.length + 1));
                    break;
                }
            }
        }
    }
    return values;
}

function hasArgFlag(aliases: string[], args: string[]): boolean {
    for (const arg of args) {
        if (aliases.includes(arg)) return true;
        for (const alias of aliases) {
            if (arg.startsWith(alias + "=")) return true;
        }
    }
    return false;
}

function parseEnv(src: string): Record<string, string> {
    const obj: Record<string, string> = {};
    const text = src.replace(/\r\n?/gm, "\n");
    const lineRegex =
        /(?:^|^)\s*(?:export\s+)?([\w.-]+)(?:\s*=\s*?|:\s+?)(\s*'(?:\\'|[^'])*'|\s*"(?:\\"|[^"])*"|\s*`(?:\\`|[^`])*`|[^#\r\n]+)?\s*(?:#.*)?(?:$|$)/gm;
    let match: RegExpExecArray | null;
    while ((match = lineRegex.exec(text)) !== null) {
        const key = match[1];
        let val = (match[2] || "").trim();
        const firstChar = val[0];
        val = val.replace(/^(['"`])([\s\S]*)\1$/gm, "$2");
        if (firstChar === '"') {
            val = val.replace(/\\n/g, "\n").replace(/\\r/g, "\r");
        }
        obj[key] = val;
    }
    return obj;
}

async function loadEnvFile(envPath: string): Promise<Record<string, string>> {
    try {
        const stats = await fs.promises.stat(envPath);
        if (typeof stats.isDirectory === "function" && stats.isDirectory()) {
            return {};
        }
        const content = await fs.promises.readFile(envPath, {
            encoding: "utf-8"
        });
        return parseEnv(
            typeof content === "string"
                ? content
                : new TextDecoder().decode(content)
        );
    } catch {
        return {};
    }
}

interface BundleImportResult {
    module: any;
    outputFile: string;
    cleanup: () => Promise<void>;
}

// a file, or a package (a plugin) resolved from startDir
async function resolveFile(
    file: string,
    startDir: string,
    writeErr: (msg: any) => void
): Promise<string | null> {
    if (!file || file.trim() === "") {
        writeErr(formatMessage("Error: no file specified.", false));
        return null;
    }

    let resolvedPath: string;
    try {
        resolvedPath = await packages.resolve(file, startDir);
    } catch {
        resolvedPath = file;
    }

    const targetFilePath = path.resolve(resolvedPath);
    try {
        await fs.promises.stat(targetFilePath);
    } catch {
        writeErr(formatMessage(`Error: file not found: ${file}`, false));
        return null;
    }
    return targetFilePath;
}

async function bundleAndImportFile(
    { file, contents, args }: Script,
    writeErr: (msg: any) => void
): Promise<BundleImportResult | null> {
    // in memory unless the host can't import it from there (Node without
    // module.registerHooks, see platform/node/src/index.ts): nothing is
    // written next to the script
    const inMemory =
        typeof document !== "undefined" ||
        !!globalThis.fullstacked?.memoryImports;
    if (contents !== undefined && !inMemory) {
        writeErr(formatMessage("A downloaded script needs Node.js 22.15"));
        return null;
    }
    const result = await bundleFile(file, { inMemory, contents });
    if (result.Errors?.length > 0) {
        result.Errors.forEach((e: any) => writeErr(formatMessage(e, false)));
        return null;
    }

    const outputFile = result.OutputFiles?.at(0);
    if (!outputFile) {
        writeErr(
            formatMessage(
                `Error: bundling ${file} produced no output files.`,
                false
            )
        );
        return null;
    }

    let absoluteOutputFile = path.resolve(process.cwd(), outputFile);
    if (os.platform() === "win32") {
        // to forward slash
        absoluteOutputFile = absoluteOutputFile.replaceAll("\\", "/");
        // remove drive letter
        absoluteOutputFile =
            absoluteOutputFile.at(1) === ":"
                ? absoluteOutputFile.slice(2)
                : absoluteOutputFile;
    }
    const cleanup = inMemory
        ? async () => {}
        : () => fs.promises.rm(outputFile);

    const searchParams = new URLSearchParams();
    searchParams.set("t", Date.now().toString());
    for (const arg of args) searchParams.append("argv", arg);
    const importUrl = `${absoluteOutputFile}?${searchParams.toString()}`;

    try {
        const module = await import(importUrl);
        return { module, outputFile: absoluteOutputFile, cleanup };
    } catch (e: any) {
        writeErr(formatMessage(e.stack || e.message || String(e), false));
        await cleanup();
        return null;
    }
}

async function loadModule(file: string, writeErr: (msg: any) => void) {
    const found = await resolveFile(file, process.cwd(), writeErr);
    const loaded =
        found &&
        (await bundleAndImportFile({ file: found, args: [] }, writeErr));
    if (!loaded) throw new Error(`${file} can't be loaded`);
    await loaded.cleanup();
    return loaded.module;
}

async function runScript(
    script: Script,
    keepGlobals: boolean,
    writeErr: (msg: any) => void
): Promise<number> {
    const originalWebSocket = globalThis.WebSocket;
    const hasOriginalWindow = "window" in globalThis;
    const hasOriginalBuffer = "Buffer" in globalThis;
    const originalBuffer = globalThis.Buffer;
    const hasOriginalFullstacked = "fullstacked" in globalThis;
    const originalFullstackedWebSocket = globalThis.fullstacked?.WebSocket;

    if (!globalThis.fullstacked) {
        globalThis.fullstacked = {} as any;
    }
    if (originalWebSocket && !globalThis.fullstacked.WebSocket) {
        globalThis.fullstacked.WebSocket = originalWebSocket;
    }
    globalThis.WebSocket = WebSocketCore as any;
    if (!hasOriginalWindow) {
        (globalThis as any).window = globalThis;
    }

    try {
        const res = await bundleAndImportFile(script, writeErr);
        if (!res) return 1;

        try {
            await waitForInterfaces();
        } finally {
            await res.cleanup();
        }
        return 0;
    } finally {
        if (!keepGlobals) restoreGlobals();
    }

    function restoreGlobals() {
        if (originalWebSocket) {
            globalThis.WebSocket = originalWebSocket;
        } else {
            delete (globalThis as any).WebSocket;
        }
        if (!hasOriginalWindow) {
            delete (globalThis as any).window;
        }
        if (!hasOriginalBuffer) {
            delete (globalThis as any).Buffer;
        } else {
            globalThis.Buffer = originalBuffer;
        }
        if (!hasOriginalFullstacked) {
            delete (globalThis as any).fullstacked;
        } else if (originalFullstackedWebSocket) {
            globalThis.fullstacked.WebSocket = originalFullstackedWebSocket;
        } else {
            delete (globalThis as any).fullstacked.WebSocket;
        }
    }
}

// The build plugins of the last transform-mode run: they stay registered
// while it runs, to build again when the page reloads after an edit, until
// the next run replaces them.
let transformPlugins: { unregister: () => Promise<void> }[] = [];

async function runDirectory(
    directory: string,
    pluginsArgs: string[],
    buildOnly: boolean,
    transform: boolean,
    logs: { keep: boolean; file?: string; print: boolean },
    noOpen: boolean,
    env: Record<string, string>,
    safe: boolean,
    deeplink: string | undefined,
    writeOut: (msg: any) => void,
    writeErr: (msg: any) => void
): Promise<number> {
    const targetDirectory = path.resolve(directory);

    // a pin opened while its project runs (-l with the pin's open link, the
    // pinned directory): brought to the front and handed the link, not
    // started a second time
    const pinned = await pinOf(deeplink);
    if (
        pinned?.pin &&
        !buildOnly &&
        pinned.directory &&
        path.resolve(pinned.directory) === targetDirectory
    ) {
        const resumed = await resume(deeplink, targetDirectory);
        if (resumed) {
            writeOut(
                resumed.focused
                    ? "Running already: brought to the front, link handed to it."
                    : "Running already: link handed to it."
            );
            return 0;
        }
    }

    // build plugins run in a worker unless they ask for the page (see
    // plugin.load): their work doesn't stall the page that builds
    const buildPlugins: { unregister: () => Promise<void> }[] = [];

    const cleanupPlugins = async () => {
        for (const bp of buildPlugins) {
            try {
                await bp.unregister();
            } catch {}
        }
    };

    for (const pluginName of pluginsArgs) {
        if (!pluginName) continue;
        const file = await resolveFile(pluginName, targetDirectory, writeErr);
        if (!file) {
            await cleanupPlugins();
            return 1;
        }

        try {
            buildPlugins.push(await plugin.load("build", file));
        } catch (e: any) {
            if (e instanceof PluginBundleError) {
                e.errors.forEach((err) => writeErr(formatMessage(err, false)));
            } else {
                writeErr(
                    formatMessage(
                        `Error loading plugin ${pluginName}: ${e.message}`,
                        false
                    )
                );
            }
            await cleanupPlugins();
            return 1;
        }
    }

    const result = transform
        ? await prepare(targetDirectory)
        : await bundle(targetDirectory, { production: buildOnly });
    if (result.Warnings?.length) {
        result.Warnings.forEach((w: any) => writeErr(formatMessage(w, true)));
    }
    if (result.Errors?.length) {
        result.Errors.forEach((e: any) => writeErr(formatMessage(e)));
        await cleanupPlugins();
        return 1;
    }

    if (buildOnly) {
        writeOut("Build complete.");
        await cleanupPlugins();
        return 0;
    }

    const newCtx = await run({
        directory: targetDirectory,
        env,
        safe,
        mode: transform ? "transform" : undefined,
        logs: logs.file ? { file: logs.file } : logs.keep
    });
    if (logs.print) {
        await contexts.watchLogs(newCtx, (entries) =>
            entries.forEach((entry) => writeOut(contexts.formatLog(entry)))
        );
    }
    if (transform) {
        const previous = transformPlugins;
        transformPlugins = buildPlugins;
        for (const bp of previous) {
            try {
                await bp.unregister();
            } catch {}
        }
    } else {
        await cleanupPlugins();
    }
    if (!noOpen && typeof newCtx === "number") {
        globalThis.fullstacked.open?.(newCtx, pinned?.pin?.key);
    }
    // Like a platform receiving a deeplink: the project has not registered its
    // deeplink plugin yet, so the core keeps the link until it does.
    if (deeplink && typeof newCtx === "number") {
        await plugin.deeplink(deeplink, newCtx);
    }
    return 0;
}

// the pin an open link (-l) runs: resumed when it runs already, and its key
// for the host to give the project's window the pin's name and icon
async function pinOf(deeplink: string | undefined): Promise<Resolved> {
    if (!deeplink || !parseOpenLink(deeplink)) return undefined;
    try {
        return (await globalThis.fullstacked.bridge({
            mod: Pins,
            fn: PinsResolve,
            data: [deeplink]
        })) as Resolved;
    } catch {
        return undefined;
    }
}

export function validateCommand(command: string | string[]): string[] | null {
    let tokens: string[] = [];
    if (typeof command === "string") {
        tokens = command.trim().split(/\s+/).filter(Boolean);
    } else if (Array.isArray(command)) {
        tokens = [...command];
    }

    let fullstackedIndex = -1;
    for (let i = 0; i < tokens.length; i++) {
        const token = tokens[i];
        const base = token.split(/[/\\]/).pop() || token;
        if (token === "fullstacked" || base === "fullstacked") {
            fullstackedIndex = i;
            break;
        }
    }

    if (fullstackedIndex === -1) {
        return null;
    }

    return tokens.slice(fullstackedIndex);
}

export async function execute(
    command: string | string[],
    opts?: ExecuteOptions
): Promise<number> {
    const stdoutStream = opts?.stdio?.at(1) || createConsoleStream(console.log);
    const stderrStream =
        opts?.stdio?.at(2) || createConsoleStream(console.error);

    const writeOut = getWriter(stdoutStream);
    const writeErr = getWriter(stderrStream);

    // 1. Command Sanitization & Validation
    const tokens = validateCommand(command);
    if (!tokens) {
        writeErr(
            formatMessage(
                "Error: 'fullstacked' command not found in input.",
                false
            )
        );
        return 1;
    }

    // `fullstacked ./agent` still names a folder
    if (tokens[1] === "agent") {
        return agentCommand(tokens.slice(2), {
            stdio: opts?.stdio,
            signal: opts?.signal,
            computer: opts?.computer,
            load: (file) => loadModule(file, writeErr)
        });
    }

    if (tokens[1] === "tsc") {
        return tscCommand(tokens.slice(2), {
            stdio: opts?.stdio,
            signal: opts?.signal
        });
    }

    if (tokens[1] === "git" || tokens[1] === "npm") {
        const command = tokens[1] === "git" ? gitCommand : npmCommand;
        return command(tokens.slice(2), {
            stdio: opts?.stdio,
            signal: opts?.signal,
            computer: opts?.computer,
            scripts: opts?.scripts
        });
    }

    const run = async (script: Script, env: Record<string, string> = {}) => {
        const fileEnv = await loadEnvFile(path.resolve(".env"));
        Object.assign(process.env, fileEnv, env);
        opts?.onScript?.();
        return runScript(script, !!opts?.keepGlobals, writeErr);
    };

    if (tokens[1] === "exec") {
        return execCommand(tokens.slice(2), {
            stdio: opts?.stdio,
            signal: opts?.signal,
            run
        });
    }

    const target = await findTarget(tokens.slice(1));
    const args = target.options;

    // 2. Option & Action Parsing
    const showVersion = hasArgFlag(["-v", "--version"], args);
    const showHelp = hasArgFlag(["-h", "--help"], args);

    if (showVersion) {
        const version = versions.fullstacked;
        writeOut(
            `FullStacked v${version.major}.${version.minor}.${version.patch} (build ${version.build}), branch ${version.branch}, hash ${version.hash.slice(0, 8)}`
        );
        return 0;
    }

    if (showHelp) {
        writeOut(`
Usage: 
  fullstacked [options] [directory]
  fullstacked [options] <script> [arguments]
  fullstacked agent         Work with coding agents, on this computer or
                            another one (fullstacked agent help)
  fullstacked tsc           Type-check with TypeScript, with tsc's own options
                            (fullstacked tsc --help)
  fullstacked git           Git, without git installed (fullstacked git help)
  fullstacked npm           Packages and scripts, without npm nor Node.js
                            installed (fullstacked npm help)
  fullstacked exec          Run a script from a URL (fullstacked exec help)
  fullstacked docs [path]   Read a folder's Markdown docs in the browser, or
                            build a site of them (the CLI, not the apps:
                            fullstacked docs --help)

Description:
  This CLI compiles and runs projects designed for the FullStacked runtime.
  Unlike traditional JS/TS projects with separate frontend and backend layers:
  - NodeJS and Browser APIs are available seamlessly within the same files.
  - ES module syntax.
  - TypeScript support.
  - No HTML files.
  - Start with an entrypoint: index.js(x) or index.ts(x).

Options:
  -v, --version Display the current version
  --port        Define the main starting port (defaults to 9000)
  -p, --plugin  Specify a plugin for the build process (can be used multiple times)
  -e, --env     Define environment variables in KEY=VALUE format (can be used multiple times)
  -o, --open    Directly open the browser
  -n, --no-open Don't open a window (Node: serve without opening the browser)
  -b, --build   Only bundle the project, for production (React's production
                build, minified), don't run it afterward
  --transform   Run without bundling first (experimental): each module is transformed
                when the page asks for it, npm dependencies are pre-bundled
                once and cached in node_modules/.fullstacked
  --logs        Print what the project's page logs: its console, uncaught errors
                and failed requests. --logs=<file> also writes them there.
  -f, --file    Run a script file, only: never a command nor a directory. It
                can be a package's too.
  -s, --safe    Skip the initialDirectory config check
  -l, --deeplink Trigger a deeplink (fullstacked://...) in the project once it runs
  -h, --help    Display this help message

Directory:
  The directory to bundle (defaults to ".")

Script:
  A file, with or without its .ts, .tsx or .js: "fullstacked auth" runs auth.ts,
  unless there is a directory named auth. Every argument after it is passed to
  the script as is: put options before it.
        `);
        return 0;
    }

    if (target.kind === "missing") {
        writeErr(formatMessage(`Error: ${target.error}`));
        return 1;
    }

    const buildOnly = hasArgFlag(["-b", "--build"], args);
    const transform = !buildOnly && hasArgFlag(["--transform"], args);
    const keepLogs = !buildOnly && hasArgFlag(["--logs"], args);
    const logs = {
        keep: keepLogs,
        file: args.find((arg) => arg.startsWith("--logs="))?.slice(7),
        // an app's shell goes on to its next command: it has `logs <id>`
        print: keepLogs && !!opts?.computer
    };
    // the CLI serves the page all the same, without the browser: webview.ts
    const noOpen = !opts?.computer && hasArgFlag(["-n", "--no-open"], args);
    const envArgs = findArgValues(["-e", "--env"], args);
    const pluginsArgs = findArgValues(["-p", "--plugin"], args);
    const safe = hasArgFlag(["-s", "--safe"], args);
    const deeplink = findArgValues(["-l", "--deeplink"], args).at(0);

    const cliEnv: Record<string, string> = {};
    for (const val of envArgs) {
        const index = val.indexOf("=");
        if (index !== -1) {
            cliEnv[val.slice(0, index)] = val.slice(index + 1);
        } else if (val) {
            cliEnv[val] = "";
        }
    }

    if (target.kind === "script") {
        if (buildOnly || transform) {
            const option = buildOnly ? "--build" : "--transform";
            writeErr(
                formatMessage(
                    `Error: ${option} is for a project: give its directory`
                )
            );
            return 1;
        }
        return run({ file: target.file, args: target.args }, cliEnv);
    }

    const fileEnv = await loadEnvFile(path.resolve(target.directory, ".env"));
    const env = { ...fileEnv, ...cliEnv };

    return runDirectory(
        target.directory,
        pluginsArgs,
        buildOnly,
        transform,
        logs,
        noOpen,
        env,
        safe,
        deeplink,
        writeOut,
        writeErr
    );
}

export {
    getActiveInterfaces,
    waitForInterfaces
} from "../readline/interface.ts";
export {
    FULLSTACKED_CLOUD_PUBLIC_KEY,
    verifyFullStackedCloudCommand
} from "./signature.ts";

const fullstacked = {
    execute,
    validateCommand,
    getActiveInterfaces,
    waitForInterfaces
};

export default fullstacked;
