import AppKit
import Darwin

public enum DiscordState: Equatable, Sendable {
    case notInstalled, notRunning
    /// Running through our engine.
    case proxied
    /// Running without our engine, for example opened from the Dock.
    case unproxied
}

@MainActor
public protocol DiscordControlling {
    /// False if Discord cannot be reopened, even if a copy is running.
    var isInstalled: Bool { get }
    func state(port: UInt16?) -> DiscordState
    func launch(port: UInt16) async throws
    /// Asks Discord to quit. Returns false if it is still running afterwards.
    func quit() async -> Bool
}

public enum DiscordError: Error { case notInstalled }

@MainActor
public final class DiscordClient: DiscordControlling {
    private static let bundleID = "com.hnc.Discord"
    private static let quitAttempts = 50
    private static let quitInterval: UInt64 = 200_000_000

    /// The port given to the last Discord this app opened.
    private var launchedPort: UInt16?

    public init() {}

    public var isInstalled: Bool { installedURL != nil }

    nonisolated static func proxyURL(port: UInt16) -> String { "http://127.0.0.1:\(port)" }

    /// Discord's updater reads these variables and ignores the argument below.
    nonisolated static func environment(port: UInt16) -> [String: String] {
        ["HTTPS_PROXY": proxyURL(port: port), "HTTP_PROXY": proxyURL(port: port)]
    }

    nonisolated static func arguments(port: UInt16) -> [String] {
        ["--proxy-server=\(proxyURL(port: port))"]
    }

    nonisolated static func usesProxy(arguments: [String], port: UInt16) -> Bool {
        arguments.contains(Self.arguments(port: port)[0])
    }

    public func state(port: UInt16?) -> DiscordState {
        let running = DiscordProcesses.running()
        if running.isEmpty { return installedURL == nil ? .notInstalled : .notRunning }
        guard let port else { return .unproxied }
        return running.allSatisfy { isProxied($0, port: port) } ? .proxied : .unproxied
    }

    private func isProxied(_ pid: pid_t, port: UInt16) -> Bool {
        if Self.usesProxy(arguments: ProcessArguments.read(pid: pid), port: port) { return true }
        // The updater takes the proxy from its environment, so its arguments prove nothing.
        let isUpdater = DiscordProcesses.path(of: pid).map(DiscordProcesses.isUpdater) ?? false
        return isUpdater && launchedPort == port
    }

    public func launch(port: UInt16) async throws {
        guard let url = installedURL else { throw DiscordError.notInstalled }
        launchedPort = port
        let configuration = NSWorkspace.OpenConfiguration()
        configuration.arguments = Self.arguments(port: port)
        configuration.environment = Self.environment(port: port)
        _ = try await NSWorkspace.shared.openApplication(at: url, configuration: configuration)
    }

    public func quit() async -> Bool {
        DiscordProcesses.running().forEach(Self.askToQuit)
        for _ in 0..<Self.quitAttempts {
            if DiscordProcesses.running().isEmpty { return true }
            try? await Task.sleep(nanoseconds: Self.quitInterval)
        }
        return DiscordProcesses.running().isEmpty
    }

    private static func askToQuit(_ pid: pid_t) {
        let app = NSRunningApplication(processIdentifier: pid)
        if let app, app.processIdentifier == pid, app.terminate() { return }
        // Discord also shuts down normally on SIGTERM.
        kill(pid, SIGTERM)
    }

    /// Prefers the installed launcher: Discord keeps a second, versioned copy
    /// in Application Support that must not be opened directly.
    private var installedURL: URL? {
        let home = FileManager.default.homeDirectoryForCurrentUser
        let candidates = [
            URL(fileURLWithPath: "/Applications/Discord.app"),
            home.appendingPathComponent("Applications/Discord.app"),
        ]
        return candidates.first { Bundle(url: $0)?.bundleIdentifier == Self.bundleID }
    }
}

/// Finds Discord by executable path. After Discord's updater relaunches it,
/// NSRunningApplication reports -1 instead of the real process identifier.
enum DiscordProcesses {
    private static let main = "/Discord.app/Contents/MacOS/Discord"
    private static let updater = "/Discord.app/Contents/Helpers/updater_bootstrap"
    private static let spareSlots = 64
    private static let pathCapacity = 4 * Int(MAXPATHLEN)

    static func running() -> [pid_t] {
        allPIDs().filter { path(of: $0).map(isDiscord) ?? false }
    }

    static func isDiscord(path: String) -> Bool {
        path.hasSuffix(main) || isUpdater(path: path)
    }

    static func isUpdater(path: String) -> Bool {
        path.hasSuffix(updater)
    }

    static func path(of pid: pid_t) -> String? {
        var buffer = [CChar](repeating: 0, count: pathCapacity)
        guard proc_pidpath(pid, &buffer, UInt32(buffer.count)) > 0 else { return nil }
        return String(cString: buffer)
    }

    private static func allPIDs() -> [pid_t] {
        let expected = Int(proc_listallpids(nil, 0))
        guard expected > 0 else { return [] }
        var pids = [pid_t](repeating: 0, count: expected + spareSlots)
        let found = Int(proc_listallpids(&pids, Int32(pids.count * MemoryLayout<pid_t>.stride)))
        return Array(pids.prefix(max(0, found)))
    }
}

enum ProcessArguments {
    /// Returns a process's arguments without its environment, or an empty list.
    static func read(pid: pid_t) -> [String] {
        var query = [CTL_KERN, KERN_PROCARGS2, pid]
        var size = 0
        guard sysctl(&query, 3, nil, &size, nil, 0) == 0, size > 0 else { return [] }
        var buffer = [UInt8](repeating: 0, count: size)
        guard sysctl(&query, 3, &buffer, &size, nil, 0) == 0 else { return [] }
        return parse(Array(buffer.prefix(size)))
    }

    /// Layout: argument count, executable path, zero padding, then arguments.
    static func parse(_ bytes: [UInt8]) -> [String] {
        let countSize = MemoryLayout<Int32>.size
        guard bytes.count > countSize else { return [] }
        let count = bytes.withUnsafeBytes { Int($0.loadUnaligned(as: Int32.self)) }
        guard count > 0 else { return [] }
        let afterPath = bytes[countSize...].drop { $0 != 0 }.drop { $0 == 0 }
        return afterPath
            .split(separator: 0, maxSplits: count, omittingEmptySubsequences: false)
            .prefix(count)
            .map { String(decoding: $0, as: UTF8.self) }
    }
}
