# bundle

```ts
import bundle from "fullstacked/bundle";
// or: import { bundle, bundleFile, prepare, esbuildVersion } from "fullstacked/bundle";
```

Bundles TypeScript and JavaScript with [esbuild](https://esbuild.github.io), which runs inside the Go core, so no Node or npm is needed on the device. This is what the CLI and the app run before opening a project. [Project structure](../project-structure.md) explains what goes in and what comes out.

## bundle

```ts
bundle(entryPoint?: string, opts?: { production?: boolean }): Promise<EsbuildResult>
```

Builds a **project**. `entryPoint` is a directory (default `"."`) or a file. For a directory, the entry is the first of `index.tsx`, `index.ts`, `index.jsx` and `index.js` that exists.

It writes to `out/`, next to the entry:

| Output                      | From                                                                                                                                         |
| --------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| `out/index.ts.js`           | The bundle (named after the entry: `index.tsx.js`, `index.js.js`, …)                                                                         |
| `out/index.ts.css`          | All CSS imported from JavaScript, in import order                                                                                            |
| `out/<name>-<hash>.png`     | Images imported from JavaScript (`.png`, `.jpg`, `.jpeg`, `.gif`, `.svg`). The import's value is the file's URL.                             |
| `out/*.css` and other files | Outputs of [build plugins](plugin.md#build-plugins)                                                                                          |
| `out/index.html`            | Generated: a viewport meta, one `<link rel="stylesheet">` per CSS output in the head, one `<script type="module">` per JS output in the body |

On a successful build, `out/` is **deleted and recreated**. Don't keep files there. If the build fails, the previous `out/` is left untouched.

Build plugins registered in the calling context run as part of the build (see [plugin](plugin.md#build-plugins)).

## prepare

```ts
prepare(entryPoint?: string): Promise<EsbuildResult>
```

_Experimental._ Prepares a project to run in [transform mode](../architecture.md#transform-mode) ([`run({ mode: "transform" })`](run.md#mode)), instead of bundling it: scans it from its entry point, pre-bundles its npm dependencies (cached in `node_modules/.fullstacked/deps`, built again when the lockfile, the imports or the core change), runs the build plugins registered in the calling context and transforms its modules. Nothing is written to `out/`.

`entryPoint` is a directory or a file, as for `bundle`. The result's `Errors` and `Warnings` are the ones a bundle of the project would report; `OutputFiles` is empty.

## bundleFile

```ts
bundleFile(entryPoint: string, opts?: { inMemory?: boolean; contents?: string }): Promise<EsbuildResult>
```

Builds **one file** into `<file>.js` next to it (`worker.ts` → `worker.ts.js`). There is no `out/`, no `index.html`, no image loaders and no build plugins. Use it for [workers](../project-structure.md#workers) and plugins. `OutputFiles` are relative to the current working directory.

With `inMemory`, nothing is written: the bundle is served once at the path in `OutputFiles` (`<file>.fullstacked-<id>.js`, next to the file), for an `import()` of it. This is how `fullstacked <script>` runs scripts. `contents` is then the file's text: the file doesn't have to exist, only its name and its folder count, for what it imports.

## What a build reads

A build reads the files of the calling context's root, as [`fs`](../node/system.md#the-project-sandbox) does: an import that leads above it (`../other-project/data.json`) is an error, `it is outside of the project`. Two things above the project are part of it:

- **Packages**, in the `node_modules` of the folders above, where an npm workspace hoists them.
- **Linked packages**: a link in a `node_modules` folder, made by `npm link` or by a workspace, to a folder with a `package.json`. Any other [link that leads outside](../node/system.md#links) is an error.

The [CLI](../cli.md) itself (`fullstacked ./app`, a `--file` script) reads above the folder it runs in, so a monorepo's projects can share sources. A project it runs doesn't, when it calls `bundle` or `bundleFile`.

The outputs stay in the project too: one that a build plugin names outside of it (`../../file`) is an error.

## esbuildVersion

```ts
esbuildVersion(): Promise<string>
```

The version of esbuild compiled into the core, for example `v0.28.2`.

## Result

```ts
type EsbuildResult = {
    OutputFiles: string[]; // paths of the written files, relative to the project root
    Errors: Message[];
    Warnings: Message[];
};

type Message = {
    ID?: string;
    PluginName?: string;
    Text?: string;
    Location?: {
        File: string;
        Namespace: string;
        Line: number;
        Column: number;
        Length: number;
        LineText: string;
        Suggestion: string;
    };
    Notes?: { Text: string; Location?: Message["Location"] }[];
    Detail?: unknown;
};
```

**A failed build doesn't reject.** Check `Errors`:

```ts
const result = await bundle.bundle("/my-app");
if (result.Errors.length) {
    for (const e of result.Errors) {
        console.error(`${e.Location?.File}:${e.Location?.Line}: ${e.Text}`);
    }
}
```

Errors from before esbuild runs come back the same way, with only `Text` set: `entry point not found`, `no entry point found in directory: …`, `failed to read file: …`, or a misconfigured plugin.

## Build options

The core runs esbuild with:

| Option                | Value                                                                                                  |
| --------------------- | ------------------------------------------------------------------------------------------------------ |
| `bundle`              | `true`                                                                                                 |
| `format`              | `esm`                                                                                                  |
| `platform`            | esbuild's default, `browser`, so package `browser` fields are honored                                  |
| `sourcemap`           | none                                                                                                   |
| `minify`, `define`    | not set, unless `production` (below). esbuild then defines `process.env.NODE_ENV` as `"development"`   |
| `target`, `splitting` | not set                                                                                                |
| `jsx`                 | esbuild's default, classic `React.createElement`, unless the project's `tsconfig.json` says otherwise  |
| `tsconfig`            | Found by esbuild from the entry's directory (`paths`, `jsx`, `jsxImportSource`, …)                     |
| loaders               | by extension: `.ts`, `.tsx`, `.jsx`, `.js`, `.json`, `.css`, plus the image file loaders in `bundle()` |

With `{ production: true }`, which `fullstacked --build` passes, the core also sets `define: { "process.env.NODE_ENV": "\"production\"" }` and minifies whitespace, identifiers and syntax. React and React DOM then take their production build: a React app's bundle is about a third of its development size, without React's development warnings. `bundleFile()` and `fullstacked` without `--build` keep the development build.

Every entry gets `import "fullstacked";` prepended, which installs the bridge and the [globals](../node/index.md#globals) before your code runs.

These options aren't configurable. A project that needs a different esbuild setup can bundle in a build step of its own and commit the output (see [Prebuilt projects](../project-structure.md#prebuilt-projects)).

## Removed

`builderTailwindCSS()` and the core's Sass builder were removed. Calling the function only logs a warning. Use the [`@fullstacked/tailwindcss` and `@fullstacked/sass` build plugins](plugin.md#official-build-plugins).
