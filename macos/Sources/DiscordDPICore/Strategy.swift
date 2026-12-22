import Foundation

/// A ByeDPI configuration that can be tried on the current network.
public struct Strategy: Codable, Equatable, Sendable {
    public let id: String
    public let args: [String]

    public init(id: String, args: [String]) {
        self.id = id
        self.args = args
    }
}

public enum ScanOutcome: Equatable, Sendable {
    case found(Strategy)
    case noneWorks
    /// The scan itself could not run, for example without internet access.
    case failed

    private struct Report: Decodable {
        let winner: String?
        let strategies: [Strategy]
    }

    private static let exitFound: Int32 = 0
    private static let exitNoneWorks: Int32 = 2

    /// Reads the result of `probe scan`.
    public static func parse(exitCode: Int32, output: Data) -> ScanOutcome {
        if exitCode == exitNoneWorks { return .noneWorks }
        guard exitCode == exitFound,
              let report = try? JSONDecoder().decode(Report.self, from: output),
              let winner = report.strategies.first(where: { $0.id == report.winner })
        else { return .failed }
        return .found(winner)
    }
}
