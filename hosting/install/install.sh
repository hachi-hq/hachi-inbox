#!/bin/sh
# Hachi inbox for Linux: installs it, runs it as a service and shows the code that links it to your Hachi account.
#
#   curl -fsSL https://hachi.im/install.sh | sh                       install, or upgrade in place (data kept)
#   curl -fsSL https://hachi.im/install.sh | sh -s -- --uninstall     remove it, keep its data
#   curl -fsSL https://hachi.im/install.sh | sh -s -- --uninstall --purge   remove it and its data
#   curl -fsSL https://hachi.im/install.sh | sh -s -- --version       what is installed, what is newest
#
# As a normal user: programs in ~/.local/share/hachi-inbox, links in ~/.local/bin, data in ~/.local/share/hachi-inbox/data,
# a systemd user service. As root: programs in /opt/hachi-inbox, links in /usr/local/bin, data in /var/lib/hachi-inbox,
# a system service run as the user hachi-inbox. With no systemd: started in the background, with a log file.
#
# It runs the inbox as the Docker image does (hosting/image/Dockerfile: the same programs, `j-inbox hosted run`, the
# same environment), with the data directory in place of the container's /data.
#
#   HACHI_CLOUD_URL       the Hachi it links to (default https://app.hachi.im; https://dev.hachi.im for dev)
#   HACHI_DOWNLOAD_BASE   where latest.json and the archives are (default https://hachi.im/download)
#   HACHI_INBOX_VERSION   install this version instead of the newest (e.g. to go back one)
#
# Everything is in functions and the last line calls main: a download cut short runs nothing.
set -eu

INSTALLER_VERSION=1
DEFAULT_DOWNLOAD_BASE=https://hachi.im/download
DEFAULT_CLOUD_URL=https://app.hachi.im
MAC_DOWNLOAD_URL=https://hachi.im/download/mac
SERVICE=hachi-inbox
SERVICE_USER=hachi-inbox
PROGRAMS="j-inbox hachi-bridged hachi-supervise"
# The image's networks (Dockerfile ENV) without Telegram: it is off for self-hosted inboxes (these programs carry no
# Telegram app key), so it is not started at all, even where a key is set.
NETWORKS=whatsapp,instagram,linkedin,messenger,twitter
PAIR_WAIT_SECONDS=120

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
  say "Hachi inbox installer for Linux"
  say ""
  say "  curl -fsSL https://hachi.im/install.sh | sh                  install or upgrade (keeps data)"
  say "  ... | sh -s -- --uninstall [--purge]                         remove it (--purge: its data too)"
  say "  ... | sh -s -- --version                                     installed and newest versions"
  say ""
  say "  HACHI_CLOUD_URL (default $DEFAULT_CLOUD_URL), HACHI_DOWNLOAD_BASE (default $DEFAULT_DOWNLOAD_BASE),"
  say "  HACHI_INBOX_VERSION (a version to install instead of the newest)"
}

# ---------- where things go ----------

setup_paths() {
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
  START_SCRIPT="$PREFIX/hachi-inbox-start"
  BACKGROUND_SCRIPT="$PREFIX/start-in-background"
  PID_FILE="$PREFIX/inbox.pid"
  # These go into a unit file and a shell script unquoted by systemd's rules: keep them plain.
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
      say "On a Mac, the Hachi inbox is an app: download it from $MAC_DOWNLOAD_URL"
      exit 0
      ;;
    *) die "this installer is for Linux (this is $os). On a Mac: $MAC_DOWNLOAD_URL" ;;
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
  say "HACHI_INSTALL_KIND=linux"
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
  say "PATH=$PREFIX/current:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
}

write_start_script() {
  cat >"$START_SCRIPT.tmp" <<EOF
#!/bin/sh
# Starts the Hachi inbox in the foreground, as the container's entrypoint does (written by the installer; replaced at
# each install). It is given the environment by the service ($UNIT_FILE) or by start-in-background.
set -eu
umask 077
# The container makes these under /data at its start; here, under the data directory.
mkdir -p "\$HOME" "\$TMPDIR" "\$XDG_CONFIG_HOME" "\$XDG_CACHE_HOME" "\$XDG_DATA_HOME" "\$XDG_STATE_HOME"
cd "$DATA"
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

# ---------- after the start: the code ----------

log_command() {
  case "$SERVICE_KIND" in
    systemd) if [ "$MODE" = system ]; then say "journalctl -u $SERVICE -f"; else say "journalctl --user -u $SERVICE -f"; fi ;;
    *) say "tail -f $LOG_FILE" ;;
  esac
}

restart_command() {
  case "${SERVICE_KIND:-}" in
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
      say "The code works for 10 minutes. After that the inbox shows a new one in its log: $(log_command)"
      say "Type only a code from your own inbox: one that someone sends you would link their inbox to your account."
      return 0
    fi
    if is_linked; then
      say "This inbox is linked to your Hachi account."
      return 0
    fi
    if ! service_alive; then
      recent_log | tail -n 20 >&2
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
  say "It keeps asking by itself. The code shows in its log: $(log_command)"
  # Without a persistent journal, systemd keeps no journal of a user's own: then only root reads the service's lines.
  if [ "$SERVICE_KIND" = systemd ] && [ "$MODE" = user ] && [ -z "$(recent_log)" ]; then
    say "If that shows nothing (no journal kept for users here): sudo journalctl _SYSTEMD_USER_UNIT=$SERVICE.service -f"
  fi
}

# ---------- commands ----------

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

  for c in tar gzip uname sed grep mkdir ln mv rm id; do has "$c" || die "$c is not installed"; done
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
  if has_systemd; then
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
}

do_uninstall() {
  purge="$1"
  if [ -f "$UNIT_FILE" ]; then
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
