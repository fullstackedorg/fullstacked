import assert from "node:assert";
import child_process from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import type net from "node:net";
import os from "node:os";
import path from "node:path";
import test, { after, before, suite } from "node:test";
import { execute } from "../../core/internal/bundle/lib/fullstacked/index.ts";
import { verifyFullStackedCloudCommand } from "../../core/internal/bundle/lib/fullstacked/signature.ts";

// Scripts by their name, `-f` and `exec`: the built CLI, in a folder of the
// computer, without a terminal.

const cli = path.resolve("platform/node/index.js");
let folder: string;

const printsArguments = `import process from "node:process";
console.log(JSON.stringify(process.argv));`;

const files = {
    "auth.ts": printsArguments,
    "tools/seed.js": printsArguments,
    // a folder goes before a script of the same name
    "both.ts": `console.log("the script");`,
    "both/index.ts": `console.log("the project");`,
    "node_modules/pkg/package.json": `{"name":"pkg","version":"1.0.0"}`,
    "node_modules/pkg/run.js": printsArguments
};

before(() => {
    folder = fs.mkdtempSync(path.join(os.tmpdir(), "fullstacked-script-"));
    for (const [name, contents] of Object.entries(files)) {
        const file = path.join(folder, name);
        fs.mkdirSync(path.dirname(file), { recursive: true });
        fs.writeFileSync(file, contents);
    }
});
after(() => fs.rmSync(folder, { recursive: true, force: true }));

function fullstacked(...args: string[]) {
    const child = child_process.spawn(process.execPath, [cli, ...args], {
        cwd: folder,
        env: { ...process.env, NODE_V8_COVERAGE: "" },
        stdio: ["ignore", "pipe", "pipe"]
    });
    let out = "";
    let err = "";
    child.stdout.on("data", (chunk) => (out += chunk));
    child.stderr.on("data", (chunk) => (err += chunk));
    return new Promise<{ code: number | null; out: string; err: string }>(
        (resolve) =>
            child.on("close", (code) =>
                resolve({ code, out: out.trim(), err: err.trim() })
            )
    );
}

async function runs(args: string[], expected: string[]) {
    const { code, out, err } = await fullstacked(...args);
    assert.strictEqual(code, 0, `${args.join(" ")}: ${err}`);
    assert.deepStrictEqual(JSON.parse(out), expected);
}

async function fails(args: string[], message: RegExp) {
    const { code, out, err } = await fullstacked(...args);
    assert.strictEqual(code, 1, args.join(" "));
    assert.match(out + err, message);
}

suite("fullstacked <script>", () => {
    test("a file, with or without its extension", async () => {
        await runs(["auth"], []);
        await runs(["auth.ts"], []);
        await runs(["./auth"], []);
        await runs(["tools/seed"], []);
    });

    test("what follows the script is the script's", async () => {
        await runs(
            ["-e", "A=1", "auth", "agent", "-n", "--build", "-h"],
            ["agent", "-n", "--build", "-h"]
        );
        await runs(["-f", "auth", "-f", "b"], ["-f", "b"]);
        await runs(["--file=auth.ts", "-v"], ["-v"]);
    });

    test("a folder first, whose options go anywhere", async () => {
        for (const args of [
            ["both", "--build"],
            ["--build", "both"]
        ]) {
            const { code, out, err } = await fullstacked(...args);
            assert.strictEqual(code, 0, err);
            assert.match(out, /Build complete/);
        }
        const { out } = await fullstacked("-f", "both.ts");
        assert.strictEqual(out, "the script");
    });

    test("only -f looks in packages", async () => {
        await runs(["-f", "pkg/run.js", "x"], ["x"]);
        await fails(["pkg/run.js"], /isn't a command, a folder or a script/);
    });

    test("says what it tried", async () => {
        await fails(["nope"], /tried nope, nope\.ts, nope\.tsx, nope\.js/);
        await fails(["-f", "nope"], /file not found: nope/);
        await fails(["-f", "tools"], /is a directory: drop -f/);
        await fails(["-f"], /-f needs a file/);
        await fails(["--build", "auth"], /--build is for a project/);
    });
});

suite("fullstacked exec", () => {
    let server: http.Server;
    let host: string;

    before(async () => {
        server = http.createServer((request, response) => {
            const { pathname } = new URL(request.url!, "http://localhost");
            if (pathname === "/missing") response.statusCode = 404;
            response.end(printsArguments);
        });
        await new Promise<void>((resolve) =>
            server.listen(0, "127.0.0.1", resolve)
        );
        const { port } = server.address() as net.AddressInfo;
        host = `http://127.0.0.1:${port}`;
    });
    after(() => server.close());

    test("a file, by its name too", async () => {
        await runs(["exec", "auth", "a b", "-c"], ["a b", "-c"]);
        await fails(["exec", "nope"], /isn't a file or a URL/);
        await fails(["exec", "./nope.ts"], /isn't a file or a URL/);
    });

    test("a URL, once told yes, leaves nothing behind", async () => {
        const before = fs.readdirSync(folder);
        await runs(["exec", "-y", host, "a", "-c"], ["a", "-c"]);
        await runs(["exec", `${host}/install.js`, "--yes"], []);
        assert.deepStrictEqual(fs.readdirSync(folder), before);
        await fails(["exec", host], /--yes is needed/);
        await fails(["exec", "-y", `${host}/missing`], /answered 404/);
    });

    // a script asks where it installs: anywhere on the computer
    test("works outside of the folder", async () => {
        const elsewhere = fs.mkdtempSync(path.join(os.tmpdir(), "elsewhere-"));
        const file = path.join(elsewhere, "written.txt");
        const script = `import fs from "node:fs";
import process from "node:process";
fs.writeFileSync(process.argv[0], "here");`;
        fs.writeFileSync(path.join(folder, "write.ts"), script);
        // no drive in the runtime's paths
        const { code, err } = await fullstacked(
            "exec",
            "write",
            file.replace(/^[a-z]:/i, "").replaceAll("\\", "/")
        );
        assert.strictEqual(code, 0, err);
        assert.strictEqual(fs.readFileSync(file, "utf8"), "here");
        fs.rmSync(elsewhere, { recursive: true });
    });

    test("an app's shell asks the same way", async () => {
        const shellThat = (answer: string) => {
            let printed = "";
            const shell = {
                columns: 80,
                write: (text: string) => (printed += text),
                captureInput: (type: (keys: string) => void) =>
                    setTimeout(() => type(answer)),
                releaseInput: () => {}
            };
            return { stdio: [shell, shell, shell], printed: () => printed };
        };
        const url = `${host}/missing`;
        for (const [answer, code, message] of [
            ["\r", 1, /answered 404/],
            ["y\r", 1, /answered 404/],
            ["n\r", 0, /Download and execute from/],
            ["\x03", 1, /\^C/]
        ] as const) {
            const { stdio, printed } = shellThat(answer);
            const command = ["fullstacked", "exec", url];
            assert.strictEqual(await execute(command, { stdio }), code);
            assert.match(printed(), message);
            assert.strictEqual(/404/.test(printed()), /404/.test(`${message}`));
        }
    });
});

suite("commands signed by FullStacked Cloud", () => {
    const { publicKey, privateKey } = crypto.generateKeyPairSync("ed25519");
    const raw = publicKey.export({ format: "der", type: "spki" }).subarray(-32);
    const key = Buffer.from(raw).toString("hex");
    // (this suite can start minutes after its file was loaded)
    const later = Math.floor(Date.now() / 1000) + 3600;

    function sign(url: string, ...args: string[]) {
        const unsigned = new URL(url).toString();
        const message = JSON.stringify(["exec", unsigned, ...args]);
        const signature = crypto
            .sign(null, Buffer.from(message), privateKey)
            .toString("hex");
        const signed = new URL(unsigned);
        signed.searchParams.set("sig", signature);
        return ["exec", signed.toString(), ...args];
    }

    test("the whole command is signed", () => {
        const command = sign(`https://i.example.com/?exp=${later}`, "-d", "x");
        const valid = (command: string[]) =>
            verifyFullStackedCloudCommand(command, key);
        assert.ok(valid(command));
        assert.ok(!valid([...command, "-y"]));
        assert.ok(!valid(command.slice(0, -1)));
        assert.ok(!valid([...command, command[1]]));
        assert.ok(!valid(command.map((arg) => arg.replace("i.ex", "j.ex"))));
        assert.ok(!verifyFullStackedCloudCommand(command));
    });

    test("over https, and for a time", () => {
        for (const url of [
            `https://i.example.com/?exp=${later - 7200}`,
            `https://i.example.com/`,
            `http://i.example.com/?exp=${later}`
        ]) {
            assert.ok(!verifyFullStackedCloudCommand(sign(url), key), url);
        }
    });
});
