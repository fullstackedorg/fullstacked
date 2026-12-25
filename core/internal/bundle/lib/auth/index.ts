const defaultWindowFeatures = () => {
    const width = 500;
    const height = 600;
    const left = window.screenX + (window.innerWidth - width) / 2;
    const top = window.screenY + (window.innerHeight - height) / 2;
    return `width=${width},height=${height},left=${left},top=${top}`;
};

/** Ends the sign-in still waiting for its page, if any. */
let cancelPending: (() => void) | null = null;

/** Whether a frame of this page posted the message: never a sign-in's answer. */
const isFromFrame = (event: MessageEvent) => {
    const source = event.source as Window | null;
    return !!source && source !== window && source.parent === window;
};

/**
 * Opens `url` for the user to sign in, and resolves with what its page answers. One sign-in waits
 * at a time: the next call rejects the one before, whose page may never answer (a closed browser
 * tab tells the app nothing).
 */
export function authenticate(
    url: string,
    opts?: {
        windowFeatures?: string;
    }
): Promise<any> {
    const urlObj = new URL(url);
    urlObj.searchParams.append("auth", "1");
    url = urlObj.toString();

    cancelPending?.();

    const authWin = window.open(
        url,
        undefined,
        opts?.windowFeatures ?? defaultWindowFeatures()
    );

    return new Promise<string>((resolve, reject) => {
        let timer: any = null;

        const done = () => {
            if (timer) clearInterval(timer);
            window.removeEventListener("message", onmessage);
            cancelPending = null;
        };
        const cancel = () => {
            done();
            reject(new Error("Authentication cancelled"));
        };

        if (!globalThis.fullstacked && authWin) {
            timer = setInterval(() => {
                try {
                    if (authWin.closed) cancel();
                } catch {}
            }, 500);
        }

        const onmessage = (event: MessageEvent) => {
            if (isFromFrame(event)) return;
            done();
            if (event.data instanceof Error) {
                reject(event.data);
            } else {
                resolve(event.data);
            }
        };

        window.addEventListener("message", onmessage);
        cancelPending = cancel;
    });
}

const auth = {
    authenticate
};

export default auth;
