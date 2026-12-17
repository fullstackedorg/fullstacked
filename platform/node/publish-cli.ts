/**
 * Step 4 of a release, in place of npm: the six CLI archives of this version (dist/cli, built
 * by build-cli.ts and checked against their .sha256), the installers, then releases/index.json,
 * which lists the version as released: Cloud's runtime resolver and the installers read it.
 * beta.txt and release.txt move later, with the Linux packages (platform/linux/publish.js).
 *
 *   node platform/node/publish-cli.ts [--release] [--dry-run]
 *   node platform/node/publish-cli.ts --installers [--dry-run]
 *
 * --release publishes a stable release (FULLSTACKED_RELEASE=1, from its tag), else a beta (from
 * main). --dry-run checks the archives and prints the index without uploading anything.
 * --installers uploads install.sh and install.ps1 alone (a fix to them): no archive, no index.
 * Credentials: CLOUDFLARE_ACCOUNT_ID, R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY and R2_BUCKET_NAME in
 * the environment or in platform/linux/cloudflare.env (the Linux host has it).
 */

import fs from "node:fs";
import path from "node:path";
import url from "node:url";
import dotenv from "dotenv";
import { PutObjectCommand, S3Client } from "@aws-sdk/client-s3";
import { getFullVersion, getVersion } from "../../version.ts";
import { cliArchives, installers, updatedIndex } from "./cli-release.ts";

const currentDirectory = path.dirname(url.fileURLToPath(import.meta.url));
const rootDirectory = path.resolve(currentDirectory, "..", "..");

const isRelease = process.argv.includes("--release");
const dryRun = process.argv.includes("--dry-run");
const installersOnly = process.argv.includes("--installers");
if (isRelease) {
    process.env.FULLSTACKED_RELEASE = "1";
}
const version = getVersion(rootDirectory);
// a beta from main, a release from its tag
const fullVersion = getFullVersion(version, {
    publish: !dryRun,
    cwd: rootDirectory
});

// every archive there and matching its checksum, before anything is uploaded
const cli = installersOnly ? undefined : cliArchives(fullVersion);
const files = [...(cli?.files ?? []), ...installers()];
const channel = isRelease ? "stable" : "beta";
const index = cli
    ? await updatedIndex(fullVersion, channel, version.hash, cli.cli)
    : undefined;

if (dryRun) {
    for (const file of files) {
        console.log(file.key ?? `releases/${fullVersion}/${file.fileName}`);
    }
    if (index) console.log(index);
    process.exit(0);
}

const envFile = path.resolve(
    rootDirectory,
    "platform",
    "linux",
    "cloudflare.env"
);
const fromFile = fs.existsSync(envFile)
    ? dotenv.parse(fs.readFileSync(envFile, "utf8"))
    : {};
const credential = (key: string) => {
    const value = process.env[key] || fromFile[key];
    if (!value)
        throw new Error(`${key} is missing (environment or ${envFile})`);
    return value;
};
const bucket = credential("R2_BUCKET_NAME");
const s3 = new S3Client({
    region: "auto",
    endpoint: `https://${credential("CLOUDFLARE_ACCOUNT_ID")}.r2.cloudflarestorage.com`,
    credentials: {
        accessKeyId: credential("R2_ACCESS_KEY_ID"),
        secretAccessKey: credential("R2_SECRET_ACCESS_KEY")
    }
});

for (const file of files) {
    const key = file.key ?? `releases/${fullVersion}/${file.fileName}`;
    const body = fs.readFileSync(file.filePath);
    await s3.send(
        new PutObjectCommand({
            Bucket: bucket,
            Key: key,
            Body: body,
            ContentType: file.contentType
        })
    );
    console.log(`/${key} (${(body.length / 1e6).toFixed(1)} MB)`);
}

// last: the index names the version once every file of it is there
if (!index) process.exit(0);
await s3.send(
    new PutObjectCommand({
        Bucket: bucket,
        Key: "releases/index.json",
        Body: index,
        ContentType: "application/json"
    })
);
console.log(`/releases/index.json: ${fullVersion} is the ${channel} CLI`);
