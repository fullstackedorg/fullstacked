// The browser's ways to print, made to work in the FullStacked apps
// (docs/printing.md). A page, or a library it uses, prints in one of these
// ways, and a webview leaves most of them to the app:
// - window.print(): the page
// - frame.contentWindow.print() on a frame showing a PDF (print-js, a blob:
//   URL in an <iframe>): the PDF, every page at its own size
// - frame.contentWindow.print() on an HTML frame (react-to-print, print-js's
//   html, a window.print() in the frame itself): that frame's document alone
// - a PDF that asks to be printed once it opens (/OpenAction Print: pdfmake's
//   print(), jsPDF's autoPrint()), in a frame or in a window.open() window
// - window.open() then a document written into it, then print() on it
//
// Each app runs this file in every frame of the page, before the page's own
// scripts, as `(<this file>)(host)`. The host prints what this file hands it:
//   host.page()                 the page (absent: the webview's own print does it)
//   host.pdf(base64, title)     a PDF, every page at its own size, no scaling
//   host.document(html, title)  an HTML document, printed in a webview of its
//                               own (absent: a frame's own print does it)
// The title is the print job's name, "" for the page's title. A host that
// prints in a frame it makes passes the frame to host.own(frame) first.
// One print at a time is the host's: it ignores a print while its dialog is up.
(host) => {
    const KEY = Symbol.for("fullstacked.print");

    // A frame of the page: its print() and its object URLs go to the page's
    // main frame. A frame of another origin keeps the browser's own.
    if (window !== window.top) {
        let top;
        try {
            top = window.top[KEY];
        } catch {
            return;
        }
        if (!top) return;
        top.adopt(window, true);
        top.recordObjectURLs(window);
        return;
    }

    // object URLs made by the page (URL.createObjectURL): their Blob, read
    // back when a frame or a window shows one. A revoked URL keeps its Blob a
    // minute, for the print that revoked it right after starting
    const blobs = new Map();
    function recordObjectURLs(win) {
        const URL = win.URL;
        const create = URL.createObjectURL;
        const revoke = URL.revokeObjectURL;
        URL.createObjectURL = function createObjectURL(object) {
            const url = create.call(URL, object);
            if (object instanceof win.Blob) blobs.set(url, object);
            return url;
        };
        URL.revokeObjectURL = function revokeObjectURL(url) {
            revoke.call(URL, url);
            if (blobs.has(url)) setTimeout(() => blobs.delete(url), 60_000);
        };
    }
    recordObjectURLs(window);

    if (host.page) {
        const print = function print() {
            host.page();
        };
        window.print = print;
    }

    // the print() of a frame: the browser's own, until this file takes it.
    // A frame whose own script replaced it (pdf.js's viewer wraps it) keeps
    // that one, which calls the one it found
    const ours = new WeakSet();
    const natives = new WeakMap();
    const isNative = (fn) => typeof fn === "function" && Function.prototype.toString.call(fn).includes("[native code]");
    function adopt(win, early) {
        try {
            // a frame of the host's prints with the browser's own print()
            if (hosts.has(win.frameElement)) return;
            const print = win.print;
            if (ours.has(print) || (!early && !isNative(print))) return;
            natives.set(win, print);
            const adopted = function print() {
                printWindow(win);
            };
            ours.add(adopted);
            win.print = adopted;
        } catch {
            // another origin's frame
        }
    }

    // A frame is reached through contentWindow: its print() is taken there,
    // so a frame made, loaded and printed in one go (print-js, react-to-print)
    // prints through this file. Frames this file makes itself are left out
    const own = new WeakSet();
    // a host that prints in a frame of its own (Windows) leaves it out too
    const hosts = new WeakSet();
    host.own = (frame) => {
        hosts.add(frame);
        own.add(frame);
    };
    const contentWindow = Object.getOwnPropertyDescriptor(HTMLIFrameElement.prototype, "contentWindow");
    const windowOf = (frame) => contentWindow.get.call(frame);
    Object.defineProperty(HTMLIFrameElement.prototype, "contentWindow", {
        ...contentWindow,
        get: function contentWindow() {
            const win = windowOf(this);
            if (!win || own.has(this)) return win;
            adopt(win, false);
            return viewerOf(this, win) ?? win;
        },
    });

    // A frame showing the page's PDF in a viewer of another origin (Chromium's:
    // Qt WebEngine) is out of the page's reach, its print() too: it is
    // reached as the frame's window with this file's print(), the rest of it
    // as the browser gives it. A frame of another origin keeps the browser's
    const viewers = new WeakMap();
    function viewerOf(frame, win) {
        try {
            win.print;
            return null;
        } catch {}
        const url = frame.src;
        if (!isPdfUrl(url)) return null;
        let viewer = viewers.get(win);
        if (!viewer) {
            const print = function print() {
                pdfOf(frame.src).then((pdf) => pdf && host.pdf(base64(pdf), titleOf(frame)));
            };
            // a stand-in, not a proxy of the window: a proxy reads the
            // window's own print to check what it returns, which throws
            viewer = new Proxy(
                {},
                {
                    get(_, property) {
                        if (property === "print") return print;
                        const value = win[property];
                        return typeof value === "function" ? value.bind(win) : value;
                    },
                },
            );
            viewers.set(win, viewer);
        }
        return viewer;
    }
    // a PDF of the page's by its URL alone (a blob: URL of a PDF Blob)
    function isPdfUrl(url) {
        if (/^blob:/i.test(url)) return blobs.get(url)?.type === "application/pdf";
        if (/^data:/i.test(url)) return /^data:application\/pdf[;,]/i.test(url);
        return /\.pdf(?:$|[?#])/i.test(url) && new URL(url, document.baseURI).origin === location.origin;
    }

    // WebKit's own print of a frame out of this file's reach (WebKitGTK's PDF
    // viewer, its print button): the PDF of the frame the person is in
    function viewerPrinted() {
        const frame = document.activeElement;
        const url = frame instanceof HTMLIFrameElement ? pdfUrlOf(frame) : null;
        if (url) pdfOf(url).then((pdf) => pdf && host.pdf(base64(pdf), titleOf(frame)));
    }

    window[KEY] = { adopt, recordObjectURLs, viewerPrinted };

    // A webview that shows no PDF in a frame (Android, WebKitGTK) drops the
    // frame's navigation to one: no load event, and a page that prints from
    // the frame's onload never prints. A frame given a PDF that has not
    // loaded a second later gets the load a browser fires, once: a real one
    // coming after it is kept from the page
    const loads = new WeakMap();
    const stoodIn = new WeakSet();
    function expectLoad(frame) {
        stoodIn.delete(frame);
        const url = frame.src;
        if (own.has(frame) || !(/^(blob|data):/i.test(url) || /\.pdf(?:$|[?#])/i.test(url))) return;
        const since = performance.now();
        pdfOf(url).then((pdf) => {
            if (!pdf) return;
            setTimeout(() => {
                if (!frame.isConnected || frame.src !== url || stoodIn.has(frame) || (loads.get(frame) ?? -1) >= since) return;
                stoodIn.add(frame);
                frame.dispatchEvent(new Event("load"));
            }, 1000);
        });
    }

    // A document of the page (the page's, a window.open() stand-in's). A frame
    // that loads: its print() is taken (reached without contentWindow:
    // window.frames, contentDocument.defaultView), and a PDF that asks to be
    // printed prints, as a browser's viewer does. A frame it is given may
    // need its load (expectLoad)
    function watch(doc) {
        doc.addEventListener(
            "load",
            (event) => {
                const frame = event.target;
                if (!(frame instanceof frame.ownerDocument.defaultView.HTMLIFrameElement) || own.has(frame)) return;
                if (event.isTrusted) {
                    if (stoodIn.delete(frame)) {
                        event.stopImmediatePropagation();
                        return;
                    }
                    loads.set(frame, performance.now());
                }
                const win = windowOf(frame);
                if (win) adopt(win, false);
                const url = pdfUrlOf(frame);
                if (url) printIfAsked(url, titleOf(frame));
            },
            true,
        );
        const isFrame = (node) => node.localName === "iframe";
        new MutationObserver((records) => {
            for (const record of records) {
                if (record.type === "attributes") {
                    if (isFrame(record.target)) expectLoad(record.target);
                    continue;
                }
                for (const node of record.addedNodes) {
                    if (isFrame(node)) expectLoad(node);
                    else node.querySelectorAll?.("iframe[src]").forEach(expectLoad);
                }
            }
        }).observe(doc, { subtree: true, childList: true, attributes: true, attributeFilter: ["src"] });
    }
    watch(document);

    // The URL of the PDF a frame shows, else null. A webview that shows no
    // PDF in a frame (Android) leaves it on about:blank: its src says which
    // A data: URL's frame has an origin of its own: no document, its src says
    function pdfUrlOf(frame) {
        let doc = null;
        try {
            doc = frame.contentDocument;
        } catch {}
        if (doc?.contentType === "application/pdf") return doc.URL;
        const src = frame.src;
        if ((!doc || doc.URL === "about:blank") && /^(blob|data|https?):/i.test(src)) return src;
        return null;
    }

    function titleOf(frame) {
        return frame?.title || document.title || "";
    }

    function printWindow(win) {
        let frame = null;
        let doc;
        try {
            frame = win.frameElement;
            doc = win.document;
        } catch {
            return;
        }
        const url = frame && pdfUrlOf(frame);
        if (url) {
            pdfOf(url).then((pdf) => {
                if (pdf) host.pdf(base64(pdf), titleOf(frame));
                else printDocument(win, doc, frame);
            });
            return;
        }
        printDocument(win, doc, frame);
    }

    // An HTML frame: its document as it is now (print() blocks in a browser,
    // the page may remove the frame once it returns), printed on its own
    function printDocument(win, doc, frame) {
        if (!host.document) {
            natives.get(win)?.call(win);
            return;
        }
        win.dispatchEvent(new Event("beforeprint"));
        const html = snapshot(doc);
        // an image or a text the browser shows has a title of its own making
        const title = (doc.contentType === "text/html" && doc.title) || titleOf(frame);
        win.dispatchEvent(new Event("afterprint"));
        inlineObjectURLs(html).then((html) => host.document(html, title));
    }

    // The document as HTML that loads on its own: no scripts, the styles as
    // the page has them now (rules added by script included), canvases as
    // images, form values in their attributes, relative URLs on the frame's
    function snapshot(doc) {
        const root = doc.documentElement.cloneNode(true);
        const originals = doc.documentElement.querySelectorAll("*");
        const copies = root.querySelectorAll("*");
        const changes = [];
        for (let i = 0; i < originals.length; i++) {
            const original = originals[i];
            const copy = copies[i];
            switch (original.localName) {
                case "script":
                case "noscript":
                case "base":
                    changes.push(() => copy.remove());
                    break;
                case "style":
                    if (original.sheet) {
                        const rules = rulesOf(original.sheet);
                        if (rules !== null) copy.textContent = rules;
                    }
                    break;
                case "link":
                    if (original.sheet && /\bstylesheet\b/i.test(original.rel)) {
                        const rules = rulesOf(original.sheet);
                        if (rules !== null) {
                            const style = doc.createElement("style");
                            if (original.media) style.media = original.media;
                            style.textContent = rules;
                            changes.push(() => copy.replaceWith(style));
                        }
                    }
                    break;
                case "canvas":
                    try {
                        const image = doc.createElement("img");
                        for (const attribute of original.attributes) image.setAttribute(attribute.name, attribute.value);
                        image.src = original.toDataURL();
                        changes.push(() => copy.replaceWith(image));
                    } catch {
                        // a canvas with another origin's image keeps its place
                    }
                    break;
                case "img":
                    if (original.currentSrc) {
                        copy.setAttribute("src", original.currentSrc);
                        copy.removeAttribute("srcset");
                    }
                    break;
                case "input":
                    if (original.type === "checkbox" || original.type === "radio") copy.toggleAttribute("checked", original.checked);
                    else if (original.type !== "file" && original.type !== "password") copy.setAttribute("value", original.value);
                    break;
                case "textarea":
                    copy.textContent = original.value;
                    break;
                case "option":
                    copy.toggleAttribute("selected", original.selected);
                    break;
            }
        }
        for (const change of changes) change();

        let head = root.querySelector("head");
        if (!head) {
            head = doc.createElement("head");
            root.prepend(head);
        }
        for (const sheet of doc.adoptedStyleSheets ?? []) {
            const rules = rulesOf(sheet);
            if (rules === null) continue;
            const style = doc.createElement("style");
            style.textContent = rules;
            head.append(style);
        }
        // the frame's URL, or the page's for a frame showing a blob: or data: URL
        const base = doc.createElement("base");
        base.href = /^(blob|data):/i.test(doc.baseURI) ? document.baseURI : doc.baseURI;
        head.prepend(base);
        const charset = doc.createElement("meta");
        charset.setAttribute("charset", "utf-8");
        head.prepend(charset);
        return (doc.doctype ? "<!DOCTYPE html>" : "") + root.outerHTML;
    }

    function rulesOf(sheet) {
        try {
            return Array.from(sheet.cssRules, (rule) => rule.cssText).join("\n");
        } catch {
            // another origin's stylesheet: the copy loads it again
            return null;
        }
    }

    // object URLs live in the page only: the document's own become data: URLs
    async function inlineObjectURLs(html) {
        const urls = new Set(html.match(/blob:[^"'()\s<>]+/g) ?? []);
        for (const url of urls) {
            const blob = await blobOf(url);
            if (!blob) continue;
            const dataUrl = await new Promise((resolve) => {
                const reader = new FileReader();
                reader.onload = () => resolve(reader.result);
                reader.onerror = () => resolve(null);
                reader.readAsDataURL(blob);
            });
            if (dataUrl) html = html.replaceAll(url, dataUrl);
        }
        return html;
    }

    async function blobOf(url) {
        if (blobs.has(url)) return blobs.get(url);
        try {
            return await (await fetch(url)).blob();
        } catch {
            return null;
        }
    }

    // the bytes of a URL when they are a PDF, else null
    async function pdfOf(url) {
        let bytes = null;
        try {
            if (/^data:/i.test(url)) {
                const comma = url.indexOf(",");
                const data = url.slice(comma + 1);
                bytes = /;base64$/i.test(url.slice(0, comma))
                    ? Uint8Array.from(atob(decodeURIComponent(data)), (c) => c.charCodeAt(0))
                    : new TextEncoder().encode(decodeURIComponent(data));
            } else if (/^blob:/i.test(url) || new URL(url, document.baseURI).origin === location.origin) {
                const blob = await blobOf(url);
                if (blob) bytes = new Uint8Array(await blob.arrayBuffer());
            }
        } catch {
            return null;
        }
        return bytes && latin1(bytes.subarray(0, 1024)).includes("%PDF-") ? bytes : null;
    }

    // A PDF that prints once it opens: its catalog's /OpenAction is the named
    // action Print (pdfmake, jsPDF), or its document JavaScript calls print()
    function asksToPrint(pdf) {
        const text = latin1(pdf);
        return (/\/OpenAction\b/.test(text) && /\/N\s*\/Print\b/.test(text)) || /\/JS\s*\(\s*(?:this\.)?print\s*\(/.test(text);
    }

    function printIfAsked(url, title) {
        pdfOf(url).then((pdf) => {
            if (pdf && asksToPrint(pdf)) host.pdf(base64(pdf), title);
        });
    }

    // window.open() of an empty window, or of a blob: or data: URL: the apps
    // open no window for those, the page gets a hidden frame in its place. A
    // document written in it prints with its print(), a PDF that asks to be
    // printed prints. Other URLs (a site, a sign-in page) open as before
    const open = window.open;
    window.open = function (url, target, features) {
        const href = url == null ? "" : String(url).trim();
        if (href === "" || href === "about:blank" || /^(blob|data):/i.test(href)) return openHidden(href);
        return open.apply(this, arguments);
    };

    function openHidden(url) {
        const frame = document.createElement("iframe");
        own.add(frame);
        frame.setAttribute("aria-hidden", "true");
        frame.tabIndex = -1;
        frame.style.cssText = "position:fixed;left:-10000px;top:0;width:800px;height:600px;border:0;visibility:hidden;pointer-events:none";
        document.documentElement.append(frame);
        const win = windowOf(frame);
        watch(win.document);

        const go = (url) => {
            const href = new URL(String(url), document.baseURI).href;
            pdfOf(href).then((pdf) => {
                if (!pdf) frame.src = href;
                else if (asksToPrint(pdf)) host.pdf(base64(pdf), "");
            });
        };
        const location = {
            get href() {
                return win.location.href;
            },
            set href(url) {
                go(url);
            },
            assign: go,
            replace: go,
            reload() {},
            toString() {
                return win.location.href;
            },
        };
        const opened = new Proxy(win, {
            get(target, key) {
                switch (key) {
                    case "location":
                        return location;
                    case "print":
                        return () => printWindow(win);
                    case "close":
                        return () => setTimeout(() => frame.remove(), 1000);
                    case "closed":
                        return !frame.isConnected;
                    case "window":
                    case "self":
                        return opened;
                    case "opener":
                        return window;
                }
                const value = Reflect.get(target, key);
                return typeof value === "function" ? value.bind(target) : value;
            },
            set(target, key, value) {
                if (key === "location") go(value);
                else Reflect.set(target, key, value);
                return true;
            },
        });
        if (url) go(url);
        return opened;
    }

    function latin1(bytes) {
        let text = "";
        for (let i = 0; i < bytes.length; i += 0x8000) text += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
        return text;
    }

    function base64(bytes) {
        return btoa(latin1(bytes));
    }
}
