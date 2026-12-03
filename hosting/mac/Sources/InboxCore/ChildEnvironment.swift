// The environment `j-inbox hosted run` gets: the same as the container's (hosting/image/Dockerfile, its ENV lines),
// with the Mac's folders in place of /data and the programs' paths inside the app.
import Foundation

public enum ChildEnvironment {
  /// Where the bundled programs are looked for: ffmpeg from Homebrew is used when it is installed (see README.md).
  public static let path = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

  /// Only these are taken from the app's own environment; everything else is set here.
  static let kept = ["USER", "LOGNAME", "SHELL", "LANG", "__CF_USER_TEXT_ENCODING"]

  /**
   * - programs: the directory with j-inbox, hachi-bridged and hachi-supervise (the app's Contents/MacOS).
   * - port: the loopback port hachi-bridged listens on.
   */
  public static func make(settings: InboxSettings, paths: InboxPaths, programs: URL, port: Int, inherited: [String: String]) -> [String: String] {
    var env: [String: String] = [:]
    for k in kept { if let v = inherited[k] { env[k] = v } }
    let home = paths.home.path
    env.merge([
      // The container's ENV lines.
      "J_INBOX_HOSTED": "1",
      // How it was installed, for the inbox's words on updating (connector hosted/self-hosted.ts).
      "HACHI_INSTALL_KIND": "mac",
      "BUN_JSC_useDFGJIT": "0",
      "BUN_JSC_useFTLJIT": "0",
      "HACHI_ENGINE": "bridged",
      "HACHI_BRIDGED_NETWORKS": settings.networks,
      "HOME": home,
      "TMPDIR": paths.tmp.path,
      "XDG_CONFIG_HOME": home + "/.config",
      "XDG_CACHE_HOME": home + "/.cache",
      "XDG_DATA_HOME": home + "/.local/share",
      "XDG_STATE_HOME": home + "/.local/state",
      // /data/connector, /data/bridged and the programs' paths (in the image: /usr/local/bin).
      // The data key is then <data>/data-key, as /data/data-key in the container. There is no /run/hachi on a Mac,
      // so `hosted run` knows it is self-hosted: it makes its own key and pairs by code.
      "J_INBOX_DATA_DIR": paths.connector.path,
      "J_INBOX_BRIDGED_DATA_DIR": paths.bridged.path,
      "J_INBOX_BRIDGED_URL": "http://127.0.0.1:\(port)",
      "HACHI_BRIDGED_BIN": programs.appendingPathComponent("hachi-bridged").path,
      "HACHI_SUPERVISE_BIN": programs.appendingPathComponent("hachi-supervise").path,
      "HACHI_CLOUD_URL": settings.cloudURL.absoluteString,
      "PATH": path,
    ]) { _, new in new }
    return env
  }
}
