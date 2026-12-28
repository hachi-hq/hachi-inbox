# hachi-bridged: notices

hachi-bridged is licensed under the GNU Affero General Public License v3.0 (`LICENSE`).

It is built on the mautrix bridges and libraries by Tulir Asokan and the mautrix contributors
(https://github.com/mautrix, https://github.com/tulir). The versions below are the ones `go.mod` pins.

| Module | Version | Upstream | Licence |
|---|---|---|---|
| `maunium.net/go/mautrix` | `v0.33.1-0.20261124142044-1555ca7c54c6` | https://github.com/mautrix/go | MPL-2.0 |
| `go.mau.fi/util` | `v0.11.1` | https://github.com/mautrix/go-util (patched copy in `third_party/go.mau.fi-util`) | MPL-2.0 |
| `go.mau.fi/mautrix-whatsapp` | `v0.2611.1-0.20261124181641-56978c6c0187` | https://github.com/mautrix/whatsapp (patched copy in `third_party/mautrix-whatsapp`) | AGPL-3.0-or-later |
| `go.mau.fi/mautrix-telegram` | `v0.2611.1-0.20261124172946-243dbd68ae05` | https://github.com/mautrix/telegram (patched copy of `pkg/connector` in `third_party/mautrix-telegram`) | AGPL-3.0-or-later |
| `go.mau.fi/mautrix-meta` | `v0.2610.1-0.20261111115113-f5d5c35aab87` | https://github.com/mautrix/meta (patched copy in `third_party/mautrix-meta`) | AGPL-3.0-or-later |
| `go.mau.fi/mautrix-twitter` | `v0.2609.1-0.20261120142329-e388dd1f370c` | https://github.com/mautrix/twitter (patched copy in `third_party/mautrix-twitter`) | AGPL-3.0-or-later |
| `go.mau.fi/mautrix-linkedin` | `v0.2609.1-0.20261112022632-5d70ff4e47b2` | https://github.com/mautrix/linkedin (patched copy in `third_party/mautrix-linkedin`) | AGPL-3.0-or-later |
| `go.mau.fi/whatsmeow` | `v0.0.0-20261116172437-19d61352436f` | https://github.com/tulir/whatsmeow | MPL-2.0 |
| `go.mau.fi/libsignal` | `v0.2.3` | https://github.com/tulir/libsignal-protocol-go | GPL-3.0 |
| `go.mau.fi/webp` | `v0.3.0` | https://github.com/tulir/webp | BSD-3-Clause |
| `go.mau.fi/zeroconfig` | `v0.2.0` | https://github.com/tulir/zeroconfig | MPL-2.0 |
| `go.mau.fi/zerozap` | `v0.1.2` | https://github.com/tulir/zerozap | MPL-2.0 |

## Modified copies in `third_party/`

`third_party/<module>/` holds the upstream source of the version above, with its own `LICENSE` (and
`LICENSE.exceptions`) and its copyright notices as upstream has them, tests left out, plus our changes. Each change
is listed, with its reason and date, in `third_party/README.md`, and marked "Hachi patch" or "hachi patch" in the
code. `go.mod` uses these copies through `replace` directives; Telegram's is imported by its path here.

## The sticker drawer

`cmd/lottie2webp`, a program of its own in the image, links to Debian's librlottie (https://github.com/Samsung/rlottie, MIT, with
parts under the other licences its COPYING lists) and libwebp (https://chromium.googlesource.com/webm/libwebp, BSD-3-Clause). Their
licences are in the image under `/usr/share/doc/librlottie0-1` and `/usr/share/doc/libwebp7`. The self-hosted inbox's has both
libraries inside it, built from the commits `cmd/lottie2webp/build.sh` names, with their licences next to it.

## Other modules

The other Go modules hachi-bridged links (SQLite drivers, websocket, protobuf, and the rest of `go.mod` and
`go.sum`) are downloaded at build time and are not part of this repository; each is under its own licence. The
main ones are listed in `UPSTREAM.md`.
