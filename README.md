# Hachi inbox

Hachi brings your email and chat apps into one inbox. The inbox itself, the part that signs in to your chat apps and
Gmail and keeps your messages, is one container. Hachi runs one for each cloud account; you can also run it on your
own machine and link it to your Hachi account. This repository is the source of that container, version 0.3.10.

| Path | What it is |
|---|---|
| `connector/` | the inbox's connector (TypeScript, Bun): links the inbox to Hachi, Gmail and the chat apps, and runs only the actions in the protocol's catalogue |
| `protocol/` | the shapes the connector and Hachi exchange, with their validators |
| `bridged/` | hachi-bridged (Go): the mautrix bridges (WhatsApp, Instagram, Messenger, LinkedIn, X; Telegram only with an app key this repository does not have) in one process, with local storage and an HTTP API for the connector |
| `hosting/image/` | the container image's `Dockerfile`, and `SELF-HOST.md`: how to run it yourself |
| `hosting/install/` | the installer for Linux and for a Mac (`curl -fsSL https://hachi.im/install.sh \| sh`) |
| `hosting/mac/` | the Mac app (menu bar) that runs the inbox on a Mac with Apple silicon |

## Build and run

Docker with BuildKit, from this folder:

```sh
docker build -f hosting/image/Dockerfile -t ghcr.io/hachi-hq/hachi-inbox:latest --build-arg CONNECTOR_VERSION=0.3.10 .
docker run -d --name hachi-inbox --restart unless-stopped -v hachi-inbox:/data ghcr.io/hachi-hq/hachi-inbox:latest
docker logs -f hachi-inbox    # shows the page and the code that link it to your Hachi account
```

Linking, backups and updates: [hosting/image/SELF-HOST.md](hosting/image/SELF-HOST.md).

Without Docker: hachi-bridged needs Go 1.26 and a C compiler (`cd bridged && go build ./cmd/hachi-bridged`); the
connector needs Bun 1.4 (the Dockerfile's `connector` stage has the exact steps).
The Mac app (Apple silicon, Xcode, Bun and Go): `(cd protocol && bun install --production)`, then
`hosting/mac/build.sh` ([hosting/mac/README.md](hosting/mac/README.md)).

## Licences

- `connector/`, `protocol/`, `hosting/` and the top-level files: Functional Source License 1.1, Apache 2.0 Future
  License (FSL-1.1-ALv2). Source available, not open source: any use but a Competing Use is allowed, and each version
  becomes Apache-2.0 two years after it is published.
- `bridged/`: AGPL-3.0, because it is built on the mautrix bridges (AGPL-3.0). Its upstream modules and versions:
  `bridged/NOTICE.md`.

[LICENSE.md](LICENSE.md) says which folder is under which licence; each folder's licence file is the authoritative
text.

The programs include third-party software (the Bun runtime, npm packages, Go modules) under its own licences:
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) lists each part with its version and licence text.

## Contributions and security

This repository is a release mirror. Development happens in a private repository, and each release is published here
as one snapshot commit. We do not accept pull requests; issues are welcome ([CONTRIBUTING.md](CONTRIBUTING.md)).
Please report security problems privately ([SECURITY.md](SECURITY.md)).
