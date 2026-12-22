import Foundation
import Testing
@testable import DiscordDPICore

@MainActor
private final class FakeEngine: EngineControlling {
    var onUnexpectedExit: (@MainActor () -> Void)?
    var fails = false
    var starts: [(id: String, preferred: UInt16?)] = []
    var stops = 0

    func start(_ strategy: Strategy, preferredPort: UInt16?) async throws -> UInt16 {
        starts.append((strategy.id, preferredPort))
        if fails { throw EngineError.exitedEarly }
        return preferredPort ?? 5000
    }

    func stop() { stops += 1 }
}

/// Holds an operation at an await until the test lets it continue.
@MainActor
private final class Gate {
    private var waiting: CheckedContinuation<Void, Never>?

    func wait() async { await withCheckedContinuation { waiting = $0 } }

    func reached() async { while waiting == nil { await Task.yield() } }

    func open() {
        waiting?.resume()
        waiting = nil
    }
}

@MainActor
private final class FakeScanner: Scanning {
    var saved: ScanOutcome = .noneWorks
    var full: ScanOutcome = .found(Strategy(id: "new", args: []))
    var calls: [String] = []
    var gate: Gate?

    func scan(only: Strategy?) async -> ScanOutcome {
        calls.append(only?.id ?? "all")
        await gate?.wait()
        return only == nil ? full : saved
    }
}

@MainActor
private final class FakeDiscord: DiscordControlling {
    var current: DiscordState = .notRunning
    var agreesToQuit = true
    var launches: [UInt16] = []
    var quits = 0
    var isInstalled = true
    var quitGate: Gate?

    func state(port: UInt16?) -> DiscordState { current }

    func launch(port: UInt16) async throws {
        launches.append(port)
        current = .proxied
    }

    func quit() async -> Bool {
        quits += 1
        await quitGate?.wait()
        if agreesToQuit { current = .notRunning }
        return agreesToQuit
    }
}

@MainActor
@Suite(.serialized) final class AppModelTests {
    private let engine = FakeEngine()
    private let scanner = FakeScanner()
    private let discord = FakeDiscord()
    private let defaults: UserDefaults

    init() throws {
        let suite = "AppModelTests"
        defaults = try #require(UserDefaults(suiteName: suite))
        defaults.removePersistentDomain(forName: suite)
    }

    private func makeModel(saved: Strategy? = nil) -> AppModel {
        let store = SettingsStore(defaults: defaults)
        store.strategy = saved
        return AppModel(engine: engine, scanner: scanner, discord: discord, store: store)
    }

    private let old = Strategy(id: "old", args: [])

    @Test func firstRunScansSavesAndLaunches() async {
        let model = makeModel()
        await model.turnOn()
        #expect(model.phase == .running)
        #expect(scanner.calls == ["all"])
        #expect(discord.launches == [5000])
        #expect(SettingsStore(defaults: defaults).strategy?.id == "new")
    }

    @Test func workingSavedStrategySkipsFullScan() async {
        scanner.saved = .found(old)
        let model = makeModel(saved: old)
        await model.turnOn()
        #expect(scanner.calls == ["old"])
        #expect(engine.starts.map(\.id) == ["old"])
    }

    @Test func brokenSavedStrategyIsReplaced() async {
        let model = makeModel(saved: old)
        await model.turnOn()
        #expect(scanner.calls == ["old", "all"])
        #expect(SettingsStore(defaults: defaults).strategy?.id == "new")
    }

    @Test func unproxiedDiscordIsNotTouchedWithoutConsent() async {
        discord.current = .unproxied
        let model = makeModel()
        await model.turnOn()
        #expect(model.phase == .needsRestart)
        #expect(discord.quits == 0)
        await model.confirmRestart()
        #expect(discord.quits == 1)
        #expect(discord.launches == [5000])
        #expect(model.phase == .running)
    }

    @Test func discordRefusingToQuitIsReported() async {
        discord.current = .unproxied
        discord.agreesToQuit = false
        let model = makeModel()
        await model.turnOn()
        await model.confirmRestart()
        #expect(model.phase == .failed(.discordWontQuit))
        #expect(discord.launches.isEmpty)
    }

    private func crashEngine(_ model: AppModel) async {
        engine.onUnexpectedExit?()
        for _ in 0..<20 { await Task.yield() }
    }

    @Test func crashRestartsOnceOnSamePort() async {
        let model = makeModel()
        await model.turnOn()
        await crashEngine(model)
        #expect(model.phase == .running)
        #expect(engine.starts.last?.preferred == 5000)
        await crashEngine(model)
        #expect(model.phase == .failed(.engineFailed))
        #expect(engine.starts.count == 2)
    }

    @Test func crashDoesNotReopenAClosedDiscord() async {
        let model = makeModel()
        await model.turnOn()
        discord.current = .notRunning
        model.refresh()
        await crashEngine(model)
        #expect(model.phase == .running)
        #expect(discord.launches.count == 1)
    }

    @Test func crashWhileDiscordQuitsDoesNotLaunchOnADeadPort() async {
        discord.current = .unproxied
        let model = makeModel()
        await model.turnOn()
        let gate = Gate()
        discord.quitGate = gate
        let restart = Task { await model.confirmRestart() }
        await gate.reached()
        await crashEngine(model)
        gate.open()
        await restart.value
        #expect(model.phase == .failed(.engineFailed))
        #expect(discord.launches.isEmpty)
    }

    @Test func rescanWithSameResultKeepsTheConnection() async {
        let model = makeModel()
        await model.turnOn()
        await model.rescan()
        #expect(model.phase == .running)
        #expect(engine.starts.count == 1)
    }

    @Test func rescanWithNewResultReusesThePort() async {
        let model = makeModel()
        await model.turnOn()
        scanner.full = .found(old)
        await model.rescan()
        #expect(engine.starts.map(\.id) == ["new", "old"])
        #expect(engine.starts.last?.preferred == 5000)
        #expect(model.phase == .running)
    }

    @Test(arguments: [(ScanOutcome.failed, AppModel.Failure.scanFailed), (.noneWorks, .noStrategy)])
    func failedRescanKeepsTheConnection(outcome: ScanOutcome, failure: AppModel.Failure) async {
        let model = makeModel()
        await model.turnOn()
        scanner.full = outcome
        await model.rescan()
        #expect(model.phase == .running)
        #expect(model.isDiscordConnected)
        #expect(model.rescanFailure == failure)
    }

    @Test func turnOffOvertakesARescan() async {
        let model = makeModel()
        await model.turnOn()
        let gate = Gate()
        scanner.gate = gate
        let rescan = Task { await model.rescan() }
        await gate.reached()
        await model.turnOff(quitDiscord: true)
        #expect(model.phase == .off)
        gate.open()
        await rescan.value
        #expect(model.phase == .off)
        #expect(engine.starts.count == 1)
        #expect(discord.launches.count == 1)
    }

    @Test func nothingElseStartsWhileDiscordQuits() async {
        let model = makeModel()
        await model.turnOn()
        let gate = Gate()
        discord.quitGate = gate
        let off = Task { await model.turnOff(quitDiscord: true) }
        await gate.reached()
        #expect(model.isBusy)
        await model.rescan()
        gate.open()
        await off.value
        #expect(model.phase == .off)
        #expect(scanner.calls == ["all"])
    }

    @Test func refusalToQuitStaysVisibleUntilDiscordCloses() async {
        let model = makeModel()
        await model.turnOn()
        discord.agreesToQuit = false
        await model.turnOff(quitDiscord: true)
        model.refresh()
        #expect(model.phase == .failed(.discordWontQuit))
        discord.current = .notRunning
        model.refresh()
        #expect(model.phase == .running)
    }

    @Test func discordThatCannotBeReopenedIsNotClosed() async {
        discord.current = .unproxied
        discord.isInstalled = false
        let model = makeModel()
        await model.turnOn()
        await model.confirmRestart()
        #expect(model.phase == .failed(.discordMissing))
        #expect(discord.quits == 0)
    }

    @Test func loginRetriesUntilTheNetworkIsUp() async {
        scanner.full = .failed
        let model = makeModel()
        await model.turnOnAtLogin(retrySeconds: [0, 0])
        #expect(model.phase == .failed(.scanFailed))
        #expect(scanner.calls.count == 3)
        scanner.full = .noneWorks
        await model.turnOnAtLogin(retrySeconds: [0, 0])
        #expect(scanner.calls.count == 4)
    }

    @Test func failures() async {
        let cases: [(AppModel.Failure, () -> Void)] = [
            (.noStrategy, { self.scanner.full = .noneWorks }),
            (.scanFailed, { self.scanner.full = .failed }),
            (.engineFailed, { self.scanner.full = .found(self.old); self.engine.fails = true }),
            (.discordMissing, { self.discord.current = .notInstalled }),
        ]
        for (failure, arrange) in cases {
            arrange()
            let model = makeModel()
            await model.turnOn()
            #expect(model.phase == .failed(failure))
        }
    }

    @Test func turnOffStopsEngineAndLeavesDiscordAloneUnlessAsked() async {
        let model = makeModel()
        await model.turnOn()
        await model.turnOff(quitDiscord: false)
        #expect(model.phase == .off)
        #expect(discord.quits == 0)
        #expect(engine.stops > 0)
    }

    @Test func turnOffKeepsEngineWhenDiscordRefusesToQuit() async {
        let model = makeModel()
        await model.turnOn()
        discord.agreesToQuit = false
        let stopsBefore = engine.stops
        await model.turnOff(quitDiscord: true)
        #expect(model.phase == .failed(.discordWontQuit))
        #expect(engine.stops == stopsBefore)
    }

    @Test func refreshNoticesDiscordReopenedFromDock() async {
        let model = makeModel()
        await model.turnOn()
        discord.current = .unproxied
        model.refresh()
        #expect(model.phase == .needsRestart)
        discord.current = .proxied
        model.refresh()
        #expect(model.phase == .running)
    }

    @Test func rescanIgnoresSavedStrategy() async {
        scanner.saved = .found(old)
        let model = makeModel(saved: old)
        await model.rescan()
        #expect(scanner.calls == ["all"])
    }
}
