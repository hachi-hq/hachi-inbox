// The inbox's log: everything `j-inbox hosted run` and its programs print, and the app's own lines, in
// ~/Library/Logs/<folder>/inbox.log. At 10 MB it becomes inbox.1.log (the one before is dropped).
import Foundation

final class LogFile {
  static let maxBytes: UInt64 = 10 * 1024 * 1024

  let url: URL
  private let old: URL
  private let queue = DispatchQueue(label: "im.hachi.inbox.log")
  private var handle: FileHandle?
  private var size: UInt64 = 0
  private let stamp: ISO8601DateFormatter = {
    let f = ISO8601DateFormatter()
    f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    return f
  }()

  init(url: URL, old: URL) {
    self.url = url
    self.old = old
  }

  /// One line from the inbox, as it printed it.
  func write(_ line: String) {
    queue.async { self.append(line) }
  }

  /// One line from the app itself.
  func note(_ text: String) {
    let line = "\(stamp.string(from: Date())) Hachi Inbox: \(text)"
    queue.async { self.append(line) }
  }

  private func append(_ line: String) {
    if handle == nil { open() }
    guard let h = handle, let data = (line + "\n").data(using: .utf8) else { return }
    h.write(data)
    size += UInt64(data.count)
    if size >= LogFile.maxBytes {
      try? h.close()
      handle = nil
      try? FileManager.default.removeItem(at: old)
      try? FileManager.default.moveItem(at: url, to: old)
    }
  }

  private func open() {
    let fm = FileManager.default
    try? fm.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
    if !fm.fileExists(atPath: url.path) { fm.createFile(atPath: url.path, contents: nil, attributes: [.posixPermissions: 0o600]) }
    handle = try? FileHandle(forWritingTo: url)
    size = (try? handle?.seekToEnd()) ?? 0
  }

  func flush() {
    queue.sync { try? handle?.synchronize() }
  }
}
