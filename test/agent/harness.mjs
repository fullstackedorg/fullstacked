// A harness for the tests: ACP over stdio, driven by the words of the prompt.
import fs from "node:fs";
import { basename } from "node:path";
import { createInterface } from "node:readline";

const send = (message) =>
    process.stdout.write(JSON.stringify({ jsonrpc: "2.0", ...message }) + "\n");
const modes = {
    currentModeId: "build",
    availableModes: [
        { id: "build", name: "Build" },
        { id: "plan", name: "Plan" }
    ]
};
let answered = () => {};
let cancelled = () => {};
let nextId = 1;

const update = (sessionId, sessionUpdate, text) =>
    send({
        method: "session/update",
        params: {
            sessionId,
            update: { sessionUpdate, content: { type: "text", text } }
        }
    });

async function prompt({ sessionId, prompt }) {
    const text = prompt.at(-1).text;
    const say = (words) => update(sessionId, "agent_message_chunk", words);
    const [command, ...rest] = text.split(" ");
    switch (command) {
        case "say":
            say(rest.join(" "));
            break;
        case "pid":
            say(String(process.pid));
            break;
        case "env":
            say(process.env[rest[0]]);
            break;
        case "folder":
            say(fs.realpathSync(process.cwd()));
            break;
        case "note": {
            // what came ahead of the prompt
            const told = prompt.slice(0, -1).map((b) => b.text);
            say(told.join("\n").match(/changed in .+/)?.[0] ?? "nothing");
            break;
        }
        case "files": {
            const told = prompt.find((b) => b.text.startsWith("[Files from"));
            const files = told?.text.matchAll(/^- (.+) \(\d+ bytes\)$/gm);
            for (const [, file] of files ?? []) {
                say(`${basename(file)}: ${fs.statSync(file).size}`);
            }
            break;
        }
        case "ask": {
            const answer = new Promise((resolve) => (answered = resolve));
            send({
                id: nextId++,
                method: "session/request_permission",
                params: {
                    sessionId,
                    toolCall: { toolCallId: "1", title: "touch a file" },
                    options: [
                        { optionId: "yes", name: "Yes", kind: "allow_once" },
                        { optionId: "no", name: "No", kind: "reject_once" }
                    ]
                }
            });
            const { outcome } = await answer;
            say(`chose ${outcome.optionId ?? outcome.outcome}`);
            break;
        }
        case "work":
            say("working");
            await new Promise((resolve) => (cancelled = resolve));
            return { stopReason: "cancelled" };
        case "fail":
            throw new Error("it failed");
    }
    return { stopReason: "end_turn" };
}

const methods = {
    initialize: () => ({
        protocolVersion: 1,
        agentCapabilities: { loadSession: true },
        authMethods: []
    }),
    "session/new": () => ({ sessionId: "s1", modes }),
    "session/load": ({ sessionId }) => {
        update(sessionId, "user_message_chunk", "say before");
        update(sessionId, "agent_message_chunk", "before");
        return { modes };
    },
    "session/set_mode": () => ({}),
    "session/prompt": prompt,
    "session/cancel": () => cancelled()
};

const lines = createInterface({ input: process.stdin });
lines.on("line", async (line) => {
    const { id, method, params, result } = JSON.parse(line);
    if (!method) return answered(result);
    try {
        const result = await methods[method](params);
        if (id !== undefined) send({ id, result });
    } catch (e) {
        send({ id, error: { code: -32000, message: e.message } });
    }
});
lines.on("close", () => process.exit());
