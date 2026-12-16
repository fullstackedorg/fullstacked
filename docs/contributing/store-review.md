# Store review

What the app declares to the App Store, Google Play and the Microsoft Store, and why. FullStacked is a JavaScript runtime: the projects it runs are the user's code, and the app asks for a permission only when a project calls the web API that needs it. Keep this page in sync when a host starts using a new API or permission.

## Projects are interpreted code

A project is TypeScript or JavaScript. The core bundles it with esbuild (compiled into the core, no process is spawned) and the host loads the bundle in the platform's own webview: WKWebView on Apple platforms, Android System WebView, WebView2 on Windows, WebKitGTK or Qt WebEngine on Linux. The code runs in that webview's JavaScript engine, and everything it reaches beyond the web platform goes through the bridge to the Go core, which is compiled into the app (see [Architecture](../architecture.md)).

- No native code is downloaded or loaded at runtime. The core is a static library (Apple) or a shared library shipped in the package (Android, Windows, Linux). There is no `dlopen` of downloaded files, no Go plugins and no `child_process`: npm packages are installed as JavaScript, and a package's native addon (`.node`) is never loaded.
- The source of every project is on the device, in the projects directory, and the user can read and edit it.
- Apple: code runs in WebKit, which is what the App Store Review Guidelines expect from apps that run code they don't embed (sections 2.5.2 and 4.7). Google Play: the Device and Network Abuse policy excludes JavaScript run in a webview from its rule on downloaded executable code.
- Every project gets a [sandbox](../architecture.md#the-sandbox): its files are confined to its own directory. Network access isn't restricted.

## Pins

A user can [pin a project](../pin-a-project.md): a shortcut with the project's name and icon that opens the project **inside FullStacked**. It is not an app: nothing is installed, the project's code stays in the projects directory and runs in FullStacked's webview like any other project, with FullStacked's permissions only. The shortcut is a `fullstacked:///open/<project>?<params>` link (or `fullstacked:///run/…`, for a project that ships built), and only a project the user pinned on the device opens from a link without the shell asking first.

What each platform creates, and what it needs:

| Platform    | Launcher                                                                                                                                                                                                                                                                      | Needs                                                                                            |
| ----------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------ |
| iOS, iPadOS | App Shortcuts (_Open &lt;name&gt;_, App Intents) in Shortcuts and Spotlight; the icon saved to Photos                                                                                                                                                                         | `NSPhotoLibraryAddUsageDescription` (add only, the first time a pin saves its icon)              |
| macOS       | A pin file, `<name>.fullstacked-pin` (a plist with the link, the icon set with `NSWorkspace.setIcon`), in a folder the user picks once. A document type FullStacked owns (`org.fullstacked.pin`, `CFBundleDocumentTypes`): opening it opens FullStacked, which opens the link | `com.apple.security.files.bookmarks.app-scope`: the folder is kept as a security-scoped bookmark |
| Android     | `ShortcutManager.requestPinShortcut` (the launcher's own confirmation), dynamic shortcuts, a document task per pinned project                                                                                                                                                 | No permission                                                                                    |
| Windows     | A `.url` shortcut on the desktop, jump list entries, a per-window AppUserModelID                                                                                                                                                                                              | No capability: the desktop isn't virtualized, unlike AppData (the Start menu's folder)           |
| Linux       | A desktop entry and its icons in `~/.local/share`                                                                                                                                                                                                                             | Nothing                                                                                          |

Wording, in the app, the docs and the store listings: "pin a project", "project", "open in FullStacked". Never "app", "install an app" or "create an app" for a pin.

Review notes (App Store, Google Play, Microsoft Store): _"Users can pin a project they wrote or cloned to their home screen. A pin is a shortcut that opens the project inside FullStacked; the project's JavaScript runs in the system webview (WKWebView / Android System WebView / WebView2) like every project in FullStacked. No executable code is installed or downloaded by pinning."_ Apple adds: _"iOS: pins are App Shortcuts. The user adds them to the Home Screen with the Shortcuts app; the icon is saved to Photos only when the user pins (add-only permission)."_ macOS adds: _"A pin is a document (`.fullstacked-pin`, a property list holding the project's link) written to a folder the user chooses in an open panel; opening it opens FullStacked. No executable is written."_

## Apple

One target per platform in `platform/apple/FullStacked.xcodeproj`, `FullStacked-iOS` and `FullStacked-MacOS`, sharing `FullStacked/Info.plist`, `FullStacked/FullStacked.entitlements` and `FullStacked/PrivacyInfo.xcprivacy`. The core is linked statically (`core/bin/darwin.a`, `core/bin/ios-arm64.a`), and the app embeds no framework, so the app's privacy manifest covers the core.

### Privacy manifest

`PrivacyInfo.xcprivacy` is in the _Copy Bundle Resources_ phase of both targets.

| Key                           | Value                      | Why                                                                                                                                                                                                      |
| ----------------------------- | -------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `NSPrivacyTracking`           | `false`                    | The app doesn't track users.                                                                                                                                                                             |
| `NSPrivacyTrackingDomains`    | empty                      | No tracking domains.                                                                                                                                                                                     |
| `NSPrivacyCollectedDataTypes` | empty                      | The runtime collects nothing: no analytics, no crash reporting, no account. Network requests are made by the projects the user runs, to the servers those projects choose.                               |
| `NSPrivacyAccessedAPITypes`   | `FileTimestamp`: `C617.1`  | `stat`, `lstat`, `fstat` and `fstatat` in the core: `fs.stat`, git status, npm installs and esbuild read the timestamps and sizes of files in the projects directory, which is inside the app container. |
|                               | `SystemBootTime`: `35F9.1` | `mach_absolute_time` in the Go runtime: monotonic time for timers, `performance.now`, `process.hrtime` and timeouts. It measures time between events in the app and isn't sent anywhere.                 |

Not declared, because nothing in the app calls them: disk space (`statfs`, `getattrlist`, volume capacity keys), `UserDefaults`, active keyboards. The Swift code uses none of the required-reason APIs. To check the core after a change, build it and list the C functions it links:

```bash
make -C core/build darwin-arm64-static
```

```bash
nm -u core/bin/darwin-arm64.a | sort -u | grep -E '^_(stat|lstat|fstat|fstatat|getattrlist|getattrlistbulk|fgetattrlist|statfs|fstatfs|statvfs|fstatvfs|mach_absolute_time)$'
```

Today it prints the `stat` family and `mach_absolute_time`. Any other symbol from that list needs an entry with its reason in the manifest.

### Permissions

A project asks for a device feature through the web API, and WebKit shows its own prompt for the page before iOS or macOS show theirs. WebKit only exposes `navigator.mediaDevices` when the app has a camera or microphone purpose string, and it denies the request when the purpose string for it is missing. The strings are in `Info.plist`:

| Key                                   | Web API that triggers it                                                                                                |
| ------------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `NSCameraUsageDescription`            | `getUserMedia({ video })`, and `<input type="file" accept="image/*" capture>` (the photo or video picker on iOS)        |
| `NSMicrophoneUsageDescription`        | `getUserMedia({ audio })`, video capture from a file input                                                              |
| `NSPhotoLibraryAddUsageDescription`   | _Add to Photos_ in the context menu of an image (iOS), and a pinned project's icon, saved for Shortcuts ([Pins](#pins)) |
| `NSLocationWhenInUseUsageDescription` | `navigator.geolocation`                                                                                                 |
| `NSSpeechRecognitionUsageDescription` | `webkitSpeechRecognition`                                                                                               |
| `NSLocalNetworkUsageDescription`      | TCP and UDP sockets (`net`, `dgram`), `fetch` and `WebSocket` to an address on the local network (iOS)                  |

Not needed: the photo library read permission (the file input uses the system photo picker, which needs none), Bluetooth, USB, serial and NFC (WKWebView doesn't expose Web Bluetooth, WebUSB, Web Serial or Web NFC), and multicast (the core doesn't join multicast groups). WKWebView has no public API to show web notifications, so none is declared.

The pin file type ([Pins](#pins)): `UTExportedTypeDeclarations` declares `org.fullstacked.pin` (`.fullstacked-pin`) and `CFBundleDocumentTypes` makes FullStacked its owner, as a viewer. The Info.plist is shared, so iOS opens these files too (from Files, AirDrop), and `LSSupportsOpeningDocumentsInPlace` is `NO`: iOS hands FullStacked a copy in `Documents/Inbox`, which FullStacked deletes once it has read the link (Documents is the projects folder).

Other keys that review looks at: `ITSAppUsesNonExemptEncryption` is `YES` (the `INFOPLIST_KEY_ITSAppUsesNonExemptEncryption` build setting of every configuration). The core has its own implementations of standard algorithms, used for more than the operating system's TLS: TLS and SSH for git, and `node:crypto` (hashes, AES and ChaCha20 ciphers, key exchange) offered to the projects it runs. No proprietary algorithm. The export compliance answers in App Store Connect:

| Question                                                      | Answer                                                                                                                          |
| ------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| What type of encryption algorithms does your app implement?   | Standard encryption algorithms instead of, or in addition to, using or accessing the encryption within Apple's operating system |
| Is your app going to be available on the App Store in France? | Yes, with the French encryption declaration                                                                                     |

Revisit them when the crypto changes. The French encryption declaration (App Information, App Encryption Documentation, filed November 11, 2026) was approved in November 2026, and its key is `INFOPLIST_KEY_ITSEncryptionExportComplianceCode` in the 4 build configurations, so builds skip the questions. France was off the app's availability while the declaration was in review and is available again since build 1918. A new declaration (changed crypto) gives a new key: replace the value in the 4 configurations.

### Mac App Sandbox

`FullStacked.entitlements` (iOS ignores these keys):

| Entitlement                                         | Why                                                                                                                                                             |
| --------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `com.apple.security.app-sandbox`                    | Required for the Mac App Store.                                                                                                                                 |
| `com.apple.security.network.client`                 | Outgoing connections: the core's `net`, `fetch`, `WebSocket`, DNS, git and npm, and the webview.                                                                |
| `com.apple.security.network.server`                 | `dgram`: the core binds every UDP socket it opens (`net.ListenUDP`), even one that only sends and reads replies, and the sandbox refuses any `bind` without it. |
| `com.apple.security.files.user-selected.read-write` | The open panel of `<input type="file">`. Reading would be enough for it.                                                                                        |
| `com.apple.security.device.camera`                  | A project's `getUserMedia({ video })`. macOS asks the user with `NSCameraUsageDescription` the first time.                                                      |
| `com.apple.security.device.audio-input`             | A project's `getUserMedia({ audio })`. macOS asks with `NSMicrophoneUsageDescription`.                                                                          |
| `com.apple.security.personal-information.location`  | A project's `navigator.geolocation`. macOS asks with `NSLocationWhenInUseUsageDescription`.                                                                     |
| `com.apple.security.print`                          | A project's `window.print()`: the print panel. The sandbox refuses printing without it ("This application does not support printing").                          |
| `com.apple.security.files.bookmarks.app-scope`      | [Pins](#pins): the folder the user picks for the pinned projects' files, kept as a security-scoped bookmark so pinning again needs no new panel.                |

Not needed: JIT (`com.apple.security.cs.allow-jit`), since JavaScript runs in WebKit's own processes and the Go core is compiled ahead of time; any exception for spawning processes, since the core never spawns one.

In the sandbox, the projects directory is the container's Documents: `~/Library/Containers/org.fullstacked/Data/Documents` (`NSSearchPathForDirectoriesInDomains(.documentDirectory)`). Downloads from a page go to its `downloads` folder. The core's temporary files (`os.MkdirTemp`) and its home directory (`~` in git config paths) are the container's too, so it never writes outside the container.

Without the camera, audio-input and location entitlements, the sandbox denies these devices to WKWebView on macOS and `getUserMedia` and `navigator.geolocation` fail with a permission error. The review notes say that projects use them only when the page asks.

## Android

`platform/android/studio/app/src/main/AndroidManifest.xml`:

| Permission               | Why                                                                                                               |
| ------------------------ | ----------------------------------------------------------------------------------------------------------------- |
| `INTERNET`               | The core's sockets, DNS, `fetch`, `WebSocket`, git and npm, and the webview.                                      |
| `ACCESS_NETWORK_STATE`   | The webview's `navigator.onLine` and `online`/`offline` events.                                                   |
| `REORDER_TASKS`          | `ActivityManager.moveTaskToFront`, which brings the project's window back after a sign-in redirect or a deeplink. |
| `CAMERA`                 | A project's `getUserMedia({ video })`. Runtime permission, asked only when the page asks.                         |
| `RECORD_AUDIO`           | A project's `getUserMedia({ audio })`. Runtime permission, asked only when the page asks.                         |
| `MODIFY_AUDIO_SETTINGS`  | The webview's WebRTC audio switches the audio mode while it captures. Normal permission, no dialog.               |
| `ACCESS_FINE_LOCATION`   | A project's `navigator.geolocation`. Runtime permission, asked only when the page asks.                           |
| `ACCESS_COARSE_LOCATION` | Requested with the fine one, as Android 12 requires, so the user can choose approximate.                          |

The camera, microphone and location features they imply are declared `required="false"`, so the app still installs on devices without them. The app doesn't read external storage (projects are in `filesDir/projects`), and it has no `QUERY_ALL_PACKAGES`, SMS, call log, contacts or background location permission.

- **Webview permissions.** The webview never asks Android itself: it hands a page's request to `WebChromeClient`, and denies it when the app doesn't answer. `WebPermissions.kt` answers `onPermissionRequest` (`getUserMedia`) and `onGeolocationPermissionsShowPrompt` by asking Android for the matching runtime permission, so the user sees Android's own dialog, then grants the page what the user allowed. There's no prompt of the app's own, and no dialog once the permission is held. It's shared by every webview of the activity, so a project stacked over the shell gets the same.
- **File input.** `onShowFileChooser` launches the system picker (`ACTION_GET_CONTENT`), which needs no permission.
- **Cleartext traffic.** `usesCleartextTraffic` is `true`: the page is served on `http://localhost` (answered by `shouldInterceptRequest`, it never reaches the network), and projects load `http://` resources from devices and servers on the local network. Review tools flag it, so justify it as a developer tool.
- **Exported activities.** `MainActivity` (launcher, `fullstacked-ctx://` to open a project's window), `DeepLinkActivity` (`fullstacked://`, also the target of [pinned](#pins) shortcuts) and `AuthCallbackActivity` (`fullstacked-auth://`) are exported for their `VIEW` intent filters, and only take a URL.
- **Backup.** `allowBackup` is on, with the default rules: the projects directory is backed up.

## Windows

`platform/windows/Package.appxmanifest`:

| Capability       | Why                                                                                                                                 |
| ---------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| `runFullTrust`   | Required: the app is a packaged WinUI 3 (Windows App SDK) desktop app, whose entry point is `Windows.FullTrustApplication`.         |
| `internetClient` | The core's networking and WebView2. A full-trust process isn't limited by capabilities, so it's informative, for the Store listing. |
| `webcam`         | A project's `getUserMedia({ video })`. Windows asks the user the first time.                                                        |
| `microphone`     | A project's `getUserMedia({ audio })`. Windows asks the user the first time.                                                        |
| `location`       | A project's `navigator.geolocation`. Windows asks the user the first time.                                                          |

The projects directory is `%LOCALAPPDATA%\fullstacked`. In an MSIX package, Windows redirects it to the package's own data folder, which is removed with the app. The same goes for everything the app writes in AppData, the Start menu's folder (`%APPDATA%\Microsoft\Windows\Start Menu\Programs`) included: a shortcut written there lands in the package's folder, where Start doesn't look (checked with `Invoke-CommandInDesktopPackage`, December 2026). [Pins](#pins) therefore go on the desktop and in the jump list; reaching the Start menu would take the restricted `unvirtualizedResources` capability.

WebView2 shows its own prompt for the camera, the microphone and the location (`WebView.cs` doesn't handle `PermissionRequested`), after the Windows one.
