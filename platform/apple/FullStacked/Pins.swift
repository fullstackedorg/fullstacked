import SwiftUI
import AppIntents
#if os(macOS)
import AppKit
#else
import UIKit
#endif

// Pinned projects (see core/internal/pins and docs/pin-a-project.md). The core
// keeps the pinned list and the icons in <projects>/.git/fullstacked/pins; the
// page asks the host for the OS's launcher with GET /pin and /unpin:
//
// - macOS: a pin file per pin (<name>.fullstacked-pin, with the project's
//   icon), in a folder the user picks once (the App Sandbox writes nowhere else)
// - iOS, iPadOS: no API puts an icon on the Home Screen. The pinned projects
//   are App Shortcuts (Shortcuts, Spotlight, Siri: "Open Project"), and the
//   icon goes to Photos for Shortcuts' Add to Home Screen
//
// Both: the Open Project intent reads the pin when it runs, so a shortcut made
// earlier opens the pin's current link.

struct PinData: Codable {
    struct Icons: Codable {
        let png: [String: String]
        let adaptive: String
        let ico: String
        let icns: String
    }
    let key: String
    let project: String
    let link: String
    let name: String
    let icons: Icons
}

enum PinStore {
    static var directory: URL {
        URL(fileURLWithPath: root).appendingPathComponent(".git/fullstacked/pins")
    }

    // the pinned list, as the core wrote it
    static func all() -> [PinData] {
        let entries = (try? FileManager.default.contentsOfDirectory(at: directory, includingPropertiesForKeys: nil)) ?? []
        return entries
            .filter { !$0.lastPathComponent.hasPrefix(".") }
            .compactMap { dir in
                guard let data = try? Data(contentsOf: dir.appendingPathComponent("pin.json")),
                      let pin = try? JSONDecoder().decode(PinFile.self, from: data) else { return nil }
                return pin.with(dir: dir)
            }
            .sorted { $0.name.localizedCaseInsensitiveCompare($1.name) == .orderedAscending }
    }

    // pin.json has no icons, they are next to it
    private struct PinFile: Codable {
        let key: String
        let project: String
        let link: String
        let name: String
        func with(dir: URL) -> PinData {
            var png: [String: String] = [:]
            for size in [16, 32, 64, 128, 180, 256, 512, 1024] {
                png[String(size)] = dir.appendingPathComponent("icon-\(size).png").path
            }
            return PinData(key: key, project: project, link: link, name: name, icons: .init(
                png: png,
                adaptive: dir.appendingPathComponent("adaptive.png").path,
                ico: dir.appendingPathComponent("icon.ico").path,
                icns: dir.appendingPathComponent("icon.icns").path
            ))
        }
    }

    static func decode(_ json: String) -> PinData? {
        guard let data = json.data(using: .utf8) else { return nil }
        return try? JSONDecoder().decode(PinData.self, from: data)
    }
}

enum Pins {
    // GET /pin?data=<the pin, JSON>: create or update the pin's launcher
    static func pin(_ json: String, respond: @escaping (Int, String) -> Void) {
        guard let pin = PinStore.decode(json) else {
            respond(400, "pin: no pin in the request")
            return
        }
        refreshShortcuts()
        #if os(macOS)
        MacLaunchers.create(pin, respond: respond)
        #else
        saveIconToPhotos(pin)
        respond(200, """
        \(pin.name) is in Shortcuts and Spotlight as "Open \(pin.name)".
        Its icon is saved to Photos. To put it on the Home Screen:
          1. Shortcuts > + > Open Project (FullStacked) > \(pin.name)
          2. Share > Add to Home Screen
          3. Image > Choose Photo > the icon you just saved, and name it
        """)
        #endif
    }

    // GET /unpin?data=<the pin, JSON>
    static func unpin(_ json: String, respond: @escaping (Int, String) -> Void) {
        refreshShortcuts()
        #if os(macOS)
        if let pin = PinStore.decode(json) {
            MacLaunchers.remove(pin)
        }
        #endif
        respond(200, "")
    }

    // A pin file (macOS, see MacLaunchers): <name>.fullstacked-pin
    static let fileExtension = "fullstacked-pin"

    // The link in a pin file, nil for any other file: what it opens is the
    // core's to decide, like any deeplink (core/internal/pins/link.go)
    static func link(inPinFile file: URL) -> String? {
        guard file.isFileURL, file.pathExtension == fileExtension else { return nil }
        let accessing = file.startAccessingSecurityScopedResource()
        defer { if accessing { file.stopAccessingSecurityScopedResource() } }
        guard let data = try? Data(contentsOf: file),
              let plist = try? PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any],
              let link = plist["URL"] as? String,
              link.hasPrefix("fullstacked:") else {
            return nil
        }
        #if os(iOS)
        removeInboxCopy(file)
        #endif
        return link
    }

    #if os(iOS)
    // iOS copies a file it opens in FullStacked to Documents/Inbox, and the
    // Documents folder is the projects folder: remove the copy, and the Inbox
    // folder when it is empty
    private static func removeInboxCopy(_ file: URL) {
        let fm = FileManager.default
        guard let documents = fm.urls(for: .documentDirectory, in: .userDomainMask).first else { return }
        let inbox = documents.appendingPathComponent("Inbox").standardizedFileURL
        guard file.deletingLastPathComponent().standardizedFileURL == inbox else { return }
        try? fm.removeItem(at: file)
        if (try? fm.contentsOfDirectory(atPath: inbox.path))?.isEmpty == true {
            try? fm.removeItem(at: inbox)
        }
    }
    #endif

    static func refreshShortcuts() {
        FullStackedShortcuts.updateAppShortcutParameters()
    }

    #if os(iOS)
    static func saveIconToPhotos(_ pin: PinData) {
        guard let path = pin.icons.png["1024"] ?? pin.icons.png["512"],
              let image = UIImage(contentsOfFile: path) else { return }
        UIImageWriteToSavedPhotosAlbum(image, nil, nil, nil)
    }
    #endif

    // Opens a link as if the OS had: the running contexts get it, the app's
    // context 0 acts on it. Kept until a window exists (a cold start from an
    // intent).
    @MainActor
    static func open(_ link: String) {
        WebViewStore.getInstance().deepLinkWhenReady(link)
    }
}

#if os(macOS)
// A pin file per pin, in the folder the user picked (a security-scoped
// bookmark, kept in the user defaults): <name>.fullstacked-pin, a plist with
// the pin's link ({ URL }), the project's icon on the file. A file type of
// FullStacked's own (Info.plist), opened by FullStacked, which opens its link.
// Not a launcher app: the App Sandbox quarantines what it writes and can't
// sign it, so Gatekeeper blocks it on its first open. Not a .webloc either:
// Launch Services only opens web links from one.
enum MacLaunchers {
    private static let folderKey = "pinLaunchersFolder"
    private static let launchersKey = "pinLaunchers" // key -> file path

    static func create(_ pin: PinData, respond: @escaping (Int, String) -> Void) {
        folder { folder in
            guard let folder else {
                respond(409, "pin: pick a folder for the pinned projects (pin again)")
                return
            }
            let accessing = folder.startAccessingSecurityScopedResource()
            defer { if accessing { folder.stopAccessingSecurityScopedResource() } }
            do {
                remove(pin, in: folder)
                // the pin's own file is gone: a file there is the user's, or
                // another pin's of the same name
                var file = folder.appendingPathComponent(fileName(pin.name) + "." + Pins.fileExtension)
                var i = 2
                while FileManager.default.fileExists(atPath: file.path) {
                    file = folder.appendingPathComponent("\(fileName(pin.name)) (\(i))." + Pins.fileExtension)
                    i += 1
                }
                try write(pin, to: file)
                var launchers = UserDefaults.standard.dictionary(forKey: launchersKey) as? [String: String] ?? [:]
                launchers[pin.key] = file.path
                UserDefaults.standard.set(launchers, forKey: launchersKey)
                respond(200, """
                Its icon is in \(folder.path): it shows in Spotlight, and you can drag it, or the folder, to the Dock.
                For an app among the others in the Dock:
                  1. Shortcuts > New Shortcut > Open Project (FullStacked) > \(pin.name), then File > Add to Dock
                  2. Its icon: select \(pin.name) in \(folder.lastPathComponent), ⌘I, click the icon, ⌘C; then the same on the new app in your Applications folder, ⌘V
                """)
            } catch {
                respond(500, "pin: could not write \(pin.name) in \(folder.path): \(error.localizedDescription)")
            }
        }
    }

    static func remove(_ pin: PinData) {
        guard let folder = bookmarkedFolder() else { return }
        let accessing = folder.startAccessingSecurityScopedResource()
        defer { if accessing { folder.stopAccessingSecurityScopedResource() } }
        remove(pin, in: folder)
    }

    private static func remove(_ pin: PinData, in folder: URL) {
        var launchers = UserDefaults.standard.dictionary(forKey: launchersKey) as? [String: String] ?? [:]
        guard let path = launchers.removeValue(forKey: pin.key) else { return }
        UserDefaults.standard.set(launchers, forKey: launchersKey)
        // only inside the folder, and only a pin file
        let file = URL(fileURLWithPath: path)
        if file.path.hasPrefix(folder.path + "/"), Pins.link(inPinFile: file) != nil {
            try? FileManager.default.removeItem(at: file)
        }
    }

    private static func fileName(_ name: String) -> String {
        let cleaned = name.replacingOccurrences(of: "/", with: "-").replacingOccurrences(of: ":", with: "-")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        return cleaned.isEmpty || cleaned.hasPrefix(".") ? "Project" : cleaned
    }

    private static func write(_ pin: PinData, to file: URL) throws {
        let plist = try PropertyListSerialization.data(fromPropertyList: ["URL": pin.link], format: .xml, options: 0)
        try plist.write(to: file)
        // Finder shows "Dock returns", not "Dock returns.fullstacked-pin"
        var values = URLResourceValues()
        values.hasHiddenExtension = true
        var url = file
        try? url.setResourceValues(values)
        if let icon = NSImage(contentsOfFile: pin.icons.icns) {
            NSWorkspace.shared.setIcon(icon, forFile: file.path, options: [])
        }
    }

    private static func bookmarkedFolder() -> URL? {
        guard let data = UserDefaults.standard.data(forKey: folderKey) else { return nil }
        var stale = false
        guard let url = try? URL(resolvingBookmarkData: data, options: .withSecurityScope, relativeTo: nil, bookmarkDataIsStale: &stale) else {
            return nil
        }
        if stale, let fresh = try? url.bookmarkData(options: .withSecurityScope, includingResourceValuesForKeys: nil, relativeTo: nil) {
            UserDefaults.standard.set(fresh, forKey: folderKey)
        }
        return url
    }

    // The folder of the pinned projects: the bookmarked one, else the user
    // picks one once (the panel opens in the home folder)
    private static func folder(_ done: @escaping (URL?) -> Void) {
        if let url = bookmarkedFolder() {
            done(url)
            return
        }
        DispatchQueue.main.async {
            let panel = NSOpenPanel()
            panel.message = "FullStacked puts an icon for each project you pin in this folder. Make one for them, Pinned Projects for instance: they show in Spotlight, and you can drag the folder to the Dock."
            panel.prompt = "Use This Folder"
            panel.canChooseDirectories = true
            panel.canChooseFiles = false
            panel.canCreateDirectories = true
            panel.allowsMultipleSelection = false
            if let home = getpwuid(getuid())?.pointee.pw_dir {
                panel.directoryURL = URL(fileURLWithPath: String(cString: home))
            }
            NSApp.activate(ignoringOtherApps: true)
            guard panel.runModal() == .OK, let url = panel.url,
                  let bookmark = try? url.bookmarkData(options: .withSecurityScope, includingResourceValuesForKeys: nil, relativeTo: nil) else {
                done(nil)
                return
            }
            UserDefaults.standard.set(bookmark, forKey: folderKey)
            done(url)
        }
    }
}
#endif

// App Intents: the pinned projects in Shortcuts, Spotlight and Siri

struct PinnedProject: AppEntity {
    static var typeDisplayRepresentation: TypeDisplayRepresentation = "Project"
    static var defaultQuery = PinnedProjectQuery()

    var id: String
    var name: String
    var link: String
    var icon: String?

    var displayRepresentation: DisplayRepresentation {
        if let icon {
            return DisplayRepresentation(title: "\(name)", image: .init(url: URL(fileURLWithPath: icon)))
        }
        return DisplayRepresentation(title: "\(name)")
    }

    init(_ pin: PinData) {
        id = pin.key
        name = pin.name
        link = pin.link
        icon = pin.icons.png["256"]
    }
}

struct PinnedProjectQuery: EntityQuery {
    func entities(for identifiers: [String]) async throws -> [PinnedProject] {
        PinStore.all().filter { identifiers.contains($0.key) }.map(PinnedProject.init)
    }

    func suggestedEntities() async throws -> [PinnedProject] {
        PinStore.all().map(PinnedProject.init)
    }
}

struct OpenProjectIntent: AppIntent {
    static var title: LocalizedStringResource = "Open Project"
    static var description = IntentDescription("Opens a pinned project in FullStacked.")
    static var openAppWhenRun = true

    @Parameter(title: "Project")
    var project: PinnedProject

    // the link's query, without "?": replaces the pin's params when set.
    // The project is picked above, not here, hence "Link query". The property
    // keeps its name: Shortcuts stores a value under it
    @Parameter(
        title: "Link query",
        description: "Replaces the pin's link query, like x=2 or dock=3. Leave empty for the pin's own.",
        inputOptions: String.IntentInputOptions(capitalizationType: .none, autocorrect: false, smartQuotes: false, smartDashes: false)
    )
    var parameters: String?

    static var parameterSummary: some ParameterSummary {
        Summary("Open \(\.$project)") {
            \.$parameters
        }
    }

    @MainActor
    func perform() async throws -> some IntentResult {
        // the pin as it is now: a shortcut made earlier gets a changed link
        let link = PinStore.all().first(where: { $0.key == project.id })?.link ?? project.link
        Pins.open(Self.link(link, parameters: parameters))
        return .result()
    }

    static func link(_ link: String, parameters: String?) -> String {
        guard var params = parameters?.trimmingCharacters(in: .whitespacesAndNewlines), !params.isEmpty else {
            return link
        }
        if params.hasPrefix("?") { params.removeFirst() }
        let base = link.split(separator: "?", maxSplits: 1).first.map(String.init) ?? link
        return base + "?" + params
    }
}

// Any FullStacked link, typed in full: what an OS link would open, without a
// pin (fullstacked://open/accounts?account=…)
struct OpenLinkIntent: AppIntent {
    static var title: LocalizedStringResource = "Open Link"
    static var description = IntentDescription("Opens a FullStacked link, like fullstacked://open/demo?x=2, as if the OS opened it.")
    static var openAppWhenRun = true

    @Parameter(
        title: "Link",
        description: "A fullstacked:// link, like fullstacked://open/demo?x=2",
        inputOptions: String.IntentInputOptions(capitalizationType: .none, autocorrect: false, smartQuotes: false, smartDashes: false)
    )
    var link: String

    static var parameterSummary: some ParameterSummary {
        Summary("Open \(\.$link)")
    }

    @MainActor
    func perform() async throws -> some IntentResult {
        let link = self.link.trimmingCharacters(in: .whitespacesAndNewlines)
        guard link.hasPrefix("fullstacked:") else {
            throw $link.needsValueError("A link that starts with fullstacked:")
        }
        Pins.open(link)
        return .result()
    }
}

struct FullStackedShortcuts: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(
            intent: OpenProjectIntent(),
            phrases: [
                "Open \(\.$project) in \(.applicationName)",
                "Open \(\.$project) with \(.applicationName)",
            ],
            shortTitle: "Open Project",
            systemImageName: "app.badge"
        )
    }
}
