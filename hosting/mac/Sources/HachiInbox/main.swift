// Hachi Inbox: a menu bar app (LSUIElement) that runs the self-hosted Hachi inbox on this Mac. See ../../README.md.
import AppKit

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()
