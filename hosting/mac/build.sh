#!/usr/bin/env bash
# Builds Hachi Inbox for Mac (Apple silicon, macOS 13+): the three programs of the inbox built as
# hosting/image/Dockerfile builds them (for darwin-arm64, no Telegram app hash), the menu bar app around them,
# signs everything with the hardened runtime, notarizes when asked, and makes the DMG. See README.md.
#
#   hosting/mac/build.sh [--dev] [--appcast] [--reuse-programs]
#
#   --dev             the dev build: "Hachi Inbox Dev" (im.hachi.inbox.dev), linked to https://dev.hachi.im, its own
#                     data folder and update feed. Without it: "Hachi Inbox" (im.hachi.inbox), https://app.hachi.im.
#   --appcast         also write appcast.xml with one entry for this DMG, signed with Sparkle's EdDSA key from this
#                     Mac's login keychain (account SPARKLE_ACCOUNT).
#   --reuse-programs  use the programs from the last build (faster when only the app changed). Test builds only:
#                     a release (SIGN_IDENTITY set) always builds them from this commit.
#
# Environment:
#   SIGN_IDENTITY    codesign identity, e.g. "Developer ID Application: <name> (<team id>)" or its SHA-1 hash. Default
#                    "-": ad-hoc, which runs on this Mac only (Gatekeeper blocks an ad-hoc app downloaded elsewhere).
#                    Any other identity is a release: it needs a tree with every change committed.
#   SIGN_KEYCHAIN    the keychain that holds the identity and the notarytool profile (default: the search list).
#   NOTARY_PROFILE   a profile made with `xcrun notarytool store-credentials`: notarize and staple the app and the DMG.
#   OUT_DIR          where the results go (default hosting/mac/dist). Each build goes to $OUT_DIR/<app|dev>/.
#   VERSION          the version people see (default: connector/package.json's).
#   BUILD_NUMBER     the number Sparkle compares; it must grow with every release (default: the commit count, or the
#                    feed's build + 1 when that is higher; a release refuses one not above the feed's).
#   DOWNLOAD_BASE    where the DMG is served, for the appcast (default https://hachi.im/download/mac; dev
#                    https://dev.hachi.im/download/mac).
#   SPARKLE_ACCOUNT  the keychain account of Sparkle's private key (default hachi-inbox).
#   SPARKLE_KEY_FILE sign the appcast entry with this private key file instead ("-": stdin), e.g. a test key.
#   GO_VERSION       the Go of hosting/image/Dockerfile's Go image, e.g. go1.26.11 (default: asked from the image with
#                    Docker). Go downloads that exact version when this Mac's go is another one.
#   HACHI_MESSAGES_BUILT  a folder messages/build.sh made on another Mac: for one whose Swift is older than 6.1.
#
# Needs: macOS on Apple silicon, Xcode (swift, codesign, notarytool), the Dockerfile's Bun (ARG BUN), Go, Docker
# (or GO_VERSION), git-lfs (for hachi-messages, unless HACHI_MESSAGES_BUILT is set), and uv for the DMG's
# window (dmgbuild; a test build without it gets a plain DMG).
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)

dev=0
appcast=0
reuse=0
for a in "$@"; do
  case $a in
    --dev) dev=1 ;;
    --appcast) appcast=1 ;;
    --reuse-programs) reuse=1 ;;
    -h | --help) sed -n '2,35p' "$0"; exit 0 ;;
    *) echo "build.sh: unknown option $a (see --help)" >&2; exit 2 ;;
  esac
done

say() { printf '\n== %s\n' "$*"; }
die() { printf 'build.sh: %s\n' "$*" >&2; exit 1; }

[ "$(uname -s)" = Darwin ] || die "builds only on macOS."
[ "$(uname -m)" = arm64 ] || die "builds on Apple silicon only (the programs are built for this Mac's architecture)."
for t in bun go swift swiftc codesign hdiutil plutil sips iconutil ditto shasum git xmllint; do
  command -v "$t" >/dev/null 2>&1 || die "$t is missing."
done
# Swift refuses the platform-imessage package of hachi-messages without it.
[ -n "${HACHI_MESSAGES_BUILT:-}" ] || command -v git-lfs >/dev/null 2>&1 ||
  die "git-lfs is missing (brew install git-lfs): hachi-messages needs it to build."

# ---- the toolchain: hosting/image/Dockerfile's Bun and Go, so that the programs are built as the image's ----
dockerfile="$root/hosting/image/Dockerfile"
bun_want=$(sed -n 's/^ARG BUN=oven\/bun:\([0-9][0-9.]*\).*/\1/p' "$dockerfile")
[ -n "$bun_want" ] || die "no ARG BUN=oven/bun:<version> in $dockerfile."
[ "$(bun --version)" = "$bun_want" ] || die "bun is $(bun --version); the Dockerfile builds with $bun_want."
go_image=$(sed -n 's/^ARG GO=//p' "$dockerfile")
go_tag=$(printf '%s' "$go_image" | sed -n 's/^golang:\([0-9][0-9.]*\).*/\1/p')
[ -n "$go_tag" ] || die "no ARG GO=golang:<version>... in $dockerfile."
# The tag says only 1.26; the image's digest fixes the exact release, so ask the image (as inbox-binaries.sh does).
go_version=${GO_VERSION:-}
if [ -z "$go_version" ]; then
  command -v docker >/dev/null 2>&1 || die "Docker is needed to read the Go version of $go_image (or set GO_VERSION)."
  go_version=$(docker run --rm "$go_image" go env GOVERSION </dev/null) || die "could not run $go_image (or set GO_VERSION)."
fi
case $go_version in "go$go_tag" | "go$go_tag".*) ;; *) die "Go $go_version is not the Dockerfile's ($go_image)." ;; esac
export GOTOOLCHAIN=$go_version
[ "$(go env GOVERSION)" = "$go_version" ] || die "go is $(go env GOVERSION), not $go_version."

# ---- what this build is ----
if [ "$dev" = 1 ]; then
  variant=dev
  name="Hachi Inbox Dev"
  bundle_id=im.hachi.inbox.dev
  cloud=https://dev.hachi.im
  download_base=${DOWNLOAD_BASE:-https://dev.hachi.im/download/mac}
  # Its own port, so that the normal app and the dev app can run side by side (another is picked when it is taken).
  port=23385
  icon="$here/Resources/AppIcon-dev.png"
  dmg_stem=Hachi-Inbox-Dev
else
  variant=app
  name="Hachi Inbox"
  bundle_id=im.hachi.inbox
  cloud=https://app.hachi.im
  download_base=${DOWNLOAD_BASE:-https://hachi.im/download/mac}
  port=23375
  icon="$here/Resources/AppIcon.png"
  dmg_stem=Hachi-Inbox
fi
feed="$download_base/appcast.xml"
identity=${SIGN_IDENTITY:--}
sparkle_account=${SPARKLE_ACCOUNT:-hachi-inbox}
dmgbuild_version=2.0.0
if [ "$identity" != "-" ] && [ "$reuse" = 1 ]; then die "--reuse-programs is for test builds: a release builds its programs from this commit."; fi
# A release names its commit (the programs' version, the build number), so it is built from exactly that commit.
if [ -n "$(git -C "$root" status --porcelain)" ]; then
  [ "$identity" = "-" ] || die "the tree has changes that are not committed: a release is built from a commit."
  echo "warning: changes that are not committed (allowed for an ad-hoc test build only)" >&2
fi
keychain=()
if [ -n "${SIGN_KEYCHAIN:-}" ]; then
  [ -f "$SIGN_KEYCHAIN" ] || die "SIGN_KEYCHAIN $SIGN_KEYCHAIN is not a file."
  keychain=(--keychain "$SIGN_KEYCHAIN")
fi

# The licences the app carries (Resources/NOTICE.txt names them). A release must carry the right ones: the connector
# under the FSL-1.1-ALv2 and hachi-bridged's notices. A test build only warns.
licence_problem() {
  if [ "$identity" = "-" ]; then echo "warning: $* (allowed for an ad-hoc test build only)" >&2; else die "$*"; fi
}
grep -q '^# Functional Source License, Version 1.1, ALv2 Future License' "$root/connector/LICENSE" ||
  licence_problem "connector/LICENSE is not the FSL-1.1-ALv2 that NOTICE.txt names."
[ -f "$root/bridged/NOTICE.md" ] || licence_problem "bridged/NOTICE.md (hachi-bridged's modules and their licences) is missing."
go_licence=""
for f in "$(go env GOROOT)/LICENSE" "$(go env GOROOT)/../LICENSE"; do
  if [ -f "$f" ]; then go_licence=$f; break; fi
done
[ -n "$go_licence" ] || die "the Go licence (GOROOT/LICENSE) is not found."

version=${VERSION:-$(cd "$root" && bun -e 'console.log(require("./connector/package.json").version)')}
case $version in "" | *[!0-9.]*) die "VERSION must be digits and dots, e.g. 0.2.2 (got '$version')." ;; esac
build_number=${BUILD_NUMBER:-$(git -C "$root" rev-list --count HEAD)}
case $build_number in "" | *[!0-9]*) die "BUILD_NUMBER must be a whole number." ;; esac
# Sparkle updates an installed app only to a higher build number than its own, so a build must be above the one the
# feed has now. The commit count alone is not: 0.3.1 (3031) was built from a branch with more commits than main has
# (squash merges), and main's count gave 956 for 0.3.2. Without BUILD_NUMBER, the default goes above the feed's; a
# release (SIGN_IDENTITY set) stops when it would not be above it, or when the feed cannot be read.
published=$(curl -fsSL --max-time 20 "$feed" 2>/dev/null | sed -n 's|.*<sparkle:version>\([0-9]*\)</sparkle:version>.*|\1|p' | head -1 || true)
if [ -n "$published" ]; then
  if [ -z "${BUILD_NUMBER:-}" ] && [ "$build_number" -le "$published" ]; then build_number=$((published + 1)); fi
  if [ "$build_number" -le "$published" ]; then
    [ "$identity" = "-" ] || die "BUILD_NUMBER $build_number is not above $published, the build in $feed: installed apps would not update to it."
    echo "warning: build $build_number is not above $published, the build in $feed: installed apps will not update to it." >&2
  fi
elif [ "$identity" != "-" ] && [ -z "${BUILD_NUMBER:-}" ]; then
  die "could not read the build number in $feed: set BUILD_NUMBER (above the published one) for a release."
fi
commit=$(git -C "$root" rev-parse --short=7 HEAD)
# What `j-inbox --version` says, as scripts/release/image.sh gives the image's: 0.2.2+1a2b3c4.
connector_version="$version+$commit"

out_root=${OUT_DIR:-$here/dist}
mkdir -p "$out_root"
out_root=$(cd "$out_root" && pwd)
dist="$out_root/$variant"
work="$out_root/.work/$variant"
mkdir -p "$dist" "$work"
app="$dist/$name.app"
dmg="$dist/$dmg_stem-$version-$build_number.dmg"

say "$name $version ($build_number), $connector_version, cloud $cloud, identity $identity"

# ---- 1. the programs (hosting/image/Dockerfile's two build stages, for darwin-arm64) ----
programs="$work/programs"
if [ "$reuse" = 1 ] && [ -x "$programs/j-inbox" ] && [ -x "$programs/hachi-bridged" ] && [ -x "$programs/hachi-supervise" ] && [ -x "$programs/lottie2webp" ]; then
  say "reusing the programs in $programs"
else
  rm -rf "$programs"
  mkdir -p "$programs"
  [ -e "$root/protocol/node_modules/marked" ] || (cd "$root" && bun install --frozen-lockfile)
  say "j-inbox (bun build --compile, bun-darwin-arm64)"
  # Run from the output directory, as the Dockerfile does: bun leaves its .bun-build temporary files there.
  (cd "$programs" && bun build --compile --target=bun-darwin-arm64 --define "HACHI_CONNECTOR_VERSION=\"$connector_version\"" \
    "$root/connector/src/cli.ts" --outfile "$programs/j-inbox")
  rm -f "$programs"/.*.bun-build
  say "hachi-bridged and hachi-supervise (Go)"
  # cgo for hachi-bridged (SQLite with FTS5), for macOS 13 and newer. goolm: no libolm.
  (cd "$root/bridged" && CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 MACOSX_DEPLOYMENT_TARGET=13.0 \
    go build -trimpath -tags "goolm sqlite_fts5" -ldflags "-s -w" -o "$programs/hachi-bridged" ./cmd/hachi-bridged)
  (cd "$root/bridged" && CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 \
    go build -trimpath -ldflags "-s -w" -o "$programs/hachi-supervise" ./cmd/hachi-supervise)
  say "lottie2webp (clang)"
  "$root/bridged/cmd/lottie2webp/build.sh" darwin-arm64 "$programs"
fi
[ "$("$programs/j-inbox" --version)" = "$connector_version" ] || [ "$reuse" = 1 ] || die "j-inbox does not say $connector_version."

# ---- 2. the app (Swift Package: Sparkle 2 comes from its binary release) ----
say "the menu bar app (swift build)"
swift build -c release --arch arm64 --package-path "$here" --scratch-path "$work/swift"
bin_dir=$(swift build -c release --arch arm64 --package-path "$here" --scratch-path "$work/swift" --show-bin-path)
sparkle_dir="$work/swift/artifacts/sparkle/Sparkle"
sparkle_fw="$sparkle_dir/Sparkle.xcframework/macos-arm64_x86_64/Sparkle.framework"
[ -d "$sparkle_fw" ] || die "Sparkle.framework is not at $sparkle_fw."

# Task #414: the sign-in window, the connector's own (connector/signin-helper/main.swift), so that a website's sign-in (X's
# x.com) opens in a window on this Mac and goes out from its network, with no iPhone. `hosted run` is told where
# (HACHI_SIGNIN_WINDOW, Sources/InboxCore/ChildEnvironment.swift signinWindow: the same path as below).
say "the sign-in window (connector/signin-helper, swiftc)"
signin_name="Hachi Sign-in"
signin_bin="$work/signin/$signin_name"
rm -rf "$work/signin"
mkdir -p "$work/signin"
swiftc -O -target arm64-apple-macos13.0 "$root/connector/signin-helper/main.swift" -framework WebKit -framework AppKit -o "$signin_bin"

# Task #586: hachi-messages, which works Messages' own window for hachi-bridged (messages/Package.swift).
helper="$work/messages"
rm -rf "$helper"
if [ -n "${HACHI_MESSAGES_BUILT:-}" ]; then
  say "hachi-messages from $HACHI_MESSAGES_BUILT"
  cp -R "$HACHI_MESSAGES_BUILT" "$helper"
else
  say "hachi-messages (messages/build.sh)"
  case $(swift --version 2>/dev/null | sed -n 's/.*Swift version \([0-9]*\.[0-9]*\).*/\1/p' | head -1) in
    "" | [0-5].* | 6.0) die "hachi-messages needs Swift 6.1 or newer: build it on another Mac (messages/build.sh) and set HACHI_MESSAGES_BUILT." ;;
  esac
  "$here/messages/build.sh" "$helper" "$work/messages-build"
fi
for f in hachi-messages libswiftCompatibilitySpan.dylib hachi-messages-LICENSES.txt; do [ -s "$helper/$f" ] || die "$helper has no $f."; done
[ "$(lipo -archs "$helper/hachi-messages")" = arm64 ] || die "hachi-messages is not built for Apple silicon."

say "assembling $app"
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Frameworks" "$app/Contents/Resources/Licenses"
cp "$bin_dir/HachiInbox" "$app/Contents/MacOS/$name"
# The programs sit next to the app's own executable: `hosted run` is told where (HACHI_BRIDGED_BIN, HACHI_SUPERVISE_BIN).
# hachi-bridged finds lottie2webp there on its PATH.
cp "$programs/j-inbox" "$programs/hachi-bridged" "$programs/hachi-supervise" "$programs/lottie2webp" "$app/Contents/MacOS/"
# hachi-bridged looks for it next to itself.
cp "$helper/hachi-messages" "$app/Contents/MacOS/"
cp "$helper/libswiftCompatibilitySpan.dylib" "$app/Contents/Frameworks/"
cp "$helper/hachi-messages-LICENSES.txt" "$app/Contents/Resources/Licenses/"
ditto --arch arm64 "$sparkle_fw" "$app/Contents/Frameworks/Sparkle.framework"
cp -R "$here/Resources/en.lproj" "$app/Contents/Resources/"
cp "$here/Resources/NOTICE.txt" "$app/Contents/Resources/Licenses/NOTICE.txt"
cp "$root/connector/LICENSE" "$app/Contents/Resources/Licenses/j-inbox-LICENSE.txt"
cp "$root/bridged/LICENSE" "$app/Contents/Resources/Licenses/hachi-bridged-LICENSE.txt"
if [ -f "$root/bridged/NOTICE.md" ]; then cp "$root/bridged/NOTICE.md" "$app/Contents/Resources/Licenses/hachi-bridged-NOTICE.md"; fi
# marked is compiled into j-inbox (MIT asks for its notice in every copy), Go's standard library into the Go programs.
cp "$root/protocol/node_modules/marked/LICENSE.md" "$app/Contents/Resources/Licenses/marked-LICENSE.txt"
cp "$go_licence" "$app/Contents/Resources/Licenses/go-LICENSE.txt"
cp "$sparkle_dir/LICENSE" "$app/Contents/Resources/Licenses/Sparkle-LICENSE.txt"
cp -R "$programs/lottie2webp-licenses" "$app/Contents/Resources/Licenses/lottie2webp"
# Everything third-party in the three programs, with every licence text (scripts/release/third-party-notices.sh).
cp "$root/THIRD_PARTY_NOTICES.md" "$app/Contents/Resources/Licenses/THIRD_PARTY_NOTICES.md"

# The menu bar's icon: the logo's lines, as a template image (macOS colours it for a light or dark menu bar).
cp "$here/Resources/MenuBarIcon.png" "$here/Resources/MenuBarIcon@2x.png" "$app/Contents/Resources/"

# The sign-in window as an app of its own inside this one (Contents/Helpers), named and numbered as this build: it shows in
# the Dock with the app's icon while its window is open. Its Info.plist is the connector's helper's, renamed.
signin_app="$app/Contents/Helpers/$signin_name.app"
mkdir -p "$signin_app/Contents/MacOS" "$signin_app/Contents/Resources"
cp "$signin_bin" "$signin_app/Contents/MacOS/$signin_name"
signin_plist="$signin_app/Contents/Info.plist"
cp "$root/connector/signin-helper/Info.plist" "$signin_plist"
plutil -replace CFBundleIdentifier -string "$bundle_id.signin" "$signin_plist"
plutil -replace CFBundleName -string "$signin_name" "$signin_plist"
plutil -replace CFBundleDisplayName -string "$signin_name" "$signin_plist"
plutil -replace CFBundleExecutable -string "$signin_name" "$signin_plist"
plutil -replace CFBundleShortVersionString -string "$version" "$signin_plist"
plutil -replace CFBundleVersion -string "$build_number" "$signin_plist"
plutil -replace CFBundleIconFile -string AppIcon "$signin_plist"
# Only https sites here (x.com): none of the test helper's local pages.
plutil -remove NSAppTransportSecurity "$signin_plist"
plutil -lint "$signin_plist" >/dev/null

iconset="$work/AppIcon.iconset"
rm -rf "$iconset"
mkdir -p "$iconset"
for s in 16 32 128 256 512; do
  sips -s format png -z "$s" "$s" "$icon" --out "$iconset/icon_${s}x${s}.png" >/dev/null
  sips -s format png -z "$((s * 2))" "$((s * 2))" "$icon" --out "$iconset/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$iconset" -o "$app/Contents/Resources/AppIcon.icns"
cp "$app/Contents/Resources/AppIcon.icns" "$signin_app/Contents/Resources/AppIcon.icns"

plist="$app/Contents/Info.plist"
cp "$here/Resources/Info.plist" "$plist"
set_key() { plutil -replace "$1" -string "$2" "$plist"; }
set_key CFBundleIdentifier "$bundle_id"
set_key CFBundleName "$name"
set_key CFBundleDisplayName "$name"
set_key CFBundleExecutable "$name"
set_key CFBundleShortVersionString "$version"
set_key CFBundleVersion "$build_number"
set_key HachiCloudURL "$cloud"
set_key HachiFolderName "$name"
set_key HachiBridgedPort "$port"
set_key SUFeedURL "$feed"
plutil -lint "$plist" >/dev/null
if grep -q "set by build.sh" "$plist"; then die "Info.plist still has a value build.sh did not set."; fi

# ---- 3. signing: every nested piece first, the app last; hardened runtime everywhere ----
say "signing with ${identity}"
if [ "$identity" = "-" ]; then ts=--timestamp=none; else ts=--timestamp; fi
sign() { codesign --force --options runtime "$ts" ${keychain[@]+"${keychain[@]}"} --sign "$identity" "$@"; }
# j-inbox is a `bun build --compile` binary: JavaScriptCore makes JIT code (MAP_JIT), which the hardened runtime allows
# only with com.apple.security.cs.allow-jit (Resources/j-inbox.entitlements). Without it j-inbox still runs, with no JIT
# at all (measured: about 7 times slower). It needs nothing else: no native modules, no other unsigned executable memory.
sign --identifier "$bundle_id.j-inbox" --entitlements "$here/Resources/j-inbox.entitlements" "$app/Contents/MacOS/j-inbox"
sign --identifier "$bundle_id.hachi-bridged" "$app/Contents/MacOS/hachi-bridged"
sign --identifier "$bundle_id.hachi-supervise" "$app/Contents/MacOS/hachi-supervise"
sign "$app/Contents/Frameworks/libswiftCompatibilitySpan.dylib"
if [ "$identity" = "-" ]; then
  sign --identifier "$bundle_id.hachi-messages" --entitlements "$here/Resources/adhoc-app.entitlements" "$app/Contents/MacOS/hachi-messages"
else
  sign --identifier "$bundle_id.hachi-messages" --entitlements "$here/Resources/app.entitlements" "$app/Contents/MacOS/hachi-messages"
fi
sign --identifier "$bundle_id.lottie2webp" "$app/Contents/MacOS/lottie2webp"
fw="$app/Contents/Frameworks/Sparkle.framework"
# Sparkle's own order (its documentation, "Code Signing"): the XPC services, Autoupdate, Updater.app, the framework.
sign "$fw/Versions/B/XPCServices/Installer.xpc"
sign --preserve-metadata=entitlements "$fw/Versions/B/XPCServices/Downloader.xpc"
sign "$fw/Versions/B/Autoupdate"
sign "$fw/Versions/B/Updater.app"
sign "$fw"
# The sign-in window (a web view: WebKit's own processes need no entitlement of ours).
sign --identifier "$bundle_id.signin" "$signin_app"
if [ "$identity" = "-" ]; then
  # Ad-hoc signatures have no Team ID, and the hardened runtime's library validation refuses a framework whose
  # Team ID is not the app's ("different Team IDs"): an ad-hoc test build may load its own ad-hoc Sparkle.framework.
  # A Developer ID build signs both with one team and needs no such entitlement.
  sign --entitlements "$here/Resources/adhoc-app.entitlements" "$app"
else
  sign --entitlements "$here/Resources/app.entitlements" "$app"
fi
# iMessage: the hardened runtime refuses, without a question, to ask Messages to send when the app that started
# hachi-bridged (this one) has no Apple Events entitlement or no words for the question.
codesign -d --entitlements - "$app" 2>/dev/null | grep -q automation.apple-events || die "the app has no Apple Events entitlement: iMessage could not send."
plutil -extract NSAppleEventsUsageDescription raw "$plist" >/dev/null || die "Info.plist has no NSAppleEventsUsageDescription."
codesign --verify --deep --strict --verbose=1 "$app"
codesign -d --entitlements - "$app/Contents/MacOS/j-inbox" 2>/dev/null | grep -q allow-jit || die "j-inbox lost its JIT entitlement."
printf '{"id":1,"do":"hello"}\n' | "$app/Contents/MacOS/hachi-messages" 2>/dev/null | grep -q '"id":1' || die "hachi-messages does not start."
[ -x "$signin_app/Contents/MacOS/$signin_name" ] || die "the sign-in window is not at $signin_app."

# notarize FILE: submit and wait; fail unless Apple accepts it.
notarize() {
  local answer id
  answer=$(xcrun notarytool submit "$1" --keychain-profile "$NOTARY_PROFILE" ${keychain[@]+"${keychain[@]}"} --wait --output-format json) ||
    die "notarytool failed for $1."
  id=$(printf '%s' "$answer" | sed -n 's/.*"id" *: *"\([^"]*\)".*/\1/p')
  if ! printf '%s' "$answer" | grep -Eq '"status" *: *"Accepted"'; then
    echo "$answer" >&2
    [ -n "$id" ] && xcrun notarytool log "$id" --keychain-profile "$NOTARY_PROFILE" ${keychain[@]+"${keychain[@]}"} >&2 || true
    die "Apple did not accept $1."
  fi
  echo "notarized $(basename "$1") ($id)"
}

if [ -n "${NOTARY_PROFILE:-}" ]; then
  [ "$identity" != "-" ] || die "NOTARY_PROFILE needs SIGN_IDENTITY set to a Developer ID Application identity."
  say "notarizing the app"
  rm -f "$work/app.zip"
  ditto -c -k --keepParent "$app" "$work/app.zip"
  notarize "$work/app.zip"
  xcrun stapler staple "$app"
  spctl --assess --type execute "$app" || die "Gatekeeper does not accept $app."
fi

# ---- 4. the DMG: the app and a link to /Applications, in a window laid out by Resources/dmg (its background, the
# icons' places, no toolbar). dmgbuild writes the window's .DS_Store itself (no Finder, so it runs without a screen),
# run by uv at a fixed version. Without uv, a test build gets the plain DMG of before; a release needs uv. ----
say "making $(basename "$dmg")"
rm -f "$dmg" "$dmg.sha256" "$dmg.commit"
if command -v uvx >/dev/null 2>&1; then
  uvx --quiet --from "dmgbuild==$dmgbuild_version" dmgbuild -s "$here/Resources/dmg/settings.py" \
    -D app="$app" -D background="$here/Resources/dmg/background.png" "$name" "$dmg" >/dev/null
else
  [ "$identity" = "-" ] || die "uv is missing (brew install uv): a release's DMG has its window laid out by dmgbuild."
  echo "warning: uv is missing, so the DMG has no background or layout (allowed for an ad-hoc test build only)" >&2
  stage="$work/dmg"
  rm -rf "$stage"
  mkdir -p "$stage"
  ditto "$app" "$stage/$name.app"
  ln -s /Applications "$stage/Applications"
  hdiutil create -quiet -volname "$name" -srcfolder "$stage" -fs HFS+ -format ULFO -ov "$dmg"
  rm -rf "$stage"
fi
if [ "$identity" != "-" ]; then codesign --force --timestamp ${keychain[@]+"${keychain[@]}"} --sign "$identity" "$dmg"; fi
if [ -n "${NOTARY_PROFILE:-}" ]; then
  say "notarizing the DMG"
  notarize "$dmg"
  xcrun stapler staple "$dmg"
  xcrun stapler validate "$dmg"
  spctl --assess --type open --context context:primary-signature "$dmg" || die "Gatekeeper does not accept $dmg."
fi
(cd "$dist" && shasum -a 256 "$(basename "$dmg")" >"$(basename "$dmg").sha256")
# The commit it was built from, for publish-downloads.sh (it stays here): only a commit that passed CI on main is published.
git -C "$root" rev-parse HEAD >"$dmg.commit"

# ---- 5. the appcast entry (Sparkle) ----
if [ "$appcast" = 1 ]; then
  say "appcast.xml"
  sparkle_bin="$sparkle_dir/bin"
  if [ -n "${SPARKLE_KEY_FILE:-}" ]; then
    # A key kept outside the keychain (a test key, or a secret on another release machine; "-": from stdin).
    echo "note: signing with the key in SPARKLE_KEY_FILE; build.sh cannot check it against Info.plist's SUPublicEDKey." >&2
    key_args=(--ed-key-file "$SPARKLE_KEY_FILE")
  else
    want=$(plutil -extract SUPublicEDKey raw "$plist")
    have=$("$sparkle_bin/generate_keys" --account "$sparkle_account" -p) || die "no Sparkle key in this Mac's keychain (account $sparkle_account): see README.md."
    [ "$have" = "$want" ] || die "the keychain's Sparkle key ($sparkle_account) is not the one in Info.plist: updates signed with it would be refused."
    # The first time, macOS asks whether sign_update may use the key: choose Always Allow (the key never leaves the keychain).
    echo "note: if macOS asks whether sign_update may use your keychain, choose Always Allow." >&2
    key_args=(--account "$sparkle_account")
  fi
  attrs=$("$sparkle_bin/sign_update" "${key_args[@]}" "$dmg")
  printf '%s' "$attrs" | grep -Eq '^sparkle:edSignature="[A-Za-z0-9+/=]+" length="[0-9]+"$' || die "sign_update said something unexpected: $attrs"
  pub_date=$(LC_ALL=C date -u '+%a, %d %b %Y %H:%M:%S +0000')
  cat >"$dist/appcast.xml" <<EOF
<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <title>$name</title>
    <link>$feed</link>
    <item>
      <title>$name $version</title>
      <pubDate>$pub_date</pubDate>
      <sparkle:version>$build_number</sparkle:version>
      <sparkle:shortVersionString>$version</sparkle:shortVersionString>
      <sparkle:minimumSystemVersion>13.0</sparkle:minimumSystemVersion>
      <enclosure url="$download_base/$(basename "$dmg")" type="application/octet-stream" $attrs/>
    </item>
  </channel>
</rss>
EOF
  xmllint --noout "$dist/appcast.xml" || die "appcast.xml is not well-formed XML."
  if [ "$identity" = "-" ]; then echo "note: this appcast points at an ad-hoc signed DMG: for testing only." >&2; fi
fi

say "done"
echo "app:      $app"
echo "dmg:      $dmg"
[ "$appcast" = 1 ] && echo "appcast:  $dist/appcast.xml"
exit 0
