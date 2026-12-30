#!/bin/sh
# Hachi inbox for Linux and for a Mac (Apple silicon, macOS 13 or newer): installs it, runs it as a service and shows
# the code that links it to your Hachi account.
#
#   curl -fsSL https://hachi.im/install.sh | sh                       install, or upgrade in place (data kept)
#   curl -fsSL https://hachi.im/install.sh | sh -s -- --uninstall     remove it, keep its data
#   curl -fsSL https://hachi.im/install.sh | sh -s -- --uninstall --purge   remove it and its data
#   curl -fsSL https://hachi.im/install.sh | sh -s -- --version       what is installed, what is newest
#
# As a normal user: programs in ~/.local/share/hachi-inbox, links in ~/.local/bin, data in ~/.local/share/hachi-inbox/data,
# a systemd user service. As root: programs in /opt/hachi-inbox, links in /usr/local/bin, data in /var/lib/hachi-inbox,
# a system service run as the user hachi-inbox. With no systemd: started in the background, with a log file.
# On a Mac (never as root): the same places as a normal user on Linux, a launchd agent of that user
# (~/Library/LaunchAgents/im.hachi.inbox.service.plist) and the log file ~/.local/share/hachi-inbox/inbox.log. An
# agent runs while its user is logged in: after a restart of the Mac the inbox starts at that user's login, not with
# the Mac (mac_restart_note says so, last). The
# Hachi Inbox app (hosting/mac) is another way to run the same inbox on a Mac, with its own data
# (~/Library/Application Support/Hachi Inbox): this script never touches it (see mac_app_check).
#
# It runs the inbox as the Docker image does (hosting/image/Dockerfile: the same programs, `j-inbox hosted run`, the
# same environment), with the data directory in place of the container's /data.
#
#   HACHI_CLOUD_URL       the Hachi it links to (default https://app.hachi.im; https://dev.hachi.im for dev)
#   HACHI_DOWNLOAD_BASE   where latest.json and the archives are (default https://hachi.im/download)
#   HACHI_INBOX_VERSION   install this version instead of the newest (e.g. to go back one)
#   HACHI_REPLACE_MAC_APP=1   a Mac only: install although the Hachi Inbox app's inbox on this Mac is linked
#   HTTPS_PROXY, HTTP_PROXY, ALL_PROXY, NO_PROXY (or lower case)   kept in the service's environment (HAC-170): the
#                         inbox reaches Gmail, the chat apps and Hachi through it, where they are blocked. An http(s)
#                         ALL_PROXY alone is also given as HTTPS_PROXY and HTTP_PROXY (Bun and Go do not read ALL_PROXY)
#
# Everything is in functions and the last line calls main: a download cut short runs nothing.
set -eu

INSTALLER_VERSION=1
DEFAULT_DOWNLOAD_BASE=https://hachi.im/download
DEFAULT_CLOUD_URL=https://app.hachi.im
SERVICE=hachi-inbox
# HAC-170: the installer's own proxy settings, one KEY=VALUE a line (proxy_env), for the service's environment.
PROXY_ENV=""
# The Mac's launchd agent. Not the Hachi Inbox app's own name (im.hachi.inbox): the two can be on one Mac.
LAUNCHD_LABEL=im.hachi.inbox.service
SERVICE_USER=hachi-inbox
# lottie2webp (animated stickers) comes with them in newer archives: not needed to run, and found through the service's PATH.
PROGRAMS="j-inbox hachi-bridged hachi-supervise"
# The image's networks (Dockerfile ENV) without Telegram: it is off for self-hosted inboxes (these programs carry no
# Telegram app key), so it is not started at all, even where a key is set.
NETWORKS=whatsapp,instagram,linkedin,messenger,twitter
PAIR_WAIT_SECONDS=120
# hachi-bridged's port on this machine. On a Mac the next free one of these is taken when something else has the first
# (the Hachi Inbox app uses the same first port).
BRIDGED_PORT=23375
BRIDGED_PORT_LAST=23384

say() { printf '%s\n' "$*"; }
warn() { printf 'hachi-inbox: %s\n' "$*" >&2; }
die() {
  printf 'hachi-inbox: error: %s\n' "$*" >&2
  exit 1
}
has() { command -v "$1" >/dev/null 2>&1; }
# A process that has ended but is not yet reaped (a zombie: in a container with no init) counts as stopped.
pid_alive() { kill -0 "$1" 2>/dev/null && [ "$(sed -n 's/^.*) \([A-Z]\).*/\1/p' "/proc/$1/stat" 2>/dev/null)" != Z ]; }

bold() {
  if [ -t 1 ]; then printf '\033[1m%s\033[0m' "$1"; else printf '%s' "$1"; fi
}

usage() {
  say "Hachi inbox installer for Linux and Mac (Apple silicon, macOS 13 or newer)"
  say ""
  say "  curl -fsSL https://hachi.im/install.sh | sh                  install or upgrade (keeps data)"
  say "  ... | sh -s -- --uninstall [--purge]                         remove it (--purge: its data too)"
  say "  ... | sh -s -- --version                                     installed and newest versions"
  say ""
  say "  HACHI_CLOUD_URL (default $DEFAULT_CLOUD_URL), HACHI_DOWNLOAD_BASE (default $DEFAULT_DOWNLOAD_BASE),"
  say "  HACHI_INBOX_VERSION (a version to install instead of the newest)"
  say "  HTTPS_PROXY, HTTP_PROXY, ALL_PROXY, NO_PROXY: kept for the inbox, which reaches Gmail and the chat apps through"
  say "  them (where Google is blocked: ... | HTTPS_PROXY=http://127.0.0.1:7890 sh). An http:// ALL_PROXY alone is used as"
  say "  HTTPS_PROXY and HTTP_PROXY; a socks5:// one is not relied on. Run it again without them to remove them."
  say "  On a Mac: run it as yourself, without sudo. HACHI_REPLACE_MAC_APP=1 installs although the Hachi Inbox app"
  say "  on this Mac already runs a linked inbox."
}

# ---------- where things go ----------

setup_paths() {
  OS=$(uname -s)
  # A Mac's launchd agent belongs to one user: as root it would be root's, with root's files in a home folder.
  if [ "$OS" = Darwin ] && [ "$(id -u)" = 0 ]; then
    die "on a Mac, run this as yourself, without sudo: the inbox is installed in your home folder and runs as you"
  fi
  if [ "$(id -u)" = 0 ]; then
    MODE=system
    PREFIX=/opt/hachi-inbox
    BINDIR=/usr/local/bin
    DATA=/var/lib/hachi-inbox
    UNIT_DIR=/etc/systemd/system
    LOG_FILE=/var/log/hachi-inbox.log
  else
    MODE=user
    [ -n "${HOME:-}" ] || die "HOME is not set"
    PREFIX="$HOME/.local/share/hachi-inbox"
    BINDIR="$HOME/.local/bin"
    DATA="$PREFIX/data"
    UNIT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
    LOG_FILE="$PREFIX/inbox.log"
  fi
  UNIT_FILE="$UNIT_DIR/$SERVICE.service"
  if [ "$OS" = Darwin ]; then
    UNIT_DIR="$HOME/Library/LaunchAgents"
    UNIT_FILE="$UNIT_DIR/$LAUNCHD_LABEL.plist"
    USER_ID=$(id -u)
    # The Hachi Inbox app's data (hosting/mac): only looked at, never changed.
    MAC_APP_DATA="$HOME/Library/Application Support/Hachi Inbox"
  fi
  START_SCRIPT="$PREFIX/hachi-inbox-start"
  BACKGROUND_SCRIPT="$PREFIX/start-in-background"
  PID_FILE="$PREFIX/inbox.pid"
  # These go into a unit file (or a Mac's property list) and a shell script as they are: keep them plain.
  case "$PREFIX$DATA$UNIT_DIR" in
    *[!A-Za-z0-9/._+@-]*) die "the install path ($PREFIX) has spaces or other special characters; set HOME to a plain path" ;;
  esac
}

# ---------- the machine ----------

detect_platform() {
  os=$(uname -s)
  case "$os" in
    Linux) ;;
    Darwin)
      detect_mac
      return 0
      ;;
    *) die "this installer is for Linux and for a Mac with Apple silicon (this is $os)" ;;
  esac
  arch=$(uname -m)
  case "$arch" in
    x86_64 | amd64) PLATFORM=linux-x64 ;;
    aarch64 | arm64) PLATFORM=linux-arm64 ;;
    *) die "this processor ($arch) is not supported: the inbox runs on 64-bit Intel/AMD (x86_64) and ARM (aarch64)" ;;
  esac
  # A glibc system can have musl installed beside it (Debian's musl package adds /lib/ld-musl-*): ask for glibc first.
  if ! getconf GNU_LIBC_VERSION >/dev/null 2>&1 &&
    { ls /lib/ld-musl-* >/dev/null 2>&1 || { has ldd && ldd --version 2>&1 | grep -qi musl; }; }; then
    die "this Linux uses musl (Alpine and others): the inbox needs glibc. Use the Docker image instead (hosting/image/SELF-HOST.md)."
  fi
}

# A Mac: Apple silicon and macOS 13 or newer only (what the programs are built for, as the Hachi Inbox app).
detect_mac() {
  elsewhere="Run the same command on a Linux computer instead, or use Hachi's cloud inbox (a paid plan): $DEFAULT_CLOUD_URL"
  arch=$(uname -m)
  # A shell that runs under Rosetta says x86_64 on Apple silicon too.
  if [ "$arch" = x86_64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then arch=arm64; fi
  [ "$arch" = arm64 ] || die "this Mac has an Intel processor: the inbox runs only on a Mac with Apple silicon (M1 or newer). $elsewhere"
  mac_version=$(sw_vers -productVersion 2>/dev/null || true)
  mac_major=${mac_version%%.*}
  case "$mac_major" in
    "" | *[!0-9]*) die "could not read this Mac's macOS version (sw_vers)" ;;
  esac
  [ "$mac_major" -ge 13 ] || die "this Mac runs macOS $mac_version: the inbox needs macOS 13 (Ventura) or newer. Update macOS. $elsewhere"
  PLATFORM=darwin-arm64
}

# The newest glibc the programs ask for (latest.json's "glibc") against this machine's.
check_glibc() {
  need="$1"
  [ -n "$need" ] || return 0
  have=$(getconf GNU_LIBC_VERSION 2>/dev/null | sed -n 's/^glibc \([0-9][0-9]*\.[0-9][0-9]*\).*/\1/p')
  [ -n "$have" ] || return 0
  if [ "${have%%.*}" -lt "${need%%.*}" ] || { [ "${have%%.*}" -eq "${need%%.*}" ] && [ "${have#*.}" -lt "${need#*.}" ]; }; then
    die "this Linux's glibc is $have; the inbox needs $need or newer (Ubuntu 22.04, Debian 12, Fedora 35, RHEL 9 or newer). Use the Docker image instead (hosting/image/SELF-HOST.md)."
  fi
}

distro_install_command() {
  # $1: package names (Debian's). Prints the one command for this distribution, or nothing.
  os_id="" like=""
  if [ -r /etc/os-release ]; then
    os_id=$(sed -n 's/^ID=//p' /etc/os-release | tr -d '"')
    like=$(sed -n 's/^ID_LIKE=//p' /etc/os-release | tr -d '"')
  fi
  sudo=""
  [ "$(id -u)" = 0 ] || sudo="sudo "
  # RHEL and its rebuilds say ID_LIKE="... fedora" too: they come before Fedora (their ffmpeg is in EPEL).
  case " $os_id $like " in
    *" debian "* | *" ubuntu "*) say "${sudo}apt-get update && ${sudo}apt-get install -y $1" ;;
    *" rhel "* | *" centos "*) say "${sudo}dnf install -y epel-release && ${sudo}dnf install -y $(say "$1" | sed 's/ffmpeg/ffmpeg-free/')" ;;
    *" fedora "*) say "${sudo}dnf install -y $(say "$1" | sed 's/ffmpeg/ffmpeg-free/')" ;;
    *" arch "*) say "${sudo}pacman -S --needed $1" ;;
    *" suse "* | *" opensuse "*) say "${sudo}zypper install $1" ;;
    *) ;;
  esac
}

# ffmpeg: the chat bridges convert media with it (the image has it). Without it the inbox works, but voice notes you
# send, GIFs and videos you send on WhatsApp, and voice notes that come from Instagram, Messenger and X are not
# converted (those sends fail, those voice notes arrive in their original format). CA certificates: the bridges' TLS.
check_dependencies() {
  if [ "$OS" = Darwin ]; then
    # The service looks for ffmpeg where Homebrew puts it (SERVICE_PATH), as the Hachi Inbox app does. A Mac has its
    # certificates in the system's keychain: nothing to check.
    for d in /opt/homebrew/bin /usr/local/bin /usr/bin; do
      [ -x "$d/ffmpeg" ] && return 0
    done
    say ""
    say "$(bold "ffmpeg is not installed"). The inbox works without it, but it cannot convert media: voice notes you send,"
    say "GIFs and videos you send on WhatsApp, and voice notes from Instagram, Messenger and X."
    say "To add ffmpeg:  brew install ffmpeg   (Homebrew: https://brew.sh)"
    say "Then restart the inbox: $(restart_command)"
    return 0
  fi
  check_heic
  missing=""
  has ffmpeg || missing="ffmpeg"
  certs=no
  for f in /etc/ssl/certs/ca-certificates.crt /etc/pki/tls/certs/ca-bundle.crt /etc/ssl/ca-bundle.pem \
    /etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem /etc/ssl/cert.pem; do
    [ -s "$f" ] && certs=yes
  done
  [ "$certs" = yes ] || missing="${missing:+$missing }ca-certificates"
  [ -n "$missing" ] || return 0
  say ""
  case " $missing " in *" ca-certificates "*) say "$(bold "No CA certificates found"): the chat apps cannot connect (TLS) until they are installed." ;; esac
  case " $missing " in *" ffmpeg "*)
    say "$(bold "ffmpeg is not installed"). The inbox works without it, but it cannot convert media: voice notes you send,"
    say "GIFs and videos you send on WhatsApp, and voice notes from Instagram, Messenger and X."
    ;;
  esac
  cmd=$(distro_install_command "$missing")
  if [ -n "$cmd" ]; then say "To add $(say "$missing" | sed 's/ / and /'):  $cmd"; else say "Install $missing with your package manager."; fi
  say "Then restart the inbox: $(restart_command)"
}

# heif-convert makes an iPhone photo (HEIC) a JPEG for Instagram, which takes no HEIC. A Mac has its own tool (sips).
# Debian and Ubuntu have the decoder in a package of its own in their newer releases. Fedora's and RHEL's packages cannot
# read these photos, so nothing is promised there.
check_heic() {
  if has heif-convert; then return 0; fi
  say ""
  say "$(bold "heif-convert is not installed"). The inbox works without it, but iPhone photos (HEIC) cannot be sent to Instagram."
  pkgs="libheif-examples"
  if has apt-cache && [ -n "$(apt-cache search --names-only '^libheif-plugin-libde265$' 2>/dev/null)" ]; then pkgs="$pkgs libheif-plugin-libde265"; fi
  cmd=""
  if has apt-get; then cmd=$(distro_install_command "$pkgs"); fi
  if [ -n "$cmd" ]; then
    say "To add it:  $cmd"
  else
    say "To add it, install libheif's heif-convert with a decoder for HEVC (libde265)."
  fi
}

# ---------- downloads ----------

fetch() {
  # fetch <url> <file>
  if has curl; then
    curl -fsSL --retry 3 --connect-timeout 20 -o "$2" "$1" </dev/null
  elif has wget; then
    wget -q -O "$2" "$1" </dev/null
  else
    die "neither curl nor wget is installed"
  fi
}

sha256_of() {
  if has sha256sum; then
    sha256sum "$1" | cut -d' ' -f1
  elif has shasum; then
    shasum -a 256 "$1" | cut -d' ' -f1
  elif has openssl; then
    openssl dgst -sha256 "$1" | sed 's/.*= *//'
  else
    die "no sha256sum, shasum or openssl to check the download with"
  fi
}

# Sets VERSION, ARCHIVE_URL, ARCHIVE_SHA256, NEED_GLIBC: from latest.json (one target per line, written by
# scripts/release/inbox-binaries.sh), or for HACHI_INBOX_VERSION from that version's SHA256SUMS.
read_release() {
  tmp="$1"
  if [ -n "${HACHI_INBOX_VERSION:-}" ]; then
    VERSION="$HACHI_INBOX_VERSION"
    check_version "$VERSION"
    name="hachi-inbox-$VERSION-$PLATFORM.tar.gz"
    fetch "$BASE/$VERSION/SHA256SUMS" "$tmp/SHA256SUMS" || die "could not download $BASE/$VERSION/SHA256SUMS (is $VERSION a released version?)"
    ARCHIVE_SHA256=$(sed -n "s/^\([0-9a-f]\{64\}\)  $name\$/\1/p" "$tmp/SHA256SUMS")
    ARCHIVE_URL="$BASE/$VERSION/$name"
    NEED_GLIBC=""
  else
    fetch "$BASE/latest.json" "$tmp/latest.json" || die "could not download $BASE/latest.json"
    VERSION=$(sed -n 's/^ *"version": *"\([^"]*\)".*/\1/p' "$tmp/latest.json" | head -1)
    check_version "$VERSION"
    line=$(grep "\"$PLATFORM\": *{" "$tmp/latest.json" | head -1) || true
    [ -n "$line" ] || die "version $VERSION has no download for $PLATFORM"
    url=$(say "$line" | sed -n 's/.*"url": *"\([^"]*\)".*/\1/p')
    ARCHIVE_SHA256=$(say "$line" | sed -n 's/.*"sha256": *"\([0-9a-f]\{64\}\)".*/\1/p')
    NEED_GLIBC=$(say "$line" | sed -n 's/.*"glibc": *"\([0-9][0-9]*\.[0-9][0-9]*\)".*/\1/p')
    case "$url" in
      https://* | http://*) ARCHIVE_URL="$url" ;;
      "" | *..* | /*) die "latest.json has no usable url for $PLATFORM" ;;
      *) ARCHIVE_URL="$BASE/$url" ;;
    esac
  fi
  [ -n "$ARCHIVE_SHA256" ] || die "no sha256 for $PLATFORM in version $VERSION"
}

check_version() {
  case "$1" in
    "" | *[!0-9A-Za-z.-]* | .*) die "not a version: '$1'" ;;
  esac
}

# ---------- install ----------

ensure_service_user() {
  [ "$MODE" = system ] || return 0
  id "$SERVICE_USER" >/dev/null 2>&1 && return 0
  nologin=/bin/false
  for s in /usr/sbin/nologin /sbin/nologin; do [ -x "$s" ] && nologin="$s" && break; done
  if has useradd; then
    useradd --system --user-group --home-dir "$DATA" --no-create-home --shell "$nologin" "$SERVICE_USER"
  elif has adduser; then
    adduser -S -D -H -h "$DATA" -s "$nologin" "$SERVICE_USER"
  else
    die "cannot create the user $SERVICE_USER (no useradd or adduser)"
  fi
}

run_as_service_user() {
  # The command for running something as the inbox's user (system install), printed for a script.
  if [ "$MODE" != system ]; then
    return 0
  elif has setpriv; then
    say "setpriv --reuid=$SERVICE_USER --regid=$SERVICE_USER --init-groups --"
  elif has runuser; then
    say "runuser -u $SERVICE_USER --"
  else
    die "cannot start the inbox as $SERVICE_USER (no setpriv or runuser)"
  fi
}

# Downloads, checks and unpacks the version into $PREFIX/versions/<version>. Skipped when that exact archive is there.
install_programs() {
  tmp="$1"
  dest="$PREFIX/versions/$VERSION"
  if [ -f "$dest/.sha256" ] && [ "$(cat "$dest/.sha256")" = "$ARCHIVE_SHA256" ] && smoke_test "$dest" 2>/dev/null; then
    say "Version $VERSION is already installed."
    return 0
  fi
  say "Downloading the Hachi inbox $VERSION for $PLATFORM..."
  fetch "$ARCHIVE_URL" "$tmp/inbox.tar.gz" || die "could not download $ARCHIVE_URL"
  got=$(sha256_of "$tmp/inbox.tar.gz")
  [ "$got" = "$ARCHIVE_SHA256" ] || die "the download's checksum is wrong (expected $ARCHIVE_SHA256, got $got); nothing was changed"
  mkdir -p "$tmp/unpack"
  tar -xzf "$tmp/inbox.tar.gz" -C "$tmp/unpack" </dev/null
  src="$tmp/unpack/hachi-inbox-$VERSION-$PLATFORM"
  [ -d "$src" ] || die "the archive does not hold hachi-inbox-$VERSION-$PLATFORM/"
  for p in $PROGRAMS; do [ -x "$src/$p" ] || die "the archive has no $p"; done
  [ "$OS" != Darwin ] || mac_prepare_programs "$src"
  if ! smoke_test "$src"; then
    if [ "$PLATFORM" = linux-x64 ] && ! grep -q avx2 /proc/cpuinfo 2>/dev/null; then
      die "the inbox does not run on this processor: it needs one with AVX2 (Intel 2013 / AMD 2015 or newer)"
    fi
    die "the inbox's programs do not run on this machine (see the error above)"
  fi
  printf '%s\n' "$ARCHIVE_SHA256" >"$src/.sha256"
  mkdir -p "$PREFIX/versions"
  # A running inbox keeps its open files: moving the old copy away is safe; it is restarted after.
  rm -rf "$dest.old"
  [ -e "$dest" ] && mv "$dest" "$dest.old"
  mv "$src" "$dest"
  rm -rf "$dest.old"
}

# Apple silicon runs only signed programs. The archive's are signed ad hoc when they are built (Go's linker and Bun do
# it; scripts/release/inbox-binaries.sh checks), and a signature is inside the program's file, so it comes through the
# archive. One that does not verify here is signed again, ad hoc, on this Mac. curl marks nothing as downloaded
# (no quarantine, so Gatekeeper does not ask); a mark left by something else is taken off.
mac_prepare_programs() {
  if has xattr; then xattr -dr com.apple.quarantine "$1" 2>/dev/null || true; fi
  has codesign || return 0
  for p in $PROGRAMS lottie2webp; do
    [ -f "$1/$p" ] || continue
    codesign --verify "$1/$p" >/dev/null 2>&1 </dev/null && continue
    codesign --force --sign - "$1/$p" >/dev/null 2>&1 </dev/null || warn "could not sign $p for this Mac (codesign)"
  done
}

smoke_test() {
  "$1/j-inbox" --version >/dev/null </dev/null && "$1/hachi-bridged" --version >/dev/null </dev/null
}

switch_version() {
  previous=""
  [ -L "$PREFIX/current" ] && previous=$(readlink "$PREFIX/current")
  rm -f "$PREFIX/current"
  ln -s "versions/$VERSION" "$PREFIX/current"
  mkdir -p "$BINDIR"
  for p in $PROGRAMS; do
    if [ -e "$BINDIR/$p" ] && [ ! -L "$BINDIR/$p" ]; then
      warn "$BINDIR/$p is not ours: left as it is"
      continue
    fi
    ln -sf "$PREFIX/current/$p" "$BINDIR/$p"
  done
  # Keep this version and the one before it (to go back with HACHI_INBOX_VERSION); remove older ones.
  for d in "$PREFIX"/versions/*; do
    [ -d "$d" ] || continue
    case "versions/${d##*/}" in "versions/$VERSION" | "$previous") ;; *) rm -rf "$d" ;; esac
  done
}

# KEY=VALUE lines: the image's ENV lines with the data directory for /data, plus where the programs are.
env_lines() {
  say "J_INBOX_HOSTED=1"
  # How it was installed, for the inbox's words on updating (connector hosted/self-hosted.ts): "mac" is the app.
  if [ "$OS" = Darwin ]; then
    say "HACHI_INSTALL_KIND=mac-cli"
  else
    say "HACHI_INSTALL_KIND=linux"
  fi
  say "BUN_JSC_useDFGJIT=0"
  say "BUN_JSC_useFTLJIT=0"
  say "HACHI_ENGINE=bridged"
  say "HACHI_BRIDGED_NETWORKS=$NETWORKS"
  say "HOME=$DATA/home"
  say "TMPDIR=$DATA/tmp"
  say "XDG_CONFIG_HOME=$DATA/home/.config"
  say "XDG_CACHE_HOME=$DATA/home/.cache"
  say "XDG_DATA_HOME=$DATA/home/.local/share"
  say "XDG_STATE_HOME=$DATA/home/.local/state"
  say "J_INBOX_DATA_DIR=$DATA/connector"
  say "J_INBOX_BRIDGED_DATA_DIR=$DATA/bridged"
  say "HACHI_BRIDGED_BIN=$PREFIX/current/hachi-bridged"
  say "HACHI_SUPERVISE_BIN=$PREFIX/current/hachi-supervise"
  say "HACHI_CLOUD_URL=$CLOUD_URL"
  [ -z "$PROXY_ENV" ] || printf '%s' "$PROXY_ENV"
  if [ "$OS" = Darwin ]; then
    say "J_INBOX_BRIDGED_URL=http://127.0.0.1:$BRIDGED_PORT"
    # Homebrew's folders first: its ffmpeg is used when it is there (as the Hachi Inbox app does).
    say "PATH=$PREFIX/current:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
  else
    say "PATH=$PREFIX/current:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
  fi
}

write_start_script() {
  if [ "$OS" = Darwin ]; then
    write_mac_start_script
    return 0
  fi
  cat >"$START_SCRIPT.tmp" <<EOF
#!/bin/sh
# Starts the Hachi inbox in the foreground, as the container's entrypoint does (written by the installer; replaced at
# each install). It is given the environment by the service ($UNIT_FILE) or by start-in-background.
set -eu
umask 077
# The container makes these under /data at its start; here, under the data directory.
mkdir -p "\$HOME" "\$TMPDIR" "\$XDG_CONFIG_HOME" "\$XDG_CACHE_HOME" "\$XDG_DATA_HOME" "\$XDG_STATE_HOME"
# The name Hachi shows for this inbox where its owner types the code: this computer's, so that they see which computer
# they link. Read at each start (not written into the service's file, where a name with spaces or quotes would not fit).
HACHI_DEVICE_NAME=\$(uname -n 2>/dev/null || true)
export HACHI_DEVICE_NAME
cd "$DATA"
exec "$PREFIX/current/j-inbox" hosted run
EOF
  chmod 0755 "$START_SCRIPT.tmp"
  mv "$START_SCRIPT.tmp" "$START_SCRIPT"
}

# The Mac's start script: the same start, and three things launchd does not do by itself (the log's size, one copy
# only, no sleep).
write_mac_start_script() {
  cat >"$START_SCRIPT.tmp" <<EOF
#!/bin/sh
# Starts the Hachi inbox in the foreground, as the container's entrypoint does (written by the installer; replaced at
# each install). It is given the environment by the launchd agent ($UNIT_FILE).
set -eu
umask 077
LOG_FILE="$LOG_FILE"
PID_FILE="$PID_FILE"
# launchd only adds to the log: one old log is kept, and the log starts again when it is over 10 MB (at a start).
if [ -f "\$LOG_FILE" ] && [ "\$(wc -c <"\$LOG_FILE" | tr -d ' ')" -gt 10485760 ]; then mv -f "\$LOG_FILE" "\$LOG_FILE.1"; fi
exec >>"\$LOG_FILE" 2>&1
# Never two inboxes on one data directory. The agent can be loaded twice: once without a desktop session (installed
# over SSH) and once more by macOS when the user then logs in at the screen. The second copy waits here for the first.
said=no
while other=\$(cat "\$PID_FILE" 2>/dev/null) && [ -n "\$other" ] && [ "\$other" != "\$\$" ] && kill -0 "\$other" 2>/dev/null &&
  ps -p "\$other" -o command= 2>/dev/null | grep -qF "$PREFIX/"; do
  [ "\$said" = yes ] || echo "hachi-inbox: the inbox is already running (pid \$other, started from another login session); waiting for it to stop"
  said=yes
  sleep 10
done
echo "\$\$" >"\$PID_FILE"
# The container makes these under /data at its start; here, under the data directory.
mkdir -p "\$HOME" "\$TMPDIR" "\$XDG_CONFIG_HOME" "\$XDG_CACHE_HOME" "\$XDG_DATA_HOME" "\$XDG_STATE_HOME"
# The name Hachi shows for this inbox where its owner types the code: this Mac's (System Settings > General > Sharing),
# so that they see which computer they link. Read at each start (a name with spaces or quotes does not fit in the
# agent's property list as it is).
HACHI_DEVICE_NAME=\$(scutil --get ComputerName 2>/dev/null || true)
[ -n "\$HACHI_DEVICE_NAME" ] || HACHI_DEVICE_NAME=\$(uname -n 2>/dev/null || true)
export HACHI_DEVICE_NAME
cd "$DATA"
# An idle Mac goes to sleep, and a sleeping Mac's inbox is offline. While the inbox runs and the Mac is on power, keep
# the Mac awake (the display may sleep): caffeinate holds that until this process (the inbox, after exec) ends.
if command -v caffeinate >/dev/null 2>&1; then caffeinate -s -w "\$\$" >/dev/null 2>&1 </dev/null & fi
exec "$PREFIX/current/j-inbox" hosted run
EOF
  chmod 0755 "$START_SCRIPT.tmp"
  mv "$START_SCRIPT.tmp" "$START_SCRIPT"
}

prepare_data_dir() {
  mkdir -p "$DATA"
  chmod 0700 "$DATA"
  [ "$MODE" = system ] && chown "$SERVICE_USER:$SERVICE_USER" "$DATA"
  return 0
}

# ---------- the service: systemd ----------

has_systemd() {
  [ -d /run/systemd/system ] && has systemctl || return 1
  [ "$MODE" = system ] && return 0
  # A user service needs this user's systemd (a login session; not reached from su or sudo -u).
  if [ -z "${XDG_RUNTIME_DIR:-}" ] && [ -d "/run/user/$(id -u)" ]; then
    XDG_RUNTIME_DIR="/run/user/$(id -u)"
    export XDG_RUNTIME_DIR
  fi
  systemctl --user show-environment >/dev/null 2>&1 </dev/null
}

sctl() {
  if [ "$MODE" = system ]; then systemctl "$@" </dev/null; else systemctl --user "$@" </dev/null; fi
}

write_unit() {
  mkdir -p "$UNIT_DIR"
  {
    say "# The Hachi inbox (written by the Hachi installer; replaced at each install)."
    say "[Unit]"
    say "Description=Hachi inbox"
    say "Documentation=https://hachi.im"
    if [ "$MODE" = system ]; then
      say "Wants=network-online.target"
      say "After=network-online.target"
    fi
    say ""
    say "[Service]"
    say "Type=simple"
    env_lines | sed 's/^/Environment=/'
    say "ExecStart=$START_SCRIPT"
    say "Restart=always"
    say "RestartSec=5"
    say "TimeoutStopSec=30"
    say "UMask=0077"
    if [ "$MODE" = system ]; then
      say "User=$SERVICE_USER"
      say "Group=$SERVICE_USER"
      say "NoNewPrivileges=yes"
    fi
    say ""
    say "[Install]"
    if [ "$MODE" = system ]; then say "WantedBy=multi-user.target"; else say "WantedBy=default.target"; fi
  } >"$UNIT_FILE.tmp"
  mv "$UNIT_FILE.tmp" "$UNIT_FILE"
}

start_systemd() {
  write_unit
  stop_background
  drop_old_log
  sctl daemon-reload
  sctl enable --quiet "$SERVICE.service"
  STARTED_AT=$(date +%s)
  sctl restart "$SERVICE.service"
  if [ "$MODE" = user ]; then
    user=$(id -un)
    if [ "$(loginctl show-user "$user" -p Linger --value 2>/dev/null </dev/null)" = yes ]; then
      LINGER=yes
    elif loginctl enable-linger "$user" >/dev/null 2>&1 </dev/null; then
      LINGER=yes
    else
      LINGER=no
    fi
  fi
}

# Versions before the one that makes log.key wrote people's phone numbers into the log. Called while the inbox is
# stopped: such a log goes, once. (With systemd the log is the system's journal, which is not ours to empty.)
drop_old_log() {
  [ -f "$DATA/bridged/log.key" ] || rm -f "$LOG_FILE" "$LOG_FILE.1"
}

# ---------- the service: no systemd ----------

write_background_script() {
  run_as=$(run_as_service_user)
  {
    say "#!/bin/sh"
    say "# Starts the Hachi inbox in the background, for a machine without systemd (written by the Hachi installer)."
    say "# Run it again after a reboot: nothing starts it by itself. '$BACKGROUND_SCRIPT stop' stops it."
    say "# Its log: $LOG_FILE"
    say "set -eu"
    say "PID_FILE=$PID_FILE"
    say "LOG_FILE=$LOG_FILE"
    cat <<'EOF'
# A process that has ended but is not yet reaped (a zombie: in a container with no init) counts as stopped.
alive() { kill -0 "$1" 2>/dev/null && [ "$(sed -n 's/^.*) \([A-Z]\).*/\1/p' "/proc/$1/stat" 2>/dev/null)" != Z ]; }
running() { [ -f "$PID_FILE" ] && pid=$(cat "$PID_FILE") && [ -n "$pid" ] && alive "$pid"; }
if running; then
  kill "$pid" 2>/dev/null || true
  i=0
  while alive "$pid" && [ "$i" -lt 40 ]; do sleep 1; i=$((i + 1)); done
  kill -9 "$pid" 2>/dev/null || true
fi
rm -f "$PID_FILE"
[ "${1:-}" = stop ] && exit 0
# One old log is kept: the log starts again when it is over 10 MB.
if [ -f "$LOG_FILE" ] && [ "$(wc -c <"$LOG_FILE")" -gt 10485760 ]; then mv -f "$LOG_FILE" "$LOG_FILE.1"; fi
touch "$LOG_FILE"
chmod 0600 "$LOG_FILE"
cd /
setsid=""
command -v setsid >/dev/null 2>&1 && setsid=setsid
EOF
    # shellcheck disable=SC2016
    printf 'nohup $setsid env -i'
    env_lines | while IFS= read -r l; do printf " '%s'" "$l"; done
    # shellcheck disable=SC2016
    printf ' %s %s >>"$LOG_FILE" 2>&1 </dev/null &\n' "$run_as" "$START_SCRIPT"
    # shellcheck disable=SC2016
    say 'echo "$!" >"$PID_FILE"'
  } >"$BACKGROUND_SCRIPT.tmp"
  chmod 0755 "$BACKGROUND_SCRIPT.tmp"
  mv "$BACKGROUND_SCRIPT.tmp" "$BACKGROUND_SCRIPT"
}

start_background() {
  write_background_script
  stop_background
  drop_old_log
  LOG_OFFSET=0
  [ -f "$LOG_FILE" ] && LOG_OFFSET=$(wc -c <"$LOG_FILE")
  "$BACKGROUND_SCRIPT" </dev/null
  # The script may have started a new log (over 10 MB).
  [ "$(wc -c <"$LOG_FILE")" -ge "$LOG_OFFSET" ] || LOG_OFFSET=0
  sleep 2
  pid=$(cat "$PID_FILE" 2>/dev/null || true)
  if [ -z "$pid" ] || ! pid_alive "$pid"; then
    tail -n 20 "$LOG_FILE" >&2 || true
    die "the inbox stopped right after starting (its log is above, and in $LOG_FILE)"
  fi
}

stop_background() {
  [ -x "$BACKGROUND_SCRIPT" ] && "$BACKGROUND_SCRIPT" stop </dev/null
  return 0
}

# ---------- the service: a Mac's launchd agent ----------

lctl() { launchctl "$@" </dev/null; }

# The agent is loaded in the user's desktop session (gui/<uid>: there while the user is logged in at the screen, also
# when this shell came in over SSH), or, when there is none, in the user's background session (user/<uid>).
launchd_loaded() {
  for d in "gui/$USER_ID" "user/$USER_ID"; do
    if lctl print "$d/$LAUNCHD_LABEL" >/dev/null 2>&1; then
      DOMAIN="$d"
      return 0
    fi
  done
  return 1
}

# Loaded is not running: macOS keeps an agent loaded while its program ends at every start, and starts it again every
# few seconds (KeepAlive). Running is the process of this install's start (LAUNCHD_PID, from the pid file the start
# script writes), still there: one that ended, or that macOS has started again since, has stopped.
launchd_running() {
  launchd_loaded || return 1
  pid=$(cat "$PID_FILE" 2>/dev/null || true)
  [ -n "$pid" ] && [ "$pid" = "${LAUNCHD_PID:-}" ] && pid_alive "$pid"
}

# Stops the agent wherever it is loaded. bootout answers before the programs have ended (they get 30 s, ExitTimeOut):
# wait until the agent is gone, or the next bootstrap is refused.
stop_launchd() {
  for d in "gui/$USER_ID" "user/$USER_ID"; do
    lctl bootout "$d/$LAUNCHD_LABEL" >/dev/null 2>&1 || true
  done
  i=0
  while launchd_loaded && [ "$i" -lt 45 ]; do
    sleep 1
    i=$((i + 1))
  done
  return 0
}

port_taken() {
  has nc && nc -z 127.0.0.1 "$1" >/dev/null 2>&1 </dev/null
}

# Our own inbox is stopped by now: a port still taken is someone else's (the Hachi Inbox app's inbox, most likely).
pick_bridged_port() {
  p=$BRIDGED_PORT
  while [ "$p" -le "$BRIDGED_PORT_LAST" ]; do
    if ! port_taken "$p"; then
      BRIDGED_PORT=$p
      return 0
    fi
    p=$((p + 1))
  done
  die "the local ports $BRIDGED_PORT to $BRIDGED_PORT_LAST are all taken: the inbox needs one of them"
}

write_plist() {
  mkdir -p "$UNIT_DIR"
  {
    say '<?xml version="1.0" encoding="UTF-8"?>'
    say '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">'
    say '<!-- The Hachi inbox (written by the Hachi installer; replaced at each install). -->'
    say '<plist version="1.0">'
    say '<dict>'
    say '  <key>Label</key>'
    say "  <string>$LAUNCHD_LABEL</string>"
    say '  <key>ProgramArguments</key>'
    say '  <array>'
    say "    <string>$START_SCRIPT</string>"
    say '  </array>'
    say '  <key>EnvironmentVariables</key>'
    say '  <dict>'
    # The paths and the address are plain (setup_paths, do_install): nothing here needs XML escaping.
    env_lines | while IFS= read -r l; do
      say "    <key>${l%%=*}</key>"
      say "    <string>${l#*=}</string>"
    done
    say '  </dict>'
    say '  <key>WorkingDirectory</key>'
    say "  <string>$PREFIX</string>"
    # Started when the agent is loaded (now, and at each login), and again whenever it ends.
    say '  <key>RunAtLoad</key>'
    say '  <true/>'
    say '  <key>KeepAlive</key>'
    say '  <true/>'
    say '  <key>ThrottleInterval</key>'
    say '  <integer>5</integer>'
    # The time the programs get to stop (systemd's TimeoutStopSec on Linux).
    say '  <key>ExitTimeOut</key>'
    say '  <integer>30</integer>'
    say '  <key>ProcessType</key>'
    say '  <string>Standard</string>'
    # 077: the files the inbox makes are its user's only.
    say '  <key>Umask</key>'
    say '  <integer>63</integer>'
    # What launchd itself says (a start script it cannot run) goes to the same log the script writes.
    say '  <key>StandardOutPath</key>'
    say "  <string>$LOG_FILE</string>"
    say '  <key>StandardErrorPath</key>'
    say "  <string>$LOG_FILE</string>"
    say '</dict>'
    say '</plist>'
  } >"$UNIT_FILE.tmp"
  chmod 0644 "$UNIT_FILE.tmp"
  mv "$UNIT_FILE.tmp" "$UNIT_FILE"
}

file_size() {
  if [ -f "$1" ]; then wc -c <"$1" | tr -d ' '; else say 0; fi
}

start_launchd() {
  has launchctl || die "launchctl is not here: this does not look like macOS"
  stop_launchd
  # Ours is stopped: the next pid in this file is this start's.
  rm -f "$PID_FILE"
  drop_old_log
  pick_bridged_port
  write_plist
  (umask 077 && touch "$LOG_FILE")
  LOG_OFFSET=$(file_size "$LOG_FILE")
  if lctl print "gui/$USER_ID" >/dev/null 2>&1; then DOMAIN="gui/$USER_ID"; else DOMAIN="user/$USER_ID"; fi
  # A "launchctl disable" from another time would keep it from loading.
  lctl enable "$DOMAIN/$LAUNCHD_LABEL" >/dev/null 2>&1 || true
  n=0
  until err=$(lctl bootstrap "$DOMAIN" "$UNIT_FILE" 2>&1); do
    n=$((n + 1))
    if [ "$n" -ge 3 ]; then
      # The desktop session is there but did not take it: the background session is the other place it can run.
      if [ "$DOMAIN" = "gui/$USER_ID" ] && lctl bootstrap "user/$USER_ID" "$UNIT_FILE" >/dev/null 2>&1; then
        DOMAIN="user/$USER_ID"
        break
      fi
      warn "launchctl bootstrap $DOMAIN $UNIT_FILE: $err"
      die "macOS did not start the inbox's service. Log in to this Mac's desktop (at its screen, or with Screen Sharing), open Terminal there and run the install command again."
    fi
    sleep 2
  done
  # The start script writes its pid when macOS runs it (at once, as a rule).
  i=0
  while [ ! -s "$PID_FILE" ] && [ "$i" -lt 20 ]; do
    sleep 1
    i=$((i + 1))
  done
  LAUNCHD_PID=$(cat "$PID_FILE" 2>/dev/null || true)
  sleep 2
  # The start script may have started a new log (over 10 MB).
  [ "$(file_size "$LOG_FILE")" -ge "$LOG_OFFSET" ] || LOG_OFFSET=0
  if ! launchd_loaded; then
    tail -n 20 "$LOG_FILE" >&2 || true
    die "the inbox's service is not loaded after its start (its log is above, and in $LOG_FILE)"
  fi
  if [ -z "$LAUNCHD_PID" ]; then
    tail -n 20 "$LOG_FILE" >&2 || true
    die "macOS took the inbox's service but did not run it (its log is above, and in $LOG_FILE). Is it turned off in System Settings > General > Login Items? To remove it: run the install command with --uninstall"
  fi
  if ! launchd_running; then
    tail -n 20 "$LOG_FILE" >&2 || true
    die "the inbox stopped right after starting (its log is above, and in $LOG_FILE). macOS starts it again every few seconds, so it may go on like this. To remove it: run the install command with --uninstall"
  fi
  AUTO_LOGIN=no
  [ "$(defaults read /Library/Preferences/com.apple.loginwindow autoLoginUser 2>/dev/null </dev/null || true)" = "$(id -un)" ] && AUTO_LOGIN=yes
  # With FileVault on, a Mac cannot log in by itself: someone types the password after every restart.
  FILEVAULT=no
  if has fdesetup && fdesetup status 2>/dev/null </dev/null | grep -q "FileVault is On"; then FILEVAULT=yes; fi
  return 0
}

# Said last, after the code, so that it is not lost in the middle: a Mac's agent is its user's, and macOS runs it only
# while that user is logged in. Nothing here can change that without the owner (automatic login is their setting), so
# they must hear it; an agent that ran this command for them is asked to pass it on.
mac_restart_note() {
  [ "$AUTO_LOGIN" = yes ] && return 0
  user=$(id -un)
  say ""
  say "$(bold "After a restart of this Mac, the inbox is offline until $user logs in.") (If you are an agent that ran this"
  say "for someone: tell them this, with the code.)"
  say "  It does not start with the Mac by itself: macOS runs it only while $user is logged in at the Mac (at its"
  say "  screen, or with Screen Sharing). Running this install command again starts it too, also over SSH."
  if [ "$FILEVAULT" = yes ]; then
    say "  FileVault is on, so this Mac cannot log in by itself: log in once after every restart. (To have it come back"
    say "  by itself, FileVault has to be off and automatic login on: System Settings > Users & Groups.)"
  else
    say "  To have it come back by itself, turn on automatic login: System Settings > Users & Groups > Automatically"
    say "  log in as > $user. For a Mac with no screen, also: System Settings > Energy > Start up automatically after"
    say "  a power failure."
  fi
}

# What the Hachi Inbox app (hosting/mac) on this Mac means for this install. The two are separate inboxes: each has its
# own programs, data, port and log, and neither reads the other's. But an account has one inbox: linking this one
# takes the app's place in the account, and the chat apps signed in there are not signed in here. So a first install
# stops when the app's inbox is linked, and says how to go on; HACHI_REPLACE_MAC_APP=1 goes on.
mac_app_installed() {
  [ -d "/Applications/Hachi Inbox.app" ] || [ -d "$HOME/Applications/Hachi Inbox.app" ] || mac_app_running
}

mac_app_running() {
  has pgrep && pgrep -f "Hachi Inbox.app/Contents/MacOS/" >/dev/null 2>&1 </dev/null
}

mac_app_check() {
  # An inbox of ours that is here already: the owner chose it before; this is an upgrade.
  [ ! -L "$PREFIX/current" ] || return 0
  mac_app_installed || return 0
  if grep -q '"deviceID"' "$MAC_APP_DATA/connector/config.json" 2>/dev/null && [ "${HACHI_REPLACE_MAC_APP:-}" != 1 ]; then
    warn "the Hachi Inbox app on this Mac already runs your inbox, linked to your Hachi account."
    warn "An account has one inbox. Linking a second one here would take the app's place, and your chat apps would have"
    warn "to be signed in again (the app's data is not moved). Nothing was changed."
    warn "  To keep the app: do nothing. It is the same inbox; this install is not needed."
    warn "  To use this background service instead: quit the app (its menu bar icon > Quit), turn off its Start at"
    warn "  Login, then run:  curl -fsSL https://hachi.im/install.sh | HACHI_REPLACE_MAC_APP=1 sh"
    exit 1
  fi
  MAC_APP_NOTE=yes
}

# ---------- after the start: the code ----------

# On a Mac, a command that ends: the install command is often run there by an agent, which would wait on "tail -f"
# for ever.
log_command() {
  case "$SERVICE_KIND" in
    systemd) if [ "$MODE" = system ]; then say "journalctl -u $SERVICE -f"; else say "journalctl --user -u $SERVICE -f"; fi ;;
    launchd) say "tail -n 50 $LOG_FILE" ;;
    *) say "tail -f $LOG_FILE" ;;
  esac
}

restart_command() {
  case "${SERVICE_KIND:-}" in
    launchd) say "launchctl kickstart -k $DOMAIN/$LAUNCHD_LABEL" ;;
    systemd) if [ "$MODE" = system ]; then say "systemctl restart $SERVICE"; else say "systemctl --user restart $SERVICE"; fi ;;
    *) say "$BACKGROUND_SCRIPT" ;;
  esac
}

recent_log() {
  case "$SERVICE_KIND" in
    systemd)
      if [ "$MODE" = system ]; then
        journalctl -u "$SERVICE" --since "@$STARTED_AT" -o cat --no-pager 2>/dev/null </dev/null || true
      else
        journalctl --user -u "$SERVICE" --since "@$STARTED_AT" -o cat --no-pager 2>/dev/null </dev/null || true
      fi
      ;;
    *) tail -c "+$((LOG_OFFSET + 1))" "$LOG_FILE" 2>/dev/null || true ;;
  esac
}

service_alive() {
  case "$SERVICE_KIND" in
    launchd) launchd_running ;;
    systemd) [ "$(sctl is-active "$SERVICE.service" 2>/dev/null || true)" != failed ] ;;
    *) pid=$(cat "$PID_FILE" 2>/dev/null || true) && [ -n "$pid" ] && pid_alive "$pid" ;;
  esac
}

is_linked() {
  [ -f "$DATA/connector/config.json" ] && grep -q '"deviceID"' "$DATA/connector/config.json" 2>/dev/null
}

# The Hachi a linked inbox is linked to (its config's cloudURL): HACHI_CLOUD_URL only picks the Hachi of a new link.
linked_cloud() {
  sed -n 's/^ *"cloudURL": *"\([^"]*\)".*/\1/p' "$DATA/connector/config.json" 2>/dev/null | head -1
}

wait_for_code() {
  if is_linked; then
    say ""
    say "This inbox is already linked to your Hachi account: it runs version $VERSION now, with its data as it was."
    linked=$(linked_cloud)
    if [ -n "$linked" ] && [ "${linked%/}" != "$CLOUD_URL" ]; then
      say "It stays linked to $linked (HACHI_CLOUD_URL is used only when it links). To link it to $CLOUD_URL"
      say "instead, remove it with its data (--uninstall --purge) and install again."
    fi
    return 0
  fi
  say "Waiting for the inbox to ask for its code..."
  i=0
  while [ "$i" -lt "$PAIR_WAIT_SECONDS" ]; do
    found=$(recent_log | sed -n 's/.*Open \(http[^ ]*\) and enter the code \([A-Z0-9][A-Z0-9]*-[A-Z0-9][A-Z0-9]*\) .*/\1 \2/p' | tail -n 1)
    if [ -n "$found" ]; then
      pair_url=${found% *}
      code=${found#* }
      say ""
      say "$(bold "Link this inbox to your Hachi account:")"
      say "  1. Open $(bold "$pair_url") and sign in to Hachi."
      say "  2. Enter the code  $(bold "$code")"
      say ""
      if [ "$SERVICE_KIND" = launchd ]; then
        say "The code works for 10 minutes. After that the inbox writes a new one to its log. This shows the newest:"
        say "  grep 'enter the code' $LOG_FILE | tail -n 1"
      else
        say "The code works for 10 minutes. After that the inbox shows a new one in its log: $(log_command)"
      fi
      say "Type only a code from your own inbox: one that someone sends you would link their inbox to your account."
      return 0
    fi
    if is_linked; then
      say "This inbox is linked to your Hachi account."
      return 0
    fi
    if ! service_alive; then
      recent_log | tail -n 20 >&2
      if [ "$SERVICE_KIND" = launchd ]; then
        die "the inbox stopped (its log is above). macOS starts it again every few seconds, so it may go on like this. See: $(log_command)   To remove it: run the install command with --uninstall"
      fi
      die "the inbox stopped (its log is above). See: $(log_command)"
    fi
    sleep 2
    i=$((i + 2))
  done
  # The connector says why when Hachi gives no code (unreachable, too many requests from this network): it tries again
  # by itself, with longer waits.
  why=$(recent_log | sed -n 's/.*could not link this inbox: \(.*\) Trying again in .*/\1/p' | tail -n 1)
  say ""
  if [ -n "$why" ]; then
    say "The inbox is running, but Hachi has not given it a code yet: $why"
  else
    recent_log | tail -n 5
    say "The inbox is running, but has not shown its code yet (its last lines are above)."
  fi
  if [ "$SERVICE_KIND" = launchd ]; then
    say "It keeps asking by itself. This shows its newest code, once it has one (each line starts with its time; a code"
    say "works for 10 minutes). Run it again in a minute:"
    say "  grep 'enter the code' $LOG_FILE | tail -n 1"
    say "Its last lines: $(log_command)"
  else
    say "It keeps asking by itself. The code shows in its log: $(log_command)"
  fi
  # Without a persistent journal, systemd keeps no journal of a user's own: then only root reads the service's lines.
  if [ "$SERVICE_KIND" = systemd ] && [ "$MODE" = user ] && [ -z "$(recent_log)" ]; then
    say "If that shows nothing (no journal kept for users here): sudo journalctl _SYSTEMD_USER_UNIT=$SERVICE.service -f"
  fi
}

# ---------- commands ----------

# HAC-170: a proxy set for this command is the inbox's too (a machine where Google is blocked: Gmail is reached from the
# inbox itself, and Bun and Go read these). Only characters a proxy address or a host list has: the values go into the
# plist (not XML-escaped), a systemd Environment= line (no % specifiers) and a single-quoted start script. Never echoed:
# a proxy address may hold a password.
proxy_env() {
  PROXY_ENV=""
  for k in HTTPS_PROXY https_proxy HTTP_PROXY http_proxy ALL_PROXY all_proxy NO_PROXY no_proxy; do
    eval "v=\${$k:-}"
    [ -n "$v" ] || continue
    case "$v" in *[!A-Za-z0-9:/._@,*+=~-]*) die "$k has a character a proxy address does not (a space, quote, &, <, >, % or the like); its value is not shown" ;; esac
    PROXY_ENV="$PROXY_ENV$k=$v
"
  done
  # Bun (the inbox, which reaches Gmail) and Go (the chat apps) read HTTPS_PROXY and HTTP_PROXY, not ALL_PROXY: an http(s)
  # ALL_PROXY alone is given to them as those two. Another kind (socks5://) is kept but not relied on: say what works.
  all="${ALL_PROXY:-${all_proxy:-}}"
  if [ -n "$all" ] && [ -z "${HTTPS_PROXY:-}${https_proxy:-}" ]; then
    case "$all" in
      http://* | https://*)
        PROXY_ENV="${PROXY_ENV}HTTPS_PROXY=$all
"
        [ -n "${HTTP_PROXY:-}${http_proxy:-}" ] || PROXY_ENV="${PROXY_ENV}HTTP_PROXY=$all
"
        ;;
      *) warn "ALL_PROXY is not an http:// proxy: the inbox may not reach Gmail through it. Set HTTPS_PROXY=http://<proxy> too." ;;
    esac
  fi
}

do_install() {
  BASE="${HACHI_DOWNLOAD_BASE:-$DEFAULT_DOWNLOAD_BASE}"
  BASE="${BASE%/}"
  CLOUD_URL="${HACHI_CLOUD_URL:-$DEFAULT_CLOUD_URL}"
  CLOUD_URL="${CLOUD_URL%/}"
  case "$CLOUD_URL" in
    https://* | http://localhost* | http://127.0.0.1*) ;;
    *) die "HACHI_CLOUD_URL must be an https:// address (it is '$CLOUD_URL')" ;;
  esac
  case "$CLOUD_URL" in *[!A-Za-z0-9:/._-]*) die "HACHI_CLOUD_URL has characters a web address does not: '$CLOUD_URL'" ;; esac
  proxy_env

  for c in tar gzip uname sed grep mkdir ln mv rm id; do has "$c" || die "$c is not installed"; done
  MAC_APP_NOTE=no
  [ "$OS" != Darwin ] || mac_app_check
  # The programs' directories must be readable by the service's user: a strict umask (077 on hardened systems) would make
  # them root's only. The data directory is made 0700 by itself.
  umask 022
  mkdir -p "$PREFIX"
  tmp=$(mktemp -d "$PREFIX/.install.XXXXXX")
  # shellcheck disable=SC2064
  trap "rm -rf '$tmp'" EXIT
  trap 'exit 130' INT TERM

  read_release "$tmp"
  check_glibc "$NEED_GLIBC"
  # One inbox per machine: hachi-bridged listens on one fixed local port (127.0.0.1:23375).
  if [ "$MODE" = user ] && [ -L /opt/hachi-inbox/current ]; then
    warn "a system-wide Hachi inbox is installed too (/opt/hachi-inbox): only one can run on a machine. Remove one of them."
  fi
  ensure_service_user
  install_programs "$tmp"
  switch_version
  prepare_data_dir
  write_start_script

  LINGER=""
  if [ "$OS" = Darwin ]; then
    SERVICE_KIND=launchd
    start_launchd
  elif has_systemd; then
    SERVICE_KIND=systemd
    start_systemd
  else
    SERVICE_KIND=background
    NO_SYSTEMD_REASON="no systemd on this machine"
    if [ -d /run/systemd/system ] && [ "$MODE" = user ]; then
      # Never two inboxes on one data directory: one already runs as a user service that this shell cannot reach.
      [ ! -f "$UNIT_FILE" ] || die "the inbox runs as your systemd user service, which this shell cannot reach (su or sudo -u?). Run the installer from your own login (ssh or a desktop session)."
      NO_SYSTEMD_REASON="this shell cannot reach your systemd user session (su or sudo -u?)"
    fi
    start_background
  fi

  say ""
  say "The Hachi inbox $VERSION is installed and running."
  say "  Programs: $PREFIX (links in $BINDIR)"
  say "  Data:     $DATA (back it up; it holds the inbox's key and your chat apps' sign-ins)"
  if is_linked && [ -n "$(linked_cloud)" ]; then say "  Hachi:    $(linked_cloud)"; else say "  Hachi:    $CLOUD_URL"; fi
  case "$SERVICE_KIND" in
    launchd)
      say "  Service:  $LAUNCHD_LABEL (a launchd agent of $(id -un): $UNIT_FILE)"
      say "  Log:      $LOG_FILE"
      say "            It keeps running after this terminal or SSH session closes, and macOS starts it again if it stops."
      say "            While it runs and the Mac is on power, the Mac does not go to sleep (the display may)."
      if [ "$DOMAIN" = "user/$USER_ID" ]; then
        say "            $(bold "Nobody is logged in at this Mac's screen"): the inbox runs now, without a desktop session, until the"
        say "            Mac restarts."
      fi
      if [ "$AUTO_LOGIN" = yes ]; then
        say "            After a restart of the Mac it starts when $(id -un) logs in. Automatic login is on for $(id -un):"
        say "            it comes back by itself."
      else
        say "            $(bold "It does not start with the Mac"): after a restart it starts when $(id -un) logs in (see the end)."
      fi
      if [ "$MAC_APP_NOTE" = yes ]; then
        say "  Note:     the Hachi Inbox app is on this Mac too. It is a separate inbox with its own data; your account"
        say "            uses the one linked last. Quit the app and turn off its Start at Login if you use this one."
      fi
      ;;
    systemd)
      if [ "$MODE" = system ]; then
        say "  Service:  $SERVICE (system service, starts with the machine). Log: $(log_command)"
      else
        say "  Service:  $SERVICE (systemd user service). Log: $(log_command)"
        if [ "$LINGER" = yes ]; then
          say "            It keeps running after you log out and starts when the machine starts."
        else
          say "            It stops when you log out, and starts again when you log in: 'loginctl enable-linger' was"
          say "            refused. To keep it running, ask an administrator to run: sudo loginctl enable-linger $(id -un)"
        fi
      fi
      ;;
    *)
      say "  Running:  in the background ($NO_SYSTEMD_REASON). Log: $LOG_FILE"
      say "            $(bold "It does not start again after a reboot"): run $BACKGROUND_SCRIPT then."
      ;;
  esac
  check_dependencies
  wait_for_code
  [ "$SERVICE_KIND" != launchd ] || mac_restart_note
}

do_uninstall() {
  purge="$1"
  if [ "$OS" = Darwin ]; then
    # Stopped wherever it is loaded (with or without its file), then its file is removed: nothing starts it again.
    if has launchctl; then stop_launchd; fi
    if launchd_loaded; then die "the inbox's service is still running ($DOMAIN/$LAUNCHD_LABEL): nothing was removed. Try again, or stop it: launchctl bootout $DOMAIN/$LAUNCHD_LABEL"; fi
    rm -f "$UNIT_FILE"
  elif [ -f "$UNIT_FILE" ]; then
    has_systemd || die "cannot reach systemd to stop the inbox's service (su or sudo -u?). Run this from your own login (ssh or a desktop session)."
    sctl disable --now "$SERVICE.service" >/dev/null 2>&1 || true
    rm -f "$UNIT_FILE"
    sctl daemon-reload || true
    sctl reset-failed "$SERVICE.service" >/dev/null 2>&1 || true
  fi
  stop_background
  for p in $PROGRAMS; do
    if [ -L "$BINDIR/$p" ]; then
      case "$(readlink "$BINDIR/$p")" in "$PREFIX"/*) rm -f "$BINDIR/$p" ;; esac
    fi
  done
  if [ -d "$PREFIX" ]; then
    for f in "$PREFIX"/* "$PREFIX"/.[!.]*; do
      [ -e "$f" ] || [ -L "$f" ] || continue
      [ "$f" = "$DATA" ] && continue
      rm -rf "$f"
    done
  fi
  [ "$MODE" = system ] && rm -f "$LOG_FILE" "$LOG_FILE.1"
  rmdir "$PREFIX" 2>/dev/null || true
  if [ "$purge" = yes ]; then
    rm -rf "$DATA"
    rmdir "$PREFIX" 2>/dev/null || true
    if [ "$MODE" = system ] && id "$SERVICE_USER" >/dev/null 2>&1 && has userdel; then userdel "$SERVICE_USER" 2>/dev/null || true; fi
    say "The Hachi inbox is removed, with its data."
  else
    say "The Hachi inbox is removed. Its data is kept in $DATA (the inbox's key and your chat apps' sign-ins):"
    say "installing again picks it up. To delete it too: --uninstall --purge"
  fi
  say "If it was linked to your Hachi account, remove it there too."
}

do_version() {
  say "Hachi inbox installer $INSTALLER_VERSION"
  if [ -f "$PREFIX/current/VERSION" ]; then
    say "Installed: $(cat "$PREFIX/current/VERSION") ($PREFIX)"
  else
    say "Installed: none ($PREFIX)"
  fi
  BASE="${HACHI_DOWNLOAD_BASE:-$DEFAULT_DOWNLOAD_BASE}"
  BASE="${BASE%/}"
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/hachi-inbox.XXXXXX")
  if fetch "$BASE/latest.json" "$tmp/latest.json" 2>/dev/null; then
    say "Newest:    $(sed -n 's/^ *"build": *"\([^"]*\)".*/\1/p' "$tmp/latest.json" | head -1)"
  fi
  rm -rf "$tmp"
}

main() {
  action=install
  purge=no
  for a in "$@"; do
    case "$a" in
      --uninstall) action=uninstall ;;
      --purge) purge=yes ;;
      --version | -V) action=version ;;
      --help | -h) action=help ;;
      *) die "unknown option '$a' (--uninstall, --purge, --version, --help)" ;;
    esac
  done
  [ "$purge" = no ] || [ "$action" = uninstall ] || die "--purge goes with --uninstall"
  case "$action" in
    help) usage ;;
    version)
      setup_paths
      do_version
      ;;
    uninstall)
      setup_paths
      do_uninstall "$purge"
      ;;
    install)
      detect_platform
      setup_paths
      do_install
      ;;
  esac
}

main "$@"
