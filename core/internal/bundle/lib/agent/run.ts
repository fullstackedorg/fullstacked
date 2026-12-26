import { Emitter } from "./emitter.ts";
import type { Event } from "../@types/agents.ts";

export type RunStatus = "running" | "done" | "cancelled" | "failed";

export type RunResult = {
    status: Exclude<RunStatus, "running">;
    /** The agent's last message. */
    text: string;
    /** Why it failed. */
    error?: string;
};

/** What the agent asks before it goes on; `run.answer` answers it. */
export type RunRequest = { id: number; method: string; params: any };

export type RunEvents = {
    /** The agent's message so far; it starts over after each step. */
    text: [string];
    /** What it does now, in its own words: a file it reads, a command. */
    step: [string];
    request: [RunRequest];
    /** Every event of the conversation, as the agent sends them. */
    event: [Event];
};

/** A prompt at work. */
export interface Run {
    /** The conversation: `agent.prompt(text, { thread })` goes on with it. */
    thread: string;
    status: RunStatus;
    text: string;
    /** Resolves once the agent is done, also when it failed. */
    done: Promise<RunResult>;
    /** Answers a request; the first answer of any client wins. */
    answer(request: number, answer: object): Promise<void>;
    /** Stops it. */
    cancel(): Promise<void>;
    on<E extends keyof RunEvents>(
        event: E,
        listener: (...args: RunEvents[E]) => void
    ): this;
    off<E extends keyof RunEvents>(
        event: E,
        listener: (...args: RunEvents[E]) => void
    ): this;
}

/** A harness's error is often JSON: { code, message } */
function errorIn(error: string) {
    try {
        return String(JSON.parse(error).message ?? error);
    } catch {
        return error;
    }
}

/** Where the agent's harness runs: on this computer, or at an agent server. */
export type Harness = {
    answer(thread: string, request: number, answer: object): Promise<void>;
    cancel(thread: string): Promise<void>;
};

export class PromptRun extends Emitter<RunEvents> implements Run {
    thread: string;
    status: RunStatus = "running";
    text = "";
    done: Promise<RunResult>;

    private harness: Harness;
    private resolve: (result: RunResult) => void;
    // a step came since the text: the next text is another message
    private stepped = false;
    // what came before the project had the run, and could listen to it
    private early: Event[] | null = [];

    constructor(harness: Harness, thread: string) {
        super();
        this.harness = harness;
        this.thread = thread;
        this.done = new Promise((resolve) => (this.resolve = resolve));
    }

    answer(request: number, answer: object) {
        return this.harness.answer(this.thread, request, answer);
    }

    cancel() {
        return this.harness.cancel(this.thread);
    }

    /** An event of its conversation, once it is prompted */
    receive(event: Event) {
        if (this.early) {
            this.early.push(event);
            return;
        }
        if (this.status !== "running") return;
        this.emit("event", event);
        const data = event.data as any;
        if (event.kind === "update") {
            this.update(data?.update);
        } else if (event.kind === "request") {
            this.emit("request", data);
        } else if (event.kind === "turn-end") {
            if (data?.error) this.end("failed", errorIn(data.error));
            else if (data?.stopReason === "cancelled") this.end("cancelled");
            else if (data?.stopReason === "end_turn") this.end("done");
            else this.end("failed", `the agent stopped: ${data?.stopReason}`);
        }
    }

    private update(update: any) {
        if (update?.sessionUpdate === "tool_call") {
            this.stepped = true;
            this.emit("step", update.title ?? "");
        } else if (
            update?.sessionUpdate === "agent_message_chunk" &&
            update.content?.type === "text"
        ) {
            this.text = (this.stepped ? "" : this.text) + update.content.text;
            this.stepped = false;
            this.emit("text", this.text);
        }
    }

    /** The project has it: its events are told from now on */
    given() {
        const early = this.early ?? [];
        this.early = null;
        early.forEach((event) => this.receive(event));
    }

    end(status: RunResult["status"], error?: string) {
        this.given();
        if (this.status !== "running") return;
        this.status = status;
        this.resolve({ status, text: this.text, ...(error ? { error } : {}) });
    }
}
