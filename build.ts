import os from "node:os";
import child_process from "node:child_process";
import path from "node:path";
import fs from "node:fs";
import version from "./version.ts";
import url from "node:url";
import { generateLibTypes } from "./generate-lib-types.ts";

const currentDirectory = path.dirname(url.fileURLToPath(import.meta.url));

// types

child_process.execSync("go run ./generate.go", {
    cwd: path.join(currentDirectory, "types")
});

// version

fs.writeFileSync(
    path.join(
        currentDirectory,
        "core/internal/bundle/lib/process/version.json"
    ),
    JSON.stringify(version)
);

// the types of fullstacked/*, embedded in the core for its tsc

generateLibTypes();

// core

const platform = os.platform();
const arch = os.arch();

if (platform === "win32") {
    child_process.execSync(`call ./windows.bat ${arch}`, {
        stdio: "inherit",
        cwd: path.join(currentDirectory, "core/build")
    });
} else {
    const target_name = platform + "-" + arch + "-shared";
    child_process.execSync(`make ${target_name}`, {
        stdio: "inherit",
        cwd: path.join(currentDirectory, "core/build")
    });
}

// plugins

const pluginsDir = path.join(currentDirectory, "plugins");

async function copyPlugin(plugin: string) {
    const pluginPath = path.join(pluginsDir, plugin);

    const pkgJsonPath = path.join(pluginPath, "package.json");
    if (!fs.existsSync(pkgJsonPath)) return;

    const pkgJson = JSON.parse(fs.readFileSync(pkgJsonPath, "utf-8"));
    // A private plugin isn't published: the CLI bundles it from its sources
    // when a build passes it with -p (plugins/onboarding, see build-shell.ts),
    // and npm's workspace link stays in node_modules.
    if (pkgJson.private) return;

    child_process.execSync("npm run build", {
        cwd: pluginPath,
        stdio: "inherit"
    });

    const pkgName = pkgJson.name;
    const destPath = path.resolve("node_modules", pkgName);

    if (fs.existsSync(destPath)) {
        fs.rmSync(destPath, { recursive: true, force: true });
    }

    await fs.promises.cp(pluginPath, destPath, {
        recursive: true,
        force: true,
        filter: (src) => {
            // the plugin's tests run from this repository, not from the copy
            const relative = path.relative(pluginPath, src).split(path.sep);
            return !relative.includes("node_modules") && relative[0] !== "test";
        }
    });
}

const plugins = (await fs.promises.readdir(pluginsDir, { withFileTypes: true }))
    .filter((dirent) => dirent.isDirectory())
    .map(({ name }) => name);
await Promise.all(plugins.map(copyPlugin));

console.log(
    `\nBuilt FullStacked v${version.major}.${version.minor}.${version.patch}\n` +
        `\tbuild: ${version.build}\n` +
        `\tbranch: ${version.branch}\n` +
        `\thash: ${version.hash.slice(0, 8)}\n` +
        `\tplatform: ${platform}-${arch}\n`
);
