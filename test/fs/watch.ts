import test, { afterEach, beforeEach, suite } from "node:test";
import assert from "node:assert";
import nodeFs from "node:fs";
import { once } from "node:events";
import path from "node:path";
import * as fs from "../../core/internal/bundle/lib/fs/index.ts";

suite("fs.watch - e2e", () => {
    const folder = "test/fs/watched";
    const write = (name: string, contents: string) => {
        const file = path.join(folder, name);
        nodeFs.mkdirSync(path.dirname(file), { recursive: true });
        nodeFs.writeFileSync(file, contents);
    };
    beforeEach(() => {
        nodeFs.rmSync(folder, { recursive: true, force: true });
        write("app.ts", "1");
        write("src/page.ts", "1");
    });
    afterEach(() => nodeFs.rmSync(folder, { recursive: true, force: true }));

    // waits for an event, and keeps the ones seen
    const follow = async (options: fs.WatchOptions, at = folder) => {
        const seen: string[] = [];
        const watcher = fs.watch(at, options, (eventType, filename) =>
            seen.push(`${eventType} ${filename.split(path.sep).join("/")}`)
        );
        await once(watcher, "ready");
        const wait = async (event: string) => {
            for (let i = 0; i < 500 && !seen.includes(event); i++)
                await new Promise((resolve) => setTimeout(resolve, 10));
            assert.ok(seen.includes(event), `${event} not in ${seen}`);
        };
        return { watcher, seen, wait };
    };

    test("tells what another program writes, in every folder", async () => {
        const { watcher, seen, wait } = await follow({
            recursive: true,
            ignore: ["node_modules", /\.log$/, (name) => name === "skip.ts"]
        });
        write("src/page.ts", "12");
        await wait("change src/page.ts");
        write("new/file.ts", "1");
        await wait("rename new/file.ts");
        nodeFs.rmSync(path.join(folder, "app.ts"));
        await wait("rename app.ts");
        write("node_modules/pkg/index.js", "1");
        write("error.log", "1");
        write("skip.ts", "1");
        write("last.ts", "1");
        await wait("rename last.ts");
        assert.ok(
            !seen.some((e) => /node_modules|\.log|skip/.test(e)),
            `${seen}`
        );

        const closed = once(watcher, "close");
        watcher.close();
        await closed;
        const before = seen.length;
        write("after.ts", "1");
        await new Promise((resolve) => setTimeout(resolve, 200));
        assert.equal(seen.length, before);
    });

    test("one folder, or one file", async () => {
        const top = await follow({});
        const file = await follow({}, `${folder}/app.ts`);
        write("src/page.ts", "12");
        write("other.ts", "1");
        write("app.ts", "12");
        await top.wait("change app.ts");
        await top.wait("rename other.ts");
        await file.wait("change app.ts");
        assert.ok(!top.seen.some((e) => e.includes("page.ts")));
        assert.ok(file.seen.every((e) => e.endsWith("app.ts")));
        top.watcher.close();
        file.watcher.close();
    });

    test("promises.watch ends with its signal", async () => {
        const abort = new AbortController();
        const seen: string[] = [];
        const watching = (async () => {
            const { signal } = abort;
            for await (const { filename } of fs.promises.watch(folder, {
                signal
            })) {
                seen.push(filename);
                abort.abort();
            }
        })();
        const writing = setInterval(
            () => write("app.ts", `${Date.now()}`),
            100
        );
        await assert.rejects(watching, { name: "AbortError" });
        clearInterval(writing);
        assert.equal(seen[0], "app.ts");
    });

    test("errors", () => {
        assert.throws(() => fs.watch(`${folder}/missing`), { code: "ENOENT" });
        assert.throws(() => fs.watch(folder, { ignore: "*.log" }), /RegExp/);
    });
});
