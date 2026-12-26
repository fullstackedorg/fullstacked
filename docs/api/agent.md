# agent

_In development._

```ts
import { agent } from "fullstacked/agent";
```

Has a coding agent (Claude Code, Codex, Antigravity, OpenCode…) work on the project from the project's own code: a button that asks for a feature, a script that looks into this hour's incidents. The agent runs on a computer that has the [CLI](../cli.md#coding-agents-fullstacked-agent), with its user's own subscription; no model or API key is needed in the project.

```ts
if (agent.available) {
    const run = await agent.prompt("Look into the errors of the last hour");
    const { status, text } = await run.done;
    console.log(status, text); // "done", what the agent answered
}
```

An agent works with **full permission** on its computer. Prompt it with what your users write only when you trust them with that computer.

## Which agent

- **On a computer with the CLI**, the project uses the harnesses installed and signed in there, the default one of `fullstacked agent setup` first.
- **Anywhere else**, the apps included, the environment names an [agent server](../architecture.md#the-agent-server): `FULLSTACKED_AGENT` is its URL, and `FULLSTACKED_AGENT_TOKEN` what it signs in with, sent as `Authorization: Bearer <token>`. When `FULLSTACKED_AGENT` is set, the CLI uses it too.

```bash
fullstacked -e FULLSTACKED_AGENT=http://localhost:9000 ./my-app
```

Whoever starts the project gives it these: [`run`](run.md)'s `env`, or the CLI's `-e` and the project's `.env`. A project never looks for an agent server by itself.

## agent

- `available`: whether a prompt can be sent now. It starts `false`, until the agent answered.
- `reason`: why it isn't available, in words for the user. Empty when it is, or not known yet.
- `on("change", listener)`, `off("change", listener)`: `available` or `reason` changed. A server that is away is tried again until it answers.
- `prompt(text, options?)`: sends a prompt. It waits until it is known whether an agent is there, rejects with the reason when there is none, and resolves with a [run](#a-run) once the agent took it.
- `close()`: leaves the agent. A script that prompted one calls it to end. The runs of an agent server go on; those of this computer's harnesses end.

`prompt` works without options, or with:

- `thread`: goes on with the conversation of an earlier run (`run.thread`). Without it, each prompt starts a new conversation.
- `key`: names the work. While a run with this key goes on, another prompt with the same key gives that run and starts nothing: a button pressed twice asks once.
- `harness`: a coding agent by its id, such as `"claude"` or `"codex"`. The agent's default without it.
- `project`: a folder of the agent server, when what the project reaches there is more than one.
- `minutes`: stops the run after this long.

## A run

- `thread`: its conversation.
- `status`: `"running"`, `"done"`, `"cancelled"` or `"failed"`.
- `text`: the agent's message so far.
- `done`: resolves with `{ status, text, error? }` once the agent finished. It doesn't reject: a run that failed says so in `status`.
- `cancel()`: stops it.
- `answer(id, answer)`: answers a request.
- `on(event, listener)`, `off(event, listener)`:
    - `"text"`: the agent's message so far. It starts over after each step.
    - `"step"`: what the agent does now, in its own words, such as a file it edits or a command it runs.
    - `"request"`: `{ id, method, params }`, what the agent asks before it goes on, as [ACP](https://agentclientprotocol.com) has it. In full permission, the default, it rarely does.
    - `"event"`: every event of the conversation, as the agent sends them.

```ts
const run = await agent.prompt("Add a dark theme", { key: "theme" });
run.on("step", (title) => (status.textContent = title));
run.on("text", (text) => (answer.textContent = text));
await run.done;

await agent.prompt("Make it darker", { thread: run.thread });
```

At an agent server, a run goes on when the page closes or loses its connection. The page picks it up from where it was once it is connected again.

The agent is told that a program of the project prompts it, not a person at a keyboard, so it doesn't wait for answers in its messages.

## The rest of the module

`fullstacked/agent` also has what the CLI's `fullstacked agent` is made of: `serve` to run an agent server and `connect` to talk with one, and in the CLI the harnesses and sessions of the computer. See [Architecture: agents](../architecture.md#agents), and [securing a server](../cli.md#coding-agents-fullstacked-agent) for its plugins.
