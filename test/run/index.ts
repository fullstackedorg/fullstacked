// core Run: a context only starts contexts in its own root or a directory
// under it, whatever path reaches the core (fullstacked/run resolves it first,
// a raw bridge call doesn't)
import assert from "node:assert";
import test, { after, suite } from "node:test";
import run from "../../core/internal/bundle/lib/run/index.ts";
import contexts from "../../core/internal/bundle/lib/contexts/index.ts";
import { Core } from "../../core/internal/bundle/lib/@types/index.ts";
import { Run } from "../../core/internal/bundle/lib/@types/router.ts";

// the contexts these tests start, closed at the end so the next suites
// (contexts.find) don't see them
const started: number[] = [];

async function track(id: Promise<number>) {
    const ctx = await id;
    started.push(ctx);
    return ctx;
}

function rawRun(directory: string) {
    return globalThis.fullstacked.bridge({
        mod: Core,
        fn: Run,
        data: [directory, {}, false]
    }) as Promise<number>;
}

suite("run - contexts under the caller's root", () => {
    after(async () => {
        for (const id of started) await contexts.close(id);
        // close asks the page to exit: wait until they are gone
        for (let i = 0; i < 200; i++) {
            const running = (await contexts.list()).map((c) => c.id);
            if (!started.some((id) => running.includes(id))) return;
            await new Promise((r) => setTimeout(r, 25));
        }
        assert.fail("the contexts started by these tests are still running");
    });

    test("starts a context in the root or a directory under it", async () => {
        assert.strictEqual(typeof (await track(run("."))), "number");
        assert.strictEqual(typeof (await track(run("test/run"))), "number");
        assert.strictEqual(typeof (await track(rawRun("/test/run"))), "number");
        assert.strictEqual(
            typeof (await track(rawRun("test/../test/run"))),
            "number"
        );
    });

    test("fullstacked/run resolves .. at the root", async () => {
        // path.resolve stops at the virtual root: the context starts in the root
        assert.strictEqual(typeof (await track(run("../.."))), "number");
    });

    test("refuses a directory outside the root", async () => {
        for (const directory of [
            "..",
            "../other",
            "/../other",
            "test/../../.."
        ]) {
            await assert.rejects(
                rawRun(directory),
                /outside the context's root/,
                directory
            );
        }
    });
});
