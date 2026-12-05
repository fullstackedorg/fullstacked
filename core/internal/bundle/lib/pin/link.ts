// fullstacked://open/<project>?<params> and fullstacked://run/<project>?…,
// the links a pin opens. Same rules as
// ParseOpenLink in the core (core/internal/pins/link.go), with no bridge
// call: the shell and the cloud client read links with it before deciding
// anything.

// open: build the project and run it (`fullstacked -l <link> <project>`);
// run: run what is built already (`run -l <link> <project>`), for a release
// that ships no sources
export type OpenLinkAction = "open" | "run";

export type OpenLink = {
    action: OpenLinkAction;
    // the project's directory, relative to the projects root: "demo",
    // "cloud/workspace/demo"
    project: string;
    // the query, without its "?"
    query: string;
};

/**
 * Reads `fullstacked://open/<project>?<params>`, also written
 * `fullstacked:///open/…`, and the same with `run/`. Returns null for any other link, and for a
 * project that climbs out of the projects root (`..`), an absolute path, a
 * drive or backslashes.
 */
export function parseOpenLink(link: string): OpenLink | null {
    let rest = link;
    if (rest.startsWith("fullstacked://")) {
        rest = rest.slice("fullstacked://".length);
    } else if (rest.startsWith("fullstacked:")) {
        rest = rest.slice("fullstacked:".length);
    } else {
        return null;
    }
    if (rest.startsWith("/")) rest = rest.slice(1);
    const action = (["open", "run"] as const).find((a) =>
        rest.startsWith(a + "/")
    );
    if (!action) return null;
    rest = rest.slice(action.length + 1);

    const hash = rest.indexOf("#");
    if (hash >= 0) rest = rest.slice(0, hash);
    let query = "";
    const q = rest.indexOf("?");
    if (q >= 0) {
        query = rest.slice(q + 1);
        rest = rest.slice(0, q);
    }

    let project: string;
    try {
        project = decodeURIComponent(rest);
    } catch {
        return null;
    }
    const cleaned = cleanProject(project);
    return cleaned === null ? null : { action, project: cleaned, query };
}

/** A project directory relative to the projects root, cleaned, or null. */
export function cleanProject(project: string): string | null {
    if (
        !project ||
        /[\\\0]/.test(project) ||
        project.startsWith("/") ||
        /^[a-zA-Z]:/.test(project)
    ) {
        return null;
    }
    const segments: string[] = [];
    for (const segment of project.split("/")) {
        if (segment === "..") return null;
        if (segment === "" || segment === ".") continue;
        segments.push(segment);
    }
    return segments.length ? segments.join("/") : null;
}

/** The link of `project`, with `query` (no "?"), for `action`. */
export function linkFor(
    project: string,
    query = "",
    action: OpenLinkAction = "open"
): string {
    const encoded = project.split("/").map(encodeURIComponent).join("/");
    return `fullstacked:///${action}/${encoded}${query ? `?${query}` : ""}`;
}
