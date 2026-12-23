import fullstacked, {
    isCommand,
    splitFileArgs
} from "../../core/internal/bundle/lib/fullstacked/index.ts";
import { args } from "./src/args.ts";
import { computer } from "./src/computer.ts";
import { isServing, keepRunning, stop } from "./src/index.ts";

const command = ["fullstacked", ...args];

// only the CLI's own options count: the arguments after `-f <file>` are the
// script's
const { cliArgs } = splitFileArgs(args);
const matches = (args: string[]) =>
    !!cliArgs.find((arg) => args.find((flag) => arg.startsWith(flag)));
// these commands have their own options
const ownOptions = isCommand(args[0]);
const runsFile = !ownOptions && matches(["-f", "--file"]);

// -n, --no-open on Node serves without opening the browser (see
// src/webview.ts): the page is still served
const noOpenArgs = ["-n", "--no-open"];
const argv =
    runsFile || ownOptions
        ? command
        : command.filter((arg) => !noOpenArgs.includes(arg));

const code = await fullstacked.execute(argv, {
    keepGlobals: runsFile,
    computer
});

if (typeof code === "number" && code !== 0) {
    process.exitCode = code;
    stop();
} else if (isServing()) {
    keepRunning();
} else if (runsFile) {
    // the script runs until nothing does (timers, open sockets and tunnel
    // sessions...), not only until its module settled
    process.once("beforeExit", stop);
} else {
    // nothing is left to do: help, a build, an agent command...
    stop();
}
