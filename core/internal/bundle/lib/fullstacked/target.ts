import fs from "../fs/index.ts";
import packages from "../packages/index.ts";
import path from "../path/index.ts";
import { process } from "../process/index.ts";
import { pathFrom } from "./command.ts";

// What `fullstacked [options] <name> [args]` runs. The commands went first
// (execute, in index.ts): a name is then a folder, a project to run, or a
// script. `-f <name>` is always a script.

export type Target =
    | { kind: "project"; directory: string; options: string[] }
    // what follows a script is the script's, even what looks like an option
    | { kind: "script"; file: string; args: string[]; options: string[] }
    | { kind: "missing"; error: string; options: string[] };

const EXTENSIONS = ["", ".ts", ".tsx", ".js"];

const VALUE_OPTIONS = [
    ["-e", "--env"],
    ["--port"],
    ["-p", "--plugin"],
    ["-l", "--deeplink"]
].flat();

export async function findTarget(args: string[]): Promise<Target> {
    const at = nameIndex(args);
    if (at === args.length) {
        return { kind: "project", directory: ".", options: args };
    }

    const asFile = /^(-f|--file)(=|$)/.exec(args[at]);
    if (asFile) {
        const attached = asFile[2] === "=";
        const name = attached
            ? args[at].slice(asFile[0].length)
            : (args[at + 1] ?? "");
        return script(name, args.slice(0, at), args.slice(at + 1 + +!attached));
    }

    const name = args[at];
    if ((await kindOf(name)) === "folder") {
        // the options of a project may follow its folder
        const options = args.filter((_, i) => i !== at);
        return { kind: "project", directory: name, options };
    }
    const file = await localScript(name);
    if (!file) {
        return {
            kind: "missing",
            error: `${name} isn't a command, a folder or a script (${tried(name)})`,
            options: args
        };
    }
    return {
        kind: "script",
        file,
        args: args.slice(at + 1),
        options: args.slice(0, at)
    };
}

/** The script of `-f <name>`: a file, or one of a package. */
async function script(
    name: string,
    options: string[],
    args: string[]
): Promise<Target> {
    const missing = (error: string): Target => ({
        kind: "missing",
        error,
        options
    });
    if (!name.trim() || name.startsWith("-")) {
        return missing("-f needs a file");
    }
    const file = (await localScript(name)) ?? (await packageScript(name));
    if (file) return { kind: "script", file, args, options };
    if ((await kindOf(name)) === "folder") {
        return missing(
            `${name} is a directory: drop -f to run it as a project`
        );
    }
    return missing(`file not found: ${name} (${tried(name)}, then packages)`);
}

/** The first argument that isn't an option, or the `-f` before it. */
function nameIndex(args: string[]) {
    for (let i = 0; i < args.length; i++) {
        if (!args[i].startsWith("-") || /^(-f|--file)(=|$)/.test(args[i])) {
            return i;
        }
        const next = args[i + 1];
        const takesNext = VALUE_OPTIONS.includes(args[i]);
        if (takesNext && next !== undefined && !next.startsWith("-")) i++;
    }
    return args.length;
}

const tried = (name: string) =>
    "tried " + EXTENSIONS.map((extension) => name + extension).join(", ");

const locate = (name: string) => pathFrom(process.cwd(), name);

async function kindOf(name: string) {
    try {
        const stats = await fs.promises.stat(locate(name));
        return stats.isDirectory() ? "folder" : "file";
    } catch {
        return null;
    }
}

/** `<name>`, `<name>.ts`, `<name>.tsx` or `<name>.js`, from the folder. */
export async function localScript(name: string) {
    for (const extension of EXTENSIONS) {
        if ((await kindOf(name + extension)) === "file") {
            return locate(name + extension);
        }
    }
    return null;
}

async function packageScript(name: string) {
    try {
        return path.resolve(await packages.resolve(name, "."));
    } catch {
        return null;
    }
}
