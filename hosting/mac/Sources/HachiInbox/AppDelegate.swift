// The menu bar item and its menu, the window, Sparkle, and starting and stopping the inbox with the app.
import AppKit
import InboxCore
import Sparkle

final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
  private var model: InboxModel!
  private var statusItem: NSStatusItem!
  private var window: StatusWindowController!
  private var updater: SPUStandardUpdaterController?
  private var stopped = false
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
    if let feed = Bundle.main.object(forInfoDictionaryKey: "SUFeedURL") as? String, !feed.isEmpty {
      updater = SPUStandardUpdaterController(startingUpdater: true, updaterDelegate: nil, userDriverDelegate: nil)
    }

    signal(SIGTERM, SIG_IGN)
    let term = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .main)
    // terminate() runs a loop until the inbox has stopped: start it from the run loop, not inside this main-queue block.
    term.setEventHandler { RunLoop.main.perform { NSApp.terminate(nil) } }
    term.resume()
    termSource = term

    model.onChange = { [weak self] in self?.statusChanged() }
    model.applyLoginDefault()
    model.start()
    statusChanged()
    // Not linked yet: the first thing it needs is its code, so the window opens by itself. Once linked (a start at
    // login, most often) the app stays in the menu bar.
    if !LinkFiles.isLinked(configFile: paths.configFile) { window.show() }
  }

  func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
    if stopped || model == nil { return .terminateNow }
    stopped = true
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

  // MARK: menu bar

  private func statusChanged() {
    guard let button = statusItem?.button else { return }
    let symbol: String
    switch model.status {
    case .starting, .waitingForCode: symbol = "tray"
    case .waitingToLink: symbol = "tray.and.arrow.down"
    case let .linked(connected): symbol = connected ? "tray.full" : "tray"
    case .failed: symbol = "exclamationmark.triangle"
    }
    let name = L.appName
    let image = NSImage(systemSymbolName: symbol, accessibilityDescription: name)
    image?.isTemplate = true
    button.image = image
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
  @objc private func quit() { NSApp.terminate(nil) }
}
