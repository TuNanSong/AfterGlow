// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "AfterGlowCompanion",
    platforms: [
        .macOS(.v13)
    ],
    products: [
        .executable(name: "AfterGlowCompanion", targets: ["AfterGlowCompanion"]),
    ],
    targets: [
        .executableTarget(
            name: "AfterGlowCompanion",
            path: "Sources/AfterGlowCompanion",
            linkerSettings: [
                .linkedFramework("AppKit"),
                .linkedFramework("SwiftUI"),
                .linkedFramework("EventKit"),
                .linkedFramework("LocalAuthentication"),
                .linkedFramework("UserNotifications"),
            ]
        ),
        .testTarget(
            name: "AfterGlowCompanionTests",
            dependencies: ["AfterGlowCompanion"]
        ),
    ]
)
