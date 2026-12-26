import "../../platform/node/src/index.ts";
import assert from "node:assert";
import child_process, { type ChildProcess } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, suite, test } from "node:test";
import { fileURLToPath } from "node:url";
import { agentCommand } from "../../core/internal/bundle/lib/agent/cli.ts";
import contexts from "../../core/internal/bundle/lib/contexts/index.ts";
import bundler from "../../core/internal/bundle/lib/bundle/index.ts";
import {
    connect,
    type AgentConnection,
    type Event,
    type Followed
} from "../../core/internal/bundle/lib/agent/index.ts";
import {
    choose,
    position,
    readLine,
    type Terminal
} from "../../core/internal/bundle/lib/agent/terminal.ts";
import { createBrowser, launchBrowser } from "../browser.ts";

// The agent server and its clients as the user runs them: CLI processes, and
// the client of fullstacked/agent, with a harness of ours on PATH in place of
// OpenCode. The CLI sees none of this computer's harnesses: neither its PATH
// nor its home.

const root = fs.realpathSync(
    fs.mkdtempSync(path.join(os.tmpdir(), "fullstacked-agent-"))
);
const bin = path.join(root, "bin");
const harness = fileURLToPath(new URL("harness.mjs", import.meta.url));
const cli = fileURLToPath(
    new URL("../../platform/node/index.ts", import.meta.url)
);

fs.mkdirSync(bin);

// a command of the tests: as npm installs them on Windows
function command(name: string, script: string) {
    if (os.platform() === "win32") {
        fs.writeFileSync(
            path.join(bin, name + ".cmd"),
            `@"${process.execPath}" "${script}" %*\r\n`
        );
    } else {
        fs.writeFileSync(
            path.join(bin, name),
            `#!/bin/sh\nexec "${process.execPath}" "${script}" "$@"\n`,
            { mode: 0o755 }
        );
    }
}
command("opencode", harness);

const catalog = JSON.parse(
    fs.readFileSync(
        new URL("../../core/internal/agents/catalog.json", import.meta.url),
        "utf8"
    )
);

const running = new Set<ChildProcess>();

function start(home: string, args: string[]) {
    return run(home, ["agent", ...args]);
}

/** Runs the CLI in a home of its own */
function run(home: string, args: string[], added: Record<string, string> = {}) {
    const own = path.join(root, home);
    const env: Record<string, string> = {
        ...process.env,
        // killed while it writes its coverage, one would fail the report
        NODE_V8_COVERAGE: "",
        FULLSTACKED_AGENT_DIR: path.join(own, "config"),
        HOME: own,
        USERPROFILE: own,
        LOCALAPPDATA: path.join(own, "cache"),
        XDG_CACHE_HOME: path.join(own, "cache"),
        ...added
    };
    const pathKey =
        Object.keys(env).find((k) => k.toUpperCase() === "PATH") ?? "PATH";
    const system =
        os.platform() === "win32"
            ? [path.join(process.env.SystemRoot!, "System32")]
            : ["/usr/bin", "/bin"];
    const programs = home === "no-harness" ? system : [bin, ...system];
    env[pathKey] = programs.join(path.delimiter);
    const child = child_process.spawn(
        process.execPath,
        // the token some start it with, npm start for one
        [cli, "fullstacked", ...args],
        { env, cwd: root, stdio: ["pipe", "pipe", "pipe"] }
    );
    running.add(child);
    let output = "";
    child.stdout.on("data", (chunk) => (output += chunk));
    child.stderr.on("data", (chunk) => (output += chunk));
    const exited = new Promise<number>((resolve) =>
        child.on("close", (code) => {
            running.delete(child);
            resolve(code);
        })
    );
    return { child, exited, output: () => output };
}

// a home's agent takes our harness when none is named: never a real one
// installed on this computer
function useOurHarness(home: string) {
    const config = path.join(root, home, "config");
    fs.mkdirSync(config, { recursive: true });
    fs.writeFileSync(
        path.join(config, "settings.json"),
        JSON.stringify({ harness: "opencode" })
    );
}

/** Runs `fullstacked agent <args>` to its end. */
async function agent(home: string, args: string[], input = "") {
    const command = start(home, args);
    command.child.stdin.end(input);
    const code = await command.exited;
    return { code, output: command.output().replaceAll("\r\n", "\n") };
}

let nextPort = 19300;

async function serveAgent(
    home: string,
    options: { args?: string[]; port?: number } = {}
) {
    const projects = path.join(root, home, "projects");
    fs.mkdirSync(path.join(projects, "demo"), { recursive: true });
    useOurHarness(home);
    const first = String(options.port ?? (nextPort += 20));
    const server = start(home, [
        "serve",
        projects,
        "--name",
        home,
        "--port",
        first,
        ...(options.args ?? [])
    ]);
    const url = await until(() => {
        if (server.child.exitCode !== null) throw new Error(server.output());
        return /Listening at (\S+)/.exec(server.output())?.[1];
    });
    return {
        ...server,
        url,
        port: Number(new URL(url).port),
        projects,
        stop(signal: NodeJS.Signals = "SIGINT") {
            server.child.kill(signal);
            return server.exited;
        }
    };
}

async function until<T>(check: () => T | undefined | false): Promise<T> {
    const end = Date.now() + 30_000;
    while (Date.now() < end) {
        const value = check();
        if (value) return value;
        await new Promise((resolve) => setTimeout(resolve, 25));
    }
    throw new Error(`nothing came of ${check}`);
}

function alive(pid: number) {
    try {
        process.kill(pid, 0);
        return true;
    } catch {
        return false;
    }
}

/** Follows a thread and keeps what it says. */
async function read(client: AgentConnection, thread: string) {
    const events: Event[] = [];
    const followed: [Followed, boolean][] = [];
    await client.follow(thread, {
        onEvent: (event) => events.push(event),
        onFollowed: (...args) => followed.push(args)
    });
    const said = () =>
        events
            .map((e) => (e.data as any)?.update)
            .filter((u) => u?.sessionUpdate === "agent_message_chunk")
            .map((u) => u.content.text);
    return {
        events,
        followed,
        says: (text: string) => until(() => said().includes(text)),
        event: (kind: string) =>
            until(() => events.find((e) => e.kind === kind))
    };
}

suite("agent", () => {
    after(async () => {
        for (const child of running) child.kill("SIGKILL");
        await new Promise((resolve) => setTimeout(resolve, 200));
        fs.rmSync(root, { recursive: true, force: true, maxRetries: 10 });
    });

    test("Claude Code goes through its adapter, given the user's program", async () => {
        const { adapter } = catalog.find((h: any) => h.id === "claude");
        const at = adapter.package.lastIndexOf("@");
        const name = adapter.package.slice(0, at);
        // where the CLI would have fetched it
        const folder = path.join(
            root,
            "adapted",
            ...(os.platform() === "darwin" ? ["Library", "Caches"] : ["cache"]),
            "fullstacked",
            "adapters",
            path.basename(name),
            adapter.package.slice(at + 1),
            "node_modules",
            name
        );
        fs.mkdirSync(folder, { recursive: true });
        fs.copyFileSync(harness, path.join(folder, "index.mjs"));
        fs.writeFileSync(
            path.join(folder, "package.json"),
            JSON.stringify({ bin: { [path.basename(name)]: "index.mjs" } })
        );
        const claude = path.join(root, "claude.mjs");
        const version = (v: string) =>
            fs.writeFileSync(claude, `console.log("${v} (Claude Code)")`);
        command("claude", claude);
        try {
            version("2.0.1");
            const old = await agent("adapted", ["list"]);
            assert.match(old.output, /Claude Code .*2\.0\.1 is too old/);

            version("99.0.0");
            const now = await agent("adapted", ["list"]);
            assert.match(now.output, /Claude Code .*ready/);

            const server = await serveAgent("adapted");
            const said = await agent("adapted", [
                "connect",
                server.url,
                "--with",
                "claude",
                "-p",
                `env ${adapter.program}`
            ]);
            assert.strictEqual(said.code, 0, said.output);
            assert.strictEqual(
                path.join(path.dirname(said.output.trim()), "claude"),
                path.join(bin, "claude")
            );
            await server.stop();
        } finally {
            for (const file of ["claude", "claude.cmd"]) {
                fs.rmSync(path.join(bin, file), { force: true });
            }
        }
    });

    test("setup, serve, then connect from another process", async () => {
        const folder = path.join(root, "flow", "projects");
        const setup = await agent("flow", [
            "setup",
            "--name=flow",
            "--folder",
            folder,
            "--with",
            "opencode"
        ]);
        assert.strictEqual(setup.code, 0, setup.output);
        assert.match(setup.output, /flow is set up/);
        assert.match(setup.output, /OpenCode .*ready/);
        assert.match(setup.output, /Codex .*not installed: https:/);
        assert.ok(fs.existsSync(folder));

        const server = await serveAgent("flow");
        const said = await agent("flow", [
            "connect",
            server.url,
            "-p",
            "say hello"
        ]);
        assert.deepStrictEqual(said, { code: 0, output: "hello\n" });

        const project = await agent("flow", [
            "connect",
            `localhost:${server.port}`,
            "--project",
            "demo",
            "-p",
            "folder"
        ]);
        assert.strictEqual(
            project.output.trim(),
            path.join(server.projects, "demo")
        );

        const failed = await agent("flow", [
            "connect",
            server.url,
            "-p",
            "fail"
        ]);
        assert.strictEqual(failed.code, 1);
        assert.match(failed.output, /it failed/);

        // prompts from a pipe, one a line
        const piped = await agent(
            "flow",
            ["connect", server.url, "--with", "opencode"],
            "say one\nsay two\n"
        );
        assert.deepStrictEqual(piped, { code: 0, output: "one\ntwo\n" });

        const threads = await agent("flow", ["threads", server.url]);
        assert.strictEqual(threads.output.trim().split("\n").length, 4);
        assert.match(threads.output, /say hello +opencode, just now/);
        assert.match(threads.output, /folder +opencode in demo/);
        await server.stop();
    });

    test("commands end by themselves, their input still open", async () => {
        const folder = path.join(root, "ends", "projects");
        useOurHarness("ends");
        const setup = start("ends", [
            "setup",
            "--folder",
            folder,
            // a value, not where the command starts
            "--name",
            "fullstacked"
        ]);
        assert.strictEqual(await setup.exited, 0, setup.output());
        assert.match(setup.output(), /fullstacked is set up/);

        const list = start("ends", ["list"]);
        assert.strictEqual(await list.exited, 0, list.output());

        const server = await serveAgent("ends");
        const connect = start("ends", ["connect", server.url]);
        connect.child.stdin.write("say hello\n");
        await until(() => connect.output().includes("hello"));
        connect.child.stdin.write("/quit\n");
        assert.strictEqual(await connect.exited, 0, connect.output());

        const threads = start("ends", ["threads", server.url]);
        assert.strictEqual(await threads.exited, 0, threads.output());
        await server.stop();
    });

    test("a thread is taken up after the server restarted", async () => {
        const first = await serveAgent("restart");
        await agent("restart", ["connect", first.url, "-p", "say before"]);
        await first.stop();

        const server = await serveAgent("restart", { port: first.port });
        const { output } = await agent("restart", ["threads", server.url]);
        const [thread] = output.split(" ");
        const again = await agent("restart", [
            "connect",
            server.url,
            "--thread",
            thread,
            "-p",
            "say after"
        ]);
        // a script gets the answer, not the past
        assert.deepStrictEqual(again, { code: 0, output: "after\n" });
        await server.stop();
    });

    test("the harnesses end with the server", async () => {
        for (const signal of ["SIGINT", "SIGKILL"] as const) {
            const server = await serveAgent(`end-${signal}`);
            const { output } = await agent("end", [
                "connect",
                server.url,
                "-p",
                "pid"
            ]);
            const pid = Number(output);
            assert.ok(alive(pid), `no harness ${output}`);
            await server.stop(signal);
            await until(() => !alive(pid));
        }
    });

    test("the client comes back after the server crashed", async () => {
        const first = await serveAgent("crash");
        const client = await connect(first.url);
        const states: string[] = [];
        client.onState = (state) => states.push(state);
        const thread = await client.start("opencode", "demo");
        const reader = await read(client, thread.id);
        await client.prompt(thread.id, "work");
        await reader.says("working");

        await first.stop("SIGKILL");
        await until(() => states.includes("reconnecting"));
        await assert.rejects(client.threads(), /not connected|lost/);
        const server = await serveAgent("crash", { port: first.port });
        await until(() => states.includes("connected"));
        const [, restarted] = reader.followed.at(-1);
        assert.strictEqual(restarted, true);
        await reader.says("before");
        await client.prompt(thread.id, "say again");
        await reader.says("again");
        client.close();
        await server.stop();
    });

    test("two clients share a thread", async () => {
        const server = await serveAgent("shared");
        const [first, second] = [
            await connect(server.url),
            await connect(server.url)
        ];
        const { id } = await first.start("opencode");
        const [one, two] = [await read(first, id), await read(second, id)];

        await first.prompt(id, "ask");
        const request = (await two.event("request")).data as any;
        assert.strictEqual((await second.threads())[0].state, "waiting");
        const yes = { outcome: { outcome: "selected", optionId: "yes" } };
        await second.answer(id, request.id, yes);
        await one.event("answered");
        await one.says("chose yes");
        await assert.rejects(first.answer(id, request.id, yes), /not waiting/);

        await first.prompt(id, "work");
        await two.says("working");
        await assert.rejects(
            second.prompt(id, "say no"),
            /a prompt is running/
        );
        await second.cancel(id);
        await until(
            () => one.events.filter((e) => e.kind === "turn-end").length === 2
        );
        const ids = one.events.map((e) => e.id);
        assert.deepStrictEqual(
            ids,
            ids.map((_, i) => i + 1)
        );
        first.close();
        second.close();
        await server.stop();
    });

    test("files go with a prompt, even when the connection drops", async () => {
        const server = await serveAgent("files");
        const client = await connect(server.url);
        const thread = await client.start("opencode", "demo");
        const reader = await read(client, thread.id);
        const data = new Uint8Array(1_000_000).fill(7);
        const progress: number[] = [];
        const film = await client.attach(thread.id, "a film.mov", data, (n) => {
            if (progress.length === 1) (client as any).socket.close();
            progress.push(n);
        });
        assert.strictEqual(progress.at(-1), data.length);
        const other = await client.attach(thread.id, "b.pdf", data);
        await client.detach(thread.id, other);
        await assert.rejects(
            client.prompt(thread.id, "files", [other]),
            /attach it again/
        );
        await client.prompt(thread.id, "files", [film]);
        await reader.says("a film.mov: 1000000");
        const { prompt } = (await reader.event("prompt")).data as any;
        assert.strictEqual(prompt[0].name, "a film.mov");
        assert.deepStrictEqual(
            fs.readdirSync(path.join(server.projects, "demo")),
            []
        );
        client.close();

        // from the terminal, of anywhere on the computer
        const photo = path.join(root, "my photo.png");
        fs.writeFileSync(photo, "1234");
        const once = await agent("files", [
            ...["connect", server.url, "--project", "demo"],
            ...["-p", "files", "--file", photo, "--file", photo]
        ]);
        assert.match(once.output, /my photo.png: 4[^]*my photo.png: 4/);
        assert.strictEqual(once.code, 0);
        const none = await agent("files", [
            ...["connect", server.url, "-p", "files", "--file", "none.png"]
        ]);
        assert.match(none.output, /none.png can't be read/);
        assert.strictEqual(none.code, 1);
        await server.stop();
    });

    test("/logs gives it what a project of the app logged", async () => {
        const server = await serveAgent("logs");
        // the shell of an app, which the command types in and prints to
        let type: (data: string) => void;
        let written = "";
        const shell = {
            columns: 80,
            write: (text: string) => (written += text),
            captureInput: (handler: typeof type) => (type = handler),
            releaseInput: () => (type = undefined)
        };
        const conversation = agentCommand(
            ["connect", server.url, "--project", "demo"],
            { stdio: [shell], load: async () => ({}) }
        );
        const say = async (text: string, answer: RegExp) => {
            await until(() => type);
            const before = written.length;
            type(text);
            type("\r");
            await until(() => answer.test(written.slice(before)));
        };

        const project = "test/logs/sample";
        await bundler.bundle(project);
        const browser = await createBrowser(project, {}, "bundle", true);
        const { id } = (await contexts.find(project)).at(-1);
        try {
            await say("/logs", /which one\?/);
            const { page } = await browser.createPage();
            await page.waitForSelector("#done");
            // the page sends them a moment later
            while (!(await contexts.logs(id)).length) await browser.sleep(50);
            await say(`/logs ${id}`, /sample logs\.txt/);
            await say("files", /sample logs\.txt: \d+/);
            await say("/quit", /$/);
            assert.strictEqual(await conversation, 0);
        } finally {
            await browser.end();
        }
        await server.stop();
    });

    test("a plugin decides who connects, and to what", async () => {
        fs.writeFileSync(
            path.join(root, "plugin.ts"),
            `export default {
                authorize: ({ url }) =>
                    url.endsWith("?token=good") ? { name: "sam" } : null,
                scope: () => ({ projects: ["demo"] }),
                note: ({ project }) => project && "changed in " + project,
                expose: ({ port }) => console.log("exposed", port)
            };`
        );
        const server = await serveAgent("plugin", {
            args: ["--plugin", "plugin.ts"]
        });
        await until(() => server.output().includes(`exposed ${server.port}`));
        await assert.rejects(connect(server.url), /refused/);
        await assert.rejects(connect(`${server.url}?token=bad`), /refused/);

        const client = await connect(`${server.url}?token=good`);
        assert.deepStrictEqual(await client.projects(), ["demo"]);
        await assert.rejects(client.start("opencode", "other"), /no project/);
        // its only project, without naming it
        const { id, project } = await client.start("opencode");
        assert.strictEqual(project, "demo");
        await until(() => server.output().includes("sam"));
        const reader = await read(client, id);
        await client.prompt(id, "note");
        await reader.says("changed in demo");
        client.close();
        await server.stop();
    });

    // what a project's own code sees of `agent`, run as a script
    async function project(
        name: string,
        home: string,
        code: string,
        env: Record<string, string> = {}
    ) {
        fs.writeFileSync(
            path.join(root, name),
            `import { agent } from "fullstacked/agent";
            const told = () => new Promise((resolve) => agent.on("change", resolve));
            const print = (value) => console.log("> " + JSON.stringify(value));
            ${code}
            agent.close();`
        );
        const script = run(home, ["-f", name], env);
        script.child.stdin.end();
        const stuck = setTimeout(() => script.child.kill(), 30_000);
        const exit = await script.exited;
        clearTimeout(stuck);
        assert.strictEqual(exit, 0, script.output());
        return script
            .output()
            .split(/\r?\n/)
            .filter((line) => line.startsWith("> "))
            .map((line) => JSON.parse(line.slice(2)));
    }

    /** The same in its page, opened by the CLI */
    async function projectPage(
        name: string,
        home: string,
        code: string,
        env: Record<string, string> = {}
    ) {
        fs.mkdirSync(path.join(root, name));
        fs.writeFileSync(
            path.join(root, name, "index.ts"),
            `import { agent } from "fullstacked/agent";
            const printed = [];
            const print = (value) => printed.push(value);
            if (!agent.available) await new Promise((resolve) => agent.on("change", resolve));
            print([agent.available, agent.reason]);
            try {
                ${code}
            } catch (e) {
                print(String(e));
            }
            globalThis.printed = printed;`
        );
        const values = Object.entries(env).flatMap(([key, value]) => [
            "-e",
            `${key}=${value}`
        ]);
        // not the default port: a page left open there in a browser of this
        // computer would take this one's stream
        const port = String((nextPort += 20));
        const served = run(home, [
            ...values,
            "--no-open",
            "--port",
            port,
            "./" + name
        ]);
        const browser = await launchBrowser();
        try {
            const [url] = await until(() =>
                served.output().match(/http:\/\/localhost:\d+/)
            );
            const page = await browser.newPage();
            await page.goto(url);
            await page.waitForFunction("globalThis.printed", {
                timeout: 30_000
            });
            return await page.evaluate("globalThis.printed");
        } finally {
            await browser.close();
            served.child.kill();
            await served.exited;
        }
    }

    const WORK = `
        const first = await agent.prompt("say hello", { key: "greet" });
        const heard = [];
        first.on("text", (text) => heard.push(text));
        print(await first.done);
        print(heard);
        const next = await agent.prompt("say again", { thread: first.thread });
        print([next.thread === first.thread, (await next.done).text]);

        const [one, other] = await Promise.all([
            agent.prompt("work", { key: "slow" }),
            agent.prompt("work", { key: "slow" })
        ]);
        print(one === other);
        await agent.prompt("say no", { thread: one.thread }).catch((e) => print(e.message));
        await one.cancel();
        print((await one.done).status);

        // the same key again, right after it failed or ended
        const back = await agent.prompt("lost", { key: "k", thread: "none" })
            .catch(() => agent.prompt("say back", { key: "k" }));
        await back.done;
        const again = await agent.prompt("say more", { key: "k" });
        print([(await back.done).text, (await again.done).text]);

        const asks = await agent.prompt("ask");
        asks.on("request", ({ id, params }) => asks.answer(id, {
            outcome: { outcome: "selected", optionId: params.options[1].optionId }
        }));
        print((await asks.done).text);
        print(await (await agent.prompt("fail")).done);`;
    const DONE = [
        { status: "done", text: "hello" },
        ["hello"],
        [true, "again"],
        true,
        "the agent is still working on the previous prompt",
        "cancelled",
        ["back", "more"],
        "chose no",
        { status: "failed", text: "", error: "it failed" }
    ];

    test("a project prompts this computer's agent", async () => {
        useOurHarness("local");
        const printed = await project(
            "local.ts",
            "local",
            `await told();
            print([agent.available, agent.reason]);
            ${WORK}`
        );
        assert.deepStrictEqual(printed, [[true, ""], ...DONE]);
        assert.deepStrictEqual(
            await projectPage("local-page", "local", WORK),
            printed
        );
    });

    test("a project prompts the agent server of its environment", async () => {
        const allowed = path.join(root, "allowed");
        fs.writeFileSync(
            path.join(root, "app-plugin.ts"),
            `import fs from "node:fs";
            export default {
                authorize: ({ headers }) =>
                    headers.authorization === "Bearer key" && fs.existsSync("allowed") && "app",
                scope: () => ({ projects: ["demo"], source: "app" })
            };`
        );
        const server = await serveAgent("served", {
            args: ["--plugin", "app-plugin.ts"]
        });
        const env = {
            FULLSTACKED_AGENT: server.url,
            FULLSTACKED_AGENT_TOKEN: "key"
        };
        // refused at first, then allowed while it runs
        const printed = await project(
            "served.ts",
            "no-harness",
            `import fs from "node:fs";
            await agent.prompt("say no").catch((e) => print(e.message));
            print(agent.available);
            fs.writeFileSync("allowed", "");
            await told();
            print([agent.available, agent.reason]);
            ${WORK}`,
            env
        );
        assert.match(printed.shift(), /refused/);
        assert.deepStrictEqual(printed, [false, [true, ""], ...DONE]);
        assert.deepStrictEqual(
            await projectPage("served-page", "no-harness", WORK, env),
            printed.slice(1)
        );
        fs.rmSync(allowed);
        await server.stop();
    });

    test("says what is wrong", async () => {
        const cases: [string[], RegExp][] = [
            [["nope"], /no command nope/],
            [["connect", "localhost:1", "-p", "hi"], /no agent answers/],
            [["connect", "--nope"], /unknown option --nope/],
            [["connect", "-p"], /-p needs a value/],
            [["login", "nope"], /no harness nope/],
            [["serve", path.join(root, "missing")], /is not a folder/]
        ];
        await Promise.all(
            cases.map(async ([args, message]) => {
                const { code, output } = await agent("wrong", args);
                assert.strictEqual(code, 1, output);
                assert.match(output, message);
            })
        );
    });
});

suite("agent terminal", () => {
    function keyboard() {
        let handler: (data: string) => void;
        let written = "";
        const terminal: Terminal = {
            write: (text) => (written += text),
            interactive: true,
            columns: () => 20,
            capture: (h) => (handler = h),
            release: () => (handler = undefined),
            nextLine: async () => null
        };
        return {
            terminal,
            type: (...keys: string[]) => keys.forEach((key) => handler(key)),
            written: () => written
        };
    }

    test("a line is edited in place", async () => {
        const cases: [string[], string][] = [
            [["hello", "\r"], "hello"],
            // several keys in one chunk, as typed fast
            [["hellp\x7fo\r"], "hello"],
            [["ac", "\x1b[D", "b", "\r"], "abc"],
            [["bc", "\x01", "a", "\x05", "d", "\r"], "abcd"],
            [["gone", "\x15", "kept", "\r"], "kept"],
            // a paste of several lines is one prompt
            [["one\r\ntwo", "\r"], "one\ntwo"],
            [["\x1b[A", "\r"], "earlier"],
            [["new", "\x1b[A", "\x1b[B", "\r"], "new"],
            [["é😀x", "\x7f", "\x7f", "\r"], "é"]
        ];
        for (const [keys, expected] of cases) {
            const { terminal, type } = keyboard();
            const line = readLine(terminal, "› ", { history: ["earlier"] });
            type(...keys);
            assert.strictEqual(await line, expected);
        }
    });

    test("Ctrl+C, the end of input and an abort end it", async () => {
        for (const key of ["\x03", "\x04"]) {
            const { terminal, type } = keyboard();
            const line = readLine(terminal);
            type(key);
            assert.strictEqual(await line, null);
        }
        const { terminal, type } = keyboard();
        const abort = new AbortController();
        let draft = "";
        const line = readLine(terminal, "", {
            signal: abort.signal,
            onAbort: (typed) => (draft = typed)
        });
        type("unfinished");
        abort.abort();
        assert.strictEqual(await line, undefined);
        assert.strictEqual(draft, "unfinished");
        assert.strictEqual(terminal.editor, undefined);
    });

    test("choices are picked with the arrows or a number", async () => {
        const choices = ["a", "b", "c"].map((label) => ({ label }));
        const cases: [string[], number][] = [
            [["\r"], 0],
            [["\x1b[B", "\r"], 1],
            [["\x1b[A", "\r"], 2],
            [["3", "\r"], 2],
            [["\x03"], null]
        ];
        for (const [keys, expected] of cases) {
            const { terminal, type } = keyboard();
            const picked = choose(terminal, choices);
            type(...keys);
            assert.strictEqual(await picked, expected);
        }
    });

    test("the cursor's place in wrapped text", () => {
        const at = (text: string) => {
            const { row, column } = position(text, 10);
            return [row, column];
        };
        assert.deepStrictEqual(at("abc"), [0, 3]);
        assert.deepStrictEqual(at("0123456789"), [1, 0]);
        assert.deepStrictEqual(at("0123456789ab"), [1, 2]);
        assert.deepStrictEqual(at("ab\ncd"), [1, 2]);
        assert.deepStrictEqual(at("\x1b[36m› \x1b[0mx"), [0, 3]);
        assert.deepStrictEqual(at("012345678日"), [1, 2]);
    });
});
