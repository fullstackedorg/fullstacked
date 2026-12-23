# git

```ts
import git from "fullstacked/git";
```

Git in the core, built on [go-git](https://github.com/go-git/go-git) v6. No `git` binary is needed. Every `directory` is a path in the project, resolved like an [`fs` path](../node/system.md#the-project-sandbox). Remotes are HTTP(S). A local remote (a path of the computer or a `file://` URL) must be [in the project](../node/system.md#repositories). Credentials come from a [`git-auth` plugin](#authentication).

The types (`GitCommit`, `GitStatus`…) are exported too: `import type { GitCommit } from "fullstacked/git"`.

Functions marked _stream_ return a [Duplex](index.md#streams-and-event-emitters) of progress text (the lines `git` prints on stderr) that must be consumed for the operation to run:

```ts
const progress = await git.clone(
    "https://github.com/fullstackedorg/demo.git",
    "/demo"
);
progress.on("data", (chunk) => console.log(new TextDecoder().decode(chunk)));
progress.on("close", () => console.log("cloned"));
progress.on("error", (e) => console.error(e));
```

## Repository

| Function                                    | Returns                   | Notes                                                                                                                                                                                                                                                              |
| ------------------------------------------- | ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `hasGit(directory)`                         | `Promise<boolean>`        | Whether `directory` is a repository                                                                                                                                                                                                                                |
| `init(directory, url?)`                     | `Promise<void>`           | `git init` with default branch `main`, and `origin` set to `url` if there is one                                                                                                                                                                                   |
| `setConfig(directory, key, value, global?)` | `Promise<void>`           | Writes `.git/config`. `key` is `section.option` or `section.subsection.option` (`user.name`, `remote.origin.url`). It replaces every value of the key, and rejects one that git couldn't read back. `global` adds it to `~/.gitconfig` instead, from the CLI only. |
| `getConfig(directory, key)`                 | `Promise<string \| null>` | A value of `.git/config`, then of `~/.gitconfig` in the CLI                                                                                                                                                                                                        |

## Working tree

| Function                              | Returns                | Notes                                                                                   |
| ------------------------------------- | ---------------------- | --------------------------------------------------------------------------------------- |
| `status(directory, folders?)`         | `Promise<GitStatus>`   | See below                                                                               |
| `add(directory, path)`                | `Promise<void>`        | `"."` adds everything                                                                   |
| `restore(directory, ...files)`        | `Promise<void>`        | Restores the index and the working tree for `files`                                     |
| `reset(directory, hard, ...files)`    | `Promise<void>`        | Mixed, or hard when `hard` is `true`, optionally for `files` only                       |
| `resetTo(directory, mode, revision?)` | `Promise<void>`        | Moves the branch to a revision. `mode` is `"soft"`, `"mixed"` or `"hard"`.              |
| `commit(directory, message, author)`  | `Promise<string>`      | The new commit's hash. `author` is `{ name, email }`.                                   |
| `head(directory)`                     | `Promise<GitHead>`     | `{ branch, hash, type }`                                                                |
| `log(directory, count?, revision?)`   | `Promise<GitCommit[]>` | The last `count` commits (10) of a revision (`HEAD`): a branch, a tag, a hash, `HEAD~2` |
| `diff(directory, opts?)`              | `Promise<GitDiff>`     | See [Changes](#changes)                                                                 |

```ts
type GitStatus = {
    head: GitHead;
    staged: { [change: string]: string[] }; // e.g. { modified: ["a.ts"], added: ["b.ts"] }
    unstaged: { [change: string]: string[] };
    untracked: string[];
};
// change: "added" | "deleted" | "modified" | "copied" | "renamed" | "unmodified" | "untracked" | "unmerged" | "unknown"

type GitCommit = {
    hash: string;
    author: { name: string; email: string };
    date: string; // "Mon Jan 2 15:04:05 2006 -0700"
    message: string;
};
```

`status` and `add(".")` leave out what the `.gitignore` files and `.git/info/exclude` (this computer's own list) ignore.

### Changes

`diff` compares the index and the working tree. `{ staged: true }` compares `HEAD` and the index, `{ from }` a revision and the working tree, `{ from, to }` two revisions, `{ commit }` a commit and its parent. `paths` keeps some files or folders only, named from the repository's root.

```ts
type GitDiff = {
    files: {
        path: string;
        status: "added" | "deleted" | "modified";
        binary?: boolean;
        additions: number;
        deletions: number;
    }[];
    patch: string; // a unified diff, what `git apply` reads
};
```

## Remotes

| Function                                       | Returns                     | Notes                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| ---------------------------------------------- | --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `clone(url, directory, opts?)`                 | _stream_                    | If `directory` exists, clones into `directory/<repo name>`, or in `directory` itself with `into: true`, when it is empty. Empty repositories are allowed. A failed clone removes what it wrote.                                                                                                                                                                                                                                             |
| `pull(directory, tunnel?)`                     | _stream_                    | Pulls the current branch from `origin`. "Already up to date" isn't an error.                                                                                                                                                                                                                                                                                                                                                                |
| `fetch(directory, tunnel?)`                    | _stream_                    | Updates every remote-tracking branch and tag. The working tree is left alone.                                                                                                                                                                                                                                                                                                                                                               |
| `push(directory, tunnel?, branch?)`            | _stream_                    | Pushes to `origin`: every branch, or only `branch`                                                                                                                                                                                                                                                                                                                                                                                          |
| `checkout(directory, ref, create?, tunnel?)`   | _stream_                    | `ref` is a branch, tag or commit. A branch or tag that exists only on the remote is fetched first. `create: true` makes a new branch at HEAD and keeps local changes, like `git checkout -b`. Switching to an existing branch, tag or commit with uncommitted changes to tracked files fails with `worktree contains unstaged changes` and leaves HEAD where it was. An unknown ref fails with `cannot find branch, tag or commit "<ref>"`. |
| `merge(directory, branch)`                     | `Promise<void>`             | go-git's merge (fast-forward), then a hard reset of the working tree to the result. `branch` is a local one, or `origin/<name>` as last fetched.                                                                                                                                                                                                                                                                                            |
| `branch(directory)`                            | `Promise<GitBranch[]>`      | `{ name, remote, local }[]`, local branches merged with `origin`'s (**needs the network**)                                                                                                                                                                                                                                                                                                                                                  |
| `localBranches(directory)`                     | `Promise<GitLocalBranch[]>` | `{ name, hash, remote }[]`, the local branches and `origin`'s as last fetched, without the network                                                                                                                                                                                                                                                                                                                                          |
| `createBranch(directory, name, revision?)`     | `Promise<void>`             | At a revision (`HEAD`), without switching to it                                                                                                                                                                                                                                                                                                                                                                                             |
| `deleteBranch(directory, name, force?)`        | `Promise<void>`             | Refuses a branch that isn't merged in `HEAD`, unless forced                                                                                                                                                                                                                                                                                                                                                                                 |
| `deleteRemoteBranch(directory, name, tunnel?)` | _stream_                    | Deletes a branch on `origin`, and `origin/<name>` here. A local branch of that name stays. A branch `origin` doesn't have, or refuses to delete (its default one, usually), is an error.                                                                                                                                                                                                                                                    |
| `tags(directory, local?)`                      | `Promise<GitTag[]>`         | `{ name, hash, remote, local }[]`, also from `origin` (**needs the network**) unless `local`                                                                                                                                                                                                                                                                                                                                                |

`clone`'s `opts` is `{ tunnel?: string; proxy?: { url: string; headers: Record<string, string> }; into?: boolean }`. For backward compatibility, a plain string is taken as the tunnel name.

- **`tunnel`**: the name of a registered [tunnel](tunnel.md). The git HTTP traffic goes through it.
- **`proxy`**: a reverse proxy URL and extra headers. They are saved in the clone's `.git/config` (`http.proxy`, `http.extraHeader`), so later pulls and pushes use them too.

Before a clone, pull, push or fetch, the core sends a `HEAD` request to the remote's host, so an unreachable host fails fast with a clear error.

## Submodules

Like git, `clone`, `pull` and `checkout` leave submodules alone. `submoduleUpdate(directory, opts?)` (_stream_) is `git submodule update`, in its default checkout mode; `opts` is `{ init?: boolean; recursive?: boolean; tunnel?: string }`.

- Each initialized submodule ends on the commit the repository records, HEAD detached (`Submodule path '<path>': checked out '<hash>'`). Without `init`, uninitialized submodules are skipped.
- `init` first registers every submodule of `.gitmodules` (`Submodule '<name>' (<url>) registered for path '<path>'`), like `git submodule init`. Relative URLs (`./`, `../`) resolve against `origin`.
- A submodule already on its commit is left as it is, local changes included. One that must move with local changes fails with `Unable to checkout submodule path '<path>'`.
- A submodule fetches only when it lacks the commit, so an update after a `checkout` to an earlier version works offline.
- `recursive` does the same in every submodule, `init` included.
- Each submodule [authenticates](#authentication) for its own host. The tunnel and the proxy's extra headers only reach the remote's own host.

```ts
await (await git.clone(url, "/repo")).promise();
await (
    await git.submoduleUpdate("/repo", { init: true, recursive: true })
).promise();
```

## Git LFS

Files that a `.gitattributes` sends through `filter=lfs` work like with `git-lfs`: the working tree holds their content, commits hold their pointer.

- After `clone`, `checkout`, `pull`, a hard `reset`, `restore` and `merge`, the core swaps the LFS pointer files in the working tree for their content. It downloads the objects missing from `.git/lfs/objects` (the store `git-lfs` uses) and checks each object's sha256 and size. Stream functions print `Downloading LFS objects: …` progress.
- `status` shows an LFS file as unchanged while its content matches the commit. `add` stages a changed LFS file as its pointer and keeps its content in `.git/lfs/objects`. The index records the size of the content, like `git-lfs` does, so a native `git status` on the same repository agrees.
- Patterns are matched like git matches them, `[[:space:]]` and the other POSIX classes included. A file is LFS only if a `.gitattributes` pattern sends it through `filter=lfs` when it is added: add the pattern first, then the file. The FullStacked shell's `git lfs track "<pattern>"` writes the line `git lfs track` writes; `git lfs untrack` and `git lfs ls-files` work too.
- `lfsFiles(directory)` returns the committed LFS files as `{ path, oid, size, downloaded }[]`. `downloaded` is `false` while the working tree holds the pointer.
- Before `push` sends anything, it uploads the LFS objects of the commits the remote lacks (`Uploading LFS objects: …`), with the server's verify step when it asks for one. A failed upload stops the push.
- The LFS server is `lfs.url` or `remote.origin.lfsurl` in `.git/config`, then `lfs.url` in `.lfsconfig`, then `<remote>.git/info/lfs`. Requests to it use the remote's tunnel, proxy and [credentials](#authentication). Transfers served by another host (object storage) get only the headers the LFS server gives for them.
- A file that cannot be downloaded keeps its pointer, and the operation fails with `Git LFS file(s) could not be downloaded`. The git part of the operation is kept (a clone stays), and the next `pull` or `checkout` retries.
- Remote over SSH: the LFS server is derived as `https://<host>/<path>.git/info/lfs`, and `git-lfs-authenticate` isn't run, so only public LFS servers or a configured `lfs.url` work. File locking isn't supported.

## Authentication

The core asks for credentials only when a remote answers that authentication is required. It calls the context's **`git-auth` plugin** with the host and expects `{ username, password }` (a token goes in `password`), then retries once. Credentials are cached per host for the context's lifetime and dropped if they fail.

```ts
import plugin from "fullstacked/plugin";

await plugin.register("git-auth", {
    callback: async (host) => {
        if (host === "github.com")
            return {
                username: "x-access-token",
                password: process.env.GITHUB_TOKEN
            };
        return {};
    }
});
```

A context can have one `git-auth` plugin. With none, an authenticated remote fails with `no git auth plugins`. The CLI and the scripts it runs (`-f`) have no plugin: they use the credentials saved for [`fullstacked git`](../cli.md#git-fullstacked-git), and `setCredentials(host, username, password, save?)` sets them. The FullStacked app's shell registers one that prompts in the terminal and stores credentials in `/.git-credentials`.

## Removed

`createGitAuthManager()` was replaced by the `git-auth` plugin. Calling it only logs a warning.
