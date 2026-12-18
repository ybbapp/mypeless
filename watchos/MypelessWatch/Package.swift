// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "MypelessWatchCore",
    platforms: [
        .macOS(.v14),
        .watchOS(.v11),
    ],
    products: [
        .library(name: "MypelessWatchCore", targets: ["MypelessWatchCore"]),
    ],
    targets: [
        .target(
            name: "MypelessWatchCore",
            path: "Sources/Core"
        ),
        .testTarget(
            name: "MypelessWatchCoreTests",
            dependencies: ["MypelessWatchCore"],
            path: "Tests/CoreTests"
        ),
    ]
)
