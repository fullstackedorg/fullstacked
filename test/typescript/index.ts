import assert from "node:assert";
import fs from "node:fs";
import path from "node:path";
import test, { after, before, suite } from "node:test";
import { execute } from "../../core/internal/bundle/lib/fullstacked/index.ts";
import {
    tsc,
    version
} from "../../core/internal/bundle/lib/typescript/index.ts";

const folder = "test/typescript/out";
const index = path.join(folder, "index.ts");
const VALID = "export const n: number = 1;\n";
const INVALID = 'export const n: number = "one";\n';

suite("typescript", () => {
    before(() => {
        fs.mkdirSync(folder, { recursive: true });
        fs.writeFileSync(
            path.join(folder, "tsconfig.json"),
            JSON.stringify({
                compilerOptions: { noEmit: true, lib: ["ES2022"], types: [] }
            })
        );
        fs.writeFileSync(index, VALID);
    });
    after(() => fs.rmSync(folder, { recursive: true, force: true }));

    // fullstacked tsc, with its output in `written`
    const command = async (args: string[], terminal = {}) => {
        let written = "";
        const stdout = {
            write: (text: string) => (written += text),
            ...terminal
        };
        const code = await execute(["fullstacked", "tsc", ...args], {
            stdio: [null, stdout, stdout]
        });
        return { code, written };
    };

    test("version is a stable release", async () => {
        assert.match(await version(), /^\d+\.\d+\.\d+$/);
    });

    test("tsc resolves with the status and the output", async () => {
        assert.deepStrictEqual(await tsc([], { cwd: folder }), {
            status: 0,
            output: ""
        });
        fs.writeFileSync(index, INVALID);
        const { status, output } = await tsc([], { cwd: folder });
        fs.writeFileSync(index, VALID);
        assert.notStrictEqual(status, 0);
        assert.match(output, /^index\.ts\(1,14\): error TS2322/);
    });

    test("tsc has the types of fullstacked/*", async () => {
        fs.writeFileSync(
            index,
            `import * as git from "fullstacked/git";
            import type { GitCommit } from "fullstacked/git";
            export const commits: GitCommit[] = await git.log(".", 10);
            export const wrong: number = await git.log(".");`
        );
        const { output } = await tsc(
            ["--module", "esnext", "--target", "esnext"],
            { cwd: folder }
        );
        fs.writeFileSync(index, VALID);
        assert.match(output, /^index\.ts\(4,\d+\): error TS2322/);
        assert.strictEqual(output.match(/error TS/g).length, 1, output);
    });

    test("--watch checks again on a change, until its signal", async () => {
        const stop = new AbortController();
        let output = "";
        let changed = false;
        const { status } = await tsc(["--watch"], {
            cwd: folder,
            signal: stop.signal,
            onOutput: (text) => {
                output += text;
                if (!changed && output.includes("Found 0 errors")) {
                    changed = true;
                    fs.writeFileSync(index, INVALID);
                }
                if (output.includes("Found 1 error")) stop.abort();
            }
        });
        fs.writeFileSync(index, VALID);
        assert.strictEqual(status, 130);
        assert.match(output, /TS2322/);
    });

    test("a signal aborted already runs nothing", async () => {
        const signal = AbortSignal.abort();
        const { status, output } = await tsc(["--version"], { signal });
        assert.deepStrictEqual([status, output], [130, ""]);
    });

    test("fullstacked tsc hands over tsc's options and exit status", async () => {
        const shown = await command(["--version"]);
        assert.strictEqual(shown.code, 0);
        assert.strictEqual(shown.written, `Version ${await version()}\n`);

        assert.strictEqual((await command(["-p", folder])).code, 0);
        fs.writeFileSync(index, INVALID);
        const failed = await command(["-p", folder]);
        // the shell's: colors, and \r to go back to the first column
        const terminal = await command(["-p", folder], {
            isTTY: true,
            columns: 80
        });
        fs.writeFileSync(index, VALID);
        assert.notStrictEqual(failed.code, 0);
        assert.ok(!failed.written.includes("\x1b["));
        assert.ok(terminal.written.includes("\x1b["));
        assert.ok(!/[^\r]\n/.test(terminal.written));
    });
});
