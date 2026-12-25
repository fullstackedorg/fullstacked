import { Agents } from "../@types/index.ts";
import {
    Answer,
    Authenticate,
    Cancel,
    Close,
    Discover,
    Events,
    GetSettings,
    List,
    Login,
    Prepare,
    Prompt,
    Serve,
    Sessions,
    SetMode,
    SetSettings,
    SignInStatus,
    Start,
    type AuthStatus,
    type ConnectionRequest,
    type Event,
    type FoundServer,
    type HarnessInfo,
    type Listening,
    type NoteRequest,
    type Scope,
    type SessionInfo,
    type Settings
} from "../@types/agents.ts";
import type { Duplex } from "../bridge/duplex.ts";
import type { EventEmitter } from "../bridge/eventEmitter.ts";

export type {
    AuthStatus,
    ConnectionRequest,
    Event,
    FoundServer,
    HarnessInfo,
    Listening,
    NoteRequest,
    Scope,
    SessionInfo,
    Settings
};

// An agent on another computer, or on this one: from any device
export { connect } from "./client.ts";
export type {
    AgentConnection,
    AgentHarness,
    AgentInfo,
    ConnectionState,
    Followed,
    FollowHandlers,
    ThreadInfo
} from "./client.ts";

// Coding agents over ACP (docs/architecture.md#agents), from any context of
// the CLI on a desktop. In the apps, only connect and discover answer.

/** The harnesses FullStacked knows, installed on this computer or not. */
export async function harnesses(): Promise<HarnessInfo[]> {
    return (await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: List
    })) as HarnessInfo[];
}

/**
 * Fetches what an installed harness needs besides its own program: Claude Code
 * and Codex go through a small adapter. Starting one does it too.
 */
export async function prepare(id: string): Promise<void> {
    await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Prepare,
        data: [id]
    });
}

/**
 * Starts a session of an installed harness in this context's root folder,
 * in the harness's full-permission mode (it asks nothing; `setMode` picks
 * another). With `owned`, it ends when this context ends.
 */
export async function start(
    harness: string,
    options?: { owned?: boolean }
): Promise<SessionInfo> {
    return (await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Start,
        data: [harness, !!options?.owned]
    })) as SessionInfo;
}

/** The running sessions. */
export async function sessions(): Promise<SessionInfo[]> {
    return (await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Sessions
    })) as SessionInfo[];
}

/**
 * A session's events after `after` (0: all of them), as they come: `event`
 * for each, `end` once the harness exited. Close the duplex to stop reading.
 */
export async function events(
    session: string,
    after = 0
): Promise<
    EventEmitter<{
        event: [Event];
        end: [];
    }>
> {
    return (
        (await globalThis.fullstacked.bridge({
            mod: Agents,
            fn: Events,
            data: [session, after]
        })) as Duplex
    ).eventEmitter();
}

/** Sends a prompt; the turn's updates, requests and end are events. */
export async function prompt(session: string, text: string): Promise<void> {
    await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Prompt,
        data: [session, text]
    });
}

/**
 * Answers a `request` event: a permission
 * (`{ outcome: { outcome: "selected", optionId } }`) or a question
 * (`{ action: "accept", content }`, `{ action: "decline" }`). The first
 * answer wins; a later one rejects.
 */
export async function answer(
    session: string,
    request: number,
    response: object
): Promise<void> {
    await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Answer,
        data: [session, request, JSON.stringify(response)]
    });
}

/** Ends the running turn; requests waiting are answered "cancelled". */
export async function cancel(session: string): Promise<void> {
    await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Cancel,
        data: [session]
    });
}

export async function setMode(session: string, mode: string): Promise<void> {
    await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: SetMode,
        data: [session, mode]
    });
}

/**
 * Signs the harness in with one of its own methods (the `authMethods` of
 * `initialize`): it opens its sign-in page and resolves once signed in.
 */
export async function authenticate(
    session: string,
    method: string
): Promise<void> {
    await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Authenticate,
        data: [session, method]
    });
}

/**
 * Whether an installed harness is signed in (`signedIn` absent: it can't tell
 * before a prompt), and its subscription sign-ins (never API keys).
 */
export async function status(harness: string): Promise<AuthStatus> {
    return (await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: SignInStatus,
        data: [harness]
    })) as AuthStatus;
}

/**
 * Signs an installed harness in with one of `status().methods`. A
 * `terminal` method prints (`output` events) and reads what is written to
 * the duplex (a code to paste); an `agent` method opens the harness's own
 * sign-in page. `done` ends it, with an error message if it failed. Closing
 * the duplex stops the sign-in.
 */
export async function login(
    harness: string,
    method: string
): Promise<
    EventEmitter<{
        output: [string];
        done: [string];
    }>
> {
    return (
        (await globalThis.fullstacked.bridge({
            mod: Agents,
            fn: Login,
            data: [harness, method]
        })) as Duplex
    ).eventEmitter();
}

/** Ends a session and its harness, with every process it started. */
export async function close(session: string): Promise<void> {
    await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Close,
        data: [session]
    });
}

/** The agent servers running on this computer, by port from `port` (9000). */
export async function discover(port = 0): Promise<FoundServer[]> {
    return (await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Discover,
        data: [port]
    })) as FoundServer[];
}

/** The settings of this computer's agent (`fullstacked agent setup`). */
export async function settings(): Promise<Settings> {
    return (await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: GetSettings
    })) as Settings;
}

export async function saveSettings(settings: Settings): Promise<void> {
    await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: SetSettings,
        data: [JSON.stringify(settings)]
    });
}

/**
 * Secures an agent server, which has no login of its own, or carries it
 * elsewhere: `fullstacked agent serve --plugin <file>` takes the file's
 * default export.
 */
export type AgentPlugin<Identity = any> = {
    /** Who connects, from its request; nothing (or an error) refuses it. */
    authorize?(
        request: ConnectionRequest
    ): Identity | null | undefined | Promise<Identity | null | undefined>;
    /** What an identity reaches: a list left out allows everything. */
    scope?(identity: Identity): Partial<Scope> | Promise<Partial<Scope>>;
    /**
     * What the harness should know before a prompt, such as what changed in
     * the project since the last one. It goes ahead of the prompt, unseen by
     * the user, who waits for it: 5 seconds at most.
     */
    note?(
        prompt: Pick<NoteRequest, "thread" | "project">
    ): string | null | undefined | Promise<string | null | undefined>;
    /** Called once it listens; what it returns is called when it closes. */
    expose?(
        server: Listening
    ): void | (() => void) | Promise<void | (() => void)>;
};

export type ServeOptions = {
    /** the projects folder: the settings' by default, else the current one */
    folder?: string;
    name?: string;
    /** an address to listen on: this computer only by default */
    host?: string;
    /** the first port tried: 9000 by default */
    port?: number;
    plugin?: AgentPlugin;
    /**
     * a folder of programs the harnesses find before the PATH's: this very
     * `fullstacked` by default
     */
    path?: string;
    /**
     * told to the harnesses at the start of a thread, unseen by the user: what
     * they should know about where they run
     */
    briefing?: string;
    /**
     * servers of tools (Model Context Protocol, over HTTP) given to the
     * harnesses, on top of those their user set up. A harness that can't use
     * them goes without. Its name must be none of the harness's own.
     */
    mcpServers?: McpServer[];
    /** a line for each connection and thread */
    onLog?: (line: string) => void;
};

export type McpServer = {
    name: string;
    url: string;
    /** sent with every request; the harness can read them */
    headers?: Record<string, string>;
};

export type AgentServer = Listening & {
    /** Ends every thread's harness; the threads can be resumed later. */
    close(): Promise<void>;
    closed: Promise<void>;
};

/**
 * Runs the agent server: the harnesses of this computer, for the terminals
 * and apps that `connect`. Only the CLI does (not a project it runs).
 */
export async function serve(options: ServeOptions = {}): Promise<AgentServer> {
    const { plugin, onLog, ...rest } = options;
    rest.path ??= globalThis.fullstacked.bin?.();
    const decides = !!(plugin?.authorize || plugin?.scope);
    const duplex = (await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Serve,
        data: [
            JSON.stringify({ ...rest, plugin: decides, notes: !!plugin?.note })
        ]
    })) as Duplex;
    const emitter: EventEmitter<{
        listening: [Listening];
        log: [string];
        authorize: [ConnectionRequest];
        note: [NoteRequest];
    }> = duplex.eventEmitter();

    if (onLog) emitter.on("log", onLog);
    emitter.on("authorize", async (request) => {
        const answer = await authorize(plugin, request).catch((e) => {
            onLog?.(`plugin: ${e?.message ?? e}`);
            return { allowed: false };
        });
        duplex.writeEvent("answer", request.id, JSON.stringify(answer));
    });
    emitter.on("note", async ({ id, thread, project }) => {
        let note = "";
        try {
            note = (await plugin?.note?.({ thread, project })) ?? "";
        } catch (e: any) {
            onLog?.(`plugin: ${e?.message ?? e}`);
        }
        duplex.writeEvent("answer", id, JSON.stringify(note));
    });

    const closed = new Promise<void>((resolve) => duplex.on("close", resolve));
    const listening = await new Promise<Listening>((resolve, reject) => {
        emitter.on("listening", resolve);
        duplex.on("error", reject);
    });

    let unexpose: (() => void) | undefined;
    const close = async () => {
        unexpose?.();
        await duplex.end();
    };
    try {
        unexpose = (await plugin?.expose?.(listening)) || undefined;
    } catch (e) {
        await close();
        throw e;
    }
    return { ...listening, close, closed };
}

async function authorize(plugin: AgentPlugin, request: ConnectionRequest) {
    const identity = plugin.authorize ? await plugin.authorize(request) : {};
    if (!identity) return { allowed: false };
    return {
        allowed: true,
        identity:
            typeof identity === "string"
                ? identity
                : String(identity.name ?? ""),
        scope: (await plugin.scope?.(identity)) ?? {}
    };
}
