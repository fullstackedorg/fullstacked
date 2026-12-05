import { Contexts } from "../@types/index.ts";
import { Close, Find, Get, List, Reload, Watch } from "../@types/contexts.ts";
import { Exit } from "../@types/router.ts";
import { Core } from "../@types/index.ts";
import type { ContextInfo } from "../@types/store.ts";
import type { Duplex } from "../bridge/duplex.ts";
import type { EventEmitter } from "../bridge/eventEmitter.ts";
import { bundle, prepare } from "../bundle/index.ts";
import path from "../path/index.ts";

export type { ContextInfo };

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

export type ReloadResult = {
    // build errors and warnings (esbuild messages): with errors, the page
    // was not reloaded
    Errors: any[];
    Warnings: any[];
};

/**
 * Builds the project of a context again (a bundle, or `prepare` in transform
 * mode) and reloads its page in place: same context id and window. Its
 * plugins and streams reset as on any page reload, the contexts it ran keep
 * running without a parent. With build errors, nothing is reloaded.
 */
export async function reload(context: ContextRef): Promise<ReloadResult> {
    const info = await get(context);
    // relative to this context's root: absolute for path.resolve
    const result = info.transform
        ? await prepare(info.directory)
        : await bundle(info.directory);
    if (result.Errors?.length) {
        return { Errors: result.Errors, Warnings: result.Warnings ?? [] };
    }
    await globalThis.fullstacked.bridge({
        mod: Contexts,
        fn: Reload,
        data: refData(info)
    });
    return { Errors: [], Warnings: result.Warnings ?? [] };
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
        await duplex.open();
    } catch (e) {
        globalThis.fullstacked.controlStream = false;
        console.warn("contexts: no control stream", e);
    }
}

const contexts = { list, find, get, close, reload, focus, exit };

export default contexts;
