/**
 * The CLI archive of one platform, what install.sh and install.ps1 install: the official Node.js
 * binary, unmodified (it keeps the Node.js signature on macOS and Windows), the fullstacked CLI
 * next to it (index.js, its npm dependencies, the types, the core and its binding) and a launcher.
 *
 *   node platform/node/build.ts [--arch <arch>]          the core, the binding and index.js
 *   node platform/node/build-cli.ts [--target <target>]  then the archive
 *
 * <target> is <platform>-<arch> (darwin-arm64, linux-x64, win32-arm64...), this machine's by
 * default. Each core is built on its own host (build.ts), then copied to
 * platform/@fullstacked/<target> on the one that packages them all.
 *
 * → dist/cli/fullstacked-cli-<version>-<target>.tar.gz and .tar.xz (macOS, Linux) or .zip
 *   (Windows), each with its .sha256
 *
 *   fullstacked-cli-<version>-<platform>-<arch>/
 *     bin/fullstacked            launcher (fullstacked.cmd on Windows)
 *     lib/node/                  node (node.exe), its LICENSE
 *     lib/fullstacked/           index.js, package.json, types/, node_modules/ (open, ws...,
 *                                @fullstacked/<platform>-<arch>: the core and its binding)
 *     lib/docs/                  the docs tool (tools/docs): cli/, dist/, app/out, app/web
 *     README.md, LICENSE
 *
 * Not a single executable application: a SEA can't import() files from disk, and the CLI imports
 * the scripts it runs (-f) and the build plugins of a project (npm packages). Node runs as is.
 *
 * The docs tool is built here (npm ci and npm run build in tools/docs, with this CLI) when its
 * commit changed since the last build.
 *
 * The archive is reproducible: same commit, same Node.js and same tools give the same bytes
 * (sorted entries, fixed owner, modes and dates, gzip without a timestamp).
 */

import child_process from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import url from "node:url";
import zlib from "node:zlib";
import { environment } from "./utils.ts";
import { getVersion, getFullVersion } from "../../version.ts";

/** The Node.js every CLI archive ships: an LTS line, bumped for its security releases. */
export const NODE_VERSION = "v24.24.0";

const currentDirectory = path.dirname(url.fileURLToPath(import.meta.url));
const rootDirectory = path.resolve(currentDirectory, "..", "..");
const version = getVersion(rootDirectory);
const fullVersion = getFullVersion(version, { cwd: rootDirectory });
const targetArgIndex = process.argv.indexOf("--target");
const target =
    targetArgIndex === -1 ? environment : process.argv[targetArgIndex + 1];
const [platform, arch] = target.split("-");
if (
    !["darwin", "linux", "win32"].includes(platform) ||
    !["arm64", "x64"].includes(arch)
) {
    throw new Error(
        `unknown target ${target}: <darwin|linux|win32>-<arm64|x64>`
    );
}
const name = `fullstacked-cli-${fullVersion}-${target}`;
const outDirectory = path.resolve(rootDirectory, "dist", "cli");
const stage = path.resolve(outDirectory, name);

const coreDirectory = path.resolve(
    currentDirectory,
    "..",
    "@fullstacked",
    target
);
for (const file of ["package.json", "binding.node"]) {
    if (!fs.existsSync(path.resolve(coreDirectory, file))) {
        throw new Error(
            `${coreDirectory} is missing ${file}: build it with node platform/node/build.ts on a ${platform} host`
        );
    }
}
const corePackage = JSON.parse(
    fs.readFileSync(path.resolve(coreDirectory, "package.json"), "utf8")
);
if (corePackage.version !== fullVersion) {
    throw new Error(
        `the core in ${coreDirectory} is ${corePackage.version}, not ${fullVersion}: build it again`
    );
}

fs.rmSync(stage, { recursive: true, force: true });
fs.mkdirSync(stage, { recursive: true });

// 1. Node.js, checked against the release's SHASUMS256.txt
const nodeTarget = `${platform === "win32" ? "win" : platform}-${arch}`;
const nodeArchive = `node-${NODE_VERSION}-${nodeTarget}.${platform === "win32" ? "zip" : "tar.gz"}`;

async function download(file: string) {
    const cache = path.join(os.tmpdir(), "fullstacked-node", NODE_VERSION);
    fs.mkdirSync(cache, { recursive: true });
    const cached = path.join(cache, file);
    if (fs.existsSync(cached)) return cached;
    const res = await fetch(`https://nodejs.org/dist/${NODE_VERSION}/${file}`);
    if (!res.ok) throw new Error(`${res.status} downloading ${file}`);
    fs.writeFileSync(cached + ".part", Buffer.from(await res.arrayBuffer()));
    fs.renameSync(cached + ".part", cached);
    return cached;
}

const sums = fs.readFileSync(await download("SHASUMS256.txt"), "utf8");
const archivePath = await download(nodeArchive);
const sha = crypto
    .createHash("sha256")
    .update(fs.readFileSync(archivePath))
    .digest("hex");
if (!sums.split("\n").includes(`${sha}  ${nodeArchive}`)) {
    fs.rmSync(archivePath);
    throw new Error(`checksum mismatch for ${nodeArchive}`);
}

const extracted = fs.mkdtempSync(path.join(os.tmpdir(), "fullstacked-node-"));
child_process.execFileSync("tar", ["-xf", archivePath, "-C", extracted]);
const nodeRoot = path.join(
    extracted,
    path.basename(nodeArchive).replace(/\.(zip|tar\.gz)$/, "")
);
const nodeBinary =
    platform === "win32"
        ? path.join(nodeRoot, "node.exe")
        : path.join(nodeRoot, "bin", "node");
fs.mkdirSync(path.join(stage, "lib", "node"), { recursive: true });
fs.copyFileSync(
    nodeBinary,
    path.join(stage, "lib", "node", path.basename(nodeBinary))
);
fs.copyFileSync(
    path.join(nodeRoot, "LICENSE"),
    path.join(stage, "lib", "node", "LICENSE")
);
fs.rmSync(extracted, { recursive: true, force: true });

// 2. The CLI: index.js, package.json at the full version, the types
const cliDirectory = path.join(stage, "lib", "fullstacked");
fs.mkdirSync(cliDirectory, { recursive: true });
fs.copyFileSync(
    path.resolve(currentDirectory, "index.js"),
    path.join(cliDirectory, "index.js")
);
const cliPackage = JSON.parse(
    fs.readFileSync(path.resolve(currentDirectory, "package.json"), "utf8")
);
cliPackage.version = fullVersion;
delete cliPackage.scripts;
delete cliPackage.devDependencies;
delete cliPackage.optionalDependencies;
fs.writeFileSync(
    path.join(cliDirectory, "package.json"),
    JSON.stringify(cliPackage, null, 4) + "\n"
);
if (fs.existsSync(path.resolve(currentDirectory, "types"))) {
    fs.cpSync(
        path.resolve(currentDirectory, "types"),
        path.join(cliDirectory, "types"),
        {
            recursive: true
        }
    );
}

// 3. Its npm dependencies, as the lockfile installed them, and the core
const modules = path.join(cliDirectory, "node_modules");

/** The directory of `name` as Node would find it from `from` (a package directory). */
function findPackage(name: string, from: string) {
    for (let dir = from; ; dir = path.dirname(dir)) {
        const candidate = path.join(dir, "node_modules", name);
        if (fs.existsSync(path.join(candidate, "package.json")))
            return candidate;
        if (dir === path.dirname(dir)) {
            throw new Error(`cannot find ${name} from ${from}`);
        }
    }
}

const copied = new Map<string, string>();
function copyDependencies(packageDirectory: string) {
    const pkg = JSON.parse(
        fs.readFileSync(path.join(packageDirectory, "package.json"), "utf8")
    );
    for (const dependency of Object.keys(pkg.dependencies ?? {})) {
        const found = findPackage(dependency, packageDirectory);
        // nested in its dependent: copied with it
        if (found.startsWith(packageDirectory + path.sep)) continue;
        const already = copied.get(dependency);
        if (already === found) continue;
        if (already) {
            throw new Error(
                `two copies of ${dependency}: ${already} and ${found}`
            );
        }
        copied.set(dependency, found);
        fs.cpSync(found, path.join(modules, dependency), {
            recursive: true,
            dereference: true,
            filter: (src) => path.basename(src) !== ".bin"
        });
        copyDependencies(found);
    }
}
copyDependencies(currentDirectory);

fs.cpSync(coreDirectory, path.join(modules, "@fullstacked", target), {
    recursive: true
});

// 3.1 The docs tool, built for its commit (fullstacked docs, see docs.ts)
const docsDirectory = path.resolve(rootDirectory, "tools", "docs");
if (!fs.existsSync(path.join(docsDirectory, "cli", "docs.js"))) {
    throw new Error(
        "tools/docs is missing: git submodule update --init tools/docs"
    );
}
const docsCommit = child_process
    .execFileSync("git", ["rev-parse", "HEAD"], {
        cwd: docsDirectory,
        encoding: "utf8"
    })
    .trim();
const docsBuilt = path.join(
    docsDirectory,
    "node_modules",
    ".fullstacked-built"
);
if (
    !fs.existsSync(docsBuilt) ||
    fs.readFileSync(docsBuilt, "utf8") !== docsCommit
) {
    const npm = { cwd: docsDirectory, stdio: "inherit" as const };
    child_process.execSync("npm ci", npm);
    child_process.execSync("npm run build", {
        ...npm,
        env: {
            ...process.env,
            FULLSTACKED_CLI: path.resolve(currentDirectory, "index.js")
        }
    });
    fs.writeFileSync(docsBuilt, docsCommit);
}
const docsTarget = path.join(stage, "lib", "docs");
for (const entry of [
    "package.json",
    "LICENSE",
    "cli",
    "dist",
    path.join("app", "out"),
    path.join("app", "web")
]) {
    fs.cpSync(path.join(docsDirectory, entry), path.join(docsTarget, entry), {
        recursive: true
    });
}

// 4. The launcher
const bin = path.join(stage, "bin");
fs.mkdirSync(bin);
if (platform === "win32") {
    fs.writeFileSync(
        path.join(bin, "fullstacked.cmd"),
        [
            "@echo off",
            `"%~dp0..\\lib\\node\\node.exe" "%~dp0..\\lib\\fullstacked\\index.js" %*`,
            ""
        ].join("\r\n")
    );
} else {
    const launcher = path.join(bin, "fullstacked");
    fs.writeFileSync(
        launcher,
        `#!/bin/sh
# FullStacked CLI: the Node.js of this archive runs the CLI next to it.
# Follows the links to this file (~/.fullstacked/bin/fullstacked links here).
self="$0"
while [ -h "$self" ]; do
    link=$(readlink "$self")
    case "$link" in
        /*) self="$link" ;;
        *) self="$(dirname "$self")/$link" ;;
    esac
done
root=$(cd "$(dirname "$self")/.." && pwd -P)
exec "$root/lib/node/node" "$root/lib/fullstacked/index.js" "$@"
`
    );
    fs.chmodSync(launcher, 0o755);
}

// 5. README and LICENSE
fs.copyFileSync(
    path.resolve(rootDirectory, "LICENSE"),
    path.join(stage, "LICENSE")
);
fs.writeFileSync(
    path.join(stage, "README.md"),
    `# FullStacked CLI ${fullVersion} (${target})

The [FullStacked](https://fullstacked.org) command line: \`bin/fullstacked\` runs \`lib/fullstacked\` with the Node.js in \`lib/node\`, so nothing else needs to be installed.

- Built from commit [\`${version.hash}\`](https://github.com/fullstackedorg/fullstacked/commit/${version.hash}) (branch \`${version.branch}\`).
- Node.js ${NODE_VERSION}, the official \`${nodeArchive}\` from nodejs.org, unmodified (SHA-256 \`${sha}\`).
- The core and its binding: \`lib/fullstacked/node_modules/@fullstacked/${target}\` (its README lists the tools that built them).

The same commit and the same tools give the same archive: see [Reproducible builds](https://github.com/fullstackedorg/fullstacked/blob/main/docs/contributing/reproducible-builds.md).
`
);

// 6. The archive, entries sorted, every date the commit's
const mtime = Number(
    child_process
        .execFileSync("git", ["log", "-1", "--format=%ct", version.hash], {
            cwd: rootDirectory,
            encoding: "utf8"
        })
        .trim()
);

type Entry = { name: string; data?: Buffer; executable: boolean };

/** Every file and directory of the stage, parents first, sorted by name. */
function entries(relative = name): Entry[] {
    const absolute = path.join(outDirectory, relative);
    const entryName = relative.split(path.sep).join("/");
    const stat = fs.statSync(absolute);
    if (!stat.isDirectory()) {
        const executable = platform !== "win32" && (stat.mode & 0o111) !== 0;
        return [
            { name: entryName, data: fs.readFileSync(absolute), executable }
        ];
    }
    return [
        { name: entryName + "/", executable: true },
        ...fs
            .readdirSync(absolute)
            .sort()
            .flatMap((child) => entries(path.join(relative, child)))
    ];
}

/** A ustar stream: PAX headers carry the names longer than 100 bytes. */
function tar(list: Entry[]) {
    function header(
        entryName: string,
        size: number,
        mode: number,
        type: string
    ) {
        const block = Buffer.alloc(512);
        const field = (value: string, offset: number, length: number) =>
            block.write(value, offset, length, "utf8");
        const octal = (value: number, offset: number, length: number) =>
            field(
                value.toString(8).padStart(length - 1, "0"),
                offset,
                length - 1
            );
        field(entryName, 0, 100);
        octal(mode, 100, 8);
        octal(0, 108, 8);
        octal(0, 116, 8);
        octal(size, 124, 12);
        octal(mtime, 136, 12);
        block.fill(" ", 148, 156);
        field(type, 156, 1);
        field("ustar\u000000", 257, 8);
        let sum = 0;
        for (const byte of block) sum += byte;
        field(sum.toString(8).padStart(6, "0") + "\u0000 ", 148, 8);
        return block;
    }
    const pad = (size: number) => Buffer.alloc((512 - (size % 512)) % 512);
    const chunks: Buffer[] = [];
    for (const entry of list) {
        if (Buffer.byteLength(entry.name) > 100) {
            // "<length> path=<name>\n", the length counting itself
            const record = (length: number) => `${length} path=${entry.name}\n`;
            let length = Buffer.byteLength(record(0));
            while (Buffer.byteLength(record(length)) !== length) {
                length = Buffer.byteLength(record(length));
            }
            const pax = Buffer.from(record(length));
            chunks.push(
                header("PaxHeader", pax.length, 0o644, "x"),
                pax,
                pad(pax.length)
            );
        }
        const size = entry.data?.length ?? 0;
        chunks.push(
            header(
                entry.name,
                size,
                entry.executable ? 0o755 : 0o644,
                entry.data ? "0" : "5"
            )
        );
        if (entry.data) chunks.push(entry.data, pad(size));
    }
    chunks.push(Buffer.alloc(1024));
    return Buffer.concat(chunks);
}

/** A zip archive of deflated files, its dates the commit's in UTC. */
function zip(list: Entry[]) {
    const date = new Date(mtime * 1000);
    const dosTime =
        (date.getUTCHours() << 11) |
        (date.getUTCMinutes() << 5) |
        (date.getUTCSeconds() >> 1);
    const dosDate =
        ((date.getUTCFullYear() - 1980) << 9) |
        ((date.getUTCMonth() + 1) << 5) |
        date.getUTCDate();
    const files: Buffer[] = [];
    const central: Buffer[] = [];
    let offset = 0;
    for (const entry of list) {
        const nameBytes = Buffer.from(entry.name);
        const data = entry.data ?? Buffer.alloc(0);
        const deflated = zlib.deflateRawSync(data, { level: 9 });
        const stored = !entry.data || deflated.length >= data.length;
        const body = stored ? data : deflated;
        const method = stored ? 0 : 8;
        const crc = zlib.crc32(data);

        const local = Buffer.alloc(30);
        local.writeUInt32LE(0x04034b50, 0);
        local.writeUInt16LE(20, 4);
        local.writeUInt16LE(0x0800, 6); // names in UTF-8
        local.writeUInt16LE(method, 8);
        local.writeUInt16LE(dosTime, 10);
        local.writeUInt16LE(dosDate, 12);
        local.writeUInt32LE(crc, 14);
        local.writeUInt32LE(body.length, 18);
        local.writeUInt32LE(data.length, 22);
        local.writeUInt16LE(nameBytes.length, 26);
        files.push(local, nameBytes, body);

        const record = Buffer.alloc(46);
        record.writeUInt32LE(0x02014b50, 0);
        record.writeUInt16LE(20, 4);
        record.writeUInt16LE(20, 6);
        record.writeUInt16LE(0x0800, 8);
        record.writeUInt16LE(method, 10);
        record.writeUInt16LE(dosTime, 12);
        record.writeUInt16LE(dosDate, 14);
        record.writeUInt32LE(crc, 16);
        record.writeUInt32LE(body.length, 20);
        record.writeUInt32LE(data.length, 24);
        record.writeUInt16LE(nameBytes.length, 28);
        record.writeUInt32LE(entry.data ? 0 : 0x10, 38); // directory attribute
        record.writeUInt32LE(offset, 42);
        central.push(record, nameBytes);
        offset += local.length + nameBytes.length + body.length;
    }
    const directory = Buffer.concat(central);
    const end = Buffer.alloc(22);
    end.writeUInt32LE(0x06054b50, 0);
    end.writeUInt16LE(list.length, 8);
    end.writeUInt16LE(list.length, 10);
    end.writeUInt32LE(directory.length, 12);
    end.writeUInt32LE(offset, 16);
    return Buffer.concat([...files, directory, end]);
}

function write(file: string, data: Buffer) {
    const out = path.join(outDirectory, file);
    fs.writeFileSync(out, data);
    const sha = crypto.createHash("sha256").update(data).digest("hex");
    fs.writeFileSync(`${out}.sha256`, `${sha}  ${file}\n`);
    console.log(
        `${path.relative(rootDirectory, out)}: ${(data.length / 1e6).toFixed(1)} MB, sha256 ${sha}`
    );
}

const list = entries();
if (platform === "win32") {
    write(`${name}.zip`, zip(list));
} else {
    const tarball = tar(list);
    write(`${name}.tar.gz`, zlib.gzipSync(tarball, { level: 9 }));
    // xz -9e on one thread: the same bytes on every machine
    write(
        `${name}.tar.xz`,
        child_process.execFileSync("xz", ["-9e", "-T1", "-c"], {
            input: tarball,
            maxBuffer: 1 << 30
        })
    );
}
fs.rmSync(stage, { recursive: true, force: true });
