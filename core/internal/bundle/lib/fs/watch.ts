// nodejs source: https://nodejs.org/docs/latest/api/fs.html#fswatchfilename-options-listener

import { EventEmitter } from "events";
import { Exists, WatchPath } from "../@types/fs.ts";
import { Fs } from "../@types/index.ts";
import type { Duplex } from "../bridge/duplex.ts";
import type { EventEmitter as DuplexEvents } from "../bridge/eventEmitter.ts";
import { formatPathLike, type PathLike } from "./common.ts";

export type WatchEventType = "rename" | "change";

type Ignore = string | RegExp | ((filename: string) => boolean);

export type WatchOptions = {
    /** With the folders in it. */
    recursive?: boolean;
    /** False lets the program end while it watches. */
    persistent?: boolean;
    encoding?: "utf8" | "utf-8";
    signal?: AbortSignal;
    /**
     * What to leave out: names of files or folders, wherever they are, or
     * tests of the path relative to the watched folder.
     */
    ignore?: Ignore | readonly Ignore[];
};

export type WatchListener = (
    eventType: WatchEventType,
    filename: string
) => void;

type FileEvent = { eventType: WatchEventType; filename: string };

const isName = (rule: Ignore): rule is string => typeof rule === "string";

// The names go to the core, which then doesn't read these folders. Node takes
// globs: an error rather than a rule that matches nothing.
function ignoreRules(ignore: WatchOptions["ignore"]) {
    const rules = ([] as Ignore[]).concat(ignore ?? []);
    const names = rules.filter(isName);
    const glob = names.find((name) => /[*?[\]{}/\\]/.test(name));
    if (glob !== undefined) {
        throw new TypeError(
            `ignore takes the names of files and folders, not "${glob}": use a RegExp or a function`
        );
    }
    const tests = rules.filter((rule) => !isName(rule));
    const ignored = (filename: string) =>
        tests.some((rule) =>
            rule instanceof RegExp
                ? filename.search(rule) !== -1
                : (rule as (filename: string) => boolean)(filename)
        );
    return { names, ignored };
}

function missing(path: string) {
    const error = new Error(
        `ENOENT: no such file or directory, watch '${path}'`
    ) as NodeJS.ErrnoException;
    return Object.assign(error, { code: "ENOENT", syscall: "watch", path });
}

export class FSWatcher extends EventEmitter {
    private duplex: Duplex | null = null;
    private closed = false;
    private open = false;
    private persistent: boolean;

    constructor(path: string, options: WatchOptions) {
        super();
        this.persistent = options.persistent ?? true;
        const { names, ignored } = ignoreRules(options.ignore);
        const { signal } = options;
        if (signal?.aborted) {
            this.close();
            return;
        }
        signal?.addEventListener("abort", () => this.close(), { once: true });
        // thrown here, like Node does
        const exists = globalThis.fullstacked.bridge(
            { mod: Fs, fn: Exists, data: [path] },
            true
        );
        if (!exists) throw missing(path);
        this.start(path, options.recursive ?? false, names, ignored).catch(
            (err) => this.fail(err instanceof Error ? err : new Error(err))
        );
    }

    private async start(
        path: string,
        recursive: boolean,
        names: string[],
        ignored: (filename: string) => boolean
    ) {
        const duplex = (await globalThis.fullstacked.bridge({
            mod: Fs,
            fn: WatchPath,
            data: [path, recursive, ...names]
        })) as Duplex;
        if (this.closed) {
            duplex.end();
            return;
        }
        this.duplex = duplex;
        const events = duplex.eventEmitter() as DuplexEvents<{
            ready: [];
            changes: [FileEvent[]];
            error: [string];
        }>;
        events.on("changes", (changes) => {
            for (const { eventType, filename } of changes) {
                if (this.closed) return;
                if (!ignored(filename))
                    this.emit("change", eventType, filename);
            }
        });
        events.on("error", (message) => this.fail(new Error(message)));
        events.on("ready", () => {
            if (!this.closed) this.emit("ready");
        });
        // the context stopped
        duplex.on("close", () => this.close());
        const opening = duplex.open();
        this.open = true;
        if (!this.persistent) globalThis.fullstacked.keepAlive?.(-1);
        await opening;
    }

    private fail(error: Error) {
        if (this.closed) return;
        this.close();
        this.emit("error", error);
    }

    /** The program doesn't end while it watches: how it starts. */
    ref(): this {
        this.keep(true);
        return this;
    }

    unref(): this {
        this.keep(false);
        return this;
    }

    private keep(persistent: boolean) {
        if (this.persistent === persistent) return;
        this.persistent = persistent;
        if (this.open && !this.closed)
            globalThis.fullstacked.keepAlive?.(persistent ? 1 : -1);
    }

    close() {
        if (this.closed) return;
        this.closed = true;
        // the end of the stream gives back what it held
        if (this.open && !this.persistent)
            globalThis.fullstacked.keepAlive?.(1);
        this.duplex?.end();
        queueMicrotask(() => this.emit("close"));
    }
}

/**
 * Tells what changes in a folder, or to a file, whoever writes there: "rename"
 * for a name that appears or disappears, "change" for new contents. The watcher
 * also emits "ready": what changes from then on is told.
 */
export function watch(
    path: PathLike,
    options?: WatchOptions | WatchOptions["encoding"] | WatchListener | null,
    listener?: WatchListener
): FSWatcher {
    const onChange = typeof options === "function" ? options : listener;
    const opts = options && typeof options === "object" ? options : {};
    const watcher = new FSWatcher(formatPathLike(path), opts);
    if (onChange) watcher.on("change", onChange);
    return watcher;
}

/** The same, as an async iterator, until its signal aborts or its loop ends. */
export async function* watchChanges(
    path: PathLike,
    options?: WatchOptions | WatchOptions["encoding"]
): AsyncGenerator<FileEvent, void, void> {
    const opts = typeof options === "object" ? options : {};
    opts.signal?.throwIfAborted();
    const changes: FileEvent[] = [];
    let failure: Error | null = null;
    let wake = () => {};
    const watcher = watch(path, opts, (eventType, filename) => {
        changes.push({ eventType, filename });
        wake();
    });
    watcher.on("error", (error: Error) => {
        failure = error;
        wake();
    });
    watcher.on("close", () => wake());
    try {
        while (true) {
            while (changes.length > 0) yield changes.shift()!;
            if (failure) throw failure;
            opts.signal?.throwIfAborted();
            await new Promise<void>((resolve) => (wake = resolve));
        }
    } finally {
        watcher.close();
    }
}
