# Run your inbox yourself

Your Hachi inbox is one container: the same image Hachi runs for its cloud inboxes (`README.md` here), on your own
machine instead. It keeps your chats and their sign-ins on your machine, and links to your Hachi account, on any plan.
Hachi's "Run It Yourself" page (`/self-host`) walks through it.

There are three ways to run it: the Mac app (`hosting/mac`, Apple Silicon, macOS 13 or later), the Linux installer
([Linux without Docker](#linux-without-docker) below) and this Docker image. All three run the same programs.

## Where the code shows

To link the inbox to your Hachi account, you type a code it shows on Hachi's pair page (`/pair`). Where you find it:

- **Mac app**: in the app's window (open Hachi Inbox from the menu bar; the dev build is Hachi Inbox Dev). Its menu
  has Copy Code too.
- **Linux installer**: the install command prints it when it finishes. Later codes are in the inbox's log: the
  installer prints the command for it (`journalctl --user -u hachi-inbox -f` for a normal user,
  `journalctl -u hachi-inbox -f` when installed with sudo, or the log file without systemd).
- **Docker**: in the container's log, `docker logs -f hachi-inbox`.

Each code works for 10 minutes; until you confirm one, the inbox shows a new one.

## Build the image

The image is not published yet. It will be at `ghcr.io/hachi-hq/hachi-inbox` once the source repository is public; until
then, build it from this repository's root (Docker with BuildKit) under that name:

```sh
docker build -f hosting/image/Dockerfile -t ghcr.io/hachi-hq/hachi-inbox:latest --build-arg CONNECTOR_VERSION=0.3.0+$(git rev-parse --short=7 HEAD) .
```

`CONNECTOR_VERSION` is the version the inbox says (`docker exec hachi-inbox j-inbox --version`); without it, it says
the package's version with `-dev`. Telegram is off in a self-hosted inbox, and Hachi does not offer it there: it needs
Hachi's own app key, a build secret (`--secret id=telegram_api_hash,src=<file>`) only Hachi's cloud image is built with.
The other chat apps work.

## Run it

```sh
docker run -d --name hachi-inbox --restart unless-stopped -v hachi-inbox:/data -e HACHI_CLOUD_URL=https://app.hachi.im ghcr.io/hachi-hq/hachi-inbox:latest
docker logs -f hachi-inbox
```

- `-v hachi-inbox:/data`: a named volume with everything the inbox keeps (below). A directory of your own works too
  (`-v /path:/data`) if user 10001, which the inbox runs as, may write to it.
- `HACHI_CLOUD_URL`: the Hachi it links to (`https://app.hachi.im` when left out; `https://dev.hachi.im` for the dev
  instance).
- No ports: nothing connects to the container. It connects out, to Hachi and to your chat apps.

On its first start it makes its data key and asks to be linked, one line in its log:

```
[connector] 2026-12-01T22:40:00.000Z Open https://app.hachi.im/pair and enter the code BCDF-GHJK to link this inbox to your Hachi account (the code works for 10 minutes).
```

(The Mac app shows this code in its window, and the Linux installer prints it when it finishes: [Where the code
shows](#where-the-code-shows).) Open the page, sign in to Hachi, type the code and confirm. Type only a code your own
inbox shows: one someone sends you would link their machine to your account. Until you confirm, it shows a new code
every 10 minutes. Once linked it starts reading your chats, and connecting chat apps is done in Hachi (Settings >
Chats), as for a cloud inbox.

An account has one inbox: linking this one replaces the one it had (your cloud inbox stops being used; its data is
kept). Removed in Hachi, or replaced by another (starting the cloud inbox again), it says so in its log and asks for a
new code.

## Back it up

Everything is in the volume, `/data`:

- `/data/data-key`: the key (32 random bytes) that seals the inbox's secrets. Without it nothing in
  `/data/connector/secrets.enc` opens: the inbox's link to Hachi, the chat apps' and Gmail's sign-ins. Keep it as you
  would a password; anyone with it and the volume can read them.
- `/data/connector`: the link to Hachi, Gmail, the inbox's own copy of your recent chats (sealed).
- `/data/bridged`: the chat apps (WhatsApp, Instagram, LinkedIn, Messenger, X): their sign-ins and messages.

Back up the whole volume, key included, with the container stopped:

```sh
docker stop hachi-inbox && docker run --rm -v hachi-inbox:/data -v "$PWD":/backup debian:13-slim tar czf /backup/hachi-inbox.tgz -C /data . && docker start hachi-inbox
```

A volume with `secrets.enc` but no `data-key` does not start (its log says so): put the key back, or delete
`/data/connector/secrets.enc` to link it again from the start (the chat apps in `/data/bridged` stay signed in).

## Update it

Docker: pull the new image and run the container again on the same volume (nothing to link again):

```sh
docker pull ghcr.io/hachi-hq/hachi-inbox:latest && docker rm -f hachi-inbox && docker run -d --name hachi-inbox --restart unless-stopped -v hachi-inbox:/data -e HACHI_CLOUD_URL=https://app.hachi.im ghcr.io/hachi-hq/hachi-inbox:latest
```

The Mac app updates itself (Sparkle; Check for Updates… in its menu updates it now). On Linux, run the install command
again ([below](#linux-without-docker)). When the inbox is older than Hachi supports, Hachi shows "Update your inbox" on
its pages, and the inbox's log says how to update it for the way it was installed (`HACHI_INSTALL_KIND`, set by the
image, the installer and the Mac app).

## Linux without Docker

The same programs, installed by one command (64-bit Intel/AMD or ARM, glibc 2.34 or newer: Ubuntu 22.04, Debian 12,
Fedora 35, RHEL 9 or newer):

```sh
curl -fsSL https://hachi.im/install.sh | sh
```

It downloads the newest version from `https://hachi.im/download` (checking its sha256), starts the inbox as a service
and prints the code to link it when it finishes (later codes are in the service's log, as the container's are). `HACHI_CLOUD_URL` picks the Hachi it links to:
`curl -fsSL https://hachi.im/install.sh | HACHI_CLOUD_URL=https://dev.hachi.im sh`.

- As a normal user: programs in `~/.local/share/hachi-inbox` (links in `~/.local/bin`), data in
  `~/.local/share/hachi-inbox/data`, a systemd user service (`systemctl --user status hachi-inbox`, log:
  `journalctl --user -u hachi-inbox -f`). It runs `loginctl enable-linger` so the inbox keeps running after you log out
  and starts with the machine; where that is refused it says so (an administrator can run
  `sudo loginctl enable-linger <you>`).
- As root (`curl -fsSL https://hachi.im/install.sh | sudo sh`): programs in `/opt/hachi-inbox` (links in
  `/usr/local/bin`), data in `/var/lib/hachi-inbox`, a system service `hachi-inbox` run as the user `hachi-inbox`.
- Without systemd: it starts the inbox in the background with a log file, and it does not start again after a reboot
  (the installer prints the command that starts it).

The data directory is the container's `/data`, with the same files (back it up the same way, the inbox stopped).
ffmpeg is not installed for you: the installer says when it is missing and prints the command for your distribution
(the bridges convert voice notes, GIFs and videos with it; everything else works without it). One inbox per machine.

Run the same command again to update (the data stays). Remove it with
`curl -fsSL https://hachi.im/install.sh | sh -s -- --uninstall` (the data stays; add `--purge` to delete it too).
