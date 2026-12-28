#!/usr/bin/env bash
# bridged/cmd/lottie2webp/build.sh <target> <dir>: lottie2webp for a self-hosted inbox (scripts/release/inbox-binaries.sh,
# hosting/mac/build.sh), with rlottie and libwebp inside it: nothing to install next to it. The image builds its own from
# Debian's packages (hosting/image/Dockerfile).
#
#   <target>  linux-x64, linux-arm64: needs zig; static (musl), so it runs on any Linux
#             darwin-arm64: needs Xcode's clang, on a Mac; macOS 13 and newer, only the system's own libraries
#   <dir>     gets lottie2webp, and lottie2webp-licenses/ (rlottie's and libwebp's; they go with every copy)
#   LOTTIE_SOURCES  keeps the two sources between builds (default: fetched into a temporary directory)
#
# The sources are the two commits below: git checks what it fetches against the commit's own hash.
set -euo pipefail
RLOTTIE=ea06d2f29ba01b8d06c00a838d107f5e484ae59b # 2026-09-23, after 0.2: the checks on broken files since then
LIBWEBP=4fa21912338357f89e4fd51cf2368325b59e9bd9 # v1.6.0

target="${1:?target}"
mkdir -p "${2:?dir}"
dir=$(cd "$2" && pwd)
here=$(cd "$(dirname "$0")" && pwd)
die() { echo "lottie2webp/build.sh: $*" >&2; exit 1; }
case "$target" in
  linux-x64) cc="zig cc -target x86_64-linux-musl" ;;
  linux-arm64) cc="zig cc -target aarch64-linux-musl" ;;
  darwin-arm64) cc="xcrun clang -arch arm64 -mmacosx-version-min=13.0" ;;
  *) die "unknown target $target" ;;
esac
command -v "${cc%% *}" >/dev/null || die "${cc%% *} is needed for $target"
case "$target" in
  linux-*) cxx=${cc/zig cc/zig c++} link="-static -Wl,-s" ;;
  *) cxx=${cc/clang/clang++} link="-Wl,-dead_strip -Wl,-x" ;;
esac

work=$(mktemp -d "${TMPDIR:-/tmp}/lottie2webp.XXXXXX")
trap 'rm -rf "$work"' EXIT
src="${LOTTIE_SOURCES:-$work/src}"
fetch() { # <name> <url> <commit>
  if [ "$(git -C "$src/$1" rev-parse -q --verify HEAD 2>/dev/null)" != "$3" ]; then
    mkdir -p "$src/$1"
    git -C "$src/$1" init -q
    git -C "$src/$1" fetch -q --depth 1 "$2" "$3"
    git -C "$src/$1" checkout -q --detach FETCH_HEAD
  fi
  [ -z "$(git -C "$src/$1" status --porcelain)" ] || die "$src/$1 has changes"
}
fetch rlottie https://github.com/Samsung/rlottie "$RLOTTIE"
fetch libwebp https://github.com/webmproject/libwebp "$LIBWEBP"

# rlottie without its threads, cache and image plugin: one sticker, one drawing. Its NEON code is 32-bit ARM's only, but
# Apple's clang says __ARM_NEON__ on 64-bit too.
: > "$work/config.h"
r="$src/rlottie" w="$src/libwebp"
cxxflags="-O2 -DNDEBUG -DRLOTTIE_BUILD=1 -U__ARM_NEON__ -std=c++14 -fno-exceptions -fno-rtti -w -Wno-nullability-completeness -I$work -I$r/inc -I$r/src/vector -I$r/src/vector/freetype -I$r/src/vector/pixman -I$r/src/vector/stb -I$r/src/lottie -I$r/src/lottie/zip"
cflags="-O2 -DNDEBUG -I$r/inc -I$w -I$w/src"
{
  find "$r/src/vector" "$r/src/lottie" "$r/src/binding/c" -name '*.cpp' | sort | sed "s|^|$cxx $cxxflags -c |"
  find "$w/src" "$w/sharpyuv" -name '*.c' | sort | sed "s|^|$cc $cflags -w -c |"
  echo "$cc $cflags -Wall -Werror -c $here/main.c"
} | awk -v o="$work" '{ printf "%s -o %s/%04d.o%c", $0, o, NR, 0 }' |
  xargs -0 -n 1 -P "$(getconf _NPROCESSORS_ONLN)" sh -c 'eval "$1"' sh
# shellcheck disable=SC2086
$cxx $link -o "$dir/lottie2webp" "$work"/*.o -lm

rm -rf "$dir/lottie2webp-licenses"
mkdir -p "$dir/lottie2webp-licenses/rlottie" "$dir/lottie2webp-licenses/libwebp"
cp "$r/COPYING" "$r"/licenses/COPYING.* "$dir/lottie2webp-licenses/rlottie/"
cp "$w/COPYING" "$w/PATENTS" "$dir/lottie2webp-licenses/libwebp/"
