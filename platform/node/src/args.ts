import path from "node:path";

// `node index.ts fullstacked <args>` is `fullstacked <args>` too; an npm bin
// link is named fullstacked itself, its first argument is never the command
export const args = process.argv.slice(2);
if (
    args[0] === "fullstacked" &&
    path.basename(process.argv[1]) !== "fullstacked"
) {
    args.shift();
}

/**
 * git and npm work from any folder of a project, and with paths anywhere, and
 * a script of exec chooses where it installs: the CLI's root is the disk's
 * then, not the folder it runs in.
 */
export const wholeDisk = ["git", "npm", "exec"].includes(args[0]);

if (wholeDisk && process.platform === "win32") {
    const here = path.parse(process.cwd()).root.toLowerCase();
    const other = args.find(
        (arg) =>
            /^[a-z]:[\\/]/i.test(arg) && !arg.toLowerCase().startsWith(here[0])
    );
    if (other) {
        console.error(`${other} is on another drive: run this from there`);
        process.exit(1);
    }
}
