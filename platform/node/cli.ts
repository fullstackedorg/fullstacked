import path from "node:path";
import fullstacked, {
    splitFileArgs
} from "../../core/internal/bundle/lib/fullstacked/index.ts";
import { isServing, keepRunning, stop } from "./src/index.ts";

// `node index.ts fullstacked <args>` is `fullstacked <args>` too; an npm bin
// link is named fullstacked itself, its first argument is never the command
const args = process.argv.slice(2);
if (
    args[0] === "fullstacked" &&
    path.basename(process.argv[1]) !== "fullstacked"
) {
    args.shift();
}
const command = ["fullstacked", ...args];

// only the CLI's own options count: the arguments after `-f <file>` are the
// script's
const { cliArgs } = splitFileArgs(args);
const matches = (args: string[]) =>
    !!cliArgs.find((arg) => args.find((flag) => arg.startsWith(flag)));
const runsFile = matches(["-f", "--file"]);

// -n, --no-open on Node serves without opening the browser (see
// src/webview.ts): the page is still served
const noOpenArgs = ["-n", "--no-open"];
// `fullstacked agent` has its own options
const runsAgent = args[0] === "agent";
const argv =
    runsFile || runsAgent
        ? command
        : command.filter((arg) => !noOpenArgs.includes(arg));

const code = await fullstacked.execute(argv, {
    keepGlobals: runsFile && !runsAgent
});

if (typeof code === "number" && code !== 0) {
    process.exitCode = code;
    stop();
} else if (isServing()) {
    keepRunning();
} else if (runsFile && !runsAgent) {
    // the script runs until nothing does (timers, open sockets and tunnel
    // sessions...), not only until its module settled
    process.once("beforeExit", stop);
} else {
    // nothing is left to do: help, a build, an agent command...
    stop();
}
