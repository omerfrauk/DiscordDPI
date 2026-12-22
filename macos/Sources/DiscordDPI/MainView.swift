import DiscordDPICore
import ServiceManagement
import SwiftUI

@MainActor
enum LoginItem {
    static var isEnabled: Bool { SMAppService.mainApp.status == .enabled }

    static func set(_ enabled: Bool) throws {
        if enabled { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
    }
}

/// The one thing the user can do next.
@MainActor
enum MainAction {
    case open, restart, close, rescan

    var label: String {
        switch self {
        case .open: "Discord'u Aç"
        case .restart: "Discord'u Yeniden Başlat"
        case .close: "Kapat"
        case .rescan: "Yeniden Tara"
        }
    }

    func run(on model: AppModel) {
        switch self {
        case .open: Task { await model.turnOn() }
        case .rescan: Task { await model.rescan() }
        case .restart: Task { await model.confirmRestart() }
        case .close:
            guard Prompt.confirmClosingDiscord(action: "Discord'u Kapat") else { return }
            Task { await model.turnOff(quitDiscord: true) }
        }
    }
}

/// Turns the model's state into words and one next step.
@MainActor
struct StatusLook {
    let title: String
    let detail: String
    let action: MainAction?
    let isConnected: Bool
    let isProblem: Bool

    init(model: AppModel) {
        isConnected = model.isDiscordConnected
        if case .failed = model.phase { isProblem = true } else { isProblem = false }
        (title, detail, action) = Self.words(model)
    }

    private static func words(_ model: AppModel) -> (String, String, MainAction?) {
        switch model.phase {
        case .off:
            ("Kapalı", "Discord'u aç, gerekli ayarı uygulama bulsun.", .open)
        case .scanning:
            ("Ayar aranıyor", "Ağında çalışan ayar deneniyor.", nil)
        case .starting:
            ("Başlatılıyor", "Discord birazdan hazır.", nil)
        case .stopping:
            ("Kapatılıyor", "Discord'un kapanması bekleniyor.", nil)
        case .needsRestart:
            ("Discord bağlı değil", "Discord bu uygulama olmadan açılmış. Yeniden başlatınca bağlanır; açık görüşme sona erer.", .restart)
        case .running where model.isDiscordConnected:
            ("Discord bağlı", connectedDetail(model.rescanFailure), .close)
        case .running:
            ("Hazır", "Discord kapalı. Buradan açabilirsin.", .open)
        case .failed(let failure):
            words(failure)
        }
    }

    private static func connectedDetail(_ rescanFailure: AppModel.Failure?) -> String {
        switch rescanFailure {
        case nil: "Yalnızca Discord'un trafiği yönlendiriliyor."
        case .noStrategy: "Taramada çalışan ayar bulunamadı. Önceki ayar kullanılıyor."
        default: "Tarama yapılamadı. Önceki ayar kullanılıyor."
        }
    }

    private static func words(_ failure: AppModel.Failure) -> (String, String, MainAction?) {
        switch failure {
        case .discordMissing:
            ("Discord bulunamadı", "Discord'u Uygulamalar klasörüne taşı, sonra yeniden dene.", .open)
        case .noStrategy:
            ("Bu ağda çalışan ayar yok", "Başka bir ağa bağlanıp yeniden tara.", .rescan)
        case .scanFailed:
            ("Tarama yapılamadı", "İnternet bağlantını kontrol edip yeniden tara.", .rescan)
        case .engineFailed:
            ("Bağlantı aracı durdu", "Yeniden açmayı dene.", .open)
        case .discordWontQuit:
            ("Discord kapanmadı", "Discord'u kendin kapat (⌘Q), sonra buradan aç.", .open)
        case .launchFailed:
            ("Discord açılamadı", "Yeniden açmayı dene.", .open)
        }
    }
}

struct MainView: View {
    @ObservedObject var model: AppModel
    @State private var opensAtLogin = LoginItem.isEnabled
    @State private var loginError = false

    var body: some View {
        let look = StatusLook(model: model)
        VStack(alignment: .leading, spacing: 0) {
            LinkLine(isConnected: look.isConnected, isBusy: model.isBusy, isProblem: look.isProblem)
                .padding(.bottom, 28)
            Text(look.title)
                .font(.system(size: 26, weight: .semibold, design: .rounded))
                .lineLimit(1)
                .minimumScaleFactor(0.75)
                .accessibilityAddTraits(.isHeader)
            Text(look.detail)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, minHeight: 50, alignment: .topLeading)
                .padding(.top, 6)
            mainButton(look)
                .padding(.top, 10)
            Divider().padding(.vertical, 18)
            footer
        }
        .padding(EdgeInsets(top: 36, leading: 28, bottom: 22, trailing: 28))
        .frame(width: 340)
    }

    @ViewBuilder
    private func mainButton(_ look: StatusLook) -> some View {
        if let action = look.action {
            Button { action.run(on: model) } label: {
                Text(action.label).frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
            .tint(look.isConnected ? .secondary : .accentColor)
            .controlSize(.large)
            .keyboardShortcut(look.isConnected ? nil : .defaultAction)
        } else {
            ProgressView().controlSize(.small).frame(maxWidth: .infinity, minHeight: 28)
        }
    }

    private var footer: some View {
        VStack(alignment: .leading, spacing: 10) {
            Toggle("Bilgisayar açılınca Discord'u aç", isOn: Binding(get: { opensAtLogin }, set: setLogin))
                .toggleStyle(.checkbox)
            if loginError {
                Text("Sistem Ayarları → Genel → Giriş Öğeleri'nden izin ver.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Button("Bağlanamıyor musun? Yeniden tara") { MainAction.rescan.run(on: model) }
                .buttonStyle(.link)
                .disabled(model.isBusy)
            Text("Ayar ararken Discord'un adresleri Cloudflare veya Google DNS'e sorulur.")
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
        }
        .font(.callout)
    }

    private func setLogin(_ enabled: Bool) {
        do {
            try LoginItem.set(enabled)
            // Still off after a successful request: macOS wants the user's approval.
            loginError = enabled && !LoginItem.isEnabled
        } catch {
            loginError = true
        }
        opensAtLogin = LoginItem.isEnabled
    }
}

/// Two ends and the gap between them: the line closes once Discord is connected.
private struct LinkLine: View {
    let isConnected: Bool
    let isBusy: Bool
    let isProblem: Bool
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var color: Color {
        if isProblem { return .orange }
        return isConnected ? .green : .secondary
    }

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: "laptopcomputer")
            half(anchor: .leading)
            half(anchor: .trailing)
            Image(systemName: "bubble.left.and.bubble.right.fill")
        }
        .font(.system(size: 20))
        .foregroundStyle(color)
        .animation(reduceMotion ? nil : .spring(duration: 0.5), value: isConnected)
        .accessibilityHidden(true)
    }

    private func half(anchor: UnitPoint) -> some View {
        Capsule()
            .frame(height: 4)
            .scaleEffect(x: isConnected ? 1.1 : (isBusy ? 0.8 : 0.55), anchor: anchor)
            .opacity(isConnected ? 1 : 0.5)
    }
}
