// fullstacked/pin: open links, the pinned list (core/internal/pins)
import assert from "node:assert";
import test, { suite } from "node:test";
import zlib from "node:zlib";
import pins, {
    parseOpenLink,
    linkFor,
    quoteArg,
    safeLink
} from "../../core/internal/bundle/lib/pin/index.ts";
import { readBuildScript } from "../../core/internal/bundle/lib/pin/build-plugins.ts";
import { splitShellArgs } from "../../shell/utils/args.ts";
import contexts from "../../core/internal/bundle/lib/contexts/index.ts";
import nodeFs from "node:fs";

// a 256×256 PNG, the smallest a pin takes
function png(size = 256) {
    const crcTable = Array.from({ length: 256 }, (_, n) => {
        let c = n;
        for (let k = 0; k < 8; k++)
            c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
        return c >>> 0;
    });
    const crc = (bytes: Uint8Array) => {
        let c = 0xffffffff;
        for (const b of bytes) c = crcTable[(c ^ b) & 0xff] ^ (c >>> 8);
        return (c ^ 0xffffffff) >>> 0;
    };
    const chunk = (type: string, data: Uint8Array) => {
        const out = Buffer.alloc(12 + data.length);
        out.writeUInt32BE(data.length, 0);
        out.write(type, 4, "latin1");
        Buffer.from(data).copy(out, 8);
        out.writeUInt32BE(
            crc(out.subarray(4, 8 + data.length)),
            8 + data.length
        );
        return out;
    };
    const header = Buffer.alloc(13);
    header.writeUInt32BE(size, 0);
    header.writeUInt32BE(size, 4);
    header.set([8, 6, 0, 0, 0], 8);
    const raw = Buffer.alloc((size * 4 + 1) * size, 0x80);
    for (let y = 0; y < size; y++) raw[y * (size * 4 + 1)] = 0;
    return new Uint8Array(
        Buffer.concat([
            Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
            chunk("IHDR", header),
            chunk("IDAT", zlib.deflateSync(raw)),
            chunk("IEND", new Uint8Array())
        ])
    );
}

suite("pin - open links", () => {
    test("both slash forms, encoding and params", () => {
        assert.deepStrictEqual(parseOpenLink("fullstacked://open/demo?x=1"), {
            action: "open",
            project: "demo",
            query: "x=1"
        });
        assert.deepStrictEqual(parseOpenLink("fullstacked:///open/demo"), {
            action: "open",
            project: "demo",
            query: ""
        });
        assert.deepStrictEqual(
            parseOpenLink("fullstacked://open/dock%20returns/?dock=3#x"),
            { action: "open", project: "dock returns", query: "dock=3" }
        );
        assert.deepStrictEqual(
            parseOpenLink("fullstacked://open/cloud%2Fws%2Fapp"),
            { action: "open", project: "cloud/ws/app", query: "" }
        );
        assert.deepStrictEqual(
            parseOpenLink("fullstacked:///run/cloud?project=x"),
            { action: "run", project: "cloud", query: "project=x" }
        );
        assert.strictEqual(
            linkFor("dock returns", "dock=3"),
            "fullstacked:///open/dock%20returns?dock=3"
        );
        assert.strictEqual(
            linkFor("cloud", "project=x", "run"),
            "fullstacked:///run/cloud?project=x"
        );
    });

    test("refuses other links and paths out of the projects root", () => {
        for (const link of [
            "fullstacked:///command/ls",
            "https://open/demo",
            "fullstacked://open/",
            "fullstacked://run/",
            "fullstacked://running/demo",
            "fullstacked://run/../x",
            "fullstacked://open/..",
            "fullstacked://open/../x",
            "fullstacked://open/%2E%2E/x",
            "fullstacked://open/a/../../x",
            "fullstacked://open//etc",
            "fullstacked://open/%2Fetc",
            "fullstacked://open/C:%5CWindows",
            "fullstacked://open/a%5Cb",
            "fullstacked://open/%ZZ"
        ]) {
            assert.strictEqual(parseOpenLink(link), null, link);
        }
    });
});

suite("pin - pinned list", () => {
    test("resolve reads a link for this context", async () => {
        const resolved = await pins.resolve("fullstacked://open/test/pin?x=1");
        assert.strictEqual(resolved.project, "test/pin");
        assert.strictEqual(resolved.directory, "/test/pin");
        assert.strictEqual(resolved.query, "x=1");
        assert.strictEqual(resolved.exists, true);
        assert.strictEqual(resolved.pin, null);
        assert.strictEqual(
            (await pins.resolve("fullstacked://open/nothing-here")).exists,
            false
        );
        await assert.rejects(
            pins.resolve("fullstacked:///command/ls"),
            /not a fullstacked:\/\/open/
        );
    });

    test("the Node CLI can't pin: no pin is left", async () => {
        await assert.rejects(
            pins.pin("fullstacked://open/test/pin", { icon: png() }),
            /not supported on this device/
        );
        assert.deepStrictEqual(
            (await pins.list()).filter((p) => p.project === "test/pin"),
            []
        );
    });

    test("refuses a link that isn't an open link, and bad icons", async () => {
        await assert.rejects(
            pins.pin("fullstacked:///command/ls"),
            /open link/
        );
        await assert.rejects(
            pins.pin("fullstacked://open/test/pin", { icon: "missing.png" }),
            /cannot read the icon missing.png/
        );
        await assert.rejects(
            pins.pin("fullstacked://open/test/pin", { icon: png(64) }),
            /64×64/
        );
        await assert.rejects(
            pins.pin("fullstacked://open/nothing-here", { icon: png() }),
            /no project at nothing-here/
        );
    });
});

suite("pin - open", () => {
    test("any other link is ignored", async () => {
        assert.deepStrictEqual(await pins.open("fullstacked:///command/ls"), {
            action: "ignored"
        });
    });

    test("an unpinned or missing project only gets a command to propose", async () => {
        const link = "fullstacked://open/test/pin?x=1&name=it's me";
        const result = await pins.open(link);
        assert.strictEqual(result.action, "prompt");
        const command = (result as any).command as string;
        assert.deepStrictEqual(splitShellArgs(command), [
            "fullstacked",
            "-l",
            "fullstacked://open/test/pin?x=1&name=it%27s%20me",
            "/test/pin"
        ]);
        assert.strictEqual(
            (await pins.open("fullstacked://open/nothing-here")).action,
            "prompt"
        );
    });

    test("a run link proposes run, never a build", async () => {
        const result = await pins.open("fullstacked:///run/test/pin?x=1");
        assert.strictEqual(result.action, "prompt");
        assert.deepStrictEqual(splitShellArgs((result as any).command), [
            "run",
            "-l",
            "fullstacked:///run/test/pin?x=1",
            "/test/pin"
        ]);
    });

    test("run -l runs a project shipped built, no sources, without a build", async () => {
        const dir = "test/pin/out/shipped";
        nodeFs.mkdirSync(`${dir}/out`, { recursive: true });
        nodeFs.writeFileSync(
            `${dir}/out/index.html`,
            "<!DOCTYPE html><p>built</p>"
        );
        // the Node host serves a window it opens: keep it closed
        const opened: number[] = [];
        const open = globalThis.fullstacked.open;
        globalThis.fullstacked.open = (ctx: number) => void opened.push(ctx);
        try {
            const { ctx, resumed } = await pins.runLink(
                "fullstacked:///run/test/pin/out/shipped?x=1",
                "/" + dir
            );
            assert.strictEqual(typeof ctx, "number");
            assert.strictEqual(resumed, false);
            assert.deepStrictEqual(opened, [ctx], "its window opened");
            assert.ok(
                (await contexts.find("/" + dir)).some((c) => c.id === ctx),
                "running in its directory"
            );
            await contexts.close(ctx);
        } finally {
            globalThis.fullstacked.open = open;
            nodeFs.rmSync("test/pin/out", { recursive: true, force: true });
        }
    });

    test("an open link builds with the plugins of the project's build script", async () => {
        const dir = "test/pin/out/styled";
        nodeFs.mkdirSync(dir, { recursive: true });
        const write = (scripts: object) =>
            nodeFs.writeFileSync(
                `${dir}/package.json`,
                JSON.stringify({ name: "styled", scripts })
            );
        const proposed = async () =>
            splitShellArgs(
                ((await pins.open(`fullstacked:///open/${dir}`)) as any).command
            );
        try {
            write({
                build: "npx fullstacked --build -p @fullstacked/tailwindcss ."
            });
            assert.deepStrictEqual(await proposed(), [
                "fullstacked",
                "-p",
                "@fullstacked/tailwindcss",
                "-l",
                `fullstacked:///open/${dir}`,
                "/" + dir
            ]);
            // a script it doesn't read: no plugins
            write({ build: "fullstacked -p ./mine.ts && rm -rf /" });
            assert.deepStrictEqual((await proposed()).slice(0, 2), [
                "fullstacked",
                "-l"
            ]);
            // a run link never builds
            const run = await pins.open(`fullstacked:///run/${dir}`);
            assert.ok(!(run as any).command.includes("-p"));
        } finally {
            nodeFs.rmSync("test/pin/out", { recursive: true, force: true });
        }
    });

    test("command line quoting", () => {
        assert.strictEqual(safeLink(`a'b"c\\d e`), "a%27b%22c%5Cd%20e");
        for (const arg of ["plain", "/a b", "it's", `say "it's"`, "a&&b"]) {
            assert.deepStrictEqual(splitShellArgs(quoteArg(arg)), [arg], arg);
        }
    });
});

suite("pin - build scripts", () => {
    test("reads a single fullstacked command with @fullstacked plugins", () => {
        const read = (script: string) => readBuildScript(script);
        assert.deepStrictEqual(
            read("npx fullstacked --build -p @fullstacked/tailwindcss ."),
            { ok: true, plugins: ["@fullstacked/tailwindcss"] }
        );
        assert.deepStrictEqual(
            read(
                "fullstacked -b --plugin @fullstacked/sass -p @fullstacked/tailwindcss"
            ),
            {
                ok: true,
                plugins: ["@fullstacked/sass", "@fullstacked/tailwindcss"]
            }
        );
        assert.deepStrictEqual(read("fullstacked"), { ok: true, plugins: [] });
    });

    test("refuses anything else", () => {
        for (const script of [
            "fullstacked -b && rm -rf /",
            "fullstacked -b; echo",
            "fullstacked -b | tee log",
            "fullstacked -b > out",
            "fullstacked -p $(evil)",
            "fullstacked -p `evil`",
            "fullstacked -p $PLUGIN",
            "NODE_ENV=x fullstacked -b",
            "vite build",
            "fullstacked -b -w",
            "fullstacked -p ./plugin.ts",
            "fullstacked -p tailwindcss",
            "fullstacked -p @other/tailwindcss",
            "fullstacked -p",
            "fullstacked src",
            "fullstacked . ."
        ]) {
            assert.strictEqual(readBuildScript(script).ok, false, script);
        }
    });
});
