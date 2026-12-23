import { gray, readLine, terminalOf } from "../agent/terminal.ts";
import { setCredentials } from "./index.ts";

// A git host that asks who the CLI is: the core gives it what was saved, else
// the person at the terminal is asked, like git does. An agent has no
// terminal: it works with what a person saved before.

const refused = (e: any) =>
    /authentication required|authorization failed/i.test(e?.message ?? "");

/** Runs `operation`, and once more with an answer if `url`'s host refuses it. */
export async function signedIn<T>(
    url: string,
    operation: () => Promise<T>
): Promise<T> {
    try {
        return await operation();
    } catch (e) {
        const host = hostOf(url);
        if (!refused(e) || !host) throw e;

        const answer = await ask(host);
        if (!answer) {
            throw new Error(
                `${host} asks for a sign-in: run this command once in a terminal, it saves the answer`
            );
        }
        await setCredentials(host, answer.username, answer.password);
        try {
            const result = await operation();
            if (await confirm(`Save it for ${host}, for your agents too?`)) {
                await setCredentials(
                    host,
                    answer.username,
                    answer.password,
                    true
                );
            }
            return result;
        } catch (e) {
            await setCredentials(host, "", "");
            throw refused(e) ? new Error(`${host} refused this sign-in`) : e;
        }
    }
}

function hostOf(url: string) {
    try {
        return new URL(url).host;
    } catch {
        return null;
    }
}

async function ask(host: string) {
    const terminal = terminalOf();
    if (!terminal.interactive) return null;
    try {
        terminal.write(
            gray(`${host} asks who you are. A password is often a token.\n`)
        );
        const username = await readLine(terminal, `Username for ${host}: `);
        if (!username) return null;
        const password = await readLine(terminal, "Password: ", {
            hidden: true
        });
        return password ? { username, password } : null;
    } finally {
        terminal.release();
    }
}

async function confirm(question: string) {
    const terminal = terminalOf();
    if (!terminal.interactive) return false;
    try {
        const answer = await readLine(terminal, `${question} [Y/n] `);
        return typeof answer === "string" && !/^n/i.test(answer.trim());
    } finally {
        terminal.release();
    }
}
