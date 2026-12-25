import { afterEach, beforeEach, suite, test } from "node:test";
import assert from "node:assert";
import { authenticate } from "../../core/internal/bundle/lib/auth/index.ts";

// authenticate() in a page of an app: a window that opens pages and hears their answers
suite("auth", () => {
    const names = ["window", "screen", "fullstacked"] as const;
    const before = names.map((name) =>
        Object.getOwnPropertyDescriptor(globalThis, name)
    );
    let opened: string[];
    let page: EventTarget & { parent?: unknown };

    const answer = (data: unknown, source: unknown = null) => {
        page.dispatchEvent(
            Object.assign(new Event("message"), { data, source })
        );
    };

    beforeEach(() => {
        opened = [];
        page = Object.assign(new EventTarget(), {
            open: (url: string): void => {
                opened.push(url);
            }
        });
        const values = {
            window: page,
            screen: { width: 1000, height: 800 },
            fullstacked: globalThis.fullstacked ?? {}
        };
        for (const name of names) {
            Object.defineProperty(globalThis, name, {
                value: values[name],
                configurable: true,
                writable: true
            });
        }
    });

    afterEach(() => {
        names.forEach((name, i) => {
            if (before[i]) Object.defineProperty(globalThis, name, before[i]);
            else delete (globalThis as any)[name];
        });
    });

    test("opens the page with auth=1 and resolves with its answer", async () => {
        const result = authenticate("https://accounts.example.com/?a=b");
        assert.deepEqual(opened, ["https://accounts.example.com/?a=b&auth=1"]);
        answer({ code: "1" });
        assert.deepEqual(await result, { code: "1" });
    });

    test("rejects with the error the app posts", async () => {
        const result = authenticate("https://accounts.example.com/");
        answer(new Error("Authentication Canceled"));
        await assert.rejects(result, /Authentication Canceled/);
    });

    test("a next sign-in rejects the one still waiting", async () => {
        const first = authenticate("https://accounts.example.com/1");
        const second = authenticate("https://accounts.example.com/2");
        await assert.rejects(first, /Authentication cancelled/);
        answer({ code: "2" });
        assert.deepEqual(await second, { code: "2" });
    });

    test("ignores what the page's own frames post", async () => {
        const result = authenticate("https://accounts.example.com/");
        answer({ code: "frame" }, { parent: page });
        answer({ code: "page" });
        assert.deepEqual(await result, { code: "page" });
    });
});
