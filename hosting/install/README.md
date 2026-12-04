# The self-hosted inbox outside Docker: Linux installer and release files

Task #310. The same three programs as the Docker image (`hosting/image/Dockerfile`): `j-inbox` (the connector),
`hachi-bridged` (the chat bridges, AGPL-3.0) and `hachi-supervise`, built as plain programs, and a Linux installer
that runs them as the image does.

- `scripts/release/inbox-binaries.sh [<version>]`: builds the archives (see its header for how).
- `install.sh`: the Linux installer, served at `https://hachi.im/install.sh`. How to use it: `../image/SELF-HOST.md`.

## A release

```sh
. /path/to/env.sh && bun install                 # Bun, at the repository's root
scripts/release/inbox-binaries.sh 0.2.3          # Docker (Colima) running; zig on PATH for the Linux Go programs
```

It writes:

```
dist/latest.json                                       the newest version, and each target's archive and sha256
dist/0.2.3/hachi-inbox-0.2.3-linux-x64.tar.gz          j-inbox, hachi-bridged, hachi-supervise, VERSION,
dist/0.2.3/hachi-inbox-0.2.3-linux-arm64.tar.gz        README.txt, LICENSE*/NOTICE*, licenses/, THIRD_PARTY_NOTICES.md
dist/0.2.3/SHA256SUMS
```

There is no Mac archive: the Mac app (`hosting/mac/build.sh`) builds its own programs into the app, and is
downloaded as a DMG from `https://hachi.im/download/mac` (`hosting/mac/README.md`). `TARGETS=darwin-arm64` still
builds a plain Mac archive on an Apple Silicon Mac, but nothing downloads it.

`latest.json` (one target per line: the installer reads it with `sed`, as a bare Linux has no JSON tool):

```json
{
  "version": "0.2.3",
  "build": "0.2.3+1a2b3c4",
  "files": {
    "linux-x64": {"url": "0.2.3/hachi-inbox-0.2.3-linux-x64.tar.gz", "sha256": "...", "glibc": "2.34"},
    ...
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
| `dist/<version>/*` (2 archives, `SHA256SUMS`) | `https://hachi.im/download/<version>/...` | release `v<version>`'s files |

Every older release stays: `HACHI_INBOX_VERSION=<version>` installs one again. The installer follows the forwards
(`curl -L`; wget does by itself).

Dev: the Linux installer and archives are the same for both clouds (the cloud is chosen when it runs:
`curl -fsSL https://hachi.im/install.sh | HACHI_CLOUD_URL=https://dev.hachi.im sh`). To try archives that are not
released, upload them to the dev bucket (`publish-downloads.sh --dev --linux`) and run the checkout's installer with
`HACHI_DOWNLOAD_BASE=https://dev.hachi.im/download`. `https://dev.hachi.im/download/mac` (a DMG with the dev cloud
built in) is served by the dev cloud Worker (`cloud/src/downloads.ts`, bucket `hachi-downloads-dev`, dev config only).
The whole release order: `scripts/release/README.md`.
