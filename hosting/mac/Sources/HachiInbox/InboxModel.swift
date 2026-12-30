// The app's state for the menu and the window: the runner's phase, the log's events and the connector's files,
// turned into one InboxStatus (InboxCore/Status.swift). Main thread only.
import AppKit
import ApplicationServices
import Contacts
import Foundation
import InboxCore
import ServiceManagement

final class InboxModel: ObservableObject {
  @Published private(set) var status: InboxStatus = .starting
  @Published private(set) var startsAtLogin = false
  @Published var loginMessage: String?
  @Published var copied = false
  @Published private(set) var messages: MessagesState = .off
  private var sendRefused = false
  private var asked = false
  /// The owner answered macOS's question about sending: the next step is shown only then, one thing at a time.
  private var answered = false
  private var checkingSend = false
  /// Whether macOS lets the app work Messages' window.
  @Published private(set) var canControl = false
  /// When the app could first read Messages, after it could not.
  private(set) var accessCame: Date?
  private let contacts = CNContactStore()
  private var namesWatch: NSObjectProtocol?
  private var namesDue: DispatchWorkItem?
  private static let controlSkipped = "MessagesControlSkipped"
  private static let logHasCodes = "LogHasCodes"

  let settings: InboxSettings
  let paths: InboxPaths
  let runner: InboxRunner
  let log: LogFile
  private var tracker = StatusTracker()
  private var timer: Timer?

  /// Called after every change (the menu bar item follows it).
  var onChange: (() -> Void)?
  /// Quits the app and opens it again (AppDelegate).
  var reopen: (() -> Void)?

  init(settings: InboxSettings, paths: InboxPaths, programs: URL) {
    self.settings = settings
    self.paths = paths
    Self.dropLogsWithIDs(paths)
    log = LogFile(url: paths.logFile, old: paths.oldLogFile)
    runner = InboxRunner(settings: settings, paths: paths, programs: programs, log: log)
    runner.onLine = { [weak self] line in self?.line(line) }
    runner.onPhase = { [weak self] phase in
      if phase == .running { self?.tracker.restarted() }
      self?.refresh()
    }
    readLoginItem()
  }

  /// The logs from before people and chats had codes in them instead of their IDs (phone numbers, on iMessage) go,
  /// once (task #626, bridged/internal/logcode).
  private static func dropLogsWithIDs(_ paths: InboxPaths) {
    guard !UserDefaults.standard.bool(forKey: logHasCodes) else { return }
    let fm = FileManager.default
    for url in [paths.logFile, paths.oldLogFile] where fm.fileExists(atPath: url.path) {
      do { try fm.removeItem(at: url) } catch { return }  // tried again at the next start
    }
    UserDefaults.standard.set(true, forKey: logHasCodes)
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
    refreshMessages()
    onChange?()
  }

  // MARK: iMessage (InboxCore/Messages.swift)

  private func refreshMessages() {
    let on = FileManager.default.fileExists(atPath: paths.messagesOn.path)
    // Read only once it is on: a look at the file is what puts the app in Full Disk Access's list (before macOS 27.3).
    let canRead = on && MessagesAccess.canRead(MessagesAccess.database(home: FileManager.default.homeDirectoryForCurrentUser))
    let control = canRead && Self.controlsMessages()
    if control != canControl { canControl = control }
    let ask = answered && !control && !UserDefaults.standard.bool(forKey: Self.controlSkipped)
    let next = MessagesAccess.state(on: on, canRead: canRead, sendRefused: sendRefused, askControl: ask)
    if next != messages {
      if messages == .needsAccess && canRead { accessCame = Date() }
      messages = next
    }
    if canRead { keepNames() } else if !on && namesWatch != nil { dropNames() }
    if canRead && !asked { askToSend() } else if sendRefused { checkSend() }
  }

  /// macOS 27.3 lets the owner give control of one app, for good or until tomorrow ("Ask First"): asked about Messages, and
  /// only "Always" is yes. Older ones know one answer for every app.
  private static func controlsMessages(prompt: Bool = false) -> Bool {
    var options: [String: Any] = [kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: prompt]
    if let key = dlsym(dlopen(nil, RTLD_NOW), "kAXTrustedCheckOptionTargetBundleIdentifier") {
      options[key.assumingMemoryBound(to: CFString.self).pointee as String] = messagesID
    }
    return AXIsProcessTrustedWithOptions(options as CFDictionary)
  }

  private static let messagesID = "com.apple.MobileSMS"
  private var byHand: Bool { MessagesAccess.addsByHand(ProcessInfo.processInfo.operatingSystemVersion) }

  func openControlSettings() {
    UserDefaults.standard.removeObject(forKey: Self.controlSkipped)
    refresh()
    if byHand {
      NSWorkspace.shared.activateFileViewerSelecting([Bundle.main.bundleURL])
    } else {
      _ = Self.controlsMessages(prompt: true) // puts the app in the list
    }
    NSWorkspace.shared.open(MessagesAccess.controlURL)
  }

  func skipControl() {
    UserDefaults.standard.set(true, forKey: Self.controlSkipped)
    refresh()
  }

  /// Turns iMessage on. The rest follows by itself: macOS's settings when they are needed, and the account in Hachi.
  func connectMessages() {
    do {
      try FileManager.default.createDirectory(at: paths.bridged, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
      try Data().write(to: paths.messagesOn)
    } catch {
      log.write("iMessage could not be turned on: \(error.localizedDescription)")
      return
    }
    refresh()
    if messages == .needsAccess { openMessagesSettings() }
  }

  func cancelMessages() {
    try? FileManager.default.removeItem(at: paths.messagesOn)
    refresh()
  }

  func openMessagesSettings() {
    // The app itself, to pick after "+" (macOS 27.3 and later): shown in the Finder first, so System Settings ends in front.
    if byHand {
      NSWorkspace.shared.activateFileViewerSelecting([Bundle.main.bundleURL])
      NSPasteboard.general.clearContents()
      NSPasteboard.general.setString(MessagesAccess.folder, forType: .string)
    }
    NSWorkspace.shared.open(MessagesAccess.settingsURL(ProcessInfo.processInfo.operatingSystemVersion))
  }

  func openAutomationSettings() {
    NSWorkspace.shared.open(MessagesAccess.automationURL)
  }

  /// macOS asks once whether this app may control Messages. Asked now, while the owner is at the Mac, and not at the first
  /// message, which may come from their phone. Messages must be running for the question.
  private func askToSend() {
    asked = true
    let id = Self.messagesID
    guard let app = NSWorkspace.shared.urlForApplication(withBundleIdentifier: id) else { return }
    let quietly = NSWorkspace.OpenConfiguration()
    quietly.activates = false
    quietly.hides = true
    NSWorkspace.shared.openApplication(at: app, configuration: quietly) { _, _ in
      // Waits for the owner's answer: never on the main thread.
      DispatchQueue.global().async { [weak self] in
        let target = NSAppleEventDescriptor(bundleIdentifier: id)
        let answer = AEDeterminePermissionToAutomateTarget(target.aeDesc, typeWildCard, typeWildCard, true)
        DispatchQueue.main.async {
          self?.sendRefused = answer == OSStatus(errAEEventNotPermitted)
          self?.answered = true
          self?.refresh()
          self?.askForNames()
        }
      }
    }
  }

  /// Refused before, and perhaps turned on in System Settings since: asked again without a question.
  private func checkSend() {
    guard !checkingSend else { return }
    checkingSend = true
    DispatchQueue.global().async { [weak self] in
      let target = NSAppleEventDescriptor(bundleIdentifier: Self.messagesID)
      let answer = AEDeterminePermissionToAutomateTarget(target.aeDesc, typeWildCard, typeWildCard, false)
      DispatchQueue.main.async {
        self?.checkingSend = false
        if answer == noErr { self?.sendRefused = false }
      }
    }
  }

  // MARK: names (InboxCore/Names.swift)

  /// With the Messages folder alone (macOS 27.3) the names in Contacts are closed: macOS asks once.
  private func askForNames() {
    guard namesClosed(), CNContactStore.authorizationStatus(for: .contacts) == .notDetermined else { return }
    contacts.requestAccess(for: .contacts) { [weak self] _, _ in
      DispatchQueue.main.async { self?.refresh() }
    }
  }

  private func namesClosed() -> Bool {
    MessagesNames.closed(MessagesNames.database(home: FileManager.default.homeDirectoryForCurrentUser))
  }

  /// Hands the names over once, and again when Contacts change.
  private func keepNames() {
    guard namesWatch == nil, CNContactStore.authorizationStatus(for: .contacts) == .authorized, namesClosed() else { return }
    namesWatch = NotificationCenter.default.addObserver(forName: .CNContactStoreDidChange, object: nil, queue: .main) { [weak self] _ in
      self?.writeNames()
    }
    writeNames()
  }

  private func writeNames() {
    // Contacts tell of one change several times: once, a moment later.
    namesDue?.cancel()
    let work = DispatchWorkItem { [contacts, log, file = paths.messagesNames, on = paths.messagesOn] in
      var cards: [NameCard] = []
      let keys = [CNContactGivenNameKey, CNContactFamilyNameKey, CNContactNicknameKey, CNContactOrganizationNameKey, CNContactPhoneNumbersKey, CNContactEmailAddressesKey]
      do {
        try contacts.enumerateContacts(with: CNContactFetchRequest(keysToFetch: keys as [CNKeyDescriptor])) { c, _ in
          cards.append(NameCard(first: c.givenName, last: c.familyName, nick: c.nickname, org: c.organizationName,
                                to: c.phoneNumbers.map(\.value.stringValue) + c.emailAddresses.map { $0.value as String }))
        }
        guard FileManager.default.fileExists(atPath: on.path) else { return } // turned off meanwhile
        try MessagesNames.write(cards, to: file)
      } catch {
        log.write("The names in Contacts could not be read: \(error.localizedDescription)")
      }
    }
    namesDue = work
    DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + 1, execute: work)
  }

  private func dropNames() {
    if let namesWatch { NotificationCenter.default.removeObserver(namesWatch) }
    namesWatch = nil
    namesDue?.cancel()
    try? FileManager.default.removeItem(at: paths.messagesNames)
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
