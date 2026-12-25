import fs from "../fs/index.ts";
import path from "../path/index.ts";
import { green, red } from "../agent/terminal.ts";
import type { Output } from "../fullstacked/command.ts";
import git from "./index.ts";

// `git lfs track`, `untrack` and `ls-files`. The core downloads LFS files on
// clone, checkout and pull, and uploads them on push: tracking is all left.

const ATTRIBUTES = "filter=lfs diff=lfs merge=lfs -text";

/** Runs `git lfs <args>` in `cwd`, a folder of the repository `root`. */
export async function lfsCommand(
    output: Output,
    root: string,
    cwd: string,
    args: string[]
) {
    const [command, ...patterns] = args;
    // like git-lfs: the .gitattributes of the folder it runs in
    const file = path.join(cwd, ".gitattributes");
    if (command === "track") return track(output, file, patterns);
    if (command === "untrack") return untrack(output, file, patterns);
    if (command === "ls-files") return listFiles(output, root);
    throw new Error("lfs: track, untrack and ls-files are supported");
}

// written like git-lfs writes them: in .gitattributes a space ends the
// pattern and a leading # starts a comment
function escaped(pattern: string) {
    return pattern.replace(/ /g, "[[:space:]]").replace(/^#/, "\\#");
}

/** The escaped pattern of a line that sends files through LFS */
function patternOf(line: string) {
    const [pattern, ...attributes] = line.trim().split(/\s+/);
    if (!pattern || pattern.startsWith("#")) return null;
    return attributes.includes("filter=lfs") ? pattern : null;
}

async function read(file: string) {
    return fs.existsSync(file) ? fs.promises.readFile(file, "utf8") : "";
}

async function track(output: Output, file: string, patterns: string[]) {
    const content = await read(file);
    const tracked = content
        .split("\n")
        .map(patternOf)
        .filter((pattern) => pattern !== null);

    if (patterns.length === 0) {
        output.print("Listing tracked patterns");
        for (const pattern of tracked) {
            output.print(`    ${pattern} (.gitattributes)`);
        }
        return;
    }

    let added = "";
    for (const pattern of patterns) {
        if (tracked.includes(escaped(pattern))) {
            output.print(`"${pattern}" already supported`);
            continue;
        }
        tracked.push(escaped(pattern));
        added += `${escaped(pattern)} ${ATTRIBUTES}\n`;
        output.print(`Tracking "${pattern}"`);
    }
    if (!added) return;
    const separator = content === "" || content.endsWith("\n") ? "" : "\n";
    await fs.promises.writeFile(file, content + separator + added);
}

async function untrack(output: Output, file: string, patterns: string[]) {
    if (patterns.length === 0) throw new Error("lfs untrack: which patterns?");
    const removed = patterns.map(escaped);
    const kept = (await read(file))
        .split("\n")
        .filter((line) => !removed.includes(patternOf(line) ?? ""));
    await fs.promises.writeFile(file, kept.join("\n"));
    for (const pattern of patterns) output.print(`Untracking "${pattern}"`);
}

async function listFiles(output: Output, root: string) {
    const paint = (color: (text: string) => string, text: string) =>
        output.terminal ? color(text) : text;
    for (const { oid, downloaded, path } of await git.lfsFiles(root)) {
        const mark = downloaded ? paint(green, "*") : paint(red, "-");
        output.print(`${oid.slice(0, 10)} ${mark} ${path}`);
    }
}
