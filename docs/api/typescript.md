# typescript

```ts
import typescript from "fullstacked/typescript";
```

TypeScript's compiler, compiled into the core: type-check or compile a project on any device, with nothing to install. It is what [`fullstacked tsc`](../cli.md#type-checking-fullstacked-tsc) runs.

tsc has the types of `fullstacked/*`, those of the runtime it runs in: a project imports them without installing `fullstacked`, and one that did gets the runtime's.

`import ts from "typescript"` is still npm's `typescript` package: the module is only reached as `fullstacked/typescript`.

## tsc

```ts
tsc(args?: string[], options?: {
    cwd?: string;                      // where tsc runs; default: the current directory
    onOutput?: (text: string) => void; // what tsc prints, as it prints it
    columns?: number;                  // a terminal's width: output with colors
    signal?: AbortSignal;              // stops tsc, the way to end --watch
}): Promise<{ status: number; output: string }>
```

Runs `tsc` with its own [options](https://www.typescriptlang.org/docs/handbook/compiler-options.html). `status` is tsc's exit status, 0 when there are no errors, or 130 once stopped by `signal`. `output` is all it printed.

```ts
const { status, output } = await typescript.tsc(["--noEmit"], {
    cwd: "/my-app"
});
if (status !== 0) console.log(output);
```

A path that starts with `/` is a path of the project, [as in `fs`](../node/system.md#the-project-sandbox). tsc reads and writes only in the project's folder. `--pprofDir` and the TypeScript plugins that start a program are refused.

## version

```ts
version(): Promise<string> // "7.1.2"
```
