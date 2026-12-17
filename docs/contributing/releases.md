# Releases

FullStacked ships on two channels. **Beta** gets a build of `main` on every platform. **Stable** gets a beta build that was promoted, under a version without its build number.

```mermaid
flowchart LR
    main["<b>main</b><br/>commit count N"]
    beta["<b>Beta</b><br/>MAJOR.MINOR.PATCH-N"]
    stable["<b>Stable</b><br/>MAJOR.MINOR.PATCH<br/>git tag MAJOR.MINOR.PATCH"]
    main -- "build" --> beta
    beta -- "promote" --> stable
```

## Versions

`MAJOR.MINOR.PATCH` is the `version` in the root `package.json`. `N` is the build number, `git rev-list --count main`: every commit on `main` raises it, so each build is higher than the last.

| Channel | Version               | Example      | Built from                                    |
| ------- | --------------------- | ------------ | --------------------------------------------- |
| Beta    | `MAJOR.MINOR.PATCH-N` | `1.0.0-1860` | `main` only. Other branches never go to beta. |
| Stable  | `MAJOR.MINOR.PATCH`   | `1.0.0`      | The commit of the promoted beta build         |

A promoted build drops its `-N`. The promoted commit is tagged `MAJOR.MINOR.PATCH`, with no `v` prefix (`git tag 1.0.0 <commit>`, then `git push origin 1.0.0`), so every stable release can be found and rebuilt from GitHub.

The CLI and Linux builds get their version from `getFullVersion` in `version.ts`: the beta version by default, the stable one with `FULLSTACKED_RELEASE=1` (`--release` on `platform/node/publish-cli.ts` and `platform/linux/publish.js` sets it). Publishing refuses a beta that isn't on `main`, and a stable release whose commit doesn't carry its `MAJOR.MINOR.PATCH` tag.

After a release, the next change bumps the version in `package.json` by its impact on existing projects. MINOR is for changes a project may need to adapt to: new features, changed behavior, removed APIs. PATCH is for fixes and internal changes that leave projects as they are. MAJOR marks a new generation of FullStacked, like v1. Builds after that are betas of the next version (`1.0.1-N` or `1.1.0-N`).

## Platforms

| Platform | Beta                                                                                   | Stable                                                                       |
| -------- | -------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------- |
| Apple    | [TestFlight](https://testflight.apple.com/join/aZx98BHH)                               | [App Store](https://apps.apple.com/us/app/fullstacked/id6827837091)          |
| Android  | Google Play test tracks ([join](https://play.google.com/apps/testing/org.fullstacked)) | [Google Play](https://play.google.com/store/apps/details?id=org.fullstacked) |
| Windows  | Microsoft Store, unlisted app                                                          | Microsoft Store, listed app                                                  |
| Linux    | `files.fullstacked.org`, pointed to by `beta.txt`                                      | `files.fullstacked.org`, by `release.txt`                                    |
| CLI      | `files.fullstacked.org`, `beta` in `releases/index.json`                               | `files.fullstacked.org`, `stable` in `releases/index.json`                   |

### Apple

One app, bundle id `org.fullstacked`, for iOS, iPadOS and macOS. A build sets `MARKETING_VERSION` to `MAJOR.MINOR.PATCH` and `CURRENT_PROJECT_VERSION` to `N`. Betas go to TestFlight. Promoting submits the same build for App Store review, so nothing is rebuilt: the App Store shows `MAJOR.MINOR.PATCH`, and `N` stays the build number.

Once a version is approved, App Store Connect takes no more builds for it. Builds after a release need the bumped version.

### Android

One app, `org.fullstacked`. A build sets `versionName` to `MAJOR.MINOR.PATCH` and `versionCode` to `N`. Betas go to the Google Play test tracks. Promoting moves the same release to production, so nothing is rebuilt.

### Windows

Two apps in the Microsoft Store, since one Store app can't carry both channels:

| Channel | Package identity name                    | Store ID                                                         | Listing  |
| ------- | ---------------------------------------- | ---------------------------------------------------------------- | -------- |
| Beta    | `Charles-PhilippeLepage.FullStackedBeta` | [`9N9BCQSWWZ79`](https://apps.microsoft.com/detail/9N9BCQSWWZ79) | Unlisted |
| Stable  | `Charles-PhilippeLepage.624E9245A1B`     | [`9P1TF0N0VHNC`](https://apps.microsoft.com/detail/9P1TF0N0VHNC) | Listed   |

A build writes the channel's identity name into `Package.appxmanifest`. The package version is `MAJOR.MINOR.N.0`: the Store reserves the fourth number, which must be `0`, so the patch doesn't fit, and `N` alone keeps the versions increasing. Promoting rebuilds the tagged commit with the stable identity and uploads it to the stable app.

### Linux

Four `.deb` packages and four portable `.tar.xz` archives (arm64 and x64, GTK and Qt), built and uploaded by `platform/linux/publish.js`:

```text
https://files.fullstacked.org/releases/<version>/fullstacked-<version>-linux-<arch>-<gtk|qt>.<deb|tar.xz>
```

Two plain-text files name each channel's current version: `releases/beta.txt` and `releases/release.txt`. The download page at [fullstacked.org/download](https://fullstacked.org/download) reads them to build its links. Promoting runs `publish.js --release` on the tagged commit: it builds `MAJOR.MINOR.PATCH`, uploads it under `releases/MAJOR.MINOR.PATCH/` and writes that version to `release.txt`.

dpkg sorts a version without a revision below the same version with one: `1.0.0` comes before `1.0.0-1860`. Moving a beta install to the stable package of the same version is a downgrade for apt.

### CLI

The CLI is one archive per platform (darwin, linux and win32, on arm64 and x64), built by `platform/node/build-cli.ts` from the cores of each host. Each holds the official Node.js it runs on (`NODE_VERSION`, unmodified, so it keeps the Node.js project's signature), the CLI with its npm dependencies and core, and the `fullstacked docs` tool (`tools/docs`):

```text
https://files.fullstacked.org/releases/<version>/fullstacked-cli-<version>-<platform>-<arch>.<tar.gz|tar.xz|zip>
```

Every archive has its `.sha256` next to it. `platform/node/publish-cli.ts` uploads the six, the two installers (`install.sh` and `install.ps1`, at the bucket root), then `releases/index.json`, which lists every released version, newest first, with its channel, commit, date and archives:

```json
{
    "channels": { "beta": "1.0.2-1953", "stable": "1.0.1" },
    "releases": [
        {
            "version": "1.0.2-1953",
            "channel": "beta",
            "commit": "<sha>",
            "date": "<ISO date>",
            "cli": {
                "darwin-arm64": {
                    "tar.xz": { "url": "…", "sha256": "…", "size": 0 }
                }
            }
        }
    ]
}
```

The index goes up after the archives and before `publish.js` moves `beta.txt` or `release.txt`, so nothing names a version whose files aren't there. The installers read `release.txt` (`beta.txt` with `--beta`) and FullStacked Cloud reads the index to know which runtimes are released. Promoting runs `publish-cli.ts --release` on the tagged commit: it uploads the archives under `releases/MAJOR.MINOR.PATCH/` and sets the `stable` channel.

```bash
curl -fsSL https://files.fullstacked.org/install.sh | bash
```

```powershell
irm https://files.fullstacked.org/install.ps1 | iex
```

The archives are reproducible: see [Reproducible builds](reproducible-builds.md) to check one against its commit.

### npm

FullStacked was published to npm up to `1.0.2-1947` (`fullstacked` and its six `@fullstacked/<platform>-<arch>` cores, betas on the `beta` dist-tag, stable releases on `latest`). Those versions stay there; releases since are CLI archives only.
