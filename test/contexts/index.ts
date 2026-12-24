// fullstacked/contexts: the contexts a context ran, found by directory,
// closed and reloaded, only in its root (core/internal/store/registry.go)
import assert from "node:assert";
import test, { suite } from "node:test";
import run from "../../core/internal/bundle/lib/run/index.ts";
import bundler from "../../core/internal/bundle/lib/bundle/index.ts";
import contexts from "../../core/internal/bundle/lib/contexts/index.ts";
import nodeFs from "node:fs";
import {
    mergeUint8Arrays,
    serialize
} from "../../core/internal/bundle/lib/bridge/serialization.ts";
import { createBrowser } from "../browser.ts";

async function waitGone(id: number) {
    for (let i = 0; i < 100; i++) {
        if (!(await contexts.list()).some((c) => c.id === id)) return;
        await new Promise((r) => setTimeout(r, 20));
    }
    assert.fail(`context ${id} still running`);
}

suite("contexts - registry", () => {
    test("list has this context and the ones it ran, with their parent", async () => {
        const self = (await contexts.list()).find((c) => c.self);
        assert.ok(self, "this context is listed");
        assert.strictEqual(self.directory, "/");

        const child = await run("test/contexts");
        const info = (await contexts.list()).find((c) => c.id === child);
        assert.strictEqual(info.directory, "/test/contexts");
        assert.strictEqual(info.parent, self.id);
        assert.strictEqual(info.window, false);
        assert.ok(
            (await contexts.get(self.id)).children.includes(child),
            "the parent lists its child"
        );

        await contexts.close(child);
        await waitGone(child);
        assert.ok(!(await contexts.get(self.id)).children.includes(child));
    });

    test("find by directory, never outside the root nor in safe mode", async () => {
        const a = await run("test/contexts");
        const safe = await run({ directory: "test/contexts", safe: true });
        const transform = await run({
            directory: "test/contexts",
            mode: "transform"
        });
        try {
            for (const directory of [
                "test/contexts",
                "/test/contexts",
                "./test/contexts/"
            ]) {
                const ids = (await contexts.find(directory))
                    .map((c) => c.id)
                    .sort();
                assert.deepStrictEqual(ids, [a, transform].sort(), directory);
            }
            assert.deepStrictEqual(await contexts.find("test/run"), []);
            // fullstacked/contexts resolves .. at the root, like run
            assert.deepStrictEqual(await contexts.find("../.."), []);
            await assert.rejects(
                globalThis.fullstacked.bridge({
                    mod: 19,
                    fn: 1,
                    data: ["/../other"]
                }),
                /outside the context's root/
            );
        } finally {
            for (const id of [a, safe, transform]) await contexts.close(id);
        }
    });

    // closing with recursive is covered in core (TestRegistryClose): a test
    // cannot run a context from another one, which is the point of this one
    test("a call runs only in its caller's context, never in one it ran", async () => {
        const child = await run("test");
        try {
            // the call of run, but naming the child's context instead of this one
            const data = mergeUint8Arrays(
                ...["/contexts", {}, false].map(serialize)
            );
            const forged = new Uint8Array(5 + data.byteLength);
            forged.set([child, 0, 0, 1, 1]);
            forged.set(data, 5);
            const response = globalThis.bridge.Sync(forged.buffer);
            assert.strictEqual(response?.byteLength ?? 0, 0, "refused");
            assert.deepStrictEqual(
                (await contexts.get(child)).children,
                [],
                "nothing ran in the child's context"
            );
        } finally {
            await contexts.close(child);
        }
    });

    test("a stale reference never reaches a context that took the id", async () => {
        const child = await run("test/contexts");
        const stale = await contexts.get(child);
        await contexts.close(child);
        await waitGone(child);
        await assert.rejects(contexts.get(stale), /no running context/);
        await assert.rejects(contexts.close(stale), /no running context/);
    });

    test("reload and focus need a window", async () => {
        const child = await run("test/contexts");
        try {
            await assert.rejects(
                globalThis.fullstacked.bridge({
                    mod: 19,
                    fn: 3,
                    data: [child]
                }),
                /no page to reload/
            );
        } finally {
            await contexts.close(child);
        }
        await assert.rejects(contexts.get(255), /no running context/);
    });

    test("reload builds nothing: it only asks the page to load again", async () => {
        const dir = "test/contexts/reload-check";
        nodeFs.mkdirSync(dir, { recursive: true });
        nodeFs.writeFileSync(`${dir}/index.ts`, "export {};\n");
        const child = await run(dir);
        try {
            // a build now fails: a reload that built would answer its errors
            nodeFs.writeFileSync(`${dir}/index.ts`, "export const = ;\n");
            await assert.rejects(contexts.reload(child), /no page to reload/);
        } finally {
            await contexts.close(child);
            nodeFs.rmSync(dir, { recursive: true, force: true });
        }
    });

    test("reload with styles restyles the page and keeps its state", async () => {
        const dir = "test/contexts/styles-check";
        const write = (color: string, text: string) => {
            nodeFs.mkdirSync(dir, { recursive: true });
            nodeFs.writeFileSync(
                `${dir}/index.css`,
                `body { background-color: ${color}; }\n`
            );
            nodeFs.writeFileSync(
                `${dir}/index.ts`,
                `import "./index.css";\ndocument.title = "${text}";\n`
            );
            return bundler.bundle(dir);
        };
        await write("rgb(1, 1, 1)", "first");
        const browser = await createBrowser(dir);
        try {
            const { page } = await browser.createPage();
            const wait = (color: string, title: string) =>
                page.waitForFunction(
                    (color, title) =>
                        document.title === title &&
                        getComputedStyle(document.body).backgroundColor ===
                            color,
                    { timeout: 10_000 },
                    color,
                    title
                );
            await wait("rgb(1, 1, 1)", "first");
            const [context] = await contexts.find(dir);
            await page.evaluate(() => ((window as any).state = "typed"));
            const state = () => page.evaluate(() => (window as any).state);
            const links = () =>
                page.$$eval("link[rel=stylesheet]", (all) => all.length);
            const before = await links();

            for (const color of ["rgb(2, 2, 2)", "rgb(3, 3, 3)"]) {
                await write(color, "first");
                await contexts.reload(context, { styles: true });
                await wait(color, "first");
            }
            assert.strictEqual(await state(), "typed");
            await page.waitForFunction(
                (count) =>
                    document.querySelectorAll("link[rel=stylesheet]").length ===
                    count,
                { timeout: 5_000 },
                before
            );

            await write("rgb(4, 4, 4)", "second");
            await contexts.reload(context);
            await wait("rgb(4, 4, 4)", "second");
            assert.strictEqual(await state(), undefined);
        } finally {
            await browser.end();
            nodeFs.rmSync(dir, { recursive: true, force: true });
        }
    });
});
