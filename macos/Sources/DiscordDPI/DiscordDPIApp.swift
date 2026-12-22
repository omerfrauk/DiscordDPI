import AppKit
import DiscordDPICore
import SwiftUI

@main
struct DiscordDPIApp: App {
    static let mainWindowID = "main"

    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate

    var body: some Scene {
        Window("DiscordDPI", id: Self.mainWindowID) {
            MainView(model: delegate.model)
        }
        .windowResizability(.contentSize)
        .windowStyle(.hiddenTitleBar)

        MenuBarExtra {
            MenuContent(model: delegate.model)
        } label: {
            MenuIcon(model: delegate.model)
        }
    }
}

private struct MenuIcon: View {
    @ObservedObject var model: AppModel

    var body: some View {
        let look = StatusLook(model: model)
        Image(systemName: look.isConnected ? "link" : "link.badge.plus")
            .accessibilityLabel("DiscordDPI: \(look.title)")
    }
}

private struct MenuContent: View {
    @ObservedObject var model: AppModel
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        let look = StatusLook(model: model)
        Text(look.title)
        if let action = look.action {
            Button(action.label) { action.run(on: model) }
        }
        Divider()
        Button("Pencereyi Göster") {
            openWindow(id: DiscordDPIApp.mainWindowID)
            NSApp.activate(ignoringOtherApps: true)
        }
        Button("Çık") { NSApp.terminate(nil) }
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    private static let refreshSeconds: TimeInterval = 3

    let model: AppModel
    private var refresher: Timer?

    override init() {
        let helpers = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers")
        let engine = helpers.appendingPathComponent("ciadpi")
        let resources = Bundle.main.resourceURL ?? Bundle.main.bundleURL
        model = AppModel(
            engine: Engine(binary: engine),
            scanner: Scanner(
                probe: helpers.appendingPathComponent("probe"),
                engine: engine,
                strategies: resources.appendingPathComponent("strategies.json")
            ),
            discord: DiscordClient(),
            store: SettingsStore()
        )
        super.init()
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        model.refresh()
        refresher = .scheduledTimer(withTimeInterval: Self.refreshSeconds, repeats: true) { [model] _ in
            Task { @MainActor in model.refresh() }
        }
        if LoginItem.isEnabled {
            Task { await model.turnOnAtLogin() }
        }
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }

    /// Quitting stops ByeDPI, which would cut off an open Discord.
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard model.isDiscordConnected else { return .terminateNow }
        guard Prompt.confirmClosingDiscord(action: "Discord'u Kapat ve Çık") else { return .terminateCancel }
        Task {
            await model.turnOff(quitDiscord: true)
            sender.reply(toApplicationShouldTerminate: model.phase == .off)
        }
        return .terminateLater
    }
}

@MainActor
enum Prompt {
    static func confirmClosingDiscord(action: String) -> Bool {
        let alert = NSAlert()
        alert.messageText = "Discord da kapanacak"
        alert.informativeText = "Discord bu uygulama üzerinden bağlanıyor. Sesli görüşmedeysen görüşme sona erer."
        alert.addButton(withTitle: action)
        alert.addButton(withTitle: "Vazgeç")
        return alert.runModal() == .alertFirstButtonReturn
    }
}
