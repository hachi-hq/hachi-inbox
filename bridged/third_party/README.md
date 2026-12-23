# third_party

Patched copies of upstream Go modules, wired in with `replace` in `bridged/go.mod`. Keep each one an exact copy
of the version named below (tests and testdata dropped) plus the patch listed, so it can be re-copied on upgrade.

- `go.mau.fi-util`: go.mau.fi/util v0.11.1-0.20261026174803-9e6b9c87cfbc. Patch: `fallocate/fallocate_linux.go`
  treats EOPNOTSUPP/ENOSYS as success. gVisor (runsc, the hosted inbox sandbox) does not support
  `FALLOC_FL_KEEP_SIZE`, and whatsmeow's `downloadMediaToFile` fails every WhatsApp media download when
  `Fallocate` errors. Drop this copy once upstream ignores unsupported preallocation.
- `mautrix-twitter`: go.mau.fi/mautrix-twitter v0.2609.1-0.20261120142329-e388dd1f370c. Patch:
  `pkg/twittermeow/websocket.go` reads XChat websocket frames up to 4 MiB (`xchatReadLimit`) instead of 32 KiB.
  X sends larger frames (2 of 6 socket drops in a day on a dev inbox, 2026-11-21: "message too big: read limited
  at 32769 bytes"), and each one dropped the socket and forced a reconnect and catch-up. Drop this copy once
  upstream reads larger frames. On an upgrade: re-copy the new version and re-apply the patch.
  Hachi test (task #167): `pkg/twittermeow/proxy_hachi_test.go` checks that X's API and the XChat websocket's real
  dial go through `SetProxy`'s proxy and nothing goes out after `RequireProxy` before it (run it with
  `go test go.mau.fi/mautrix-twitter/pkg/twittermeow` from `bridged`). No code patch for the proxy: upstream's
  client already routes every connection (c.HTTP, the websocket dialer, media, Juicebox) through it.
  Patch (task #198): a cookie sign-in through the iPhone app (`StartWithParams` with `params.HTTP`, bridged's
  clientHTTP) presents as the app's sign-in sheet. `pkg/connector/login.go` `start` gives the cookies step one fixed
  iOS Safari user agent (`clientHTTPLoginUserAgent`; the sheet, `mobile/modules/hachi-signin`, uses it) and asks for
  Cloudflare's cookies too (`__cf_bm`, `cf_clearance`, `_cfuvid`, optional); `SubmitCookies` and `ensureClientForPIN`
  (`useClientHTTPBrowser`) send the login's requests with that user agent, no `sec-ch-ua*` client hints, and those
  cookies, instead of twittermeow's desktop Linux Chrome with only ct0 and auth_token (a Singapore user got X's
  Cloudflare challenge on the phone path). The Cloudflare cookies are bound to the phone's IP: they never reach the
  saved cookies (`persistClientCookiesAndUserID`), and `submitPINInput` (`dropClientHTTPBrowser`) drops them and the
  user agent from the client before the session starts from the inbox's proxy, so later requests and the saved
  metadata are as before. A password sign-in (its own captured webview headers) and a web sign-in are unchanged.
  Helpers: `twittermeow` `Client.ClearBrowserHeaders` (`headers.go`), `Client.DeleteCookies` (`client.go`),
  `cookies.Cookies.Delete`. Test: `pkg/connector/login_clienthttp_hachi_test.go`. Keep this on an upgrade.
  Backport (task:254): upstream mautrix/twitter 80fdd981 (#257, 2026-12-01) "decrypt messages and media
  encrypted under per-message keys". X Chat messages with `contents_encryption_version` 1 use a key derived from the
  conversation key, the sender ID and the message ID (`pkg/twittermeow/crypto/messagekeys.go`); the old copy showed
  them as "This message uses an X Chat encryption format the bridge can't read yet". Ported without the payment
  attachment `XChatKind` and the `messageKeyMissing` hunk (both from later upstream commits not in this copy).
  Drop this note when the copy is upgraded past 80fdd981.
  Backport (task #371): upstream 2b95cdc ("accept X Chat requests like x.com", #227), applied as it is plus its
  `ACCEPT_MESSAGE_REQUEST_URL` in `data/endpoints/endpoints.go` by hand. An accept of a 1:1 X Chat request goes
  through X's `AcceptMessageRequestMutation` instead of REST's accept, which does not accept an X Chat request; read
  receipts and typing stay out of requests. Drop it on an upgrade past upstream 2b95cdc.
  Patch (task #371): a reply to a new 1:1 request that the bridge first saw over REST (no X Chat token yet) went
  over REST, and X refused it with error 349 ("You cannot send messages to this user"). `pkg/connector/request_hachi.go`:
  the accept asks X Chat for the chat's token first (`lookUpXChatToken`, `twittermeow` `Client.EnsureConversationToken`
  in `xchat_token_hachi.go`), and a REST reply refused with 349 gets one accept over X Chat and one more send, which
  then goes over X Chat (`acceptRequestAfterRefusedReply`, called in `HandleMatrixMessage`). Tests:
  `pkg/connector/request_hachi_test.go`, `pkg/twittermeow/data/payload/accept_hachi_test.go`. On an upgrade: keep it
  unless upstream also accepts and sends over X Chat when the chat has no token yet (upstream 1b0d360, which makes a
  conversation key before a DM send, covers part of this).
  Patch (task:17, 2026-12-07): that cookies step also asks for X's guest cookies (`guest_id`,
  `guest_id_ads`, `guest_id_marketing`, `personalization_id`, optional; `clientHTTPSessionCookieNames`). The sheet set
  them when it opened X's login page, so the phone's GET /messages does not set them again, and the app's browser path
  (`BrowserRequest.swift` `XCookies.changed`) hands back Set-Cookie only for cookies that request changed: without
  them `LoadMessagesPage` failed with "failed to retrieve and set 'guest_id' cookie" on every iPhone X sign-in. They are
  X's own and kept in the session like a desktop login's. Test: `TestHachiClientHTTPGuestIDFromTheSheet`.
  Patch (task:401, 2026-12-08): `twid` too (X's cookie naming the signed-in account, from which the
  client reads its user ID); without it the login loaded the messages page, found no user ID and asked the phone for
  fresh cookies that never came. Test: the field list in `TestHachiCookieStepAsksForTheSheetsBrowser`.
  Patch (task #570): a cookie sign-in says with a code where it stopped. `pkg/connector/login_hachi.go` (new, says what and
  why) with small hooks marked "Hachi patch" in `login.go`: a refusal after x.com ends the sign-in (`websiteError`; upstream
  gives the cookies step again), one about the X Chat passcode keeps the step (`chatError`, `passcodeError`; JUICEBOX_TRANSIENT
  was a 500) with the tries left in the code (`wrongPasscode`, in place of the step again with a sentence), a new passcode has
  a step ID of its own and is registered from that step only, and `passcode_unread` (bridged's `login.Actor`) reads X's key
  list again. Tests: `pkg/connector/login_hachi_test.go`. Keep this on an upgrade.
- `mautrix-linkedin`: go.mau.fi/mautrix-linkedin v0.2609.1-0.20261112022632-5d70ff4e47b2. Patches:
  `pkg/linkedingo/login_hydration_quotes.go` (new) + `login_sdui.go` read LinkedIn's login page rehydration chunks
  written as single-quoted JavaScript strings as well as JSON strings. On 2026-11-21 about 7 of 10 loads of
  linkedin.com/login used the single-quoted form, and every password sign-in on one failed with
  `unsupported_bootstrap` ("LinkedIn wants an extra check"); upstream 6a016fb has the same gap.
  `login_redact.go` logs the redacted sign-in answers at info, not debug (turned on by
  `LogRedactedLoginResponses` in `internal/networks/linkedin`). Drop this copy once upstream reads both forms.
  Backport (task #570): upstream 1a09443 (#168), the password field's own encryption (AES-GCM under
  RSA-OAEP SHA-256, `EncryptionScheme_..._v1` and `_v2`), which LinkedIn's login page asks for since mid December 2026.
  With the old one LinkedIn answered "Wrong email or password." to a right password (seen 2026-12-22 on dev; the same
  account signed in at once with this). Drop it when this copy moves to a version that has it.
  Backports, same task: upstream cb3775d (#160), the in-app approval sent as an SDUI screen, and aebdb7c (#165), actions
  sent as compact protobuf. Drop them with the one above.
  Patch, same task: `pkg/linkedingo/login_code_challenge_hachi.go` (new; called from `login.go` `postAuthentication` and
  `login_checkpoint.go` `Kind`, `SubmitCode`) does the check that asks for a mailed or texted code with an SDUI screen,
  and names any other check that comes as one (a picture check is never answered). Upstream reads only the in-app
  approval's screen, so these ended as `bad_response`. Drop it when upstream does the code screens.
  Patch (task #167): `pkg/linkedingo/proxy.go` (new) adds `linkedingo.SetProxy`, one explicit proxy for every
  LinkedIn connection, set by `internal/networks/linkedin` from `HACHI_META_PROXY` (never the process's
  HTTPS_PROXY, which would move WhatsApp and Telegram too). `client.go` NewClient's transport (API, realtime event
  stream, media) uses it instead of `http.ProxyFromEnvironment` (which it falls back to when none is set);
  `login.go` NewPasswordLoginClient's default client and `connector/login_password.go` newLoginClient's bridge
  client (`linkedingo.UseProxy`) use it for the password sign-in. A sign-in run on the person's device
  (clientHTTP) is left as it is. Upstream has no per-client proxy setting; keep this on an upgrade.
  Patch (task #570), for the password sign-in in `internal/networks/linkedin/login.go`: `pkg/linkedingo/login_checkpoint_hachi.go`
  (new) says what a check page Hachi cannot do is (`Page`: captcha, restricted), why one could not be loaded (`LoadError`) and
  sends a saved recovery code (`CanUseRecoveryCode`, `SubmitRecoveryCode`); `login_checkpoint.go` keeps that error (`loadErr`)
  and gives the page with a challenge that follows a form. `pkg/connector/login_hachi.go` (new) `CompletePasswordLogin` is
  `completeLinkedInLogin` for a caller outside the package, which saves the name typed (`dbmeta.go` `SignInName`, never the
  password) for a reconnect to fill in. Tests: `internal/networks/linkedin/login_test.go`. Keep this on an upgrade.
- `mautrix-meta`: go.mau.fi/mautrix-meta v0.2610.1-0.20261111115113-f5d5c35aab87. Patch: `pkg/messagix/bloks/selenium.go`
  `BrowserConfig.Device` (`DeviceIdentity`, `NewDeviceIdentity`), `pkg/messagix/messengerlite.go` `SetLoginDevice`,
  `pkg/connector/connector.go` `MetaConnector.NativeLoginDevice` (asked in `pkg/connector/login.go` `StartWithParams`):
  a Messenger Lite sign-in can present itself as a given phone (device IDs and attestation key) instead of a new one.
  Upstream makes up a new phone at every try, so when Facebook turns a try down and asks "Is this you?" in its app
  (2026-11-24, a tester: picture code, then "rejected the login without providing a reason"), approving it never
  helps the next try. `internal/networks/messenger` keeps one phone per inbox in the bridge's database.
  Second patch, `bloks/selenium.go` `credentialsSubmitted`: after Facebook rejects the credentials once, a tap on that
  login page sends nothing (2026-11-25, dev: 8 submits after "Invalid username or password" each ended in 1-2 ms
  with no request), so the next credentials reload the login page first (Instagram's too).
  Third patch, `bloks/selenium.go` `afadNumber` (and `afadNumberSentence`): Facebook's number matching on an
  approve-from-another-device page ("then tap 70 to verify it's you"). When the number is not in the sentence the
  sign-in shows, it is added ("Then tap 70 in the notification."): on 2026-11-25 (dev) the number was only in
  another TextSpan of the page.
  Proxy patch (task #160): `pkg/messagix/dgw/socket.go` `SocketOptions.GetDialOpts` (line 55; used when the socket
  dials, line 217) and `pkg/messagix/client.go` (line 105, `NewClient` sets it to the HTTP client's websocket
  dialer). The HTTP client makes its websocket dialer again when its proxy is set (httpclient `SetConfig`), after
  the socket was made, so the copy in `DialOpts` had no proxy and Messenger's live socket dialed straight from the
  server's own address, around the inbox's proxy (`HACHI_META_PROXY`). With the patch the socket takes the dialer
  as it is at each dial. Test: `internal/networks/messenger/socket_test.go`. Upstream has no way to change the
  dialer after the socket is made; keep this on an upgrade.
  Instagram profile-switch patch (task #554, HAC-256): `pkg/instameow/login_account_manager.go`
  `instagramAccountManagerRequestError` (with `instagramAccountManagerSecurityCheck`) keeps Instagram's security
  check on a profile switch typed (`httpclient.ErrChallengeRequired`, `ErrCheckpointRequired`, `ErrConsentRequired`;
  no challenge URL or Instagram text in the error), and a switch that comes back on the wrong profile is
  `ErrInstagramAccountManagerSwitchFailed`. `pkg/igconnector/login_native.go` `continueCAAFallback` answers them
  (`instagramSecurityCheckError`, `instagramAccountManagerRestart`) instead of the generic "Try again"; the web
  login's message no longer names Beeper. Upstream turned the HTTP 400 checkpoint_challenge_required into plain
  text, so on 2026-12-21 every profile choice of one sign-in said "Try again" and went back to the password step.
  The error ladder is `caaFallbackFailure` (its order is tested); it logs the kind of check only. Where the
  sign-in stays open after a check, the password form that follows says to finish it in Instagram first
  (`securityCheckFirst`). `DoInstagramWebAccountManagerSteps` puts the web session (cookies, claim, page config)
  back when a web switch fails part-way, so choosing the first profile next can't keep another profile's session.
  Tests: `pkg/instameow/login_account_manager_hachi_test.go` (a synthetic Instagram with two profiles) and
  `pkg/igconnector/login_native_hachi_test.go`, run by `scripts/bridged-test.ts`.
  Backport (task:571): upstream 0896a57 (#718, 2026-12-03) "e2ee-register: register without fetching
  ICDC", applied as it is (`pkg/messagix/e2ee-register.go`, `pkg/messagix/endpoints`). Meta removed `/v2/fb_icdc_fetch`
  on every host on 2026-12-03, so every new device for encrypted chats failed with "failed to fetch ICDC metadata:
  unexpected status code 404" and was tried again forever. Test: `pkg/messagix/e2ee_register_hachi_test.go` (a synthetic
  Meta). Drop this note on an upgrade past upstream 0896a57.
  Backport (task:571): upstream e7aba0f (#675, 2026-11-30) "client: drop old device keys when Meta
  reissues an e2ee device ID" (`pkg/connector/client.go`). Every sign-in registers a new device, and whatsmeow's save of
  one whose ID is already stored keeps the old keys, so encrypted chats broke at the bridge's next start. With a patch of
  ours: upstream deletes the old device, saves the new one and saves the login one by one, and a failure in between lost
  the old device or, at the next try, brought its keys back. `saveNewDevice` does the three in one transaction, and
  `connectE2EE` lets go of the device on a failure, so the next try registers again. Test:
  `pkg/connector/e2ee_device_hachi_test.go` (each step failing, then the retry). On an upgrade past e7aba0f keep both.
  Patch (task:571): `pkg/connector/login_history.go` `historyPINUncheckedError`: a history restore that
  stopped before the PIN went to Messenger (encrypted chats not connected, the backup not read) says that the PIN wasn't
  checked; before, every failure read "Couldn't restore encrypted history". Hachi's PIN screen knows it by "PIN wasn't
  checked", so keep those words. Test: `pkg/connector/login_history_hachi_test.go`. On an upgrade past upstream 286ba27
  (a restore step of its own, with other words) look at both again.
  Patch (task #570), for the sign-in screens in `internal/networks/{instagram,messenger}` (`messenger/metalogin` is the
  part they share). Upstream says why a question is asked again only as English before the next question, and gives the
  whole sign-in up where the page is still good. `pkg/messagix/bloks/login_hachi.go` (new): `AskedAgain` (that reason by
  itself), `TryAnotherWay`, `ResendCode` and their `Can...` (leave a code or an approval for the list of ways, ask for a new
  code), `DialogError` (a box of Meta's as a typed error, from `interp.go`; its text is Meta's, never log it) and `codeRefused`:
  a box about the code at a code page asks again instead of ending the sign-in (each hook in `selenium.go` says "hachi patch").
  `selenium_platform.go` keeps the cause under Instagram's redacted login error (`redactedError`), and `withoutWords` takes
  Meta's sentences out of every error that leaves `DoLoginStep` and of the browser's own log lines, for both networks.
  `pkg/messagix/messengerlite.go` `LoginBrowser`, `ForgetLoginBrowser` and `pkg/instameow/login_caa.go` `InstagramCAABrowser`
  give the browser. `pkg/connector/login_hachi.go` and `pkg/igconnector/login_hachi.go` (new): `Browser`, `SignedIn`,
  `Continue`, `StartOver`; `igconnector/login_native.go` `failure` keeps what a failed step was, and `keepsCAALogin` keeps the
  sign-in after an approval that ran out and a text message that can't be sent.
  `pkg/connector/login_history.go`: `PINProblem` says why the PIN is asked again (out of `SubmitUserInput`:
  `historyRestoreFailed`), and after a refused PIN the backup is read anew, for a PIN reset in Messenger meanwhile.
  `pkg/metaid/dbmeta.go` `LoginName`: the email or username typed at the last Messenger sign-in (never the password), for a
  reconnect to fill in. Tests: `pkg/messagix/bloks/login_hachi_test.go` (synthetic pages; `scripts/bridged-test.ts` does not
  run this package), `pkg/connector/login_history_hachi_test.go`, `pkg/igconnector/login_native_hachi_test.go`, and
  `internal/networks/messenger/metalogin/login_states_test.go`, which goes red on a step, code or way that is new. Keep this
  on an upgrade.
  Drop this copy once upstream lets the caller give the device, resubmits credentials, dials with the
  current proxy, keeps the profile switch's security check typed and says why it asks again.
