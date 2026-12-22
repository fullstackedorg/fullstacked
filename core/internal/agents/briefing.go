package agents

import (
	"encoding/json"
	"strings"
)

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
- fullstacked tsc: TypeScript's compiler, with tsc's own options (fullstacked tsc --noEmit -p <directory> type-checks a project that has a tsconfig.json).
- fullstacked --help: every option.
[End of context]`

const (
	briefingStart = "[Context from FullStacked, not from the user]"
	briefingEnd   = "[End of context]"
)

// withoutBriefing takes the briefing out of a session/update: a loaded
// session replays the user's first message with it. Nil when nothing is left.
func withoutBriefing(params json.RawMessage) json.RawMessage {
	if !strings.Contains(string(params), briefingStart) {
		return params
	}
	var notification map[string]any
	if json.Unmarshal(params, &notification) != nil {
		return params
	}
	update, _ := notification["update"].(map[string]any)
	content, _ := update["content"].(map[string]any)
	text, _ := content["text"].(string)
	if update["sessionUpdate"] != "user_message_chunk" {
		return params
	}
	before, rest, found := strings.Cut(text, briefingStart)
	if !found {
		return params
	}
	_, after, _ := strings.Cut(rest, briefingEnd)
	text = strings.TrimSpace(before + after)
	if text == "" {
		return nil
	}
	content["text"] = text
	stripped, _ := json.Marshal(notification)
	return stripped
}
