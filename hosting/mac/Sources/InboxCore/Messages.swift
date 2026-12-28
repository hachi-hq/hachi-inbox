// iMessage (task #586): whether macOS lets this app read Messages, and what the owner does to allow it.
import Foundation

/// Where iMessage stands on this Mac.
public enum MessagesState: Equatable {
  /// Not turned on.
  case off
  /// Turned on, and macOS does not let the app read Messages yet.
  case needsAccess
  /// Readable and connected; what only Messages' own window can do (answer one message, react, edit) waits for one more setting.
  case needsControl
  /// Turned on and readable: hachi-bridged connects it by itself.
  case on
  /// Turned on, but the owner answered no to "wants to control Messages": it reads and cannot send.
  case cannotSend
}

public enum MessagesAccess {
  /// The owner's Messages database.
  public static func database(home: URL) -> URL { home.appendingPathComponent("Library/Messages/chat.db") }

  /// Whether the app can read it. macOS has no way to ask: opening it is the only test. The same answer holds for
  /// hachi-bridged, which this app starts. The folder too: on macOS 27.3 the owner may have chosen the file alone, and then
  /// the pictures and the newest messages (chat.db-wal) stay closed.
  public static func canRead(_ file: URL) -> Bool {
    guard let folder = opendir(file.deletingLastPathComponent().path) else { return false }
    closedir(folder)
    let fd = open(file.path, O_RDONLY)
    guard fd >= 0 else { return false }
    close(fd)
    return true
  }

  /// `sendRefused`: the owner answered no to macOS's question about sending. `askControl`: Hachi may not work Messages'
  /// window, and the owner did not say Not Now to that.
  public static func state(on: Bool, canRead: Bool, sendRefused: Bool, askControl: Bool) -> MessagesState {
    guard on else { return .off }
    guard canRead else { return .needsAccess }
    if sendRefused { return .cannotSend }
    return askControl ? .needsControl : .on
  }

  /// Whether the app opens itself again after macOS quit it. macOS does that when the owner turns on Full Disk Access, and
  /// often a moment after the app could already read Messages: so also for a while after that (`accessCame`).
  public static func reopens(_ state: MessagesState, accessCame: Date?, now: Date) -> Bool {
    if state == .needsAccess { return true }
    guard let accessCame else { return false }
    return now.timeIntervalSince(accessCame) < 300
  }

  /// macOS 27.3 took away the link to Full Disk Access and the app's place in these lists: the owner adds the app with +.
  /// In return they can give it the Messages folder alone, and control of Messages alone.
  public static func addsByHand(_ v: OperatingSystemVersion) -> Bool { v.majorVersion > 27 || (v.majorVersion == 27 && v.minorVersion >= 3) }

  private static let page = "x-apple.systempreferences:com.apple.preference.security"

  /// Full Disk Access in System Settings; since 27.3 Files & Folders, which has a link and gives the one folder.
  public static func settingsURL(_ v: OperatingSystemVersion) -> URL {
    URL(string: page + (addsByHand(v) ? "?Privacy_FilesAndFolders" : "?Privacy_AllFiles"))!
  }

  /// Where the owner lets the app work other apps' windows: Accessibility. Since 27.3 the same link opens System & App
  /// Protection Override, which took its place.
  public static let controlURL = URL(string: page + "?Privacy_Accessibility")!

  /// What the owner pastes in macOS's folder window (27.3), where the Library folder is not shown.
  public static let folder = "~/Library/Messages"

  public static let automationURL = URL(string: page + "?Privacy_Automation")!
}
