// Stream data arrives as binary frames on one long-lived response per
// context (GET /stream) instead of a script evaluated per chunk.
//
// Frame: [streamId u32][flags u8][length u32][data], big endian
// flags: 0 data, 1 end, 2 error (data is the error message), 3 response of a
// call (the id is the call id, see responses.ts)
//
// The host sends a hello frame (stream 0, empty) once it reads the frames
// of the context. Without it the host keeps evaluating stream chunks with
// window.fullstacked.onStreamData, which stays registered.

import { onStreamFrame } from "./duplex.ts";
import { onResponseFrame } from "./responses.ts";

export const FRAME_HEADER_SIZE = 9;

// time to receive the hello frame before falling back to evaluated chunks
const HELLO_TIMEOUT_MS = 3000;

// delays before GET /stream is asked again after a failure, see readFrameStream
const RETRY_MIN_MS = 100;
const RETRY_MAX_MS = 3000;

// the webview's own fetch: the bridge replaces globalThis.fetch with the core's
const nativeFetch = globalThis.fetch.bind(globalThis);

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

type OnFrame = (streamId: number, flags: number, data: Uint8Array) => void;

// Parses frames from chunks cut anywhere. Each frame gets its own buffer,
// consumers may use the whole underlying buffer of the data.
export class FrameParser {
    private header = new Uint8Array(FRAME_HEADER_SIZE);
    private headerView = new DataView(this.header.buffer);
    private headerFilled = 0;

    private streamId = 0;
    private flags = 0;
    private data: Uint8Array<ArrayBuffer> = null;
    private dataFilled = 0;

    private onFrame: OnFrame;

    constructor(onFrame: OnFrame) {
        this.onFrame = onFrame;
    }

    push(chunk: Uint8Array) {
        let i = 0;
        while (i < chunk.byteLength) {
            if (this.data === null) {
                const n = Math.min(
                    FRAME_HEADER_SIZE - this.headerFilled,
                    chunk.byteLength - i
                );
                this.header.set(chunk.subarray(i, i + n), this.headerFilled);
                this.headerFilled += n;
                i += n;
                if (this.headerFilled < FRAME_HEADER_SIZE) {
                    return;
                }
                this.headerFilled = 0;

                const streamId = this.headerView.getUint32(0);
                const flags = this.header[4];
                const length = this.headerView.getUint32(5);

                // whole data in this chunk
                if (chunk.byteLength - i >= length) {
                    this.onFrame(streamId, flags, chunk.slice(i, i + length));
                    i += length;
                    continue;
                }

                this.streamId = streamId;
                this.flags = flags;
                this.data = new Uint8Array(length);
                this.dataFilled = 0;
            }

            const n = Math.min(
                this.data.byteLength - this.dataFilled,
                chunk.byteLength - i
            );
            this.data.set(chunk.subarray(i, i + n), this.dataFilled);
            this.dataFilled += n;
            i += n;

            if (this.dataFilled === this.data.byteLength) {
                const data = this.data;
                this.data = null;
                this.onFrame(this.streamId, this.flags, data);
            }
        }
    }
}

export const FLAG_RESPONSE = 3;

// Hands a frame to its duplex, or a response frame to its call (the id is the
// call id), stream 0 is hello and keepalives
function dispatchFrame(streamId: number, flags: number, data: Uint8Array) {
    if (flags === FLAG_RESPONSE) {
        // a throwing call handler must not drop the response either
        try {
            onResponseFrame(streamId, data);
        } catch (e) {
            console.error(e);
        }
        return;
    }
    if (streamId === 0) return;
    // a throwing listener must not stop the reader of every stream
    try {
        onStreamFrame(streamId, flags, data);
    } catch (e) {
        console.error(e);
    }
}

// Creates the parser handing frames to the duplexes and a promise of the
// hello frame, false after HELLO_TIMEOUT_MS or once failed.
function frameReceiver() {
    let resolveHello: (received: boolean) => void;
    const hello = new Promise<boolean>((resolve) => (resolveHello = resolve));
    const timeout = setTimeout(() => resolveHello(false), HELLO_TIMEOUT_MS);

    const parser = new FrameParser((streamId, flags, data) => {
        if (streamId === 0) {
            clearTimeout(timeout);
            resolveHello(true);
        }
        dispatchFrame(streamId, flags, data);
    });

    const fail = () => {
        clearTimeout(timeout);
        resolveHello(false);
    };

    return { parser, hello, fail };
}

// Without the hello frame, the page keeps the evaluated chunks: the host
// must stop queueing frames before any stream starts.
async function detachFrameStream() {
    try {
        await fetch("/stream/detach", { cache: "no-store" });
    } catch {}
}

// Reads the frames from the body of GET /stream. Resolves true once the
// hello frame arrived, false to keep the evaluated chunks.
//
// Every answer to the page's calls and fetches comes on this response, so
// once the hello frame arrived the page reads it for as long as it lives: a
// response the host ended (Android every ~1 GB, its length is fixed) is
// asked again at once, one the webview failed or the host refused is asked
// again after a delay (RETRY_MIN_MS, doubled up to RETRY_MAX_MS). The core
// keeps the frames queued for the next reader, and the new reader replaces
// one the host never closed. Only a 404 (the context ended) stops it.
// Before, the page gave up on the second failure and no call or fetch of
// the page was answered again (an Android scanner, 2026-12-08).
export async function readFrameStream(): Promise<boolean> {
    const { parser, hello, fail } = frameReceiver();
    const controller = new AbortController();

    // "ended" when the host ended the response, "refused" for an error
    // status, "gone" once the context ended; throws when the webview failed it
    const readResponse = async (
        frameParser: FrameParser,
        signal?: AbortSignal
    ): Promise<"ended" | "refused" | "gone"> => {
        const response = await nativeFetch("/stream", {
            signal,
            cache: "no-store"
        });
        if (response.status === 404) return "gone";
        if (!response.ok || !response.body) return "refused";
        const reader = response.body.getReader();
        while (true) {
            const { done, value } = await reader.read();
            if (done) return "ended";
            frameParser.push(value);
        }
    };

    (async () => {
        try {
            await readResponse(parser, controller.signal);
        } catch {}
        fail();

        if (!(await hello)) return;
        let delay = 0;
        while (true) {
            if (delay > 0) await sleep(delay);
            const start = Date.now();
            let outcome: "ended" | "refused" | "gone" | "failed";
            try {
                outcome = await readResponse(new FrameParser(dispatchFrame));
            } catch {
                outcome = "failed";
            }
            if (outcome === "gone") break;
            if (outcome === "ended") {
                delay = 0;
            } else if (Date.now() - start >= RETRY_MAX_MS) {
                // the response was up for a while: a new loss, not a loop
                delay = RETRY_MIN_MS;
            } else {
                delay = Math.min(
                    Math.max(delay * 2, RETRY_MIN_MS),
                    RETRY_MAX_MS
                );
            }
        }
    })();

    const received = await hello;
    globalThis.fullstacked.streamTransport = received ? "frames" : "evaluated";
    if (!received) {
        controller.abort();
        await detachFrameStream();
    }
    return received;
}

// frames the host appends to a ring of its shared call channel
// (platform.ts), handed over in the order they came
export type FrameRing = {
    onFrames(handler: (bytes: Uint8Array) => void): void;
};

// WebView2 reads a response stream entirely before answering, the host
// posts the frames in shared buffers instead: the frame ring of its call
// channel when it has one, a buffer per batch otherwise.
export async function readFrameSharedBuffers(
    webview: {
        addEventListener(event: string, cb: (e: any) => void): void;
        removeEventListener(event: string, cb: (e: any) => void): void;
        releaseBuffer(buffer: ArrayBuffer): void;
    },
    frameRing?: FrameRing
): Promise<boolean> {
    const { parser, hello, fail } = frameReceiver();
    // the parser copies what it keeps, a ring record can go after the push
    frameRing?.onFrames((bytes) => parser.push(bytes));

    const onSharedBuffer = (e: any) => {
        if (e.additionalData?.type !== "frames") return;
        const buffer: ArrayBuffer = e.getBuffer();
        try {
            parser.push(new Uint8Array(buffer));
        } finally {
            webview.releaseBuffer(buffer);
        }
    };
    webview.addEventListener("sharedbufferreceived", onSharedBuffer);

    try {
        const response = await fetch("/stream");
        if (!response.ok) {
            fail();
        }
    } catch {
        fail();
    }

    const received = await hello;
    globalThis.fullstacked.streamTransport = received
        ? "shared-buffers"
        : "evaluated";
    if (!received) {
        webview.removeEventListener("sharedbufferreceived", onSharedBuffer);
        await detachFrameStream();
    }
    return received;
}
