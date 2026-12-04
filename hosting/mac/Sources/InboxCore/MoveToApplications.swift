// The app offers to move itself into Applications when it runs from anywhere else (Downloads, the DMG, or Gatekeeper's
// temporary copy of a downloaded app, App Translocation): from there Sparkle cannot replace it with an update, and a
// login item would point at a copy that goes away. Found in the 0.3.0 end-to-end test (2026-12-04): opened straight
// from Downloads, the app ran from /private/var/folders/…/AppTranslocation/….
import Foundation

public enum MoveToApplications {
  /// The UserDefaults key set when the owner ticks "Don't ask again".
  public static let suppressKey = "MoveToApplicationsSuppressed"

  /// Whether the app runs from an Applications folder (/Applications or ~/Applications, or a folder inside one).
  public static func isInApplications(appPath: String, home: String) -> Bool {
    let user = (home as NSString).appendingPathComponent("Applications")
    return ["/Applications", user].contains { appPath.hasPrefix($0 + "/") }
  }

  /// Whether this launch asks: not from an Applications folder, and the owner has not said "Don't ask again".
  public static func shouldOffer(appPath: String, home: String, suppressed: Bool) -> Bool {
    !suppressed && !isInApplications(appPath: appPath, home: home)
  }

  /// Where the moved app goes: /Applications when this user may write there (an admin, the usual case), else
  /// ~/Applications. The app keeps its own name ("Hachi Inbox.app", or "Hachi Inbox Dev.app").
  public static func destination(appName: String, home: String, systemWritable: Bool) -> String {
    let folder = systemWritable ? "/Applications" : (home as NSString).appendingPathComponent("Applications")
    return (folder as NSString).appendingPathComponent(appName)
  }
}
