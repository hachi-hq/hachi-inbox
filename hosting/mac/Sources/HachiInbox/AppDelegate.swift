// The menu bar item and its menu, the window, Sparkle, and starting and stopping the inbox with the app.
import AppKit
import InboxCore
import Sparkle

final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
  private var model: InboxModel!
  private var statusItem: NSStatusItem!
  private var window: StatusWindowController!
  private var updater: SPUStandardUpdaterController?
  private let updaterDelegate = QuietUpdates()
  private var stopped = false
  private var quitFromMenu = false
  private var reopenAsked = false // with the link in the iMessage steps
  private var lastShownStatus: InboxStatus?
  /// Test aid: `open <app> --args --snapshot-dir <dir>` writes the window to <dir> at each new state (README.md).
  private lazy var snapshotDir: URL? = {
    let args = CommandLine.arguments
    guard let i = args.firstIndex(of: "--snapshot-dir"), i + 1 < args.count else { return nil }
    return URL(fileURLWithPath: args[i + 1], isDirectory: true)
  }()
  private var snapshots = 0
  /// SIGTERM (`kill`, a logout that does not ask first): stop the inbox as Quit does, instead of leaving it running.
  private var termSource: DispatchSourceSignal?

  static var showNotification: Notification.Name {
    Notification.Name((Bundle.main.bundleIdentifier ?? "im.hachi.inbox") + ".show")
  }

  func applicationDidFinishLaunching(_ note: Notification) {
    // One copy at a time (they would share the data folder): a second one asks the first to show its window.
    let id = Bundle.main.bundleIdentifier ?? "im.hachi.inbox"
    if NSRunningApplication.runningApplications(withBundleIdentifier: id).contains(where: { $0 != .current }) {
      DistributedNotificationCenter.default().postNotificationName(AppDelegate.showNotification, object: nil, userInfo: nil, deliverImmediately: true)
      stopped = true
      NSApp.terminate(nil)
      return
    }
    DistributedNotificationCenter.default().addObserver(self, selector: #selector(showWindow), name: AppDelegate.showNotification, object: nil)

    // Opened from Downloads or the DMG: offer to move into Applications first (Sparkle only updates it there). Moved:
    // the copy in Applications starts once this one has quit. Not for a local test build (no update feed) or a snapshot run.
    let feed = Bundle.main.object(forInfoDictionaryKey: "SUFeedURL") as? String ?? ""
    if !feed.isEmpty, snapshotDir == nil, offerMoveToApplications() {
      stopped = true
      NSApp.terminate(nil)
      return
    }

    let settings: InboxSettings
    do {
      settings = try InboxSettings(info: Bundle.main.infoDictionary ?? [:])
    } catch {
      let alert = NSAlert()
      alert.messageText = L.t("brokenBuild", String(describing: error))
      alert.runModal()
      stopped = true
      NSApp.terminate(nil)
      return
    }
    let paths = InboxPaths(home: FileManager.default.homeDirectoryForCurrentUser, folderName: settings.folderName)
    let programs = Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS", isDirectory: true)
    model = InboxModel(settings: settings, paths: paths, programs: programs)
    window = StatusWindowController(model: model)

    statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
    let menu = NSMenu()
    menu.delegate = self
    statusItem.menu = menu

    // Sparkle: SUFeedURL and SUPublicEDKey are in Info.plist (build.sh). No feed set (a local test build): no updater.
    // Updates download and install by themselves (SUAutomaticallyUpdate, task #352): see QuietUpdates.
    if let feed = Bundle.main.object(forInfoDictionaryKey: "SUFeedURL") as? String, !feed.isEmpty {
      updater = SPUStandardUpdaterController(startingUpdater: true, updaterDelegate: updaterDelegate, userDriverDelegate: nil)
    }

    signal(SIGTERM, SIG_IGN)
    let term = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .main)
    // terminate() runs a loop until the inbox has stopped: start it from the run loop, not inside this main-queue block.
    term.setEventHandler { RunLoop.main.perform { NSApp.terminate(nil) } }
    term.resume()
    termSource = term

    model.reopen = { [weak self] in
      self?.reopenAsked = true
      NSApp.terminate(nil)
    }
    model.onChange = { [weak self] in self?.statusChanged() }
    model.applyLoginDefault()
    model.start()
    statusChanged()
    // Not linked yet: the first thing it needs is its code, so the window opens by itself. Once linked (a start at
    // login, most often) the app stays in the menu bar.
    // Opened again for a permission: the owner is in the middle of connecting iMessage, and its next step is in the window.
    let goesOn = UserDefaults.standard.bool(forKey: Self.reopening)
    UserDefaults.standard.removeObject(forKey: Self.reopening)
    if goesOn || !LinkFiles.isLinked(configFile: paths.configFile) { window.show() }
  }

  func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
    if stopped || model == nil { return .terminateNow }
    stopped = true
    // Full Disk Access was just turned on: macOS quits the app, and since 27.3 leaves opening it again to the owner. Not when
    // they quit it from its menu, log out or shut down (the quit then says why), or when an update goes in.
    let why = NSAppleEventManager.shared().currentAppleEvent?.attributeDescriptor(forKeyword: AEKeyword(kAEQuitReason))
    let forAccess = MessagesAccess.reopens(model.messages, accessCame: model.accessCame, now: Date()) && !quitFromMenu && why == nil
    if reopenAsked || forAccess, !updaterDelegate.installing {
      UserDefaults.standard.set(true, forKey: Self.reopening)
      relaunchWhenQuit(Bundle.main.bundleURL)
    }
    model.stop {
      sender.reply(toApplicationShouldTerminate: true)
    }
    return .terminateLater
  }

  func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
    showWindow()
    return true
  }

  @objc func showWindow() {
    window?.show()
  }

  // MARK: moving into Applications

  /// Runs from outside Applications: asks to move there. True: it moved, and the copy there starts once this one quits.
  private func offerMoveToApplications() -> Bool {
    let defaults = UserDefaults.standard
    let app = Bundle.main.bundleURL
    let home = FileManager.default.homeDirectoryForCurrentUser.path
    // Where the app really is: Gatekeeper's temporary copy of one already in Applications (copied there without
    // Finder) is not asked about.
    let real = originalLocation(of: app)?.path ?? app.path
    guard MoveToApplications.shouldOffer(appPath: real, home: home, suppressed: defaults.bool(forKey: MoveToApplications.suppressKey)) else { return false }
    NSApp.activate(ignoringOtherApps: true)
    let alert = NSAlert()
    alert.messageText = L.t("move.title", L.appName)
    alert.informativeText = L.t("move.body", L.appName)
    alert.addButton(withTitle: L.t("move.move"))
    alert.addButton(withTitle: L.t("move.notNow"))
    alert.showsSuppressionButton = true
    alert.suppressionButton?.title = L.t("move.dontAsk")
    let answer = alert.runModal()
    if alert.suppressionButton?.state == .on { defaults.set(true, forKey: MoveToApplications.suppressKey) }
    guard answer == .alertFirstButtonReturn else { return false }
    do {
      let moved = try moveIntoApplications(app, home: home)
      relaunchWhenQuit(moved)
      return true
    } catch {
      let failed = NSAlert()
      failed.messageText = L.t("move.failed", error.localizedDescription)
      failed.runModal()
      return false
    }
  }

  /// Copies the app into Applications (an older copy there to the Trash: it is not running, this is the only copy that
  /// is), clears the download's quarantine flag on the copy, and puts the downloaded original in the Trash.
  private func moveIntoApplications(_ app: URL, home: String) throws -> URL {
    let fm = FileManager.default
    let dest = URL(fileURLWithPath: MoveToApplications.destination(appName: app.lastPathComponent, home: home, systemWritable: fm.isWritableFile(atPath: "/Applications")))
    try fm.createDirectory(at: dest.deletingLastPathComponent(), withIntermediateDirectories: true)
    if fm.fileExists(atPath: dest.path) { try fm.trashItem(at: dest, resultingItemURL: nil) }
    try fm.copyItem(at: app, to: dest)
    // Gatekeeper already checked this app (notarized) and the owner opened it. A copy made here keeps the download's
    // quarantine flag, and with it macOS would run the copy from a temporary place again: the flag goes, as Finder's
    // own move would clear it.
    let xattr = Process()
    xattr.executableURL = URL(fileURLWithPath: "/usr/bin/xattr")
    xattr.arguments = ["-d", "-r", "com.apple.quarantine", dest.path]
    try? xattr.run()
    xattr.waitUntilExit()
    // The downloaded original (in Downloads; never the DMG, which cannot change): to the Trash, so one copy is left.
    if let original = originalLocation(of: app), original.standardizedFileURL != dest.standardizedFileURL,
       (try? original.resourceValues(forKeys: [.volumeIsReadOnlyKey]).volumeIsReadOnly) != true {
      try? fm.trashItem(at: original, resultingItemURL: nil)
    }
    return dest
  }

  /// Where the app really is: for Gatekeeper's temporary copy, the downloaded original (Security's
  /// SecTranslocateCreateOriginalPathForURL, looked up at run time); nil when it cannot be told.
  private func originalLocation(of app: URL) -> URL? {
    guard app.path.contains("/AppTranslocation/") else { return app }
    guard let lib = dlopen("/System/Library/Frameworks/Security.framework/Security", RTLD_LAZY) else { return nil }
    defer { dlclose(lib) }
    guard let sym = dlsym(lib, "SecTranslocateCreateOriginalPathForURL") else { return nil }
    typealias Original = @convention(c) (CFURL, UnsafeMutablePointer<Unmanaged<CFError>?>?) -> Unmanaged<CFURL>?
    let original = unsafeBitCast(sym, to: Original.self)
    return original(app as CFURL, nil)?.takeRetainedValue() as URL?
  }

  /// Set when the app quits for a permission: the next start shows the window.
  private static let reopening = "reopeningForPermission"

  /// Opens the moved copy once this process is gone (one copy at a time: started earlier, it would only show this one).
  private func relaunchWhenQuit(_ app: URL) {
    let wait = Process()
    wait.executableURL = URL(fileURLWithPath: "/bin/sh")
    wait.arguments = ["-c", "while /bin/kill -0 \"$1\" 2>/dev/null; do /bin/sleep 0.2; done; /usr/bin/open \"$2\"", "sh", String(ProcessInfo.processInfo.processIdentifier), app.path]
    try? wait.run()
  }

  // MARK: menu bar

  /// Resources/MenuBarIcon.png (and @2x): Hachi's face as 18 by 18 points, the size of a menu bar icon.
  private static let face: NSImage? = {
    guard let image = NSImage(named: "MenuBarIcon") else { return nil }
    image.size = NSSize(width: 18, height: 18)
    image.accessibilityDescription = L.appName
    return image
  }()

  private func statusChanged() {
    guard let button = statusItem?.button else { return }
    let name = L.appName
    // Hachi's face (Resources/MenuBarIcon.png, a template image: macOS colours it for the menu bar), dimmed until the
    // inbox is linked and connected; a warning sign while it keeps stopping. Without the picture (swift run): a tray.
    let image: NSImage?
    let dimmed: Bool
    switch model.status {
    case .failed:
      image = NSImage(systemSymbolName: "exclamationmark.triangle", accessibilityDescription: name)
      dimmed = false
    case let .linked(connected):
      image = Self.face ?? NSImage(systemSymbolName: "tray.full", accessibilityDescription: name)
      dimmed = !connected
    case .starting, .waitingForCode, .waitingToLink:
      image = Self.face ?? NSImage(systemSymbolName: "tray", accessibilityDescription: name)
      dimmed = true
    }
    image?.isTemplate = true
    button.image = image
    button.appearsDisabled = dimmed
    button.toolTip = "\(name): \(StatusView.statusLine(model.status, host: model.settings.cloudHost))"
    // A new code, or a new error: show the window so that it is seen.
    if model.status != lastShownStatus {
      switch model.status {
      case .waitingToLink, .failed:
        if !sameKind(lastShownStatus, model.status) { window.show() }
      default: break
      }
      lastShownStatus = model.status
      if let dir = snapshotDir {
        snapshots += 1
        let url = dir.appendingPathComponent(String(format: "%02d-%@.png", snapshots, kind(model.status)))
        // After SwiftUI has drawn the new state.
        DispatchQueue.main.asyncAfter(deadline: .now() + 1) { [weak self] in self?.window.snapshot(to: url) }
      }
    }
  }

  private func kind(_ s: InboxStatus) -> String {
    switch s {
    case .starting: return "starting"
    case .waitingForCode: return "waiting-for-code"
    case .waitingToLink: return "waiting-to-link"
    case .linked: return "linked"
    case .failed: return "failed"
    }
  }

  private func sameKind(_ a: InboxStatus?, _ b: InboxStatus) -> Bool {
    switch (a, b) {
    case (.waitingToLink?, .waitingToLink), (.failed?, .failed): return true
    default: return false
    }
  }

  func menuNeedsUpdate(_ menu: NSMenu) {
    menu.removeAllItems()
    let name = L.appName
    let head = NSMenuItem(title: StatusView.statusLine(model.status, host: model.settings.cloudHost), action: nil, keyEquivalent: "")
    head.isEnabled = false
    menu.addItem(head)
    menu.addItem(.separator())
    menu.addItem(item(L.t("menu.showWindow", name), #selector(showWindow)))
    switch model.status {
    case let .waitingToLink(code, _):
      menu.addItem(item(L.t("menu.copyCode", code), #selector(copyCode)))
      menu.addItem(item(L.t("menu.openPairing"), #selector(openPairing)))
    case .linked:
      menu.addItem(item(L.t("menu.openHachi"), #selector(openHachi)))
      if model.messages == .off { menu.addItem(item(L.t("menu.connectMessages"), #selector(connectMessages))) }
    case .failed:
      menu.addItem(item(L.t("failed.retry"), #selector(retry)))
    case .starting, .waitingForCode:
      break
    }
    menu.addItem(.separator())
    model.readLoginItem()
    let login = item(L.t("menu.startAtLogin"), #selector(toggleLogin))
    login.state = model.startsAtLogin ? .on : .off
    menu.addItem(login)
    if let updater {
      let check = NSMenuItem(title: L.t("menu.checkForUpdates"), action: #selector(SPUStandardUpdaterController.checkForUpdates(_:)), keyEquivalent: "")
      check.target = updater
      menu.addItem(check)
    }
    menu.addItem(item(L.t("menu.showLogs"), #selector(showLogs)))
    menu.addItem(.separator())
    menu.addItem(item(L.t("app.quit", name), #selector(quit), key: "q"))
  }

  private func item(_ title: String, _ action: Selector, key: String = "") -> NSMenuItem {
    let i = NSMenuItem(title: title, action: action, keyEquivalent: key)
    i.target = self
    return i
  }

  @objc private func copyCode() { model.copyCode() }
  @objc private func openPairing() { model.openPairingPage() }
  @objc private func openHachi() { model.openHachi() }
  @objc private func retry() { model.retry() }
  @objc private func showLogs() { model.showLogs() }
  @objc private func toggleLogin() { model.setStartsAtLogin(!model.startsAtLogin) }
  @objc private func quit() {
    quitFromMenu = true
    NSApp.terminate(nil)
  }
  @objc private func connectMessages() {
    model.connectMessages()
    window.show()
  }
}


/// Sparkle installs a quietly downloaded update when the app quits. This one lives in the menu bar and rarely quits, so
/// it installs it at once instead: the app quits (stopping the inbox as Quit does), the update goes in and the app opens
/// again, so the inbox is away for a few seconds.
final class QuietUpdates: NSObject, SPUUpdaterDelegate {
  private(set) var installing = false

  func updater(_ updater: SPUUpdater, willInstallUpdateOnQuit item: SUAppcastItem, immediateInstallationBlock immediateInstallHandler: @escaping () -> Void) -> Bool {
    installing = true
    immediateInstallHandler()
    return true
  }
}
