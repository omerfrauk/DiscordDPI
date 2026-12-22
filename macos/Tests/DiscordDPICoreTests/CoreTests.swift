import Foundation
import Testing
@testable import DiscordDPICore

@Suite(.serialized) final class ScanOutcomeTests {
    private let report = Data(#"{"winner":"tlsrec","strategies":[{"id":"split","args":["--split","1+s"],"ok":false},{"id":"tlsrec","args":["--tlsrec","1+s"],"ok":true}]}"#.utf8)

    @Test func winnerIsFound() {
        #expect(ScanOutcome.parse(exitCode: 0, output: report) == .found(Strategy(id: "tlsrec", args: ["--tlsrec", "1+s"])))
    }

    @Test func exitCodeTwoMeansNoneWorks() {
        #expect(ScanOutcome.parse(exitCode: 2, output: Data()) == .noneWorks)
    }

    @Test func unusableResultsAreFailures() {
        #expect(ScanOutcome.parse(exitCode: 1, output: report) == .failed)
        #expect(ScanOutcome.parse(exitCode: 0, output: Data("not json".utf8)) == .failed)
        #expect(ScanOutcome.parse(exitCode: 0, output: Data(#"{"strategies":[]}"#.utf8)) == .failed)
    }
}

@Suite(.serialized) final class DiscordClientTests {
    @Test func launchSettingsPointAtEngine() {
        #expect(DiscordClient.environment(port: 1081) == ["HTTPS_PROXY": "http://127.0.0.1:1081", "HTTP_PROXY": "http://127.0.0.1:1081"])
        #expect(DiscordClient.arguments(port: 1081) == ["--proxy-server=http://127.0.0.1:1081"])
    }

    @Test func onlyTheSamePortCountsAsProxied() {
        let arguments = ["Discord", "--proxy-server=http://127.0.0.1:1081"]
        #expect(DiscordClient.usesProxy(arguments: arguments, port: 1081))
        #expect(!DiscordClient.usesProxy(arguments: arguments, port: 108))
        #expect(!DiscordClient.usesProxy(arguments: ["Discord"], port: 1081))
    }

    @Test func readsArgumentsButNotEnvironment() throws {
        let child = Process()
        child.executableURL = URL(fileURLWithPath: "/bin/sleep")
        child.arguments = ["30"]
        child.environment = ["SECRET": "x"]
        try child.run()
        defer { child.terminate() }
        #expect(ProcessArguments.read(pid: child.processIdentifier) == ["/bin/sleep", "30"])
    }

    @Test func onlyDiscordItselfIsRecognised() {
        #expect(DiscordProcesses.isDiscord(path: "/Applications/Discord.app/Contents/MacOS/Discord"))
        #expect(DiscordProcesses.isDiscord(path: "/Users/a b/Library/Application Support/discord/app-0.0.1/Discord.app/Contents/MacOS/Discord"))
        #expect(DiscordProcesses.isDiscord(path: "/Applications/Discord.app/Contents/Helpers/updater_bootstrap"))
        #expect(!DiscordProcesses.isDiscord(path: "/x/Discord.app/Contents/Frameworks/Discord Helper.app/Contents/MacOS/Discord Helper"))
        #expect(!DiscordProcesses.isDiscord(path: "/Applications/DiscordDPI.app/Contents/MacOS/DiscordDPI"))
    }

    @Test func readsAProcessPath() {
        #expect(DiscordProcesses.path(of: getpid())?.hasPrefix("/") == true)
        #expect(DiscordProcesses.path(of: -1) == nil)
    }

    @Test func malformedArgumentsAreEmpty() {
        #expect(ProcessArguments.parse([]) == [])
        #expect(ProcessArguments.parse([1, 0, 0, 0]) == [])
    }
}

/// Run scripts/build-byedpi.sh first.
private struct MissingEngine: Error {}

@MainActor
@Suite(.serialized) final class EngineTests {
    private let strategy = Strategy(id: "tlsrec", args: ["--tlsrec", "1+s"])

    private func realEngine() throws -> Engine {
        let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
            .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        let binary = root.appendingPathComponent("third_party/byedpi/ciadpi")
        guard FileManager.default.isExecutableFile(atPath: binary.path) else {
            throw MissingEngine()
        }
        return Engine(binary: binary)
    }

    private func eventually(_ condition: () -> Bool) async -> Bool {
        for _ in 0..<60 {
            if condition() { return true }
            try? await Task.sleep(nanoseconds: 50_000_000)
        }
        return condition()
    }

    private func enginePID(port: UInt16) -> pid_t? {
        let finder = Process()
        let output = Pipe()
        finder.executableURL = URL(fileURLWithPath: "/usr/bin/pgrep")
        finder.arguments = ["-x", "ciadpi"]
        finder.standardOutput = output
        try? finder.run()
        let text = String(decoding: output.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        return text.split(separator: "\n").compactMap { pid_t($0) }
            .first { ProcessArguments.read(pid: $0).contains(String(port)) }
    }

    @Test func argumentsStayOnLoopback() {
        #expect(Engine.arguments(for: strategy, port: 1081) == ["--tlsrec", "1+s", "-i", "127.0.0.1", "-p", "1081", "-G"])
    }

    @Test func startsAndStops() async throws {
        let engine = try realEngine()
        var exits = 0
        engine.onUnexpectedExit = { exits += 1 }
        let port = try await engine.start(strategy, preferredPort: nil)
        #expect(LoopbackPort.accepts(port))
        engine.stop()
        let closed = await eventually { !LoopbackPort.accepts(port) }
        #expect(closed)
        try await Task.sleep(nanoseconds: 200_000_000)
        #expect(exits == 0)
    }

    @Test func reportsCrashAndRestartsOnSamePort() async throws {
        let engine = try realEngine()
        var exits = 0
        engine.onUnexpectedExit = { exits += 1 }
        let port = try await engine.start(strategy, preferredPort: nil)
        kill(try #require(enginePID(port: port)), SIGKILL)
        let reported = await eventually { exits == 1 }
        #expect(reported)
        let again = try await engine.start(strategy, preferredPort: port)
        #expect(again == port)
        engine.stop()
    }

    @Test func restartingARunningEngineKeepsItsPort() async throws {
        let engine = try realEngine()
        let port = try await engine.start(strategy, preferredPort: nil)
        for _ in 0..<5 {
            #expect(try await engine.start(strategy, preferredPort: port) == port)
        }
        engine.stop()
    }

    @Test func stopCancelsAStartInProgress() async throws {
        let engine = try realEngine()
        let port = try await engine.start(strategy, preferredPort: nil)
        let restart = Task { try await engine.start(self.strategy, preferredPort: port) }
        await Task.yield()
        engine.stop()
        await #expect(throws: EngineError.exitedEarly) { try await restart.value }
        #expect(await eventually { !LoopbackPort.accepts(port) })
    }

    @Test func busyPreferredPortFallsBack() async throws {
        let first = try realEngine()
        let second = try realEngine()
        let port = try await first.start(strategy, preferredPort: nil)
        let other = try await second.start(strategy, preferredPort: port)
        #expect(port != other)
        first.stop()
        second.stop()
    }

    @Test func earlyExitAndMissingBinaryAreErrors() async {
        await assertThrows(.exitedEarly, Engine(binary: URL(fileURLWithPath: "/usr/bin/false")))
        await assertThrows(.couldNotStart, Engine(binary: URL(fileURLWithPath: "/nonexistent")))
    }

    private func assertThrows(_ expected: EngineError, _ engine: Engine) async {
        do {
            _ = try await engine.start(strategy, preferredPort: nil)
            Issue.record("expected \(expected)")
        } catch {
            #expect(error as? EngineError == expected)
        }
    }
}

@MainActor
@Suite struct ScannerTests {
    /// Runs the scanner against a script that stands in for `probe`.
    private func scan(script: String, only: Strategy?) async throws -> ScanOutcome {
        let probe = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try "#!/bin/sh\n\(script)".write(to: probe, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: probe.path)
        defer { try? FileManager.default.removeItem(at: probe) }
        let unused = URL(fileURLWithPath: "/unused")
        return await Scanner(probe: probe, engine: unused, strategies: unused).scan(only: only)
    }

    @Test func passesOnlyTheRequestedStrategy() async throws {
        let strategy = Strategy(id: "x", args: ["--split", "1+s"])
        // $5 is the strategy list; its entries double as the report's.
        let script = #"printf '{"winner":"x","strategies":%s}' "$(cat "$5")""#
        #expect(try await scan(script: script, only: strategy) == .found(strategy))
    }

    @Test func reportsExitCodes() async throws {
        #expect(try await scan(script: "exit 2", only: nil) == .noneWorks)
        #expect(try await scan(script: "exit 1", only: nil) == .failed)
    }

    @Test func missingProbeIsAFailure() async {
        let missing = URL(fileURLWithPath: "/nonexistent")
        #expect(await Scanner(probe: missing, engine: missing, strategies: missing).scan(only: nil) == .failed)
    }
}
