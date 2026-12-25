import os from "../os/index.ts";
import path from "../path/index.ts";
import { process } from "../process/index.ts";

// What `fullstacked git` and `fullstacked npm` share: their options, and where
// they print. They answer agents as much as people: plain lines, an exit code,
// and an error for what they don't do, never a silent guess.

export type CommandOptions = {
    stdio?: any[];
    signal?: AbortSignal;
    computer?: Computer;
    /** where scripts run, when it isn't the computer: an app's shell */
    scripts?: Scripts;
};

/** What runs the scripts of package.json. */
export type Scripts = {
    /** the commands a project's scripts find, `fullstacked` aside */
    commands(project: string): string[];
    /** runs a line with those: its exit code */
    run(
        line: string,
        project: string,
        env?: Record<string, string>
    ): Promise<number>;
};

/** What the CLI can do on its computer, and an app can't. */
export type Computer = Scripts & {
    /** a folder where `fullstacked` is this very CLI, for a PATH */
    bin: () => string;
    /** who commits, where the environment says it like for git */
    author(): { name?: string; email?: string };
    /** a file anywhere on it, from where the CLI runs or from ~ */
    read(file: string): Promise<Uint8Array>;
};

export type Output = {
    /** a line of the result, on stdout */
    print(text: string): void;
    /** a line about the command, on stderr */
    note(text: string): void;
    /** progress as it comes, for a person only */
    progress(text: string | Uint8Array): void;
    /** someone looks at it: colors and progress */
    terminal: boolean;
    /** the terminal's width */
    columns: number;
};

export function outputOf(stdio?: any[]): Output {
    const stdout = stdio?.[1] ?? process.stdout;
    const stderr = stdio?.[2] ?? process.stderr;
    const terminal = !!stdout.isTTY;
    // the shell's terminal only goes back to the first column on \r
    const text = (text: string) =>
        stdio && terminal ? text.replace(/\r?\n/g, "\r\n") : text;
    return {
        terminal,
        columns: stdout.columns || 80,
        print: (line) => stdout.write(text(line + "\n")),
        note: (line) => stderr.write(text(line + "\n")),
        progress: (chunk) => {
            if (!terminal) return;
            stderr.write(
                text(
                    typeof chunk === "string"
                        ? chunk
                        : new TextDecoder().decode(chunk)
                )
            );
        }
    };
}

/** A path as typed, from `folder`. The CLI refused those of another drive. */
export function pathFrom(folder: string, given: string) {
    if (os.platform() === "win32") given = given.replace(/^[a-z]:/i, "");
    return path.isAbsolute(given)
        ? path.normalize(given)
        : path.resolve(folder, given);
}

/** What the core says, without where it says it */
export function messageOf(e: any): string {
    const message = String(e?.message ?? e);
    return message.replace(/^error from bridge: \[([^]*)\]$/, "$1");
}

/** An option's names, the first one being its key: "message m" */
export type Flags = { booleans?: string[]; values?: string[] };

export type Parsed = {
    positionals: string[];
    flags: Record<string, string[]>;
    /** what is after -- */
    rest: string[];
};

/** Reads options the way git and npm do: -am "text", --name=value, -- */
export function parse(command: string, args: string[], spec: Flags): Parsed {
    const names = new Map<string, { key: string; value: boolean }>();
    for (const [list, value] of [
        [spec.booleans ?? [], false],
        [spec.values ?? [], true]
    ] as const) {
        for (const aliases of list) {
            const [key, ...others] = aliases.split(" ");
            for (const name of [key, ...others])
                names.set(name, { key, value });
        }
    }

    const parsed: Parsed = { positionals: [], flags: {}, rest: [] };
    const set = (key: string, value: string) =>
        (parsed.flags[key] ??= []).push(value);
    const find = (name: string, arg: string) => {
        const flag = names.get(name);
        if (!flag) throw new Error(`${command}: ${arg} isn't supported`);
        return flag;
    };

    for (let i = 0; i < args.length; i++) {
        const arg = args[i];
        const next = () => {
            if (i + 1 >= args.length) {
                throw new Error(`${command}: ${arg} needs a value`);
            }
            return args[++i];
        };
        if (arg === "--") {
            parsed.rest = args.slice(i + 1);
            break;
        } else if (arg.startsWith("--")) {
            const [name, ...value] = arg.slice(2).split("=");
            const flag = find(name, arg);
            if (!flag.value) set(flag.key, "");
            else set(flag.key, value.length ? value.join("=") : next());
        } else if (arg.startsWith("-") && arg.length > 1) {
            // several in one: -am "text"
            for (let j = 1; j < arg.length; j++) {
                const flag = find(arg[j], arg);
                if (!flag.value) {
                    set(flag.key, "");
                    continue;
                }
                set(flag.key, arg.slice(j + 1) || next());
                break;
            }
        } else {
            parsed.positionals.push(arg);
        }
    }
    return parsed;
}
