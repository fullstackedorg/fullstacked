import { after, before, beforeEach, suite, test } from "node:test";
import child_process from "node:child_process";
import fs from "node:fs";
import git from "../../core/internal/bundle/lib/git/index.ts";
import plugin from "../../core/internal/bundle/lib/plugin/index.ts";
import assert from "node:assert";
import { resetGitServer, startGitServer, stopGitServer } from "./server.ts";

const testDirectory = "test/git/test";
let origin: string;
let gitAuth: Awaited<ReturnType<typeof plugin.register>>;

async function resetRepositories() {
    if (fs.existsSync(testDirectory)) {
        await fs.promises.rm(testDirectory, {
            recursive: true,
            force: true,
            maxRetries: 10,
            retryDelay: 100
        });
    }
    resetGitServer();
}

async function cloneRepository(
    name: "test" | "empty",
    directory = testDirectory
) {
    await (await git.clone(`${origin}/${name}`, directory)).promise();
    child_process.execSync(
        `git remote set-url origin ${origin.replace("//", "//test:testing@")}/${name}`,
        {
            cwd: directory,
            stdio: "ignore"
        }
    );
}

suite("git - e2e", () => {
    before(async () => {
        origin = (await startGitServer()).origin;

        gitAuth = await plugin.register("git-auth", {
            callback: () => ({
                username: "test",
                password: "testing"
            })
        });
    });

    beforeEach(resetRepositories);

    test("clone - empty", async () => {
        await cloneRepository("empty");
        assert.deepEqual([".git"], fs.readdirSync(testDirectory));
        // the branch the server's HEAD names
        assert.equal((await git.status(testDirectory)).head.branch, "main");
    });

    test("clone - error", async () => {
        const duplex = await git.clone(`${origin}/non-existent`, testDirectory);
        let errorEmitted: Error | null = null;
        duplex.on("error", (err) => {
            errorEmitted = err;
        });
        await assert.rejects(async () => {
            await duplex.promise();
        });
        assert.ok(errorEmitted);
    });

    test("clone", async () => {
        await cloneRepository("test");
        assert.deepEqual([".git", "test.txt"], fs.readdirSync(testDirectory));
        assert.deepEqual(
            "test file\n",
            fs.readFileSync(`${testDirectory}/test.txt`, { encoding: "utf-8" })
        );
    });

    test("submodule update", async () => {
        const directory = testDirectory;
        const subFile = `${directory}/sub/sub.txt`;
        await (
            await git.clone(`${origin}/with-submodules`, directory)
        ).promise();
        // like git, clone leaves submodules alone
        assert.ok(!fs.existsSync(subFile));

        // without --init, uninitialized submodules are skipped
        await (await git.submoduleUpdate(directory)).promise();
        assert.ok(!fs.existsSync(subFile));

        await (
            await git.submoduleUpdate(directory, {
                init: true,
                recursive: true
            })
        ).promise();
        assert.equal(fs.readFileSync(subFile, "utf8"), "sub file\n");
    });

    test("log", async () => {
        await cloneRepository("test");
        const logs = await git.log(testDirectory);

        const logsGit = child_process
            .execSync("git log -n 10", { cwd: testDirectory })
            .toString();
        const hash = logsGit
            .match(/commit .*/g)?.[0]
            ?.split(" ")
            ?.pop()
            ?.trim();
        const author = {
            name: logsGit
                .match(/Author: .*</g)?.[0]
                ?.split(" ")
                ?.slice(1, -1)
                ?.join(" ")
                ?.trim(),
            email: logsGit.match(/<.*>/g)?.[0]?.slice(1, -1)
        };
        const date = logsGit
            .match(/Date:.*/g)?.[0]
            ?.split("   ")
            ?.pop()
            ?.trim();
        const message = logsGit.match(/    .*/g)?.[0]?.trim();

        assert.deepEqual(
            [
                {
                    hash,
                    author,
                    date,
                    message
                }
            ],
            logs
        );
    });

    test("status / add", async () => {
        await cloneRepository("test");
        fs.writeFileSync(`${testDirectory}/test.txt`, "testing");
        fs.writeFileSync(`${testDirectory}/foo.txt`, "bar");
        fs.writeFileSync(`${testDirectory}/baz.txt`, "alpha");

        await git.add(testDirectory, "foo.txt");

        const status = await git.status(testDirectory);

        const gitStatus = child_process
            .execSync("git status", { cwd: testDirectory })
            .toString();

        const branch = gitStatus
            .match(/On branch.*/g)?.[0]
            ?.split(" ")
            ?.pop()
            ?.trim();
        assert.deepEqual(branch, status.head.branch);

        const staged = gitStatus
            .match(/Changes to be committed:(\s|.)*?\n\n/g)?.[0]
            ?.match(/new file:.*/g)?.[0]
            ?.split(" ")
            ?.pop()
            ?.trim();
        assert.ok(staged);
        assert.deepEqual(staged, status.staged.added.at(0));

        const unstaged = gitStatus
            .match(/Changes not staged for commit:(\s|.)*?\n\n/g)?.[0]
            ?.match(/modified:.*/g)?.[0]
            ?.split(" ")
            ?.pop()
            ?.trim();
        assert.ok(unstaged);
        assert.deepEqual(unstaged, status.unstaged.modified.at(0));

        const untracked = gitStatus.trim().split("\n")?.at(-1).trim();
        assert.ok(untracked);
        assert.deepEqual(untracked, status.untracked.at(0));
    });

    test("commit", async () => {
        await cloneRepository("empty");
        fs.writeFileSync(`${testDirectory}/test.txt`, "123");
        await git.add(testDirectory, ".");
        const name = "user test";
        const email = "test@testing.com";
        const message = "test commit";
        const hash = await git.commit(testDirectory, message, { name, email });
        const [log] = await git.log(testDirectory);
        assert.deepEqual(log.hash, hash);
        assert.deepEqual(log.author.name, name);
        assert.deepEqual(log.author.email, email);
        assert.deepEqual(log.message, message);
    });

    test("pull", async () => {
        const testingDirectory = `${testDirectory}/test`;
        const actualDirectory = `${testDirectory}/actual`;
        await cloneRepository("test", testingDirectory);
        await cloneRepository("test", actualDirectory);
        assert.deepEqual((await git.log(testingDirectory)).length, 1);
        fs.writeFileSync(`${actualDirectory}/test.txt`, "123");
        child_process.execSync(
            `git commit -a --author="test user <test@testing.com>" -m "test commit 2"`,
            {
                cwd: actualDirectory,
                stdio: "ignore"
            }
        );
        child_process.execSync(`git push`, {
            cwd: actualDirectory,
            stdio: "ignore"
        });
        await (await git.pull(testingDirectory)).promise();
        assert.deepEqual((await git.log(testingDirectory)).length, 2);
    });

    test("push", async () => {
        await cloneRepository("test");
        assert.deepEqual((await git.log(testDirectory)).length, 1);
        fs.writeFileSync(`${testDirectory}/test.txt`, "testing 2");
        await git.add(testDirectory, ".");
        await git.commit(testDirectory, "test commit 2", {
            name: "test user",
            email: "test@testing.com"
        });
        await (await git.push(testDirectory)).promise();
        await fs.promises.rm(testDirectory, {
            recursive: true,
            force: true,
            maxRetries: 10,
            retryDelay: 100
        });
        await cloneRepository("test");
        assert.deepEqual((await git.log(testDirectory)).length, 2);
    });

    test("reset", async () => {
        await cloneRepository("test");
        const status1 = await git.status(testDirectory);
        fs.writeFileSync(`${testDirectory}/test.txt`, "test 2");
        const status2 = await git.status(testDirectory);
        assert.notDeepEqual(status1, status2);
        await git.add(testDirectory, ".");
        const status3 = await git.status(testDirectory);
        assert.notDeepEqual(status2, status3);
        await git.reset(testDirectory, false);
        assert.deepEqual(await git.status(testDirectory), status2);
    });

    test("branch", async () => {
        await cloneRepository("test");
        assert.deepEqual(
            [
                {
                    name: "main",
                    local: true,
                    remote: true
                }
            ],
            await git.branch(testDirectory)
        );
        const name = "test-branch";
        child_process.execSync(`git checkout -b ${name}`, {
            cwd: testDirectory,
            stdio: "ignore"
        });
        assert.deepEqual(
            [
                {
                    name: "main",
                    local: true,
                    remote: true
                },
                {
                    name,
                    local: true,
                    remote: false
                }
            ],
            await git.branch(testDirectory)
        );
        child_process.execSync(`git push --set-upstream origin ${name}`, {
            cwd: testDirectory,
            stdio: "ignore"
        });
        assert.deepEqual(
            [
                {
                    name: "main",
                    local: true,
                    remote: true
                },
                {
                    name,
                    local: true,
                    remote: true
                }
            ],
            await git.branch(testDirectory)
        );
    });

    test("deleteRemoteBranch", async () => {
        await cloneRepository("test", testDirectory);
        const name = "feature/to-delete";
        child_process.execSync(
            `git checkout -b ${name} && git push --set-upstream origin ${name}`,
            { cwd: testDirectory, stdio: "ignore" }
        );
        const remove = async (branch: string) =>
            (await git.deleteRemoteBranch(testDirectory, branch)).promise();

        await remove(name);
        assert.deepEqual(
            (await git.branch(testDirectory)).find((b) => b.name === name),
            { name, local: true, remote: false }
        );
        assert.ok(
            !(await git.localBranches(testDirectory)).some(
                (b) => b.remote && b.name === `origin/${name}`
            )
        );

        await assert.rejects(remove(name), /origin has no branch named/);
        // the server's default branch
        await assert.rejects(remove("main"), /origin refuses to delete main/);
        assert.ok(
            (await git.branch(testDirectory)).some(
                (b) => b.name === "main" && b.remote
            )
        );
    });

    test("tags", async () => {
        const actualDirectory = `${testDirectory}/actual`;
        const testingDirectory = `${testDirectory}/test`;
        await cloneRepository("test", actualDirectory);
        await cloneRepository("test", testingDirectory);
        assert.deepEqual([], await git.tags(testingDirectory));
        const name = "0.0.0";
        child_process.execSync(`git tag ${name}`, {
            cwd: actualDirectory,
            stdio: "ignore"
        });
        child_process.execSync(`git push origin tag ${name}`, {
            cwd: actualDirectory,
            stdio: "ignore"
        });
        const [log] = await git.log(testingDirectory);
        assert.deepEqual(
            [
                {
                    hash: log.hash,
                    name,
                    local: false,
                    remote: true
                }
            ],
            await git.tags(testingDirectory)
        );
        await (await git.pull(testingDirectory)).promise();
        assert.deepEqual(
            [
                {
                    hash: log.hash,
                    name,
                    local: true,
                    remote: true
                }
            ],
            await git.tags(testingDirectory)
        );
    });

    test("init", async () => {
        await git.init(testDirectory, `${origin}/empty`);
        assert.deepEqual([".git"], fs.readdirSync(`${testDirectory}`));
        fs.writeFileSync(`${testDirectory}/test.txt`, "testing");
        await git.add(testDirectory, ".");
        await git.commit(testDirectory, "test commit", {
            name: "test user",
            email: "test@testing.com"
        });
        await (await git.push(testDirectory)).promise();
        await fs.promises.rm(testDirectory, {
            recursive: true,
            force: true,
            maxRetries: 10,
            retryDelay: 100
        });
        await cloneRepository("empty");
        assert.deepEqual(1, (await git.log(testDirectory)).length);
    });

    test("checkout", async () => {
        await cloneRepository("test");
        const initialContent = fs.readFileSync(`${testDirectory}/test.txt`);
        fs.writeFileSync(`${testDirectory}/test.txt`, "testing 1");
        await git.add(testDirectory, ".");
        await git.commit(testDirectory, "commit 1", {
            name: "test user",
            email: "test@testing.com"
        });
        const finalContent = Buffer.from("testing 2");
        fs.writeFileSync(`${testDirectory}/test.txt`, finalContent);
        await git.add(testDirectory, ".");
        await git.commit(testDirectory, "commit 2", {
            name: "test user",
            email: "test@testing.com"
        });
        const logs = await git.log(testDirectory);
        await (await git.checkout(testDirectory, logs.at(-1).hash)).promise();
        assert.deepEqual(
            initialContent,
            fs.readFileSync(`${testDirectory}/test.txt`)
        );
        const [branch] = await git.branch(testDirectory);
        await (await git.checkout(testDirectory, branch.name)).promise();
        assert.deepEqual(
            finalContent,
            fs.readFileSync(`${testDirectory}/test.txt`)
        );
    });

    test("merge", async () => {
        const actualDirectory = `${testDirectory}/actual`;
        const testingDirectory = `${testDirectory}/test`;
        await cloneRepository("test", actualDirectory);
        await cloneRepository("test", testingDirectory);
        const branch = "branch-2";
        const file1 = Buffer.from("file 1 content");
        const file2 = Buffer.from("file 2 content");
        await (await git.checkout(actualDirectory, branch, true)).promise();
        fs.writeFileSync(`${actualDirectory}/test.txt`, file1);
        fs.writeFileSync(`${actualDirectory}/file2.txt`, file2);
        await git.add(actualDirectory, ".");
        await git.commit(actualDirectory, "commit", {
            name: "test user",
            email: "test@testing.com"
        });
        await (await git.push(actualDirectory)).promise();
        await (await git.pull(testingDirectory)).promise();
        await (await git.checkout(testingDirectory, branch)).promise();
        await (await git.checkout(testingDirectory, "main")).promise();
        await git.merge(testingDirectory, branch);
        assert.deepEqual(2, (await git.log(testingDirectory)).length);
        assert.deepEqual(
            file2,
            fs.readFileSync(`${testingDirectory}/file2.txt`)
        );
    });

    test("clone with proxy", async () => {
        const { fork } = await import("node:child_process");
        const path = await import("node:path");

        const proxyPath = path.resolve("test/git/proxy.js");

        let headerChecked = false;
        let port: number | null = null;

        const proxyProcess = fork(proxyPath, []);

        await new Promise<void>((resolve) => {
            proxyProcess.on("message", (msg: string) => {
                if (msg.startsWith("ready:")) {
                    port = parseInt(msg.split(":")[1], 10);
                    resolve();
                } else if (msg === "header-checked") {
                    headerChecked = true;
                }
            });
        });

        try {
            const duplex = await git.clone(`${origin}/test`, testDirectory, {
                proxy: {
                    url: `http://127.0.0.1:${port}`,
                    headers: {
                        "X-Test-Header": "test-value"
                    }
                }
            });
            await duplex.promise();

            // verify git config has proxy saved
            const gitConfig = fs.readFileSync(
                `${testDirectory}/.git/config`,
                "utf-8"
            );
            assert.ok(gitConfig.includes(`proxy = http://127.0.0.1:${port}`));
            assert.ok(
                gitConfig.includes("extraHeader = X-Test-Header: test-value")
            );
            assert.ok(
                headerChecked,
                "Proxy should have received the custom header"
            );
        } finally {
            proxyProcess.kill();
        }
    });

    after(async () => {
        await gitAuth?.unregister();
        try {
            await resetRepositories();
        } finally {
            stopGitServer();
        }
    });
});
