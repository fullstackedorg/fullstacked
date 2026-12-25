# config

```ts
import config from "fullstacked/config";
```

Per-project key/value settings, as strings. They are stored in the project's git directory, so they stay on the device: they aren't committed or pushed, and they survive a `git reset --hard` or a re-clone over the same directory.

| Function                               | Returns                                                                             |
| -------------------------------------- | ----------------------------------------------------------------------------------- |
| `get(key)`                             | `Promise<string \| undefined>`                                                      |
| `set(key, value)`                      | `Promise<void>`. `value` must be a string, otherwise it rejects with a `TypeError`. |
| `list()`                               | `Promise<Record<string, string>>`                                                   |
| `del(key)` (also exported as `delete`) | `Promise<void>`                                                                     |

`getConfig`, `setConfig`, `listConfig` and `deleteConfig` are aliases.

```ts
await config.set("theme", "dark");
const theme = await config.get("theme"); // "dark"
```

## Storage

The settings are a flat JSON object in `<project root>/.git/config.json`. When `.git` is a file, the `gitdir:` it points to is used if it is in the project. The directory is created if needed, so a project without git gets a `.git/` folder holding only `config.json`. A file that isn't valid JSON reads as empty.

When `.git` leads outside the project (a worktree, or a submodule run on its own), the settings are in `<project root>/.fullstacked/config.json` instead. The folder has a `.gitignore` of its own, so git doesn't see it. They were in the outside git directory before 1.1.0: until the project sets or deletes a key, they are read from there, then they are all saved in the new place. The old file is left as it is. A project only reads it when git made that directory for this very folder.

A `config.json` that is a [link](../node/system.md#links) leading outside is an error for a project.

The context's root is used, so `config` called from a project reads that project's settings. The shell's `config get|set|delete|list` commands work on the app's own settings.

## Keys the runtime reads

### initialDirectory

When a context starts (from a host, [`run`](run.md) or the CLI), and it isn't started in _safe_ mode, the core reads `initialDirectory` and moves the context's root to `<root>/<initialDirectory>`. This lets a repository keep its app in a subdirectory:

```ts
await config.set("initialDirectory", "app");
```

The directory is in the root: a leading `/` is the root itself. One that leads outside (`..`, or through a [link](../node/system.md#links)) is ignored, and the project starts in its root. Only the [CLI](../cli.md) itself follows it.

Safe mode exists to recover from a bad value. It is available as `fullstacked --safe`, `run({ safe: true })`, and in the app with <kbd>Cmd+Shift+T</kbd> / <kbd>Ctrl+Shift+T</kbd> or a three-finger hold (see [Safe mode](../getting-started.md#safe-mode)).

### FullStacked app settings

The app's shell reads two more keys from its own config:

- `initScript`: shell commands run at startup, one per line.
- `expectedKeyboard`: turns on the on-screen keyboard helper.
