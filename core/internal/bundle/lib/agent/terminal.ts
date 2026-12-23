import { process } from "../process/index.ts";

// The terminal `fullstacked agent` talks to its user in: the apps' shell, or
// the CLI's stdin and stdout. Both write text and hand over what is typed.

export interface Terminal {
    /** Text with \n line ends. A line being typed stays below it. */
    write(text: string): void;
    /** A person is there to type; otherwise lines are read from a pipe. */
    interactive: boolean;
    columns(): number;
    /** Takes the keyboard, until `release`. */
    capture(handler: (data: string) => void): void;
    release(): void;
    /** The next line of a pipe, null at its end. */
    nextLine(): Promise<string | null>;
    /** The line being typed, hidden while something is written over it. */
    editor?: { hide(): void; show(): void };
}

const ANSI = /\x1b\[[0-9;]*m/g;

/** The terminal of a command's `stdio` (see execute): a shell, or Node's. */
export function terminalOf(stdio?: any[]): Terminal {
    const shell = stdio?.[0];
    if (typeof shell?.captureInput === "function") return shellTerminal(shell);
    return processTerminal();
}

// writes around the line being typed
function writer(terminal: Terminal, write: (text: string) => void) {
    return (text: string) => {
        if (!text) return;
        const { editor } = terminal;
        editor?.hide();
        write(editor && !text.endsWith("\n") ? text + "\n" : text);
        editor?.show();
    };
}

function shellTerminal(shell: any): Terminal {
    const terminal: Terminal = {
        write: () => {},
        interactive: true,
        columns: () => shell.columns || 80,
        capture: (handler) => shell.captureInput(handler),
        release: () => shell.releaseInput(),
        nextLine: async () => null
    };
    terminal.write = writer(terminal, (text) =>
        shell.write(text.replace(/\r?\n/g, "\r\n"))
    );
    return terminal;
}

function processTerminal(): Terminal {
    const stdin = process.stdin as any;
    const stdout = process.stdout as any;
    const interactive = !!(stdin.isTTY && stdout.isTTY);
    const colors = !!stdout.isTTY && !process.env.NO_COLOR;

    let handler: ((data: string) => void) | null = null;
    const onData = (data: any) => handler?.(data.toString());

    const terminal: Terminal = {
        write: () => {},
        interactive,
        columns: () => stdout.columns || 80,
        capture(next) {
            if (!handler) {
                stdin.setEncoding("utf8");
                stdin.setRawMode?.(true);
                stdin.on("data", onData);
                stdin.resume();
            }
            handler = next;
        },
        release() {
            if (!interactive) stdin.pause();
            if (!handler) return;
            handler = null;
            stdin.off("data", onData);
            stdin.setRawMode?.(false);
            // paused, it doesn't keep the CLI running
            stdin.pause();
        },
        nextLine: lineReader(stdin)
    };
    terminal.write = writer(terminal, (text) =>
        stdout.write(colors ? text : text.replace(ANSI, ""))
    );
    return terminal;
}

function lineReader(stdin: any) {
    let buffered = "";
    let ended = false;
    let started = false;
    let wake: () => void = () => {};

    return async (): Promise<string | null> => {
        if (!started) {
            started = true;
            stdin.setEncoding("utf8");
            stdin.on("data", (chunk: string) => {
                buffered += chunk;
                wake();
            });
            stdin.on("end", () => {
                ended = true;
                wake();
            });
        }
        while (true) {
            const end = buffered.indexOf("\n");
            if (end !== -1) {
                const line = buffered.slice(0, end).replace(/\r$/, "");
                buffered = buffered.slice(end + 1);
                return line;
            }
            if (ended) {
                const rest = buffered;
                buffered = "";
                return rest || null;
            }
            stdin.resume();
            await new Promise<void>((resolve) => (wake = resolve));
        }
    };
}

// an escape sequence, a control character, or text
const KEYS =
    /\x1b\[[0-9;?]*[ -/]*[@-~]|\x1bO[A-Z]|[\x00-\x1f\x7f]|[^\x00-\x1f\x7f]+/g;
const CTRL_C = "\x03";
const CTRL_D = "\x04";

export type LineOptions = {
    /** what is typed already */
    initial?: string;
    /** earlier lines, for the up and down arrows */
    history?: string[];
    /** stops reading: resolves undefined, `onAbort` gets what was typed */
    signal?: AbortSignal;
    onAbort?: (typed: string) => void;
    /** a password: nothing is shown as it is typed */
    hidden?: boolean;
};

/**
 * Reads a line, edited in place. Null on Ctrl+C, or Ctrl+D on an empty line
 * (the end of a pipe); undefined once aborted. A paste of several lines is
 * one line with \n in it.
 */
export function readLine(
    terminal: Terminal,
    prompt = "",
    options: LineOptions = {}
): Promise<string | null | undefined> {
    const { signal, history = [], onAbort } = options;
    if (signal?.aborted) return Promise.resolve(undefined);
    if (!terminal.interactive) return terminal.nextLine();

    return new Promise((resolve) => {
        let chars = Array.from(options.initial ?? "");
        let cursor = chars.length;
        let recalled = history.length;
        let draft = "";
        // the row of the cursor below the first one, as drawn
        let row = 0;

        const erase = () => {
            const up = row > 0 ? `\x1b[${row}A` : "";
            row = 0;
            return `${up}\r\x1b[J`;
        };
        const draw = () => {
            const columns = terminal.columns();
            const shown = options.hidden ? [] : chars;
            const end = position(prompt + shown.join(""), columns);
            const at = position(
                prompt + shown.slice(0, cursor).join(""),
                columns
            );
            let out = erase() + prompt + shown.join("");
            // at the last column a terminal waits to wrap: it does now
            if (end.column === 0 && end.wrapped) out += " \r";
            if (end.row > at.row) out += `\x1b[${end.row - at.row}A`;
            out += "\r" + (at.column > 0 ? `\x1b[${at.column}C` : "");
            row = at.row;
            return out;
        };
        const render = (out: () => string) => {
            terminal.editor = undefined;
            terminal.write(out());
            terminal.editor = editor;
        };
        const editor = {
            hide: () => render(erase),
            show: () => render(draw)
        };

        const finish = (
            result: string | null | undefined,
            shown: () => string
        ) => {
            cursor = chars.length;
            render(shown);
            terminal.editor = undefined;
            terminal.release();
            signal?.removeEventListener("abort", abort);
            resolve(result);
        };
        const abort = () => {
            onAbort?.(chars.join(""));
            finish(undefined, erase);
        };
        signal?.addEventListener("abort", abort);

        const recall = (by: number) => {
            const next = recalled + by;
            if (next < 0 || next > history.length) return;
            if (recalled === history.length) draft = chars.join("");
            recalled = next;
            chars = Array.from(history[next] ?? draft);
            cursor = chars.length;
        };
        const insert = (text: string) => {
            const added = Array.from(text);
            chars.splice(cursor, 0, ...added);
            cursor += added.length;
        };
        const keys: Record<string, () => void> = {
            "\x1b[D": () => (cursor = Math.max(0, cursor - 1)),
            "\x1b[C": () => (cursor = Math.min(chars.length, cursor + 1)),
            "\x1b[A": () => recall(-1),
            "\x1b[B": () => recall(1),
            "\x1b[H": () => (cursor = 0),
            "\x1b[F": () => (cursor = chars.length),
            "\x01": () => (cursor = 0),
            "\x05": () => (cursor = chars.length),
            "\x15": () => {
                chars.splice(0, cursor);
                cursor = 0;
            },
            "\x7f": () => {
                if (cursor > 0) chars.splice(--cursor, 1);
            },
            "\x1b[3~": () => chars.splice(cursor, 1)
        };
        keys["\b"] = keys["\x7f"];

        keys["\t"] = () => insert("    ");

        terminal.capture((data) => {
            // several keys can come at once: typed fast, or pasted
            const typed = data.replace(/\r\n?/g, "\n").match(KEYS) ?? [];
            for (const [i, key] of typed.entries()) {
                if (key === CTRL_C) {
                    return finish(null, () => draw() + "^C\n");
                }
                if (key === CTRL_D && chars.length === 0) {
                    return finish(null, () => draw() + "\n");
                }
                if (key === "\n" && i === typed.length - 1) {
                    return finish(chars.join(""), () => draw() + "\n");
                }
                if (keys[key]) keys[key]();
                else if (key === "\n" || !/^[\x00-\x1f\x7f]/.test(key)) {
                    insert(key);
                }
            }
            render(draw);
        });
        render(draw);
    });
}

// characters shown on two columns: East Asian wide ones and emoji
const WIDE =
    /[\u1100-\u115f\u2e80-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe6f\uff00-\uff60\uffe0-\uffe6\u{1f300}-\u{1faff}\u{20000}-\u{3fffd}]/u;

/** Where the cursor is after text, written from the first column. */
export function position(text: string, columns: number) {
    let row = 0;
    let column = 0;
    let wrapped = false;
    for (const char of text.replace(ANSI, "")) {
        if (char === "\n") {
            row++;
            column = 0;
            wrapped = false;
            continue;
        }
        const width = WIDE.test(char) ? 2 : 1;
        if (column + width > columns) {
            row++;
            column = 0;
        }
        column += width;
        wrapped = column === columns;
        if (wrapped) {
            row++;
            column = 0;
        }
    }
    return { row, column, wrapped };
}

export type Choice = {
    label: string;
    hint?: string;
};

/**
 * One of a list, picked with the arrows or its number, then Enter: its
 * index. Null on Ctrl+C and without anyone to ask; undefined once aborted.
 */
export function choose(
    terminal: Terminal,
    choices: Choice[],
    options: { signal?: AbortSignal; selected?: number } = {}
): Promise<number | null | undefined> {
    const { signal } = options;
    if (signal?.aborted) return Promise.resolve(undefined);
    if (!terminal.interactive || choices.length === 0) {
        return Promise.resolve(null);
    }

    return new Promise((resolve) => {
        let selected = Math.max(0, options.selected ?? 0);
        // each choice on one row, for the redraw to count them
        const row = (choice: Choice, i: number) => {
            const room = terminal.columns() - 3;
            const label = cut(choice.label, room);
            const hint = choice.hint
                ? cut("  " + choice.hint, room - label.length)
                : "";
            const pointer = i === selected ? "\x1b[36m›\x1b[0m" : " ";
            return `\x1b[2K\r${pointer} ${label}\x1b[90m${hint}\x1b[0m\n`;
        };
        const draw = () => choices.map(row).join("");
        const erase = () => `\x1b[${choices.length}A\r\x1b[J`;
        const editor = {
            hide: () => render(erase),
            show: () => render(draw)
        };
        const render = (out: () => string) => {
            terminal.editor = undefined;
            terminal.write(out());
            terminal.editor = editor;
        };
        const finish = (result: number | null | undefined, shown: string) => {
            render(() => erase() + shown);
            terminal.editor = undefined;
            terminal.release();
            signal?.removeEventListener("abort", abort);
            resolve(result);
        };
        const abort = () => finish(undefined, "");
        signal?.addEventListener("abort", abort);

        render(draw);
        terminal.capture((data) => {
            const count = choices.length;
            if (data === CTRL_C) return finish(null, "");
            if (data === "\r" || data === "\n") {
                return finish(selected, `  ${choices[selected].label}\n`);
            }
            if (data === "\x1b[A") selected = (selected + count - 1) % count;
            if (data === "\x1b[B") selected = (selected + 1) % count;
            const n = /^[1-9]$/.test(data) ? Number(data) : 0;
            if (n >= 1 && n <= count) selected = n - 1;
            render(() => erase() + draw());
        });
    });
}

function cut(text: string, length: number) {
    if (length <= 0) return "";
    return text.length > length ? text.slice(0, length - 1) + "…" : text;
}

const color = (code: number) => (text: string) => `\x1b[${code}m${text}\x1b[0m`;
export const red = color(31);
export const green = color(32);
export const yellow = color(33);
export const cyan = color(36);
export const gray = color(90);
