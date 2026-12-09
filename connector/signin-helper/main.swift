// J-Inbox's sign-in window, for chat apps whose only sign-in is their own website (Beeper's cookies
// step: Instagram, for one; X's x.com on hachi-bridged). The Mac connector's "J-Inbox Sign-in.app", and (task #414) the
// self-hosted Mac app's "Hachi Sign-in.app" inside Hachi Inbox.app (hosting/mac/build.sh): its menus say the name it runs as.
// The connector starts it and writes one JSON line on its stdin:
//   {"title", "url", "userAgent"?, "expectedFinalURLRegex"?, "fields": [{"id", "name", "type", "optional"?}], "extractJS"?}
// It shows the site in a window with that title. When the page's address matches
// expectedFinalURLRegex (any address when there is none), it collects exactly the fields asked for
// (cookies from the web view's cookie store, HttpOnly ones too, local storage keys, request headers the page sends;
// Beeper's extractJS is run as the docs say, as an opaque helper whose answer may hold some of
// the fields). Once every field that is not optional has a value, and the values have stood still for a moment (X changes
// its ct0 cookie right after signing in, and the one sent must be the session's: the iPhone app's sheet waits the same), it
// writes {"fields": {...}, "lastURL": "..."} as one line on stdout, then quits. No passkeys (noPasskeyScript): a site's
// passkey request fails at once and the window says what to click instead.
// Closing the window writes {"closed": true}. When its stdin closes (the connector stopped or
// cancelled the sign-in) it quits at once. Nothing is ever written to disk or to stderr: the web
// view's data store is not persistent, and the values only go to the connector, which hands them
// to Beeper. On stdout before the answer: {"event": "shown", "editKeys": [...]} once the window is
// on screen. Its menu bar has Edit (Cut, Copy, Paste, Select All, Undo, Redo) so pasting works.
import AppKit
import Foundation
import WebKit

struct Field: Decodable {
  let id: String
  let name: String
  let type: String
  /** The bridge can do without it: the window does not wait for it (sent when the site set it). */
  let optional: Bool?
}

/** The name this runs as ("J-Inbox Sign-in", or the Mac app's "Hachi Sign-in"): its menus say it. */
let appName = ProcessInfo.processInfo.processName

/**
 * Safari's own words at the end of the user agent, where the bridge gives none: WKWebView leaves out Version and Safari, and
 * some sign-in pages turn such a browser away (the iPhone app's sheet adds them too). Safari's version follows macOS's (16
 * on macOS 13, 17 on 14, 18 on 15; 26 on 26).
 */
func safariName() -> String {
  let os = ProcessInfo.processInfo.operatingSystemVersion.majorVersion
  return "Version/\(os >= 26 ? os : os + 3).0 Safari/605.1.15"
}

struct Request: Decodable {
  let title: String
  let url: String
  let userAgent: String?
  let expectedFinalURLRegex: String?
  let fields: [Field]
  let extractJS: String?
}

let out = FileHandle.standardOutput
var answered = false

func say(_ obj: [String: Any]) {
  guard let data = try? JSONSerialization.data(withJSONObject: obj, options: []) else { return }
  out.write(data)
  out.write("\n".data(using: .utf8)!)
}

func finish(_ obj: [String: Any]) {
  if answered { return }
  answered = true
  say(obj)
  exit(0)
}

/** The first line of stdin, read off the main thread; then waits for its end (the connector went away). */
func readRequest(_ done: @escaping (Request?) -> Void) {
  DispatchQueue.global().async {
    var buf = Data()
    let input = FileHandle.standardInput
    var request: Request? = nil
    var delivered = false
    while true {
      let chunk = input.availableData
      if chunk.isEmpty { break }
      if delivered { continue }
      buf.append(chunk)
      if buf.count > 1_000_000 { break }
      if let nl = buf.firstIndex(of: 0x0A) {
        request = try? JSONDecoder().decode(Request.self, from: buf.subdata(in: buf.startIndex..<nl))
        delivered = true
        let r = request
        DispatchQueue.main.async { done(r) }
      }
    }
    // stdin closed: the connector cancelled the sign-in or stopped.
    DispatchQueue.main.async {
      if !delivered { done(nil) } else { exit(0) }
    }
  }
}

/** The page's request headers, by name (lowercase), for "header" fields: the page's own fetch and XHR calls. */
func headerScript(_ names: [String]) -> String {
  let list = (try? String(data: JSONSerialization.data(withJSONObject: names.map { $0.lowercased() }), encoding: .utf8)) ?? "[]"
  return """
  (() => {
    const want = new Set(\(list));
    const post = (k, v) => { try { if (want.has(String(k).toLowerCase())) window.webkit.messageHandlers.jinboxHeaders.postMessage([String(k).toLowerCase(), String(v)]); } catch (e) {} };
    const f = window.fetch;
    if (f) window.fetch = function (input, init) {
      try {
        const h = new Headers((init && init.headers) || (input && input.headers) || {});
        h.forEach((v, k) => post(k, v));
      } catch (e) {}
      return f.apply(this, arguments);
    };
    const set = XMLHttpRequest.prototype.setRequestHeader;
    XMLHttpRequest.prototype.setRequestHeader = function (k, v) { post(k, v); return set.apply(this, arguments); };
  })();
  """
}

/**
 * No passkeys in the window (task #414, HACHI-FEEDBACK #19, as the iPhone app's sheet does). macOS lets an app's web view use
 * a passkey only for that app's own associated domains, so x.com's passkey step can only fail here ("We had a problem with
 * your passkey or security key"). The page is told no passkey is on this Mac (so a site that checks first offers its other
 * ways), and a passkey request fails at once, as it would anyway, and tells the window, which says what to click. In the
 * page's own world: the site's scripts must see it.
 */
let noPasskeyScript = #"""
(() => {
  try {
    const tell = () => { try { window.webkit.messageHandlers.hachiPasskey.postMessage(1); } catch (e) {} };
    const no = () => Promise.resolve(false);
    const P = window.PublicKeyCredential;
    if (P) {
      for (const k of ['isUserVerifyingPlatformAuthenticatorAvailable', 'isConditionalMediationAvailable']) {
        try { Object.defineProperty(P, k, { value: no, configurable: true, writable: true }); } catch (e) {}
      }
    }
    const c = navigator.credentials;
    if (c) {
      for (const k of ['get', 'create']) {
        const own = c[k];
        if (typeof own !== 'function') continue;
        try {
          Object.defineProperty(c, k, { configurable: true, writable: true, value: function (o) {
            if (o && o.publicKey) {
              // A passkey autofill offer (mediation "conditional") is asked on page load: refused quietly; only a real
              // passkey request (the person chose a passkey) shows the note (task #414's real test: it showed all the time).
              if (o.mediation !== 'conditional') tell();
              return Promise.reject(new DOMException('Passkeys are not available here.', 'NotAllowedError'));
            }
            return own.apply(c, arguments);
          } });
        } catch (e) {}
      }
    }
  } catch (e) {}
})();
"""#

/**
 * The domains one chat app signs in on (as the iPhone app's sheet): X on x.com and twitter.com, Facebook and Messenger on
 * both of theirs, the others their own. Empty for any other host.
 */
func siteFamily(_ host: String) -> [String] {
  let families = [["x.com", "twitter.com"], ["instagram.com"], ["facebook.com", "messenger.com"], ["linkedin.com"]]
  let h = host.lowercased()
  return families.first { f in f.contains { h == $0 || h.hasSuffix("." + $0) } } ?? []
}

/** The account a site signs in with, by its host (Messenger's is Facebook's), else the host. */
func accountName(_ host: String) -> String {
  let h = host.lowercased()
  let known = [("x.com", "X"), ("twitter.com", "X"), ("instagram.com", "Instagram"), ("facebook.com", "Facebook"), ("messenger.com", "Facebook"), ("linkedin.com", "LinkedIn")]
  return known.first { h == $0.0 || h.hasSuffix("." + $0.0) }?.1 ?? host
}

final class SignIn: NSObject, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler {
  let req: Request
  let window: NSWindow
  let web: WKWebView
  let address = NSTextField(labelWithString: "")
  /** A note over the page (a passkey asked for: what to click instead), hidden until there is one. */
  let note = NSTextField(wrappingLabelWithString: "")
  let noteBar = NSStackView()
  /** The window's column (the address, the note, the page). */
  let stack = NSStackView()
  /** The account the site signs in with ("X"), named in the note. */
  let account: String
  /** The domains of this sign-in's app (siteFamily); a test's page on this Mac (127.0.0.1) counts as its own. */
  let ownDomains: [String]
  let localTest: Bool
  var headers: [String: String] = [:]
  var collecting = false
  var timer: Timer?
  var urlWatch: NSKeyValueObservation?
  let finalURL: NSRegularExpression?
  /** Every required field has had a value since `first`; these values since `since`. */
  var settling: (values: [String: String], since: Date, first: Date)?
  /** How long complete values must stand still, and how long to wait for that at most (then the latest go). */
  static let settle: TimeInterval = 1.5
  static let settleAtMost: TimeInterval = 10

  init(_ req: Request) {
    self.req = req
    let host = URL(string: req.url)?.host ?? ""
    account = accountName(host)
    ownDomains = siteFamily(host)
    localTest = ["127.0.0.1", "localhost"].contains(host)
    finalURL = req.expectedFinalURLRegex.flatMap { try? NSRegularExpression(pattern: $0) }
    let config = WKWebViewConfiguration()
    // Nothing of the site (cookies, storage, cache) is kept on disk.
    config.websiteDataStore = WKWebsiteDataStore.nonPersistent()
    config.applicationNameForUserAgent = safariName()
    let headerNames = req.fields.filter { $0.type == "header" }.map { $0.name }
    let controller = WKUserContentController()
    config.userContentController = controller
    web = WKWebView(frame: .zero, configuration: config)
    window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 900, height: 720), styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
    super.init()
    controller.addUserScript(WKUserScript(source: noPasskeyScript, injectionTime: .atDocumentStart, forMainFrameOnly: false))
    controller.add(self, name: "hachiPasskey")
    if !headerNames.isEmpty {
      controller.addUserScript(WKUserScript(source: headerScript(headerNames), injectionTime: .atDocumentStart, forMainFrameOnly: false))
      controller.add(self, name: "jinboxHeaders")
    }
    if let ua = req.userAgent, !ua.isEmpty { web.customUserAgent = ua }
    web.navigationDelegate = self
    web.uiDelegate = self

    window.title = req.title
    window.isReleasedWhenClosed = false
    window.delegate = self
    address.font = NSFont.systemFont(ofSize: 12)
    address.textColor = .secondaryLabelColor
    address.alignment = .center
    address.lineBreakMode = .byTruncatingMiddle
    let bar = NSStackView(views: [address])
    bar.orientation = .horizontal
    bar.distribution = .fill
    bar.edgeInsets = NSEdgeInsets(top: 6, left: 12, bottom: 6, right: 12)
    // The note's strip, under the address: hidden until a note comes (showNote).
    let icon = NSImageView(image: NSImage(systemSymbolName: "exclamationmark.triangle.fill", accessibilityDescription: nil) ?? NSImage())
    icon.contentTintColor = .systemOrange
    icon.setContentHuggingPriority(.required, for: .horizontal)
    note.font = NSFont.systemFont(ofSize: 13)
    note.textColor = .labelColor
    note.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
    noteBar.setViews([icon, note], in: .leading)
    noteBar.orientation = .horizontal
    noteBar.alignment = .top
    noteBar.spacing = 8
    noteBar.edgeInsets = NSEdgeInsets(top: 8, left: 12, bottom: 8, right: 12)
    noteBar.wantsLayer = true
    noteBar.layer?.backgroundColor = NSColor.systemYellow.withAlphaComponent(0.22).cgColor
    noteBar.isHidden = true
    stack.setViews([bar, noteBar, web], in: .leading)
    stack.orientation = .vertical
    stack.spacing = 0
    stack.alignment = .width
    window.contentView = stack
    // The address and the note across the whole window (the address centred in it).
    address.setContentHuggingPriority(.defaultLow, for: .horizontal)
    bar.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
    window.center()
    urlWatch = web.observe(\.url, options: [.new]) { [weak self] _, _ in
      DispatchQueue.main.async { self?.check() }
    }
  }

  func start() {
    guard let url = URL(string: req.url), url.scheme == "https" || (url.scheme == "http" && (url.host == "127.0.0.1" || url.host == "localhost")) else {
      finish(["error": "bad url"])
      return
    }
    showAddress(url)
    web.load(URLRequest(url: url))
    NSApp.activate(ignoringOtherApps: true)
    window.makeKeyAndOrderFront(nil)
    window.orderFrontRegardless()
    // The site may set what Beeper needs a little after the page loads.
    timer = Timer.scheduledTimer(withTimeInterval: 1.5, repeats: true) { [weak self] _ in self?.check() }
  }

  func showAddress(_ url: URL?) {
    guard let url = url else { return }
    address.stringValue = (url.scheme == "https" ? "🔒 " : "") + (url.host ?? "")
  }

  func atFinalURL() -> Bool {
    guard let s = web.url?.absoluteString else { return false }
    guard let re = finalURL else { return true }
    return re.firstMatch(in: s, range: NSRange(s.startIndex..., in: s)) != nil
  }

  func check() {
    showAddress(web.url)
    if collecting || answered || !atFinalURL() { return }
    collecting = true
    collect { values in
      self.collecting = false
      if answered { return }
      // The page moved on while the values came: looked at again on its next load.
      guard self.atFinalURL() else {
        self.settling = nil
        return
      }
      // Done once every required field has a value; optional ones go along when the site set them.
      let wanted = Set(self.req.fields.map { $0.id })
      let required = Set(self.req.fields.filter { $0.optional != true }.map { $0.id })
      let got = values.filter { wanted.contains($0.key) && !$0.value.isEmpty }
      guard !got.isEmpty, required.isSubset(of: Set(got.keys)) else {
        self.settling = nil
        return
      }
      // And once they stand still (X's ct0 changes right after signing in), or after settleAtMost.
      let now = Date()
      let first = self.settling?.first ?? now
      let since = self.settling?.values == got ? self.settling!.since : now
      if now.timeIntervalSince(since) >= SignIn.settle || now.timeIntervalSince(first) >= SignIn.settleAtMost {
        finish(["fields": got, "lastURL": self.web.url?.absoluteString ?? ""])
        return
      }
      self.settling = (got, since, first)
      DispatchQueue.main.asyncAfter(deadline: .now() + SignIn.settle + 0.1) { self.check() }
    }
  }

  func collect(_ done: @escaping ([String: String]) -> Void) {
    var values: [String: String] = [:]
    let group = DispatchGroup()
    // Beeper's extract script first: whatever it answers for the fields asked for counts.
    if let js = req.extractJS, !js.isEmpty {
      group.enter()
      web.callAsyncJavaScript("return await (\(js));", arguments: [:], in: nil, in: .page) { result in
        if case .success(let v) = result, let dict = v as? [String: Any] {
          for (k, x) in dict { if let s = x as? String { values[k] = s } }
        }
        group.leave()
      }
    }
    let cookieFields = req.fields.filter { $0.type == "cookie" }
    if !cookieFields.isEmpty {
      group.enter()
      web.configuration.websiteDataStore.httpCookieStore.getAllCookies { cookies in
        let host = self.web.url?.host ?? ""
        for f in cookieFields {
          let named = cookies.filter { $0.name == f.name }
          let best = named.first { c in let d = c.domain.hasPrefix(".") ? String(c.domain.dropFirst()) : c.domain; return host == d || host.hasSuffix("." + d) } ?? named.first
          if let c = best, values[f.id] == nil { values[f.id] = c.value }
        }
        group.leave()
      }
    }
    for f in req.fields where f.type == "local_storage" {
      group.enter()
      web.callAsyncJavaScript("return window.localStorage.getItem(key);", arguments: ["key": f.name], in: nil, in: .page) { result in
        if case .success(let v) = result, let s = v as? String, values[f.id] == nil { values[f.id] = s }
        group.leave()
      }
    }
    for f in req.fields where f.type == "header" {
      if let v = headers[f.name.lowercased()], values[f.id] == nil { values[f.id] = v }
    }
    group.notify(queue: .main) { done(values) }
  }

  /** A note over the page, until the window closes. */
  func showNote(_ text: String) {
    if answered { return }
    note.stringValue = text
    if noteBar.isHidden {
      noteBar.isHidden = false
      // Shown, it is in the column again (a hidden one is detached, and its constraints with it).
      noteBar.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
    }
    NSAccessibility.post(element: note, notification: .announcementRequested, userInfo: [.announcement: text, .priority: NSAccessibilityPriorityLevel.high.rawValue])
  }

  /** The note for a page that asked for a passkey (noPasskeyScript): what to click instead. */
  var passkeyNote: String {
    "Passkeys don't work here. Click “Use a different method” or “Try another way” and sign in with your \(account) password."
  }

  /** A host of this sign-in's own app (siteFamily), or the test page's own on this Mac: another site's frame never counts. */
  func ours(_ host: String) -> Bool {
    let h = host.lowercased()
    if localTest { return ["127.0.0.1", "localhost"].contains(h) }
    return !h.isEmpty && ownDomains.contains { h == $0 || h.hasSuffix("." + $0) }
  }

  func userContentController(_ c: WKUserContentController, didReceive message: WKScriptMessage) {
    // A passkey asked for: the note, only from a frame of the chat app's own sites over https (an ad's or another site's frame
    // may post too: the script is in every frame).
    if message.name == "hachiPasskey" {
      let origin = message.frameInfo.securityOrigin
      if ours(origin.host), origin.protocol == "https" || localTest { showNote(passkeyNote) }
      return
    }
    if let pair = message.body as? [String], pair.count == 2 { headers[pair[0]] = pair[1] }
  }

  func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) { check() }

  // A site's own pop-up (a "Continue with ..." button): shown in this window.
  func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration, for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
    if let url = action.request.url { webView.load(URLRequest(url: url)) }
    return nil
  }

  var shown = false
  func windowDidChangeOcclusionState(_ notification: Notification) {
    if !shown && window.occlusionState.contains(.visible) {
      shown = true
      say(["event": "shown", "onScreen": true, "editKeys": editKeys()])
    }
  }

  func windowWillClose(_ notification: Notification) { finish(["closed": true]) }
}

/**
 * The menu bar: Close and Quit, and Edit with the standard commands. A web view gets Cmd+V, Cmd+C,
 * Cmd+X, Cmd+A and Cmd+Z only through the main menu's key equivalents: without this menu a pasted
 * password or code never arrives.
 */
func mainMenu() -> NSMenu {
  let main = NSMenu()
  let appItem = NSMenuItem()
  main.addItem(appItem)
  let appMenu = NSMenu(title: appName)
  appMenu.addItem(withTitle: "Close Window", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
  appMenu.addItem(.separator())
  appMenu.addItem(withTitle: "Quit \(appName)", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
  appItem.submenu = appMenu
  let editItem = NSMenuItem()
  main.addItem(editItem)
  let edit = NSMenu(title: "Edit")
  edit.addItem(withTitle: "Undo", action: Selector(("undo:")), keyEquivalent: "z")
  edit.addItem(withTitle: "Redo", action: Selector(("redo:")), keyEquivalent: "z").keyEquivalentModifierMask = [.command, .shift]
  edit.addItem(.separator())
  edit.addItem(withTitle: "Cut", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
  edit.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
  edit.addItem(withTitle: "Paste", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
  edit.addItem(withTitle: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
  editItem.submenu = edit
  return main
}

/** The Edit menu's key equivalents (the "shown" event names them, so a test sees the menu is there). */
func editKeys() -> [String] {
  guard let edit = NSApp.mainMenu?.items.first(where: { $0.submenu?.title == "Edit" })?.submenu else { return [] }
  return edit.items.filter { !$0.keyEquivalent.isEmpty && $0.action != nil }.map { ($0.keyEquivalentModifierMask.contains(.shift) ? "shift+" : "") + $0.keyEquivalent }
}

let app = NSApplication.shared
app.setActivationPolicy(.regular)
app.mainMenu = mainMenu()
// Quit is the same as closing the window: the connector hears {"closed": true}.
NotificationCenter.default.addObserver(forName: NSApplication.willTerminateNotification, object: nil, queue: nil) { _ in finish(["closed": true]) }
var signIn: SignIn?
readRequest { req in
  guard let req = req, !req.fields.isEmpty else {
    finish(["error": "no request"])
    return
  }
  signIn = SignIn(req)
  signIn?.start()
}
app.run()
