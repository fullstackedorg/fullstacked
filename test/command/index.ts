import assert from "node:assert";
import child_process from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test, { after, before, beforeEach, suite } from "node:test";
import {
    resetGitServer,
    startGitServer,
    stopGitServer
} from "../git/server.ts";

// `fullstacked git` and `fullstacked npm`, as an agent runs them: the built
// CLI, in a folder of the computer, without a terminal.

const cli = path.resolve("platform/node/index.js");
let base: string;
let home: string;
let folder: string;

/** The computer's environment, with a home of the test's own */
function environment() {
    return {
        ...process.env,
        HOME: home,
        USERPROFILE: home,
        APPDATA: path.join(home, "AppData"),
        XDG_CONFIG_HOME: path.join(home, ".config"),
        NODE_V8_COVERAGE: ""
    };
}

type Result = { code: number; out: string; err: string };

function run(
    command: string,
    args: string[],
    cwd: string,
    env: Record<string, string> = {}
): Promise<Result> {
    const child = child_process.spawn(command, args, {
        cwd,
        env: { ...environment(), ...env },
        stdio: ["ignore", "pipe", "pipe"]
    });
    const result: Result = { code: -1, out: "", err: "" };
    child.stdout.on("data", (chunk) => (result.out += chunk));
    child.stderr.on("data", (chunk) => (result.err += chunk));
    return new Promise((resolve, reject) => {
        child.on("error", reject);
        child.on("close", (code) => resolve({ ...result, code: code ?? -1 }));
    });
}

const fullstacked = (args: string[], cwd = folder) =>
    run(process.execPath, [cli, ...args], cwd);

/** What it prints, once it succeeded */
async function succeeds(args: string[], cwd = folder) {
    const { code, out, err } = await fullstacked(args, cwd);
    assert.strictEqual(code, 0, `${args.join(" ")}: ${err}`);
    return out;
}

async function fails(args: string[], message: RegExp, cwd = folder) {
    const { code, err } = await fullstacked(args, cwd);
    assert.notStrictEqual(code, 0, `${args.join(" ")} succeeded`);
    assert.match(err, message);
}

/** What the computer's own git says of it */
const realGit = (args: string[], cwd = folder) =>
    child_process
        .execFileSync("git", args, { cwd, env: environment() })
        .toString();

const write = (file: string, content: string) => {
    const to = path.join(folder, file);
    fs.mkdirSync(path.dirname(to), { recursive: true });
    fs.writeFileSync(to, content);
};

const read = (file: string) => fs.readFileSync(path.join(folder, file), "utf8");

suite("command line", () => {
    before(() => {
        base = fs.realpathSync(
            fs.mkdtempSync(path.join(os.tmpdir(), "fullstacked-command-"))
        );
    });
    beforeEach(() => {
        const test = fs.mkdtempSync(path.join(base, "test-"));
        home = path.join(test, "home");
        folder = path.join(test, "folder");
        fs.mkdirSync(home);
        fs.mkdirSync(folder);
        fs.writeFileSync(
            path.join(home, ".gitconfig"),
            "# mine\n[user]\n\tname = Test\n\temail = test@example.com\n"
        );
    });
    after(() => fs.rmSync(base, { recursive: true, force: true }));

    suite("git", () => {
        const git = (...args: string[]) => succeeds(["git", ...args]);

        test("commits, and real git agrees", async () => {
            await git("init");
            assert.match(await git("status"), /No commits yet/);
            write("a.txt", "one\n");
            write("sub/b.txt", "b\n");
            await git("add", ".");
            assert.strictEqual(
                await git("status", "-s"),
                "A  a.txt\nA  sub/b.txt\n"
            );
            await git("commit", "-m", "first", "-m", "body");
            assert.strictEqual(
                realGit(["log", "--format=%an <%ae>%n%B"]).trim(),
                "Test <test@example.com>\nfirst\n\nbody"
            );
            assert.strictEqual(realGit(["status", "--porcelain"]), "");

            write("a.txt", "one\ntwo\n");
            fs.rmSync(path.join(folder, "sub/b.txt"));
            write("new file.txt", "new\n");
            write("packages/a/index.js", "a\n");
            write("packages/b/index.js", "b\n");
            const porcelain = (text: string) => text.replace(/"/g, "");
            assert.strictEqual(
                await git("status", "--porcelain"),
                porcelain(realGit(["status", "--porcelain"]))
            );
            fs.rmSync(path.join(folder, "packages"), { recursive: true });
            // -a leaves the files git doesn't follow
            await git("commit", "-am", "second");
            assert.strictEqual(await git("status", "-s"), "?? new file.txt\n");
            assert.strictEqual(
                await git("log", "--oneline"),
                realGit(["log", "--format=%h %s"])
            );
            assert.strictEqual(
                await git("rev-parse", "HEAD~1"),
                realGit(["rev-parse", "HEAD~1"])
            );
        });

        test("diff is a patch real git applies", async () => {
            await git("init");
            write("a.txt", "one\ntwo\nthree\n");
            write("gone.txt", "gone");
            write("image.bin", "\0\x01");
            await git("add", "-A");
            await git("commit", "-m", "first");
            assert.strictEqual(await git("diff"), "");

            write("a.txt", "one\n2\nthree\nfour");
            fs.rmSync(path.join(folder, "gone.txt"));
            const patch = await git("diff");
            assert.strictEqual(
                await git("diff", "--name-status"),
                realGit(["diff", "--name-status"])
            );
            assert.ok(
                (await git("diff", "--stat")).endsWith(
                    realGit(["diff", "--shortstat"])
                )
            );
            assert.strictEqual(
                (await fullstacked(["git", "diff", "--quiet"])).code,
                1
            );
            assert.doesNotMatch(await git("diff", "--", "gone.txt"), /a\.txt/);

            realGit(["checkout", "--", "."]);
            write("../change.patch", patch);
            realGit(["apply", "../change.patch"]);
            assert.strictEqual(read("a.txt"), "one\n2\nthree\nfour");
            assert.ok(!fs.existsSync(path.join(folder, "gone.txt")));

            await git("add", "a.txt");
            assert.strictEqual(
                await git("diff", "--staged", "--name-only"),
                "a.txt\n"
            );
            write("image.bin", "\0\x02");
            assert.match(await git("diff", "image.bin"), /Binary files/);
        });

        test("restore keeps what is staged", async () => {
            await git("init");
            write("a.txt", "one\n");
            await git("add", ".");
            await git("commit", "-m", "first");
            write("a.txt", "two\n");
            await git("add", "a.txt");
            write("a.txt", "three\n");
            assert.strictEqual(await git("status", "-s"), "MM a.txt\n");
            await fails(["git", "restore", "a.txt"], /has staged changes too/);
            assert.strictEqual(read("a.txt"), "three\n");

            await git("restore", "--staged", "a.txt");
            assert.strictEqual(await git("status", "-s"), " M a.txt\n");
            assert.strictEqual(read("a.txt"), "three\n");
            await git("checkout", "--", "a.txt");
            assert.strictEqual(read("a.txt"), "one\n");
        });

        test("branches, merge and reset", async () => {
            await git("init");
            write("a.txt", "one\n");
            await git("add", ".");
            await git("commit", "-m", "first");
            const main = (await git("branch", "--show-current")).trim();

            await git("checkout", "-b", "feature");
            write("b.txt", "b\n");
            await git("add", "b.txt");
            await git("commit", "-m", "second");
            await git("switch", main);
            assert.ok(!fs.existsSync(path.join(folder, "b.txt")));
            await fails(["git", "branch", "-d", "feature"], /isn't merged/);

            // merging would write over it
            write("a.txt", "mine\n");
            await fails(["git", "merge", "feature"], /commit your changes/);
            assert.strictEqual(read("a.txt"), "mine\n");
            await git("restore", "a.txt");
            await git("merge", "feature");
            assert.strictEqual(read("b.txt"), "b\n");
            await git("branch", "-d", "feature");
            assert.strictEqual(await git("branch"), `* ${main}\n`);

            await git("reset", "--soft", "HEAD~1");
            assert.strictEqual(await git("status", "-s"), "A  b.txt\n");
            await git("reset", "--", "b.txt");
            assert.strictEqual(await git("status", "-s"), "?? b.txt\n");
            await git("reset", "--hard");
            assert.strictEqual(realGit(["log", "--format=%s"]), "first\n");
        });

        test("works from a subfolder, and with paths anywhere", async () => {
            const elsewhere = path.join(folder, "..", "elsewhere");
            await git("init", elsewhere);
            assert.ok(fs.existsSync(path.join(elsewhere, ".git")));
            await git("init");
            write("sub/deep/c.txt", "c\n");
            const deep = path.join(folder, "sub", "deep");
            await succeeds(["git", "add", "c.txt"], deep);
            assert.strictEqual(
                await succeeds(["git", "status", "-s"], deep),
                "A  c.txt\n"
            );
            assert.strictEqual(
                await succeeds(["git", "-C", folder, "status", "-s"], home),
                "A  sub/deep/c.txt\n"
            );
            await fails(["git", "status"], /is not in a git repository/, home);
        });

        test("clone, push, fetch and pull", async () => {
            const remote = path.join(folder, "..", "remote.git");
            realGit(["init", "-q", "--bare", "-b", "main", remote]);
            await git("init");
            write("a.txt", "one\n");
            await git("add", ".");
            await git("commit", "-m", "first");
            await fails(["git", "push"], /there is no remote/);
            await git("remote", "add", "origin", remote);
            await git("branch", "other");
            await git("push", "-u", "origin", "main");
            // only the branch asked for
            assert.strictEqual(
                realGit(["branch", "--format=%(refname:short)"], remote),
                "main\n"
            );

            const clone = path.join(folder, "..", "clone");
            fs.mkdirSync(clone);
            await succeeds(["git", "clone", "../remote.git", "."], clone);
            fs.writeFileSync(path.join(clone, "b.txt"), "b\n");
            await succeeds(["git", "add", "b.txt"], clone);
            await succeeds(["git", "commit", "-m", "second"], clone);
            await succeeds(["git", "push"], clone);
            await fails(
                ["git", "clone", "../remote.git", "."],
                /isn't empty/,
                clone
            );

            await git("fetch");
            assert.strictEqual(
                await git("log", "-1", "--oneline", "origin/main"),
                realGit(["log", "-1", "--format=%h %s"], remote)
            );
            assert.ok(!fs.existsSync(path.join(folder, "b.txt")));
            await git("pull");
            assert.strictEqual(read("b.txt"), "b\n");
        });

        test("push --delete deletes branches on the remote", async () => {
            const remote = path.join(folder, "..", "remote.git");
            realGit(["init", "-q", "--bare", "-b", "main", remote]);
            await git("init");
            write("a.txt", "one\n");
            await git("add", ".");
            await git("commit", "-m", "first");
            await git("remote", "add", "origin", remote);
            await git("push", "origin", "main");
            const names = ["one", "two", "three", "four"];
            for (const name of names) {
                await git("branch", name);
                await git("push", "origin", name);
            }
            // origin's branches known here in packed-refs too
            realGit(["pack-refs", "--all"]);
            const left = () =>
                realGit(["branch", "--format=%(refname:short)"], remote);

            await git("push", "origin", "--delete", "one", "two");
            assert.strictEqual(left(), "four\nmain\nthree\n");
            await git("push", "-d", "origin", "three");
            await git("push", "origin", ":four");
            assert.strictEqual(left(), "main\n");
            assert.strictEqual(
                realGit(["branch", "-r", "--format=%(refname:short)"]),
                "origin/main\n"
            );
            // the ones here stay
            assert.match(await git("branch"), /four[^]*one[^]*three[^]*two/);

            for (const [args, message] of [
                [["origin", "--delete", "one"], /origin has no branch .* one/],
                [["origin", "--delete"], /delete which\?/],
                [["--delete", "one"], /origin is the only remote/],
                [["origin", "--delete", ":one"], /only the names/],
                [["origin", ":"], /only the names/],
                [["origin", "main", ":one"], /only the names/],
                [["-u", "origin", ":one"], /--set-upstream/],
                [["origin", "main", "one"], /one branch at a time/]
            ] as [string[], RegExp][]) {
                await fails(["git", "push", ...args], message);
            }
            assert.strictEqual(left(), "main\n");
        });

        test("the environment says who commits", async () => {
            await git("init");
            await fails(["git", "log"], /no commit yet on main/);
            write("a.txt", "a\n");
            await git("add", ".");
            const { code, err } = await run(
                process.execPath,
                [cli, "git", "commit", "-m", "One"],
                folder,
                {
                    GIT_AUTHOR_NAME: "Someone",
                    GIT_AUTHOR_EMAIL: "someone@example.com"
                }
            );
            assert.strictEqual(code, 0, err);
            assert.strictEqual(
                realGit(["log", "--format=%an <%ae>"]),
                "Someone <someone@example.com>\n"
            );
        });

        test("commit --author, tags and lfs patterns", async () => {
            await git("init");
            write("a.txt", "a\n");
            await git("add", ".");
            await fails(
                ["git", "commit", "-m", "x", "--author", "me"],
                /takes/
            );
            await git("commit", "-m", "One", "--author", "Me <me@example.com>");
            assert.strictEqual(
                realGit(["log", "--format=%an <%ae>"]),
                "Me <me@example.com>\n"
            );
            realGit(["tag", "v1"]);
            assert.strictEqual(await git("tag"), "v1\n");

            await git("lfs", "track", "*.bin", "a b.dat");
            assert.match(
                await git("lfs", "track", "*.bin"),
                /already supported/
            );
            const lfs = "filter=lfs diff=lfs merge=lfs -text\n";
            assert.strictEqual(
                read(".gitattributes"),
                `*.bin ${lfs}a[[:space:]]b.dat ${lfs}`
            );
            await git("lfs", "untrack", "*.bin");
            assert.strictEqual(
                read(".gitattributes"),
                `a[[:space:]]b.dat ${lfs}`
            );
        });

        test("config", async () => {
            assert.strictEqual(await git("config", "user.name"), "Test\n");
            await git("config", "--global", "user.name", "Other");
            assert.strictEqual(await git("config", "user.name"), "Other\n");
            const file = path.join(home, ".gitconfig");
            assert.match(fs.readFileSync(file, "utf8"), /^# mine\n/);
            assert.strictEqual(realGit(["config", "user.name"]), "Other\n");
            await git("init");
            await git("config", "user.name", "Here");
            assert.strictEqual(await git("config", "user.name"), "Here\n");
            assert.strictEqual(
                (await fullstacked(["git", "config", "no.key"])).code,
                1
            );
        });

        test("refuses what it doesn't do", async () => {
            await git("init");
            await fails(["git", "rebase"], /rebase isn't supported/);
            await fails(["git", "status", "--ignored"], /--ignored isn't/);
            await fails(["git", "commit", "-m"], /-m needs a value/);
            await fails(["git", "commit", "-m", "x"], /nothing is staged/);
            await fails(["git", "add", "none.txt"], /no file matches/);
            await fails(
                ["git", "clone", "git@github.com:owner/repo.git"],
                /https:\/\/github\.com\/owner\/repo\.git/
            );
        });
    });

    suite("git sign-in", () => {
        let origin: string;
        before(async () => {
            origin = (await startGitServer()).origin;
            resetGitServer();
        });
        after(stopGitServer);

        test("saved credentials are the CLI's", async () => {
            const { host } = new URL(origin);
            await fails(
                ["git", "clone", `${origin}/test`, "."],
                new RegExp(`${host} asks for a sign-in`)
            );
            assert.deepStrictEqual(fs.readdirSync(folder), []);

            const config =
                process.platform === "darwin"
                    ? path.join(home, "Library", "Application Support")
                    : process.platform === "win32"
                      ? path.join(home, "AppData")
                      : path.join(home, ".config");
            fs.mkdirSync(path.join(config, "fullstacked"), {
                recursive: true
            });
            fs.writeFileSync(
                path.join(config, "fullstacked", "git-credentials"),
                `https://test:testing@${host}\n`
            );
            await succeeds(["git", "clone", `${origin}/test`, "."]);
            write("more.txt", "more\n");
            await succeeds(["git", "add", "."]);
            await succeeds(["git", "commit", "-m", "more"]);
            await succeeds(["git", "push"]);
            // the repository keeps no password
            assert.doesNotMatch(read(".git/config"), /testing/);
        });
    });

    suite("npm", () => {
        const npm = (...args: string[]) => succeeds(["npm", ...args]);
        const manifest = () => JSON.parse(read("package.json"));

        test("installs, and runs the commands of packages", async () => {
            await fails(["npm", "install"], /there is no .*package\.json/);
            await npm("init", "-y");
            await npm("install", "-D", "semver@7");
            assert.ok(manifest().devDependencies.semver);
            assert.match(await npm("exec", "semver", "1.2.3"), /^1\.2\.3/);
            await fails(["npm", "exec", "nothing"], /install it first/);
            await npm("ci");
            await npm("uninstall", "semver");
            assert.ok(!fs.existsSync(path.join(folder, "node_modules/semver")));
            await fails(["npm", "install", "-g", "semver"], /-g isn't/);
        });

        test("runs scripts, with node and this fullstacked", async () => {
            write(
                "args.js",
                "console.log(JSON.stringify(process.argv.slice(2)));"
            );
            write("fail.js", "process.exit(3);");
            write(
                "package.json",
                JSON.stringify({
                    scripts: {
                        pretest: "node args.js before",
                        test: "node args.js",
                        fail: "node fail.js",
                        version: "fullstacked --version"
                    }
                })
            );
            assert.match(
                await npm("test", "--", "a b", "--c"),
                /^\["before"\]\s+\["a b","--c"\]\s*$/
            );
            assert.strictEqual(
                (await fullstacked(["npm", "run", "fail"])).code,
                3
            );
            assert.match(await npm("run", "version"), /^FullStacked v/);
            await fails(["npm", "start"], /no script start/);
            assert.match(await npm("run"), /^pretest\n/);
        });

        // what the app's shell does: its own commands run the lines
        test("runs scripts where an app says", async () => {
            const scripts = {
                prehello: "one",
                hello: "two",
                other: "three",
                old: "npx fullstacked ."
            };
            write("package.json", JSON.stringify({ scripts }));
            write(
                "app.ts",
                `import { execute } from "fullstacked";
                let printed = "";
                const stream = { write: (text: string) => (printed += text) };
                const stdio = [stream, stream, stream];
                const lines: string[] = [];
                const scripts = {
                    commands: () => ["mine"],
                    run: async (line: string) => {
                        lines.push(line);
                        return line === "three" ? 4 : 0;
                    }
                };
                const npm = (args: string[], options = {}) =>
                    execute(["fullstacked", "npm", ...args], { stdio, ...options });
                const codes = [
                    await npm(["run", "hello", "--", "a b"], { scripts }),
                    await npm(["run", "other"], { scripts }),
                    await npm(["exec", "mine", "x"], { scripts }),
                    await npm(["run", "hello"])
                ];
                const before = printed;
                printed = "";
                await npm(["run", "old"], { scripts });
                console.log(JSON.stringify({ lines, codes, before, old: printed }));`
            );
            const { lines, codes, before, old } = JSON.parse(
                await succeeds(["-f", "app.ts"])
            );
            const quote = process.platform === "win32" ? '"' : "'";
            assert.deepStrictEqual(lines, [
                "one",
                `two ${quote}a b${quote}`,
                "three",
                "mine x",
                "npx fullstacked ."
            ]);
            assert.doesNotMatch(before, /deprecated/);
            assert.match(old, /npx fullstacked is deprecated/);
            assert.deepStrictEqual(codes, [0, 4, 0, 1]);
        });
    });
});
