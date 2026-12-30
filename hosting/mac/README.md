# Hachi Inbox for Mac

A small menu bar app that runs your Hachi inbox on your own Mac (Apple silicon, macOS 13 or newer). It holds the
same three programs as the Docker image (`hosting/image/Dockerfile`), built for macOS:

- `j-inbox`: the connector (`bun build --compile`). The app runs `j-inbox hosted run`, the image's entrypoint.
- `hachi-supervise`: `hosted run` hands over to it (same pid); it keeps the two below running.
- `hachi-bridged`: the chat bridges (mautrix, AGPL-3.0). It runs `lottie2webp`, next to it, to draw animated stickers
  (`bridged/cmd/lottie2webp/build.sh`); HEIC photos for Instagram go through macOS's own `sips`.

The app gives `hosted run` the container's environment (its `ENV` lines), with folders on the Mac in place of `/data`:

| Container | Mac |
| --- | --- |
| `/data` | `~/Library/Application Support/Hachi Inbox` (dev: `Hachi Inbox Dev`) |
| `/data/connector`, `/data/bridged`, `/data/data-key` | the same names inside that folder |
| `HOME`, `TMPDIR`, `XDG_*` | `home/…` and `tmp/` inside that folder |
| `/usr/local/bin/hachi-bridged`, `hachi-supervise` | `Hachi Inbox.app/Contents/MacOS/` (`HACHI_BRIDGED_BIN`, `HACHI_SUPERVISE_BIN`) |
| (none: a container has no screen) | the sign-in window, `Hachi Inbox.app/Contents/Helpers/Hachi Sign-in.app` (`HACHI_SIGNIN_WINDOW`, below) |
| `HACHI_CLOUD_URL` | set by the build: `https://app.hachi.im`, or `https://dev.hachi.im` for `--dev` |
| hachi-bridged on `127.0.0.1:23375` | the same (dev: 23385); another free port when it is taken (`J_INBOX_BRIDGED_URL`) |
| `HACHI_BRIDGED_NETWORKS` | without `telegram`: Hachi's Telegram app hash is never shipped in the app |

The same inbox also installs on a Mac with no app, as a background service, by the installer's one command
(`hosting/install/install.sh`, `hosting/image/SELF-HOST.md` "On a Mac"): for a Mac that is always on and has no
screen. That install has its own data (`~/.local/share/hachi-inbox`) and never touches the app's; what happens with
both on one Mac is in `hosting/install/README.md`.

There is no `/run/hachi` on a Mac, so `hosted run` knows it is self-hosted: it makes its own data key and asks to be
linked with a code, exactly as the container does (`hosting/image/SELF-HOST.md`).

The app's log is `~/Library/Logs/Hachi Inbox/inbox.log` (everything the programs print, and the app's own lines; at
10 MB it moves to `inbox.1.log`). **Show Logs** opens it. People and chats have codes in it instead of their IDs
(`bridged/README.md`); the logs from before that are deleted once, at the first start of a version that does it.

## What the app does

- Starts `j-inbox hosted run` at launch, and again after any exit (2 s, doubling to 60 s; back to 2 s after a run
  of a minute). After 3 quick exits in a row it shows an error with the last thing `hosted run` said, and keeps trying.
- Quit (and logout, and SIGTERM) stops it: SIGTERM to `hachi-supervise`, which stops its programs; anything still
  running after 20 s is killed. A run left behind by an app that crashed is stopped at the next launch (the pid is in
  `inbox.pid`).
- One copy at a time: opening it again shows the running copy's window.
- The window and the menu show one state:
  - **Starting** (the programs are starting);
  - **Getting a code from Hachi** (Hachi refused or could not be reached; what it said is shown);
  - **Waiting to be linked**: the code, large, with **Copy Code** and **Open Pairing Page** (`<cloud>/pair`). A new
    code replaces it when the connector logs one (every 10 minutes);
  - **Linked** (connected, or connecting) with **Open Hachi**;
  - **Your inbox keeps stopping**, with **Show Logs** and **Try Again**.
- The window opens by itself at launch while the inbox is not linked, and when a code or an error first shows;
  once linked, the app stays in the menu bar.
- **A website's sign-in opens on this Mac** (task #414: X, whose only sign-in is x.com). The app brings the connector's
  sign-in window (`connector/signin-helper/main.swift`, built by `build.sh` as `Contents/Helpers/Hachi Sign-in.app`, the
  app's icon, `<bundle id>.signin`) and tells `hosted run` where it is (`HACHI_SIGNIN_WINDOW`,
  `ChildEnvironment.signinWindow`). The connector then tells Hachi it has one (`"chat-login-mac-window.v1"`), and
  Connect X, pressed on any device (this Mac, another computer, a phone, the iPhone app), opens x.com in a window titled
  "Sign in to X" on this Mac. The owner signs in there; the window keeps nothing on disk (a non-persistent web view),
  takes the `ct0` and `auth_token` cookies (HttpOnly too) once they stand still, hands them to hachi-bridged on this
  Mac and closes. Passkeys cannot work in it (macOS gives an app's web view passkeys only for the app's own domains): a
  passkey request fails at once and the window says to sign in with the X password instead. Everything goes out from this
  Mac's own network: no iPhone, and no request through one. The X Chat
  passcode is asked next, in the page, as before. The iPhone stays the other way ("Sign in on your iPhone instead").
  Needs a build with this change (0.3.5 or later); an older app gets the iPhone's way, as before.
- **iMessage** (task #586, `bridged/internal/networks/imessage`): **Connect iMessage** in the window (once linked) or the
  menu. No Apple Account sign-in: hachi-bridged reads the database Messages keeps on this Mac and asks Messages to send.
  The button writes `<data>/bridged/imessage-on`, opens System Settings and waits (`InboxCore/Messages.swift`); once
  macOS lets the app read `~/Library/Messages/chat.db`, the account connects by itself. Removing the account in Hachi
  removes the file. What macOS asks:
  - **Reading Messages**, by hand: there is no API to ask for it or to read its state, so the app tries to open the file
    and its folder. Up to macOS 27.2 the button opens Full Disk Access and the app is in its list. macOS 27.3 dropped that
    link and the list entry: the button opens Files & Folders, and the window says to add the app with + and to give it
    the Messages folder only. The names in Contacts come with Full Disk Access;
    with the folder alone macOS asks once for Contacts, and the app hands the names to hachi-bridged
    (`InboxCore/Names.swift`): macOS 27.3 keeps the Contacts files closed even then.
  - **Automation > Messages**, one Allow: asked right after, while the owner is at the Mac, not at the first message,
    which may come from their phone.
  - **Working Messages' window**, for what AppleScript has no command for: answering one message, reactions, editing,
    unsending, a new chat, marking read or unread, a link's preview, and a file that is only in iCloud. Up to macOS 27.2
    that is Accessibility; since 27.3 it is System & App Protection Override (the same link), for Messages alone, set to Always. The owner
    may say Not Now: messages still come and go. `hachi-messages` does it (`messages/`, on Beeper's platform-imessage,
    MIT), started by hachi-bridged when it is first needed (`bridged/internal/networks/imessage/helper.go`).
  Every start asks macOS again what is allowed and shows only the step that is missing; the macOS version decides only
  which words are shown. macOS may quit the app when Full Disk Access is turned on: the app opens itself again.
  `hachi-messages` needs Swift 6.1 or newer and `git-lfs` (`brew install git-lfs`) to build. On a Mac
  without them, run `messages/build.sh <folder>` on another Mac, copy the folder, and set `HACHI_MESSAGES_BUILT=<folder>` for `build.sh`.
- **Start at login** (`SMAppService.mainApp`): on by default. The first launch from Applications (or any folder that
  is not the DMG or Gatekeeper's temporary copy) turns it on and remembers that it did (`StartAtLoginDefaultApplied`
  in the app's defaults), so an owner who turns it off keeps it off. macOS shows its usual "login item added"
  notice. `Sources/InboxCore/LoginDefault.swift` decides when.
- The app updates itself (Sparkle 2): it checks once a day (**Check for Updates…** in the menu checks now), and downloads
  and installs an update without asking (`SUAutomaticallyUpdate`): it quits, the update goes in and it opens again,
  so the inbox is away for a few seconds (`QuietUpdates` in `AppDelegate.swift`).
- **The menu bar icon** is Hachi's face (`Resources/MenuBarIcon.png` and `@2x`, a template image made from the logo's
  lines, `web/src/favicon.svg`): dimmed until the inbox is linked and connected, a warning sign while it keeps stopping.
- **The DMG** opens on a laid-out window (`Resources/dmg/`): the app, an arrow and Applications on a light background
  (Finder writes the icon names in black on any picture, so a dark one would hide them). `build.sh` makes it with
  dmgbuild through uv (`brew install uv`); a test build without uv gets the plain DMG.

### Where the state comes from

The connector has no machine-readable pairing output, so the code is read from its one log line
(`connector/src/hosted/self-hosted.ts`, `pairSelfHosted`):

```
[connector] 2026-12-01T22:40:00.000Z Open https://app.hachi.im/pair and enter the code BCDF-GHJK to link this inbox to your Hachi account (the code works for 10 minutes).
```

Only a whole line of exactly that shape, from the connector (not from a chat bridge), whose page is this build's own
`<cloud>/pair`, is shown as a code (`Sources/InboxCore/LogLine.swift`): a code from anywhere else would let someone
link their inbox to the owner's account. "Linked" and "connected" come from the connector's own files, which are
machine-readable: `connector/config.json` has a `deviceID` once linked, and `connector/state.json` says
`"cloud": {"status": "connected"}` while its process is alive.

If the connector ever prints a JSON line for the code, `LogLine.parse` is the one place to change.

## Build

```sh
. /path/to/your/toolchain   # Bun 1.4.4, Go, Xcode's command line tools
bun install                  # once, at the repo root
hosting/mac/build.sh --dev   # the dev build, ad-hoc signed: hosting/mac/dist/dev/
hosting/mac/build.sh         # the normal build: hosting/mac/dist/app/
```

Before it builds, `build.sh` checks what `scripts/release/inbox-binaries.sh` checks, so that the programs are the
Docker image's:

- `bun --version` must be the Dockerfile's `ARG BUN` version;
- Go must be the Dockerfile's Go image's exact version (asked from the image with Docker, or given as `GO_VERSION`,
  e.g. `go1.26.11`); it builds with `GOTOOLCHAIN` set to it, so Go downloads that version when needed;
- a release (`SIGN_IDENTITY` set) refuses a tree with changes that are not committed (a test build only warns).

Options and settings (all in `build.sh --help`):

- `--dev`: "Hachi Inbox Dev" (`im.hachi.inbox.dev`), linked to `https://dev.hachi.im`, its own data folder, port and
  feed, so it can run next to the normal app. The normal build is "Hachi Inbox" (`im.hachi.inbox`), `https://app.hachi.im`.
- `--appcast`: also write `appcast.xml` (one entry for this DMG, signed with Sparkle's key).
- `--reuse-programs`: keep the programs from the last build (when only the app changed). Test builds only: with
  `SIGN_IDENTITY` set, the build refuses it.
- `OUT_DIR` (default `hosting/mac/dist`), `VERSION` (default the connector's), `BUILD_NUMBER` (default the commit
  count, or the published feed's build + 1 when that is higher; Sparkle compares it, so it must grow with every release,
  and a release build refuses one that is not above the feed's), `DOWNLOAD_BASE`, `SIGN_IDENTITY`, `SIGN_KEYCHAIN`,
  `NOTARY_PROFILE`, `SPARKLE_ACCOUNT`, `SPARKLE_KEY_FILE`, `GO_VERSION`.

What it makes, in `$OUT_DIR/<app|dev>/`:

- `Hachi Inbox.app` (about 170 MB: the three programs are most of it),
- `Hachi-Inbox-<version>-<build>.dmg` (about 65 MB, the app and a link to Applications) and its `.sha256`,
- `appcast.xml` with `--appcast`.

`swift test` (in this folder) checks the parts without AppKit: settings, the environment, reading the log lines,
the state and the restart delays.

A test aid: `open "Hachi Inbox Dev.app" --args --snapshot-dir <folder>` writes the window as the app draws it to
`<folder>/NN-<state>.png` at each new state (no Screen Recording permission needed). Use a folder in your home
folder: one on another disk makes macOS ask for permission first.

## Signing and notarizing

Everything is signed with the hardened runtime, nested code first, the app last:

- `j-inbox` with `Resources/j-inbox.entitlements`: only `com.apple.security.cs.allow-jit`. Bun's JavaScriptCore
  makes JIT code with `MAP_JIT`; without the entitlement the hardened runtime turns the JIT off and it runs about 7
  times slower (measured). It needs nothing else: no `allow-unsigned-executable-memory`, no
  `disable-library-validation` (it loads no native modules).
- `hachi-bridged`, `hachi-supervise`: no entitlements.
- `Contents/Helpers/Hachi Sign-in.app` (the sign-in window): no entitlements (WebKit's own processes do the web view's work).
- Sparkle.framework's XPC services, Autoupdate, Updater.app, then the framework (Sparkle's documented order).
- The app: `com.apple.security.automation.apple-events` (`Resources/app.entitlements`), for iMessage. macOS looks for it, and for
  Info.plist's `NSAppleEventsUsageDescription`, on the app that started hachi-bridged; without either it refuses with no question.
  `build.sh` checks both. **Ad-hoc only**, the app also gets
  `com.apple.security.cs.disable-library-validation` (`Resources/adhoc-app.entitlements`): ad-hoc code has no Team ID,
  so library validation refuses the ad-hoc Sparkle.framework otherwise ("different Team IDs").

`SIGN_IDENTITY` picks the identity; the default `-` is ad-hoc, which runs only on the Mac that built it (Gatekeeper
blocks an ad-hoc app downloaded elsewhere). For a release:

```sh
SIGN_IDENTITY=<sha-1 of the identity> SIGN_KEYCHAIN=<keychain file> NOTARY_PROFILE=hachi-notary \
  VERSION=0.3.0 hosting/mac/build.sh --appcast
```

`SIGN_IDENTITY` may be the identity's name or its SHA-1 hash (`security find-identity -v -p codesigning <keychain>`).
Use the hash when the same identity is in more than one keychain: by name, codesign may stop to show a keychain
question that nobody can answer. `SIGN_KEYCHAIN` (a keychain file, unlocked first with `security unlock-keychain`)
is passed to codesign and notarytool as `--keychain`; without it they search the usual keychains.

With `NOTARY_PROFILE`, the app is notarized (`xcrun notarytool submit --keychain-profile "$NOTARY_PROFILE" --wait`),
stapled and checked with `spctl`, then the DMG is signed, notarized, stapled and checked (`stapler validate`, `spctl
--type open`). The build stops if Apple does not accept either, and prints Apple's log.

### Needed from the account owner (once)

1. A **Developer ID Application** certificate in a keychain on this Mac: the login keychain, or a keychain of its
   own for signing (`SIGN_KEYCHAIN`) (Xcode > Settings > Accounts > Manage Certificates > + > Developer ID
   Application, or developer.apple.com). Only the account holder can make one. Check with
   `security find-identity -v -p codesigning [<keychain>]`.
2. A **notarytool keychain profile**: an app-specific password (appleid.apple.com > Sign-In and Security) or an App
   Store Connect API key, stored once with
   `xcrun notarytool store-credentials hachi-notary --apple-id <apple id> --team-id <team id>` (it asks for the
   password, which stays in the keychain).
3. **Sparkle's key**: the EdDSA key pair is already made (`generate_keys --account hachi-inbox`): the private half is
   in this Mac's login keychain, the public half is `SUPublicEDKey` in `Resources/Info.plist`. Back it up somewhere
   safe (`generate_keys --account hachi-inbox -x <file>`, then keep the file in a password manager and delete it):
   if it is lost, the apps already installed cannot take another update. The first `--appcast` build asks whether
   `sign_update` may use the key: choose **Always Allow**.

## Release

1. Build with the Developer ID, notarization and `--appcast` (above), on a commit of `main` (or `dev` for `--dev`).
2. Upload from `$OUT_DIR/app/` (dev: `$OUT_DIR/dev/`):

   | File | Where (normal) | Where (dev) |
   | --- | --- | --- |
   | `Hachi-Inbox-<version>-<build>.dmg` | `https://hachi.im/download/mac/Hachi-Inbox-<version>-<build>.dmg` | `https://dev.hachi.im/download/mac/Hachi-Inbox-Dev-<version>-<build>.dmg` |
   | `appcast.xml` | `https://hachi.im/download/mac/appcast.xml` | `https://dev.hachi.im/download/mac/appcast.xml` |

   with `scripts/release/publish-downloads.sh --mac <dmg>` (`--dev` for the dev DMG; a dry run until `--apply`). It
   uploads the DMG and its `.sha256`, then the pointer (`mac-latest.json`; dev: `mac/latest.json`) that
   `https://hachi.im/download/mac` (dev: `https://dev.hachi.im/download/mac`) goes by, then the appcast: the appcast is
   what tells installed apps to update. The normal files go into the version's GitHub release of hachi-hq/hachi-inbox,
   and hachi.im forwards these addresses to it; the dev ones into the dev bucket. The whole release order:
   `scripts/release/README.md`.
3. Installed apps check the feed once a day (and with **Check for Updates…**), verify the DMG's EdDSA signature and
   Apple's signature, and replace themselves; the inbox is stopped by Quit first and starts again with the new app.

The appcast has only the newest version. Sparkle needs no older entries.

## ffmpeg

What it is for: the chat bridges (mautrix) convert some media with ffmpeg when it is found on `PATH`:

- WhatsApp: sending a GIF, or a WebM or QuickTime video (converted to MP4);
- Instagram and Messenger: sending a voice note as M4A, video thumbnails, received voice notes converted to Ogg;
- X: sending GIFs and audio, received audio-only videos as Ogg;
- the bridges' capability lists say these formats are "rejected" without ffmpeg.

What breaks without it: only those conversions. Reading and sending text, photos, files, reactions, and receiving
media all work. Hachi's apps do not record voice notes today, so the main case is sending a GIF or a non-MP4 video
to WhatsApp, which then fails with an error for that message.

The choice: **degrade gracefully, and use the owner's own ffmpeg when there is one**. The app does not bundle
ffmpeg; it puts Homebrew's folders, after the app's own, first on the programs' `PATH` (`/opt/homebrew/bin`, `/usr/local/bin`), so
`brew install ffmpeg` turns the conversions on (picked up at the next start of the inbox). Why not bundle an LGPL
build: an LGPL ffmpeg cannot include x264 (GPL), so its H.264 would come from VideoToolbox; it would have to be built
from source with libopus for every release (no trusted prebuilt LGPL arm64 build), adds about 20-30 MB and a licence
notice and source offer of its own, for a few rare sends. It can be added later in `build.sh` without changing the
app: anything named `ffmpeg` and `ffprobe` on the programs' `PATH` is used.

## Files

- `Package.swift`: the Swift package (Sparkle 2 pinned exactly).
- `Sources/InboxCore/`: settings, the environment, log lines, state (no AppKit; tested by `swift test`).
- `Sources/HachiInbox/`: the app (AppKit menu bar item, a SwiftUI window, the runner).
- `Resources/Info.plist`: the app's Info.plist; `build.sh` fills in what differs between builds.
- `Resources/AppIcon.png`, `Resources/AppIcon-dev.png`: the icons (1024 x 1024, the same as the phone app's);
  `build.sh` makes `AppIcon.icns` from the one for its build.
- `Resources/en.lproj/Localizable.strings`: every word the app shows (English only for now).
- `Resources/NOTICE.txt`: the licences in the app. `build.sh` copies the texts next to it, in
  `Contents/Resources/Licenses/`: the connector's (`connector/LICENSE`, FSL-1.1-ALv2), hachi-bridged's AGPL-3.0
  (`bridged/LICENSE`, which also covers hachi-supervise) and its `bridged/NOTICE.md`, marked's (compiled into
  j-inbox), Go's and Sparkle's, and the repository's `THIRD_PARTY_NOTICES.md` (every third-party part of the three
  programs with its licence text, made by `scripts/release/third-party-notices.sh`). A release build (`SIGN_IDENTITY` set) stops when `connector/LICENSE` is not the
  FSL-1.1-ALv2 or `bridged/NOTICE.md` is missing; an ad-hoc test build only warns.
- `Resources/*.entitlements`: above.
- `build.sh`: above. It also builds the sign-in window from `connector/signin-helper/main.swift` (swiftc), with that
  folder's `Info.plist` renamed for the build.
