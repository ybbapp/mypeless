// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Mobileapp",
    platforms: [.iOS(.v15), .macOS(.v13)],
    products: [.library(name: "Mobileapp", type: .dynamic, targets: ["Mobileapp"])],
    dependencies: [],
    targets: [
        .target(name: "Mobileapp"),
    ],
    swiftLanguageModes: [.v5]
)
