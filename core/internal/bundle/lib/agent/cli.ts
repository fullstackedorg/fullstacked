import {
    connect,
    discover,
    harnesses,
    login,
    prepare,
    saveSettings,
    serve,
    settings,
    status,
    type AgentConnection,
    type AgentPlugin,
    type HarnessInfo,
    type ThreadInfo
} from "./index.ts";
import {
    choose,
    cyan,
    gray,
    green,
    readLine,
    red,
    terminalOf,
    yellow,
    type Choice,
    type Terminal
} from "./terminal.ts";
import { View } from "./view.ts";
import contexts from "../contexts/index.ts";
import fs from "../fs/index.ts";
import { messageOf } from "../fullstacked/command.ts";
import type { Computer } from "../fullstacked/command.ts";
import os from "../os/index.ts";

// `fullstacked agent`: the same commands in the CLI and in the apps' shell
// (docs/architecture.md#agents). An app has no agent of its own: it connects
// to one.

const HELP = `Usage: fullstacked agent <command>

Coding agents (Claude Code, Codex, Antigravity, OpenCode...) with your own
subscriptions, on a computer that runs the FullStacked CLI, reached from there
or from any other device.

On the agent's computer:
  setup                 name it, pick its projects folder, sign its harnesses in
  serve [folder]        run it, until Ctrl+C
  list                  its harnesses and their state
  login <harness>       sign one in

From anywhere:
  connect [url]         talk with an agent: this computer's without a url
  threads [url]         its conversations

Options of setup (each one is asked otherwise):
  --name <name>         the agent's name
  --folder <folder>     its projects folder, created if needed
  --with <harness>      the harness a new conversation takes

Options of serve:
  --name <name>         a name for this run
  --host <address>      an address to listen on, 0.0.0.0 for all of them
                        (only this computer reaches it otherwise)
  --port <port>         the first port tried, 9000 by default
  --plugin <file>       a script that decides who connects, in the folder this
                        runs from

Options of connect:
  --with <harness>      a new conversation with this harness
  --project <project>   a new conversation in this project of the agent
  --thread <id>         an earlier conversation
  -p <prompt>           one prompt, then exit
  --file <file>         a file to send with -p, one option for each

In a conversation: /file <file> attaches a file to your next message (drop it
in the terminal for its path), /logs <id> attaches what a project logged that
runs in this shell (ps lists them), /mode [mode] lists or switches the modes,
/quit leaves it (the agent goes on, connect comes back to it). Ctrl+C ends the
agent's turn.`;

export type AgentOptions = {
    stdio?: any[];
    /** the command is cancelled (Ctrl+C in a shell) */
    signal?: AbortSignal;
    /** the CLI's own: an app serves no agent */
    computer?: Computer;
    /** bundles and imports a plugin's file */
    load: (file: string) => Promise<any>;
};

type Context = {
    terminal: Terminal;
    positionals: string[];
    flags: Record<string, string>;
    /** --file, each one */
    files: string[];
    options: AgentOptions;
};

/** Runs `fullstacked agent <args>`: its exit code. */
export async function agentCommand(
    args: string[],
    options: AgentOptions
): Promise<number> {
    const terminal = terminalOf(options.stdio);
    const print = (text: string) => terminal.write(text + "\n");
    try {
        const { positionals, flags, files } = parse(args);
        const name = positionals.shift() ?? "help";
        if (name === "help" || "help" in flags) {
            print(HELP);
            return 0;
        }
        const command = commands[name];
        if (!command) {
            throw new Error(
                `no command ${name}: fullstacked agent help lists them`
            );
        }
        return await command({ terminal, positionals, flags, files, options });
    } catch (e: any) {
        print(red(e?.message ?? String(e)));
        return 1;
    } finally {
        terminal.release();
    }
}

const commands: Record<string, (context: Context) => Promise<number>> = {
    setup: runSetup,
    serve: runServe,
    list: runList,
    login: runLogin,
    connect: runConnect,
    threads: runThreads
};

const VALUE_FLAGS = [
    "name",
    "folder",
    "with",
    "host",
    "port",
    "plugin",
    "project",
    "thread",
    "p",
    "file"
];

function parse(args: string[]) {
    const positionals: string[] = [];
    const flags: Record<string, string> = {};
    const files: string[] = [];
    for (let i = 0; i < args.length; i++) {
        const flag = /^--?([a-z]+)(?:=([\s\S]*))?$/.exec(args[i]);
        if (!flag) {
            positionals.push(args[i]);
            continue;
        }
        const [, name, value] = flag;
        if (name === "h" || name === "help") {
            flags.help = "";
        } else if (!VALUE_FLAGS.includes(name)) {
            throw new Error(`unknown option ${args[i]}`);
        } else {
            const given = value ?? args[++i];
            if (given === undefined) {
                throw new Error(`${args[i - 1]} needs a value`);
            }
            if (name === "file") files.push(given);
            else flags[name] = given;
        }
    }
    return { positionals, flags, files };
}

// The harnesses, or why there are none here
async function localHarnesses(): Promise<HarnessInfo[]> {
    try {
        return await harnesses();
    } catch (e: any) {
        if (!String(e?.message).includes("can't run on this device")) throw e;
        throw new Error(
            "Agents run in the FullStacked CLI on a computer, not here. Reach one with `fullstacked agent connect <url>`"
        );
    }
}

type Found = { harness: HarnessInfo; signedIn: boolean };

// lists the harnesses, and fetches what an installed one still needs
async function look(terminal: Terminal): Promise<Found[]> {
    const all = await localHarnesses();
    const { harness: preferred } = await settings();
    const states = await Promise.all(all.map((h) => stateOf(terminal, h)));

    const found: Found[] = [];
    all.forEach((h, i) => {
        const { problem, signedIn } = states[i];
        const name = `${h.name.padEnd(14)} ${gray(h.id.padEnd(12))}`;
        if (!h.installed) {
            terminal.write(
                `  ${gray("·")} ${name} ${gray("not installed: " + h.install)}\n`
            );
            return;
        }
        if (problem) {
            terminal.write(`  ${red("✗")} ${name} ${red(problem)}\n`);
            return;
        }
        const state = signedIn ? green("ready") : yellow("not signed in");
        const mark = h.id === preferred ? cyan("  default") : "";
        terminal.write(
            `  ${signedIn ? green("✓") : yellow("!")} ${name} ${state}${mark}\n`
        );
        found.push({ harness: h, signedIn });
    });
    return found;
}

async function stateOf(
    terminal: Terminal,
    h: HarnessInfo
): Promise<{ problem?: string; signedIn?: boolean }> {
    if (!h.installed) return {};
    if (h.needs) {
        return {
            problem: `version ${h.version} is too old: update it to ${h.needs} or newer`
        };
    }
    try {
        if (!h.prepared) {
            terminal.write(gray(`  Fetching the adapter of ${h.name}…\n`));
            await prepare(h.id);
        }
        // one that can't tell is taken as signed in
        return { signedIn: (await status(h.id)).signedIn !== false };
    } catch (e: any) {
        return { problem: e?.message ?? String(e) };
    }
}

async function runList({ terminal }: Context) {
    await look(terminal);
    return 0;
}

async function runSetup({ terminal, flags, options }: Context) {
    const print = (text: string) => terminal.write(text + "\n");
    await localHarnesses();
    const current = await settings();

    // a flag, or what the user types, or what it was
    const value = async (flag: string, question: string, initial: string) => {
        if (flag in flags) return flags[flag];
        if (!terminal.interactive) return initial;
        const typed = await readLine(terminal, cyan(`${question}: `), {
            initial,
            signal: options.signal
        });
        if (typeof typed !== "string") throw new Error("nothing was changed");
        return typed.trim() || initial;
    };
    const pick = async (choices: Choice[], selected = 0) => {
        const picked = await choose(terminal, choices, {
            selected,
            signal: options.signal
        });
        if (typeof picked !== "number") throw new Error("nothing was changed");
        return picked;
    };
    const name = await value("name", "Name of this agent", current.name);
    const folder = await value("folder", "Its projects folder", current.folder);

    print("\nHarnesses on this computer:");
    const found = await look(terminal);
    for (const f of found) {
        if (f.signedIn || !terminal.interactive) continue;
        print(`\nSign in to ${f.harness.name}?`);
        if ((await pick([{ label: "Yes" }, { label: "Later" }])) === 0) {
            f.signedIn = await signIn(terminal, f.harness, options.signal);
        }
    }

    const ready = found.filter((f) => f.signedIn).map((f) => f.harness);
    let harness = flags.with ?? current.harness;
    if (flags.with && !ready.some((h) => h.id === flags.with)) {
        print(yellow(`\n${flags.with} isn't ready on this computer yet`));
    }
    if (!flags.with && ready.length > 0) {
        const selected = ready.findIndex((h) => h.id === harness);
        harness = ready[Math.max(selected, 0)].id;
        if (ready.length > 1 && terminal.interactive) {
            print("\nNew conversations take:");
            const picked = await pick(
                ready.map((h) => ({ label: h.name, hint: h.subscription })),
                selected
            );
            harness = ready[picked].id;
        }
    }

    await saveSettings({ name, folder, harness });
    print(green(`\n${name} is set up`) + `, projects in ${folder}`);
    if (ready.length === 0) {
        print(
            "No harness is ready: install one as shown above, then run `fullstacked agent setup` again."
        );
        return 1;
    }
    print("Run it with `fullstacked agent serve`.");
    return 0;
}

async function runLogin({ terminal, positionals, options }: Context) {
    const [id] = positionals;
    const all = await localHarnesses();
    const harness = all.find((h) => h.id === id);
    if (!harness) {
        const ids = all.map((h) => h.id).join(", ");
        throw new Error(
            id ? `no harness ${id}: one of ${ids}` : `which one? ${ids}`
        );
    }
    if (!harness.installed) {
        throw new Error(`${harness.name} isn't installed: ${harness.install}`);
    }
    return (await signIn(terminal, harness, options.signal)) ? 0 : 1;
}

// signs a harness in with a subscription, through its own sign-in
async function signIn(
    terminal: Terminal,
    harness: HarnessInfo,
    signal?: AbortSignal
): Promise<boolean> {
    const print = (text: string) => terminal.write(text + "\n");
    const { methods } = await status(harness.id);
    if (methods.length === 0) {
        print(yellow(`${harness.name} has no sign-in to run from here`));
        return false;
    }
    let method = methods[0];
    if (methods.length > 1 && terminal.interactive) {
        print(`Sign in to ${harness.name} with:`);
        const picked = await choose(
            terminal,
            methods.map((m) => ({ label: m.name, hint: m.description })),
            { signal }
        );
        if (typeof picked !== "number") return false;
        method = methods[picked];
    }

    print(`Signing in to ${harness.name}…`);
    const emitter = await login(harness.id, method.id);
    const { duplex } = emitter;
    let failure = "";
    emitter.on("output", (text) => terminal.write(text));
    emitter.on("done", (error) => (failure = error));
    const stop = () => {
        failure = "cancelled";
        duplex.end();
    };
    signal?.addEventListener("abort", stop);
    if (terminal.interactive) {
        // what is typed goes to the sign-in: a code to paste
        terminal.capture((data) => {
            if (data === "\x03") return stop();
            const text = data.replace(/\r\n?/g, "\n");
            terminal.write(text);
            duplex.write(text);
        });
    }
    try {
        await duplex.promise();
    } catch (e: any) {
        failure ||= e?.message ?? String(e);
    } finally {
        terminal.release();
        signal?.removeEventListener("abort", stop);
    }
    print(
        failure
            ? red(`Not signed in: ${failure}`)
            : green(`Signed in to ${harness.name}`)
    );
    return !failure;
}

const LOOPBACK = /^(localhost|127(\.\d+){3}|::1)$/;

async function runServe({ terminal, positionals, flags, options }: Context) {
    const print = (text: string) => terminal.write(text + "\n");
    const ready = (await localHarnesses()).filter((h) => h.installed);
    const { host, name } = flags;
    const port = "port" in flags ? Number(flags.port) : undefined;
    if (port !== undefined && !(port > 0 && port < 65536)) {
        throw new Error(`${flags.port} is not a port`);
    }
    let plugin: AgentPlugin | undefined;
    if (flags.plugin) {
        const module = await options.load(flags.plugin);
        plugin = module?.default;
        if (!plugin?.authorize && !plugin?.scope && !plugin?.expose) {
            throw new Error(
                `${flags.plugin} is no agent plugin: its default export has none of authorize, scope and expose`
            );
        }
    }

    const server = await serve({
        folder: positionals[0],
        name,
        host,
        port,
        plugin,
        onLog: (line) =>
            print(`${gray(new Date().toLocaleTimeString())} ${line}`)
    });
    print(`${green(server.name)}, projects in ${server.folder}`);
    print(
        ready.length > 0
            ? `Harnesses: ${ready.map((h) => h.name).join(", ")}`
            : yellow("No harness is installed: run `fullstacked agent setup`")
    );
    print(`Listening at ${cyan(server.url)}`);
    const urls = server.addresses?.length ? server.addresses : [];
    for (const url of urls) print(`             ${cyan(url)}`);
    if (host && !LOOPBACK.test(host) && !plugin?.authorize) {
        print(
            yellow(
                "Whoever reaches this address can have the agents do anything on this computer: there is no login. Keep it to a network you trust, or decide who connects with --plugin."
            )
        );
    }
    print(
        gray(
            "Talk with it from another terminal or the FullStacked app's shell: " +
                `fullstacked agent connect${flags.port || urls.length ? " " + (urls[0] ?? server.url) : ""}`
        )
    );
    print(gray("Ctrl+C stops it, with its agents. Conversations are kept."));

    options.signal?.addEventListener("abort", () => server.close());
    await server.closed;
    return 0;
}

async function reach({ terminal, positionals, options }: Context) {
    let [url] = positionals;
    if (!url) {
        const found = await discover();
        if (found.length === 0) {
            throw new Error(
                "no agent runs on this computer: start one with `fullstacked agent serve`, or give the url of another computer's"
            );
        }
        let picked: number | null | undefined = 0;
        if (found.length > 1) {
            if (!terminal.interactive) {
                const urls = found.map((f) => `${f.url} (${f.name})`);
                throw new Error(`which one? ${urls.join(", ")}`);
            }
            picked = await choose(
                terminal,
                found.map((f) => ({ label: f.name, hint: f.url })),
                { signal: options.signal }
            );
        }
        if (typeof picked !== "number") return null;
        url = found[picked].url;
    }
    return connect(url);
}

async function runThreads(context: Context) {
    const agent = await reach(context);
    if (!agent) return 1;
    try {
        const threads = await agent.threads();
        for (const t of threads) {
            context.terminal.write(
                `${t.id}  ${t.title || "(no prompt yet)"}  ${gray(describe(t))}\n`
            );
        }
        if (threads.length === 0)
            context.terminal.write("no conversation yet\n");
        return 0;
    } finally {
        agent.close();
    }
}

function describe(t: ThreadInfo) {
    const where = t.project ? ` in ${t.project}` : "";
    const state =
        t.state === "working" || t.state === "waiting" ? `, ${t.state}` : "";
    return `${t.harness}${where}, ${ago(t.updatedAt)}${state}`;
}

function ago(date: number) {
    const minutes = Math.floor((Date.now() - date) / 60_000);
    if (minutes < 1) return "just now";
    if (minutes < 60) return `${minutes} min ago`;
    const hours = Math.floor(minutes / 60);
    if (hours < 24) return `${hours} h ago`;
    return `${Math.floor(hours / 24)} d ago`;
}

async function runConnect(context: Context) {
    const { flags, files } = context;
    if (files.length > 0 && flags.p === undefined) {
        throw new Error("--file goes with -p; in a conversation, use /file");
    }
    const agent = await reach(context);
    if (!agent) return 1;
    try {
        const thread = await pickThread(agent, context);
        if (!thread) return 1;
        return await converse(agent, thread, context);
    } finally {
        agent.close();
    }
}

// the conversation the flags name, or one the user picks
async function pickThread(
    agent: AgentConnection,
    { terminal, flags, options }: Context
): Promise<ThreadInfo | null> {
    const { signal } = options;
    const threads = await agent.threads();
    if (flags.thread) {
        const thread = threads.find((t) => t.id === flags.thread);
        if (!thread) throw new Error(`no conversation ${flags.thread}`);
        return thread;
    }

    const asks = terminal.interactive && flags.p === undefined;
    const isNew = "with" in flags || "project" in flags;
    if (asks && !isNew && threads.length > 0) {
        const recent = threads.slice(0, 8);
        const picked = await choose(
            terminal,
            [
                { label: "New conversation" },
                ...recent.map((t) => ({
                    label: t.title || "(no prompt yet)",
                    hint: describe(t)
                }))
            ],
            { signal }
        );
        if (typeof picked !== "number") return null;
        if (picked > 0) return recent[picked - 1];
    }

    let harness = flags.with ?? agent.agent.harness;
    if (!flags.with) {
        const available = await agent.harnesses();
        if (available.length === 0) {
            throw new Error(
                `${agent.agent.name} has no harness: run \`fullstacked agent setup\` on its computer`
            );
        }
        const selected = available.findIndex((h) => h.id === harness);
        harness = available[Math.max(selected, 0)].id;
        if (asks && available.length > 1) {
            terminal.write("With:\n");
            const picked = await choose(
                terminal,
                available.map((h) => ({ label: h.name })),
                { signal, selected }
            );
            if (typeof picked !== "number") return null;
            harness = available[picked].id;
        }
    }

    let project = flags.project ?? "";
    if (asks && flags.project === undefined) {
        const projects = await agent.projects();
        if (projects.length > 0) {
            terminal.write("In:\n");
            const picked = await choose(
                terminal,
                [
                    { label: "All projects", hint: "the agent's folder" },
                    ...projects.map((label) => ({ label }))
                ],
                { signal }
            );
            if (typeof picked !== "number") return null;
            if (picked > 0) project = projects[picked - 1];
        }
    }
    if (terminal.interactive) terminal.write(gray(`Starting ${harness}…\n`));
    return agent.start(harness, project);
}

/**
 * A conversation: the agent's words stream in, its tool calls take a line
 * each, its questions are asked. Leaving it doesn't stop the agent.
 */
async function converse(
    agent: AgentConnection,
    thread: ThreadInfo,
    { terminal, flags, files, options }: Context
): Promise<number> {
    const { signal } = options;
    const once: string | undefined = flags.p;
    const view = new View(terminal, agent, thread.id, once !== undefined);
    agent.onState = (state, reason) => view.onState(state, reason);
    let left = !!signal?.aborted;
    const leave = () => {
        left = true;
        view.stop();
    };
    signal?.addEventListener("abort", leave);

    if (terminal.interactive) {
        const where = thread.project ? ` in ${thread.project}` : "";
        view.line(
            gray(
                `${thread.harness} on ${agent.agent.name}${where}. /quit leaves, the agent goes on.`
            )
        );
    }
    await agent.follow(thread.id, view);

    const history: string[] = [];
    let draft = "";
    // the prompt of -p was sent
    let sent = false;

    // the files of the next message, on the agent's computer already
    let attached: string[] = [];
    const attach = async (typed: string, read = readAttached) => {
        try {
            const file = await read(typed, options.computer);
            attached.push(await upload(agent, thread.id, file, terminal));
            if (once === undefined) {
                view.line(gray(`${file.name} goes with your next message`));
            }
            return true;
        } catch (e: any) {
            view.line(red(messageOf(e)));
            return false;
        }
    };

    const send = async (text: string) => {
        view.sending(text);
        try {
            const started = view.change();
            await agent.prompt(thread.id, text, attached);
            attached = [];
            if (!view.working) await started;
        } catch (e: any) {
            view.sending(null);
            view.line(red(e.message));
            return false;
        }
        return true;
    };

    while (!left) {
        if (view.closed) throw new Error(view.closed);

        if (view.loading) {
            await view.change();
            continue;
        }

        if (view.request) {
            await view.ask(view.request);
            continue;
        }

        if (view.working) {
            const change = view.change();
            let interrupts = 0;
            if (terminal.interactive) {
                terminal.capture((data) => {
                    if (data !== "\x03") return;
                    // a harness that doesn't stop: the second one leaves
                    if (++interrupts > 1) {
                        leave();
                        return;
                    }
                    view.line(gray("^C"));
                    agent.cancel(thread.id).catch(() => {});
                });
            }
            await change;
            terminal.release();
            continue;
        }

        if (once !== undefined) {
            if (sent) return view.failed ? 1 : 0;
            for (const file of files) if (!(await attach(file))) return 1;
            if (!(await send(once))) return 1;
            sent = true;
            continue;
        }

        // another client can prompt meanwhile, or the connection end
        const changed = new AbortController();
        view.change().then(() => changed.abort());
        const typed = await readLine(terminal, cyan("› "), {
            initial: draft,
            history,
            signal: changed.signal,
            onAbort: (text) => (draft = text)
        });
        if (typed === undefined) continue;
        if (typed === null) return 0;
        draft = "";
        const text = typed.trim();
        if (!text) continue;
        history.push(text);

        if (text === "/quit" || text === "/exit") return 0;
        if (/^\/file(\s|$)/.test(text)) {
            const file = text.slice(5).trim();
            if (file) await attach(file);
            else view.line("which one? /file <file>");
            continue;
        }
        if (/^\/logs(\s|$)/.test(text)) {
            await attach(text.slice(5).trim(), readLogs);
            continue;
        }
        if (/^\/mode(\s|$)/.test(text)) {
            await switchMode(agent, thread.id, view, text.split(/\s+/)[1]);
            continue;
        }
        if (!(await send(text))) draft = text;
    }
    return 0;
}

type LocalFile = { name: string; data: Uint8Array };

/** A file as typed, or as a terminal writes the path of one dropped in it. */
async function readAttached(
    typed: string,
    computer: Computer | undefined
): Promise<LocalFile> {
    const quoted = /^(["'])(.*)\1$/.exec(typed);
    let file = quoted ? quoted[2] : typed;
    // "My\ photo.png", but not C:\Users
    if (!quoted && os.platform() !== "win32") {
        file = file.replace(/\\(.)/g, "$1");
    }
    try {
        // an app's shell reads what is in its folder
        const data = await (computer?.read(file) ?? fs.promises.readFile(file));
        return { name: file.split(/[\\/]/).pop(), data };
    } catch {
        throw new Error(`${file} can't be read`);
    }
}

/** What a running project logged, as a file. */
async function readLogs(typed: string): Promise<LocalFile> {
    if (!/^\d+$/.test(typed)) throw new Error("which one? /logs <id>");
    const { id, directory, logs } = await contexts.get(Number(typed));
    const entries = await contexts.logs(id);
    if (!entries.length) {
        throw new Error(
            logs
                ? `${id} logged nothing yet`
                : `The logs of ${id} are kept from now on: try again after the problem`
        );
    }
    const name = directory.split("/").pop() || "project";
    return {
        name: `${name} logs.txt`,
        data: new TextEncoder().encode(
            entries.map((entry) => contexts.formatLog(entry)).join("\n") + "\n"
        )
    };
}

/** Sends it to the agent's computer: its id there. */
function upload(
    agent: AgentConnection,
    thread: string,
    { name, data }: LocalFile,
    terminal: Terminal
) {
    const size = data.byteLength;
    let shown = 0;
    return agent.attach(thread, name, data, (sent) => {
        const percent = Math.floor((sent / size) * 100);
        // every quarter of a large one
        if (size < 8 << 20 || !terminal.interactive || percent < shown + 25) {
            return;
        }
        shown = percent;
        if (percent < 100) terminal.write(gray(`  ${name}: ${percent}%\n`));
    });
}

async function switchMode(
    agent: AgentConnection,
    thread: string,
    view: View,
    mode: string | undefined
) {
    if (!mode) {
        for (const m of view.modes) {
            const mark = m.id === view.mode ? green("✓") : " ";
            view.line(`${mark} ${m.id}  ${gray(m.name)}`);
        }
        if (view.modes.length === 0) view.line("this harness has no modes");
        return;
    }
    try {
        await agent.setMode(thread, mode);
        view.mode = mode;
        view.line(gray(`mode ${mode}`));
    } catch (e: any) {
        view.line(red(e.message));
    }
}
