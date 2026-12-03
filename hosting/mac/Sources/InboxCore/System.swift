// Small pieces of the system: a free loopback port and the processes the app started.
import Darwin
import Foundation

public enum Ports {
  /// `preferred` when nothing listens on 127.0.0.1:preferred, else one the system picks.
  public static func pick(preferred: Int) -> Int {
    if canBind(preferred) { return preferred }
    return bindAny() ?? preferred
  }

  static func withSocket<T>(_ body: (Int32) -> T?) -> T? {
    let fd = socket(AF_INET, SOCK_STREAM, 0)
    if fd < 0 { return nil }
    defer { close(fd) }
    return body(fd)
  }

  static func bind(_ fd: Int32, port: Int) -> Bool {
    var addr = sockaddr_in()
    addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
    addr.sin_family = sa_family_t(AF_INET)
    addr.sin_port = in_port_t(UInt16(port).bigEndian)
    addr.sin_addr = in_addr(s_addr: inet_addr("127.0.0.1"))
    return withUnsafePointer(to: &addr) {
      $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.bind(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size)) == 0 }
    }
  }

  static func canBind(_ port: Int) -> Bool {
    withSocket { fd in bind(fd, port: port) ? true : nil } ?? false
  }

  static func bindAny() -> Int? {
    withSocket { fd in
      guard bind(fd, port: 0) else { return nil }
      var addr = sockaddr_in()
      var len = socklen_t(MemoryLayout<sockaddr_in>.size)
      let ok = withUnsafeMutablePointer(to: &addr) {
        $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { getsockname(fd, $0, &len) == 0 }
      }
      return ok ? Int(UInt16(bigEndian: addr.sin_port)) : nil
    }
  }
}

public enum Processes {
  /// The executable's path of a running process, or nil.
  public static func path(of pid: pid_t) -> String? {
    var buf = [CChar](repeating: 0, count: 4 * Int(MAXPATHLEN))
    let n = proc_pidpath(pid, &buf, UInt32(buf.count))
    return n > 0 ? String(cString: buf) : nil
  }

  /// Every process of this user whose executable is inside `directory` (a trailing "/" is added), but not this one.
  public static func running(inside directory: String) -> [pid_t] {
    let dir = directory.hasSuffix("/") ? directory : directory + "/"
    let count = proc_listallpids(nil, 0)
    if count <= 0 { return [] }
    var pids = [pid_t](repeating: 0, count: Int(count) + 64)
    let got = proc_listallpids(&pids, Int32(pids.count * MemoryLayout<pid_t>.size))
    if got <= 0 { return [] }
    let me = getpid()
    let uid = getuid()
    return pids.prefix(Int(got)).filter { pid in
      guard pid > 0, pid != me, let p = path(of: pid), p.hasPrefix(dir) else { return false }
      var info = proc_bsdshortinfo()
      let n = proc_pidinfo(pid, PROC_PIDT_SHORTBSDINFO, 0, &info, Int32(MemoryLayout<proc_bsdshortinfo>.size))
      return n == Int32(MemoryLayout<proc_bsdshortinfo>.size) && info.pbsi_uid == uid
    }
  }

  /// Sends `sig` to each pid; true when at least one got it.
  @discardableResult
  public static func signal(_ pids: [pid_t], _ sig: Int32) -> Bool {
    var any = false
    for p in pids where kill(p, sig) == 0 { any = true }
    return any
  }

  /// Waits up to `timeout` for every pid to be gone (polling); true when they are.
  public static func waitGone(_ pids: [pid_t], timeout: TimeInterval) -> Bool {
    let until = Date().addingTimeInterval(timeout)
    while Date() < until {
      if pids.allSatisfy({ kill($0, 0) != 0 && errno == ESRCH }) { return true }
      usleep(100_000)
    }
    return pids.allSatisfy { kill($0, 0) != 0 && errno == ESRCH }
  }
}
