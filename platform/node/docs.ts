import fs from "node:fs";
import path from "node:path";
import url from "node:url";

// The docs tool (github.com/fullstackedorg/docs): lib/docs next to
// lib/fullstacked in a CLI archive (build-cli.ts), the tools/docs submodule
// in this repository
const currentDirectory = path.dirname(url.fileURLToPath(import.meta.url));
export const docsLocations = [
    path.resolve(currentDirectory, "..", "docs"),
    path.resolve(currentDirectory, "..", "..", "tools", "docs")
];

/**
 * `fullstacked docs [args]`: the docs tool's cli/docs.js handles help, version,
 * `docs build` and errors (false: the CLI doesn't run), or prepares a workspace
 * to serve: then this moves there and sets process.argv to the CLI run that
 * serves it (true). Any other command: true, untouched.
 */
export async function docs() {
    const args = process.argv.slice(2);
    // node index.ts fullstacked docs ... (the tests run the CLI from source)
    const at = args[0] === "fullstacked" ? 1 : 0;
    if (args[at] !== "docs") return true;

    const location = docsLocations.find((dir) =>
        fs.existsSync(path.join(dir, "cli", "docs.js"))
    );
    if (!location) {
        console.error(
            "fullstacked docs: the docs tool is missing (in a checkout: git submodule update --init tools/docs)"
        );
        process.exitCode = 1;
        return false;
    }
    const tool = await import(
        url.pathToFileURL(path.join(location, "cli", "docs.js")).href
    );
    const result = await tool.docs(args.slice(at + 1), {
        command: "fullstacked docs"
    });
    if (typeof result === "number") {
        process.exitCode = result;
        return false;
    }
    process.chdir(result.cwd);
    process.on("exit", result.cleanup);
    process.argv = [process.argv[0], process.argv[1], ...result.args];
    return true;
}
