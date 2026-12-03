// Start at login is on by default: the app turns it on once, at its first launch from a real place.
import Foundation

public enum LoginDefault {
  /// The UserDefaults key that says the default was already applied. Once it is set the app never turns Start at
  /// login on by itself again, so an owner who turns it off keeps it off.
  public static let doneKey = "StartAtLoginDefaultApplied"

  /// Whether this launch should turn Start at login on. Not when it was done before, not when it is on already
  /// (or waiting for approval), and not while the app runs from the DMG or from Gatekeeper's temporary copy (App
  /// Translocation): a login item there would point at a copy that goes away. That launch does not count as the
  /// first, so the first launch from Applications turns it on.
  public static func shouldTurnOn(done: Bool, alreadyOn: Bool, appPath: String, onReadOnlyVolume: Bool) -> Bool {
    !done && !alreadyOn && countsAsFirstLaunch(appPath: appPath, onReadOnlyVolume: onReadOnlyVolume)
  }

  /// Whether this launch counts: the default is remembered as applied unless the app runs from a temporary place.
  public static func countsAsFirstLaunch(appPath: String, onReadOnlyVolume: Bool) -> Bool {
    !onReadOnlyVolume && !appPath.contains("/AppTranslocation/")
  }
}
