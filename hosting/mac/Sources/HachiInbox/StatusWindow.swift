// The app's one window: the state, and while waiting to be linked the code, large, with Copy and Open buttons.
import AppKit
import InboxCore
import SwiftUI

struct StatusView: View {
  @ObservedObject var model: InboxModel

  var body: some View {
    VStack(alignment: .leading, spacing: 16) {
      header
      Divider()
      content
      Spacer(minLength: 0)
      Divider()
      footer
    }
    .padding(24)
    .padding(.top, 12)
    // One size for every state, so that the window does not jump when the state changes: the tallest state
    // (waiting to be linked, with the login message under the toggle) needs about 430. Long messages are cut
    // to a few lines; the whole text is in the log.
    .frame(width: 440, height: 472, alignment: .topLeading)
    .background(Color(nsColor: .hachiBackground).ignoresSafeArea())
  }

  private var header: some View {
    HStack(spacing: 12) {
      Image(nsImage: NSApp.applicationIconImage)
        .resizable()
        .frame(width: 48, height: 48)
      VStack(alignment: .leading, spacing: 3) {
        Text(L.appName).font(.title3.weight(.semibold))
        HStack(spacing: 6) {
          Circle().fill(dotColor).frame(width: 8, height: 8)
          Text(Self.statusLine(model.status, host: model.settings.cloudHost))
            .font(.subheadline)
            .foregroundColor(.secondary)
            .accessibilityIdentifier("status")
        }
      }
    }
  }

  @ViewBuilder private var content: some View {
    switch model.status {
    case .starting:
      HStack(spacing: 10) {
        Ring()
        Text(L.t("starting.body")).foregroundColor(.secondary)
      }
    case let .waitingForCode(message):
      VStack(alignment: .leading, spacing: 10) {
        Text(L.t("waitingForCode.title")).font(.title3).bold()
        HStack(alignment: .top, spacing: 10) {
          Ring()
          Text(L.t("waitingForCode.body", message)).foregroundColor(.secondary).lineLimit(4).fixedSize(horizontal: false, vertical: true)
        }
      }
    case let .waitingToLink(code, expires):
      VStack(alignment: .leading, spacing: 10) {
        Text(L.t("link.title")).font(.title3).bold()
        Text(L.t("link.step1"))
        Text(L.t("link.step2"))
        Text(code)
          .font(.system(size: 44, weight: .semibold, design: .monospaced))
          .textSelection(.enabled)
          .frame(maxWidth: .infinity)
          .padding(.vertical, 6)
          .accessibilityIdentifier("pairing-code")
        HStack {
          Button(model.copied ? L.t("link.copied") : L.t("link.copy")) { model.copyCode() }.buttonStyle(PillButton(primary: false))
          Button(L.t("link.open")) { model.openPairingPage() }.buttonStyle(PillButton()).keyboardShortcut(.defaultAction)
        }
        .frame(maxWidth: .infinity)
        Text(L.t("link.expires", Self.time(expires))).font(.caption).foregroundColor(.secondary)
        Text(L.t("link.warning")).font(.caption).foregroundColor(.secondary).fixedSize(horizontal: false, vertical: true)
      }
    case .linked where model.messages == .needsAccess:
      MessagesGuide(model: model, step: .read, byHand: MessagesAccess.addsByHand(ProcessInfo.processInfo.operatingSystemVersion))
    case .linked where model.messages == .needsControl:
      MessagesGuide(model: model, step: .control, byHand: MessagesAccess.addsByHand(ProcessInfo.processInfo.operatingSystemVersion))
    case .linked:
      VStack(alignment: .leading, spacing: 10) {
        Text(L.t("linked.title")).font(.title3).bold()
        Text(L.t("linked.body")).fixedSize(horizontal: false, vertical: true)
        Text(L.t("linked.keepRunning")).font(.caption).foregroundColor(.secondary).fixedSize(horizontal: false, vertical: true)
        HStack {
          if model.messages == .off { Button(L.t("messages.connect")) { model.connectMessages() }.buttonStyle(PillButton(primary: false)).accessibilityIdentifier("connect-imessage") }
          Button(L.t("linked.open")) { model.openHachi() }.buttonStyle(PillButton()).keyboardShortcut(.defaultAction)
        }
        .padding(.top, 4)
        if model.messages == .on {
          Label(L.t("messages.on"), systemImage: "checkmark.circle.fill").font(.subheadline).foregroundColor(.secondary)
          if !model.canControl { Button(L.t("messages.more")) { model.openControlSettings() }.buttonStyle(.link) }
        } else if model.messages == .cannotSend {
          Text(L.t("messages.cannotSend", L.appName)).font(.subheadline).foregroundColor(.secondary).fixedSize(horizontal: false, vertical: true)
          Button(L.t("messages.openSettings")) { model.openAutomationSettings() }.buttonStyle(.link)
        }
      }
    case let .failed(message):
      VStack(alignment: .leading, spacing: 10) {
        Text(L.t("failed.title")).font(.title3).bold()
        Text(message).font(.system(.body, design: .monospaced)).textSelection(.enabled).lineLimit(6).truncationMode(.middle).fixedSize(horizontal: false, vertical: true)
        Text(L.t("failed.body")).foregroundColor(.secondary)
        HStack {
          Button(L.t("menu.showLogs")) { model.showLogs() }.buttonStyle(PillButton(primary: false))
          Button(L.t("failed.retry")) { model.retry() }.buttonStyle(PillButton()).keyboardShortcut(.defaultAction)
        }
      }
    }
  }

  private var footer: some View {
    VStack(alignment: .leading, spacing: 6) {
      HStack {
        Toggle(L.t("login.toggle"), isOn: Binding(get: { model.startsAtLogin }, set: { model.setStartsAtLogin($0) }))
        Spacer()
        Button(L.t("menu.showLogs")) { model.showLogs() }.buttonStyle(.link)
      }
      if let msg = model.loginMessage {
        Text(msg).font(.caption).foregroundColor(.secondary)
      }
    }
  }

  private var dotColor: Color {
    switch model.status {
    case .starting, .waitingForCode: return .gray
    case .waitingToLink: return .orange
    case let .linked(connected): return connected ? .green : .yellow
    case .failed: return .red
    }
  }

  static func statusLine(_ status: InboxStatus, host: String) -> String {
    switch status {
    case .starting: return L.t("status.starting")
    case .waitingToLink: return L.t("status.waiting")
    case .waitingForCode: return L.t("status.waitingForCode")
    case let .linked(connected): return connected ? L.t("status.linked.connected", host) : L.t("status.linked.connecting", host)
    case .failed: return L.t("status.failed")
    }
  }

  static func time(_ date: Date) -> String {
    let f = DateFormatter()
    f.dateStyle = .none
    f.timeStyle = .short
    return f.string(from: date)
  }
}

/// The one thing macOS wants before Hachi can read Messages, or work its window. It goes away by itself once that is done.
struct MessagesGuide: View {
  enum Step { case read, control }
  @ObservedObject var model: InboxModel
  let step: Step
  /// macOS 27.3 and later: the owner adds the app to the list.
  let byHand: Bool

  private var lines: [String] {
    switch step {
    case .read: return byHand ? ["messages.hand1", "messages.hand2", "messages.hand3"] : ["messages.step1", "messages.step2"]
    case .control: return byHand ? ["messages.control.hand1", "messages.control.hand2", "messages.control.hand3"] : ["messages.control.step1"]
    }
  }

  var body: some View {
    VStack(alignment: .leading, spacing: 10) {
      Text(L.t(step == .read ? "messages.title" : "messages.control.title")).font(.title3).bold()
      ForEach(lines, id: \.self) { key in
        Text(L.t(key, L.appName)).fixedSize(horizontal: false, vertical: true)
      }
      HStack {
        Button(L.t("messages.notNow")) { step == .read ? model.cancelMessages() : model.skipControl() }.buttonStyle(PillButton(primary: false))
        Button(L.t("messages.openSettings")) { step == .read ? model.openMessagesSettings() : model.openControlSettings() }.buttonStyle(PillButton()).keyboardShortcut(.defaultAction)
      }
      .padding(.top, 4)
      HStack(spacing: 10) {
        Ring()
        Text(L.t("messages.waiting")).font(.caption).foregroundColor(.secondary)
        Button(L.t("messages.reopen", L.appName)) { model.reopen?() }.buttonStyle(.link).font(.caption)
      }
      Text(L.t(step == .read ? "messages.privacy" : "messages.control.why")).font(.caption).foregroundColor(.secondary).fixedSize(horizontal: false, vertical: true)
    }
  }
}

/// The product's one spinner (2026-12-08, task #404), as the web's (web/src/ui/kit.tsx Spinner) and the iPhone's
/// (mobile/src/ui/kit/spinner.tsx) at their default size: 19 pt across, a 2 pt line, the whole ring in the colour at 22%,
/// its top quarter in the full colour, turning clockwise once in 0.8 s; still with Reduce Motion. Decorative: the words
/// beside it say what it waits for.
struct Ring: View {
  var size: CGFloat = 19
  var line: CGFloat = 2
  var color: Color = .secondary
  @Environment(\.accessibilityReduceMotion) private var reduceMotion

  var body: some View {
    TimelineView(.animation(paused: reduceMotion)) { context in
      let turn = reduceMotion ? 0 : context.date.timeIntervalSinceReferenceDate.truncatingRemainder(dividingBy: 0.8) / 0.8
      ZStack {
        Circle().inset(by: line / 2).stroke(color.opacity(0.22), lineWidth: line)
        Circle().inset(by: line / 2).trim(from: 0.625, to: 0.875).stroke(color, lineWidth: line)
      }
      .rotationEffect(.degrees(turn * 360))
    }
    .frame(width: size, height: size)
    .accessibilityHidden(true)
  }
}

/// Hachi's buttons, as on its web pages: a pill, filled with the text colour (black in light mode, white in dark) for
/// the main action, outlined for the others.
struct PillButton: ButtonStyle {
  var primary = true

  func makeBody(configuration: Configuration) -> some View {
    configuration.label
      .font(.body.weight(.medium))
      .padding(.horizontal, 16)
      .padding(.vertical, 7)
      .foregroundColor(primary ? Color(nsColor: .hachiBackground) : .primary)
      .background(Capsule().fill(primary ? Color.primary : Color.clear))
      .overlay(Capsule().strokeBorder(Color.primary.opacity(primary ? 0 : 0.25), lineWidth: 1))
      .opacity(configuration.isPressed ? 0.7 : 1)
      .contentShape(Capsule())
  }
}

/// The window around StatusView: one, made once, shown again from the menu.
final class StatusWindowController: NSWindowController, NSWindowDelegate {
  convenience init(model: InboxModel) {
    let host = NSHostingController(rootView: StatusView(model: model))
    let window = NSWindow(contentViewController: host)
    // Plain black (dark mode) or white (light), title bar included: the view runs under a see-through title bar,
    // which keeps only the three buttons (the title is still there for VoiceOver and the Window menu).
    window.styleMask = [.titled, .closable, .miniaturizable, .fullSizeContentView]
    window.titlebarAppearsTransparent = true
    window.titleVisibility = .hidden
    window.backgroundColor = .hachiBackground
    window.title = L.appName
    window.isReleasedWhenClosed = false
    // The view's own size, every time: no saved frame, which a build with another size would leave behind and
    // which would then cut the view off.
    window.setContentSize(host.view.fittingSize)
    window.center()
    self.init(window: window)
    window.delegate = self
  }

  /// The window as the app draws it, as a PNG (a test aid: it needs no Screen Recording permission).
  func snapshot(to url: URL) {
    // The window's own layers, drawn into a bitmap (cacheDisplay leaves SwiftUI's text out).
    guard let frame = window?.contentView?.superview ?? window?.contentView, let layer = frame.layer else { return }
    let scale = window?.backingScaleFactor ?? 2
    let size = frame.bounds.size
    guard let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(size.width * scale), pixelsHigh: Int(size.height * scale), bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0),
          let ctx = NSGraphicsContext(bitmapImageRep: rep)?.cgContext else { return }
    ctx.setFillColor(NSColor.hachiBackground.cgColor)
    ctx.fill(CGRect(x: 0, y: 0, width: size.width * scale, height: size.height * scale))
    ctx.scaleBy(x: scale, y: scale)
    if !frame.isFlipped {} else { ctx.translateBy(x: 0, y: size.height); ctx.scaleBy(x: 1, y: -1) }
    layer.render(in: ctx)
    guard let png = rep.representation(using: .png, properties: [:]) else { return }
    // Never on the main thread: a write may wait on a permission prompt (a folder on another disk).
    DispatchQueue.global().async { try? png.write(to: url) }
  }

  func show() {
    // A menu bar app is not active by itself: bring the window to the front.
    NSApp.activate(ignoringOtherApps: true)
    showWindow(nil)
    window?.makeKeyAndOrderFront(nil)
  }
}

extension NSColor {
  /// The window's background: black in dark mode, white in light mode, as Hachi's own pages.
  static let hachiBackground = NSColor(name: "HachiBackground") { appearance in
    appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? .black : .white
  }
}
