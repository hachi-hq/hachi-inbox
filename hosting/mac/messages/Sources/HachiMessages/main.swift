// hachi-messages: started by hachi-bridged (bridged/internal/networks/imessage/helper.go) and ended with it. One JSON
// request a line on stdin, one JSON answer a line on stdout, one at a time:
//
//   {"id":1,"do":"reply","chat":"iMessage;-;+1555…","message":"<guid>","text":"…"}  →  {"id":1} or {"id":1,"error":"…","detail":"…"}
//
// error is "permission" (macOS does not let us control Messages), "unsupported" or "failed"; detail says more, with no
// address, number or words of a message in it. What was sent is not answered here: hachi-bridged reads Messages' database.
import AppKit
import ApplicationServices
import Foundation
import IMessage
import IOKit.pwr_mgt
import PlatformSDK

signal(SIGPIPE, SIG_IGN)
// Only answers go to stdout; whatever the library prints goes to stderr.
let answers = dup(1)
dup2(2, 1)

let dataDir = ProcessInfo.processInfo.environment["HACHI_MESSAGES_DATA"] ?? NSTemporaryDirectory() + "hachi-messages"
try? FileManager.default.createDirectory(atPath: dataDir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
IMessageHost.bootstrapWithOptions(dataDirPath: dataDir, verbose: false, useSecondaryInstance: false)
let api = try PlatformAPI(accountID: "mac")

struct Bad: Error {
  let code: String, detail: String
  init(_ code: String, _ detail: String) { (self.code, self.detail) = (code, detail) }
}

// MARK: Messages' window

func attribute(_ e: AXUIElement, _ name: String) -> AnyObject? {
  var v: AnyObject?
  return AXUIElementCopyAttributeValue(e, name as CFString, &v) == .success ? v : nil
}
func children(_ e: AXUIElement) -> [AXUIElement] { attribute(e, "AXChildren") as? [AXUIElement] ?? [] }
func role(_ e: AXUIElement) -> String { attribute(e, "AXRole") as? String ?? "" }

func messages() -> NSRunningApplication? { NSRunningApplication.runningApplications(withBundleIdentifier: "com.apple.MobileSMS").first }
func windows() -> [AXUIElement] {
  guard let m = messages() else { return [] }
  let app = AXUIElementCreateApplication(m.processIdentifier)
  AXUIElementSetMessagingTimeout(app, 2)
  return attribute(app, "AXWindows") as? [AXUIElement] ?? []
}

/// Messages cannot be driven while the display sleeps: turns it on, as a touch of the mouse would.
func wake() {
  var id: IOPMAssertionID = 0
  IOPMAssertionDeclareUserActivity("Hachi Inbox is using Messages" as CFString, kIOPMUserActiveLocal, &id)
  for _ in 0..<20 where CGDisplayIsAsleep(CGMainDisplayID()) != 0 { usleep(100_000) }
}

/// A notice that only wants its one button pressed (the first "delete" explains Recently Deleted) stops everything after
/// it. A question, with more buttons than one, is left to the owner.
func closeNotices() {
  func buttons(_ e: AXUIElement, _ depth: Int) -> [AXUIElement] {
    children(e).prefix(40).flatMap { role($0) == "AXButton" ? [$0] : depth > 0 ? buttons($0, depth - 1) : [] }
  }
  for sheet in windows().flatMap(children) where role(sheet) == "AXSheet" {
    let all = buttons(sheet, 6)
    if all.count == 1 { AXUIElementPerformAction(all[0], "AXPress" as CFString) }
  }
}

/// Fetching a file opens it in a window of its own: closes the windows that were not there before.
func closeWindows(but before: [AXUIElement]) {
  for w in windows() where !before.contains(where: { CFEqual($0, w) }) {
    if let button = attribute(w, "AXCloseButton") { AXUIElementPerformAction(button as! AXUIElement, "AXPress" as CFString) }
  }
}

/// When each message was reacted to or edited from here. Messages answers one of these without the quote, unless it was
/// started since (measured 2026-12-23: 4 of 6 lost; none of 9 after Messages was started again). hachi-bridged says when
/// others did it, or the owner on another device ("touched").
var touched: [String: Date] = [:]

func startAgainIfTouched(_ message: String, _ at: Date?) async {
  guard let last = [touched[message], at].compactMap({ $0 }).max(), let m = messages(), last > (m.launchDate ?? .distantPast) else { return }
  guard !m.isActive else { return } // the owner is using it
  m.terminate()
  for _ in 0..<100 where !m.isTerminated { try? await Task.sleep(nanoseconds: 100_000_000) }
}

/// Just after an answer Messages still shows its thread alone, and the message is "not found" (nothing was done): once more.
func again(_ act: () async throws -> Void) async throws {
  for wait: UInt64 in [1, 3] {
    do { return try await act() } catch where "\(error)".contains("not found") { try? await Task.sleep(nanoseconds: wait * 1_000_000_000) }
  }
  try await act()
}

// MARK: requests

func perform(_ r: [String: Any]) async throws {
  func s(_ k: String) throws -> String {
    guard let v = r[k] as? String, !v.isEmpty else { throw Bad("failed", "no \(k)") }
    return v
  }
  if r["do"] as? String == "hello" { return }
  guard MacPermissions.getAuthStatus(.accessibility) == .authorized else { throw Bad("permission", "") }
  wake()
  closeNotices()
  defer { closeNotices() }
  switch r["do"] as? String {
  case "check": break
  case "send", "reply":
    let quoted = r["message"] as? String
    if let quoted { await startAgainIfTouched(quoted, (r["touched"] as? Double).map { Date(timeIntervalSince1970: $0 / 1000) }) }
    _ = try await api.sendMessage(threadID: try s("chat"), text: r["text"] as? String, filePath: r["file"] as? String, quotedMessageID: quoted)
  case "react", "unreact":
    let message = try s("message"), key = try s("key")
    defer { touched[message] = Date() }
    try await again {
      if r["do"] as? String == "react" {
        try await api.addReaction(threadID: try s("chat"), messageID: message, reactionKey: key)
      } else {
        try await api.removeReaction(threadID: try s("chat"), messageID: message, reactionKey: key)
      }
    }
  case "edit":
    let message = try s("message")
    defer { touched[message] = Date() }
    try await again { try await api.editMessage(threadID: try s("chat"), messageID: message, content: try s("text")) }
  case "unsend": try await again { try await api.deleteMessage(threadID: try s("chat"), messageID: try s("message"), forEveryone: true) }
  case "delete": try await again { try await api.deleteMessage(threadID: try s("chat"), messageID: try s("message"), forEveryone: false) }
  case "read": try await api.sendReadReceipt(threadID: try s("chat"))
  case "unread": try await api.markAsUnread(threadID: try s("chat"))
  case "new":
    guard let people = r["people"] as? [String], !people.isEmpty else { throw Bad("failed", "no people") }
    _ = try await api.createThread(userIDs: people, title: nil, messageText: try s("text"))
  case "file":
    let before = windows()
    defer { closeWindows(but: before) }
    try await api.loadAttachment(messageID: try s("message"))
  default: throw Bad("unsupported", "unknown request")
  }
}

/// The library's words for an error, without what could be someone's address or a message's text.
func safe(_ error: Error) -> String {
  "\(error)".replacingOccurrences(of: "Beeper", with: "Hachi Inbox")
    .replacingOccurrences(of: #""[^"]*"|“[^”]*”|'[^']*'"#, with: "…", options: .regularExpression)
    .replacingOccurrences(of: #"\S*@\S*|\+?\d[\d\-() ]{4,}\d"#, with: "…", options: .regularExpression)
    .replacingOccurrences(of: "\n", with: " ").prefix(300).description
}

func answer(_ out: [String: Any]) {
  var d = (try? JSONSerialization.data(withJSONObject: out, options: [.sortedKeys])) ?? Data("{}".utf8)
  d.append(10)
  d.withUnsafeBytes { b in
    var at = 0
    while at < b.count {
      let n = write(answers, b.baseAddress! + at, b.count - at)
      if n <= 0 { exit(0) }
      at += n
    }
  }
}

Thread.detachNewThread {
  while let line = readLine(strippingNewline: true) {
    guard let r = (try? JSONSerialization.jsonObject(with: Data(line.utf8))) as? [String: Any] else { continue }
    let done = DispatchSemaphore(value: 0)
    Task.detached {
      var out: [String: Any] = ["id": r["id"] ?? 0]
      do { try await perform(r) } catch let e as Bad { (out["error"], out["detail"]) = (e.code, e.detail) } catch {
        // Lost between the check and the act: say so the same way.
        let allowed = MacPermissions.getAuthStatus(.accessibility) == .authorized
        (out["error"], out["detail"]) = (allowed ? "failed" : "permission", safe(error))
      }
      answer(out)
      done.signal()
    }
    done.wait()
  }
  // hachi-bridged is gone, or wants this one to end.
  exit(0)
}
let app = NSApplication.shared
app.setActivationPolicy(.prohibited)
app.run()
