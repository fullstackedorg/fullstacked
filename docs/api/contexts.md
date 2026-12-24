# contexts

```ts
import contexts from "fullstacked/contexts";
```

The running projects ([contexts](../architecture.md#contexts)) of this context's root and below: list them, find a project, focus, reload or close it, and read its logs. The shell's `ps`, `focus`, `reload`, `kill` and `logs` use it, see [Running projects](../running-projects.md).

```ts
list(): Promise<ContextInfo[]>
find(directory: string): Promise<ContextInfo[]>
get(context: Context): Promise<ContextInfo>
focus(context: Context): Promise<void>
reload(context: Context, options?: { styles?: boolean }): Promise<void> // reloads the page in place, builds nothing
logs(context: Context, options?: LogOptions): Promise<LogEntry[]>
watchLogs(context: Context, onEntries: (entries: LogEntry[]) => void, options?: LogOptions): Promise<{ stop(): void; ended: Promise<void> }>
formatLog(entry: LogEntry): string
close(context: Context, options?: { recursive?: boolean }): Promise<void>
exit(options?: { all?: boolean }): void
```

```ts
type Context = number | { id: number; serial: number }; // an id, or a ContextInfo

type ContextInfo = {
    id: number;
    serial: number; // never reused, unlike id
    directory: string; // relative to this context's root: "/", "/demo"
    parent: number | null; // the context that ran it, when this one sees it
    children: number[];
    window: boolean; // a page is open for it
    safe: boolean;
    transform: boolean;
    logs: boolean; // its logs are kept
    self: boolean; // this context
};
```

- `find(directory)`: the running contexts of a project, `directory` relative to the working directory like [`run`](run.md). Released contexts count, contexts in safe mode and this one don't. How a context checks a project isn't running before it runs it again.
- `focus`: brings the context's window to the front, and opens one for a context without a window. Rejects where the host can't focus windows (the Node CLI).
- `reload`: reloads the context's page in place, like a browser reload, same id and window. Nothing is built: a bundled project reloads its last build (run `bundle` first for new sources), a project in transform mode picks up its edited sources. With `{ styles: true }`, only the stylesheets of a bundled project load again, and the page keeps its state: for a build that changed nothing but CSS. Rejects a context without a page to reload.
- `close`: asks the context's page to exit, which closes its window; it ends after 3 seconds if it didn't. With `recursive`, the contexts it ran close first, otherwise they keep running without a parent.
- `exit`: ends this context, like `process.exit()`. With `all`, the contexts it ran (and theirs) close too.

Pass a `ContextInfo` of `list()` (its `id` and `serial`) to `focus`, `reload` and `close` to be sure to reach that context and not one that took its id since. A number reaches the context holding that id now.

A context sees and acts on the contexts of its root and below only.

## Logs

```ts
type LogOptions = {
    after?: number; // only the entries after the one with this id
    level?: "debug" | "log" | "info" | "warn" | "error"; // this one and worse
};

type LogEntry = {
    id: number; // 1, 2, 3… in the context
    time: number; // milliseconds since 1970
    level: "debug" | "log" | "info" | "warn" | "error";
    kind: "console" | "error" | "request" | "resource" | "load";
    text: string;
    source?: string; // "src/app.ts:12", or "src/app.ts"
    code?: string; // that line, as it ran
};
```

A page's console goes to the webview's devtools, and nowhere else, unless its logs are **kept**: from its start with [`run`'s `logs`](run.md#logs), or from the first time `logs` or `watchLogs` asks for them. The devtools show everything all the same.

```ts
import contexts from "fullstacked/contexts";

const [todo] = await contexts.find("/projects/todo");
const errors = await contexts.logs(todo, { level: "error" });

const { stop } = await contexts.watchLogs(todo, (entries) =>
    entries.forEach((entry) => print(contexts.formatLog(entry)))
);
```

- **What is kept**: the page's `console` (`kind: "console"`), uncaught errors and rejections with their stack (`error`), `fetch` calls that fail or answer 400 and above (`request`: method, address without its query, status), images, scripts and stylesheets that don't load (`resource`), and each load of the page (`load`), so a reader knows what came since the last reload. Not the console of the page's workers.
- **How much**: the last 1,000 entries, 1 MB at most, in memory, until the context ends. An entry's text stops at 16 KB.
- **`source`** is the first place of the project's own files in the stack. In transform mode it is exact. In a bundle, the file is known, and the line when its code reads the same in one place of that file. A production build (`--build`) has neither: positions are the bundle's.
- **Secrets**: a value of the context's environment whose name looks like a secret's (`AUTH_TOKEN`, `API_KEY`, `DB_PASSWORD`…) is replaced by `[AUTH_TOKEN]`, the password of an address and the value of an `Authorization` header by `[hidden]`. Anything else a project prints is in its logs, so mind who reads them.
- `watchLogs` calls back with the entries kept so far, then with each batch, about ten times a second. `ended` resolves when the context ends.
