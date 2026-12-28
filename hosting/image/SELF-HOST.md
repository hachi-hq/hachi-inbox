# Run your inbox yourself

Your Hachi inbox is one container: the same image Hachi runs for its cloud inboxes (`README.md` here), on your own
machine instead. It keeps your chats and their sign-ins on your machine, and links to your Hachi account, on any plan.
Hachi's "Run It Yourself" page (`/self-host`) walks through it.

There are three ways to run it: the installer, one command for Linux and for a Mac ([One command: Linux or a
Mac](#one-command-linux-or-a-mac) below), the Mac app (`hosting/mac`, Apple Silicon, macOS 13 or later) and this
Docker image. All three run the same programs.

Run it on a computer that is always on (a Mac mini, a server): the inbox is offline while its computer sleeps or is
off, and so are the agents that read it. The command is made to be given to an agent on that computer too: it asks
nothing, and it ends by printing the code.

## Where the code shows

To link the inbox to your Hachi account, you type a code it shows on Hachi's pair page (`/pair`). Where you find it:

- **Mac app**: in the app's window (open Hachi Inbox from the menu bar; the dev build is Hachi Inbox Dev). Its menu
  has Copy Code too.
- **The installer** (Linux, or a Mac): the install command prints it when it finishes. Later codes are in the inbox's
  log: the installer prints the command for it (Linux: `journalctl --user -u hachi-inbox -f` for a normal user,
  `journalctl -u hachi-inbox -f` when installed with sudo, or the log file without systemd; a Mac:
  `grep 'enter the code' ~/.local/share/hachi-inbox/inbox.log | tail -n 1`).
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

(The Mac app shows this code in its window, and the installer prints it when it finishes: [Where the code
shows](#where-the-code-shows).) Open the page, sign in to Hachi, type the code and confirm. The page names the inbox
you are about to link: installed with the install command, by its computer's name (a Mac's name in System Settings >
General > Sharing; on Linux, its hostname), otherwise "Self-hosted inbox" (`docker run -e HACHI_DEVICE_NAME="My
server"` gives a container a name of yours). Type only a code your own
inbox shows: one someone sends you would link their machine to your account. Until you confirm, it shows a new code
every 10 minutes. Once linked it starts reading your chats, and connecting chat apps is done in Hachi (Settings >
Chats), as for a cloud inbox.

An account has one inbox: linking this one replaces the one it had (your cloud inbox stops being used; its data is
kept). Removed in Hachi, or replaced by another (starting the cloud inbox again), it says so in its log and asks for a
new code.

## Where Google is blocked

The inbox reaches Gmail itself (gmail.googleapis.com), from the machine it runs on, and the chat apps the same way. On a
network that blocks them (mainland China, some offices), adding Gmail ends with "Your inbox could not reach Google"
(HAC-170), although the Google sign-in in your browser worked. Give the inbox your proxy:

- Docker: `docker run ... -e HTTPS_PROXY=http://<proxy> ...` (a proxy on the same computer is
  `http://host.docker.internal:<port>` from inside the container on a Mac or Windows).
- The install command (Linux or a Mac): run it again with the proxy set, and the service keeps it:
  `curl -fsSL https://hachi.im/install.sh | HTTPS_PROXY=http://127.0.0.1:7890 sh`. Running it again without the
  proxy removes it. `HTTP_PROXY`, `ALL_PROXY` and `NO_PROXY` (or lower case) are kept the same way. The inbox does not
  read `ALL_PROXY` itself: an `http://` one given alone is also set as `HTTPS_PROXY` and `HTTP_PROXY`; a `socks5://` one
  is not relied on, so give `HTTPS_PROXY=http://...` too.

The address may hold a user and password (`http://user:password@host:port`); the installer never prints it, but it
is in the service's file (the launchd plist or the systemd unit), readable by you.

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

The Mac app updates itself (Sparkle; Check for Updates… in its menu updates it now). Installed with the install
command (Linux, or a Mac), run the command again ([below](#one-command-linux-or-a-mac)). When the inbox is older than
Hachi supports, Hachi shows "Update your inbox" on its pages, and the inbox's log says how to update it for the way it
was installed (`HACHI_INSTALL_KIND`, set by the image, the installer and the Mac app).

## One command: Linux or a Mac

The same programs, installed by one command, on:

- **Linux**: 64-bit Intel/AMD or ARM, glibc 2.34 or newer (Ubuntu 22.04, Debian 12, Fedora 35, RHEL 9 or newer);
- **a Mac**: Apple silicon (M1 or newer) and macOS 13 or newer. An Intel Mac cannot run it: use a Linux computer, or
  Hachi's cloud inbox.

```sh
curl -fsSL https://hachi.im/install.sh | sh
```

It downloads the newest version from `https://hachi.im/download` (checking its sha256), starts the inbox as a service
and prints the code to link it when it finishes (later codes are in the service's log, as the container's are). `HACHI_CLOUD_URL` picks the Hachi it links to:
`curl -fsSL https://hachi.im/install.sh | HACHI_CLOUD_URL=https://dev.hachi.im sh`.

Run the same command again to update (the data stays). Remove it with
`curl -fsSL https://hachi.im/install.sh | sh -s -- --uninstall` (the data stays; add `--purge` to delete it too).
`... | sh -s -- --version` says what is installed and what is newest.

### On Linux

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
(the bridges convert voice notes, GIFs and videos with it; everything else works without it). It does the same for
`heif-convert`, which makes iPhone photos (HEIC) JPEGs for Instagram. One inbox per machine.

### On a Mac

Run it as yourself, in Terminal or over SSH, never with `sudo`. It asks for no password.

- Programs in `~/.local/share/hachi-inbox` (links in `~/.local/bin`), data in `~/.local/share/hachi-inbox/data`, the
  log in `~/.local/share/hachi-inbox/inbox.log` (`tail -f` it; the installer prints the path, and commands that end,
  for an agent that runs it for you).
- The service is a launchd agent of your user, `im.hachi.inbox.service`
  (`~/Library/LaunchAgents/im.hachi.inbox.service.plist`). It keeps running when the terminal or the SSH session
  closes, macOS starts it again if it stops, and it starts when you log in. macOS may show "Background Items Added"
  once. Restart it with `launchctl kickstart -k gui/$(id -u)/im.hachi.inbox.service`; installed over SSH with nobody
  logged in at the screen (below), it is `user/$(id -u)/im.hachi.inbox.service` instead. The installer prints the one
  that is right, and `launchctl print gui/$(id -u)/im.hachi.inbox.service` answers only where it is loaded.
- **It does not start with the Mac. After a restart it starts when you log in**, not before: macOS runs a user's
  agents only for a user who is logged in, and until then the inbox is offline. The installer says this last, after
  the code. What brings it back:
  - by itself: automatic login (System Settings > Users & Groups > Automatically log in as), and for a Mac with no
    screen or keyboard (a Mac mini in a cupboard) also System Settings > Energy > Start up automatically after a
    power failure. The installer says whether automatic login is on;
  - with FileVault on, a Mac cannot log in by itself (automatic login needs FileVault off): log in once after every
    restart, at the screen or with Screen Sharing;
  - or run the install command again, which also works over SSH with nobody logged in (next point).
- **Over SSH** it works both ways. When you are also logged in at the Mac's screen (or it logged in automatically),
  the service goes into that desktop session, as from Terminal. When nobody is logged in at the screen, it goes into
  your background session instead (`user/<uid>` in place of `gui/<uid>`): it runs at once and keeps running after SSH
  closes, until the Mac restarts; the installer says so.
- **When it does not start.** The installer checks that the inbox's own process is running, not only that macOS took
  the service: one that ends at every start (macOS starts it again every few seconds) is an error, with the log's
  last lines, and so is one that ends while the installer waits for the code.
- **Sleep.** While the inbox runs and the Mac is on power, the Mac does not go to sleep (the inbox holds it awake,
  as `caffeinate -s` does); the display may sleep or be off, and no screen is needed. A MacBook on battery, or with
  its lid closed, still sleeps: the inbox is offline until it wakes.
- **The Hachi Inbox app on the same Mac** is a separate inbox with its own data; the installer does not touch it. An
  account has one inbox, the one linked last, and the chat apps signed in to one are not signed in to the other.
  So when the app's inbox is linked, the installer stops and says what to do: keep the app (nothing to install), or
  quit it, turn off its Start at Login, and run
  `curl -fsSL https://hachi.im/install.sh | HACHI_REPLACE_MAC_APP=1 sh`, then sign in to your chat apps again.
- The data directory is the container's `/data`, with the same files: back it up the same way, the inbox stopped.
  Stop it where it is loaded: `launchctl bootout gui/$(id -u)/im.hachi.inbox.service`, or, installed over SSH with
  nobody logged in at the screen, `launchctl bootout user/$(id -u)/im.hachi.inbox.service` (the one that is not right
  answers "No such process" and stops nothing: `launchctl print` with the same name must then fail for both before
  you copy). The install command starts it again.
- ffmpeg is Homebrew's when it is there (`brew install ffmpeg`), as for the Mac app.

