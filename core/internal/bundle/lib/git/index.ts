import { Git } from "../@types/index.ts";
import {
    Add,
    Branch,
    Checkout,
    Clone,
    Commit,
    CreateBranch,
    DeleteBranch,
    DeleteRemoteBranch,
    Diff,
    Fetch,
    GetConfig,
    type GitAuthor,
    type GitBranch,
    type GitCommit,
    type GitDiff,
    type GitDiffOptions,
    type GitHead,
    type GitLFSFile,
    type GitLocalBranch,
    type GitProxy,
    type GitStatus,
    type GitTag,
    HasGit,
    Head,
    Init,
    LFSFiles,
    LocalBranches,
    Log,
    Merge,
    Pull,
    Push,
    Reset,
    ResetTo,
    Restore,
    SetConfig,
    SetCredentials,
    Status,
    SubmoduleUpdate,
    Tags
} from "../@types/git.ts";
import type { Duplex } from "../bridge/duplex.ts";

export type {
    GitAuthor,
    GitBranch,
    GitCommit,
    GitDiff,
    GitDiffOptions,
    GitHead,
    GitLFSFile,
    GitLocalBranch,
    GitProxy,
    GitStatus,
    GitTag
};

// 2026-06-30: removed
export async function createGitAuthManager() {
    console.warn(
        "[WARNING]: Git auth manager has been removed. Use plugin system."
    );
    return {
        on() {
            console.warn(
                "[WARNING]: Git auth manager has been removed. Use plugin system."
            );
        }
    };
}

export function hasGit(directory: string): Promise<boolean> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: HasGit,
        data: [directory]
    });
}

/** Without a url, the repository has no remote. */
export function init(directory: string, url = "") {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Init,
        data: [directory, url]
    });
}

export function head(directory: string): Promise<GitHead> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Head,
        data: [directory]
    });
}

/**
 * `folders`: a folder git follows no file of is one entry of `untracked`,
 * with a / at its end, like in `git status`.
 */
export function status(directory: string, folders = false): Promise<GitStatus> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Status,
        data: [directory, folders]
    });
}

export function add(directory: string, path: string) {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Add,
        data: [directory, path]
    });
}

/** The last commits of a revision (a branch, a tag, a hash, HEAD~2...). */
export function log(
    directory: string,
    count = 10,
    revision = "HEAD"
): Promise<GitCommit[]> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Log,
        data: [directory, count, revision === "HEAD" ? "" : revision]
    });
}

export function clone(
    url: string,
    directory: string,
    opts?: {
        tunnel?: string;
        proxy?: GitProxy;
        /** in the directory itself when it exists, empty (else in a new
         * folder of it, named by the url) */
        into?: boolean;
    }
): Promise<Duplex> {
    // backward compat, 2026-07-08
    const options = typeof opts === "string" ? { tunnel: opts } : opts;
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Clone,
        data: [url, directory, options?.tunnel, options?.proxy, !!options?.into]
    });
}

export function commit(
    directory: string,
    message: string,
    author: GitAuthor
): Promise<string> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Commit,
        data: [directory, message, author]
    });
}

export function pull(directory: string, tunnel?: string): Promise<Duplex> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Pull,
        data: [directory, tunnel]
    });
}

/**
 * Updates every remote-tracking branch and every tag from origin,
 * without touching the worktree or the current branch.
 */
export function fetch(directory: string, tunnel?: string): Promise<Duplex> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Fetch,
        data: [directory, tunnel || ""]
    });
}

/** Pushes one branch, or all of them without one. */
export function push(
    directory: string,
    tunnel?: string,
    branch?: string
): Promise<Duplex> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Push,
        data: [directory, tunnel || "", branch || ""]
    });
}

export function reset(directory: string, hard: boolean, ...files: string[]) {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Reset,
        data: [directory, hard, ...(files || [])]
    });
}

/** Moves the current branch to a revision, like `git reset --<mode>`. */
export function resetTo(
    directory: string,
    mode: "soft" | "mixed" | "hard",
    revision = "HEAD"
): Promise<void> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: ResetTo,
        data: [directory, mode, revision]
    });
}

export async function branch(directory: string): Promise<GitBranch[]> {
    const duplex = (await globalThis.fullstacked.bridge({
        mod: Git,
        fn: Branch,
        data: [directory]
    })) as Duplex;
    const data = await duplex.promise();
    return JSON.parse(new TextDecoder().decode(data));
}

/** `local`: without asking origin for its tags */
export async function tags(
    directory: string,
    local = false
): Promise<GitTag[]> {
    const duplex = (await globalThis.fullstacked.bridge({
        mod: Git,
        fn: Tags,
        data: [directory, local]
    })) as Duplex;
    const data = await duplex.promise();
    return JSON.parse(new TextDecoder().decode(data));
}

export function checkout(
    directory: string,
    ref: string,
    create?: boolean,
    tunnel?: string
): Promise<Duplex> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Checkout,
        data: [directory, ref, !!create, tunnel || ""]
    });
}

export function merge(directory: string, branch: string) {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Merge,
        data: [directory, branch]
    });
}

export function restore(directory: string, ...files: string[]) {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Restore,
        data: [directory, ...(files || [])]
    });
}

// the files committed as Git LFS pointers, like `git lfs ls-files`
export function lfsFiles(directory: string): Promise<GitLFSFile[]> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: LFSFiles,
        data: [directory]
    });
}

/**
 * Like `git submodule update [--init] [--recursive]`: checks out the
 * submodules on the commits the repository records. clone, pull and
 * checkout leave submodules alone, as git does.
 */
export function submoduleUpdate(
    directory: string,
    opts?: { init?: boolean; recursive?: boolean; tunnel?: string }
): Promise<Duplex> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: SubmoduleUpdate,
        data: [directory, !!opts?.init, !!opts?.recursive, opts?.tunnel || ""]
    });
}

/** `global`: in the user's ~/.gitconfig, from the CLI only. */
export function setConfig(
    directory: string,
    key: string,
    value: string,
    global = false
): Promise<void> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: SetConfig,
        data: [directory, key, value, global]
    });
}

/**
 * A value of the repository's config, null when it has none. In the CLI, the
 * user's ~/.gitconfig is read after it.
 */
export async function getConfig(
    directory: string,
    key: string
): Promise<string | null> {
    const value = await globalThis.fullstacked.bridge({
        mod: Git,
        fn: GetConfig,
        data: [directory, key]
    });
    return value ?? null;
}

/**
 * What changed, as a unified diff: between the index and the working tree by
 * default, see GitDiffOptions for the others.
 */
export function diff(
    directory: string,
    options: GitDiffOptions = {}
): Promise<GitDiff> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: Diff,
        data: [directory, options]
    });
}

/**
 * The branches known here, without reaching the remote: the local ones, and
 * the remote's (`remote`, origin/main) as last fetched.
 */
export function localBranches(directory: string): Promise<GitLocalBranch[]> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: LocalBranches,
        data: [directory]
    });
}

/** Creates a branch at a revision (HEAD by default), without switching to it. */
export function createBranch(
    directory: string,
    name: string,
    revision = ""
): Promise<void> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: CreateBranch,
        data: [directory, name, revision]
    });
}

/** Refuses a branch that isn't merged in HEAD, unless forced. */
export function deleteBranch(
    directory: string,
    name: string,
    force = false
): Promise<void> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: DeleteBranch,
        data: [directory, name, force]
    });
}

/**
 * Deletes a branch on origin, like `git push origin --delete <name>`. A local
 * branch of that name stays.
 */
export function deleteRemoteBranch(
    directory: string,
    name: string,
    tunnel?: string
): Promise<Duplex> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: DeleteRemoteBranch,
        data: [directory, name, tunnel || ""]
    });
}

/**
 * Who the CLI is for a git host (github.com): for this run, and the next ones
 * with `save`. An empty username forgets the host. A project registers a
 * git-auth plugin instead.
 */
export function setCredentials(
    host: string,
    username: string,
    password: string,
    save = false
): Promise<void> {
    return globalThis.fullstacked.bridge({
        mod: Git,
        fn: SetCredentials,
        data: [host, username, password, save]
    });
}

const git = {
    hasGit,
    init,
    head,
    status,
    add,
    log,
    clone,
    commit,
    pull,
    fetch,
    push,
    reset,
    resetTo,
    branch,
    tags,
    checkout,
    merge,
    restore,
    lfsFiles,
    submoduleUpdate,
    setConfig,
    getConfig,
    setCredentials,
    diff,
    localBranches,
    createBranch,
    deleteBranch,
    deleteRemoteBranch,
    createGitAuthManager
};

export default git;
