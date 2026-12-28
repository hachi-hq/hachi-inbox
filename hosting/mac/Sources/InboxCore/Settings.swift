// What a build of the app is set to (build.sh writes it into Info.plist) and where the inbox keeps its files.
import Foundation

/// The build settings the app reads from its Info.plist.
public struct InboxSettings: Equatable {
  /// The Hachi the inbox links to: https://app.hachi.im, or https://dev.hachi.im for a dev build.
  public var cloudURL: URL
  /// The folder name under ~/Library/Application Support and ~/Library/Logs ("Hachi Inbox", "Hachi Inbox Dev").
  public var folderName: String
  /// hachi-bridged's chat networks. Telegram is never in it: its app hash is not shipped in this app.
  public var networks: String
  /// The local port hachi-bridged listens on when it is free (another one is picked when it is not).
  public var bridgedPort: Int

  public static let defaultNetworks = "whatsapp,instagram,linkedin,messenger,twitter,imessage"
  public static let defaultBridgedPort = 23375

  public init(cloudURL: URL, folderName: String, networks: String = InboxSettings.defaultNetworks, bridgedPort: Int = InboxSettings.defaultBridgedPort) {
    self.cloudURL = cloudURL
    self.folderName = folderName
    self.networks = networks
    self.bridgedPort = bridgedPort
  }

  public enum Problem: Error, Equatable {
    case missing(String)
    case invalid(String)
  }

  /// Reads HachiCloudURL, HachiFolderName, HachiNetworks and HachiBridgedPort. The cloud URL must be https.
  public init(info: [String: Any]) throws {
    guard let raw = info["HachiCloudURL"] as? String, !raw.isEmpty else { throw Problem.missing("HachiCloudURL") }
    guard let url = URL(string: raw), url.scheme == "https", let host = url.host, !host.isEmpty else { throw Problem.invalid("HachiCloudURL") }
    guard let folder = info["HachiFolderName"] as? String, !folder.isEmpty, !folder.contains("/") else { throw Problem.missing("HachiFolderName") }
    let networks = (info["HachiNetworks"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? InboxSettings.defaultNetworks
    guard networks.range(of: #"^[a-z0-9]{1,32}(,[a-z0-9]{1,32}){0,15}$"#, options: .regularExpression) != nil else { throw Problem.invalid("HachiNetworks") }
    if networks.split(separator: ",").contains("telegram") { throw Problem.invalid("HachiNetworks") }
    var port = InboxSettings.defaultBridgedPort
    if let p = info["HachiBridgedPort"] as? Int { port = p } else if let s = info["HachiBridgedPort"] as? String, let p = Int(s) { port = p }
    guard (1024...65535).contains(port) else { throw Problem.invalid("HachiBridgedPort") }
    // Only the origin: no path, so that "<cloud>/pair" is right.
    var c = URLComponents()
    c.scheme = "https"
    c.host = host
    c.port = url.port
    self.init(cloudURL: c.url!, folderName: folder, networks: networks, bridgedPort: port)
  }

  /// The page where the owner types the code.
  public var pairURL: URL { cloudURL.appendingPathComponent("pair") }

  /// The cloud's host, shown to the owner ("app.hachi.im").
  public var cloudHost: String { cloudURL.host ?? cloudURL.absoluteString }
}

/// Where the inbox keeps everything. The container's /data is `data` here.
public struct InboxPaths: Equatable {
  /// ~/Library/Application Support/<folder>: the container's /data.
  public let data: URL
  /// ~/Library/Logs/<folder>.
  public let logs: URL

  public init(data: URL, logs: URL) {
    self.data = data
    self.logs = logs
  }

  public init(home: URL, folderName: String) {
    let library = home.appendingPathComponent("Library", isDirectory: true)
    self.init(
      data: library.appendingPathComponent("Application Support", isDirectory: true).appendingPathComponent(folderName, isDirectory: true),
      logs: library.appendingPathComponent("Logs", isDirectory: true).appendingPathComponent(folderName, isDirectory: true)
    )
  }

  /// /data/connector: the link to Hachi (config.json, state.json, secrets.enc).
  public var connector: URL { data.appendingPathComponent("connector", isDirectory: true) }
  /// /data/bridged: the chat apps' sign-ins and messages.
  public var bridged: URL { data.appendingPathComponent("bridged", isDirectory: true) }
  /// Turns iMessage on: hachi-bridged looks for it (bridged/internal/networks/imessage, MarkerFile) and removes it when the
  /// owner removes the account in Hachi.
  public var messagesOn: URL { bridged.appendingPathComponent("imessage-on") }
  /// The owner's Contacts for hachi-bridged, when macOS answers only this app (Names.swift).
  public var messagesNames: URL { bridged.appendingPathComponent("imessage-names.json") }
  public var home: URL { data.appendingPathComponent("home", isDirectory: true) }
  public var tmp: URL { data.appendingPathComponent("tmp", isDirectory: true) }
  public var configFile: URL { connector.appendingPathComponent("config.json") }
  public var stateFile: URL { connector.appendingPathComponent("state.json") }
  /// The pid of the running `j-inbox hosted run` (hachi-supervise after it hands over), to stop one left behind.
  public var pidFile: URL { data.appendingPathComponent("inbox.pid") }
  public var logFile: URL { logs.appendingPathComponent("inbox.log") }
  public var oldLogFile: URL { logs.appendingPathComponent("inbox.1.log") }

  /// The directories made before the first start (0700, like the container's /data).
  public var directories: [URL] {
    [data, connector, bridged, home, tmp,
     home.appendingPathComponent(".config"), home.appendingPathComponent(".cache"),
     home.appendingPathComponent(".local/share"), home.appendingPathComponent(".local/state"), logs]
  }
}
