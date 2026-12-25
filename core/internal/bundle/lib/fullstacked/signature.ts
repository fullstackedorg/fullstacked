import crypto from "crypto";

// Commands signed by FullStacked Cloud: an app's shell and the CLI run these
// `exec` without asking.

// Ed25519 public key (hex)
export const FULLSTACKED_CLOUD_PUBLIC_KEY =
    "9ce9348da918eca2be2da0fc20222daf50e42ace585843e4204d55f2ad1efe1a";

const ED25519_SPKI_PREFIX = "302a300506032b6570032100";

/**
 * Whether FullStacked Cloud signed this whole command.
 *
 * One argument is an https URL with a `sig` (128 hex characters) and an `exp`
 * in the future (Unix seconds). What is signed is the JSON array of the
 * command's name and of every argument, in order, with `sig` removed from the
 * URL: `["exec","https://i.fullstacked.cloud/?exp=1791353907","-y"]`. Adding,
 * removing, moving or editing an argument breaks the signature.
 */
export function verifyFullStackedCloudCommand(
    command: string[],
    publicKey = FULLSTACKED_CLOUD_PUBLIC_KEY
): boolean {
    try {
        const signed = command.filter(isSigned);
        if (signed.length !== 1) return false;

        const url = new URL(signed[0]);
        const signatures = url.searchParams.getAll("sig");
        const expirations = url.searchParams.getAll("exp");
        if (signatures.length !== 1 || expirations.length !== 1) return false;
        if (!/^[0-9a-f]{128}$/i.test(signatures[0])) return false;
        if (!/^\d{1,12}$/.test(expirations[0])) return false;
        if (Number(expirations[0]) * 1000 <= Date.now()) return false;

        url.searchParams.delete("sig");
        const message = JSON.stringify(
            command.map((arg) => (arg === signed[0] ? url.toString() : arg))
        );
        const key = crypto.createPublicKey({
            key: Buffer.from(ED25519_SPKI_PREFIX + publicKey, "hex"),
            format: "der",
            type: "spki"
        });
        return crypto.verify(
            null,
            Buffer.from(message, "utf-8"),
            key,
            Buffer.from(signatures[0], "hex")
        );
    } catch {
        return false;
    }
}

function isSigned(arg: string) {
    return /^https:\/\//i.test(arg) && new URL(arg).searchParams.has("sig");
}
