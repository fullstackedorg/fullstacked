import fullstacked from "../../core/internal/bundle/lib/fullstacked/index.ts";
import { args } from "./src/args.ts";
import { computer } from "./src/computer.ts";
import { isServing, keepRunning, stop } from "./src/index.ts";

let runsScript = false;

const code = await fullstacked.execute(["fullstacked", ...args], {
    keepGlobals: true,
    onScript: () => (runsScript = true),
    computer
});

if (typeof code === "number" && code !== 0) {
    process.exitCode = code;
    stop();
} else if (isServing()) {
    keepRunning();
} else if (runsScript) {
    // the script runs until nothing does (timers, open sockets and tunnel
    // sessions...), not only until its module settled
    process.once("beforeExit", stop);
} else {
    // nothing is left to do: help, a build, an agent command...
    stop();
}
