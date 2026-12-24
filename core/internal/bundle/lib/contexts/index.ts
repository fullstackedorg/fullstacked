import { Contexts } from "../@types/index.ts";
import {
    Close,
    Find,
    Get,
    List,
    ReadLogs,
    Reload,
    Watch,
    WatchLogs
} from "../@types/contexts.ts";
import { Exit } from "../@types/router.ts";
import { Core } from "../@types/index.ts";
import type { LogEntry } from "../@types/index.ts";
import type { ContextInfo } from "../@types/store.ts";
import type { Duplex } from "../bridge/duplex.ts";
import type { EventEmitter } from "../bridge/eventEmitter.ts";
import path from "../path/index.ts";

export type { ContextInfo, LogEntry };

type ContextRef = number | Pick<ContextInfo, "id" | "serial">;

function refData(context: ContextRef): [number, number] {
    return typeof context === "number"
        ? [context, 0]
        : [context.id, context.serial];
}

/**
 * The running contexts in this context's root or under it, this one
 * included, by id. `directory` is relative to this context's root (`"/"`,
 * `"/demo"`).
 */
export async function list(): Promise<ContextInfo[]> {
    return (await globalThis.fullstacked.bridge({
        mod: Contexts,
        fn: List
    })) as ContextInfo[];
}

/**
 * The running contexts of the project in `directory` (relative to this
 * context's working directory, like `run`), orphans included, never one in
 * safe mode or this context itself: how a context finds a project before
 * running it again. Rejects a directory outside of this context's root.
 */
export async function find(directory: string): Promise<ContextInfo[]> {
    return (await globalThis.fullstacked.bridge({
        mod: Contexts,
        fn: Find,
        data: [path.resolve(directory)]
    })) as ContextInfo[];
}

/** One running context of this context's root or under it. */
export async function get(context: ContextRef): Promise<ContextInfo> {
    return (await globalThis.fullstacked.bridge({
        mod: Contexts,
        fn: Get,
        data: refData(context)
    })) as ContextInfo;
}

/**
 * Closes a context: its page is asked to exit, which closes its window. With
 * `recursive`, the contexts it ran close first, otherwise they keep running
 * without a parent. Pass the `{ id, serial }` of `list()` to never close a
 * context that took the id of one that ended since.
 */
export async function close(
    context: ContextRef,
    options?: { recursive?: boolean }
): Promise<void> {
    await globalThis.fullstacked.bridge({
        mod: Contexts,
        fn: Close,
        data: [...refData(context), !!options?.recursive]
    });
}

/**
 * Reloads the page of a context in place, like a browser reload: same
 * context id and window. Nothing is built. Its plugins and streams reset as
 * on any page reload, the contexts it ran keep running without a parent.
 * With `styles`, only its stylesheets load again and the page keeps its
 * state: what to call when nothing but CSS changed.
 */
export async function reload(
    context: ContextRef,
    options?: { styles?: boolean }
): Promise<void> {
    await globalThis.fullstacked.bridge({
        mod: Contexts,
        fn: Reload,
        data: [...refData(context), !!options?.styles]
    });
}

export type LogOptions = {
    /** only the entries after the one with this id */
    after?: number;
    /** only this level and the worse ones */
    level?: "debug" | "log" | "info" | "warn" | "error";
};

function logsData(context: ContextRef, options?: LogOptions) {
    return [
        ...refData(context),
        options?.after ?? 0,
        ...(options?.level ? [options.level] : [])
    ];
}

/**
 * What the page of a context logged: its console, uncaught errors, failed
 * requests, and where in the project's files. The last 1000 entries, until
 * the context ends. They are kept from its start when it was run with `logs`,
 * otherwise from the first time they are asked for.
 */
export async function logs(
    context: ContextRef,
    options?: LogOptions
): Promise<LogEntry[]> {
    return (await globalThis.fullstacked.bridge({
        mod: Contexts,
        fn: ReadLogs,
        data: logsData(context, options)
    })) as LogEntry[];
}

/**
 * Calls `onEntries` with what `logs` returns, then with each new batch.
 * `ended` resolves once the context ended, or `stop` was called.
 */
export async function watchLogs(
    context: ContextRef,
    onEntries: (entries: LogEntry[]) => void,
    options?: LogOptions
): Promise<{ stop(): void; ended: Promise<void> }> {
    const duplex = (await globalThis.fullstacked.bridge({
        mod: Contexts,
        fn: WatchLogs,
        data: logsData(context, options)
    })) as Duplex;
    const emitter = duplex.eventEmitter() as EventEmitter<{
        entries: [LogEntry[]];
    }>;
    let stopped = false;
    emitter.on("entries", (entries) => {
        if (!stopped) onEntries(entries);
    });
    const ended = new Promise<void>((resolve) => duplex.on("close", resolve));
    await duplex.open();
    return {
        stop() {
            if (stopped) return;
            stopped = true;
            duplex.end();
        },
        ended
    };
}

/** An entry as a line of text: its time, its level, its text and its source. */
export function formatLog(entry: LogEntry): string {
    const time = new Date(entry.time).toTimeString().slice(0, 8);
    const source = entry.source ? `  (${entry.source})` : "";
    return `${time} ${entry.level.padEnd(5)} ${entry.text}${source}`;
}

/**
 * Brings the window of a running context to the front, and opens one for a
 * context that has none. Rejects where the host can't focus a window (the
 * Node CLI: a browser tab can't be focused reliably).
 */
export async function focus(context: ContextRef): Promise<void> {
    const info = await get(context);
    // the host's focus opens a window for a context that has none, and knows
    // a window still opening (a page that hasn't connected yet, info.window
    // false): opening one here would make a second
    if (await globalThis.fullstacked.focus?.(info.id)) return;
    if (!info.window && globalThis.fullstacked.open) {
        globalThis.fullstacked.open(info.id);
        return;
    }
    throw new Error("this host can't focus a window");
}

/**
 * Ends this context, like `process.exit()`. With `all`, the contexts it ran
 * and theirs close too, otherwise they keep running without a parent.
 */
export function exit(options?: { all?: boolean }) {
    globalThis.fullstacked.bridge(
        { mod: Core, fn: Exit, data: [!!options?.all] },
        true
    );
    globalThis.fullstacked.exit?.();
}

// Each stylesheet of the project loads again next to the one it replaces,
// which goes once the new one applies: the page is never without styles.
function reloadStyles() {
    const links = document.querySelectorAll<HTMLLinkElement>(
        "link[rel=stylesheet][href]"
    );
    for (const link of links) {
        const url = new URL(link.href);
        if (url.origin !== location.origin) continue;
        url.searchParams.set("fullstacked-reload", String(Date.now()));
        const next = link.cloneNode() as HTMLLinkElement;
        next.href = url.href;
        next.onload = () => link.remove();
        next.onerror = () => next.remove();
        link.after(next);
    }
}

// The page's control stream: the core asks the page to close or to reload
// itself (another context called close or reload). One per page, the
// bundles of the page share it.
export async function watchControl() {
    if (globalThis.fullstacked.controlStream) return;
    globalThis.fullstacked.controlStream = true;
    try {
        const duplex = (await globalThis.fullstacked.bridge({
            mod: Contexts,
            fn: Watch
        })) as Duplex;
        const emitter = duplex.eventEmitter() as EventEmitter<{
            exit: [];
            reload: [];
            styles: [];
            logs: [];
        }>;
        emitter.on("exit", () => {
            if (globalThis.fullstacked.exit) {
                globalThis.fullstacked.exit();
            } else {
                globalThis.close?.();
            }
        });
        emitter.on("reload", () => {
            globalThis.location?.reload();
        });
        emitter.on("styles", reloadStyles);
        // its logs are asked for: they are kept from now on
        emitter.on("logs", () => {
            const script = document.createElement("script");
            script.src = "/@fullstacked/logs.js";
            document.head.append(script);
        });
        await duplex.open();
    } catch (e) {
        globalThis.fullstacked.controlStream = false;
        console.warn("contexts: no control stream", e);
    }
}

const contexts = {
    list,
    find,
    get,
    logs,
    watchLogs,
    formatLog,
    close,
    reload,
    focus,
    exit
};

export default contexts;
