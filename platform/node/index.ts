#!/usr/bin/env node
// The fullstacked command. `fullstacked docs` first hands its arguments to
// the docs tool (docs.ts), which may prepare a workspace to serve and move
// there; then the CLI runs (cli.ts). cli.ts starts the core in the current
// directory as it loads, so it is imported only now.
import { docs } from "./docs.ts";

if (await docs()) {
    await import("./cli.ts");
}
