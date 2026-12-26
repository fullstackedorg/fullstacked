import { Emitter } from "./emitter.ts";
import process from "../process/index.ts";
import { messageOf } from "../fullstacked/command.ts";
import { connect, type AgentConnection, type AgentHarness } from "./client.ts";
import { PromptRun, type Harness, type Run } from "./run.ts";
import * as local from "./sessions.ts";

// `agent`: what a project hands work to. The project's environment says which
// agent server to use (FULLSTACKED_AGENT); without it, the project uses the
// harnesses of this computer, which only the CLI can start.

export type PromptOptions = {
    /** Goes on with a conversation (`run.thread`) instead of a new one. */
    thread?: string;
    /**
     * Names the work: while a run with this key goes on in this context,
     * another prompt with it gives that run and starts nothing.
     */
    key?: string;
    /** A coding agent by its id, such as `claude`; else the agent's default. */
    harness?: string;
    /** A folder of the agent server, when it has several projects. */
    project?: string;
    /** Stops the run after this long. */
    minutes?: number;
};

export interface ProjectAgent {
    /** Whether a prompt can be sent now; `change` tells when it changes. */
    readonly available: boolean;
    /** Why it isn't available, for the user; "" when it is, or not known yet. */
    readonly reason: string;
    /**
     * Has the agent work on this project. Resolves once the agent took the
     * prompt; `run.done` once it is finished. Rejects when no agent is
     * available, with the reason.
     */
    prompt(text: string, options?: PromptOptions): Promise<Run>;
    /** Leaves the agent, so that a script can end. Its runs go on. */
    close(): void;
    on(event: "change", listener: () => void): this;
    off(event: "change", listener: () => void): this;
}

/** Where prompts go. */
interface Place extends Harness {
    /** Starts a conversation: its thread. */
    start(options: PromptOptions): Promise<string>;
    /** Prompts it, its events from there given to the run. */
    prompt(run: PromptRun, text: string): Promise<void>;
    /** Whether the agent answers: asked just before a prompt. */
    ready(): Promise<void>;
    close(): void;
}

/** The project's: a script's is in the CLI's own process, not its context's */
function environment(): Record<string, string | undefined> {
    return (globalThis.process ?? process).env;
}

type Tell = (available: boolean, reason?: string) => void;

export class AgentOfProject
    extends Emitter<{ change: [] }>
    implements ProjectAgent
{
    reason = "";
    private isAvailable = false;
    private place: Place;
    // the runs at work, by key
    private running = new Map<string, Promise<Run>>();
    // the conversations at work
    private busy = new Set<string>();
    private known: Promise<void>;
    private tellKnown: () => void;

    constructor() {
        super();
        this.known = new Promise((resolve) => (this.tellKnown = resolve));
        // ready for the project's first look at `available`. A host that
        // imports the module before it has a bridge waits for the first use.
        queueMicrotask(() => {
            if (globalThis.fullstacked?.bridge) this.open();
        });
    }

    private open() {
        if (this.place) return this.place;
        const { FULLSTACKED_AGENT: url, FULLSTACKED_AGENT_TOKEN: token } =
            environment();
        const tell: Tell = (available, reason = "") => {
            const changed =
                available !== this.isAvailable || reason !== this.reason;
            this.isAvailable = available;
            this.reason = reason;
            this.tellKnown();
            if (changed) this.emit("change");
        };
        this.place = url
            ? new AtServer(url, token, tell)
            : new OnThisComputer(tell);
        return this.place;
    }

    get available() {
        return this.isAvailable;
    }

    prompt(text: string, options: PromptOptions = {}): Promise<Run> {
        const { key } = options;
        const same = key && this.running.get(key);
        if (same) return same;
        const run = this.send(text, options);
        if (key) {
            this.running.set(key, run);
            // before what awaits it goes on: it may prompt again at once
            const over = () => this.running.delete(key);
            run.then(({ done }) => done.then(over), over);
        }
        return run;
    }

    private async send(text: string, options: PromptOptions): Promise<Run> {
        const place = this.open();
        await this.known;
        if (this.isAvailable) await place.ready();
        if (!this.isAvailable) {
            throw new Error(this.reason || "no agent is available");
        }
        const thread = options.thread ?? (await place.start(options));
        if (this.busy.has(thread)) {
            throw new Error(
                "the agent is still working on the previous prompt"
            );
        }
        const run = new PromptRun(place, thread);
        this.busy.add(thread);
        run.done.then(() => this.busy.delete(thread));
        try {
            await place.prompt(run, text);
        } catch (e) {
            run.end("failed", messageOf(e));
            throw e;
        }
        // once what awaits this prompt went on
        setTimeout(() => run.given(), 0);
        if (options.minutes) {
            const stop = setTimeout(
                () => run.cancel().catch(() => {}),
                options.minutes * 60_000
            );
            run.done.then(() => clearTimeout(stop));
        }
        return run;
    }

    close() {
        this.open().close();
        this.isAvailable = false;
        this.tellKnown();
    }
}

const FIRST_RETRY = 1_000;
const LAST_RETRY = 10_000;
/** How often a quiet connection is asked whether it still works */
const CHECK_EVERY = 30_000;

class AtServer implements Place {
    private connection: AgentConnection;
    private closed = false;
    private timer: ReturnType<typeof setTimeout>;
    private url: string;
    private token: string | undefined;
    private tell: Tell;

    constructor(url: string, token: string | undefined, tell: Tell) {
        this.url = url;
        this.token = token;
        this.tell = tell;
        this.reach(FIRST_RETRY);
    }

    private async reach(retry: number) {
        try {
            const connection = await connect(this.url, {
                token: this.token,
                reconnectFor: Infinity
            });
            if (this.closed) return connection.close();
            this.connection = connection;
            connection.onState = (state, reason) => {
                if (state === "connected") this.look();
                else this.tell(false, reason);
            };
            this.look();
            this.keepChecking();
        } catch (e) {
            if (this.closed) return;
            this.tell(false, messageOf(e));
            this.timer = setTimeout(
                () => this.reach(Math.min(retry * 2, LAST_RETRY)),
                retry
            );
        }
    }

    private keepChecking() {
        this.timer = setTimeout(async () => {
            await this.connection.check();
            if (!this.closed) this.keepChecking();
        }, CHECK_EVERY);
    }

    private async look() {
        const harnesses = await this.connection
            .harnesses()
            .catch((): AgentHarness[] => null);
        // lost meanwhile: onState tells
        if (!harnesses) return;
        if (harnesses.length > 0) this.tell(true);
        else this.tell(false, "the agent has no coding agent installed");
    }

    async ready() {
        await this.connection.check();
    }

    async start({ harness, project }: PromptOptions) {
        const { agent } = this.connection;
        harness ||= agent.harness || (await this.connection.harnesses())[0].id;
        return (await this.connection.start(harness, project)).id;
    }

    async prompt(run: PromptRun, text: string) {
        const { thread } = run;
        // what the thread did before isn't this run's
        let past = -1;
        await this.connection.follow(thread, {
            onFollowed: ({ last }, restarted) => {
                if (restarted) run.end("failed", "the agent restarted");
                if (past < 0) past = last;
            },
            onEvent: (event) => {
                if (event.id > past) run.receive(event);
            },
            onEnd: () => run.end("failed", "the agent stopped")
        });
        run.done.then(() => this.connection.unfollow(thread).catch(() => {}));
        await this.connection.prompt(thread, text);
    }

    answer(thread: string, request: number, answer: object) {
        return this.connection.answer(thread, request, answer);
    }

    cancel(thread: string) {
        return this.connection.cancel(thread);
    }

    close() {
        this.closed = true;
        clearTimeout(this.timer);
        this.connection?.close();
    }
}

/** How long a conversation can be gone on with once its run ended */
const KEEP = 10 * 60_000;

class OnThisComputer implements Place {
    // the installed harnesses that are signed in, the default one first
    private harnesses: string[] = [];
    private conversations = new Map<string, Conversation>();
    private tell: Tell;

    constructor(tell: Tell) {
        this.tell = tell;
        this.look();
    }

    private async look() {
        try {
            const all = await local.harnesses();
            const installed = all.filter((h) => h.installed && !h.needs);
            const states = await Promise.all(
                installed.map(async ({ id, default: isDefault }) => {
                    const { signedIn } = await local.status(id);
                    // one that can't tell before a prompt counts as signed in
                    return { id, isDefault, ready: signedIn !== false };
                })
            );
            this.harnesses = states
                .filter(({ ready }) => ready)
                .sort((a, b) => Number(!!b.isDefault) - Number(!!a.isDefault))
                .map(({ id }) => id);
            if (this.harnesses.length > 0) this.tell(true);
            else {
                this.tell(
                    false,
                    "no coding agent is ready on this computer: run `fullstacked agent setup`"
                );
            }
        } catch (e) {
            this.tell(false, messageOf(e));
        }
    }

    async ready() {}

    async start({ harness = this.harnesses[0] }: PromptOptions) {
        const { id } = await local.start(harness, {
            owned: true,
            program: true
        });
        this.conversations.set(id, new Conversation(id));
        return id;
    }

    async prompt(run: PromptRun, text: string) {
        const conversation = this.conversations.get(run.thread);
        if (!conversation) throw new Error("this conversation has ended");
        await conversation.prompt(run, text);
    }

    answer(thread: string, request: number, answer: object) {
        return local.answer(thread, request, answer);
    }

    cancel(thread: string) {
        return local.cancel(thread);
    }

    close() {
        this.conversations.forEach((conversation) => conversation.close());
    }
}

/** A session of this computer: its harness runs until it is left unused */
class Conversation {
    private id: string;
    private run: PromptRun;
    private ended = false;
    private reading: Promise<void>;
    private unused: ReturnType<typeof setTimeout>;

    constructor(id: string) {
        this.id = id;
        this.reading = this.read();
    }

    private async read() {
        const events = await local.events(this.id);
        events.on("event", (event) => this.run?.receive(event));
        events.on("end", () => {
            this.ended = true;
            this.run?.end("failed", "the agent stopped");
        });
    }

    async prompt(run: PromptRun, text: string) {
        await this.reading;
        if (this.ended) throw new Error("this conversation has ended");
        clearTimeout(this.unused);
        this.run = run;
        run.done.then(() => {
            this.unused = setTimeout(() => this.close(), KEEP);
            // Node's: a script doesn't wait for it to end
            (this.unused as any)?.unref?.();
        });
        await local.prompt(this.id, text);
    }

    close() {
        clearTimeout(this.unused);
        if (!this.ended) local.close(this.id).catch(() => {});
    }
}
