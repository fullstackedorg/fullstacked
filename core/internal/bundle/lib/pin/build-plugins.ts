// The build plugins a project declares in its package.json scripts, read
// without running anything: an open link builds the project with them
// (`fullstacked -p @fullstacked/tailwindcss …`), as `npm run build` would.
//
// Only one narrow form is read, since nothing in it runs: a single
// `fullstacked` command (`npx fullstacked` too) whose only flags are
// -b/--build and -p/--plugin <@fullstacked/name>, and at most one positional,
// the project's own directory (`.`). Any other script (chaining, redirects,
// substitutions, variables, other programs, flags or plugins) gives no
// plugins, with the reason.

export type BuildScript =
    { ok: true; plugins: string[] } | { ok: false; reason: string };

const PLUGIN = /^@fullstacked\/[a-z0-9][a-z0-9._-]*$/;
// shell syntax this reading doesn't follow
const SYNTAX = /[&|;<>$`()'"\\*?{}\[\]~#!\n\r]/;

export function readBuildScript(script: string): BuildScript {
    const special = SYNTAX.exec(script);
    if (special) {
        return { ok: false, reason: `"${special[0]}" in the script` };
    }
    const words = script.trim().split(/\s+/).filter(Boolean);
    if (words[0] === "npx") words.shift();
    if (words[0] !== "fullstacked") {
        return {
            ok: false,
            reason: `runs ${words[0] ?? "nothing"}, not fullstacked`
        };
    }
    const plugins: string[] = [];
    let positionals = 0;
    for (let i = 1; i < words.length; i++) {
        const word = words[i];
        switch (word) {
            case "-b":
            case "--build":
                break;
            case "-p":
            case "--plugin": {
                const name = words[++i];
                if (!name || !PLUGIN.test(name)) {
                    return {
                        ok: false,
                        reason: `the plugin ${name ?? "(none)"} is not an @fullstacked package`
                    };
                }
                if (!plugins.includes(name)) plugins.push(name);
                break;
            }
            default:
                if (word.startsWith("-")) {
                    return { ok: false, reason: `the option ${word}` };
                }
                if ((word !== "." && word !== "./") || ++positionals > 1) {
                    return { ok: false, reason: `the argument ${word}` };
                }
        }
    }
    return { ok: true, plugins };
}

/**
 * The build plugins of a package.json's scripts: `build`, else `start`.
 * None when neither reads (see readBuildScript).
 */
export function buildPluginsOf(packageJson: unknown): BuildScript {
    const scripts = (packageJson as { scripts?: Record<string, unknown> })
        ?.scripts;
    const script = scripts?.build ?? scripts?.start;
    if (typeof script !== "string") return { ok: true, plugins: [] };
    return readBuildScript(script);
}
