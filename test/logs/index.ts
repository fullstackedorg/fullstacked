// A project's logs (core/internal/logs): kept when asked for only, read,
// followed and written to a file, with the places in the project's sources
import assert from "node:assert";
import http from "node:http";
import type { AddressInfo } from "node:net";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn } from "node:child_process";
import test, { after, before, suite } from "node:test";
import bundler from "../../core/internal/bundle/lib/bundle/index.ts";
import contexts, {
    type LogEntry
} from "../../core/internal/bundle/lib/contexts/index.ts";
import { createBrowser } from "../browser.ts";

const SAMPLE = "test/logs/sample";
const TOKEN = "s3cr3t-value-of-the-token";
const FILE = "test/logs/sample/kept.jsonl";

async function until<T>(read: () => Promise<T | undefined>, what: string) {
    for (let i = 0; i < 100; i++) {
        const value = await read();
        if (value) return value;
        await new Promise((resolve) => setTimeout(resolve, 50));
    }
    assert.fail(`never came: ${what}`);
}

const contextOf = async () => (await contexts.find(SAMPLE)).at(-1);

suite("logs", () => {
    let server: http.Server;
    let port: number;

    before(async () => {
        const { Errors } = await bundler.bundle(SAMPLE);
        assert.ok(!Errors?.length);
        server = http.createServer((_, res) => {
            res.writeHead(404, { "access-control-allow-origin": "*" });
            res.end();
        });
        await new Promise<void>((resolve) => server.listen(0, resolve));
        port = (server.address() as AddressInfo).port;
    });
    after(() => {
        server.close();
        fs.rmSync(FILE, { force: true });
    });

    for (const mode of ["bundle", "transform"] as const) {
        test(`what the page logs, in ${mode} mode`, async () => {
            const browser = await createBrowser(
                SAMPLE,
                { API_TOKEN: TOKEN },
                mode,
                { file: FILE }
            );
            try {
                const { page } = await browser.createPage(null);
                const printed: string[] = [];
                page.on("console", (message) => printed.push(message.text()));
                await page.goto(browser.url({ port }));
                await page.waitForSelector("#done");
                const context = await contextOf();
                assert.strictEqual(context.logs, true);

                const find = (text: string) =>
                    until(
                        async () =>
                            (await contexts.logs(context)).find((entry) =>
                                entry.text.includes(text)
                            ),
                        text
                    );
                const has = async (
                    text: string,
                    level: string,
                    kind: string,
                    source?: string
                ) => {
                    const entry = await find(text);
                    assert.strictEqual(entry.level, level, text);
                    assert.strictEqual(entry.kind, kind, text);
                    if (source) assert.strictEqual(entry.source, source, text);
                    return entry;
                };

                const hello = await has(
                    "hello world",
                    "log",
                    "console",
                    "index.ts:4"
                );
                assert.strictEqual(
                    hello.text,
                    "hello world {list: [1, 2], nested: {ok: true}}"
                );
                await has(
                    '{self: [circular]} Map {"key" => 1} <main></main>',
                    "info",
                    "console"
                );
                await has("token is [API_TOKEN]", "warn", "console");
                await has("handed to the console", "error", "console");
                await has("about to fail", "debug", "console");
                const thrown = await has(
                    "order 4471 has no lines",
                    "error",
                    "error",
                    "src/fail.ts:6"
                );
                assert.match(thrown.text, /^Uncaught Error: order 4471/);
                assert.match(thrown.text, /at fail2? \(src\/fail\.ts:6\)/);
                assert.match(thrown.code, /throw new Error/);
                await has("nobody caught it", "error", "error");
                await has("no-such-picture.png", "error", "resource");
                const missing = await has(
                    `GET http://localhost:${port}/missing: 404`,
                    "error",
                    "request"
                );
                assert.match(missing.source, /^index\.ts/);
                await has(
                    "http://localhost:1/refused failed",
                    "error",
                    "request"
                );

                // the devtools still have all of it, unchanged
                assert.ok(printed.some((text) => text.includes(TOKEN)));

                const all = await contexts.logs(context);
                assert.strictEqual(all[0].kind, "load");
                assert.ok(!JSON.stringify(all).includes(TOKEN));
                assert.ok(!all.some(({ text }) => text.includes("secret=1")));
                const errors = await contexts.logs(context, { level: "error" });
                assert.ok(errors.length > 0);
                assert.ok(errors.every(({ level }) => level === "error"));
                const last = all.at(-1).id;
                assert.deepStrictEqual(
                    await contexts.logs(context, { after: last }),
                    []
                );

                // in the file too, and nothing of the token
                const written = fs.readFileSync(FILE, "utf8");
                assert.ok(!written.includes(TOKEN));
                const lines: LogEntry[] = written
                    .trim()
                    .split("\n")
                    .map((line) => JSON.parse(line));
                assert.ok(lines.some(({ text }) => text === hello.text));
            } finally {
                await browser.end();
                fs.rmSync(FILE, { force: true });
            }
        });
    }

    test("nothing is kept unless asked for, then from there", async () => {
        const browser = await createBrowser(SAMPLE);
        try {
            const { page } = await browser.createPage();
            await page.waitForSelector("#done");
            const context = await contextOf();
            assert.strictEqual(context.logs, false);
            assert.strictEqual(
                await page.evaluate(
                    () => !!(globalThis as any).fullstacked.logs
                ),
                false
            );
            const html = await (await fetch(browser.url())).text();
            assert.ok(!html.includes("logs.js"));

            const followed: LogEntry[] = [];
            const watching = await contexts.watchLogs(context, (entries) =>
                followed.push(...entries)
            );
            await until(
                async () => followed.find(({ kind }) => kind === "load"),
                "the page sends its logs"
            );
            await page.evaluate(() => console.log("logged later"));
            await until(
                async () =>
                    followed.find(({ text }) => text === "logged later"),
                "the entry"
            );
            assert.ok(!followed.some(({ text }) => text.includes("hello")));

            // a reload keeps what came before
            await page.reload();
            await page.waitForSelector("#done");
            await until(
                async () => followed.find(({ text }) => /^hello/.test(text)),
                "the page's logs from its start"
            );
            const kept = await contexts.logs(context);
            assert.strictEqual(
                kept.filter(({ kind }) => kind === "load").length,
                2
            );

            // stopped, it gets nothing more
            watching.stop();
            const before = followed.length;
            await page.evaluate(() => console.log("nobody reads this one"));
            await until(
                async () =>
                    (await contexts.logs(context)).find(({ text }) =>
                        text.startsWith("nobody")
                    ),
                "kept all the same"
            );
            assert.strictEqual(followed.length, before);

            const { ended } = await contexts.watchLogs(context, () => {});
            await browser.end();
            await ended;
        } finally {
            await browser.end();
        }
    });

    test("fullstacked --logs prints them", async () => {
        const folder = fs.mkdtempSync(path.join(os.tmpdir(), "fs-logs-"));
        fs.writeFileSync(
            path.join(folder, "index.ts"),
            `console.log("from the page");\n`
        );
        const cli = spawn(
            process.execPath,
            [
                path.resolve("platform/node/index.js"),
                "--logs=out.jsonl",
                "--no-open",
                "--port",
                "9700",
                "."
            ],
            { cwd: folder, env: { ...process.env, TEST: "1" } }
        );
        let out = "";
        cli.stdout.on("data", (chunk) => (out += chunk));
        cli.stderr.on("data", (chunk) => (out += chunk));
        const { launchBrowser } = await import("../browser.ts");
        const browser = await launchBrowser();
        try {
            const address = await until(
                async () => /http:\/\/localhost:\d+/.exec(out)?.[0],
                "the address"
            );
            const page = await browser.newPage();
            await page.goto(address);
            await until(
                async () => /log +from the page {2}\(index\.ts:1\)/.test(out),
                "the line"
            ).catch(() => assert.fail(out));
            assert.match(
                fs.readFileSync(path.join(folder, "out.jsonl"), "utf8"),
                /"text":"from the page"/
            );
        } finally {
            await browser.close();
            cli.kill();
            await new Promise((resolve) => cli.once("exit", resolve));
            fs.rmSync(folder, { recursive: true, force: true });
        }
    });
});
