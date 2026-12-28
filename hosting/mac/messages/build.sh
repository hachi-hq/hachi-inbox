#!/usr/bin/env bash
# Builds hachi-messages (Apple silicon) into OUT: the program, Swift's library for older macOS and the licences of all that is
# in it. Called by ../build.sh; run it by itself on a Mac with a newer Xcode when the one that makes the app has none, and
# give that one the folder (HACHI_MESSAGES_BUILT).
#
#   hosting/mac/messages/build.sh OUT [SCRATCH]
#
# Needs Swift 6.1 or newer and git-lfs (the library it is built on does).
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:?usage: build.sh OUT [SCRATCH]}
scratch=${2:-$here/.build}
mkdir -p "$out"
flags=(-c release --arch arm64 --package-path "$here" --scratch-path "$scratch" --only-use-versions-from-resolved-file)
swift build "${flags[@]}"
bin=$(swift build "${flags[@]}" --show-bin-path)
cp "$bin/hachi-messages" "$out/hachi-messages"
# The building Mac's own Xcode folder has no place in a program others run.
otool -l "$out/hachi-messages" | sed -n 's|^ *path \(/Applications/.*\) (offset .*|\1|p' | sort -u | while read -r p; do
  install_name_tool -delete_rpath "$p" "$out/hachi-messages"
done
span=$(find "$(dirname "$(xcrun --find swift)")/../lib" -path '*macosx*' -name libswiftCompatibilitySpan.dylib | head -1)
[ -n "$span" ] || { echo "messages/build.sh: libswiftCompatibilitySpan.dylib is not in this Swift." >&2; exit 1; }
lipo "$span" -thin arm64 -output "$out/libswiftCompatibilitySpan.dylib" 2>/dev/null || cp "$span" "$out/"
{
  echo "hachi-messages is built from hosting/mac/messages in https://github.com/hachi-hq/hachi-inbox and these packages"
  echo "(versions: hosting/mac/messages/Package.resolved)."
  for d in "$scratch"/checkouts/*/; do
    f=$(find "$d" -maxdepth 1 -iname 'license*' | head -1)
    [ -n "$f" ] || { echo "messages/build.sh: no licence in $d" >&2; exit 1; }
    printf '\n==== %s\n\n' "$(basename "$d")"
    cat "$f"
    n=$(find "$d" -maxdepth 1 -iname 'notice*' | head -1)
    if [ -n "$n" ]; then echo; cat "$n"; fi
  done
} >"$out/hachi-messages-LICENSES.txt"
