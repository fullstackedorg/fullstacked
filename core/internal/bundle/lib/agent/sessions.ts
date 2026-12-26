import { Agents } from "../@types/index.ts";
import {
    Answer,
    Authenticate,
    Cancel,
    Close,
    Events,
    GetSettings,
    List,
    Login,
    Prepare,
    Prompt,
    Sessions,
    SetMode,
    SetSettings,
    SignInStatus,
    Start,
    type AuthStatus,
    type Event,
    type HarnessInfo,
    type SessionInfo,
    type Settings
} from "../@types/agents.ts";
import type { Duplex } from "../bridge/duplex.ts";
import type { EventEmitter } from "../bridge/eventEmitter.ts";

// Coding agents over ACP (docs/architecture.md#agents), from any context of
// the CLI on a desktop. In the apps, these calls fail.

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
 * another). With `owned`, it ends when this context ends. With `program`, the
 * harness knows that code writes the prompts, not a person.
 */
export async function start(
    harness: string,
    options?: { owned?: boolean; program?: boolean }
): Promise<SessionInfo> {
    return (await globalThis.fullstacked.bridge({
        mod: Agents,
        fn: Start,
        data: [harness, !!options?.owned, !!options?.program]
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
