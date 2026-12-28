import Foundation
import XCTest
@testable import InboxCore

final class SettingsTests: XCTestCase {
  func testReadsInfoPlist() throws {
    let s = try InboxSettings(info: ["HachiCloudURL": "https://dev.hachi.im/", "HachiFolderName": "Hachi Inbox Dev"])
    XCTAssertEqual(s.cloudURL.absoluteString, "https://dev.hachi.im")
    XCTAssertEqual(s.pairURL.absoluteString, "https://dev.hachi.im/pair")
    XCTAssertEqual(s.networks, "whatsapp,instagram,linkedin,messenger,twitter,imessage")
    XCTAssertEqual(s.bridgedPort, 23375)
  }

  func testRefusesBadSettings() {
    XCTAssertThrowsError(try InboxSettings(info: ["HachiFolderName": "x"]))
    XCTAssertThrowsError(try InboxSettings(info: ["HachiCloudURL": "http://app.hachi.im", "HachiFolderName": "x"]))
    XCTAssertThrowsError(try InboxSettings(info: ["HachiCloudURL": "https://app.hachi.im", "HachiFolderName": "a/b"]))
    // Telegram's app hash is never shipped in the app.
    XCTAssertThrowsError(try InboxSettings(info: ["HachiCloudURL": "https://app.hachi.im", "HachiFolderName": "x", "HachiNetworks": "whatsapp,telegram"]))
  }
}

final class EnvironmentTests: XCTestCase {
  func testContainerEnvironmentWithMacFolders() throws {
    let s = try InboxSettings(info: ["HachiCloudURL": "https://app.hachi.im", "HachiFolderName": "Hachi Inbox"])
    let p = InboxPaths(home: URL(fileURLWithPath: "/Users/me"), folderName: "Hachi Inbox")
    let env = ChildEnvironment.make(settings: s, paths: p, programs: URL(fileURLWithPath: "/Applications/Hachi Inbox.app/Contents/MacOS"), port: 23375, inherited: ["USER": "me", "SECRET": "x", "HOME": "/Users/me"])
    let data = "/Users/me/Library/Application Support/Hachi Inbox"
    XCTAssertEqual(env["J_INBOX_HOSTED"], "1")
    XCTAssertEqual(env["HACHI_INSTALL_KIND"], "mac")
    XCTAssertEqual(env["HACHI_ENGINE"], "bridged")
    XCTAssertEqual(env["BUN_JSC_useDFGJIT"], "0")
    XCTAssertEqual(env["BUN_JSC_useFTLJIT"], "0")
    XCTAssertEqual(env["HACHI_BRIDGED_NETWORKS"], "whatsapp,instagram,linkedin,messenger,twitter,imessage")
    XCTAssertEqual(env["HOME"], data + "/home")
    XCTAssertEqual(env["TMPDIR"], data + "/tmp")
    XCTAssertEqual(env["XDG_STATE_HOME"], data + "/home/.local/state")
    XCTAssertEqual(env["J_INBOX_DATA_DIR"], data + "/connector")
    XCTAssertEqual(env["J_INBOX_BRIDGED_DATA_DIR"], data + "/bridged")
    XCTAssertEqual(env["J_INBOX_BRIDGED_URL"], "http://127.0.0.1:23375")
    XCTAssertEqual(env["HACHI_BRIDGED_BIN"], "/Applications/Hachi Inbox.app/Contents/MacOS/hachi-bridged")
    XCTAssertEqual(env["HACHI_SUPERVISE_BIN"], "/Applications/Hachi Inbox.app/Contents/MacOS/hachi-supervise")
    // Task #414: the sign-in window, where build.sh puts it.
    XCTAssertEqual(env["HACHI_SIGNIN_WINDOW"], "/Applications/Hachi Inbox.app/Contents/Helpers/Hachi Sign-in.app/Contents/MacOS/Hachi Sign-in")
    XCTAssertEqual(env["HACHI_CLOUD_URL"], "https://app.hachi.im")
    XCTAssertEqual(env["PATH"], "/Applications/Hachi Inbox.app/Contents/MacOS:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin")
    XCTAssertEqual(env["USER"], "me")
    XCTAssertNil(env["SECRET"])
    XCTAssertNil(env["J_INBOX_CONFIG_DIR"])
  }
}

final class MessagesTests: XCTestCase {
  private func version(_ major: Int, _ minor: Int) -> OperatingSystemVersion { OperatingSystemVersion(majorVersion: major, minorVersion: minor, patchVersion: 0) }

  func testStates() {
    XCTAssertEqual(MessagesAccess.state(on: false, canRead: true, sendRefused: false, askControl: true), .off)
    XCTAssertEqual(MessagesAccess.state(on: true, canRead: false, sendRefused: false, askControl: true), .needsAccess)
    XCTAssertEqual(MessagesAccess.state(on: true, canRead: true, sendRefused: false, askControl: false), .on)
    XCTAssertEqual(MessagesAccess.state(on: true, canRead: true, sendRefused: false, askControl: true), .needsControl)
    XCTAssertEqual(MessagesAccess.state(on: true, canRead: true, sendRefused: true, askControl: true), .cannotSend)
  }

  // macOS quits the app when Full Disk Access is turned on, sometimes after the app could already read (2026-12-23).
  func testOpensAgainAfterMacOSQuitIt() {
    let now = Date()
    XCTAssertTrue(MessagesAccess.reopens(.needsAccess, accessCame: nil, now: now))
    XCTAssertTrue(MessagesAccess.reopens(.on, accessCame: now.addingTimeInterval(-3), now: now))
    XCTAssertFalse(MessagesAccess.reopens(.on, accessCame: nil, now: now))
    XCTAssertFalse(MessagesAccess.reopens(.on, accessCame: now.addingTimeInterval(-3600), now: now))
  }

  func testReadsOnlyAFileItMayOpen() throws {
    let home = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: home) }
    let file = MessagesAccess.database(home: home)
    XCTAssertFalse(MessagesAccess.canRead(file))
    try FileManager.default.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true)
    try Data().write(to: file)
    XCTAssertTrue(MessagesAccess.canRead(file))
    try FileManager.default.setAttributes([.posixPermissions: 0], ofItemAtPath: file.path)
    XCTAssertFalse(MessagesAccess.canRead(file))
  }

  // macOS 27.3 dropped the link to Full Disk Access and no longer lists the app there. The others were tried on 27.3 too.
  func testWhereTheSettingIs() {
    for v in [version(13, 0), version(26, 6), version(27, 2)] {
      XCTAssertFalse(MessagesAccess.addsByHand(v))
      XCTAssertTrue(MessagesAccess.settingsURL(v).absoluteString.hasSuffix("?Privacy_AllFiles"))
    }
    for v in [version(27, 3), version(28, 0)] {
      XCTAssertTrue(MessagesAccess.addsByHand(v))
      XCTAssertTrue(MessagesAccess.settingsURL(v).absoluteString.hasSuffix("?Privacy_FilesAndFolders"))
    }
  }

  func testTurnedOnWhereTheEngineLooks() {
    let p = InboxPaths(home: URL(fileURLWithPath: "/Users/me"), folderName: "Hachi Inbox")
    XCTAssertEqual(p.messagesOn.path, "/Users/me/Library/Application Support/Hachi Inbox/bridged/imessage-on")
    XCTAssertEqual(p.messagesNames.path, "/Users/me/Library/Application Support/Hachi Inbox/bridged/imessage-names.json")
  }

  // The form hachi-bridged reads (readNamesFile), for this user only.
  func testNamesForTheEngine() throws {
    let file = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: file) }
    XCTAssertFalse(MessagesNames.closed(file))
    let cards = [NameCard(first: "Ana", last: "Example", nick: "", org: "", to: ["+15550100001"]), NameCard(first: "No", last: "Address", nick: "", org: "", to: [])]
    XCTAssertTrue(try MessagesNames.write(cards, to: file))
    XCTAssertFalse(try MessagesNames.write(cards, to: file))
    XCTAssertEqual(String(data: try Data(contentsOf: file), encoding: .utf8), #"[{"first":"Ana","last":"Example","nick":"","org":"","to":["+15550100001"]}]"#)
    XCTAssertEqual(try FileManager.default.attributesOfItem(atPath: file.path)[.posixPermissions] as? Int, 0o600)
    try FileManager.default.setAttributes([.posixPermissions: 0], ofItemAtPath: file.path)
    XCTAssertTrue(MessagesNames.closed(file))
  }
}

final class LogLineTests: XCTestCase {
  let pair = URL(string: "https://dev.hachi.im/pair")!

  func testPairingCode() {
    let l = "[connector] 2026-12-01T22:40:00.000Z Open https://dev.hachi.im/pair and enter the code BCDF-GHJK to link this inbox to your Hachi account (the code works for 10 minutes)."
    XCTAssertEqual(LogLine.parse(l, pairURL: pair), .pairingCode(code: "BCDF-GHJK", minutes: 10))
  }

  func testRefusesCodesFromElsewhere() {
    // Another cloud's page.
    XCTAssertNil(LogLine.parse("[connector] 2026-12-01T22:40:00.000Z Open https://evil.example/pair and enter the code BCDF-GHJK to link this inbox to your Hachi account (the code works for 10 minutes).", pairURL: pair))
    // Another program's line, or text inside a line.
    XCTAssertNil(LogLine.parse("[bridged] 2026-12-01T22:40:00.000Z Open https://dev.hachi.im/pair and enter the code BCDF-GHJK to link this inbox to your Hachi account (the code works for 10 minutes).", pairURL: pair))
    XCTAssertNil(LogLine.parse("[connector] msg: [connector] 2026-12-01T22:40:00.000Z Open https://dev.hachi.im/pair and enter the code BCDF-GHJK to link this inbox to your Hachi account (the code works for 10 minutes).", pairURL: pair))
    // Not a code's letters (vowels are never in one).
    XCTAssertNil(LogLine.parse("[connector] 2026-12-01T22:40:00.000Z Open https://dev.hachi.im/pair and enter the code ABCD-EFGH to link this inbox to your Hachi account (the code works for 10 minutes).", pairURL: pair))
  }

  func testLinkedAndUnlinked() {
    XCTAssertEqual(LogLine.parse("[connector] 2026-12-01T22:41:00.000Z j-inbox: this inbox is linked to your Hachi account at dev.hachi.im.", pairURL: pair), .linked)
    XCTAssertEqual(LogLine.parse("[connector] 2026-12-01T22:41:00.000Z j-inbox: this inbox is no longer linked to your Hachi account (it was removed in Hachi). It asks for a new code now.", pairURL: pair), .unlinked)
  }

  func testRetry() {
    XCTAssertEqual(LogLine.parse("[connector] 2026-12-03T08:28:04.374Z j-inbox: could not link this inbox: The cloud refused to start pairing (RATE_LIMITED). Trying again in 30 s.", pairURL: pair), .pairingRetry(message: "The cloud refused to start pairing (RATE_LIMITED)."))
    XCTAssertEqual(LogLine.parse("[connector] 2026-12-03T08:28:04.374Z j-inbox: the code was declined in Hachi. A new one in 60 s.", pairURL: pair), .pairingRetry(message: "the code was declined in Hachi"))
    var t = StatusTracker()
    t.apply(.pairingRetry(message: "x"), now: Date())
    XCTAssertEqual(t.status(runner: .running, linkedOnDisk: false, connected: false), .waitingForCode(message: "x"))
    t.apply(.pairingCode(code: "BCDF-GHJK", minutes: 10), now: Date(timeIntervalSince1970: 0))
    XCTAssertEqual(t.status(runner: .running, linkedOnDisk: false, connected: false), .waitingToLink(code: "BCDF-GHJK", expires: Date(timeIntervalSince1970: 600)))
  }

  func testRunnerMessages() {
    XCTAssertEqual(LogLine.runnerReason("2026-12-01T22:40:00.000Z j-inbox hosted: The data key at /x/data-key is missing"), "The data key at /x/data-key is missing")
    // hachi-supervise replaces `hosted run`: its giving up is the reason.
    XCTAssertEqual(LogLine.runnerReason("2026-12-01T22:40:00.000Z supervisor: every process keeps failing (5 times in a row each); stopping"), "every process keeps failing (5 times in a row each); stopping")
    XCTAssertEqual(LogLine.runnerReason("hachi-supervise: HACHI_SUPERVISE_SPEC is not set"), "HACHI_SUPERVISE_SPEC is not set")
    // Progress lines of a normal start are never shown as the reason it stopped.
    XCTAssertNil(LogLine.runnerReason("2026-12-01T22:40:00.000Z j-inbox hosted: self-hosted; the data key is /x/data-key"))
    XCTAssertNil(LogLine.runnerReason("2026-12-01T22:40:00.000Z j-inbox hosted 0.2.2+1a2b3c4: handing over to hachi-supervise"))
    XCTAssertNil(LogLine.runnerReason("2026-12-01T22:40:00.000Z supervisor: started bridged (pid 72318)"))
    XCTAssertNil(LogLine.runnerReason("2026-12-01T22:40:00.000Z supervisor: connector has nothing to do yet; waiting for its files to change"))
    // A program's own line is not the runner's.
    XCTAssertNil(LogLine.runnerReason("[connector] 2026-12-01T22:40:00.000Z j-inbox hosted: x"))
    XCTAssertNil(LogLine.runnerReason("[bridged] 2026-12-01T22:40:00.000Z supervisor: x"))
  }
}

final class StatusTests: XCTestCase {
  func testStates() {
    var t = StatusTracker()
    let now = Date(timeIntervalSince1970: 1000)
    XCTAssertEqual(t.status(runner: .starting, linkedOnDisk: false, connected: false), .starting)
    XCTAssertEqual(t.status(runner: .running, linkedOnDisk: false, connected: false), .starting)
    t.apply(.pairingCode(code: "BCDF-GHJK", minutes: 10), now: now)
    XCTAssertEqual(t.status(runner: .running, linkedOnDisk: false, connected: false), .waitingToLink(code: "BCDF-GHJK", expires: now.addingTimeInterval(600)))
    t.apply(.pairingCode(code: "MNPQ-RSTV", minutes: 10), now: now.addingTimeInterval(600))
    XCTAssertEqual(t.status(runner: .running, linkedOnDisk: false, connected: false), .waitingToLink(code: "MNPQ-RSTV", expires: now.addingTimeInterval(1200)))
    t.apply(.linked, now: now)
    XCTAssertEqual(t.status(runner: .running, linkedOnDisk: false, connected: false), .linked(connected: false))
    XCTAssertEqual(t.status(runner: .running, linkedOnDisk: true, connected: true), .linked(connected: true))
    XCTAssertEqual(t.status(runner: .failed("boom"), linkedOnDisk: true, connected: true), .failed(message: "boom"))
    t.apply(.unlinked, now: now)
    XCTAssertEqual(t.status(runner: .running, linkedOnDisk: false, connected: false), .starting)
  }

  func testBackoff() {
    var b = Backoff()
    XCTAssertEqual(b.exited(after: 1), 2)
    XCTAssertEqual(b.exited(after: 1), 4)
    XCTAssertFalse(b.showsError)
    XCTAssertEqual(b.exited(after: 1), 8)
    XCTAssertTrue(b.showsError)
    for _ in 0..<10 { _ = b.exited(after: 1) }
    XCTAssertEqual(b.delay, 60)
    XCTAssertEqual(b.exited(after: 120), 2)
    XCTAssertFalse(b.showsError)
  }

  func testLinkFiles() throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent("inbox-core-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    let config = dir.appendingPathComponent("config.json")
    let state = dir.appendingPathComponent("state.json")
    XCTAssertFalse(LinkFiles.isLinked(configFile: config))
    try #"{"cloudURL":"https://dev.hachi.im"}"#.write(to: config, atomically: true, encoding: .utf8)
    XCTAssertFalse(LinkFiles.isLinked(configFile: config))
    try #"{"cloudURL":"https://dev.hachi.im","deviceID":"dev_1"}"#.write(to: config, atomically: true, encoding: .utf8)
    XCTAssertTrue(LinkFiles.isLinked(configFile: config))
    try #"{"v":1,"pid":\#(getpid()),"cloud":{"status":"connected"},"beeper":{}}"#.write(to: state, atomically: true, encoding: .utf8)
    XCTAssertTrue(LinkFiles.isConnected(stateFile: state))
    XCTAssertFalse(LinkFiles.isConnected(stateFile: state, alive: { _ in false }))
    try #"{"v":1,"pid":\#(getpid()),"cloud":{"status":"disconnected"},"beeper":{}}"#.write(to: state, atomically: true, encoding: .utf8)
    XCTAssertFalse(LinkFiles.isConnected(stateFile: state))
  }

  func testPorts() {
    let p = Ports.pick(preferred: 23999)
    XCTAssertTrue(p > 0)
  }
}

final class LoginDefaultTests: XCTestCase {
  func testTurnsOnOnceFromARealPlace() {
    let app = "/Applications/Hachi Inbox.app"
    XCTAssertTrue(LoginDefault.shouldTurnOn(done: false, alreadyOn: false, appPath: app, onReadOnlyVolume: false))
    XCTAssertTrue(LoginDefault.countsAsFirstLaunch(appPath: app, onReadOnlyVolume: false))
    // Turned off by the owner after the first launch: stays off.
    XCTAssertFalse(LoginDefault.shouldTurnOn(done: true, alreadyOn: false, appPath: app, onReadOnlyVolume: false))
    XCTAssertFalse(LoginDefault.shouldTurnOn(done: false, alreadyOn: true, appPath: app, onReadOnlyVolume: false))
  }

  func testNotFromTheDMGOrATranslocatedCopy() {
    let dmg = "/Volumes/Hachi Inbox/Hachi Inbox.app"
    XCTAssertFalse(LoginDefault.shouldTurnOn(done: false, alreadyOn: false, appPath: dmg, onReadOnlyVolume: true))
    XCTAssertFalse(LoginDefault.countsAsFirstLaunch(appPath: dmg, onReadOnlyVolume: true))
    let moved = "/private/var/folders/x/T/AppTranslocation/ABC/d/Hachi Inbox.app"
    XCTAssertFalse(LoginDefault.shouldTurnOn(done: false, alreadyOn: false, appPath: moved, onReadOnlyVolume: false))
    XCTAssertFalse(LoginDefault.countsAsFirstLaunch(appPath: moved, onReadOnlyVolume: false))
  }
}

final class MoveToApplicationsTests: XCTestCase {
  let home = "/Users/me"

  func testAsksOutsideApplications() {
    // Gatekeeper's temporary copy of an app opened from Downloads (what the 0.3.0 test ran from), the DMG, Downloads.
    for path in ["/private/var/folders/x/T/AppTranslocation/ABC/d/Hachi Inbox.app", "/Volumes/Hachi Inbox/Hachi Inbox.app", "/Users/me/Downloads/Hachi Inbox.app"] {
      XCTAssertFalse(MoveToApplications.isInApplications(appPath: path, home: home), path)
      XCTAssertTrue(MoveToApplications.shouldOffer(appPath: path, home: home, suppressed: false), path)
    }
  }

  func testNeverInApplicationsOrWhenToldNotTo() {
    for path in ["/Applications/Hachi Inbox.app", "/Applications/Tools/Hachi Inbox.app", "/Users/me/Applications/Hachi Inbox.app"] {
      XCTAssertTrue(MoveToApplications.isInApplications(appPath: path, home: home), path)
      XCTAssertFalse(MoveToApplications.shouldOffer(appPath: path, home: home, suppressed: false), path)
    }
    // A folder whose name only starts the same is not Applications.
    XCTAssertFalse(MoveToApplications.isInApplications(appPath: "/ApplicationsOld/Hachi Inbox.app", home: home))
    XCTAssertFalse(MoveToApplications.shouldOffer(appPath: "/Users/me/Downloads/Hachi Inbox.app", home: home, suppressed: true))
  }

  func testDestination() {
    XCTAssertEqual(MoveToApplications.destination(appName: "Hachi Inbox.app", home: home, systemWritable: true), "/Applications/Hachi Inbox.app")
    XCTAssertEqual(MoveToApplications.destination(appName: "Hachi Inbox Dev.app", home: home, systemWritable: false), "/Users/me/Applications/Hachi Inbox Dev.app")
  }
}
