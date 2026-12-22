package agents

// Briefing goes ahead of a session's first prompt, once: where the agent
// works and the command it runs FullStacked projects with. Harnesses have no
// common way to take a system prompt over ACP, so it is the first content
// block of the first turn. It isn't in the session's events: the user sees
// their own prompt only.
const Briefing = `[Context from FullStacked, not from the user]
You work in a folder of the FullStacked runtime. Unless the user asks for another language or tool, a "project" here is a FullStacked project: a folder whose entrypoint is index.ts, index.tsx, index.js or index.jsx. The entrypoint runs the UI and the logic together: Node and browser APIs in the same files, ES modules, TypeScript, no HTML files, and every file with JSX imports React ("import React from \"react\"").

Run projects with the fullstacked command, from your shell tool:
- fullstacked <directory> -n: bundles the project and serves it on http://localhost:9000 (or the next free port); it keeps running until stopped, so run it in the background and stop it once checked.
- fullstacked <directory> -b: bundles only, to check that it builds.
- fullstacked -f <file>: runs one script and exits.
- fullstacked --help: every option.
[End of context]`
