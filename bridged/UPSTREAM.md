# Upstream versions

hachi-bridged embeds these open-source projects. Pins live in `go.mod`/`go.sum`; this file says
why each version and how to bump.

| Module | Version (`go.mod`) | What for | License |
|---|---|---|---|
| `maunium.net/go/mautrix` (bridgev2) | v0.33.1-0.20261124142044-1555ca7c54c6 (main, 2026-11-24, `1555ca7`; what mautrix-whatsapp main requires) | bridge framework: portals, ghosts, logins, backfill, the `MatrixConnector`/`MatrixAPI` interfaces `internal/localmatrix` implements | MPL-2.0 |
| `go.mau.fi/mautrix-whatsapp` (`pkg/connector`, `pkg/waid`) | v0.2611.1-0.20261124181641-56978c6c0187 (main, 2026-11-24, `56978c6`), patched copy in `third_party/mautrix-whatsapp` | the WhatsApp `NetworkConnector` | AGPL-3.0 |
| `go.mau.fi/mautrix-telegram` (`pkg/connector`) | v0.2611.1-0.20261124172946-243dbd68ae05 (main, 2026-11-24, `243dbd6`), `pkg/connector` as a patched copy in `third_party/mautrix-telegram`, `pkg/gotd` from upstream | the Telegram `NetworkConnector` (its own copy of gotd) | AGPL-3.0 |
| `go.mau.fi/mautrix-meta` (`pkg/igconnector`, `pkg/connector`, `pkg/messagix`) | v0.2610.1-0.20261111115113-f5d5c35aab87 (main, 2026-11-11, `f5d5c35`), patched copy in `third_party/mautrix-meta` | the Instagram and Messenger `NetworkConnector`s (instameow, messagix) | AGPL-3.0 |
| `go.mau.fi/mautrix-linkedin` (`pkg/connector`, `pkg/linkedingo`) | v0.2609.1-0.20261112022632-5d70ff4e47b2 (main, 2026-11-12, `5d70ff4`), patched copy in `third_party/mautrix-linkedin` | the LinkedIn `NetworkConnector` | AGPL-3.0 |
| `go.mau.fi/mautrix-twitter` (`pkg/connector`, `pkg/twittermeow`) | v0.2609.1-0.20261120142329-e388dd1f370c (main, 2026-11-20, `e388dd1`), patched copy in `third_party/mautrix-twitter` | the X `NetworkConnector` (twittermeow, X Chat, juiceboxgo for the passcode) | AGPL-3.0 |
| `github.com/imroc/req/v3` → `github.com/beeper/req/v3` | v3.0.0-20260925135712-b49593750e56 (mautrix-meta's `replace`) | mautrix-meta's HTTP client (TLS fingerprints) | MIT |
| `go.mau.fi/whatsmeow` | v0.0.0-20261116172437-19d61352436f (2026-11-16, `19d6135`; what mautrix-whatsapp main requires) | WhatsApp protocol | MPL-2.0 |
| `go.mau.fi/libsignal` | v0.2.3 | Signal protocol for WhatsApp and Messenger E2EE (pure Go) | GPL-3.0 |
| `go.mau.fi/util` | v0.11.1, patched copy in `third_party/go.mau.fi-util` | `dbutil` + the `sqlite3-fk-wal` driver the bridge databases use | MPL-2.0 |
| `github.com/mattn/go-sqlite3` | v1.14.53 (via util) | SQLite for `<data>/net/*.db` (CGO) | MIT |
| `modernc.org/sqlite` | v1.62.0 | SQLite with FTS5 for `<data>/store.db` (pure Go) | BSD-3-Clause |
| `github.com/coder/websocket` | v1.8.15 | `/v1/ws` | ISC |

The patches in the six `third_party/` copies, and why: `third_party/README.md`. `NOTICE.md` lists every mautrix
module at the version `go.mod` pins (the source mirror's export checks it).

Every bridge is pinned to a commit on main after its newest tag: mautrix-whatsapp 56978c6 and mautrix-telegram 243dbd6
(both 2026-11-24), mautrix-meta f5d5c35 (2026-11-11: Instagram Android login fixes after v0.2610.0, launcher/sync),
mautrix-linkedin 5d70ff4 (2026-11-12) and mautrix-twitter e388dd1 (2026-11-20). The versions of mautrix, util, whatsmeow and
libsignal are the newest any of them requires (Go takes the highest): today mautrix-whatsapp's. The
bridges that ask for an older mautrix v0.32 build and run with v0.33. mautrix-meta has one `replace`,
`github.com/imroc/req/v3 => github.com/beeper/req/v3 ...`, copied into our `go.mod` (a `replace` only applies in the
main module). The bridges are tagged monthly around the 16th.

mautrix-twitter is pinned to main (e388dd1, 2026-11-20). It has the X Chat fixes for messages the stored key
cannot open: #242 (keys sent inside message events, skip undecryptable contents), #247 (gap catch-up does not
wait on them) and #230 (newer contents encryption is skipped with a notice, not a socket drop). Before them one
such message dropped the live socket and failed the reconnect catch-up in a loop. e388dd1 is the last commit
made for mautrix v0.32; the next one (31b7d59) is made for v0.33. d04f231 before
it logged the shape of a main page with no country code, for X's Cloudflare challenge from server addresses. Its
`replace` of req points at an older beeper/req (v3.0.0-20260808092153-100cef0a2fbd); ours keeps mautrix-meta's newer
one, which it builds and runs with.

## Why two SQLite libraries

The bridge databases go through mautrix's `dbutil` with the `sqlite3-fk-wal` driver, which is
mattn/go-sqlite3 (CGO). FTS5 in mattn needs the `sqlite_fts5` build tag, so our own store uses
modernc.org/sqlite instead, which always has FTS5 (and the trigram tokenizer): `go test ./...` and
`go build` need no tags. The binary still needs CGO (a C compiler) for mattn.

## Bumping

1. Check the new bridge versions' `go.mod` for their mautrix version and any `replace` (copy mautrix-meta's
   `replace` lines into ours).
2. `go get maunium.net/go/mautrix@vY go.mau.fi/mautrix-telegram@vX && go mod tidy` (Telegram's `pkg/gotd` comes from there).
   All five bridges and go.mau.fi/util are built from the patched copies in `third_party/`: re-copy the new version there and
   re-apply its patches (third_party/README.md). For WhatsApp and Telegram that is one new file `hachi.go` in each package and the
   lines marked "Hachi patch".
3. `go vet ./... && go test ./...`. New methods on `bridgev2.MatrixConnector` or
   `bridgev2.MatrixAPI` show up as compile errors at the `var _ ... = (*Matrix)(nil)` asserts in
   `internal/localmatrix`; upstream changes them often (5 times between 2026-10-19 and 2026-11-11).
   A new step, error code or way of sending a code in the WhatsApp or Telegram sign-in turns that network's
   `TestEveryStateIsListed` red: decide its screen and list it in `login_states.json`. Telegram's sign-in is our own
   (`internal/networks/telegram/login.go`): it uses the connector's gotd packages and hands the signed-in session to
   the connector's `manual` flow, which `server_test.go` runs against gotd's own test server.
4. Run the WhatsApp, Instagram and X smoke checks in README.md (login flows, a real QR with no scan,
   Instagram's credentials form with nothing submitted). igconnector's flow ids and step ids are
   what protocol `BRIDGED_CHAT_APP_FLOWS` and the connector's checkpoint codes rely on.
5. Update this table, `NOTICE.md` and the versions in `third_party/README.md`.
