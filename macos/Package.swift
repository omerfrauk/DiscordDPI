// swift-tools-version:5.9
import PackageDescription

let package = Package(
    name: "DiscordDPI",
    platforms: [.macOS(.v13)],
    targets: [
        .target(name: "DiscordDPICore"),
        .executableTarget(name: "DiscordDPI", dependencies: ["DiscordDPICore"]),
        .testTarget(name: "DiscordDPICoreTests", dependencies: ["DiscordDPICore"]),
    ]
)
