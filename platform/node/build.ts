import path from "node:path";
import url from "node:url";
import fs from "node:fs";
import child_process from "node:child_process";
import crypto from "node:crypto";
import os from "node:os";
import esbuild from "esbuild";
import {
    arch,
    binBasename,
    bindingBasename,
    binExtension,
    binLocations,
    environment,
    platform
} from "./utils.ts";
import { getVersion, getFullVersion } from "../../version.ts";
import { libTypes } from "../../generate-lib-types.ts";

const currentDirectory = path.dirname(url.fileURLToPath(import.meta.url));

fs.readdirSync(currentDirectory).forEach((file) => {
    if (file.endsWith(".tgz")) {
        fs.rmSync(path.resolve(currentDirectory, file));
    }
});

const binLocation = binLocations[0];

if (fs.existsSync(binLocation)) {
    fs.rmSync(binLocation, { recursive: true });
}
fs.mkdirSync(binLocation, { recursive: true });

const sharedLibLocation = path.resolve(
    currentDirectory,
    "../../",
    "core",
    "bin",
    `${environment}.${binExtension}`
);

if (!fs.existsSync(sharedLibLocation)) {
    console.log("cannot find core lib binary");
    process.exit(1);
}

fs.cpSync(sharedLibLocation, path.resolve(binLocation, binBasename));

const binding = {
    targets: [
        {
            target_name: bindingBasename.slice(0, -".node".length),
            sources: ["bridge.cc", platform === "win32" ? "win.cc" : "unix.cc"],
            include_dirs: [
                "<!@(node -p \"require('node-addon-api').include\")"
            ],
            defines: ["NAPI_DISABLE_CPP_EXCEPTIONS"],
            // no debug map: it holds the build folder's absolute paths, which would make
            // the binding differ from one checkout to the next (reproducible builds)
            xcode_settings: { OTHER_LDFLAGS: ["-Wl,-S"] }
        }
    ]
};

const bindingFilePath = path.resolve(currentDirectory, "gyp", "binding.gyp");
fs.writeFileSync(bindingFilePath, JSON.stringify(binding, null, 4));

/**
 * The Node.js headers for node-gyp as a local file, checked against SHASUMS256.txt. node-gyp 13
 * streams its own download into tar.extract(), which tar 8 no longer accepts, and every tar 7 has
 * advisories (GHSA-25mm-r35j-6hgm...). From a file, node-gyp extracts with tar.extract({ file }),
 * which tar 8 supports. Drop this (and the tar override) once node-gyp depends on tar 8
 * (https://github.com/nodejs/node-gyp/pull/3396).
 */
async function nodeHeaders(): Promise<string | null> {
    const url = process.release.headersUrl;
    if (!url) return null;
    const name = path.basename(new URL(url).pathname);
    const file = path.join(os.tmpdir(), `fullstacked-${name}`);
    if (fs.existsSync(file)) return file;
    const get = async (u: string) => {
        const res = await fetch(u);
        if (!res.ok) throw new Error(`${res.status} downloading ${u}`);
        return Buffer.from(await res.arrayBuffer());
    };
    const [tarball, sums] = await Promise.all([
        get(url),
        get(new URL("SHASUMS256.txt", url).href)
    ]);
    const sha = crypto.createHash("sha256").update(tarball).digest("hex");
    if (!sums.toString().split("\n").includes(`${sha}  ${name}`)) {
        throw new Error(`checksum mismatch for ${url}`);
    }
    fs.writeFileSync(file, tarball);
    return file;
}

const headers = await nodeHeaders();

child_process.execSync(
    `npx node-gyp --directory=${path.resolve(currentDirectory, "gyp")} --arch=${arch}${headers ? ` --tarball=${JSON.stringify(headers)}` : ""} clean configure build`,
    {
        env: {
            ...process.env,
            CC:
                platform === "linux"
                    ? arch === "arm64"
                        ? "aarch64-linux-gnu-gcc"
                        : "x86_64-linux-gnu-gcc"
                    : undefined,
            CXX:
                platform === "linux"
                    ? arch === "arm64"
                        ? "aarch64-linux-gnu-g++"
                        : "x86_64-linux-gnu-g++"
                    : undefined
        },
        cwd: currentDirectory,
        stdio: "inherit"
    }
);

fs.renameSync(
    path.resolve(currentDirectory, "gyp", "build", "Release", bindingBasename),
    path.resolve(binLocation, bindingBasename)
);

/**
 * On macOS, signs the core and the binding with a Developer ID Application identity when one is
 * available: FULLSTACKED_CODESIGN_IDENTITY, else the first one in the keychain. Without one (a
 * contributor's machine) the build goes on unsigned. With one, a failed signature fails the build.
 */
function codesignIdentity() {
    if (process.env.FULLSTACKED_CODESIGN_IDENTITY) {
        return process.env.FULLSTACKED_CODESIGN_IDENTITY;
    }
    try {
        const identities = child_process.execFileSync(
            "security",
            ["find-identity", "-v", "-p", "codesigning"],
            { encoding: "utf8" }
        );
        return identities.match(/"(Developer ID Application: [^"]+)"/)?.[1];
    } catch {
        return undefined;
    }
}

if (platform === "darwin") {
    const identity = codesignIdentity();
    if (identity) {
        for (const file of [binBasename, bindingBasename]) {
            const filePath = path.resolve(binLocation, file);
            child_process.execFileSync(
                "codesign",
                ["--force", "--timestamp", "--sign", identity, filePath],
                { stdio: "inherit" }
            );
            child_process.execFileSync(
                "codesign",
                ["--verify", "--strict", filePath],
                { stdio: "inherit" }
            );
        }
        console.log(
            `signed ${binBasename} and ${bindingBasename}: ${identity}`
        );
    } else {
        console.log(
            "no Developer ID Application identity: the macOS binaries are not signed"
        );
    }
}

esbuild.buildSync({
    entryPoints: [`${currentDirectory}/index.ts`],
    outfile: `${currentDirectory}/index.js`,
    bundle: true,
    format: "esm",
    packages: "external",
    platform: "node"
});

const rootDirectory = path.resolve(currentDirectory, "..", "..");
const version = getVersion(rootDirectory);
const fullVersion = getFullVersion(version, { cwd: rootDirectory });

const nodePackageJson = JSON.parse(
    fs.readFileSync(path.resolve(currentDirectory, "package.json"), "utf8")
);
const binPackageJson = {
    name: `@fullstacked/${environment}`,
    version: fullVersion,
    description: `The FullStacked runtime's native library for ${environment}. The fullstacked package installs it.`,
    author: nodePackageJson.author,
    license: nodePackageJson.license,
    homepage: nodePackageJson.homepage,
    repository: { ...nodePackageJson.repository, directory: "core" },
    bugs: nodePackageJson.bugs,
    keywords: ["fullstacked", "runtime", environment],
    os: [platform],
    cpu: [arch]
};
fs.writeFileSync(
    path.resolve(binLocation, "package.json"),
    JSON.stringify(binPackageJson, null, 4)
);
fs.cpSync(
    path.resolve(rootDirectory, "LICENSE"),
    path.resolve(binLocation, "LICENSE")
);
// The tools that built the binaries: rebuilding the same commit with the same ones gives the
// same bytes (docs/contributing/reproducible-builds.md)
function toolVersion(command: string, args: string[], cwd?: string) {
    try {
        return child_process
            .execFileSync(command, args, { cwd, encoding: "utf8" })
            .trim()
            .split("\n")
            .slice(0, command === "xcodebuild" ? 2 : 1)
            .join(" ");
    } catch {
        return undefined;
    }
}
const cCompiler =
    platform === "darwin"
        ? ["xcodebuild", ["-version"]]
        : platform === "linux"
          ? [
                arch === "arm64"
                    ? "aarch64-linux-gnu-gcc"
                    : "x86_64-linux-gnu-gcc",
                ["--version"]
            ]
          : [
                arch === "arm64"
                    ? "aarch64-w64-mingw32-gcc"
                    : "x86_64-w64-mingw32-gcc",
                ["--version"]
            ];
const toolchain = [
    [
        "Go",
        toolVersion(
            "go",
            ["env", "GOVERSION"],
            path.resolve(rootDirectory, "core")
        )
    ],
    ["Node.js", process.version],
    [
        "C compiler",
        toolVersion(cCompiler[0] as string, cCompiler[1] as string[])
    ]
].filter(([, value]) => value);

fs.writeFileSync(
    path.resolve(binLocation, "README.md"),
    `# @fullstacked/${environment}

The native library of the [FullStacked](${nodePackageJson.homepage}) runtime for ${environment}: \`${binBasename}\` is the core, built from [\`core/\`](https://github.com/fullstackedorg/fullstacked/tree/main/core), and \`${bindingBasename}\` is the Node.js binding that loads it.

Don't install this package directly: [\`fullstacked\`](https://www.npmjs.com/package/fullstacked) lists it as an optional dependency, and npm picks the one for your platform.

## Build

Built from commit [\`${version.hash}\`](https://github.com/fullstackedorg/fullstacked/commit/${version.hash}) (branch \`${version.branch}\`) with:

${toolchain.map(([name, value]) => `- ${name}: ${value}`).join("\n")}

The same commit built with the same tools gives the same binaries: see [Reproducible builds](https://github.com/fullstackedorg/fullstacked/blob/main/docs/contributing/reproducible-builds.md).
`
);

fs.rmSync(path.resolve(currentDirectory, "types"), {
    recursive: true,
    force: true
});
fs.cpSync(libTypes, path.resolve(currentDirectory, "types"), {
    recursive: true
});
