import Foundation

@MainActor
public protocol Scanning {
    /// Tries one strategy, or every known strategy when `only` is nil.
    func scan(only: Strategy?) async -> ScanOutcome
}

/// Finds a working strategy with the bundled `probe scan` tool.
@MainActor
public final class Scanner: Scanning {
    private struct Entry: Encodable {
        let id: String
        let platforms = ["darwin"]
        let args: [String]
    }

    private let probe: URL
    private let engine: URL
    private let strategies: URL

    public init(probe: URL, engine: URL, strategies: URL) {
        self.probe = probe
        self.engine = engine
        self.strategies = strategies
    }

    public func scan(only: Strategy?) async -> ScanOutcome {
        guard let only else { return await run(list: strategies) }
        let list = FileManager.default.temporaryDirectory.appendingPathComponent("\(UUID().uuidString).json")
        defer { try? FileManager.default.removeItem(at: list) }
        do {
            try JSONEncoder().encode([Entry(id: only.id, args: only.args)]).write(to: list)
        } catch {
            return .failed
        }
        return await run(list: list)
    }

    private func run(list: URL) async -> ScanOutcome {
        let arguments = ["scan", "--engine", engine.path, "--strategies", list.path]
        let probe = probe
        return await Task.detached {
            let child = Process()
            let output = Pipe()
            child.executableURL = probe
            child.arguments = arguments
            child.standardInput = FileHandle.nullDevice
            child.standardOutput = output
            child.standardError = FileHandle.nullDevice
            do { try child.run() } catch { return ScanOutcome.failed }
            let data = output.fileHandleForReading.readDataToEndOfFile()
            child.waitUntilExit()
            return ScanOutcome.parse(exitCode: child.terminationStatus, output: data)
        }.value
    }
}
