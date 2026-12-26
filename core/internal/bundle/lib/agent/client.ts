import type {
    AgentHarness,
    AgentInfo,
    Event,
    Followed,
    ThreadInfo
} from "../@types/agents.ts";
import { Buffer } from "buffer";
import WebSocketCore from "../websocket/index.ts";

export type { AgentHarness, AgentInfo, Event, Followed, ThreadInfo };

// The client of an agent server (core/internal/agents/connection.go has the
// messages). It comes back by itself when the connection drops, and reads
// what the threads it follows did meanwhile.

export type ConnectionState = "connected" | "reconnecting" | "closed";

export type FollowHandlers = {
    onEvent(event: Event): void;
    /**
     * The thread is followed: on `follow`, and after a reconnection. With
     * `restarted`, its harness was started again (the server restarted): the
     * events start over with the loaded conversation.
     */
    onFollowed?(followed: Followed, restarted: boolean): void;
    /** Its harness ended: `follow` or `prompt` starts it again. */
    onEnd?(): void;
};

export interface AgentConnection {
    agent: AgentInfo;
    url: string;
    /** The harnesses it can start. */
    harnesses(): Promise<AgentHarness[]>;
    /** The projects in its folder. */
    projects(): Promise<string[]>;
    /** Its threads, the last used first. */
    threads(): Promise<ThreadInfo[]>;
    /** Starts a thread in a project (`""`: the agent's folder itself). */
    start(harness: string, project?: string): Promise<ThreadInfo>;
    /** Reads a thread's events, all of them first; one reader per thread. */
    follow(thread: string, handlers: FollowHandlers): Promise<Followed>;
    unfollow(thread: string): Promise<void>;
    /** Sends a prompt, with the files attached for it. */
    prompt(thread: string, text: string, files?: string[]): Promise<void>;
    /**
     * Sends a file to the agent's computer, for a prompt of this thread: its
     * id. `agent.maxFile` is the largest one, in bytes.
     */
    attach(
        thread: string,
        name: string,
        data: Uint8Array,
        onProgress?: (sent: number) => void
    ): Promise<string>;
    /** Removes an attached file that wasn't sent with a prompt. */
    detach(thread: string, file: string): Promise<void>;
    /** Answers a `request` event; the first answer of any client wins. */
    answer(thread: string, request: number, answer: object): Promise<void>;
    /** Ends the running turn. */
    cancel(thread: string): Promise<void>;
    setMode(thread: string, mode: string): Promise<void>;
    /** Ends the thread's harness; the thread can be resumed. */
    closeThread(thread: string): Promise<void>;
    /**
     * Makes sure the connection still works: a network that vanished, or a
     * device that slept, tells nothing. It comes back by itself if it doesn't.
     */
    check(): Promise<boolean>;
    /** Leaves; the threads go on. */
    close(): void;
    /** With why, when it isn't connected and the server told. */
    onState?: (state: ConnectionState, reason?: string) => void;
}

export type ConnectOptions = {
    /** how long it tries to come back once the connection drops, in ms */
    reconnectFor?: number;
    /** what it signs in with, when the server asks for it (a bearer token) */
    token?: string;
};

type Message = {
    id?: number;
    result?: any;
    error?: string;
    thread?: string;
    session?: string;
    event?: Event;
    end?: boolean;
};

type Following = {
    handlers: FollowHandlers;
    session: string;
    last: number;
    // its harness ended
    ended: boolean;
};

const PROTOCOL = 1;

/** Connects to an agent server: `http://localhost:9000`, `studio.local`. */
export async function connect(
    url: string,
    options?: ConnectOptions
): Promise<AgentConnection> {
    const client = new Client(url, options);
    await client.open();
    return client;
}

// how long a connection that works takes to answer, in ms
const ANSWER_WITHIN = 8_000;

// how much of a file goes in a message: the others wait for it
const FILE_PART = 256 * 1024;

// the port of `connect("studio.local")`
const DEFAULT_PORT = 9000;

/** `host`, `host:port`, `http://…` or `ws://…` as a WebSocket's URL */
function webSocketUrl(url: string) {
    if (/^[a-z]+:\/\//i.test(url)) return url.replace(/^http/i, "ws");
    const full = new URL(`ws://${url}`);
    // (URL hides :80, so the text tells)
    if (!/^[^/?]*:\d+(?=[/?]|$)/.test(url)) full.port = String(DEFAULT_PORT);
    return full.toString();
}

class Client implements AgentConnection {
    agent: AgentInfo;
    onState?: (state: ConnectionState, reason?: string) => void;

    private socket: WebSocketCore;
    private closed = false;
    private reconnecting = false;
    // why the server left, when it told
    private left = "";
    private nextId = 1;
    private waiting = new Map<
        number,
        { resolve: (result: any) => void; reject: (e: Error) => void }
    >();
    private following = new Map<string, Following>();
    // what waits for the connection to come back, or to end
    private returning: (() => void)[] = [];

    url: string;
    private reconnectFor: number;
    private headers: Record<string, string>;

    constructor(url: string, options: ConnectOptions = {}) {
        this.url = url;
        this.reconnectFor = options.reconnectFor ?? 5 * 60_000;
        this.headers = options.token
            ? { Authorization: `Bearer ${options.token}` }
            : {};
    }

    async open() {
        await this.dial();
        try {
            this.agent = await this.call("agent");
            if (this.agent.protocol !== PROTOCOL) {
                throw new Error(
                    `the agent speaks version ${this.agent.protocol} of the protocol, this FullStacked version ${PROTOCOL}: update the older one`
                );
            }
        } catch (e) {
            this.leaveSocket();
            throw e;
        }
    }

    private dial() {
        return new Promise<void>((resolve, reject) => {
            const socket = new WebSocketCore(webSocketUrl(this.url), {
                headers: this.headers
            });
            this.socket = socket;
            this.left = "";
            let opened = false;
            let failure = "";
            socket.onopen = () => {
                opened = true;
                resolve();
            };
            socket.onerror = (e: any) => (failure = e.message ?? "");
            socket.onmessage = (e: any) => this.receive(JSON.parse(e.data));
            socket.onclose = ({ reason }) => {
                if (!opened) {
                    reject(new Error(connectFailure(this.url, failure)));
                } else if (socket === this.socket) {
                    this.leaveSocket(reason);
                    this.reconnect(reason);
                }
            };
        });
    }

    // what waited for an answer on this socket gets none
    private leaveSocket(reason?: string) {
        const socket = this.socket;
        this.socket = undefined;
        this.left = reason ?? "";
        socket?.close();
        const waiting = [...this.waiting.values()];
        this.waiting.clear();
        waiting.forEach(({ reject }) =>
            reject(new Error(reason || "the connection to the agent was lost"))
        );
    }

    // it comes back, or `returned` tells that it won't
    private lost() {
        return (
            this.reconnecting || this.socket?.readyState !== WebSocketCore.OPEN
        );
    }

    private async reconnect(reason = "") {
        // before its first answer, open tells
        if (this.closed || this.reconnecting || !this.agent) return;
        this.reconnecting = true;
        this.onState?.("reconnecting", reason);
        const giveUp = Date.now() + this.reconnectFor;
        let wait = 500;
        while (!this.closed && Date.now() < giveUp) {
            await new Promise((resolve) => setTimeout(resolve, wait));
            wait = Math.min(wait * 2, 10_000);
            if (this.closed) return;
            try {
                await this.open();
                await Promise.all(
                    [...this.following].map(([id, f]) => this.read(id, f))
                );
                // closed while it came back
                if (this.closed) this.leaveSocket();
                // lost again since: another try
                if (!this.socket) continue;
                this.reconnecting = false;
                this.onState?.("connected");
                this.returned();
                return;
            } catch (e: any) {
                reason = e?.message ?? String(e);
                this.leaveSocket();
                if (!this.closed) this.onState?.("reconnecting", reason);
            }
        }
        if (this.closed) return;
        this.closed = true;
        this.onState?.("closed", reason);
        this.returned();
    }

    private returned() {
        const returning = this.returning;
        this.returning = [];
        returning.forEach((resolve) => resolve());
    }

    private receive(m: Message) {
        if (m.id) {
            const waiting = this.waiting.get(m.id);
            this.waiting.delete(m.id);
            if (m.error) waiting?.reject(new Error(m.error));
            else waiting?.resolve(m.result);
            return;
        }
        const followed = this.following.get(m.thread);
        if (!followed || followed.session !== m.session) return;
        if (m.end) {
            followed.ended = true;
            followed.handlers.onEnd?.();
        } else if (m.event && m.event.id > followed.last) {
            followed.last = m.event.id;
            followed.handlers.onEvent(m.event);
        }
    }

    // onResult is called as the answer is received: what follows it (the
    // events of a thread) can be in the same chunk, before any await resumes
    private call(
        method: string,
        params?: object,
        onResult?: (result: any) => void
    ): Promise<any> {
        return new Promise((resolve, reject) => {
            const socket = this.socket;
            if (socket?.readyState !== WebSocketCore.OPEN) {
                reject(new Error(this.left || "not connected to the agent"));
                return;
            }
            const id = this.nextId++;
            this.waiting.set(id, {
                resolve: (result) => {
                    onResult?.(result);
                    resolve(result);
                },
                reject
            });
            socket.send(JSON.stringify({ id, method, params }));
        });
    }

    private read(thread: string, following: Following): Promise<Followed> {
        const { session, last } = following;
        return this.call(
            "follow",
            { thread, session, after: last },
            (followed: Followed) => {
                if (session !== followed.session) following.last = 0;
                following.session = followed.session;
                following.ended = false;
                following.handlers.onFollowed?.(
                    followed,
                    session !== "" && session !== followed.session
                );
            }
        );
    }

    harnesses() {
        return this.call("harnesses");
    }
    projects() {
        return this.call("projects");
    }
    threads() {
        return this.call("threads");
    }
    start(harness: string, project = "") {
        return this.call("start", { harness, project });
    }

    async follow(thread: string, handlers: FollowHandlers) {
        const following = { handlers, session: "", last: 0, ended: false };
        this.following.set(thread, following);
        try {
            return await this.read(thread, following);
        } catch (e) {
            this.following.delete(thread);
            throw e;
        }
    }

    unfollow(thread: string) {
        this.following.delete(thread);
        return this.call("unfollow", { thread });
    }

    async prompt(thread: string, text: string, files?: string[]) {
        // a thread whose harness ended starts it again, read from there
        const following = this.following.get(thread);
        if (following?.ended) await this.read(thread, following);
        await this.call("prompt", { thread, text, files });
    }

    async attach(
        thread: string,
        name: string,
        data: Uint8Array,
        onProgress?: (sent: number) => void
    ) {
        const size = data.byteLength;
        if (!this.agent.maxFile) {
            throw new Error(
                "this agent takes no files: update FullStacked on its computer"
            );
        }
        const { id } = await this.call("attach", { thread, name, size });
        let written = 0;
        while (written < size) {
            const part = data.subarray(written, written + FILE_PART);
            try {
                const file = await this.call("write", {
                    thread,
                    file: id,
                    offset: written,
                    data: Buffer.from(part).toString("base64")
                });
                written = file.written;
            } catch (e) {
                // lost on the way: the same part again once it is back
                if (this.closed || !this.lost()) throw e;
                await new Promise<void>((resolve) =>
                    this.returning.push(resolve)
                );
                continue;
            }
            onProgress?.(written);
        }
        return id;
    }

    detach(thread: string, file: string) {
        return this.call("detach", { thread, file });
    }

    answer(thread: string, request: number, answer: object) {
        return this.call("answer", { thread, request, answer });
    }
    cancel(thread: string) {
        return this.call("cancel", { thread });
    }
    setMode(thread: string, mode: string) {
        return this.call("mode", { thread, mode });
    }
    closeThread(thread: string) {
        return this.call("close", { thread });
    }

    async check() {
        const socket = this.socket;
        if (this.lost()) return false;
        let timer: ReturnType<typeof setTimeout>;
        const late = new Promise<false>((resolve) => {
            timer = setTimeout(() => resolve(false), ANSWER_WITHIN);
        });
        const answered = this.call("agent").then(
            () => true,
            () => false
        );
        const works = await Promise.race([answered, late]);
        clearTimeout(timer);
        if (!works && socket === this.socket && !this.closed) {
            this.leaveSocket();
            this.reconnect();
        }
        return works;
    }

    close() {
        this.closed = true;
        this.leaveSocket();
        this.returned();
    }
}

function connectFailure(url: string, failure: string) {
    if (/\b403\b/.test(failure)) return `the agent at ${url} refused`;
    if (/refused|no such host|timeout|timed out|unreachable/i.test(failure)) {
        return `no agent answers at ${url}`;
    }
    return `no agent at ${url}${failure ? `: ${failure}` : ""}`;
}
