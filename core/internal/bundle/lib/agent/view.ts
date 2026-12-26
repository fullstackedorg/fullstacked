import type {
    AgentConnection,
    ConnectionState,
    Event,
    Followed,
    FollowHandlers
} from "./client.ts";
import {
    choose,
    cyan,
    gray,
    green,
    readLine,
    red,
    yellow,
    type Terminal
} from "./terminal.ts";

/** A question of the harness, waiting for its answer. */
type Request = {
    id: number;
    method: string;
    params: any;
    // aborted once it is answered: by another client, or withdrawn
    answered: AbortController;
};

// what a thread's history shows of its past when a client joins it
const HISTORY_LINES = 60;

/** A tool's title on one line: a whole script may be the command it runs */
function brief(title: string) {
    const line = title.trim().replace(/\s+/g, " ");
    return line.length > 160 ? `${line.slice(0, 160)}…` : line;
}

/**
 * Shows a thread in a terminal and knows where it is at: working, asking, or
 * waiting for a prompt. It never reads the keyboard by itself, the
 * conversation does (converse in cli.ts).
 */
export class View implements FollowHandlers {
    working = false;
    /** the connection is lost for good */
    closed: string | null = null;
    /** the last turn ended with an error */
    failed = false;
    modes: { id: string; name: string }[] = [];
    mode = "";
    private requests = new Map<number, Request>();
    // the prompt this client sent, on screen already
    private sent: string | null = null;
    private atLineStart = true;
    private lost = false;
    private tools = new Map<string, string>();
    // the last event that happened before the thread was followed
    private past = 0;
    private history: string | null = null;
    private skipping = false;
    private wake: (() => void)[] = [];

    private terminal: Terminal;
    private agent: AgentConnection;
    private thread: string;
    private quiet: boolean;

    /** quiet: without the thread's past, for a script to read the answer */
    constructor(
        terminal: Terminal,
        agent: AgentConnection,
        thread: string,
        quiet = false
    ) {
        this.terminal = terminal;
        this.agent = agent;
        this.thread = thread;
        this.quiet = quiet;
    }

    /** The next change of what the conversation waits for. */
    change(): Promise<void> {
        return new Promise((resolve) => this.wake.push(resolve));
    }

    /** Lets the conversation look again: it is being left. */
    stop() {
        this.changed();
    }

    private changed() {
        const wake = this.wake;
        this.wake = [];
        wake.forEach((resolve) => resolve());
    }

    /** Its past is being read: what waits isn't known yet. */
    get loading() {
        return this.history !== null;
    }

    get request(): Request | undefined {
        return this.requests.values().next().value;
    }

    /** Notes a prompt this client sends: its echo isn't shown. */
    sending(text: string | null) {
        this.sent = text;
    }

    line(text: string) {
        this.write((this.atLineStart ? "" : "\n") + text + "\n");
    }

    // about the connection, not of the thread: shown while its past is skipped
    private notice(text: string) {
        if (this.skipping) this.terminal.write(gray(text) + "\n");
        else this.line(gray(text));
    }

    private write(text: string) {
        if (!text || this.skipping) return;
        this.atLineStart = text.endsWith("\n");
        if (this.history !== null) this.history += text;
        else this.terminal.write(text);
    }

    onState(state: ConnectionState, reason?: string) {
        const known = this.lost;
        this.lost = state === "reconnecting";
        if (state === "reconnecting") {
            if (!known) this.notice("(connection lost, coming back…)");
        } else if (state === "connected") {
            this.notice("(connected again)");
        } else {
            this.closed = reason || "the connection to the agent was lost";
            this.changed();
        }
    }

    onFollowed(followed: Followed, restarted: boolean) {
        const modes = (followed.new as any)?.modes;
        this.modes = modes?.availableModes ?? [];
        this.mode = followed.mode || modes?.currentModeId || "";
        // the same run of the harness: its missed events come as new ones
        if (this.past > 0 && !restarted) return;

        const interrupted = this.working;
        this.working = false;
        this.requests.forEach((r) => r.answered.abort());
        this.requests.clear();
        if (restarted) {
            this.line(
                gray(
                    interrupted
                        ? "(the agent restarted: its turn was interrupted)"
                        : "(the agent restarted)"
                )
            );
        }
        // its past: shown once, and not again after a restart
        this.past = Math.max(followed.last, 1);
        if (followed.last > 0) {
            this.skipping = restarted || this.quiet;
            this.history = "";
        }
        this.changed();
    }

    onEnd() {
        this.working = false;
        this.requests.forEach((r) => r.answered.abort());
        this.requests.clear();
        this.line(gray("(the agent stopped; a prompt starts it again)"));
        this.changed();
    }

    onEvent(event: Event) {
        this.show(event);
        if (this.history !== null && event.id >= this.past) this.showHistory();
    }

    private showHistory() {
        const lines = this.history.split("\n");
        const cut = lines.length > HISTORY_LINES;
        this.history = null;
        this.skipping = false;
        const text = (cut ? lines.slice(-HISTORY_LINES) : lines).join("\n");
        if (text) this.terminal.write((cut ? gray("…\n") : "") + text);
        // a conversation loaded again has no turn ends
        if (!this.working && !this.atLineStart) this.write("\n");
        this.changed();
    }

    private show(event: Event) {
        const data = event.data as any;
        switch (event.kind) {
            case "update":
                this.update(data?.update);
                return;
            case "prompt": {
                const text = textOf(data?.prompt);
                if (this.sent === text) {
                    this.sent = null;
                } else {
                    for (const block of data?.prompt ?? [])
                        this.attached(block);
                    if (text) this.userSaid(text);
                }
                this.working = true;
                this.changed();
                return;
            }
            case "request":
                this.requests.set(data.id, {
                    ...data,
                    answered: new AbortController()
                });
                this.changed();
                return;
            case "answered":
                this.requests.get(data.id)?.answered.abort();
                this.requests.delete(data.id);
                this.changed();
                return;
            case "turn-end":
                this.failed = !!data?.error;
                if (data?.error) this.line(red(data.error));
                else if (data?.stopReason && data.stopReason !== "end_turn") {
                    this.line(gray(`(${data.stopReason})`));
                }
                if (!this.atLineStart) this.write("\n");
                this.working = false;
                this.changed();
        }
    }

    private userSaid(text: string) {
        this.line(cyan("› ") + text);
    }

    // a file sent with a prompt
    private attached(block: any) {
        if (block?.type !== "resource_link") return;
        this.line(cyan("› ") + gray(`[${block.name}]`));
    }

    private update(update: any) {
        switch (update?.sessionUpdate) {
            case "agent_message_chunk":
                if (update.content?.type === "text") {
                    this.write(update.content.text);
                }
                return;
            case "user_message_chunk":
                // of a conversation loaded again; a harness may also echo
                // the prompt it works on
                if (this.working) return;
                if (update.content?.type === "text") {
                    this.userSaid(update.content.text);
                } else {
                    this.attached(update.content);
                }
                return;
            case "tool_call":
                this.tools.set(update.toolCallId, update.title);
                this.line(
                    gray(`• ${brief(update.title ?? update.kind ?? "tool")}`)
                );
                this.diffs(update.content);
                return;
            case "tool_call_update": {
                const { toolCallId, title, status, content } = update;
                const before = this.tools.get(toolCallId);
                if (title && title !== before) {
                    // a harness names the tool first, then what it does
                    this.tools.set(toolCallId, title);
                    this.line(gray(`  ${brief(title)}`));
                }
                if (status === "failed") {
                    const name = this.tools.get(toolCallId) ?? "tool";
                    this.line(red(`  ✗ ${brief(name)}`));
                }
                this.diffs(content);
                return;
            }
            case "plan":
                for (const step of update.entries ?? []) {
                    const mark = step.status === "completed" ? "✓" : "·";
                    this.line(gray(`  ${mark} ${step.content}`));
                }
                return;
            case "current_mode_update":
                this.mode = update.currentModeId;
                this.line(gray(`mode ${this.mode}`));
        }
    }

    // edits as diffs: the lines removed and added
    private diffs(content: any[]) {
        for (const c of content ?? []) {
            if (c.type !== "diff") continue;
            const before: string[] = (c.oldText ?? "").split("\n");
            const after: string[] = (c.newText ?? "").split("\n");
            const removed = before.filter((l) => !after.includes(l));
            const added = after.filter((l) => !before.includes(l));
            this.line(gray(`  ${c.path}`));
            removed.slice(0, 20).forEach((l) => this.line(red(`  - ${l}`)));
            added.slice(0, 20).forEach((l) => this.line(green(`  + ${l}`)));
            if (removed.length > 20 || added.length > 20) {
                this.line(gray("  …"));
            }
        }
    }

    /**
     * Asks the user the request waiting. Another client may answer it first:
     * the question goes away then.
     */
    async ask(request: Request) {
        const answer =
            request.method === "session/request_permission"
                ? await this.askPermission(request)
                : await this.askQuestion(request);
        this.requests.delete(request.id);
        if (request.answered.signal.aborted) {
            this.line(gray("  (answered elsewhere)"));
            return;
        }
        await this.agent
            .answer(this.thread, request.id, answer)
            .catch((e) => this.line(gray(`  (${e.message})`)));
    }

    private async askPermission({ params, answered }: Request) {
        const call = params?.toolCall;
        this.line(yellow(`? ${call?.title ?? "the agent asks"}`));
        this.diffs(call?.content);
        const options: any[] = params?.options ?? [];
        const picked = await choose(
            this.terminal,
            options.map((o) => ({ label: o.name })),
            { signal: answered.signal }
        );
        this.unasked();
        return {
            outcome: options[picked]
                ? { outcome: "selected", optionId: options[picked].optionId }
                : { outcome: "cancelled" }
        };
    }

    private async askQuestion({ params, answered }: Request) {
        const { signal } = answered;
        const decline = { action: "decline" };
        this.line(yellow(`? ${params?.message ?? "the agent asks"}`));
        this.unasked();
        if (!this.terminal.interactive) return decline;

        if (params?.mode === "url") {
            this.line(`  ${params.url}`);
            const done = await readLine(
                this.terminal,
                gray("  Enter once done, Ctrl+C to decline "),
                { signal }
            );
            return typeof done === "string" ? { action: "accept" } : decline;
        }

        const content: Record<string, any> = {};
        const properties = params?.requestedSchema?.properties ?? {};
        for (const [name, schema] of Object.entries<any>(properties)) {
            const value = await this.askField(name, schema, signal);
            if (value === undefined) return decline;
            content[name] = value;
        }
        return { action: "accept", content };
    }

    // undefined: declined
    private async askField(name: string, schema: any, signal: AbortSignal) {
        if (schema.enum || schema.oneOf) {
            const choices: any[] =
                schema.oneOf ?? schema.enum.map((v: any) => ({ const: v }));
            this.line(`  ${schema.title ?? name}`);
            const picked = await choose(
                this.terminal,
                choices.map((c) => ({ label: String(c.title ?? c.const) })),
                { signal }
            );
            return choices[picked]?.const;
        }
        const typed = await readLine(
            this.terminal,
            `  ${schema.title ?? name}: `,
            { signal }
        );
        if (typeof typed !== "string") return undefined;
        switch (schema.type) {
            case "number":
            case "integer":
                return Number(typed);
            case "boolean":
                return /^(y|yes|true)$/i.test(typed.trim());
        }
        return typed;
    }

    private unasked() {
        if (this.terminal.interactive) return;
        this.line(gray("  (nobody to ask here: declined)"));
    }
}

function textOf(blocks: any[]): string {
    return (blocks ?? [])
        .filter((b) => b.type === "text")
        .map((b) => b.text)
        .join("\n");
}
