import { readLine, terminalOf } from "../agent/terminal.ts";
import path from "../path/index.ts";
import { messageOf } from "./command.ts";
import { verifyFullStackedCloudCommand } from "./signature.ts";
import { localScript } from "./target.ts";

// `fullstacked exec`, and `exec` in the shell: a script from a URL, or from a
// file. A downloaded one runs from memory, as if it were in the folder.

/** A script to run, with its text when it isn't on the disk */
export type Script = { file: string; contents?: string; args: string[] };

type ExecOptions = {
    stdio?: any[];
    signal?: AbortSignal;
    run(script: Script): Promise<number>;
};

const HELP = `Usage: exec [-y] <url | file> [arguments]

Runs a script, downloaded or from a file, with the arguments after it.
A script from a URL runs once you agree.

  -y, --yes   Run it without asking`;

const DOWNLOAD_TIMEOUT = 30_000;

export async function execCommand(
    args: string[],
    { stdio, signal, run }: ExecOptions
): Promise<number> {
    const terminal = terminalOf(stdio);
    const print = (text: string) => terminal.write(text + "\n");
    const fail = (message: string) => {
        print(`exec: ${message}`);
        return 1;
    };

    const isYes = (arg: string) => arg === "-y" || arg === "--yes";
    const [target, ...scriptArgs] = args.filter((arg) => !isYes(arg));
    if (!target || ["-h", "--help", "help"].includes(target)) {
        print(HELP);
        return 0;
    }
    if (target.startsWith("-")) return fail(`${target} isn't an option`);

    const file = await localScript(target);
    if (file) return run({ file, args: scriptArgs });

    const url = urlOf(target);
    if (!url) return fail(`${target} isn't a file or a URL`);

    const agreed =
        args.some(isYes) || verifyFullStackedCloudCommand(["exec", ...args]);
    if (!agreed) {
        if (!terminal.interactive) {
            return fail(`--yes is needed to run ${url} without a terminal`);
        }
        const question = `Download and execute from ${url}? [Y/n] `;
        const answer = await readLine(terminal, question, { signal });
        if (typeof answer !== "string") return 1;
        if (!/^(y|yes)?$/i.test(answer.trim())) return 0;
    }

    let contents: string;
    try {
        contents = await download(url, signal);
    } catch (e: any) {
        return fail(messageOf(e));
    }
    const name = scriptName(url);
    return run({ file: path.resolve(name), contents, args: scriptArgs });
}

/** `https://…`, or a host alone: `install.example.com` */
function urlOf(target: string) {
    const hasScheme = /^https?:\/\//i.test(target);
    // ./missing.ts is a file that isn't there
    if (!hasScheme && (!target.includes(".") || /^[./\\]/.test(target))) {
        return null;
    }
    try {
        return new URL(hasScheme ? target : `https://${target}`);
    } catch {
        return null;
    }
}

async function download(url: URL, signal?: AbortSignal) {
    const controller = new AbortController();
    const abort = () => controller.abort();
    if (signal?.aborted) abort();
    signal?.addEventListener("abort", abort);
    const timeout = setTimeout(abort, DOWNLOAD_TIMEOUT);
    try {
        const response = await fetch(url.toString(), {
            signal: controller.signal
        });
        if (!response.ok) {
            throw new Error(
                `${url} answered ${response.status} ${response.statusText}`.trim()
            );
        }
        return await response.text();
    } catch (e: any) {
        if (signal?.aborted) throw new Error("download aborted");
        if (controller.signal.aborted) throw new Error("download timed out");
        throw e;
    } finally {
        clearTimeout(timeout);
        signal?.removeEventListener("abort", abort);
    }
}

/** What the script is called in its errors */
function scriptName(url: URL) {
    const name = path.basename(url.pathname) || "script";
    return path.extname(name) ? name : `${name}.ts`;
}
