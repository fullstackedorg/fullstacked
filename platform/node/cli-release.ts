/**
 * What a release publishes for the CLI (publish-cli.ts, step 4 of a release, in place of npm):
 *
 *   releases/<version>/fullstacked-cli-<version>-<target>.<ext>   and their .sha256 (build-cli.ts)
 *   releases/index.json                                           every released version
 *   install.sh, install.ps1                                       the installers, at the root
 *
 * The index is written after every archive of the version, so it never names a version whose
 * archives aren't there. beta.txt and release.txt move later, with the Linux packages
 * (platform/linux/publish.js).
 */

import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import url from "node:url";

export const filesUrl = "https://files.fullstacked.org";

export const targets = [
    "darwin-arm64",
    "darwin-x64",
    "linux-arm64",
    "linux-x64",
    "win32-arm64",
    "win32-x64"
];

const currentDirectory = path.dirname(url.fileURLToPath(import.meta.url));
const cliDirectory = path.resolve(currentDirectory, "..", "..", "dist", "cli");

const contentTypes: Record<string, string> = {
    "tar.xz": "application/x-xz",
    "tar.gz": "application/gzip",
    zip: "application/zip"
};

export type ReleaseFile = {
    filePath: string;
    fileName: string;
    contentType: string;
    // the object key, releases/<version>/<fileName> when absent
    key?: string;
};

type Archive = { url: string; sha256: string; size: number };

/**
 * The archives of `version` in dist/cli, each checked against its .sha256: throws when one of
 * the six targets is missing, so nothing is uploaded.
 */
export function cliArchives(version: string) {
    const files: ReleaseFile[] = [];
    const cli: Record<string, Record<string, Archive>> = {};
    for (const target of targets) {
        cli[target] = {};
        const formats = target.startsWith("win32")
            ? ["zip"]
            : ["tar.xz", "tar.gz"];
        for (const format of formats) {
            const fileName = `fullstacked-cli-${version}-${target}.${format}`;
            const filePath = path.join(cliDirectory, fileName);
            if (
                !fs.existsSync(filePath) ||
                !fs.existsSync(`${filePath}.sha256`)
            ) {
                throw new Error(
                    `missing ${fileName} (and its .sha256) in ${cliDirectory}: build the six with platform/node/build-cli.ts and copy them here`
                );
            }
            const data = fs.readFileSync(filePath);
            const sha256 = crypto
                .createHash("sha256")
                .update(data)
                .digest("hex");
            const expected = fs
                .readFileSync(`${filePath}.sha256`, "utf8")
                .split(/\s+/)[0];
            if (sha256 !== expected) {
                throw new Error(`${fileName} doesn't match its .sha256`);
            }
            files.push(
                { filePath, fileName, contentType: contentTypes[format] },
                {
                    filePath: `${filePath}.sha256`,
                    fileName: `${fileName}.sha256`,
                    contentType: "text/plain; charset=utf-8"
                }
            );
            cli[target][format] = {
                url: `${filesUrl}/releases/${version}/${fileName}`,
                sha256,
                size: data.length
            };
        }
    }
    return { files, cli };
}

/** The installers, served at the root of files.fullstacked.org. */
export function installers(): ReleaseFile[] {
    return ["install.sh", "install.ps1"].map((fileName) => ({
        filePath: path.join(currentDirectory, "install", fileName),
        fileName,
        contentType: "text/plain; charset=utf-8",
        key: fileName
    }));
}

export type ReleaseIndex = {
    // the version each channel installs: the same as beta.txt and release.txt
    channels: { beta?: string; stable?: string };
    // newest first
    releases: {
        version: string;
        channel: "beta" | "stable";
        commit: string;
        date: string;
        cli: Record<string, Record<string, Archive>>;
    }[];
};

/**
 * The published index with `version` added (or replaced) and its channel moved to it. A missing
 * index starts empty; any other failure to read it throws, so a release never drops the others.
 */
export async function updatedIndex(
    version: string,
    channel: "beta" | "stable",
    commit: string,
    cli: ReleaseIndex["releases"][number]["cli"]
) {
    const res = await fetch(`${filesUrl}/releases/index.json`, {
        cache: "no-store"
    });
    let index: ReleaseIndex;
    if (res.status === 404) {
        index = { channels: {}, releases: [] };
    } else if (res.ok) {
        index = await res.json();
    } else {
        throw new Error(`releases/index.json answered HTTP ${res.status}`);
    }
    index.releases = [
        {
            version,
            channel,
            commit,
            date: new Date().toISOString(),
            cli
        },
        ...index.releases.filter((release) => release.version !== version)
    ];
    index.channels[channel] = version;
    return JSON.stringify(index, null, 4) + "\n";
}
