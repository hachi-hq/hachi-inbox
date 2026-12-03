// Reads what the app needs from the inbox's output. The connector has no machine-readable pairing output: its
// pairing code is one log line (connector/src/hosted/self-hosted.ts, pairSelfHosted), which hachi-supervise passes
// on with "[connector] " in front:
//
//   [connector] 2026-12-01T22:40:00.000Z Open https://app.hachi.im/pair and enter the code BCDF-GHJK to link this inbox to your Hachi account (the code works for 10 minutes).
//
// Only a whole line of exactly that shape, from the connector, with this build's own pairing page, is taken as a code.
// A code from anywhere else (a chat app's log line, another Hachi) is never shown: whoever types a code someone else
// gives them links that person's inbox to their account.
import Foundation

public enum LogEvent: Equatable {
  /// A new code to type at `pairURL`; it works for `minutes`.
  case pairingCode(code: String, minutes: Int)
  /// The owner confirmed the code: linked.
  case linked
  /// Removed in Hachi or replaced: a new code comes next.
  case unlinked
  /// No code yet: Hachi refused or could not be reached (or declined the last code); the connector tries again.
  case pairingRetry(message: String)
}

public enum LogLine {
  /// protocol/src/pairing.ts USER_CODE_ALPHABET.
  static let codeAlphabet = "BCDFGHJKMNPQRSTVWXZ"

  static let codeRE: NSRegularExpression = {
    let c = "[\(codeAlphabet)]{4}-[\(codeAlphabet)]{4}"
    let pattern = #"^\[connector\] \d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z Open (\S+) and enter the code ("# + c + #") to link this inbox to your Hachi account \(the code works for (\d{1,3}) minutes?\)\.$"#
    return try! NSRegularExpression(pattern: pattern)
  }()

  static let linkedRE = try! NSRegularExpression(pattern: #"^\[connector\] \S+ j-inbox: this inbox is linked to your Hachi account at \S+\.$"#)
  static let unlinkedRE = try! NSRegularExpression(pattern: #"^\[connector\] \S+ j-inbox: this inbox is no longer linked to your Hachi account\b"#)
  static let retryRE = try! NSRegularExpression(pattern: #"^\[connector\] \S+ j-inbox: (?:could not link this inbox: (.+?) Trying again in \d+ s\.|(the code was declined in Hachi)\..*)$"#)

  /// One line of output (no newline). `pairURL`: this build's pairing page; a code for any other page is ignored.
  public static func parse(_ line: String, pairURL: URL) -> LogEvent? {
    let range = NSRange(line.startIndex..., in: line)
    if let m = codeRE.firstMatch(in: line, range: range) {
      guard let urlRange = Range(m.range(at: 1), in: line), let codeRange = Range(m.range(at: 2), in: line), let minRange = Range(m.range(at: 3), in: line) else { return nil }
      guard sameURL(String(line[urlRange]), pairURL) else { return nil }
      return .pairingCode(code: String(line[codeRange]), minutes: Int(line[minRange]) ?? 10)
    }
    if linkedRE.firstMatch(in: line, range: range) != nil { return .linked }
    if unlinkedRE.firstMatch(in: line, range: range) != nil { return .unlinked }
    if let m = retryRE.firstMatch(in: line, range: range) {
      for i in 1...2 { if let r = Range(m.range(at: i), in: line) { return .pairingRetry(message: String(line[r])) } }
    }
    return nil
  }

  static func sameURL(_ raw: String, _ want: URL) -> Bool {
    guard let u = URL(string: raw) else { return false }
    let path = u.path.hasSuffix("/") ? String(u.path.dropLast()) : u.path
    return u.scheme == want.scheme && u.host?.lowercased() == want.host?.lowercased() && u.port == want.port && path == want.path && u.query == nil && u.fragment == nil
  }

  /// The lines of `hosted run` and of hachi-supervise (which replaces it, same pid) that can say why it stopped,
  /// for the error view. Their own lines have no "[name] " in front:
  ///
  ///   2026-12-01T22:40:00.000Z j-inbox hosted: The data key at ... is missing, ...
  ///   2026-12-01T22:40:00.000Z supervisor: every process keeps failing (5 times in a row each); stopping
  ///   hachi-supervise: <why its spec was refused>
  ///
  /// Lines that only report progress ("self-hosted; the data key is ...", "started bridged (pid 1)") are not
  /// reasons: after a normal start they would otherwise be shown as the error.
  static let runnerRE = try! NSRegularExpression(pattern: #"^(?:\d{4}-\d{2}-\d{2}T\S+Z (?:j-inbox hosted|supervisor): |hachi-supervise: )(.+)$"#)
  static let progressRE = try! NSRegularExpression(pattern: #"^(?:self-hosted; |stopping \(|started \S+ \(pid |\S+ has nothing to do yet)"#)

  /// The reason in a line of `hosted run` or hachi-supervise (without the time and the program's name), or nil.
  public static func runnerReason(_ line: String) -> String? {
    guard let m = runnerRE.firstMatch(in: line, range: NSRange(line.startIndex..., in: line)), let r = Range(m.range(at: 1), in: line) else { return nil }
    let message = String(line[r])
    if progressRE.firstMatch(in: message, range: NSRange(message.startIndex..., in: message)) != nil { return nil }
    return message
  }
}
