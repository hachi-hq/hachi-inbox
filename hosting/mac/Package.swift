// swift-tools-version:5.9
// Hachi Inbox for Mac: a menu bar app that runs the self-hosted inbox (j-inbox, hachi-bridged, hachi-supervise)
// on this Mac. Built from the command line by build.sh (no Xcode project). See README.md.
import PackageDescription

let package = Package(
  name: "HachiInbox",
  platforms: [.macOS(.v13)],
  dependencies: [
    .package(url: "https://github.com/sparkle-project/Sparkle", exact: "2.10.1"),
  ],
  targets: [
    // Everything that does not need AppKit: the child's environment, reading its log lines, the state.
    // Kept apart so that `swift test` can check it.
    .target(name: "InboxCore", path: "Sources/InboxCore"),
    .executableTarget(
      name: "HachiInbox",
      dependencies: ["InboxCore", .product(name: "Sparkle", package: "Sparkle")],
      path: "Sources/HachiInbox",
      // Sparkle.framework is copied to Contents/Frameworks by build.sh.
      linkerSettings: [.unsafeFlags(["-Xlinker", "-rpath", "-Xlinker", "@executable_path/../Frameworks"])]
    ),
    .testTarget(name: "InboxCoreTests", dependencies: ["InboxCore"], path: "Tests/InboxCoreTests"),
  ]
)
