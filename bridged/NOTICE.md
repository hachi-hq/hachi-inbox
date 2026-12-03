# hachi-bridged: notices

hachi-bridged is licensed under the GNU Affero General Public License v3.0 (`LICENSE`).

It is built on the mautrix bridges and libraries by Tulir Asokan and the mautrix contributors
(https://github.com/mautrix, https://github.com/tulir). The versions below are the ones `go.mod` pins.

| Module | Version | Upstream | Licence |
|---|---|---|---|
| `maunium.net/go/mautrix` | `v0.32.1-0.20261105233647-a3fe62a69fe2` | https://github.com/mautrix/go | MPL-2.0 |
| `go.mau.fi/util` | `v0.11.1-0.20261026174803-9e6b9c87cfbc` | https://github.com/mautrix/go-util (patched copy in `third_party/go.mau.fi-util`) | MPL-2.0 |
| `go.mau.fi/mautrix-whatsapp` | `v0.2610.0` | https://github.com/mautrix/whatsapp | AGPL-3.0-or-later |
| `go.mau.fi/mautrix-telegram` | `v0.2610.1-0.20261112024210-c4e3f8e59511` | https://github.com/mautrix/telegram | AGPL-3.0-or-later |
| `go.mau.fi/mautrix-meta` | `v0.2610.1-0.20261111115113-f5d5c35aab87` | https://github.com/mautrix/meta (patched copy in `third_party/mautrix-meta`) | AGPL-3.0-or-later |
| `go.mau.fi/mautrix-twitter` | `v0.2609.1-0.20261120142329-e388dd1f370c` | https://github.com/mautrix/twitter (patched copy in `third_party/mautrix-twitter`) | AGPL-3.0-or-later |
| `go.mau.fi/mautrix-linkedin` | `v0.2609.1-0.20261112022632-5d70ff4e47b2` | https://github.com/mautrix/linkedin (patched copy in `third_party/mautrix-linkedin`) | AGPL-3.0-or-later |
| `go.mau.fi/whatsmeow` | `v0.0.0-20261027104441-1eec1136a50b` | https://github.com/tulir/whatsmeow | MPL-2.0 |
| `go.mau.fi/libsignal` | `v0.2.3-0.20261103023201-5ce3f7a54370` | https://github.com/tulir/libsignal-protocol-go | GPL-3.0 |
| `go.mau.fi/webp` | `v0.3.0` | https://github.com/tulir/webp | BSD-3-Clause |
| `go.mau.fi/zeroconfig` | `v0.2.0` | https://github.com/tulir/zeroconfig | MPL-2.0 |
| `go.mau.fi/zerozap` | `v0.1.2` | https://github.com/tulir/zerozap | MPL-2.0 |

## Modified copies in `third_party/`

`third_party/<module>/` holds the upstream source of the version above, with its own `LICENSE` (and
`LICENSE.exceptions`) and its copyright notices as upstream has them, tests left out, plus our changes. Each change
is listed, with its reason and date, in `third_party/README.md`, and marked "Hachi patch" or "hachi patch" in the
code. `go.mod` uses these copies through `replace` directives.

## Other modules

The other Go modules hachi-bridged links (SQLite drivers, websocket, protobuf, and the rest of `go.mod` and
`go.sum`) are downloaded at build time and are not part of this repository; each is under its own licence. The
main ones are listed in `UPSTREAM.md`.
