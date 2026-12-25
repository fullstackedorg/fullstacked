// The types of the core's modules (fullstacked/git...), from their sources, as
// the package the core's tsc finds in any project: node_modules/fullstacked
// (core/internal/typescript/modules, embedded in the core).

import child_process from "node:child_process";
import fs from "node:fs";
import path from "node:path";

const root = import.meta.dirname;

export const libTypes = path.join(
    root,
    "core/internal/typescript/modules/fullstacked/types"
);

export function generateLibTypes() {
    const packageDirectory = path.dirname(libTypes);
    fs.rmSync(packageDirectory, { recursive: true, force: true });
    child_process.execSync("npx tsc -p ./tsconfig.lib.json", {
        cwd: root,
        stdio: "inherit"
    });

    // A project without Node's types or the DOM's gets no error from ours
    for (const file of fs.readdirSync(libTypes, { recursive: true })) {
        const declaration = path.join(libTypes, file.toString());
        if (!declaration.endsWith(".d.ts")) continue;
        fs.writeFileSync(
            declaration,
            "// @ts-nocheck\n" + fs.readFileSync(declaration, "utf8")
        );
    }

    const { version } = readJSON("package.json");
    const { exports } = readJSON("platform/node/package.json");
    fs.writeFileSync(
        path.join(packageDirectory, "package.json"),
        JSON.stringify(
            { name: "fullstacked", version, type: "module", exports },
            null,
            4
        ) + "\n"
    );
}

function readJSON(file: string) {
    return JSON.parse(fs.readFileSync(path.join(root, file), "utf8"));
}
