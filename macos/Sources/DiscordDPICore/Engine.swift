import Darwin
import Foundation

@MainActor
public protocol EngineControlling: AnyObject {
    var onUnexpectedExit: (@MainActor () -> Void)? { get set }
    /// Starts the engine and returns its port once it accepts connections.
    func start(_ strategy: Strategy, preferredPort: UInt16?) async throws -> UInt16
    func stop()
}

public enum EngineError: Error, Equatable {
    case noFreePort, couldNotStart, exitedEarly, notReady
}

/// Runs ByeDPI as a proxy that only this Mac can reach.
@MainActor
public final class Engine: EngineControlling {
    public var onUnexpectedExit: (@MainActor () -> Void)?

    private let binary: URL
    private var process: Process?
    private var lifeline: Pipe?
    /// The last stopped process, which holds its port until it has exited.
    private var retiring: Process?
    /// Changes on every stop, so a start that was overtaken can tell.
    private var epoch = 0

    private static let exitAttempts = 100
    private static let exitInterval: UInt64 = 20_000_000
    private static let readyAttempts = 60
    private static let readyInterval: UInt64 = 50_000_000

    /// Kills ByeDPI when standard input closes, so it cannot outlive this app
    /// even if the app is force quit. ByeDPI acts on SIGTERM only after its next
    /// connection and keeps no state, so it is killed outright.
    private static let supervisor = """
    exec 3<&0
    "$0" "$@" </dev/null 3<&- >/dev/null 2>&1 &
    engine=$!
    (cat <&3 >/dev/null 2>&1; kill -9 "$engine" 2>/dev/null) &
    wait "$engine"
    """

    public init(binary: URL) {
        self.binary = binary
    }

    nonisolated static func arguments(for strategy: Strategy, port: UInt16) -> [String] {
        strategy.args + ["-i", "127.0.0.1", "-p", String(port), "-G"]
    }

    public func start(_ strategy: Strategy, preferredPort: UInt16?) async throws -> UInt16 {
        stop()
        let mine = epoch
        await waitForRetiring()
        guard mine == epoch else { throw EngineError.exitedEarly }
        guard let port = LoopbackPort.pick(preferred: preferredPort) else { throw EngineError.noFreePort }
        let started = try launch(arguments: Self.arguments(for: strategy, port: port))
        for _ in 0..<Self.readyAttempts {
            guard process === started, started.isRunning else {
                discard(started)
                throw EngineError.exitedEarly
            }
            if LoopbackPort.accepts(port) {
                watch(started)
                return port
            }
            try? await Task.sleep(nanoseconds: Self.readyInterval)
        }
        discard(started)
        throw EngineError.notReady
    }

    public func stop() {
        epoch += 1
        if let process { retiring = process }
        process = nil
        try? lifeline?.fileHandleForWriting.close()
        lifeline = nil
    }

    private func waitForRetiring() async {
        for _ in 0..<Self.exitAttempts {
            guard let retiring, retiring.isRunning else { break }
            try? await Task.sleep(nanoseconds: Self.exitInterval)
        }
        if retiring?.isRunning != true { retiring = nil }
    }

    private func launch(arguments: [String]) throws -> Process {
        guard FileManager.default.isExecutableFile(atPath: binary.path) else { throw EngineError.couldNotStart }
        let pipe = Pipe()
        let child = Process()
        child.executableURL = URL(fileURLWithPath: "/bin/sh")
        child.arguments = ["-c", Self.supervisor, binary.path] + arguments
        child.standardInput = pipe
        child.standardOutput = FileHandle.nullDevice
        child.standardError = FileHandle.nullDevice
        do { try child.run() } catch { throw EngineError.couldNotStart }
        process = child
        lifeline = pipe
        return child
    }

    private func discard(_ child: Process) {
        if process === child { stop() }
    }

    private func watch(_ child: Process) {
        Task.detached { [weak self] in
            child.waitUntilExit()
            await self?.exited(child)
        }
    }

    private func exited(_ child: Process) {
        // After stop() the process is no longer ours, so its exit is expected.
        guard process === child else { return }
        stop()
        onUnexpectedExit?()
    }
}

enum LoopbackPort {
    /// Returns the preferred port if it is free, otherwise any free port.
    static func pick(preferred: UInt16?) -> UInt16? {
        if let preferred, preferred != 0, let port = bindable(preferred) { return port }
        return bindable(0)
    }

    static func accepts(_ port: UInt16) -> Bool {
        withSocket(port) { descriptor, address, length in
            connect(descriptor, address, length) == 0 ? port : nil
        } != nil
    }

    private static func bindable(_ port: UInt16) -> UInt16? {
        withSocket(port) { descriptor, address, length in
            var reuse: Int32 = 1
            setsockopt(descriptor, SOL_SOCKET, SO_REUSEADDR, &reuse, socklen_t(MemoryLayout<Int32>.size))
            guard bind(descriptor, address, length) == 0 else { return nil }
            var bound = sockaddr_in()
            var size = socklen_t(MemoryLayout<sockaddr_in>.size)
            let result = withUnsafeMutablePointer(to: &bound) {
                $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { getsockname(descriptor, $0, &size) }
            }
            return result == 0 ? UInt16(bigEndian: bound.sin_port) : nil
        }
    }

    private static func withSocket(
        _ port: UInt16,
        _ body: (Int32, UnsafePointer<sockaddr>, socklen_t) -> UInt16?
    ) -> UInt16? {
        let descriptor = socket(AF_INET, SOCK_STREAM, 0)
        guard descriptor >= 0 else { return nil }
        defer { close(descriptor) }
        var address = sockaddr_in()
        address.sin_family = sa_family_t(AF_INET)
        address.sin_port = port.bigEndian
        address.sin_addr.s_addr = inet_addr("127.0.0.1")
        return withUnsafePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                body(descriptor, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
    }
}
