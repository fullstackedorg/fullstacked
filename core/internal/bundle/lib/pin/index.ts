import { Core, Pins } from "../@types/index.ts";
import { DeepLink } from "../@types/router.ts";
import path from "../path/index.ts";
import { Add, List, Remove, Resolve } from "../@types/pins.ts";
import type { Pin, Resolved } from "../@types/pins.ts";
import fs from "../fs/index.ts";
import { buildPluginsOf } from "./build-plugins.ts";
import contexts from "../contexts/index.ts";
import plugin from "../plugin/index.ts";
import run from "../run/index.ts";
import {
    cleanProject,
    linkFor,
    parseOpenLink,
    type OpenLink,
    type OpenLinkAction
} from "./link.ts";

export type { Pin, Resolved, OpenLink, OpenLinkAction };
export { parseOpenLink, linkFor, cleanProject };

export type PinOptions = {
    /** The label under the icon. Default: the project's directory name. */
    name?: string;
    /**
     * A square PNG, 512×512 or larger: its path (relative to the working
     * directory) or its bytes. Default: a monogram, the name's first letter on
     * a colour of its own.
     */
    icon?: string | Uint8Array;
};

export type PinResult = {
    pin: Pin;
    /** What the host says it did, e.g. the steps to finish it on iOS. */
    message: string;
};

/**
 * Pins the project of an open link (`fullstacked://open/<project>?<params>`,
 * or `fullstacked://run/…` for a project that runs as built) on this device: it joins the pinned list, so its links run without asking,
 * and the host wraps the link in the OS's launcher (a home screen shortcut,
 * a desktop shortcut, a launcher app, a desktop entry). A pin is its link:
 * pinning the same link again replaces its pin (its name and icon), a link
 * with other params is another pin of the same project.
 *
 * Rejects a link that is not an open link, a project that doesn't exist or
 * isn't in this context's root, an invalid icon, and a host that can't pin
 * (the Node CLI).
 */
export async function pin(
    link: string,
    options: PinOptions = {}
): Promise<PinResult> {
    const parsed = parseOpenLink(link);
    if (!parsed) {
        throw new Error(
            "pin takes an open link: fullstacked://open/<project>?<params> or fullstacked://run/<project>?<params>"
        );
    }
    const name =
        options.name?.trim() || parsed.project.split("/").pop() || "Project";

    let icon: Uint8Array;
    if (typeof options.icon === "string") {
        try {
            icon = (await fs.promises.readFile(options.icon)) as Uint8Array;
        } catch {
            throw new Error(`cannot read the icon ${options.icon}`);
        }
    } else {
        icon = options.icon ?? (await monogram(name));
    }

    const added = (await globalThis.fullstacked.bridge({
        mod: Pins,
        fn: Add,
        data: [link, options.name ?? "", icon]
    })) as Pin;

    try {
        const message = await askHost("/pin", added);
        return { pin: added, message };
    } catch (e) {
        // the host has no launcher for it: no pin
        await globalThis.fullstacked
            .bridge({ mod: Pins, fn: Remove, data: [added.project] })
            .catch(() => {});
        throw e;
    }
}

/**
 * Unpins a pin (its open link, or its project's directory relative to the
 * projects root when the project has one pin): it leaves the pinned list and the host removes its launcher where
 * the OS lets it (Android only disables a home screen shortcut).
 */
export async function unpin(linkOrProject: string): Promise<Pin> {
    const removed = (await globalThis.fullstacked.bridge({
        mod: Pins,
        fn: Remove,
        data: [linkOrProject]
    })) as Pin;
    await askHost("/unpin", removed).catch(() => {});
    return removed;
}

/** The pinned projects in this context's root or under it, by name. */
export async function list(): Promise<Pin[]> {
    return (await globalThis.fullstacked.bridge({
        mod: Pins,
        fn: List
    })) as Pin[];
}

/**
 * Reads an open link for this context: its project, where that is from this
 * context's root (`directory`, empty when outside of it), whether it exists,
 * and its pin: the link's own, else one of its project's (params edited in
 * an OS shortcut), the one without params first.
 */
export async function resolve(link: string): Promise<Resolved> {
    return (await globalThis.fullstacked.bridge({
        mod: Pins,
        fn: Resolve,
        data: [link]
    })) as Resolved;
}

// GET /pin and /unpin: the host creates or removes the OS launcher of a pin.
// A host without launchers answers 404.
async function askHost(endpoint: string, pin: Pin): Promise<string> {
    const nativeFetch = globalThis.fullstacked.fetch ?? globalThis.fetch;
    let response: Response;
    try {
        response = await nativeFetch(
            `${endpoint}?data=${encodeURIComponent(JSON.stringify(pin))}`
        );
    } catch {
        throw new Error("pinning is not supported on this device");
    }
    const text = (await response.text()).trim();
    if (response.status === 404 || response.status === 501) {
        throw new Error(
            text && response.status === 501
                ? text
                : "pinning is not supported on this device"
        );
    }
    if (!response.ok) {
        throw new Error(text || `the host could not pin (${response.status})`);
    }
    return text;
}

// The default icon: the name's first letter, white on a colour derived from
// the name, 1024×1024. The OS masks it to its own shape.
export async function monogram(name: string): Promise<Uint8Array> {
    const size = 1024;
    const canvas: any =
        typeof OffscreenCanvas !== "undefined"
            ? new OffscreenCanvas(size, size)
            : globalThis.document?.createElement("canvas");
    if (!canvas) {
        throw new Error("give the pin an icon (-i): no canvas to draw one");
    }
    canvas.width = size;
    canvas.height = size;
    const context = canvas.getContext("2d");

    let hash = 0;
    for (const char of name) {
        hash = (hash * 31 + char.codePointAt(0)) >>> 0;
    }
    context.fillStyle = `hsl(${hash % 360}, 55%, 40%)`;
    context.fillRect(0, 0, size, size);

    const letter = (Array.from(name.trim())[0] ?? "?").toUpperCase();
    context.fillStyle = "#fff";
    context.textAlign = "center";
    context.textBaseline = "middle";
    context.font = `600 ${size * 0.5}px system-ui, -apple-system, "Segoe UI", Roboto, sans-serif`;
    context.fillText(letter, size / 2, size / 2 + size * 0.03);

    const blob: Blob = canvas.convertToBlob
        ? await canvas.convertToBlob({ type: "image/png" })
        : await new Promise<Blob>((resolve, reject) =>
              canvas.toBlob(
                  (b: Blob) => (b ? resolve(b) : reject(new Error("no PNG"))),
                  "image/png"
              )
          );
    return new Uint8Array(await blob.arrayBuffer());
}

export type OpenResult =
    // not an open link
    | { action: "ignored" }
    // not pinned, missing or out of this context's root: the command that
    // would open it, for a prompt to propose (never run it unasked)
    | { action: "prompt"; command: string }
    // pinned: the link's command ran (`fullstacked -l <link> <directory>`
    // for an open link, `run -l <link> <directory>` for a run link), which
    // brings the project to the front and hands it the link when it runs
    // already (see resume), and otherwise builds (open) and runs and opens
    // it, the link handed to it alone
    | { action: "ran"; code: number };

export type OpenOptions = {
    /**
     * Runs the link's command, its argv command first
     * (`["fullstacked", "-l", link, directory]` or `["run", "-l", link,
     * directory]`), e.g. to show its output in a terminal. Default: the
     * runtime's own `execute` for `fullstacked`, runLink for `run`, output in
     * the console.
     */
    execute?: (argv: string[]) => Promise<number>;
};

/** The command an open link runs: `fullstacked` builds first, `run` doesn't. */
export function commandFor(action: OpenLinkAction): "fullstacked" | "run" {
    return action === "run" ? "run" : "fullstacked";
}

/**
 * Opens an open link the way a main context of the app does (the shell, or
 * the cloud client in its place), only for a pinned project, matched on its
 * directory whatever the params: runs `fullstacked -l <link> <directory>`
 * (an open link) or `run -l <link> <directory>` (a run link), which resume
 * it when it runs already (see resume), and otherwise build (open only) and
 * run it, and hand it the link once its deeplink plugin registers.
 *
 * Any other project, a directory that doesn't exist or isn't in this
 * context's root only gets a command to propose (`prompt`): a link never
 * starts just anything, nor pushes params into a running project that isn't
 * pinned. The link reaches the target project only, never by broadcast.
 */
export async function open(
    link: string,
    options: OpenOptions = {}
): Promise<OpenResult> {
    const parsed = parseOpenLink(link);
    if (!parsed) return { action: "ignored" };

    const command = commandFor(parsed.action);
    const resolved = await resolve(link);
    const directory = resolved.directory || "/" + parsed.project;
    // a build uses the plugins of the project's build script
    const plugins =
        parsed.action === "open" && resolved.exists
            ? (await projectPlugins(directory)).flatMap((p) => ["-p", p])
            : [];
    if (!resolved.pin || !resolved.exists || !resolved.directory) {
        return {
            action: "prompt",
            command: [command, ...plugins, "-l", safeLink(link), directory]
                .map(quoteArg)
                .join(" ")
        };
    }

    // the same URL to the project, safe in any quoting of a prompt
    const argv = [
        command,
        ...plugins,
        "-l",
        safeLink(link),
        resolved.directory
    ];
    const execute =
        options.execute ??
        (async (argv: string[]) => {
            if (argv[0] === "run") {
                await runLink(argv[2], argv[3]);
                return 0;
            }
            const { execute } = await import("../fullstacked/index.ts");
            return execute(argv);
        });
    return { action: "ran", code: await execute(argv) };
}

// the build plugins of a project's package.json scripts (build-plugins.ts),
// none when it has no such script or one this reading refuses
async function projectPlugins(directory: string): Promise<string[]> {
    let packageJson: unknown;
    try {
        const text = await fs.promises.readFile(`${directory}/package.json`, {
            encoding: "utf8"
        });
        packageJson = JSON.parse(text as string);
    } catch {
        return [];
    }
    const script = buildPluginsOf(packageJson);
    if ("reason" in script) {
        console.warn(
            `${directory}: build script not read (${script.reason}), building without plugins`
        );
        return [];
    }
    return script.plugins;
}

/**
 * `run -l <link> <directory>`: runs the project as built (no build: a
 * release ships no sources) and hands it the link once its deeplink plugin
 * registers. A pinned project that runs already is resumed instead (see
 * resume), never started twice.
 */
export async function runLink(
    link: string,
    directory: string,
    env?: Record<string, string>
): Promise<{ ctx: number; resumed: boolean }> {
    const resolved = parseOpenLink(link) ? await resolve(link) : null;
    if (resolved?.pin) {
        const resumed = await resume(link, directory);
        if (resumed) return { ctx: resumed.ctx, resumed: true };
    }
    const ctx = await run({ directory, env });
    globalThis.fullstacked.open?.(ctx, resolved?.pin?.key);
    // like a platform receiving a deeplink: the core keeps the link until the
    // project registers its deeplink plugin
    await plugin.deeplink(link, ctx);
    return { ctx, resumed: false };
}

/**
 * Resumes a running project for its open link: the core hands the link to
 * one of the project's running contexts (a lookup by directory, orphans
 * included), picked by the claims of their deeplink plugins like a link from
 * the OS, each declining in turn, and the one that took it comes to the
 * front (when the host can). Null when the project isn't running, or when
 * every running context declined the link (FullStacked Cloud's window of
 * another sign-in authority): the caller starts the project again for it.
 */
export async function resume(
    link: string,
    directory: string
): Promise<{ ctx: number; focused: boolean } | null> {
    const ctx = (await globalThis.fullstacked.bridge({
        mod: Core,
        fn: DeepLink,
        data: [link, true, path.resolve(directory)]
    })) as number;
    if (ctx < 0) return null;
    let focused = true;
    try {
        await contexts.focus(ctx);
    } catch {
        focused = false;
    }
    return { ctx, focused };
}

// a link for a command line: its quotes, backslashes and spaces are
// percent-encoded, the same URL to the project; quoteArg then single-quotes it
export function safeLink(link: string) {
    return link.replace(
        /['"\\ ]/g,
        (c) => "%" + c.charCodeAt(0).toString(16).toUpperCase()
    );
}

// an argument for the shell's prompt
export function quoteArg(arg: string): string {
    if (/^[\w@%+=:,./-]+$/.test(arg)) return arg;
    if (!arg.includes("'")) return `'${arg}'`;
    if (!/["\\]/.test(arg)) return `"${arg}"`;
    return arg.replace(/([^\w@%+=:,./-])/g, "\\$1");
}

const pins = {
    pin,
    unpin,
    list,
    resolve,
    open,
    runLink,
    commandFor,
    safeLink,
    quoteArg,
    parseOpenLink,
    linkFor,
    monogram
};

export default pins;
