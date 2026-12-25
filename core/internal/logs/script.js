// Sends what the page logs to the core (see logs.go): its console, uncaught
// errors, requests that failed and files that didn't load. The core puts it
// before every other script of the page, or the page loads it once its logs
// are asked for (lib/contexts). The console still prints in the devtools.
(() => {
    const fullstacked = (globalThis.fullstacked = globalThis.fullstacked || {});
    if (fullstacked.logs) return;

    const CONTEXTS = 19;
    const WRITE_LOGS = 6;
    const EVERY = 100;
    const MAX_WAITING = 1000;
    const MAX_TEXT = 16 * 1024;

    let waiting = [];
    let missed = 0;
    let timer = null;

    function add(level, kind, text, at) {
        if (waiting.length >= MAX_WAITING) {
            missed++;
            return;
        }
        if (text.length > MAX_TEXT) text = text.slice(0, MAX_TEXT) + "…";
        waiting.push({ time: Date.now(), level, kind, text, at: at || "" });
        timer = timer || setTimeout(send, EVERY);
    }

    function send(leaving) {
        clearTimeout(timer);
        timer = null;
        if (!waiting.length) return;
        // the page's own bundle brings the bridge
        if (!fullstacked.bridge) {
            timer = setTimeout(send, EVERY);
            return;
        }
        const batch = waiting;
        waiting = [];
        if (missed) {
            const text = `${missed} more weren't kept: too many at once`;
            batch.push({ time: Date.now(), level: "warn", kind: "console", text, at: "" });
            missed = 0;
        }
        const call = { mod: CONTEXTS, fn: WRITE_LOGS, data: [JSON.stringify(batch)] };
        try {
            if (leaving === true) fullstacked.bridge(call, true);
            else fullstacked.bridge(call).catch(() => {});
        } catch {}
    }

    // An error's stack has its message in V8, not in WebKit
    function errorText(error) {
        const message = `${error.name || "Error"}: ${error.message}`;
        const stack = String(error.stack || "");
        let text = stack.includes(error.message) ? stack : `${message}\n${stack}`;
        text = text.trimEnd();
        if (error.cause !== undefined) text += `\ncaused by ${show(error.cause)}`;
        return text;
    }

    function show(value, depth = 0, seen = []) {
        if (typeof value === "string") return depth ? JSON.stringify(value) : value;
        if (typeof value === "function") return `[function ${value.name || "anonymous"}]`;
        if (typeof value === "bigint") return `${value}n`;
        if (typeof value !== "object" || value === null) return String(value);
        try {
            return showObject(value, depth, seen);
        } catch {
            return "[object]";
        }
    }

    function showObject(value, depth, seen) {
        const type = Object.prototype.toString.call(value).slice(8, -1);
        if (value instanceof Error || type === "Error" || type === "DOMException") {
            return errorText(value);
        }
        if (seen.includes(value)) return "[circular]";
        if (value instanceof Date) return isNaN(value) ? "Invalid Date" : value.toISOString();
        if (value instanceof RegExp) return String(value);
        if (typeof Element !== "undefined" && value instanceof Element) {
            return value.cloneNode(false).outerHTML.slice(0, 200);
        }
        if (ArrayBuffer.isView(value) || type === "ArrayBuffer") {
            return `${type}(${value.byteLength} bytes)`;
        }
        if (type === "Promise" || type === "WeakMap" || type === "WeakSet") return `[${type}]`;

        const name = value.constructor?.name;
        const prefix = name && name !== "Object" && name !== "Array" ? `${name} ` : "";
        if (depth >= 4) return prefix + (Array.isArray(value) ? "[…]" : "{…}");

        const inside = [...seen, value];
        const each = (one) => show(one, depth + 1, inside);
        const list = (items, count) =>
            items.join(", ") + (count > items.length ? `, … ${count - items.length} more` : "");

        if (Array.isArray(value)) {
            return `[${list(value.slice(0, 100).map(each), value.length)}]`;
        }
        if (value instanceof Map) {
            const items = [...value].slice(0, 100).map(([key, one]) => `${each(key)} => ${each(one)}`);
            return `Map {${list(items, value.size)}}`;
        }
        if (value instanceof Set) {
            return `Set {${list([...value].slice(0, 100).map(each), value.size)}}`;
        }
        const keys = Object.keys(value);
        const items = keys.slice(0, 100).map((key) => `${key}: ${each(value[key])}`);
        return `${prefix}{${list(items, keys.length)}}`;
    }

    // console.log("%s of %d", name, count) and %c styles
    function format(args) {
        let used = 0;
        let first = args[0];
        if (typeof first === "string" && args.length > 1) {
            used = 1;
            first = first.replace(/%([sdifoOc%])/g, (all, type) => {
                if (type === "%") return "%";
                if (used >= args.length) return all;
                const arg = args[used++];
                if (type === "c") return "";
                if (type === "d" || type === "i") return String(parseInt(arg));
                if (type === "f") return String(parseFloat(arg));
                return show(arg, type === "s" ? 0 : 1);
            });
            return [first, ...args.slice(used).map((arg) => show(arg))].join(" ");
        }
        return args.map((arg) => show(arg)).join(" ");
    }

    // who called the console: the stack without this script's own lines
    const here = () => String(new Error().stack || "");

    const methods = { debug: "debug", log: "log", info: "info", warn: "warn", error: "error" };
    for (const [method, level] of Object.entries(methods)) {
        const print = console[method];
        console[method] = (...args) => {
            print.apply(console, args);
            add(level, "console", format(args), here());
        };
    }
    const { assert, trace, table } = console;
    console.assert = (condition, ...args) => {
        assert.call(console, condition, ...args);
        if (condition) return;
        add("error", "console", `Assertion failed: ${format(args)}`.trim(), here());
    };
    console.trace = (...args) => {
        trace.apply(console, args);
        add("log", "console", `Trace: ${format(args)}\n${here()}`, here());
    };
    console.table = (...args) => {
        table.apply(console, args);
        add("log", "console", show(args[0]), here());
    };

    addEventListener(
        "error",
        (event) => {
            const target = event.target;
            if (target && target !== globalThis && target.tagName) {
                const url = target.src || target.href || "";
                const tag = target.tagName.toLowerCase();
                add("error", "resource", `<${tag}> didn't load: ${withoutQuery(url)}`);
                return;
            }
            const at = event.filename ? `${event.filename}:${event.lineno}:${event.colno}` : "";
            const text = event.error == null ? String(event.message) : `Uncaught ${show(event.error)}`;
            add("error", "error", text, event.error?.stack || at);
        },
        true
    );
    addEventListener("unhandledrejection", ({ reason }) => {
        add("error", "error", `Uncaught (in promise) ${show(reason)}`, reason?.stack);
    });

    // what follows ? may hold anything
    function withoutQuery(url) {
        return String(url).replace(/[?#].*$/s, "");
    }

    // fetch, wrapped: the lib does it for its own (lib/bridge)
    function wrapFetch(fetch) {
        return async function (request, init) {
            const at = here();
            const method = init?.method || request?.method || "GET";
            const url = withoutQuery(request?.url || request);
            try {
                const response = await fetch.call(this, request, init);
                if (response.status >= 400) {
                    add("error", "request", `${method} ${url}: ${response.status} ${response.statusText || ""}`.trim(), at);
                }
                return response;
            } catch (error) {
                if (error?.name !== "AbortError") {
                    add("error", "request", `${method} ${url} failed: ${error?.message || error}`, at);
                }
                throw error;
            }
        };
    }

    fullstacked.logs = { wrapFetch };
    // loaded in a page that runs already
    if (fullstacked.bridge) globalThis.fetch = wrapFetch(globalThis.fetch);

    addEventListener("pagehide", () => send(true));
    add("info", "load", fullstacked.bridge ? "Logs kept from here" : "Page loaded");
})();
