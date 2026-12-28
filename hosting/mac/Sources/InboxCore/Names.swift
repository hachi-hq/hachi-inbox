// iMessage's names (task #586). Full Disk Access opens the Contacts databases to hachi-bridged. With the Messages folder
// alone (macOS 27.3) they stay closed, also after the owner allows Contacts: macOS then answers the app only. So the app
// writes the names where hachi-bridged looks (bridged/internal/networks/imessage, NamesFile).
import Foundation

/// One contact: the parts of its name, and its phone numbers and emails.
public struct NameCard: Codable, Equatable {
  public var first: String
  public var last: String
  public var nick: String
  public var org: String
  public var to: [String]

  public init(first: String, last: String, nick: String, org: String, to: [String]) {
    self.first = first
    self.last = last
    self.nick = nick
    self.org = org
    self.to = to
  }
}

public enum MessagesNames {
  /// Contacts' own database: there with every account.
  public static func database(home: URL) -> URL { home.appendingPathComponent("Library/Application Support/AddressBook/AddressBook-v22.abcddb") }

  /// Whether macOS keeps the file from this app (and from hachi-bridged). A file that is not there is not closed.
  public static func closed(_ file: URL) -> Bool {
    let fd = open(file.path, O_RDONLY)
    if fd >= 0 {
      close(fd)
      return false
    }
    return errno == EPERM || errno == EACCES
  }

  /// Writes the cards that have an address, for this user only. False: they are the same as before, nothing is written.
  @discardableResult
  public static func write(_ cards: [NameCard], to file: URL) throws -> Bool {
    let encoder = JSONEncoder()
    encoder.outputFormatting = .sortedKeys
    let data = try encoder.encode(cards.filter { !$0.to.isEmpty })
    if let was = try? Data(contentsOf: file), was == data { return false }
    try data.write(to: file, options: .atomic)
    try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: file.path)
    return true
  }
}
