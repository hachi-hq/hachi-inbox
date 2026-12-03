// Every word the app shows comes from Resources/en.lproj/Localizable.strings (in the app: Contents/Resources).
import Foundation

enum L {
  static func t(_ key: String) -> String {
    NSLocalizedString(key, tableName: nil, bundle: .main, value: key, comment: "")
  }

  static func t(_ key: String, _ args: CVarArg...) -> String {
    String(format: t(key), locale: Locale.current, arguments: args)
  }

  /// The app's name as this build sets it ("Hachi Inbox", or "Hachi Inbox Dev"): the name macOS shows too.
  static var appName: String {
    Bundle.main.object(forInfoDictionaryKey: "CFBundleName") as? String ?? "Hachi Inbox"
  }
}
