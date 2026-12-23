import child_process from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import type { Computer } from "../../../core/internal/bundle/lib/fullstacked/command.ts";

// What the CLI does on its computer: it runs the scripts of a project, and
// gives what it starts (scripts, agents) this very `fullstacked`, whichever
// one is installed, or none.

const windows = process.platform === "win32";

function configFolder() {
    const home = os.homedir();
    if (windows) {
        return process.env.APPDATA || path.join(home, "AppData", "Roaming");
    }
    if (process.platform === "darwin") {
        return path.join(home, "Library", "Application Support");
    }
    return process.env.XDG_CONFIG_HOME || path.join(home, ".config");
}

/** Writes a program, unless it is there: another CLI may be running it. */
function writeProgram(file: string, content: string) {
    if (fs.existsSync(file) && fs.readFileSync(file, "utf8") === content) {
        return;
    }
    const next = `${file}.${process.pid}`;
    fs.writeFileSync(next, content, { mode: 0o755 });
    fs.renameSync(next, file);
}

const shellQuoted = (text: string) => `'${text.replace(/'/g, `'\\''`)}'`;

/**
 * The launcher of a script with this Node.js, which may be on no PATH.
 * `command`: words before the arguments, plain ones.
 */
function writeLauncher(
    folder: string,
    name: string,
    script: string,
    command = ""
) {
    const node = process.execPath;
    if (windows) {
        writeProgram(
            path.join(folder, `${name}.cmd`),
            `@"${node}" "${script}" ${command} %*\r\n`
        );
    }
    // on Windows too: Git Bash, that some harnesses use, reads this one
    writeProgram(
        path.join(folder, name),
        `#!/bin/sh\nexec ${shellQuoted(node)} ${shellQuoted(script)} ${command} "$@"\n`
    );
}

// one folder per CLI: several can run, from different places
function bin() {
    const script = fs.realpathSync(process.argv[1]);
    const id = crypto
        .createHash("sha256")
        .update(`${process.execPath}\n${script}`)
        .digest("hex")
        .slice(0, 12);
    const folder = path.join(configFolder(), "fullstacked", "bin", id);
    fs.mkdirSync(folder, { recursive: true });
    writeLauncher(folder, "fullstacked", script);

    // for scripts, where the computer has none: they often start with npx
    const npm = path.join(folder, "npm");
    fs.mkdirSync(npm, { recursive: true });
    writeLauncher(npm, "npm", script, "npm");
    writeLauncher(npm, "npx", script, "npm exec");
    return folder;
}

/** name → script, of the packages directly in a project's node_modules */
function installedCommands(project: string) {
    const commands = new Map<string, string>();
    const modules = path.join(project, "node_modules");
    if (!fs.existsSync(modules)) return commands;

    const packages = fs.readdirSync(modules).flatMap((name) => {
        if (name.startsWith(".")) return [];
        if (!name.startsWith("@")) return [name];
        return fs
            .readdirSync(path.join(modules, name))
            .map((child) => path.join(name, child));
    });
    for (const name of packages) {
        const folder = path.join(modules, name);
        let bin: string | Record<string, string> | undefined;
        try {
            const file = path.join(folder, "package.json");
            bin = JSON.parse(fs.readFileSync(file, "utf8")).bin;
        } catch {
            continue;
        }
        if (typeof bin === "string") bin = { [path.basename(name)]: bin };
        for (const [command, script] of Object.entries(bin ?? {})) {
            // the name is the package's to choose
            if (command !== path.basename(command)) continue;
            commands.set(command, path.join(folder, script));
        }
    }
    return commands;
}

/**
 * node_modules/.bin, which the core's install doesn't write: npm's own links,
 * where it installed, are kept.
 */
function linkCommands(project: string) {
    const folder = path.join(project, "node_modules", ".bin");
    for (const [name, script] of installedCommands(project)) {
        if (fs.existsSync(path.join(folder, name))) continue;
        if (!fs.existsSync(script)) continue;
        fs.mkdirSync(folder, { recursive: true });
        writeLauncher(folder, name, path.resolve(script));
    }
    return folder;
}

function run(line: string, project: string, env: Record<string, string> = {}) {
    const own = bin();
    const folders = [
        own,
        path.resolve(linkCommands(project)),
        process.env.PATH ?? "",
        // the ones the computer may not have
        path.join(own, "npm"),
        path.dirname(process.execPath)
    ];
    const child = child_process.spawn(line, {
        cwd: project,
        shell: true,
        stdio: "inherit",
        env: { ...process.env, ...env, PATH: folders.join(path.delimiter) }
    });
    const stop = () => child.kill();
    process.once("exit", stop);
    return new Promise<number>((resolve, reject) => {
        child.once("error", reject);
        child.once("exit", (code) => {
            process.off("exit", stop);
            resolve(code ?? 1);
        });
    });
}

export const computer: Computer = {
    bin,
    author: () => ({
        name: process.env.GIT_AUTHOR_NAME,
        email: process.env.GIT_AUTHOR_EMAIL
    }),
    read: (file) =>
        fs.promises.readFile(
            path.resolve(file.replace(/^~(?=[\\/]|$)/, () => os.homedir()))
        ),
    commands: (project) => [...installedCommands(project).keys()],
    run
};
