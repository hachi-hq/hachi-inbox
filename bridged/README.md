# hachi-bridged

Our replacement for Beeper Server in each user's cloud container. A Go program that embeds the
open-source mautrix **bridgev2** network connectors (WhatsApp, via mautrix-whatsapp on whatsmeow;
Telegram, via mautrix-telegram; Instagram and Messenger, via mautrix-meta; LinkedIn, via
mautrix-linkedin; X, via mautrix-twitter), and on a Mac iMessage (our own connector), behind our own in-process stand-in for Matrix (`internal/localmatrix`: no homeserver,
no Matrix on the network), keeps rooms, messages, reactions, inbox state and media in local SQLite
(FTS5 for search), and serves the **same subset of the Beeper Desktop API** the Bun connector
already calls. The connector only changes its base URL and token (engine `bridged`).

**License: AGPL-3.0** (`LICENSE`), because it links the AGPL mautrix connectors. Users reach it
over the network (through the connector), so AGPL §13 applies: offer them the source of the
version they run. The rest of the repo is unaffected: the connector talks to it over HTTP only.
Versions of everything embedded: `UPSTREAM.md`; the notices for the mautrix modules: `NOTICE.md`. The source of each
released version is published at https://github.com/hachi-hq/hachi-inbox (`scripts/release/source-mirror.sh`), the
source the image's `org.opencontainers.image.source` label names.

## Build

Go 1.26 and a C compiler (CGO: the bridge databases use mattn/go-sqlite3).

```sh
cd bridged
go build -o hachi-bridged ./cmd/hachi-bridged                       # production: WhatsApp and Instagram
go build -tags testcontrol -o hachi-bridged-tc ./cmd/hachi-bridged  # + fakenet and /_test routes
go vet ./... && go test ./...                                       # no build tags needed
```

Linux images: `CGO_ENABLED=1 GOOS=linux GOARCH=arm64|amd64` with a matching gcc (or build in a
`golang:1.26` container). Put `ffmpeg` in the image: mautrix-whatsapp uses it to convert some
outgoing media (GIFs and non-MP4 video to MP4); without it those sends fail, everything else works.

## Run

```sh
HACHI_BRIDGED_TOKEN=$(openssl rand -hex 24) \
  ./hachi-bridged --listen 127.0.0.1:23375 --data /data/bridged --networks whatsapp,instagram
```

| Flag | Default | |
|---|---|---|
| `--listen` | `127.0.0.1:23375` | must be loopback |
| `--data` | (required) | data directory, see below |
| `--token-file` | | file with the API bearer token; env `HACHI_BRIDGED_TOKEN` overrides it (min. 16 chars) |
| `--networks` | `whatsapp` | comma list: `whatsapp`, `telegram`, `instagram`, `linkedin`, `messenger`, `twitter` (X); unknown names are an error (`fakenet` only in a testcontrol build). The image says `whatsapp,telegram,instagram,linkedin,messenger,twitter` |
| `--log-level` | `info` | |
| `--direct-media` | `true` | the networks give their media by reference (`mxc://hachi.local/d_<network>.<id>.<mac>`, signed with `<data>/media.key`: a reference names a network media ID its connector fetches with the owner's session, so one the bridge did not sign is refused), fetched from the network when first shown into the media cache; a live message's picture or sticker is fetched as it comes, videos and files when opened. `false` only stops new references (new media downloaded as it comes, as before 2026-11-12): those already in messages are still read and served. A binary from before 334b7ab cannot serve them at all |
| `--cache-dir` | `<user cache dir>/hachi-bridged/media` | the media cache (`~/Library/Caches` on a Mac, `$XDG_CACHE_HOME` on Linux: in the hosted image `/data/home/.cache`, which nightly backups leave out) |
| `--media-cache-mb` | `500` | the media cache's budget; over it, the least recently shown go first. Avatars are not counted |
| `--trim-old-media` | off | also count the files of messages saved before direct media in the budget and remove them first, oldest first, when over it (they cannot be fetched again and answer `MEDIA_UNAVAILABLE`); off, they are kept |
| `--clear-leftovers` | off | at the start, delete the people that accounts removed earlier left on a network without an account (off: they are only counted, in the log); env `HACHI_BRIDGED_CLEAR_LEFTOVERS=1` turns it on. It cannot be undone |

Every route except `GET /v1/info` needs `Authorization: Bearer <token>` (401
`{message, code: "UNAUTHORIZED"}` otherwise). `GOMEMLIMIT` is honoured; without it the GC limit is
70% of the cgroup's `memory.max` when there is one.

`cmd/hachi-supervise` is the container's process manager (`internal/supervise`, the Go port of
`connector/src/hosted/supervisor.ts`): `j-inbox hosted run` execve's it with the children in
`HACHI_SUPERVISE_SPEC`. Its own small binary (no network libraries: ~2 MB running).

It writes the inbox's log, and puts a short code (`#ab3k9x2m`) in the place of every ID of a person, a chat, a message
or an account, and of every name in a `...name` field (`internal/logcode`): the libraries log them, and on iMessage and
WhatsApp the IDs are phone numbers. `TestNameFields` fails when a library logs a new `...name` field. The same ID has
the same code everywhere in one inbox, so a chat can still be followed. The codes are made with a random key, `log.key`
in the data directory; without it nobody can find an ID by trying them all. `hachi-bridged` started by itself, as in
development, writes the IDs. When `hachi-supervise` cannot start, the connector supervises (`HACHI_SUPERVISOR=bun`) and
leaves `hachi-bridged`'s lines out.

Diagnostics (same bearer, sizes and function names only, no chat content): `GET /v1/debug/memory`
(the Go runtime's memory figures in bytes), `GET /v1/debug/pprof/{heap|allocs|goroutine}` (pprof;
`?debug=1` or `2` for text).

Data directory:

```
<data>/store.db         ours: rooms, members, people, events, reactions, receipts, inbox_state, media, media_cache,
                        uploads, outbox, account_state, ws_log, messages_fts, chats_fts, leaving, meta. A table or
                        index a newer binary adds is made on the first start after an update (the unread
                        indexes of task #508 take about a second per million messages, once; if one
                        cannot be built, say on a full disk, the start goes on without it, slower, with
                        a warning in the log, and the next start tries again); an older binary opens
                        the file all the same
<data>/net/<network>.db bridgev2 + the network library (whatsmeow's device keys live here)
<data>/media/           uploads, avatars of networks without direct media, and media saved before it,
                        served as mxc://hachi.local/<id>; deleted with its chat, unsent uploads after
                        24 h, older message files when over the media budget (--trim-old-media)
<cache-dir>             the media cache: networks' media by reference, the least recently shown going
                        when over --media-cache-mb (index: store.db media_cache; each fetch a file of its own,
                        <hash>-<random>); a cache that cannot start answers MEDIA_CACHE_UNAVAILABLE (503)
<data>/cache/           scratch files
<data>/log.key          32 random bytes (0600) that make the codes for people and chats in the log (hachi-supervise);
                        lost, they get other codes from then on
<data>/media.key        32 random bytes (0600) that sign direct-media references; lost, the references
                        already in messages are refused (not misread). Unsigned references made before
                        signing (334b7ab to 3b53f0f) are recorded once from where only a bridge writes one
                        (messages' media fields, pictures, the cache; never a message's words) in store.db
                        media_unsigned, and still served
<data>/LOCK             flock: a second instance on the same directory exits with an error
```

Do not restore an old copy of `net/whatsapp.db`: WhatsApp's ratchets move on, and a stale device
store has to be re-linked.

## API

Shapes follow `vendor/beeper-client-api-spec.json`; `fake-beeper/` is the reference behaviour.

- `GET /v1/info` (adds `ready`: every login finished its first sync, or there are none; a login
  in an error state, or still not synced 10 min after it appeared, no longer holds it back)
- `GET /v1/accounts`, `GET /v1/accounts/{id}` (accountID `local-whatsapp_<loginID>`)
- `GET /v1/chats` (limit, cursor, direction, accountIDs; with `preview`), `GET /v1/chats/search`
  (query, inbox, type, unreadOnly, scope, includeMuted, lastActivityBefore/After); both take our own
  `pinnedOnly` (the owner's pins alone, with the other filters and paged as ever: one complete answer
  for a list's pins, however old they are), and `GET /v1/chats` takes search's `inbox` and `unreadOnly`
  too (ours, task #508: the main inbox, or its unread chats, alone with their previews, for the unread summary
  and the main inbox's lists),
  `GET /v1/chats/{id}` (maxParticipantCount, -1 = all). A chat carries our own `isMessageRequest: true` (not Beeper's; task #371) while it is a
  message request on a network whose connector says so (X only: `bridges.Network.MessageRequests`), from
  bridgev2's bridge info (`com.beeper.message_request`); a reply accepts the request first, and its
  acceptance (by a reply or in the network's own app) is a `chat.upserted` without it
- `GET|POST /v1/chats/{id}/messages`, `GET /v1/chats/{id}/messages/{mid}`; GET takes cursor, direction and
  our own `limit` (1 to 100, 20 without one as Beeper answers: the connector's `read_chat` asks for the page it
  wants in one call, task #508); POST takes
  `{text, replyToMessageID, attachment:{uploadID, fileName, mimeType}}` and an `Idempotency-Key`
  header, and answers when the network has: 200 `{chatID, pendingMessageID}` (which stays the message's ID) it took
  the message, 403 `NOT_SENT` with its reason, 504 `UNKNOWN_OUTCOME` nobody knows yet (after 10 s), or the message
  waits (its chat app is not connected, or another message of the chat goes first; after an hour it is refused).
  Words on a file that the network would drop go after it as a message of their own. The same key again is the same
  message (a refused one goes again, an unknown one never by itself); with other words it is 409 `CONFLICT`.
  `POST .../messages/{mid}/retry` sends a failed one once more, with the same answers. The owner's own
  messages carry `seen` (Beeper's MessageSeen) once someone is known to have read them: in a
  one-to-one chat the ISO time they read up to it or later (`true` when the time is unknown), in a
  group `{participantID: time | true}` with only those who read it (participant IDs as in `senderID`
  and the chat's participants). It comes from each other person's newest read receipt in the chat
  (table `receipts`, one row per person and chat, only moving forward by sortKey); a message is read
  when that receipt points at it or at a later one. Their time is the receipt's, so older messages
  show the newest read time. Not on failed sends or hidden messages
- `POST|DELETE .../messages/{mid}/reactions[/{key}]` (same answers; saved once the network took it)
- `POST /v1/chats/{id}/read` (sent to the network), `/unread`, `/archive` and our own `/pin`
  `{pinned}` (local only; archive and pin answer with a `chat.upserted` at once)
- `POST /v1/assets/upload` (multipart, 25 MiB), `GET /v1/assets/serve?url=mxc://hachi.local/...`
  (our media only, Range support)
- `GET /v1/messages/search` (query, chatIDs, accountIDs, sender me/others/ID, dateAfter/Before,
  chatType, mediaTypes; with a `chats` map)
- `GET /v1/bridges[/{b}]`, `GET /v1/bridges/{b}/login-flows`, `POST /v1/bridges/{b}/login-sessions`
  `{flowID?, accountID?, loginID?, clientHTTP?}` (one per bridge, 409 when busy, 10 min max),
  `GET|DELETE .../login-sessions/{s}`, `POST .../steps/{step}` `{type, fields}` (display_and_wait
  holds up to 120 s; a 4xx error from the network, e.g. a wrong password, shows the same step again
  with `error`, as Beeper does; a reconnect whose saved number the network refuses starts on the number's form
  with `error`; our own `{"hachi.action": "resend"}` or `"change-number"`, as a form's only field, asks Telegram's
  sign-in for that in place of an answer; `complete` waits up to 20 s for the new account to stop connecting (Telegram's first 10 s more, and a session
  Telegram ends right there is `failed`, not `complete`);
  a select field carries `options` (not in Beeper's shape) and its first one as `initialValue`, a
  submitted value must be one of them; a form's pictures, a captcha, go in `attachments` as data: URLs),
  `GET /v1/bridges/{b}/logins/{l}`, `POST .../logins/{l}/remove {scope}`
- `GET /v1/ws`: `ready`, then `subscriptions.set {chatIDs, app:{state}, requestID, since?}` →
  `subscriptions.updated`; `chat.upserted`, `chat.deleted`, `message.upserted` (ids + entries; a
  read receipt that moves forward announces the owner's messages it newly covers, the newest 50),
  `message.deleted`, `app.state.updated`. Every event has a persistent global `seq` and is kept 7
  days; `since` replays from there, or `replay.gap` when that part of the log is gone (or `since` is past
  every seq handed out: another data dir). Our own `chat.typing {ts, chatID, typing: [{id, name}], until?}`
  (not Beeper's) is who else is typing in a chat now (`id` as in `senderID`; none: nobody any more), from the
  networks' typing notices; `until` is when the latest of them runs out (at most 30 s on), unless another
  comes. Sent when it changes (someone starts or stops, their message, a notice running out, a network's
  repeated notice moving `until` on), after the chat's messages of the same moment; live only (no `seq`,
  never kept or replayed).

IDs are deterministic: chat `!<sha256(bridge, portal, receiver)>:hachi.local`, message
`$<sha256(chat, network message, part)>`, so they survive restarts and re-logins of the same
account. `sortKey` is `ts_ms<<12 | counter`. Backfilled history is placed by its timestamp; a live
message lands after everything already in the chat (Matrix's stream order), so a reply stamped in
the same second as our send (WhatsApp has whole seconds) still comes after it. A chat's
`lastActivity` is its newest message's time (none until it has one; creating a chat is not
activity, or a first sync would order the list by creation).

Differences from Beeper worth knowing: mark-unread and archive never reach the network (no
WhatsApp auto-archive quirk); archive, pin and mute follow the network when its word changes;
a send is `FAIL_PERMANENT` when the network refused it and `FAIL_RETRIABLE` with reason `UNKNOWN_OUTCOME` when
nobody knows (a restart in the middle, a lost answer): only a person sends that one again. One that never left
waits as `PENDING`, up to an hour, and goes when its chat app is connected; `seen` (others' read receipts) is what the network sends through bridgev2:
WhatsApp, Instagram, Messenger, X and LinkedIn in one-to-one chats and groups, Telegram in one-to-one
chats only (its groups say that someone read, not who); Instagram and Telegram send no read time, so
theirs is when the receipt reached us; history the network backfills (a first
sync, catch-up after downtime) is announced as `chat.upserted` only, not one `message.upserted`
per old message; a deleted chat (a removed account) also leaves the replay log, except its
`chat.deleted`.

Removing an account (`POST .../logins/{l}/remove`) also deletes the people only its chats named: from store.db with their
pictures, and their names in `net/<network>.db`. Whoever another account's chat names (a member, also one who left, a
writer, a reaction) stays. A stop in between is finished at the next start. What is deleted is overwritten on the disk
(`secure_delete`, and the write-ahead logs are emptied); only the message search index keeps words of deleted messages for
a while.

The next start after a removal deletes what is left in `net/<network>.db`, where an ID alone can be a phone number
(iMessage): everything, if the network has no account any more (also what earlier removals left there), otherwise the
rows the removal emptied. Not covered: with another account of the same network still there, the network library's
own tables keep what they learned from the removed account, as they do not say whose it is and the other account may need
it. `whatsmeow_lid_map` (WhatsApp, Messenger) and `telegram_phone_number` hold phone numbers: the log says how many rows. On a network nobody removed an account from since, what earlier removals
left is only counted in the log (numbers only) once the accounts have started, without holding up writes.
`--clear-leftovers` deletes that too, on a network without any account; no image turns it on for everyone (task #626,
`internal/bridges/forget.go`).

## Test control (`-tags testcontrol`)

`--networks fakenet` runs a scripted network (bridge `local-fakenet`, "FakeNet") with login flows
`qr` (display_and_wait; completes on `/_test/login/scan`) and `password` (fields username,
password; accepts `hunter2`). Routes, all behind the same bearer token:

| Route | Body | |
|---|---|---|
| `POST /_test/reset` | | logs out every login, forgets fakenet's world, empties the store (seq keeps counting) |
| `POST /_test/chats` | `{chatID?, loginID?, title, type: single\|group, participants:[{id,name}]}` | → `{chatID, networkChatID}` |
| `POST /_test/messages` | `{chatID, senderID, text, ts?, replyTo?, attachment?:{mime,name,base64}}` | an incoming message (`senderID` `"self"` = the owner on another device) → `{messageID}` |
| `POST /_test/reactions` | `{chatID, messageID, senderID, key}` | |
| `POST /_test/receipts` | `{chatID, messageID, senderID, ts?}` | `senderID` read the chat up to `messageID` at `ts` (ms or ISO; default now); `"self"` = the owner on another device (moves the read marker) |
| `POST /_test/typing` | `{chatID, senderID, timeoutMs}` | `senderID` is typing for `timeoutMs` (0: stopped), as a network's typing notice (`chat.typing` on /v1/ws) |
| `POST /_test/login/scan` | `{sessionID, loginID?, name?}` | the phone approved the QR (login `qruser` by default) |
| `POST /_test/login/fail` | `{sessionID, code}` | the network refused it |
| `GET /_test/sent` | | `{messages, reactions, readReceipts}` sent to the network |
| `POST /_test/disconnect` | `{loginID, state}` | report a bridge state (`BAD_CREDENTIALS`, `TRANSIENT_DISCONNECT`, ...) |

`chatID`/`messageID` take either our API IDs or fakenet's own. A message with text
`fakenet:fail` is refused by the network (to test the failure path). fakenet keeps its chats, its ID
counter and its sent log in `net/fakenet.db`, so a restart on the same data keeps its world.

## Tests and CI

`bun run test` here (CI's `bridged` job, and the root `bun run test` when `bridged/` is affected) runs
`scripts/bridged-test.ts`: gofmt, `go vet` (with and without `testcontrol`), `go test ./...`, one
testcontrol build, then over HTTP the contract suite on both backends (`testkit/contract`), the
connector service on it (`connector/test/bridged-backend.test.ts`) and the live scripts in `--fake`
mode (`scripts/live`). `bun run test:go` is the Go part only. The end-to-end flow runs on it too:
`E2E_BACKEND=bridged bun run e2e` (`e2e/README.md`). `scripts/affected.ts` treats `bridged/` as a
package that the connector depends on, so a change here runs the connector and e2e as well.

## Layout

```
cmd/hachi-bridged/      flags, token, LOCK, GOMEMLIMIT; testcontrol.go (build tag) adds fakenet
internal/app/           wiring, and the end-to-end test (fakenet through the HTTP API)
internal/bridges/       one bridgev2.Bridge per network, shared bridge config
internal/localmatrix/   bridgev2.MatrixConnector + MatrixAPI intents onto the store
internal/store/         SQLite schema and queries (modernc.org/sqlite, FTS5 trigram)
internal/views/         store rows → Beeper Chat / Message JSON
internal/api/           the HTTP routes
internal/login/         bridgev2 LoginProcess ↔ Beeper login sessions
internal/send/          outbox, idempotency, MessageStatus, restart recovery
internal/accounts/      bridge state → Beeper account status; first-sync readiness
internal/ws/            /v1/ws hub: coalescing, seq, 7-day replay log
internal/networks/whatsapp/  mautrix-whatsapp with our settings
internal/networks/telegram/  mautrix-telegram with our settings and our own sign-in on its Telegram client (login.go)
internal/networks/instagram/ mautrix-meta's Instagram connector with our settings and flow order
internal/networks/twitter/   mautrix-twitter (X) with our settings and flow order
internal/networks/imessage/  iMessage on the owner's Mac: reads Messages' own database, sends through Messages (ours, no upstream)
internal/fakenet/       the scripted network
internal/testcontrol/   /_test routes
```

## Checking the real WhatsApp connector

No phone needed; do not scan the code.

```sh
go build -o /tmp/hb ./cmd/hachi-bridged
HACHI_BRIDGED_TOKEN=smoke-token-1234567 /tmp/hb --listen 127.0.0.1:23385 --data /tmp/hb-data &
T='Authorization: Bearer smoke-token-1234567'
curl -s -H "$T" 127.0.0.1:23385/v1/bridges/local-whatsapp/login-flows   # qr, phone
curl -s -H "$T" -d '{"flowID":"qr"}' 127.0.0.1:23385/v1/bridges/local-whatsapp/login-sessions
# → waiting_for_display, display {type: qr, data: "https://wa.me/settings/linked_devices#..."}
curl -s -X DELETE -H "$T" 127.0.0.1:23385/v1/bridges/local-whatsapp/login-sessions/<id>
```

## Checking the real Instagram connector

Bridge `local-instagram`, type `instagramgo` (as Beeper's). Its flows, in this order (the first is
the default): `android` (Native Android: username and password through Instagram's Android API),
`instagram` (Cookies: a web view on instagram.com hands over its cookies), `instagram-password`
(Native Web). The page uses `android`. Do not submit real credentials in a smoke check.

```sh
HACHI_BRIDGED_TOKEN=smoke-token-1234567 /tmp/hb --listen 127.0.0.1:23385 --data /tmp/hb-data --networks whatsapp,instagram &
curl -s -H "$T" 127.0.0.1:23385/v1/bridges/local-instagram/login-flows   # android, instagram, instagram-password
curl -s -H "$T" -d '{"flowID":"android"}' 127.0.0.1:23385/v1/bridges/local-instagram/login-sessions
# → waiting_for_input, user_input fi.mau.meta.instagram.credentials: username (type username), password (type password)
curl -s -X DELETE -H "$T" 127.0.0.1:23385/v1/bridges/local-instagram/login-sessions/<id>
```

After the password Instagram may ask for a code (`user_input`, a field of type `2fa_code`), a choice
(type `select` with `options`: a verification method, an Instagram profile, "Retry loading inbox"),
or to wait while the login is approved elsewhere (`display_and_wait`, display `nothing`). A
checkpoint it cannot complete is a `cookies` step on an instagram.com challenge URL (a web view's
job: a cloud inbox's connector ends the sign-in, asking the person to confirm it in Instagram first),
or an error (`FI.MAU.META_CHECKPOINT_ERROR`, `..._CHALLENGE_ERROR`, `FI.MAU.IG_CAA_FALLBACK_DISABLED`, ...).

## Checking the real X connector

Bridge `local-twitter`, type `twitter` (as Beeper's), chats' network `Twitter/X`. Its flows, in this
order (the first is the default): `cookies` (a web view on https://x.com/i/flow/login hands over the
`ct0` and `auth_token` cookies; no user agent, no final URL, no extractJS) and `password` (username
and password: it needs X's Castle token, made by hidden web view steps on the person's device, so the
cloud does not use it). After the cookies X asks for the X Chat passcode (`user_input` step
`fi.mau.twitter.login.juicebox_pin`, field `pin` of type `2fa_code`, 4 digits; a new one when the
account has none yet). Do not submit real cookies in a smoke check.

**Sign-in through the phone (`clientHTTP`).** X's Cloudflare turns away sign-ins from Hachi's servers, so
an app that can run requests (the iPhone app) starts the session with `"clientHTTP": true`. Then the
sign-in's https requests to `x.com`, `twitter.com` and their subdomains go out through the app
(`internal/login/clienthttp.go`); X's scripts on `abs.twimg.com` and the passcode's Juicebox servers
still go straight. While a request waits, the session is `waiting_for_request` and its `currentStep` is
`{type: "http_request", stepID, request: {method, url, headers: [[name, value]...], bodyBase64?}}`, a new
`stepID` per request, one at a time. The app answers with `POST .../steps/{stepID}`
`{type: "http_response", status, url, headers, bodyBase64}` (the body decoded, no `Content-Encoding`;
redirects not followed; up to 10 MB) or `{type: "http_response", failed: true, message?, code?}`; the
POST returns the next state (another request, the passcode step, an error, or `complete`). A start or
a submit whose step sends a request returns as soon as the request shows. No answer within 60 s, or
`failed`: X's own "The request did not complete on this device" error. Requests are logged by host,
path, status and body size, never their headers or bodies. After the sign-in, X goes straight from the
server, as always. Without `clientHTTP`, nothing changes.

```sh
HACHI_BRIDGED_TOKEN=smoke-token-1234567 /tmp/hb --listen 127.0.0.1:23385 --data /tmp/hb-data --networks twitter &
curl -s -H "$T" 127.0.0.1:23385/v1/bridges/local-twitter/login-flows   # cookies, password
curl -s -H "$T" -d '{"flowID":"cookies"}' 127.0.0.1:23385/v1/bridges/local-twitter/login-sessions
# → waiting_for_cookies, step fi.mau.twitter.login.enter_cookies, url https://x.com/i/flow/login,
#   fields ct0 (cookie ct0), auth_token (cookie auth_token)
curl -s -X DELETE -H "$T" 127.0.0.1:23385/v1/bridges/local-twitter/login-sessions/<id>
```
