# Reproducible builds

The six npm packages with the prebuilt core, `@fullstacked/<platform>-<arch>`, are reproducible: the same commit, built with the same tools, gives the same bytes in any folder. You can check that a published package was built from the source on GitHub and nothing else.

## What makes them reproducible

- **The core** (`fullstacked.so`, `fullstacked.dll`) is built with `-trimpath` (no local paths), `-buildvcs=false` (no git status: `process/version.json` already holds the commit) and `-ldflags="-s -w -buildid="` (no symbol table, debug info or build id). See `core/build/Makefile` and `core/build/windows.bat`.
- **The Node.js binding** (`binding.node`) is linked on macOS with `-Wl,-S`, so it has no debug map with the build folder's paths. See `platform/node/build.ts`.
- **The version** in `core/internal/bundle/lib/process/version.json` comes from git: the version in `package.json`, the branch, the build number (the branch's commit count) and the commit hash. It has no date.
- **Each package's README** lists the commit, the branch and the tools that built it: Go, Node.js and the C compiler (Xcode on macOS, GCC on Linux, llvm-mingw on Windows).

The macOS packages were checked by building one commit in two folders: the core and the binding came out identical for arm64 and x64. Linux and Windows builds use the same flags.

## Verify a published package

You need the tools named in the package's README, at the same versions.

**1. Get the published package** and read its README.

```bash
npm pack @fullstacked/darwin-arm64@1.0.2-1948
```

```bash
mkdir published && tar -xzf fullstacked-darwin-arm64-1.0.2-1948.tgz -C published --strip-components 1
```

**2. Clone the commit on the same branch.** The branch and the build number are part of the build, so check the commit out under the branch named in the README, with the full history.

```bash
git clone https://github.com/fullstackedorg/fullstacked.git
```

```bash
cd fullstacked
```

```bash
git checkout -B main <commit>
```

Then initialize the submodules as in [Building from source](building.md).

**3. Build with the README's Go version.** `GOTOOLCHAIN` makes Go use that exact version, downloading it if needed.

```bash
npm ci
```

```bash
GOTOOLCHAIN=go1.26.0 npm run build
```

```bash
npm run build -w platform/node
```

The package is now in `platform/@fullstacked/<platform>-<arch>`, for the machine's own architecture. On a Mac, the other architecture builds too, for example x64 on Apple silicon:

```bash
(cd core/build && GOTOOLCHAIN=go1.26.0 make darwin-x64-shared)
```

```bash
node platform/node/build.ts --arch x64
```

**4. Compare.**

```bash
node platform/node/verify-binary.ts ../published platform/@fullstacked/darwin-arm64
```

It prints `same` or `DIFFERENT` for each file and exits with 1 if any file differs. The README also differs if a tool version doesn't match.

## Signed macOS binaries

Releases sign the macOS core and binding with a Developer ID when the build machine has one (`platform/node/build.ts`). Builds without one, such as a contributor's or yours, aren't signed. `verify-binary.ts` removes the signature from both files before comparing. It also zeroes the size of the `__LINKEDIT` segment, the one field that removing a signature leaves different. Every other byte must match.
