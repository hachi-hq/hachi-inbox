# syntax=docker/dockerfile:1
# hachi-runtime: one tenant's container (design/cloud-hosting.md §2). hachi-bridged (bridged/: the mautrix
# bridges in our own process, AGPL-3.0) and the J-Inbox connector (linux-arm64 or linux-x64), run as user
# 10001 on a read-only root file system: everything it writes goes to /data (the tenant's directory) and
# /run/hachi (tmpfs, the data key). HACHI_ENGINE=bridged: the only engine `j-inbox hosted run` starts
# (Beeper Server and the BEEPER=1 build were removed on 2026-11-14).
#
#   docker build -f hosting/image/Dockerfile -t hachi-runtime .                  (from the repo root)
#
# See hosting/image/README.md for the run flags, and SELF-HOST.md for running it on your own machine (task #293).

ARG DEBIAN=debian:13-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2
ARG BUN=oven/bun:1.4.4-slim@sha256:1846adf22496bd711036aae8be147e57bdebbaea2e5264e3e0b5af1db187d9a4
# Bookworm's glibc (2.36) is older than the runtime's (trixie): the binary built here runs there.
ARG GO=golang:1.26-bookworm@sha256:dc40a13b61304647ed7e5d581d246b86413dfc29d63c6d018310feb93cd98fc0

# ---- the connector: one bun --compile binary for the target's architecture ----
FROM --platform=$BUILDPLATFORM ${BUN} AS connector
ARG TARGETARCH
# Task #293: the version the connector says (connector/src/version.ts: --version, its hello, `hosted status`), so that two
# builds can be told apart: scripts/release/image.sh gives the image's version and commit, e.g. 0.4.4+1a2b3c4. None: the
# package's version with "-dev".
ARG CONNECTOR_VERSION=
WORKDIR /src
# Only what the binary is made of: the connector's sources and the one package it imports.
COPY protocol/package.json protocol/
COPY protocol/src protocol/src
COPY connector/package.json connector/
COPY connector/src connector/src
RUN mkdir -p node_modules/@j-inbox && ln -s ../../protocol node_modules/@j-inbox/protocol
# HAC-83: protocol's email-markdown.ts (the Gmail email's Markdown rules) imports marked, pinned exactly in protocol's
# package.json; the one dependency the connector's binary takes in.
RUN cd protocol && bun install --production --no-save
RUN set -eu; \
    case "$TARGETARCH" in arm64) t=linux-arm64 ;; amd64) t=linux-x64 ;; *) echo "unsupported arch $TARGETARCH" >&2; exit 1 ;; esac; \
    case "$CONNECTOR_VERSION" in *[!0-9A-Za-z.+-]*) echo "CONNECTOR_VERSION may hold only letters, digits, . + and -" >&2; exit 1 ;; esac; \
    def=""; if [ -n "$CONNECTOR_VERSION" ]; then def="HACHI_CONNECTOR_VERSION=\"$CONNECTOR_VERSION\""; fi; \
    mkdir -p /out && cd /out && \
    bun build --compile --target=bun-$t ${def:+--define "$def"} /src/connector/src/cli.ts --outfile /out/j-inbox && \
    rm -f /out/.*.bun-build
# The connector's licence (FSL-1.1-ALv2; it covers protocol/, compiled into the same binary), and the licence of
# marked (MIT), which the binary takes in: MIT asks for its notice in every copy.
COPY connector/LICENSE /out/doc/LICENSE
RUN cp /src/protocol/node_modules/marked/LICENSE.md /out/doc/marked-LICENSE.md

# ---- hachi-bridged: Go with cgo (SQLite with FTS5, compiled in), for the target's own architecture ----
# Built on the target platform, not cross-compiled: cgo would need a cross C toolchain. The host builds its
# own architecture natively (scripts/release/image.sh); buildx for the other one runs it under emulation.
FROM ${GO} AS bridged
# goolm: mautrix's pure-Go olm (no libolm in the image; nothing is end-to-end encrypted to Matrix here).
# sqlite_fts5: mattn/go-sqlite3 with FTS5 (store.db's search).
ARG BRIDGED_TAGS="goolm sqlite_fts5"
WORKDIR /src/bridged
COPY bridged/go.mod bridged/go.su[m] ./
# Patched upstream modules (go.mod replaces them with these directories): needed to resolve the module graph.
COPY bridged/third_party/ ./third_party/
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY bridged/ ./
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build set -eu; \
    pkg=.; if [ -d cmd/hachi-bridged ]; then pkg=./cmd/hachi-bridged; fi; \
    mkdir -p /out/doc; \
    CGO_ENABLED=1 go build -trimpath -tags "$BRIDGED_TAGS" -ldflags "-s -w" -o /out/hachi-bridged "$pkg"; \
    test -x /out/hachi-bridged; \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/hachi-supervise ./cmd/hachi-supervise; \
    for f in LICENSE NOTICE.md; do if [ -f "$f" ]; then cp "$f" "/out/doc/$f"; fi; done

# ---- lottie2webp: draws WhatsApp's and Telegram's animated stickers (bridged/cmd/lottie2webp) ----
# Built on the runtime's own Debian: it links to the libraries installed there.
FROM ${DEBIAN} AS stickers
RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev librlottie-dev libwebp-dev
COPY bridged/cmd/lottie2webp/main.c /src/main.c
RUN gcc -O2 -Wall -o /lottie2webp /src/main.c -lrlottie -lwebpmux -lwebp -lm

# ---- the runtime ----
FROM ${DEBIAN} AS runtime
# ca-certificates: TLS to the chat networks, the cloud and Gmail; ffmpeg: the bridges convert voice notes,
# videos and stickers with it; librlottie0-1 and the webp libraries (ffmpeg brings them too): lottie2webp;
# libheif-examples: heif-convert, which makes an iPhone photo (HEIC) a JPEG for a network that takes no HEIC (Instagram).
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates ffmpeg librlottie0-1 libwebp7 libwebpmux3 libheif-examples && rm -rf /var/lib/apt/lists/* \
    && groupadd -g 10001 hachi && useradd -u 10001 -g 10001 -d /data/home -M -s /usr/sbin/nologin hachi \
    && install -d -o 10001 -g 10001 -m 0700 /data
# /data is the tenant's directory, hostd's mount over this one. Task #293: a self-hosted container's named volume starts as a
# copy of it, so it is 10001's (the user everything runs as).
COPY --from=connector /out/j-inbox /usr/local/bin/j-inbox
COPY --from=bridged /out/hachi-bridged /usr/local/bin/hachi-bridged
COPY --from=stickers /lottie2webp /usr/local/bin/lottie2webp
# The process manager `j-inbox hosted run` hands over to (bridged/cmd/hachi-supervise, ~2 MB running).
COPY --from=bridged /out/hachi-supervise /usr/local/bin/hachi-supervise
# The licences: hachi-bridged's (AGPL-3.0) with its NOTICE (the mautrix modules it is built on), and the connector's
# (FSL-1.1-ALv2).
COPY --from=bridged /out/doc /usr/share/doc/hachi-bridged
COPY --from=connector /out/doc /usr/share/doc/j-inbox
# The third-party software built into the three programs (the Bun runtime, npm packages, Go modules) with every licence
# text: made by scripts/release/third-party-notices.sh, never by hand.
COPY THIRD_PARTY_NOTICES.md /usr/share/doc/hachi-inbox/THIRD_PARTY_NOTICES.md
# Telegram's api_hash for HACHI's app (bridged/internal/networks/telegram): a build secret, never in the repo
# or a build arg. `docker build --secret id=telegram_api_hash,src=<file>`; without it, Telegram stays off.
RUN --mount=type=secret,id=telegram_api_hash,required=false \
    if [ -s /run/secrets/telegram_api_hash ]; then install -D -m 0444 /run/secrets/telegram_api_hash /etc/hachi/telegram-api-hash; fi
# The root file system is read-only: HOME, TMPDIR and the XDG dirs are under /data (j-inbox hosted run makes them).
# hachi-bridged's token is made by `hosted run` at each start (never here); its data is /data/bridged.
# JavaScriptCore's two optimizing JIT tiers (DFG, FTL) off for the Bun processes (connector, hosted run):
# measured 2026-11-12, about 8 MB less per inbox for a little more CPU. hachi-bridged (Go) ignores them.
# HACHI_INSTALL_KIND: how a self-hosted inbox was installed, for its words on updating (connector hosted/self-hosted.ts).
ENV J_INBOX_HOSTED=1 \
    HACHI_INSTALL_KIND=docker \
    BUN_JSC_useDFGJIT=0 \
    BUN_JSC_useFTLJIT=0 \
    HACHI_ENGINE=bridged \
    HACHI_BRIDGED_NETWORKS=whatsapp,telegram,instagram,linkedin,messenger,twitter \
    HOME=/data/home \
    TMPDIR=/data/tmp \
    XDG_CONFIG_HOME=/data/home/.config \
    XDG_CACHE_HOME=/data/home/.cache \
    XDG_DATA_HOME=/data/home/.local/share \
    XDG_STATE_HOME=/data/home/.local/state
ARG CONNECTOR_VERSION=
LABEL org.opencontainers.image.title="hachi-runtime" \
      org.opencontainers.image.description="One Hachi tenant: hachi-bridged and the J-Inbox connector" \
      org.opencontainers.image.source="https://github.com/hachi-hq/hachi-inbox" \
      org.opencontainers.image.licenses="FSL-1.1-ALv2 AND AGPL-3.0-only" \
      org.opencontainers.image.version="${CONNECTOR_VERSION}" \
      build.hachi.engine="bridged"
USER 10001:10001
WORKDIR /data
ENTRYPOINT ["j-inbox", "hosted", "run"]
