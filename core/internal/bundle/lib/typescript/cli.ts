import { tsc } from "./index.ts";

// `fullstacked tsc`, and `tsc` in the shell: TypeScript's own command line,
// with its options, output and exit status.

export async function tscCommand(
    args: string[],
    options: { stdio?: any[]; signal?: AbortSignal }
): Promise<number> {
    const stdout = options.stdio?.[1] ?? process.stdout;
    // the shell's terminal only goes back to the first column on \r
    const shell = !!options.stdio && !!stdout.isTTY;
    const { status } = await tsc(args, {
        signal: options.signal,
        columns: stdout.isTTY ? stdout.columns || 80 : 0,
        onOutput: (text) =>
            stdout.write(shell ? text.replace(/\r?\n/g, "\r\n") : text)
    });
    return status;
}
