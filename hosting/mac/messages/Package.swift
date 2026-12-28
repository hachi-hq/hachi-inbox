// swift-tools-version:6.1
// hachi-messages: what only Messages' own window can do (answer one message, react, edit, unsend, mark read, fetch a file
// from iCloud), done by driving Messages through macOS's accessibility. The work is Beeper's platform-imessage (MIT,
// https://github.com/beeper/platform-imessage), fixed to one commit; this package is only the door hachi-bridged knocks on.
import PackageDescription

let package = Package(
  name: "HachiMessages",
  platforms: [.macOS(.v13)],
  dependencies: [
    .package(url: "https://github.com/beeper/platform-imessage.git", revision: "c918debb75fb81bb2fb9c39830e1a972916987a5"),
  ],
  targets: [
    .executableTarget(
      name: "hachi-messages",
      dependencies: [
        .product(name: "IMessage", package: "platform-imessage"),
        .product(name: "PlatformSDK", package: "platform-imessage"),
      ],
      path: "Sources/HachiMessages",
      // Swift's own library for older macOS is copied to Contents/Frameworks by build.sh.
      linkerSettings: [.unsafeFlags(["-Xlinker", "-rpath", "-Xlinker", "@executable_path/../Frameworks"])]
    ),
  ],
  swiftLanguageModes: [.v5]
)
