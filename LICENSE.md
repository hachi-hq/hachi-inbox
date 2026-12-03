# Licences

This repository holds code under two licences. Each folder's own licence file is the authoritative text.

| Path | Licence | Text |
|---|---|---|
| `bridged/` (hachi-bridged), except `bridged/third_party/` | GNU Affero General Public License v3.0 only (AGPL-3.0-only) | `bridged/LICENSE` |
| `bridged/third_party/<module>/` | the upstream module's own licence (AGPL-3.0 or MPL-2.0) | `bridged/third_party/<module>/LICENSE` |
| `connector/` | Functional Source License 1.1, Apache 2.0 Future License (FSL-1.1-ALv2) | `connector/LICENSE` |
| `protocol/` | FSL-1.1-ALv2 | `protocol/LICENSE` |
| everything else (`hosting/`, including the Mac app's icons, and the files at the top level) | FSL-1.1-ALv2 | `LICENSES/FSL-1.1-ALv2.md` |

**hachi-bridged** is built on the mautrix bridges, which are AGPL-3.0, so it is AGPL-3.0 too. If you run it for
others over a network, AGPL section 13 asks you to offer them its source. The modules it embeds, their versions and
our changes to them: `bridged/NOTICE.md` and `bridged/UPSTREAM.md`.

**Our own code** (`connector/`, `protocol/`, `hosting/` and the top-level files) is under the FSL-1.1-ALv2: you may
use, copy, change and redistribute it for any purpose other than a Competing Use, which is making it available to
others in a commercial product or service that substitutes for it or for a Hachi product or service that uses it, or
that offers substantially the same functionality (the licence text decides). Each version becomes available under the
Apache License, Version 2.0 two years after it is published here. The connector and hachi-bridged are separate
programs: the connector talks to hachi-bridged over HTTP only.

The programs include third-party software under its own licences: the connector's binary is compiled with Bun (MIT,
with JavaScriptCore from WebKit under the LGPL) and includes the `marked` package (MIT) from npm; hachi-bridged and
hachi-supervise include Go's standard library and the Go modules in `bridged/go.mod`. `THIRD_PARTY_NOTICES.md` lists
each part with its version and licence, with the licence texts (for the libraries inside Bun: Bun's own list); the
image has it in `/usr/share/doc/hachi-inbox`. The image adds Debian packages (`ca-certificates`, `ffmpeg`) under
their own licences.
