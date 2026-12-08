import test, { after, before, suite } from "node:test";
import assert from "node:assert";
import http from "node:http";
import type { AddressInfo } from "node:net";
import { type Browser, createBrowser } from "../browser.ts";
import bundle from "../../core/internal/bundle/lib/bundle/index.ts";

const sample = "test/stream/sample/reconnect";

// time a fetch gets to settle: a page that stopped reading GET /stream
// never sees the answer
const SETTLE_MS = 5000;

// A host in front of the webview that can drop the page's GET /stream:
// - "detach": both sides close, the core detaches the reader (Android's
//   InputStream.close, Node's socket close)
// - "stuck": only the page's side errors, the host keeps reading the core's
//   frames into the dead request, its reader stays attached (an Android
//   WebView that failed the request without closing the stream)
// refuse(n) answers the next n GET /stream with a 503.
async function startHost(webviewPort: number) {
    type Stream = {
        page: http.ServerResponse;
        upstream: http.IncomingMessage;
        forwarded: http.ClientRequest;
        stuck: boolean;
    };
    const streams = new Set<Stream>();
    let streamRequests = 0;
    let refused = 0;

    const server = http.createServer((req, res) => {
        const isStream =
            new URL(req.url, "http://localhost").pathname === "/stream";
        if (isStream) {
            streamRequests++;
            if (refused > 0) {
                refused--;
                res.writeHead(503);
                return res.end();
            }
        }
        let entry: Stream | undefined;
        const forwarded = http.request(
            {
                host: "localhost",
                port: webviewPort,
                path: req.url,
                method: req.method,
                headers: req.headers
            },
            (upstream) => {
                res.writeHead(upstream.statusCode, upstream.headers);
                upstream.pipe(res);
                if (isStream) {
                    entry = { page: res, upstream, forwarded, stuck: false };
                    streams.add(entry);
                }
            }
        );
        forwarded.on("error", () => res.destroy());
        res.on("close", () => {
            if (entry) streams.delete(entry);
            if (!entry?.stuck) forwarded.destroy();
        });
        req.pipe(forwarded);
    });
    await new Promise<void>((resolve) => server.listen(0, resolve));

    const stuck: Stream[] = [];
    return {
        port: (server.address() as AddressInfo).port,
        get streamRequests() {
            return streamRequests;
        },
        get openStreams() {
            return streams.size;
        },
        drop(mode: "detach" | "stuck") {
            for (const s of [...streams]) {
                streams.delete(s);
                if (mode === "stuck") {
                    s.stuck = true;
                    s.upstream.unpipe(s.page);
                    // the frames keep going into the dead request
                    s.upstream.resume();
                    stuck.push(s);
                }
                s.page.destroy();
            }
        },
        refuse(n: number) {
            refused = n;
        },
        close() {
            stuck.forEach((s) => s.forwarded.destroy());
            server.closeAllConnections();
            server.close();
        }
    };
}

// the server the page fetches
async function startApi() {
    let n = 0;
    const server = http.createServer((_req, res) => res.end(`ok ${++n}`));
    await new Promise<void>((resolve) =>
        server.listen(0, "127.0.0.1", resolve)
    );
    return {
        url: `http://127.0.0.1:${(server.address() as AddressInfo).port}/`,
        close() {
            server.closeAllConnections();
            server.close();
        }
    };
}

async function waitFor(check: () => boolean, ms = SETTLE_MS) {
    const start = Date.now();
    while (!check()) {
        if (Date.now() - start > ms) return false;
        await new Promise((r) => setTimeout(r, 25));
    }
    return true;
}

suite("stream - GET /stream lost", () => {
    let browser: Browser;
    let host: Awaited<ReturnType<typeof startHost>>;
    let api: Awaited<ReturnType<typeof startApi>>;

    before(async () => {
        assert.deepEqual((await bundle.bundle(sample)).Errors, null);
        api = await startApi();
    });

    // a webview per test: the webview closes a context whose page stopped
    // reading GET /stream for 5 s
    const openPage = async () => {
        host?.close();
        if (browser) await browser.end();
        browser = await createBrowser(sample);
        host = await startHost(browser.webview.port);
        const page = await browser.createPage(null);
        await page.page.goto(`http://localhost:${host.port}/`);
        await page.page.waitForFunction(
            'document.body.classList.contains("ready") && globalThis.fullstacked.streamTransport === "frames"'
        );
        // a fetch of the page, "timeout" when its answer never came
        const fetchText = () =>
            page.page.evaluate(
                (url, ms) =>
                    Promise.race([
                        (globalThis as any)
                            .fetchText(url)
                            .catch((e: Error) => `error: ${e.message}`),
                        new Promise((r) => setTimeout(() => r("timeout"), ms))
                    ]),
                api.url,
                SETTLE_MS
            );
        return { page, fetchText };
    };

    // a fetch answered after each loss: before, the page read GET /stream
    // again after the first loss only, every fetch after the second one
    // waited forever (Android, 2026-12-08: no request of the project
    // completed until the app was reinstalled)
    test("a page reads its stream again after every lost connection", async () => {
        const { page, fetchText } = await openPage();
        assert.match(String(await fetchText()), /^ok \d+$/);
        for (let loss = 1; loss <= 3; loss++) {
            const requests = host.streamRequests;
            host.drop("detach");
            assert.ok(
                await waitFor(
                    () => host.streamRequests > requests && host.openStreams > 0
                ),
                `GET /stream again after loss ${loss}`
            );
            assert.match(
                String(await fetchText()),
                /^ok \d+$/,
                `fetch after loss ${loss}`
            );
        }
        await page.page.close();
    });

    // the host never closed its reader: the core keeps handing it the
    // frames, the page's new GET /stream takes over
    test("a page takes the stream back from a reader the host kept", async () => {
        const { page, fetchText } = await openPage();
        for (let loss = 1; loss <= 3; loss++) {
            const requests = host.streamRequests;
            host.drop("stuck");
            assert.ok(
                await waitFor(
                    () => host.streamRequests > requests && host.openStreams > 0
                ),
                `GET /stream again after loss ${loss}`
            );
            assert.match(
                String(await fetchText()),
                /^ok \d+$/,
                `fetch after loss ${loss}`
            );
        }
        await page.page.close();
    });

    // a reconnect answered with an error (the host busy or restarting) is
    // tried again: before, the page stopped reading on the first refusal
    test("a page retries a refused GET /stream", async () => {
        const { page, fetchText } = await openPage();
        const requests = host.streamRequests;
        host.refuse(2);
        host.drop("detach");
        assert.ok(
            await waitFor(
                () =>
                    host.streamRequests >= requests + 3 && host.openStreams > 0
            ),
            "GET /stream once the host answers again"
        );
        assert.match(String(await fetchText()), /^ok \d+$/);
        await page.page.close();
    });

    after(async () => {
        host?.close();
        api?.close();
        if (browser) await browser.end();
    });
});
