import fs from "../fs/index.ts";
import os from "../os/index.ts";
import path from "../path/index.ts";
import { process } from "../process/index.ts";
import type { Progress } from "../@types/packages.ts";
import {
    messageOf,
    outputOf,
    parse,
    pathFrom,
    type CommandOptions,
    type Output,
    type Parsed
} from "../fullstacked/command.ts";
import packages from "./index.ts";
import { ProgressBars } from "./progress.ts";

// `fullstacked npm`: the core's packages behind npm's own command line, for a
// computer that has neither Node.js nor npm.

const HELP = `Usage: fullstacked npm <command>

npm, without npm nor Node.js installed. The commands and options are npm's own:

  install, i [packages]     --save-dev
  ci                        what package-lock.json says, in a new node_modules
  uninstall, rm <packages>
  audit                     the known vulnerabilities, as JSON
  init                      a package.json
  run [script] [-- args]    a script of package.json, or their list
  start, test [-- args]     run start, run test
  exec <command> [args]     a command of an installed package

  --prefix <folder>         another folder than this one

Installing runs no script of the packages (postinstall).`;

type Context = {
    output: Output;
    folder: string;
    parsed: Parsed;
    options: CommandOptions;
};

const FLAGS = {
    // npm's --no-audit and --no-fund are how it always is here
    booleans: [
        "save-dev D",
        "save S",
        "save-prod P",
        "yes y",
        "help h",
        "silent s",
        "no-audit",
        "no-fund"
    ],
    values: ["prefix"]
};

const ALIASES: Record<string, string> = {
    i: "install",
    add: "install",
    "clean-install": "ci",
    rm: "uninstall",
    remove: "uninstall",
    un: "uninstall",
    "run-script": "run",
    t: "test",
    x: "exec"
};

const commands: Record<string, (context: Context) => Promise<number | void>> = {
    install,
    ci,
    uninstall,
    audit,
    init,
    run: (context) => {
        const [name, ...args] = context.parsed.positionals;
        return name ? script(context, name, args) : listScripts(context);
    },
    start: (context) => script(context, "start", context.parsed.positionals),
    test: (context) => script(context, "test", context.parsed.positionals),
    exec
};

/** Runs `fullstacked npm <args>`: its exit code. */
export async function npmCommand(
    args: string[],
    options: CommandOptions
): Promise<number> {
    const output = outputOf(options.stdio);
    // npm --prefix <folder> run ... too
    if (args[0] === "--prefix" && args.length > 2) {
        args = [args[2], ...args.slice(0, 2), ...args.slice(3)];
    }
    try {
        const given = args[0] ?? "help";
        if (["help", "--help", "-h"].includes(given)) {
            output.print(HELP);
            return 0;
        }
        const name = Object.hasOwn(ALIASES, given) ? ALIASES[given] : given;
        const command = Object.hasOwn(commands, name) && commands[name];
        if (!command) {
            throw new Error(
                `${given} isn't supported: fullstacked npm help lists what is`
            );
        }
        // the options after exec's command are the command's
        const parsed =
            name === "exec"
                ? execArguments(args.slice(1))
                : parse(given, args.slice(1), FLAGS);
        if ("help" in parsed.flags) {
            output.print(HELP);
            return 0;
        }
        const folder = pathFrom(
            process.cwd(),
            parsed.flags.prefix?.at(-1) ?? "."
        );
        const code = await command({ output, folder, parsed, options });
        return typeof code === "number" ? code : 0;
    } catch (e: any) {
        output.note(`npm: ${messageOf(e)}`);
        return 1;
    }
}

function execArguments(args: string[]): Parsed {
    let start = 0;
    while (["-y", "--yes", "--"].includes(args[start])) start++;
    const [command, ...own] = args.slice(start);
    if (own[0] === "--") own.shift();
    return {
        positionals: command ? [command, ...own] : [],
        flags: {},
        rest: []
    };
}

type Manifest = {
    name?: string;
    version?: string;
    scripts?: Record<string, string>;
};

async function manifest(folder: string): Promise<Manifest> {
    const file = path.join(folder, "package.json");
    let content: string;
    try {
        content = await fs.promises.readFile(file, "utf8");
    } catch {
        throw new Error(`there is no ${file}`);
    }
    try {
        return JSON.parse(content);
    } catch (e: any) {
        throw new Error(`${file}: ${e.message}`);
    }
}

/* Packages */

async function install({ output, folder, parsed }: Context) {
    const names = parsed.positionals;
    // npm would do nothing either, silently
    if (names.length === 0) await manifest(folder);
    await installIn(output, folder, !!parsed.flags["save-dev"], names);
}

async function ci({ output, folder }: Context) {
    await manifest(folder);
    if (!fs.existsSync(path.join(folder, "package-lock.json"))) {
        throw new Error("ci: there is no package-lock.json, use install");
    }
    const modules = path.join(folder, "node_modules");
    if (fs.existsSync(modules)) await fs.promises.rm(modules);
    await installIn(output, folder, false, []);
}

async function installIn(
    output: Output,
    folder: string,
    dev: boolean,
    names: string[]
) {
    const start = Date.now();
    const emitter = await packages.install(folder, dev, ...names);
    const count = await finished(output, emitter);
    const seconds = ((Date.now() - start) / 1000).toFixed(1);
    output.print(
        `installed ${count} package${count === 1 ? "" : "s"} in ${seconds}s`
    );
}

async function uninstall({ output, folder, parsed }: Context) {
    const names = parsed.positionals;
    if (names.length === 0) throw new Error("uninstall: which packages?");
    await manifest(folder);
    await finished(output, await packages.uninstall(folder, ...names));
    output.print(`uninstalled ${names.join(", ")}`);
}

/** Follows an install to its end: how many packages it installed */
async function finished(
    output: Output,
    emitter: Awaited<ReturnType<typeof packages.install>>
) {
    let count = 0;
    const bars = new ProgressBars(output);
    emitter.on("progress", (progress: Progress | Progress[]) => {
        for (const step of [progress].flat()) {
            if (step.stage === "Done") count = step.progress ?? 0;
            else bars.update(step);
        }
        bars.draw();
    });
    try {
        await emitter.duplex.promise();
    } finally {
        bars.clear();
    }
    return count;
}

async function audit({ output, folder }: Context) {
    const report = await packages.audit(folder);
    output.print(JSON.stringify(report, null, 2));
}

async function init({ output, folder }: Context) {
    const file = path.join(folder, "package.json");
    if (fs.existsSync(file)) throw new Error(`${file} exists already`);
    const name = path
        .basename(folder)
        .toLowerCase()
        .replace(/[^a-z0-9._-]+/g, "-")
        .replace(/^[._-]+/, "");
    const content = {
        name: name || "project",
        version: "1.0.0",
        type: "module"
    };
    await fs.promises.writeFile(file, JSON.stringify(content, null, 2) + "\n");
    output.print(`Wrote ${file}`);
}

/* Scripts */

async function listScripts({ output, folder }: Context) {
    const { scripts = {} } = await manifest(folder);
    for (const [name, line] of Object.entries(scripts)) {
        output.print(`${name}\n  ${line}`);
    }
}

// npm's fullstacked is no longer published: npx may fetch an old one
const NPX_FULLSTACKED = /\bnpx\s+(-y\s+|--yes\s+)?fullstacked\b/;

async function script(context: Context, name: string, args: string[]) {
    const { output, folder, parsed } = context;
    const { scripts = {}, ...project } = await manifest(folder);
    if (!Object.hasOwn(scripts, name)) {
        throw new Error(`package.json has no script ${name}`);
    }
    const given = [...args, ...parsed.rest].map(quoted);
    for (const step of [`pre${name}`, name, `post${name}`]) {
        if (!Object.hasOwn(scripts, step)) continue;
        const line = [scripts[step], ...(step === name ? given : [])].join(" ");
        if (!parsed.flags.silent) output.note(`> ${line}`);
        if (NPX_FULLSTACKED.test(line)) {
            output.note(
                `npx fullstacked is deprecated, it can run an old version: write fullstacked in the script ${step}`
            );
        }
        const code = await run(context, line, {
            npm_lifecycle_event: step,
            npm_package_name: project.name ?? "",
            npm_package_version: project.version ?? ""
        });
        if (code !== 0) return code;
    }
}

async function exec(context: Context) {
    const [command, ...args] = context.parsed.positionals;
    if (!command) throw new Error("exec: which command?");
    if (command !== "fullstacked" && !hasCommand(context, command)) {
        throw new Error(
            `exec: no installed package has the command ${command}, install it first`
        );
    }
    return run(context, [command, ...args].map(quoted).join(" "));
}

const scriptsOf = ({ options }: Context) => options.scripts ?? options.computer;

function hasCommand(context: Context, name: string) {
    return !!scriptsOf(context)?.commands(context.folder).includes(name);
}

function run(context: Context, line: string, env: Record<string, string> = {}) {
    const scripts = scriptsOf(context);
    if (!scripts) throw new Error("a project can't run scripts");
    return scripts.run(line, context.folder, env);
}

function quoted(arg: string) {
    if (/^[\w@%+=:,./-]+$/.test(arg)) return arg;
    return os.platform() === "win32"
        ? `"${arg.replace(/"/g, '\\"')}"`
        : `'${arg.replace(/'/g, `'\\''`)}'`;
}
