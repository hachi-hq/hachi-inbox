// What the menu and the window show: one state, made from the runner, the log lines and the connector's own files.
import Foundation

public enum InboxStatus: Equatable {
  /// The programs are starting (or starting again).
  case starting
  /// Not linked, and no code yet: what Hachi said (too many codes asked for, not reachable). It tries again.
  case waitingForCode(message: String)
  /// Not linked yet: the code to type at <cloud>/pair, and until when it works.
  case waitingToLink(code: String, expires: Date)
  /// Linked to a Hachi account; `connected`: the connector is online with Hachi right now.
  case linked(connected: Bool)
  /// The inbox keeps stopping: why, as far as the app knows. It keeps trying.
  case failed(message: String)
}

/// The runner's side: is `j-inbox hosted run` up, or does it keep failing.
public enum RunnerPhase: Equatable {
  case starting
  case running
  case failed(String)
}

/// The connector's files (connector/src/config.ts, service.ts): machine-readable, so they are read, not its log.
public enum LinkFiles {
  /// config.json has a deviceID once the inbox is linked (`pairSelfHosted` saves it; an unlink removes it).
  public static func isLinked(configFile: URL) -> Bool {
    guard let data = try? Data(contentsOf: configFile),
          let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
          let id = obj["deviceID"] as? String else { return false }
    return !id.isEmpty
  }

  /// state.json (service.ts ServiceState, v 1): the link to Hachi is "connected" and its process is alive.
  public static func isConnected(stateFile: URL, alive: (Int32) -> Bool = processAlive) -> Bool {
    guard let data = try? Data(contentsOf: stateFile),
          let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
          obj["v"] as? Int == 1,
          let pid = obj["pid"] as? Int, pid > 0, pid < Int(Int32.max),
          let cloud = obj["cloud"] as? [String: Any],
          cloud["status"] as? String == "connected" else { return false }
    return alive(Int32(pid))
  }

  public static func processAlive(_ pid: Int32) -> Bool {
    kill(pid, 0) == 0 || errno == EPERM
  }
}

/// Keeps what the log said, and turns it and the files into one InboxStatus.
public struct StatusTracker {
  public private(set) var code: String?
  public private(set) var expires: Date?
  /// Why there is no code yet (the last try's answer), until a code comes.
  public private(set) var retryMessage: String?
  /// The log said "linked" since the last start: shown at once, before config.json is read again.
  public private(set) var linkedByLog = false

  public init() {}

  public mutating func apply(_ event: LogEvent, now: Date) {
    switch event {
    case let .pairingCode(c, minutes):
      code = c
      expires = now.addingTimeInterval(TimeInterval(minutes * 60))
      linkedByLog = false
      retryMessage = nil
    case .linked:
      code = nil
      expires = nil
      linkedByLog = true
      retryMessage = nil
    case .unlinked:
      code = nil
      expires = nil
      linkedByLog = false
    case let .pairingRetry(message):
      // A code that was declined is gone; a refused start leaves none.
      code = nil
      expires = nil
      retryMessage = message
    }
  }

  /// A new `hosted run` started: an old code means nothing now (the connector makes a new one).
  public mutating func restarted() {
    code = nil
    expires = nil
    linkedByLog = false
    retryMessage = nil
  }

  public func status(runner: RunnerPhase, linkedOnDisk: Bool, connected: Bool) -> InboxStatus {
    if case let .failed(message) = runner { return .failed(message: message) }
    if runner == .starting { return .starting }
    if linkedOnDisk || linkedByLog { return .linked(connected: connected) }
    if let code, let expires { return .waitingToLink(code: code, expires: expires) }
    if let retryMessage { return .waitingForCode(message: retryMessage) }
    return .starting
  }
}

/// The runner's restart delay: 2 s doubling to 60 s, back to 2 s after a run that lasted a minute.
public struct Backoff {
  public static let min: TimeInterval = 2
  public static let max: TimeInterval = 60
  public static let healthy: TimeInterval = 60
  /// Quick failures in a row before the app shows an error (it keeps trying).
  public static let failuresBeforeError = 3

  public private(set) var delay: TimeInterval = Backoff.min
  public private(set) var failures = 0

  public init() {}

  /// After an exit: how long the run lasted. Returns the delay before the next start.
  public mutating func exited(after ran: TimeInterval) -> TimeInterval {
    if ran >= Backoff.healthy {
      delay = Backoff.min
      failures = 0
    }
    failures += 1
    let d = delay
    delay = Swift.min(delay * 2, Backoff.max)
    return d
  }

  public var showsError: Bool { failures >= Backoff.failuresBeforeError }

  public mutating func reset() {
    delay = Backoff.min
    failures = 0
  }
}
