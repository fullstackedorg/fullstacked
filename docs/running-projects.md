# Running projects

Every project you run gets a **[context](architecture.md#contexts)**: its own root, environment, streams and window. The shell is context `0`. These commands show and control the contexts of your projects folder.

## ps

```text
$ ps
ID  PARENT  WINDOW  DIRECTORY
0*  -       yes     /
2   0       yes     /demo
3   2       no      /demo/worker
```

- `ID`: the context id, what `kill`, `focus` and `reload` take. `*` marks the shell itself.
- `PARENT`: the context that ran it. `-` for none: the shell, or a project whose parent ended.
- `WINDOW`: whether a page is open for it. A project run with `--no-open` has none.
- `DIRECTORY`: its root, from the projects folder.

Ids are small numbers that get reused once a context ends.

## focus

```text
focus <id>
```

Brings the project's window to the front, restored if it was minimized. A running project without a window gets one. On iPhone, its page comes to the top of the stack.

The CLI (`fullstacked`) can't focus a browser tab: `focus` answers that it isn't supported there.

## reload

```text
reload <id>
```

Reloads the project's page in place, like a browser reload: same id, same window. Nothing is built: a bundled project loads its last build again (run `bundle <dir>` first to pick up edits), while a project run in transform mode picks up its edited files on reload, as always. As with any page reload, the project's plugins and streams start over. The projects it ran keep running, without a parent.

## logs

```text
logs [-f|--follow] [--level <level>] [--json] <id>
```

Prints what the project's page logged, with where it comes from in your files:

```text
$ logs 2 --level warn
14:02:11 warn  3 items without a price  (src/cart.ts:41)
14:02:13 error GET https://api.example.com/orders: 500  (src/orders.ts:12)
14:02:13 error Uncaught TypeError: orders.map is not a function
    at show (src/orders.ts:18)  (src/orders.ts:18)
```

- Logs are kept from the project's start with `run --logs` (or `fullstacked --logs <directory>`), otherwise from the first time you ask for them. By default they are only in the webview's devtools.
- `-f` goes on with the ones that come, until Ctrl+C. `--level` is `debug`, `log`, `info`, `warn` or `error`: that one and worse. `--json` prints one entry in JSON on each line.
- In a conversation with an [agent](cli.md#coding-agents-fullstacked-agent), `/logs <id>` attaches them to your next message.

See [`contexts.logs`](api/contexts.md#logs) for what is kept and how secrets are hidden.

## kill

```text
kill [-r|--recursive] <id>...
```

Closes projects. Each one's page is asked to exit, which closes its window; a project that doesn't exit within 3 seconds is stopped. The projects it ran keep running without a parent, unless `-r` closes them too, children first.

## exit --all

```text
exit [--all|-a]
```

`exit` ends the shell's own context. With `--all`, every project it ran, and the ones those ran, close with it.

## What happens to children

A project that runs another (with [`run`](api/run.md), or `fullstacked` from its own shell) is that project's parent. When the parent ends, its children are **released**: they keep running, with no parent in `ps`. Only `kill -r`, `exit --all` and `close(…, { recursive: true })` take the children along.

Opening a pin or a pinned project's link never starts it twice: the running project is found by its directory, released ones included, focused, and handed the link (see [Links and params](links.md)).

## From code

The same operations are [`fullstacked/contexts`](api/contexts.md): `list`, `find`, `focus`, `reload`, `logs`, `close` and `exit`.
