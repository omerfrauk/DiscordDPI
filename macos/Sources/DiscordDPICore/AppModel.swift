import Combine
import Foundation

/// Remembers what worked last, so the next start is quick.
@MainActor
public final class SettingsStore {
    private let defaults: UserDefaults
    private static let strategyKey = "strategy"
    private static let portKey = "port"

    public init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
    }

    public var strategy: Strategy? {
        get { defaults.data(forKey: Self.strategyKey).flatMap { try? JSONDecoder().decode(Strategy.self, from: $0) } }
        set { defaults.set(newValue.flatMap { try? JSONEncoder().encode($0) }, forKey: Self.strategyKey) }
    }

    /// Reused so a Discord left open can reconnect after this app restarts.
    public var port: UInt16? {
        get { UInt16(exactly: defaults.integer(forKey: Self.portKey)).flatMap { $0 == 0 ? nil : $0 } }
        set { defaults.set(newValue.map { Int($0) }, forKey: Self.portKey) }
    }
}

@MainActor
public final class AppModel: ObservableObject {
    public enum Failure: Equatable, Sendable {
        case discordMissing, noStrategy, scanFailed, engineFailed, discordWontQuit, launchFailed
    }

    public enum Phase: Equatable, Sendable {
        case off, scanning, starting, running, stopping
        /// The engine is ready, but Discord was opened without it.
        case needsRestart
        case failed(Failure)
    }

    /// Waits between attempts at login, when the network may not be up yet.
    public nonisolated static let loginRetrySeconds: [Double] = [5, 10, 15, 30, 60, 60, 120]

    @Published public private(set) var phase: Phase = .off
    @Published public private(set) var discordState: DiscordState = .notRunning
    /// A failed rescan that left the working connection in place.
    @Published public private(set) var rescanFailure: Failure?

    private let engine: EngineControlling
    private let scanner: Scanning
    private let discord: DiscordControlling
    private let store: SettingsStore
    private var strategy: Strategy?
    /// The running engine's port, or nil when there is no engine.
    private var port: UInt16?
    private var hasRestartedEngine = false
    /// Identifies the current operation. After every await, an operation that
    /// has been overtaken by a newer one must stop without touching any state.
    private var operation = 0

    public init(engine: EngineControlling, scanner: Scanning, discord: DiscordControlling, store: SettingsStore) {
        self.engine = engine
        self.scanner = scanner
        self.discord = discord
        self.store = store
        engine.onUnexpectedExit = { [weak self] in
            guard let self, let strategy = self.engineLost() else { return }
            Task { await self.recoverEngine(strategy) }
        }
    }

    public var isBusy: Bool { [.scanning, .starting, .stopping].contains(phase) }

    /// Discord is open and depends on this app's engine.
    public var isDiscordConnected: Bool { port != nil && discordState == .proxied }

    // MARK: Actions

    public func turnOn() async {
        await turnOn(useSaved: true)
    }

    /// Turns on at login, trying again while there is no internet yet.
    public func turnOnAtLogin(retrySeconds: [Double] = AppModel.loginRetrySeconds) async {
        await turnOn()
        for seconds in retrySeconds {
            guard phase == .failed(.scanFailed) else { return }
            try? await Task.sleep(nanoseconds: UInt64(seconds * 1_000_000_000))
            guard phase == .failed(.scanFailed) else { return }
            await turnOn()
        }
    }

    /// Searches again, for example when the saved strategy stops working.
    public func rescan() async {
        await turnOn(useSaved: false)
    }

    /// Restarts Discord through the engine. Call only after the user agreed.
    public func confirmRestart() async {
        guard !isBusy, let port else { return }
        guard discord.isInstalled else { return fail(.discordMissing) }
        let mine = begin(.starting)
        let hasQuit = await discord.quit()
        guard mine == operation else { return }
        guard hasQuit else { return fail(.discordWontQuit) }
        await launchDiscord(port: port, mine)
    }

    /// Overtakes whatever is in progress, so the user can always leave.
    public func turnOff(quitDiscord: Bool) async {
        let mine = begin(.stopping)
        if quitDiscord {
            let hasQuit = await discord.quit()
            guard mine == operation else { return }
            guard hasQuit else { return fail(.discordWontQuit) }
        }
        stopEngine()
        phase = .off
        discordState = discord.state(port: nil)
    }

    /// Follows changes made outside this app, such as Discord opened from the Dock.
    public func refresh() {
        discordState = discord.state(port: port)
        guard port != nil else { return }
        switch (phase, discordState) {
        case (.running, .unproxied):
            phase = .needsRestart
        case (.needsRestart, .proxied), (.needsRestart, .notRunning), (.failed(.discordWontQuit), .notRunning):
            phase = .running
        case (.failed(let failure), .proxied) where failure != .discordWontQuit:
            phase = .running
        default:
            break
        }
    }

    // MARK: Turning on

    private func turnOn(useSaved: Bool) async {
        guard !isBusy else { return }
        guard discord.state(port: port) != .notInstalled else { return fail(.discordMissing) }
        let mine = begin(.scanning)
        if port == nil { hasRestartedEngine = false }
        let outcome = await findStrategy(useSaved: useSaved)
        guard mine == operation else { return }
        switch outcome {
        case .noneWorks: scanEnded(.noStrategy)
        case .failed: scanEnded(.scanFailed)
        case .found(let found): await use(found, mine)
        }
    }

    private func findStrategy(useSaved: Bool) async -> ScanOutcome {
        if useSaved, let saved = store.strategy {
            let outcome = await scanner.scan(only: saved)
            if outcome != .noneWorks { return outcome }
        }
        return await scanner.scan(only: nil)
    }

    /// A failed search must not take away a connection that is still up.
    private func scanEnded(_ failure: Failure) {
        guard port != nil else { return fail(failure) }
        rescanFailure = failure
        settle()
    }

    private func use(_ found: Strategy, _ mine: Int) async {
        store.strategy = found
        phase = .starting
        // Restarting an engine that already runs this strategy would only cut connections.
        if port == nil || strategy != found {
            guard await startEngine(found, mine) else { return }
        }
        guard let port else { return fail(.engineFailed) }
        if discord.state(port: port) == .notRunning {
            await launchDiscord(port: port, mine)
        } else {
            settle()
        }
    }

    /// Returns false if the engine did not start or the operation was overtaken.
    private func startEngine(_ found: Strategy, _ mine: Int) async -> Bool {
        let preferred = port ?? store.port
        port = nil
        strategy = found
        let started = try? await engine.start(found, preferredPort: preferred)
        guard mine == operation else { return false }
        guard let started else {
            stopEngine()
            fail(.engineFailed)
            return false
        }
        port = started
        store.port = started
        return true
    }

    private func launchDiscord(port: UInt16, _ mine: Int) async {
        // The engine may have died while Discord was closing.
        guard self.port == port else { return fail(.engineFailed) }
        do {
            try await discord.launch(port: port)
        } catch {
            if mine == operation { fail(.launchFailed) }
            return
        }
        guard mine == operation else { return }
        guard self.port == port else { return fail(.engineFailed) }
        phase = .running
        discordState = discord.state(port: port)
    }

    // MARK: Engine crashes

    /// Records that the engine died. Returns the strategy to restart it with, if any.
    private func engineLost() -> Strategy? {
        port = nil
        switch phase {
        case .running, .needsRestart:
            if !hasRestartedEngine, let strategy { return strategy }
            fail(.engineFailed)
        case .failed:
            fail(.engineFailed)
        case .off, .scanning, .starting, .stopping:
            // The operation in progress checks the port itself.
            break
        }
        return nil
    }

    /// Restarts only the engine: Discord may be closed because the user closed it.
    private func recoverEngine(_ strategy: Strategy) async {
        guard !isBusy else { return }
        hasRestartedEngine = true
        let mine = begin(.starting)
        if await startEngine(strategy, mine) { settle() }
    }

    // MARK: State

    private func begin(_ next: Phase) -> Int {
        operation += 1
        rescanFailure = nil
        phase = next
        return operation
    }

    /// Shows the state of a running engine.
    private func settle() {
        discordState = discord.state(port: port)
        phase = discordState == .unproxied ? .needsRestart : .running
    }

    private func stopEngine() {
        engine.stop()
        port = nil
    }

    private func fail(_ failure: Failure) {
        phase = .failed(failure)
    }
}
