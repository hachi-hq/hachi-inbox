# Hachi inbox connector

The connector is the part of the Hachi inbox that links it to your Hachi account. It runs next to hachi-bridged (the
chat apps, `../bridged/`) and:

- keeps a secure connection to Hachi (`HACHI_CLOUD_URL`, by default https://app.hachi.im) and answers only the
  actions listed in the protocol's catalogue (`../protocol/src/actions.ts`); anything else is refused;
- reads and writes your chats through hachi-bridged's local HTTP API, and your Gmail directly from Gmail's API;
- keeps the inbox's own copy of your recent chats, sealed with the inbox's data key;
- signs the inbox in to Hachi with a pairing code you type on https://app.hachi.im/pair.

Its logs and audit records carry metadata only (which action, when, whether it worked), never message text. Tokens
are never written to config files, logs or command lines.

## In the container

The container image (`../hosting/image/Dockerfile`) starts `j-inbox hosted run`. That command:

1. makes the inbox's data key on the first start (`/data/data-key`, 32 random bytes) and opens the sealed secrets
   with it (`/data/connector/secrets.enc`);
2. starts hachi-bridged and the connector (`j-inbox run`), and starts each again if it stops;
3. until the inbox is linked, writes a line like this to the log every 10 minutes, with a new code:

   ```
   Open https://app.hachi.im/pair and enter the code BCDF-GHJK to link this inbox to your Hachi account (the code works for 10 minutes).
   ```

How to run it, back it up and update it: `../hosting/image/SELF-HOST.md`.

The settings it reads from the environment:

| Variable | What it does |
|---|---|
| `HACHI_CLOUD_URL` | the Hachi it links to (default `https://app.hachi.im`) |
| `J_INBOX_HOSTED` | `1` in the container: the container mode (`j-inbox hosted ...`) |
| `HACHI_ENGINE` | `bridged`: the chat apps come from hachi-bridged |
| `HACHI_BRIDGED_NETWORKS` | the chat apps hachi-bridged runs (Telegram needs an app key this repository does not have, so it stays off) |

## Build

Bun 1.4 and this folder with `../protocol` beside it. The connector imports `@j-inbox/protocol` (the shapes it and
Hachi exchange, with their validators), whose one dependency is `marked`:

```sh
mkdir -p node_modules/@j-inbox && ln -s ../../protocol node_modules/@j-inbox/protocol    # at the repository's root
(cd protocol && bun install --production --no-save)
bun build --compile --target=bun-linux-x64 connector/src/cli.ts --outfile j-inbox      # or bun-linux-arm64, bun-darwin-arm64
./j-inbox --version
```

`--define 'HACHI_CONNECTOR_VERSION="1.2.3"'` sets the version it reports; without it, it reports the package's
version with `-dev`. The Dockerfile's `connector` stage does exactly these steps.

## Layout

| Path | What it is |
|---|---|
| `src/cli.ts` | the `j-inbox` command and its subcommands (`src/commands/`) |
| `src/hosted/` | the container mode: the process supervisor, the data key and sealed secrets, linking a self-hosted inbox |
| `src/cloud-link.ts`, `src/dispatcher.ts`, `src/actions.ts` | the connection to Hachi, and the catalogue's actions |
| `src/bridged.ts`, `src/beeper-*.ts` | the chat apps' local API (hachi-bridged speaks the same API as Beeper Desktop) |
| `src/gmail/` | Gmail |
| `src/inbox/` | the inbox's own copy of your chats |

## Licence

Functional Source License 1.1, Apache 2.0 Future License (FSL-1.1-ALv2): `LICENSE`. Source available, not open
source: any use but a Competing Use is allowed, and each version becomes available under the Apache License 2.0 two
years after it is published. See `../LICENSE.md`.
