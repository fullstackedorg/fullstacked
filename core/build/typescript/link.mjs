// Puts FullStacked's bridge into the TypeScript submodule so the core can build
// with TypeScript's compiler in it (CLI2-9).
//
// TypeScript's Go code is in internal packages, which only its own module may
// import, so the Go files here are copied to
// core/typescript/tsc/cmd/fullstacked.
// Run it before any Go build or test of the core:
//
//     node core/build/typescript/link.mjs
//
// The Makefile and windows.bat run it. It is idempotent, and does nothing when
// the submodule is not checked out (git submodule update --init core/typescript).

import fs from "node:fs";
import path from "node:path";
import url from "node:url";

const here = path.dirname(url.fileURLToPath(import.meta.url));
const tsc = path.resolve(here, "..", "..", "typescript", "tsc");

// Small fixes to TypeScript's sources, each still needed by the release the
// submodule is on. A fix whose text is gone fails the build, so a TypeScript
// update shows which ones to drop or rewrite.
const patches = [
    {
        // tsc finds out at startup if the file system is case sensitive by
        // looking for its own executable with the case swapped, and panics on
        // any error but "not found". In an iOS app that runs while the core
        // loads; iOS file systems are case-insensitive, like Windows'.
        file: ["internal", "vfs", "osvfs", "os.go"],
        from: `if runtime.GOOS == "windows" {\n\t\treturn tspath.CaseInsensitive`,
        to: `if runtime.GOOS == "windows" || runtime.GOOS == "ios" {\n\t\treturn tspath.CaseInsensitive`
    },
    // The file watcher calls FSEvents and CoreFoundation's string normalization,
    // macOS only. Go's darwin build tag also matches iOS, where FSEvents
    // doesn't exist (the app would not link): on iOS, tsc uses kqueue and the
    // generic path code instead.
    ...[
        "fsevents_darwin.go",
        "fsevents_darwin_ffi.go",
        "fsevents_darwin_ffi.s",
        "canonicalize_darwin.go"
    ].map((name) => ({
        file: ["internal", "fswatch", name],
        from: "//go:build darwin && (amd64 || arm64)\n",
        to: "//go:build darwin && !ios && (amd64 || arm64)\n"
    })),
    ...["amd64", "arm64"].map((arch) => ({
        file: ["internal", "fswatch", `fsevents_darwin_ffi_${arch}.s`],
        from: `//go:build darwin && ${arch}\n`,
        to: `//go:build darwin && !ios && ${arch}\n`
    })),
    {
        file: ["internal", "fswatch", "canonicalize_other.go"],
        from: "//go:build !(darwin && (amd64 || arm64))\n",
        to: "//go:build !(darwin && !ios && (amd64 || arm64))\n"
    },
    // --watch would watch the folders of the packages the core provides
    // (modules.go), which are not on the disk, and stop.
    {
        file: ["internal", "execute", "watchmanager", "watchmanager.go"],
        from: "\t\tfor !wm.dirExists(watchDir) {\n",
        to: "\t\tfor !wm.dirExists(watchDir) || !onDisk(watchDir) {\n"
    },
    {
        file: ["internal", "execute", "watchmanager", "watchmanager.go"],
        from: "\nfunc (wm *WatchManager) ResolveDesiredDirs(",
        to: `
func onDisk(dir tspath.RootedDirectoryPath) bool {
	_, err := os.Stat(dir.AsString())
	return err == nil
}

func (wm *WatchManager) ResolveDesiredDirs(`
    },
    {
        file: ["internal", "execute", "watchmanager", "watchmanager.go"],
        from: '\t"io"\n\t"sync"\n',
        to: '\t"io"\n\t"os"\n\t"sync"\n'
    }
];

function link() {
    for (const patch of patches) {
        const file = path.join(tsc, ...patch.file);
        const contents = fs.readFileSync(file, "utf8");
        if (contents.includes(patch.to)) continue;
        if (!contents.includes(patch.from)) {
            throw new Error(
                `TypeScript patch no longer applies to ${file}:\n${patch.from}`
            );
        }
        fs.writeFileSync(file, contents.replace(patch.from, patch.to));
    }

    const outDir = path.join(tsc, "cmd", "fullstacked");
    fs.mkdirSync(outDir, { recursive: true });
    for (const name of [
        "fullstacked.go",
        "files.go",
        "modules.go",
        "watch.go"
    ]) {
        const source = fs.readFileSync(path.join(here, name));
        const out = path.join(outDir, name);
        if (!fs.existsSync(out) || !source.equals(fs.readFileSync(out))) {
            fs.writeFileSync(out, source);
        }
    }
}

if (fs.existsSync(path.join(tsc, "go.mod"))) {
    link();
} else {
    console.error(
        "core/typescript is not checked out: git submodule update --init core/typescript"
    );
    process.exit(1);
}
