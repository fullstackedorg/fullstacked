// Compares a published @fullstacked/<platform> package with one rebuilt from the same commit (see
// docs/contributing/reproducible-builds.md): `node verify-binary.ts <published> <rebuilt>`, two
// package folders or two files. macOS binaries are compared without their code signature: the
// release signs them with a Developer ID, a rebuild can't. Removing a signature leaves one field
// that depends on it, the size of the __LINKEDIT segment, which is zeroed in both before hashing.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import url from "node:url";
import crypto from "node:crypto";
import child_process from "node:child_process";

const MH_MAGIC_64 = 0xfeedfacf;
const LC_SEGMENT_64 = 0x19;

function isMachO(data: Buffer) {
    return data.length > 32 && data.readUInt32LE(0) === MH_MAGIC_64;
}

// offset of the __LINKEDIT segment command: the last segment, which holds the signature
function linkeditCommand(data: Buffer) {
    const commands = data.readUInt32LE(16);
    let offset = 32;
    for (let i = 0; i < commands; i++) {
        const command = data.readUInt32LE(offset);
        if (command === LC_SEGMENT_64) {
            const name = data
                .subarray(offset + 8, offset + 24)
                .toString("latin1")
                .replace(/\0+$/, "");
            if (name === "__LINKEDIT") return offset;
        }
        offset += data.readUInt32LE(offset + 4);
    }
    return -1;
}

function normalizedHash(file: string) {
    let data = fs.readFileSync(file);
    if (isMachO(data)) {
        // bytes past __LINKEDIT aren't loaded, but codesign --remove-signature drops them:
        // count them as a difference instead
        const linkedit = linkeditCommand(data);
        const end =
            linkedit === -1
                ? -1
                : Number(
                      data.readBigUInt64LE(linkedit + 40) +
                          data.readBigUInt64LE(linkedit + 48)
                  );
        if (end !== data.length) {
            return `extra bytes: ${crypto.randomUUID()}`;
        }
        const copy = path.join(
            fs.mkdtempSync(path.join(os.tmpdir(), "fullstacked-verify-")),
            path.basename(file)
        );
        fs.writeFileSync(copy, data);
        // an unsigned file makes codesign fail: nothing to remove
        child_process.spawnSync("codesign", ["--remove-signature", copy]);
        data = fs.readFileSync(copy);
        fs.rmSync(path.dirname(copy), { recursive: true });
        // the one field that removing a signature leaves different: __LINKEDIT's vmsize
        data.writeBigUInt64LE(0n, linkeditCommand(data) + 32);
    }
    return crypto.createHash("sha256").update(data).digest("hex");
}

function files(target: string) {
    if (!fs.statSync(target).isDirectory()) return [target];
    return fs
        .readdirSync(target)
        .map((file) => path.join(target, file))
        .filter((file) => fs.statSync(file).isFile());
}

export function verify(published: string, rebuilt: string) {
    const publishedFiles = files(published);
    const rebuiltFiles = files(rebuilt);
    const results = publishedFiles.map((file) => {
        const name = path.basename(file);
        const other = fs.statSync(rebuilt).isDirectory()
            ? path.join(rebuilt, name)
            : rebuiltFiles[0];
        const match =
            fs.existsSync(other) &&
            normalizedHash(file) === normalizedHash(other);
        return { name, match };
    });
    return results;
}

if (import.meta.url === url.pathToFileURL(process.argv[1]).href) {
    const [published, rebuilt] = process.argv.slice(2);
    if (!published || !rebuilt) {
        console.error("usage: node verify-binary.ts <published> <rebuilt>");
        process.exit(2);
    }
    const results = verify(published, rebuilt);
    for (const { name, match } of results) {
        console.log(`${match ? "same     " : "DIFFERENT"} ${name}`);
    }
    process.exitCode = results.every(({ match }) => match) ? 0 : 1;
}
