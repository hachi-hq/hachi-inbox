# The self-hosted inbox outside Docker: the installer (Linux, Mac) and release files

Task #310 (Linux), HAC-239 (Mac). The same three programs as the Docker image (`hosting/image/Dockerfile`): `j-inbox`
(the connector), `hachi-bridged` (the chat bridges, AGPL-3.0) and `hachi-supervise`, built as plain programs, and an
installer that runs them as the image does (with `lottie2webp`, which draws animated stickers), on Linux and on a Mac (Apple silicon, macOS 13 or newer).

- `scripts/release/inbox-binaries.sh [<version>]`: builds the archives (see its header for how).
- `install.sh`: the installer, served at `https://hachi.im/install.sh`. How to use it: `../image/SELF-HOST.md`.
- Its tests: `connector/test/inbox-install-sh.test.ts` (both systems, with stand-ins for the Mac's commands, so they
  run on a Linux CI machine too).

## A release

```sh
. /path/to/env.sh && bun install                 # Bun, at the repository's root
scripts/release/inbox-binaries.sh 0.2.3          # on an Apple Silicon Mac; Docker (Colima) running; zig on PATH for the Linux programs
```

It writes:

```
dist/latest.json                                       the newest version, and each target's archive and sha256
dist/0.2.3/hachi-inbox-0.2.3-linux-x64.tar.gz          j-inbox, hachi-bridged, hachi-supervise, lottie2webp, VERSION,
dist/0.2.3/hachi-inbox-0.2.3-linux-arm64.tar.gz        README.txt, LICENSE*/NOTICE*, licenses/, THIRD_PARTY_NOTICES.md
dist/0.2.3/hachi-inbox-0.2.3-darwin-arm64.tar.gz       (the Mac's: Apple silicon, macOS 13 or newer)
dist/0.2.3/SHA256SUMS
```

All three by default, because the installer downloads the one for its machine: a release without one of them breaks
the command there (`publish-downloads.sh` refuses such a release). The Mac's programs are built on an Apple Silicon
Mac only, so a release is made on one; `TARGETS="linux-x64 linux-arm64"` builds a part, for a try.

The Mac app (`hosting/mac/build.sh`) does not use the Mac archive: it builds its own programs into the app, and is
downloaded as a DMG from `https://hachi.im/download/mac` (`hosting/mac/README.md`).

**The Mac programs' signature.** Apple silicon runs only signed programs, and Gatekeeper asks for a Developer ID and
notarization only of files marked as downloaded (the quarantine mark a browser sets). So:

- Go's linker and `bun build --compile` sign what they build ad hoc (no identity; `codesign -dv` says
  `flags=0x20002(adhoc,linker-signed)`). `inbox-binaries.sh` checks each Mac program (`codesign --verify --strict`,
  arm64, built for macOS 13) and signs one that has no signature.
- A signature is inside the program's file, so it comes through the archive unchanged.
- `curl` and `tar` set no quarantine mark, so the programs run as they are, with no Developer ID. The installer still
  takes a mark off if something else set one, checks each signature and signs ad hoc again a program that does not
  verify, then runs `--version` of the programs before it changes anything.
- The archive is not for double-clicking: opened from a browser's download, Gatekeeper refuses the programs. People
  who want that use the Mac app, which is signed with a Developer ID and notarized.

`latest.json` (one target per line: the installer reads it with `sed`, as a bare Linux has no JSON tool):

```json
{
  "version": "0.2.3",
  "build": "0.2.3+1a2b3c4",
  "files": {
    "linux-x64": {"url": "0.2.3/hachi-inbox-0.2.3-linux-x64.tar.gz", "sha256": "...", "glibc": "2.34"},
    "linux-arm64": {"url": "0.2.3/hachi-inbox-0.2.3-linux-arm64.tar.gz", "sha256": "...", "glibc": "2.34"},
    "darwin-arm64": {"url": "0.2.3/hachi-inbox-0.2.3-darwin-arm64.tar.gz", "sha256": "..."}
  }
}
```

`url` is relative to the download base. `glibc`: the newest glibc the programs need (the installer refuses an older
Linux with a clear message). The programs say `0.2.3+<commit>` (`j-inbox --version`), as the image does.

## Where the files go

The download base is `https://hachi.im/download` (the installer's `HACHI_DOWNLOAD_BASE`). The files are GitHub release
files of hachi-hq/hachi-inbox (one release a version, tag `v<version>`, next to that version's source), uploaded with
`scripts/release/publish-downloads.sh` (dry run by default; `--apply` uploads into a draft release, `--publish` makes it
the latest). hachi.im (the `hachi-site` Worker, repository hachi-hq/hachi-site, `src/downloads.js`) keeps the
addresses and forwards each to GitHub, so people never see GitHub's:

| File | URL | Forwards to |
|---|---|---|
| `hosting/install/install.sh` | `https://hachi.im/install.sh` | the latest release's `install.sh` |
| `dist/latest.json` | `https://hachi.im/download/latest.json` | the latest release's `latest.json` |
| `dist/<version>/*` (3 archives, `SHA256SUMS`) | `https://hachi.im/download/<version>/...` | release `v<version>`'s files |

Every older release stays: `HACHI_INBOX_VERSION=<version>` installs one again (on a Mac: 0.3.5 or newer, the first
with a Mac archive). The installer follows the forwards (`curl -L`; wget does by itself). hachi-site forwards any
file name under `/download/<version>/`, so the Mac archive needed no change there.

hachi.im answers `/install.sh`, `/download/latest.json`, `/download/mac` and the Mac app's update feed from the
**latest** release's files. So every release has all of them: with a new Mac app, `--mac <dmg>`; with none,
`--keep-mac` copies the latest release's `mac-latest.json` and `appcast.xml` into the new one (the DMG stays in its
own release, and its address goes on answering). `publish-downloads.sh` does not publish a release that lacks one.

## What the installer does on a Mac

`install.sh`'s header and comments say why; in short:

| | |
|---|---|
| Machine | Apple silicon and macOS 13 or newer. An Intel Mac and an older macOS are refused, with where to go instead (Linux, or Hachi's cloud inbox). Never as root (`sudo`): the agent is one user's. |
| Programs | `~/.local/share/hachi-inbox/versions/<version>`, `current` pointing at it, links in `~/.local/bin`: as a normal user's on Linux. |
| Data | `~/.local/share/hachi-inbox/data` (the container's `/data`). |
| Service | a launchd agent of the user, `im.hachi.inbox.service` (`~/Library/LaunchAgents/im.hachi.inbox.service.plist`): `RunAtLoad`, `KeepAlive`, the container's environment, `HACHI_INSTALL_KIND=mac-cli`. |
| Log | `~/.local/share/hachi-inbox/inbox.log` (0600; at a start over 10 MB it moves to `inbox.log.1`). |
| Sleep | the start script runs `caffeinate -s` for the inbox's process: on power, the Mac does not go to sleep while the inbox runs; the display may. |
| Name | the start script reads the Mac's name (`scutil --get ComputerName`; on Linux, `uname -n`) at each start and gives it to the inbox as `HACHI_DEVICE_NAME`: the pair page shows it beside the code, so the owner sees which computer they link. Not written into the service's file: a name has spaces and quotes. |
| Running | "loaded" is not "running": with `KeepAlive`, macOS keeps an agent whose program ends at every start. The installer takes the pid the start script writes (`inbox.pid`) and fails, with the log's last lines, when that process ends or is started again, right after the start or while it waits for the code. |
| Words for an agent | the command is often pasted to an agent on the Mac: every command it prints on a Mac ends (`grep ... \| tail -n 1`, `tail -n 50`, never `tail -f`), and what the owner must know about restarts is printed last, after the code, with "tell them this". |

**Where the agent is loaded.** `launchctl bootstrap gui/<uid>` when the user has a desktop session (logged in at the
screen; this works from an SSH shell too). With none (SSH into a Mac where nobody is logged in), `gui/<uid>` does not
exist: the agent goes into the user's background session, `launchctl bootstrap user/<uid>`, and the installer says
so. It runs from then until the Mac restarts. macOS loads a user's agents only when that user logs in, so **the
inbox does not start with the Mac, and a Mac with no screen needs automatic login** (System Settings > Users & Groups
> Automatically log in as; FileVault must be off) to bring the inbox back after a restart. The installer says so
last, after the code (`mac_restart_note`: whether FileVault is on, and that running the command again starts it too);
with automatic login on it says only that. Starting before any login would take a system daemon
(`/Library/LaunchDaemons`, written with `sudo`), which this installer does not do: it never asks for a password, and
an agent over SSH has none to give. Pages and prompts that send people here must not say "starts with the computer"
for a Mac. When the user later logs in at the
screen, macOS loads the same agent again in the desktop session: the start script lets only one copy run (the second
waits for the first to end), and running the installer again moves it to the desktop session.

**The Hachi Inbox app on the same Mac.** The app (`hosting/mac`) and this install are two separate inboxes: each has
its own programs, data (`~/Library/Application Support/Hachi Inbox` is the app's; the installer only looks at it),
log and port (the installer takes the next free of 23375 to 23384 when the first is taken, as the app does). But an
account has one inbox, the one linked last, and the chat apps' sign-ins are not moved between them. So:

- the app is there and its inbox is linked: a first install stops, says so, and changes nothing. To go on, quit the
  app, turn off its Start at Login and run it with `HACHI_REPLACE_MAC_APP=1`;
- the app is there and not linked, or `HACHI_REPLACE_MAC_APP=1`: it installs, and notes that the app is there too;
- our inbox is installed already: an upgrade, whatever the app does.

Dev: the Linux installer and archives are the same for both clouds (the cloud is chosen when it runs:
`curl -fsSL https://hachi.im/install.sh | HACHI_CLOUD_URL=https://dev.hachi.im sh`). To try archives that are not
released, upload them to the dev bucket (`publish-downloads.sh --dev --linux`; the Mac's archive goes with them) and run the checkout's installer with
`HACHI_DOWNLOAD_BASE=https://dev.hachi.im/download`. `https://dev.hachi.im/download/mac` (a DMG with the dev cloud
built in) is served by the dev cloud Worker (`cloud/src/downloads.ts`, bucket `hachi-downloads-dev`, dev config only).
The whole release order: `scripts/release/README.md`.
