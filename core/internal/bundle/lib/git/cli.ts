import fs from "../fs/index.ts";
import os from "../os/index.ts";
import path from "../path/index.ts";
import { process } from "../process/index.ts";
import type { Duplex } from "../bridge/duplex.ts";
import type { GitDiff, GitDiffOptions, GitStatus } from "../@types/git.ts";
import { cyan, green, red, yellow } from "../agent/terminal.ts";
import {
    type Computer,
    messageOf,
    outputOf,
    parse,
    pathFrom,
    type CommandOptions,
    type Flags,
    type Output,
    type Parsed
} from "../fullstacked/command.ts";
import * as credentials from "./credentials.ts";
import { lfsCommand } from "./lfs.ts";
import git from "./index.ts";

// `fullstacked git`: the core's git behind git's own command line, for a
// computer that has no git. It answers like git where it does the same, and
// refuses the options it doesn't have.

const HELP = `Usage: fullstacked git [-C <folder>] <command>

Git, without git installed. The commands and options are git's own:

  init [folder]                    a new repository
  clone <url> [folder]             --branch <name>, --recursive
  status                           --short, --porcelain
  add <paths>                      --all, --update
  restore <paths>                  --staged, --worktree
  commit -m <message>              --all, --file <file>, --author "Name <email>"
  log [revision]                   -n <count>, --oneline
  show [revision]                  --stat, --name-only, --name-status
  diff [revision] [revision]       --staged, --stat, --name-only,
       [-- <paths>]                --name-status
  branch [name] [revision]         --all, --remotes, --delete, -D,
                                   --show-current
  checkout <branch or revision>    -b
  switch <branch>                  --create
  merge <branch>                   fast-forward only
  reset [revision] [-- <paths>]    --soft, --mixed, --hard
  fetch, pull, push                push --set-upstream, --delete
  remote                           add, set-url, get-url, --verbose
  config <key> [value]             --global, --get
  submodule update                 --init, --recursive
  tag                              their list
  lfs                              track, untrack, ls-files
  rev-parse <revision>             --short, --abbrev-ref, --show-toplevel

A host that asks for a sign-in: run the command once in a terminal, it can save
the answer for the next ones, your agents' included.`;

type Context = {
    output: Output;
    /** where the command runs */
    cwd: string;
    args: string[];
    computer?: Computer;
    /** runs an operation on a remote, that may ask who it is */
    signedIn: typeof credentials.signedIn;
};

/** Runs `fullstacked git <args>`: its exit code. */
export async function gitCommand(
    args: string[],
    options: CommandOptions
): Promise<number> {
    const output = outputOf(options.stdio);
    try {
        args = [...args];
        let cwd = process.cwd();
        while (args[0]?.startsWith("-")) {
            const option = args.shift();
            if (option === "-C") {
                if (!args[0]) throw new Error("-C needs a folder");
                cwd = pathFrom(cwd, args.shift());
            } else if (option === "--version") {
                output.print("git in the FullStacked CLI");
                return 0;
            } else if (option === "--help" || option === "-h") {
                args = ["help"];
            } else if (option !== "--no-pager") {
                throw new Error(`${option} isn't supported`);
            }
        }
        const name = args.shift() ?? "help";
        if (name === "help" || args.includes("--help")) {
            output.print(HELP);
            return 0;
        }
        const command = Object.hasOwn(commands, name) && commands[name];
        if (!command) {
            throw new Error(
                `${name} isn't supported: fullstacked git help lists what is`
            );
        }
        const code = await command({
            output,
            cwd,
            args,
            computer: options.computer,
            // an app's shell answers the core itself: its git-auth plugin
            signedIn: options.computer
                ? credentials.signedIn
                : (_, operation) => operation()
        });
        return typeof code === "number" ? code : 0;
    } catch (e: any) {
        output.note(`git: ${messageOf(e)}`);
        return 1;
    }
}

const commands: Record<string, (context: Context) => Promise<number | void>> = {
    init,
    clone,
    status,
    add,
    restore,
    commit,
    log,
    show,
    diff,
    branch,
    checkout,
    switch: switchBranch,
    merge,
    reset,
    fetch,
    pull,
    push,
    remote,
    config,
    submodule,
    tag,
    lfs,
    "rev-parse": revParse
};

/* The repository, and paths in it */

const exists = (file: string) => fs.existsSync(file);

function findRoot(cwd: string) {
    for (let folder = cwd; ; folder = path.dirname(folder)) {
        if (exists(path.join(folder, ".git"))) return folder;
        if (path.dirname(folder) === folder) return null;
    }
}

function rootOf(cwd: string) {
    const root = findRoot(cwd);
    if (!root) throw new Error(`${cwd} is not in a git repository`);
    return root;
}

const slashes = (file: string) => file.split("\\").join("/");

/** Paths as git names them: from the repository's root, with slashes. */
function fromRoot(root: string, cwd: string, paths: string[]) {
    return paths.map((given) => {
        const relative = path.relative(root, pathFrom(cwd, given));
        if (relative === ".." || /^\.\.[/\\]/.test(relative)) {
            throw new Error(`${given} is outside of the repository`);
        }
        // only Windows separates with a backslash
        return os.platform() === "win32"
            ? slashes(relative) || "."
            : relative || ".";
    });
}

const isIn = (file: string, paths: string[]) =>
    paths.some((p) => p === "." || file === p || file.startsWith(p + "/"));

const filesOf = (changes: Record<string, string[]>) =>
    Object.values(changes).flat();

async function follow(stream: Promise<Duplex>, output: Output) {
    for await (const chunk of await stream) output.progress(chunk);
}

const originOf = (root: string) => git.getConfig(root, "remote.origin.url");

async function needOrigin(root: string) {
    const url = await originOf(root);
    if (!url) {
        throw new Error(
            "there is no remote: add one with git remote add origin <url>"
        );
    }
    refuseSsh(url);
    return url;
}

function refuseSsh(url: string) {
    const ssh = url.match(
        /^(?:ssh:\/\/)?[\w.-]+@([\w.-]+)(?::\d+\/|[:/])(.+)$/
    );
    if (ssh && !url.startsWith("http")) {
        throw new Error(`ssh isn't supported, use https://${ssh[1]}/${ssh[2]}`);
    }
}

async function currentBranch(root: string) {
    const { head } = await git.status(root);
    // detached, its name is HEAD
    return head.branch === "HEAD" ? null : head.branch;
}

/** The words of `args` that aren't options, at most `most` of them */
function read(command: string, args: string[], spec: Flags, most = Infinity) {
    const parsed = parse(command, args, spec);
    if (parsed.positionals.length + parsed.rest.length > most) {
        throw new Error(`${command}: too many arguments`);
    }
    return parsed;
}

/* Commands */

async function init({ output, cwd, args }: Context) {
    const { positionals } = read(
        "init",
        args,
        { booleans: ["quiet q"], values: ["initial-branch b"] },
        1
    );
    const folder = pathFrom(cwd, positionals[0] ?? ".");
    if (args.some((arg) => /^(-b|--initial-branch)/.test(arg))) {
        throw new Error("init: --initial-branch isn't supported");
    }
    if (exists(path.join(folder, ".git"))) {
        output.print(`${folder} is a git repository already`);
        return;
    }
    await fs.promises.mkdir(folder);
    await git.init(folder);
    output.print(`Initialized an empty git repository in ${folder}`);
}

async function clone({ output, cwd, args, signedIn }: Context) {
    const { positionals, flags } = read(
        "clone",
        args,
        {
            booleans: [
                "recursive recurse-submodules",
                "quiet q",
                "progress",
                "single-branch"
            ],
            values: ["branch b", "depth"]
        },
        2
    );
    const [url, name] = positionals;
    if (!url) throw new Error("clone: which repository?");
    refuseSsh(url);

    const folder = pathFrom(
        cwd,
        name ??
            slashes(url)
                .replace(/\/+$/, "")
                .split("/")
                .pop()
                .replace(/\.git$/, "")
    );
    if (folder === path.resolve(cwd) && !name) {
        throw new Error("clone: name the folder to clone in");
    }
    if (exists(folder) && fs.readdirSync(folder).length > 0) {
        throw new Error(`${folder} exists already, and isn't empty`);
    }
    const source = /^[a-z]+:\/\//i.test(url) ? url : pathFrom(cwd, url);
    output.note(`Cloning into ${folder}...`);
    if (flags.depth) output.note("Its whole history: --depth isn't supported");

    await signedIn(url, () =>
        follow(git.clone(source, folder, { into: true }), output)
    );
    if (flags.branch) {
        await signedIn(url, () =>
            follow(git.checkout(folder, flags.branch.at(-1)), output)
        );
    }
    if (flags.recursive) {
        await signedIn(url, () =>
            follow(
                git.submoduleUpdate(folder, { init: true, recursive: true }),
                output
            )
        );
    }
}

const CHANGES: Record<string, { letter: string; label: string }> = {
    added: { letter: "A", label: "new file:" },
    deleted: { letter: "D", label: "deleted:" },
    modified: { letter: "M", label: "modified:" },
    renamed: { letter: "R", label: "renamed:" },
    copied: { letter: "C", label: "copied:" },
    unmerged: { letter: "U", label: "unmerged:" }
};

async function status({ output, cwd, args }: Context) {
    const { flags, positionals, rest } = read("status", args, {
        booleans: ["short s", "porcelain", "branch b"]
    });
    const root = rootOf(cwd);
    const paths = fromRoot(root, cwd, [...positionals, ...rest]);
    const all = await git.status(root, paths.length === 0);
    const kept = (files: string[]) =>
        files.filter((file) => paths.length === 0 || isIn(file, paths)).sort();
    const shown = (file: string) => {
        if (flags.porcelain) return file;
        const relative = slashes(path.relative(cwd, path.join(root, file)));
        // a folder git follows nothing of keeps its /
        return file.endsWith("/") ? `${relative || "."}/` : relative;
    };

    if (flags.short || flags.porcelain) {
        if (flags.branch) output.print(`## ${all.head.branch}`);
        for (const line of shortStatus(all, kept, shown)) output.print(line);
        return;
    }

    const { print } = output;
    print(
        all.head.branch === "HEAD"
            ? `HEAD detached at ${all.head.hash.slice(0, 7)}`
            : `On branch ${all.head.branch}`
    );
    if (!all.head.hash) print("\nNo commits yet");

    const paint = (color: (text: string) => string, text: string) =>
        output.terminal ? color(text) : text;
    const section = (
        title: string,
        changes: Record<string, string[]>,
        color: (text: string) => string
    ) => {
        const lines = Object.entries(changes).flatMap(([change, files]) =>
            kept(files).map(
                (file) =>
                    `${(CHANGES[change]?.label ?? change).padEnd(12)}${shown(file)}`
            )
        );
        if (lines.length === 0) return false;
        print(`\n${title}`);
        for (const line of lines) print(`\t${paint(color, line)}`);
        return true;
    };
    const staged = section("Changes to be committed:", all.staged, green);
    const unstaged = section(
        "Changes not staged for commit:",
        all.unstaged,
        red
    );
    const untracked = kept(all.untracked);
    if (untracked.length > 0) {
        print("\nUntracked files:");
        for (const file of untracked) print(`\t${paint(red, shown(file))}`);
    }

    if (staged) return;
    print(
        unstaged || untracked.length > 0
            ? "\nno changes added to commit"
            : "nothing to commit, working tree clean"
    );
}

function shortStatus(
    status: GitStatus,
    kept: (files: string[]) => string[],
    shown: (file: string) => string
) {
    const letters = new Map<string, [string, string]>();
    for (const [index, changes] of [status.staged, status.unstaged].entries()) {
        for (const [change, files] of Object.entries(changes)) {
            for (const file of files) {
                const both = letters.get(file) ?? [" ", " "];
                both[index] = CHANGES[change]?.letter ?? "?";
                letters.set(file, both);
            }
        }
    }
    return [
        ...kept([...letters.keys()]).map(
            (file) => `${letters.get(file).join("")} ${shown(file)}`
        ),
        ...kept(status.untracked).map((file) => `?? ${shown(file)}`)
    ];
}

async function add({ cwd, args }: Context) {
    const { flags, positionals, rest } = read("add", args, {
        booleans: ["all A", "update u", "verbose v"]
    });
    const root = rootOf(cwd);
    const paths = fromRoot(root, cwd, [...positionals, ...rest]);
    if (flags.update) {
        const { unstaged } = await git.status(root);
        for (const file of filesOf(unstaged)) {
            if (paths.length === 0 || isIn(file, paths)) {
                await git.add(root, file);
            }
        }
        return;
    }
    if (paths.length === 0) {
        if (!flags.all) throw new Error("add: which files?");
        paths.push(".");
    }
    if (paths.includes(".")) return git.add(root, ".");

    // the changed files of each path: a deleted one is no longer there
    const { unstaged, untracked } = await git.status(root);
    const changed = [...filesOf(unstaged), ...untracked];
    for (const p of paths) {
        const files = changed.filter((file) => isIn(file, [p]));
        if (files.length === 0 && !exists(path.join(root, p))) {
            throw new Error(`add: no file matches ${p}`);
        }
        for (const file of files) await git.add(root, file);
    }
}

async function restore({ cwd, args }: Context) {
    const { flags, positionals, rest } = read("restore", args, {
        booleans: ["staged S", "worktree W"]
    });
    await restorePaths(cwd, [...positionals, ...rest], flags);
}

async function restorePaths(
    cwd: string,
    given: string[],
    flags: Parsed["flags"]
) {
    if (given.length === 0) throw new Error("restore: which files?");
    const root = rootOf(cwd);
    const paths = fromRoot(root, cwd, given);
    const { staged, unstaged, untracked } = await git.status(root);
    const inStaged = filesOf(staged).filter((file) => isIn(file, paths));
    const inUnstaged = filesOf(unstaged).filter((file) => isIn(file, paths));
    for (const [i, p] of paths.entries()) {
        const known = [...inStaged, ...inUnstaged].some((f) => isIn(f, [p]));
        if (known) continue;
        if (untracked.includes(p) || !exists(path.join(root, p))) {
            throw new Error(`restore: git follows no file ${given[i]}`);
        }
    }

    if (flags.staged && !flags.worktree) {
        if (inStaged.length > 0) await git.reset(root, false, ...inStaged);
        return;
    }
    if (flags.staged) {
        const files = [...new Set([...inStaged, ...inUnstaged])];
        if (files.length > 0) await git.restore(root, ...files);
        return;
    }
    // the core restores a file from the last commit: its staged changes would
    // go too
    const both = inUnstaged.find((file) => inStaged.includes(file));
    if (both) {
        throw new Error(
            `restore: ${both} has staged changes too. --staged --worktree drops both`
        );
    }
    if (inUnstaged.length > 0) await git.restore(root, ...inUnstaged);
}

/** --author "Name <email>" */
function authorFrom(given: string) {
    const [, name, email] = given.match(/^(.+?)\s*<(.+)>$/) ?? [];
    if (!name) throw new Error('commit: --author takes "Name <email>"');
    return { name, email };
}

async function author(root: string, computer?: Computer) {
    const given = computer?.author();
    const name = given?.name || (await git.getConfig(root, "user.name"));
    const email = given?.email || (await git.getConfig(root, "user.email"));
    if (!name || !email) {
        // an app's shell has no config above the repository's
        const config = computer
            ? "fullstacked git config --global"
            : "git config";
        throw new Error(
            "who commits? Tell it once:\n" +
                `  ${config} user.name "Your Name"\n` +
                `  ${config} user.email "you@example.com"`
        );
    }
    return { name, email };
}

async function commit({ output, cwd, args, computer }: Context) {
    const { flags } = read(
        "commit",
        args,
        {
            booleans: ["all a", "quiet q"],
            values: ["message m", "file F", "author"]
        },
        0
    );
    const root = rootOf(cwd);
    let message = flags.message?.join("\n\n");
    if (flags.file) {
        message = await fs.promises.readFile(
            pathFrom(cwd, flags.file.at(-1)),
            "utf8"
        );
    }
    if (!message?.trim()) throw new Error("commit: a message is needed (-m)");
    const who = flags.author
        ? authorFrom(flags.author.at(-1))
        : await author(root, computer);

    let current = await git.status(root);
    if (flags.all) {
        for (const file of filesOf(current.unstaged)) await git.add(root, file);
        current = await git.status(root);
    }
    if (filesOf(current.staged).length === 0) {
        throw new Error("commit: nothing is staged (git add <paths>)");
    }
    const hash = await git.commit(root, message.trim() + "\n", who);
    if (flags.quiet) return;
    const { files } = await git.diff(root, { commit: hash });
    output.print(
        `[${current.head.branch} ${hash.slice(0, 7)}] ${message.trim().split("\n")[0]}`
    );
    output.print(summary(files));
}

const LOG_COUNT = 20;

async function log({ output, cwd, args }: Context) {
    // -5 is -n 5
    const { flags, positionals, rest } = read(
        "log",
        args.map((arg) => arg.replace(/^-(\d+)$/, "-n$1")),
        { booleans: ["oneline"], values: ["max-count n"] },
        1
    );
    if (rest.length > 0) throw new Error("log: paths aren't supported");
    const count = Number(flags["max-count"]?.at(-1) ?? LOG_COUNT);
    if (!Number.isInteger(count) || count < 0) {
        throw new Error("log: -n needs a number");
    }
    const root = rootOf(cwd);
    if (positionals.length === 0) {
        const { head } = await git.status(root);
        if (!head.hash) throw new Error(`no commit yet on ${head.branch}`);
    }
    const commits = await git.log(root, count + 1, positionals[0]);
    for (const commit of commits.slice(0, count)) {
        printCommit(output, commit, !!flags.oneline);
    }
    if (!flags["max-count"] && commits.length > count) {
        output.note(`The last ${count} commits: -n <count> for more`);
    }
}

function printCommit(
    { print, terminal }: Output,
    commit: Awaited<ReturnType<typeof git.log>>[number],
    oneline: boolean
) {
    const paint = (text: string) => (terminal ? yellow(text) : text);
    const lines = commit.message.split("\n");
    if (oneline) {
        print(`${paint(commit.hash.slice(0, 7))} ${lines[0]}`);
        return;
    }
    print(paint(`commit ${commit.hash}`));
    print(`Author: ${commit.author.name} <${commit.author.email}>`);
    print(`Date:   ${commit.date}\n`);
    for (const line of lines) print(line && `    ${line}`);
    print("");
}

const DIFF_FLAGS = ["stat", "name-only", "name-status", "patch p"];

async function show({ output, cwd, args }: Context) {
    const { flags, positionals } = read(
        "show",
        args,
        { booleans: DIFF_FLAGS },
        1
    );
    const root = rootOf(cwd);
    const [commit] = await git.log(root, 1, positionals[0]);
    printCommit(output, commit, false);
    printDiff(output, await git.diff(root, { commit: commit.hash }), flags);
}

async function diff({ output, cwd, args }: Context) {
    const { flags, positionals, rest } = read("diff", args, {
        booleans: [...DIFF_FLAGS, "staged cached", "exit-code", "quiet"]
    });
    const root = rootOf(cwd);
    const options: GitDiffOptions = { staged: !!flags.staged };

    // what comes first may be revisions, or paths without their --
    const revisions = positionals[0]?.match(/^(.+[^.])\.\.([^.].*)$/);
    const paths = [...positionals];
    if (revisions && !exists(pathFrom(cwd, paths[0]))) {
        [, options.from, options.to] = revisions;
        paths.shift();
    } else {
        for (const key of ["from", "to"] as const) {
            if (!paths[0] || exists(pathFrom(cwd, paths[0]))) break;
            options[key] = paths.shift();
        }
    }
    options.paths = fromRoot(root, cwd, [...paths, ...rest]);

    const result = await git.diff(root, options);
    if (!flags.quiet) printDiff(output, result, flags);
    return (flags["exit-code"] || flags.quiet) && result.files.length > 0
        ? 1
        : 0;
}

function printDiff(
    { print, terminal }: Output,
    { files, patch }: GitDiff,
    flags: Parsed["flags"]
) {
    if (files.length === 0) return;
    if (flags["name-only"]) {
        for (const file of files) print(file.path);
    } else if (flags["name-status"]) {
        for (const file of files) {
            print(`${CHANGES[file.status].letter}\t${file.path}`);
        }
    } else if (flags.stat) {
        const width = Math.max(...files.map((file) => file.path.length));
        for (const file of files) {
            const changes = file.binary
                ? "binary"
                : `+${file.additions} -${file.deletions}`;
            print(` ${file.path.padEnd(width)} | ${changes}`);
        }
        print(summary(files));
    } else {
        print((terminal ? colored(patch) : patch).replace(/\n$/, ""));
    }
}

function colored(patch: string) {
    return patch
        .split("\n")
        .map((line) => {
            if (/^(diff|index|\+\+\+|---) /.test(line)) return line;
            if (line.startsWith("@@")) return cyan(line);
            if (line.startsWith("+")) return green(line);
            return line.startsWith("-") ? red(line) : line;
        })
        .join("\n");
}

function summary(files: GitDiff["files"]) {
    const total = (key: "additions" | "deletions") =>
        files.reduce((sum, file) => sum + file[key], 0);
    const plural = (n: number, word: string) =>
        `${n} ${word}${n === 1 ? "" : "s"}`;
    return ` ${plural(files.length, "file")} changed, ${plural(total("additions"), "insertion")}(+), ${plural(total("deletions"), "deletion")}(-)`;
}

async function branch({ output, cwd, args }: Context) {
    const { flags, positionals } = read("branch", args, {
        booleans: [
            "all a",
            "remotes r",
            "list l",
            "delete d",
            "D",
            "force f",
            "show-current"
        ]
    });
    const root = rootOf(cwd);
    if (flags["show-current"]) {
        const name = await currentBranch(root);
        if (name) output.print(name);
        return;
    }
    if (flags.delete || flags.D) {
        if (positionals.length === 0) throw new Error("branch: delete which?");
        for (const name of positionals) {
            await git.deleteBranch(root, name, !!(flags.D || flags.force));
            output.print(`Deleted branch ${name}`);
        }
        return;
    }
    if (positionals.length > 0 && !flags.list) {
        if (flags.force) throw new Error("branch: --force isn't supported");
        const [name, revision] = positionals;
        return git.createBranch(root, name, revision);
    }

    const { head } = await git.status(root);
    if (head.branch === "HEAD" && !flags.remotes) {
        output.print(`* (HEAD detached at ${head.hash.slice(0, 7)})`);
    }
    for (const { name, remote } of await git.localBranches(root)) {
        if (remote ? !flags.all && !flags.remotes : flags.remotes) continue;
        if (!remote && name === head.branch) {
            output.print(`* ${output.terminal ? green(name) : name}`);
        } else {
            output.print(`  ${remote && flags.all ? `remotes/${name}` : name}`);
        }
    }
}

async function checkout(context: Context) {
    const { flags, positionals, rest } = read("checkout", context.args, {
        booleans: ["quiet q"],
        values: ["branch b"]
    });
    if (rest.length > 0) {
        if (positionals.length > 0 || flags.branch) {
            throw new Error(
                "checkout: files of another revision aren't supported"
            );
        }
        return restorePaths(context.cwd, rest, {});
    }
    if (flags.branch) {
        return createAndSwitch(context, flags.branch.at(-1), positionals[0]);
    }
    if (positionals.length !== 1) throw new Error("checkout: which branch?");
    await switchTo(context, positionals[0]);
}

async function switchBranch(context: Context) {
    const { flags, positionals } = read(
        "switch",
        context.args,
        { booleans: ["quiet q", "detach d"], values: ["create c"] },
        1
    );
    if (flags.create) {
        return createAndSwitch(context, flags.create.at(-1), positionals[0]);
    }
    if (positionals.length !== 1) throw new Error("switch: which branch?");
    await switchTo(context, positionals[0]);
}

async function createAndSwitch(
    context: Context,
    name: string,
    revision?: string
) {
    const root = rootOf(context.cwd);
    if (revision && revision !== "HEAD") {
        await git.createBranch(root, name, revision);
        try {
            return await switchTo(context, name);
        } catch (e) {
            await git.deleteBranch(root, name, true);
            throw e;
        }
    }
    await follow(git.checkout(root, name, true), context.output);
    context.output.note(`Switched to a new branch ${name}`);
}

async function switchTo({ output, cwd, signedIn }: Context, ref: string) {
    const root = rootOf(cwd);
    await signedIn((await originOf(root)) ?? "", () =>
        follow(git.checkout(root, ref), output)
    );
    const { head } = await git.status(root);
    output.note(
        head.branch === "HEAD"
            ? `HEAD is now at ${head.hash.slice(0, 7)}, on no branch`
            : `Switched to branch ${head.branch}`
    );
}

async function merge({ output, cwd, args }: Context) {
    const { positionals } = read(
        "merge",
        args,
        { booleans: ["ff", "ff-only"] },
        1
    );
    if (!positionals[0]) throw new Error("merge: which branch?");
    const root = rootOf(cwd);
    const before = await git.status(root);
    // merging writes every file again
    if (filesOf(before.staged).length + filesOf(before.unstaged).length > 0) {
        throw new Error("merge: commit your changes first, or drop them");
    }
    await git.merge(root, positionals[0]);
    const { hash } = (await git.status(root)).head;
    output.print(
        hash === before.head.hash
            ? "Already up to date."
            : `Fast-forward to ${hash.slice(0, 7)}`
    );
}

async function reset({ output, cwd, args }: Context) {
    const { flags, positionals, rest } = read("reset", args, {
        booleans: ["soft", "mixed", "hard", "quiet q"]
    });
    const root = rootOf(cwd);
    const paths = [...positionals, ...rest];
    let revision = "HEAD";
    // git reset [revision] [paths]
    if (positionals[0] && !exists(pathFrom(cwd, positionals[0]))) {
        revision = paths.shift();
    }

    if (paths.length > 0) {
        if (flags.soft || flags.hard) {
            throw new Error("reset: paths go without --soft and --hard");
        }
        if (revision !== "HEAD") {
            throw new Error(
                "reset: paths of another revision aren't supported"
            );
        }
        const inside = fromRoot(root, cwd, paths);
        const files = filesOf((await git.status(root)).staged).filter((file) =>
            isIn(file, inside)
        );
        if (files.length > 0) await git.reset(root, false, ...files);
        return;
    }

    const mode = flags.hard ? "hard" : flags.soft ? "soft" : "mixed";
    await git.resetTo(root, mode, revision);
    if (mode === "hard") {
        const [commit] = await git.log(root, 1);
        output.print(
            `HEAD is now at ${commit.hash.slice(0, 7)} ${commit.message.split("\n")[0]}`
        );
    }
}

/** [origin] [branch], what fetch, pull and push take */
function remoteArguments(
    command: string,
    args: string[],
    spec: Flags,
    most = 2
) {
    const parsed = read(command, args, spec, most);
    const [name, ...branches] = parsed.positionals;
    if (name && name !== "origin") {
        throw new Error(`${command}: origin is the only remote supported`);
    }
    return { flags: parsed.flags, branch: branches[0], branches };
}

async function fetch({ output, cwd, args, signedIn }: Context) {
    // it fetches every branch and every tag, whatever is asked
    remoteArguments("fetch", args, { booleans: ["all", "tags t", "quiet q"] });
    const root = rootOf(cwd);
    const url = await needOrigin(root);
    await signedIn(url, () => follow(git.fetch(root), output));
}

async function pull({ output, cwd, args, signedIn }: Context) {
    const { branch } = remoteArguments("pull", args, {
        booleans: ["ff-only", "quiet q"]
    });
    const root = rootOf(cwd);
    const url = await needOrigin(root);
    const before = (await git.status(root)).head;
    if (before.branch === "HEAD") throw new Error("pull: on no branch");
    if (branch && branch !== before.branch) {
        throw new Error(
            `pull: only the current branch, ${before.branch}, is supported`
        );
    }
    await signedIn(url, () => follow(git.pull(root), output));
    const { hash } = (await git.status(root)).head;
    output.print(
        hash === before.hash
            ? "Already up to date."
            : `Updated ${before.hash.slice(0, 7)}..${hash.slice(0, 7)}`
    );
}

async function push(context: Context) {
    const { output, cwd, args, signedIn } = context;
    const { flags, branch, branches } = remoteArguments(
        "push",
        args,
        { booleans: ["set-upstream u", "delete d", "quiet q"] },
        Infinity
    );
    if (flags.delete || branches.some((name) => name.startsWith(":"))) {
        if (flags["set-upstream"]) {
            throw new Error("push: --set-upstream doesn't go with a deletion");
        }
        return deleteOnOrigin(context, branches, !!flags.delete);
    }
    if (branches.length > 1) {
        throw new Error("push: one branch at a time is supported");
    }
    const root = rootOf(cwd);
    const url = await needOrigin(root);
    const name =
        !branch || branch === "HEAD" ? await currentBranch(root) : branch;
    if (!name) throw new Error("push: on no branch, name one");
    if (name.includes(":") || name.startsWith("+")) {
        throw new Error("push: only a branch's name is supported");
    }
    const known = await git.localBranches(root);
    if (!known.some((b) => !b.remote && b.name === name)) {
        throw new Error(`push: no branch ${name} to push`);
    }

    await signedIn(url, () => follow(git.push(root, undefined, name), output));
    if (flags["set-upstream"]) {
        await git.setConfig(root, `branch.${name}.remote`, "origin");
        await git.setConfig(root, `branch.${name}.merge`, `refs/heads/${name}`);
    }
    output.note(`Pushed ${name} to ${withoutPassword(url)}`);
}

/** push origin --delete <branch>..., or push origin :<branch>... */
async function deleteOnOrigin(
    { output, cwd, signedIn }: Context,
    given: string[],
    flag: boolean
) {
    if (given.length === 0) {
        throw new Error("push: delete which? push origin --delete <branch>");
    }
    const names = given.map((name) => (flag ? name : name.replace(/^:/, "")));
    if (
        names.some((name) => !name || name.includes(":")) ||
        (!flag && given.some((name) => !name.startsWith(":")))
    ) {
        throw new Error("push: only the names of branches to delete go there");
    }
    const root = rootOf(cwd);
    const url = await needOrigin(root);
    for (const name of names) {
        await signedIn(url, () =>
            follow(git.deleteRemoteBranch(root, name), output)
        );
        output.note(`Deleted ${name} on ${withoutPassword(url)}`);
    }
}

function withoutPassword(url: string) {
    return url.replace(/^(\w+:\/\/)[^/@]*@/, "$1");
}

async function remote({ output, cwd, args }: Context) {
    const { flags, positionals } = read("remote", args, {
        booleans: ["verbose v"]
    });
    const [action, name, url] = positionals;
    const root = rootOf(cwd);
    const current = await originOf(root);
    if (!action) {
        if (!current) return;
        if (!flags.verbose) return output.print("origin");
        output.print(`origin\t${current} (fetch)`);
        output.print(`origin\t${current} (push)`);
        return;
    }
    if (!["add", "set-url", "get-url"].includes(action)) {
        throw new Error(`remote: ${action} isn't supported`);
    }
    if (name !== "origin") {
        throw new Error("remote: origin is the only remote supported");
    }
    if (action !== "add" && !current) {
        throw new Error("remote: there is no origin");
    }
    if (action === "get-url") return output.print(current);
    if (action === "add" && current) {
        throw new Error("remote: origin exists already");
    }
    if (!url) throw new Error("remote: which url?");
    refuseSsh(url);
    await git.setConfig(root, "remote.origin.url", url);
    await git.setConfig(
        root,
        "remote.origin.fetch",
        "+refs/heads/*:refs/remotes/origin/*"
    );
}

async function config({ output, cwd, args }: Context) {
    const { flags, positionals } = read(
        "config",
        args,
        { booleans: ["global", "local", "get"] },
        2
    );
    const [key, value] = positionals;
    if (!key) throw new Error("config: which key?");
    const root = findRoot(cwd);
    if (value !== undefined && !flags.get) {
        return git.setConfig(
            flags.global ? cwd : rootOf(cwd),
            key,
            value,
            !!flags.global
        );
    }
    const found = await git.getConfig(root ?? cwd, key);
    if (found === null) return 1;
    output.print(found);
}

async function submodule({ output, cwd, args, signedIn }: Context) {
    const { flags, positionals } = read(
        "submodule",
        args,
        { booleans: ["init", "recursive"] },
        1
    );
    if (positionals[0] !== "update") {
        throw new Error("submodule: only update is supported");
    }
    const root = rootOf(cwd);
    await signedIn((await originOf(root)) ?? "", () =>
        follow(
            git.submoduleUpdate(root, {
                init: !!flags.init,
                recursive: !!flags.recursive
            }),
            output
        )
    );
}

function lfs({ output, cwd, args }: Context) {
    return lfsCommand(output, rootOf(cwd), cwd, args);
}

async function tag({ output, cwd, args }: Context) {
    read("tag", args, { booleans: ["list l"] }, 0);
    for (const { name } of await git.tags(rootOf(cwd), true))
        output.print(name);
}

async function revParse({ output, cwd, args }: Context) {
    const { flags, positionals } = read(
        "rev-parse",
        args,
        {
            booleans: [
                "short",
                "abbrev-ref",
                "show-toplevel",
                "is-inside-work-tree",
                "verify"
            ]
        },
        1
    );
    const root = rootOf(cwd);
    if (flags["show-toplevel"]) output.print(root);
    if (flags["is-inside-work-tree"]) output.print("true");
    const [revision] = positionals;
    if (!revision) return;
    if (flags["abbrev-ref"]) {
        output.print(
            revision === "HEAD"
                ? (await git.status(root)).head.branch
                : revision
        );
        return;
    }
    const [{ hash }] = await git.log(root, 1, revision);
    output.print(flags.short ? hash.slice(0, 7) : hash);
}
