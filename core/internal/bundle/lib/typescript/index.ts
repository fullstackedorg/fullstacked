import { Typescript } from "../@types/index.ts";
import { Tsc, Version, type TscResult } from "../@types/typescript.ts";

export type { TscResult };

// TypeScript's compiler, compiled into the core (CLI2-9). Only reached as
// fullstacked/typescript: `import ts from "typescript"` stays npm's package.

/** The TypeScript version in the core, e.g. "7.1.2". */
export async function version(): Promise<string> {
    return (await globalThis.fullstacked.bridge({
        mod: Typescript,
        fn: Version
    })) as string;
}

/**
 * Runs `tsc ...args` in `cwd` (the context's root by default): with no
 * arguments, it type-checks the project of the tsconfig.json found there.
 * Resolves with tsc's exit status (0: no errors) and what it printed.
 */
export async function tsc(
    args: string[] = [],
    options?: { cwd?: string }
): Promise<TscResult> {
    return (await globalThis.fullstacked.bridge({
        mod: Typescript,
        fn: Tsc,
        data: [options?.cwd ?? "", ...args]
    })) as TscResult;
}

export default { version, tsc };
