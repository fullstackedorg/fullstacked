import type { Duplex } from "../bridge/duplex.ts";
import type { EventEmitter } from "../bridge/eventEmitter.ts";
import { Typescript } from "../@types/index.ts";
import { Tsc, Version } from "../@types/typescript.ts";

// TypeScript's compiler, compiled into the core (CLI2-9). Only reached as
// fullstacked/typescript: `import ts from "typescript"` stays npm's package.

export type TscOptions = {
    /** Where tsc runs: the current directory by default. */
    cwd?: string;
    /** Called with what tsc prints, as it prints it. */
    onOutput?: (text: string) => void;
    /** A terminal's width: the output is for a terminal, with colors. */
    columns?: number;
    /** Stops tsc: the way to end `--watch`. */
    signal?: AbortSignal;
};

export type TscResult = {
    /** tsc's exit status: 0 when the project has no errors. */
    status: number;
    /** What tsc printed. */
    output: string;
};

// what a shell gives a command stopped with Ctrl+C
const STOPPED = 130;

/** The TypeScript version in the core, e.g. "7.1.2". */
export async function version(): Promise<string> {
    return (await globalThis.fullstacked.bridge({
        mod: Typescript,
        fn: Version
    })) as string;
}

/**
 * Runs `tsc ...args`: with no arguments, it type-checks the project of the
 * tsconfig.json found in the current directory. It writes only in the
 * project's folder.
 */
export async function tsc(
    args: string[] = [],
    options?: TscOptions
): Promise<TscResult> {
    const signal = options?.signal;
    if (signal?.aborted) return { status: STOPPED, output: "" };

    const duplex = (await globalThis.fullstacked.bridge({
        mod: Typescript,
        fn: Tsc,
        data: [options?.cwd ?? "", options?.columns ?? 0, ...args]
    })) as Duplex;
    const events: EventEmitter<{ output: [string]; done: [number] }> =
        duplex.eventEmitter();

    let output = "";
    events.on("output", (text) => {
        output += text;
        options?.onOutput?.(text);
    });
    const status = await new Promise<number>((resolve) => {
        events.on("done", resolve);
        const stop = () => {
            duplex.end();
            resolve(STOPPED);
        };
        if (signal?.aborted) stop();
        else signal?.addEventListener("abort", stop, { once: true });
    });
    return { status, output };
}

export default { version, tsc };
