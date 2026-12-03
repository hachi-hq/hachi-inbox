// The app's state for the menu and the window: the runner's phase, the log's events and the connector's files,
// turned into one InboxStatus (InboxCore/Status.swift). Main thread only.
import AppKit
import Foundation
import InboxCore
import ServiceManagement

final class InboxModel: ObservableObject {
  @Published private(set) var status: InboxStatus = .starting
  @Published private(set) var startsAtLogin = false
  @Published var loginMessage: String?
  @Published var copied = false

  let settings: InboxSettings
  let paths: InboxPaths
  let runner: InboxRunner
  let log: LogFile
  private var tracker = StatusTracker()
  private var timer: Timer?

  /// Called after every change (the menu bar item follows it).
  var onChange: (() -> Void)?

  init(settings: InboxSettings, paths: InboxPaths, programs: URL) {
    self.settings = settings
    self.paths = paths
    log = LogFile(url: paths.logFile, old: paths.oldLogFile)
    runner = InboxRunner(settings: settings, paths: paths, programs: programs, log: log)
    runner.onLine = { [weak self] line in self?.line(line) }
    runner.onPhase = { [weak self] phase in
      if phase == .running { self?.tracker.restarted() }
      self?.refresh()
    }
    readLoginItem()
  }

  func start() {
    runner.start()
    // The connector's files change without a log line (connected, disconnected): look every 2 s.
    timer = Timer.scheduledTimer(withTimeInterval: 2, repeats: true) { [weak self] _ in self?.refresh() }
    refresh()
  }

  func stop(_ done: @escaping () -> Void) {
    timer?.invalidate()
    timer = nil
    runner.stop(done)
  }

  private func line(_ line: String) {
    guard let event = LogLine.parse(line, pairURL: settings.pairURL) else { return }
    tracker.apply(event, now: Date())
    refresh()
  }

  func refresh() {
    let linked = LinkFiles.isLinked(configFile: paths.configFile)
    let connected = linked && LinkFiles.isConnected(stateFile: paths.stateFile)
    let next = tracker.status(runner: runner.phase, linkedOnDisk: linked, connected: connected)
    if next != status {
      if case .waitingToLink = next {} else { copied = false }
      status = next
    }
    onChange?()
  }

  // MARK: actions

  var code: String? {
    if case let .waitingToLink(code, _) = status { return code }
    return nil
  }

  func copyCode() {
    guard let code else { return }
    NSPasteboard.general.clearContents()
    NSPasteboard.general.setString(code, forType: .string)
    copied = true
  }

  func openPairingPage() {
    NSWorkspace.shared.open(settings.pairURL)
  }

  func openHachi() {
    NSWorkspace.shared.open(settings.cloudURL)
  }

  func showLogs() {
    log.flush()
    if FileManager.default.fileExists(atPath: paths.logFile.path) {
      NSWorkspace.shared.open(paths.logFile)
    } else {
      NSWorkspace.shared.open(paths.logs)
    }
  }

  func retry() {
    runner.retryNow()
    refresh()
  }

  // MARK: start at login (SMAppService.mainApp: the app itself as a login item, macOS 13+)

  func readLoginItem() {
    let s = SMAppService.mainApp.status
    startsAtLogin = s == .enabled || s == .requiresApproval
    loginMessage = s == .requiresApproval ? L.t("login.needsApproval", L.appName) : nil
  }

  /// Start at login is on by default: turned on at the first launch (from Applications or another real folder, not
  /// the DMG), and remembered, so that an owner who turns it off keeps it off (InboxCore/LoginDefault.swift).
  func applyLoginDefault() {
    let defaults = UserDefaults.standard
    let app = Bundle.main.bundleURL
    let readOnly = (try? app.resourceValues(forKeys: [.volumeIsReadOnlyKey]).volumeIsReadOnly) ?? false
    let done = defaults.bool(forKey: LoginDefault.doneKey)
    let s = SMAppService.mainApp.status
    if LoginDefault.shouldTurnOn(done: done, alreadyOn: s == .enabled || s == .requiresApproval, appPath: app.path, onReadOnlyVolume: readOnly) {
      setStartsAtLogin(true)
    }
    if !done && LoginDefault.countsAsFirstLaunch(appPath: app.path, onReadOnlyVolume: readOnly) {
      defaults.set(true, forKey: LoginDefault.doneKey)
    }
  }

  func setStartsAtLogin(_ on: Bool) {
    do {
      if on { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
      readLoginItem()
    } catch {
      readLoginItem()
      loginMessage = L.t("login.failed", error.localizedDescription)
    }
    onChange?()
  }
}
