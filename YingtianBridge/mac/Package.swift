// swift-tools-version: 5.10
import PackageDescription

let package = Package(
    name: "YingtianBridge",
    platforms: [.macOS(.v14)],
    products: [.executable(name: "YingtianBridge", targets: ["YingtianBridge"])],
    targets: [
        .executableTarget(name: "YingtianBridge"),
        .testTarget(name: "BridgeTests", dependencies: ["YingtianBridge"]),
    ]
)
