// Runs `j-inbox hosted run` (the container's entrypoint) with the container's environment, keeps it up, and stops
// it on Quit. `hosted run` makes the data key, then replaces itself with hachi-supervise (same pid), which runs
// hachi-bridged and `j-inbox run` and restarts them; SIGTERM to that pid stops both (bridged/internal/supervise).
// Here: it is started again after any exit (2 s doubling to 60 s), and an error is shown after 3 quick exits in a row.
import Darwin
import Foundation
import InboxCore

final class InboxRunner {
  /// The bundled programs (the app's Contents/MacOS).
  static let programNames: Set<String> = ["j-inbox", "hachi-bridged", "hachi-supervise"]

  let settings: InboxSettings
  let paths: InboxPaths
  let programs: URL
  let log: LogFile

  /// Called on the main thread.
  var onLine: ((String) -> Void)?
  var onPhase: ((RunnerPhase) -> Void)?

  private(set) var phase: RunnerPhase = .starting {
    didSet { if phase != oldValue { onPhase?(phase) } }
  }
  private var process: Process?
  private var startedAt = Date()
  private var backoff = Backoff()
  private var restartItem: DispatchWorkItem?
  private var stopping = false
  /// The last reason `hosted run` or hachi-supervise gave (why it stopped, usually).
  private var lastRunnerMessage: String?

  init(settings: InboxSettings, paths: InboxPaths, programs: URL, log: LogFile) {
    self.settings = settings
    self.paths = paths
    self.programs = programs
    self.log = log
  }

  // MARK: start

  func start() {
    stopLeftovers()
    launch()
  }

  /// "Try Again": start at once, with a fresh backoff.
  func retryNow() {
    backoff.reset()
    restartItem?.cancel()
    restartItem = nil
    if process == nil && !stopping {
      phase = .starting
      launch()
    }
  }

  private func launch() {
    guard !stopping, process == nil else { return }
    let fm = FileManager.default
    for dir in paths.directories {
      try? fm.createDirectory(at: dir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
    }
    let port = Ports.pick(preferred: settings.bridgedPort)
    let p = Process()
    p.executableURL = programs.appendingPathComponent("j-inbox")
    p.arguments = ["hosted", "run"]
    p.environment = ChildEnvironment.make(settings: settings, paths: paths, programs: programs, port: port, inherited: ProcessInfo.processInfo.environment)
    p.currentDirectoryURL = paths.data
    p.standardInput = FileHandle.nullDevice
    let pipe = Pipe()
    p.standardOutput = pipe
    p.standardError = pipe
    let reader = LineReader { [weak self] line in
      DispatchQueue.main.async { self?.handle(line) }
    }
    pipe.fileHandleForReading.readabilityHandler = { h in
      let data = h.availableData
      if data.isEmpty {
        h.readabilityHandler = nil
        reader.finish()
      } else {
        reader.feed(data)
      }
    }
    p.terminationHandler = { [weak self] proc in
      let code = proc.terminationStatus
      let reason = proc.terminationReason
      DispatchQueue.main.async { self?.exited(code: code, signaled: reason == .uncaughtSignal) }
    }
    lastRunnerMessage = nil
    startedAt = Date()
    do {
      try p.run()
    } catch {
      pipe.fileHandleForReading.readabilityHandler = nil
      log.note("could not start j-inbox: \(error.localizedDescription)")
      lastRunnerMessage = L.t("failed.launch", error.localizedDescription)
      scheduleRestart(ran: 0)
      return
    }
    process = p
    try? "\(p.processIdentifier)\n".write(to: paths.pidFile, atomically: true, encoding: .utf8)
    log.note("started the inbox (pid \(p.processIdentifier), cloud \(settings.cloudURL.absoluteString), hachi-bridged on 127.0.0.1:\(port))")
    phase = .running
  }

  private func handle(_ line: String) {
    log.write(line)
    if let reason = LogLine.runnerReason(line) { lastRunnerMessage = reason }
    onLine?(line)
  }

  private func exited(code: Int32, signaled: Bool) {
    process = nil
    try? FileManager.default.removeItem(at: paths.pidFile)
    let ran = Date().timeIntervalSince(startedAt)
    log.note("the inbox stopped (\(signaled ? "signal" : "exit code") \(code)) after \(Int(ran)) s")
    if stopping { return }
    scheduleRestart(ran: ran)
  }

  private func scheduleRestart(ran: TimeInterval) {
    let delay = backoff.exited(after: ran)
    if backoff.showsError {
      phase = .failed(lastRunnerMessage ?? L.t("failed.generic"))
    } else {
      phase = .starting
    }
    log.note("starting it again in \(Int(delay)) s")
    let item = DispatchWorkItem { [weak self] in
      self?.restartItem = nil
      self?.launch()
    }
    restartItem = item
    DispatchQueue.main.asyncAfter(deadline: .now() + delay, execute: item)
  }

  // MARK: stop

  /// Stops the inbox: SIGTERM (hachi-supervise stops its programs, SIGKILL after 10 s), then SIGKILL after 20 s,
  /// then anything of ours still running. `done` is called on the main thread.
  func stop(_ done: @escaping () -> Void) {
    stopping = true
    restartItem?.cancel()
    restartItem = nil
    let pid = process?.processIdentifier
    let programs = self.programs
    let pidFile = paths.pidFile
    let log = self.log
    DispatchQueue.global().async {
      if let pid {
        kill(pid, SIGTERM)
        if !Processes.waitGone([pid], timeout: 20) {
          log.note("the inbox did not stop in 20 s; killing it")
          kill(pid, SIGKILL)
          _ = Processes.waitGone([pid], timeout: 2)
        }
      }
      InboxRunner.stopStray(programs: programs, log: log)
      try? FileManager.default.removeItem(at: pidFile)
      log.note("stopped")
      log.flush()
      // Through the run loop, not the main dispatch queue: the app waits for this inside its terminate loop, which
      // may itself be running inside a main-queue block (the SIGTERM handler), where main-queue blocks never run.
      RunLoop.main.perform(inModes: [.common]) { done() }
      CFRunLoopWakeUp(CFRunLoopGetMain())
    }
  }

  /// A run left behind by an app that crashed or was killed: stopped before a new one starts (the programs
  /// lock their data, so two cannot run at once).
  private func stopLeftovers() {
    if let raw = try? String(contentsOf: paths.pidFile, encoding: .utf8), let pid = pid_t(raw.trimmingCharacters(in: .whitespacesAndNewlines)), pid > 0,
       let path = Processes.path(of: pid), InboxRunner.programNames.contains((path as NSString).lastPathComponent), path.contains(".app/Contents/MacOS/") {
      log.note("stopping an inbox left running before (pid \(pid))")
      kill(pid, SIGTERM)
      if !Processes.waitGone([pid], timeout: 20) { kill(pid, SIGKILL) }
    }
    try? FileManager.default.removeItem(at: paths.pidFile)
    InboxRunner.stopStray(programs: programs, log: log)
  }

  /// Any of this app's programs still running (its parent gone): SIGTERM, then SIGKILL after 5 s.
  static func stopStray(programs: URL, log: LogFile) {
    let stray = Processes.running(inside: programs.path).filter { pid in
      Processes.path(of: pid).map { programNames.contains(($0 as NSString).lastPathComponent) } ?? false
    }
    if stray.isEmpty { return }
    log.note("stopping \(stray.count) program(s) left running: \(stray.map(String.init).joined(separator: ", "))")
    Processes.signal(stray, SIGTERM)
    if !Processes.waitGone(stray, timeout: 5) {
      Processes.signal(stray, SIGKILL)
      _ = Processes.waitGone(stray, timeout: 2)
    }
  }
}

/// Splits a byte stream into lines (UTF-8, invalid bytes replaced). Not thread-safe: one reader per pipe.
final class LineReader {
  private var buffer = Data()
  private let emit: (String) -> Void
  private static let maxLine = 16_000

  init(_ emit: @escaping (String) -> Void) {
    self.emit = emit
  }

  func feed(_ data: Data) {
    buffer.append(data)
    while let i = buffer.firstIndex(of: 0x0A) {
      let line = buffer[buffer.startIndex..<i]
      buffer.removeSubrange(buffer.startIndex...i)
      emit(String(decoding: line, as: UTF8.self))
    }
    if buffer.count > LineReader.maxLine {
      emit(String(decoding: buffer, as: UTF8.self))
      buffer.removeAll()
    }
  }

  func finish() {
    if !buffer.isEmpty { emit(String(decoding: buffer, as: UTF8.self)) }
    buffer.removeAll()
  }
}
