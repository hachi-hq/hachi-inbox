// Browser <-> cloud: JSON HTTP API under /api and the /live WebSocket.
// Auth: the person's account session cookie (account.ts; sessionCookieName(origin, "human"):
// __Host- prefix on https, HttpOnly, SameSite=Lax, Path=/). Every request on this surface runs
// authorizeSurface(principal, "web", link) (auth.ts): only a signed-in person, in their own room,
// never an agent session. Every non-GET /api request and POST /auth/logout must also send the CSRF_HEADER
// with value "1". Every /api response carries API_NO_STORE_HEADERS; every HTML page WEB_HTML_HEADERS.
// Request lines (path + query) never carry content: no chat ids, asset URLs, file names or text,
// because URLs end up in Worker logs, browser history and proxies. Such values go in POST bodies.
import { isFrameAncestor } from "./artifact-page.ts";
import {
  array,
  assetUrl,
  boolean,
  cursor,
  discriminated,
  enumOf,
  formatIssues,
  integer,
  isoDateTime,
  literal,
  nullable,
  object,
  optional,
  parse,
  refine,
  string,
  text,
  type Infer,
  type Issue,
  type Schema,
} from "./schema.ts";
import { errorBody, errorCode } from "./errors.ts";
import { plan, profilePicture } from "./plans.ts";
import { syncFrame } from "./sync.ts";
import { beeperHealth, chatID, emailRecipient, messageID, ownId, versionString } from "./model.ts";
import { SNOOZE_REASONS } from "./snooze.ts";
import { draftMeta, MAX_ACTIVE_DRAFTS, raftAgentID } from "./drafts.ts";
import { askEdits, askView } from "./send-card.ts";
import { delegationMeta } from "./delegations.ts";
import { TRIAGE_TAUGHT, triageLiveFields, triageRouteLiveFields } from "./triage.ts";
import { chatDraftsLiveFields } from "./chat-drafts.ts";
import { readListsLiveFields, readMarksLiveFields } from "./read-marks.ts";
import { storyKey } from "./stories.ts";
import { HACHI_CHAT_PARTS_MAX, HACHI_CHAT_WRITING_MAX, hachiChatAt, hachiChatRequestID } from "./hachi-chat.ts";
import { hachiDaemonLiveFields, hachiDaemonLoginLiveFields, hachiStepLiveFields, hachiTurnLiveFields } from "./hachi-hub.ts";
import { approvalView, canonicalOrigin } from "./agent.ts";
import { accountEmail, accountUserID, userFlags } from "./account.ts";
import { teamRole } from "./team.ts";
import { deviceKind } from "./pairing.ts";
import { HACHI_BROWSER_LIVE_ORIGIN, INSTAGRAM_EMBED_ORIGIN, X_EMBED_ORIGIN } from "./textutil.ts";
import { eventFrame } from "./frames.ts";
import type { ActionName } from "./actions.ts";
import {
  AGENT_SESSION_MAX_AGE_SECONDS,
  APPROVAL_DONE_MAX,
  HUMAN_SESSION_ABSOLUTE_SECONDS,
  LINK_PREVIEW_DESCRIPTION_MAX,
  LINK_PREVIEW_SITE_MAX,
  LINK_PREVIEW_TITLE_MAX,
  MAX_APPROVAL_BATCH,
  MAX_DEVICE_NAME_LENGTH,
  MAX_FRAME_BYTES,
  MAX_NAME_LENGTH,
  MAX_PENDING_APPROVALS_PER_ROOM,
  ME_SPACES_MAX,
  X_POST_NAME_MAX,
  X_POST_PHOTOS_MAX,
  X_POST_TEXT_MAX,
} from "./limits.ts";

/** The APNs device token is encoded as bytes in hex. Apple can change its length. */
export const iosPushDeviceToken = string({ min: 2, max: 512, pattern: /^(?:[a-f0-9]{2})+$/i, format: "apns-device-token" });
/** A 32-byte key in unpadded base64url. The final sextet's unused bits must be zero. */
export const iosDraftPreviewKey = string({ min: 43, max: 43, pattern: /^[A-Za-z0-9_-]{42}[AEIMQUYcgkosw048]$/, format: "draft-preview-key" });
/** An enabled registration defaults to draft-ready alerts only. A preview key applies to draft-ready alerts. */
export const iosDraftAlertSetting = discriminated("enabled", {
  true: refine(object({
    enabled: literal(true),
    token: iosPushDeviceToken,
    previewKey: optional(iosDraftPreviewKey),
    draftReady: optional(boolean()),
    agentAttention: optional(boolean()),
  }), ({ draftReady, agentAttention }) => draftReady !== false || agentAttention === true ? null : "Enable at least one alert category"),
  false: object({ enabled: literal(false) }),
});

export const CSRF_HEADER = "x-j-inbox-csrf";
/**
 * The account (user id, /api/me's user.id) the browser bound its local cache to. Sent on every /api
 * request after boot; the cloud answers 401 UNAUTHENTICATED when it is not the session's account,
 * so a tab never receives (and caches) another account's data after a sign-in in another tab
 * replaced the cookie.
 */
export const SESSION_SUB_HEADER = "x-j-inbox-sub";
export const LIVE_PATH = "/live";
/**
 * MessageItem keys added after pages and apps that refuse a key they do not know were out (2026-11-12: seenBy,
 * linkPreview). The cloud gives them only to a page that says it reads them, comma-separated, in MESSAGE_KEYS_HEADER on
 * its /api requests and in `keys` on /live's URL. A page or app from before says nothing and gets its messages without
 * them, as it always did (an open tab from before a deploy keeps syncing once a connector sends them). Agents get every key.
 */
export const LATER_MESSAGE_KEYS = ["seenBy", "linkPreview", "unsubscribe", "mailReplyTo", "mailSelf", "content"] as const;
/**
 * ChatSummary keys added after pages and apps that refuse a key they do not know (task #356, 2026-12-06: a Gmail thread's
 * mailCategory and mailLabels; task #371, 2026-12-07: isMessageRequest): as LATER_MESSAGE_KEYS, named in the same header
 * and `keys`, left out for a page that does not name them.
 */
export const LATER_CHAT_KEYS = ["mailCategory", "mailLabels", "isMessageRequest", "outlookOther", "outlookCanMove", "kind", "facts"] as const;
/**
 * Account keys added after pages and apps that refuse a key they do not know (#937, 2026-12-16: an Outlook mailbox's
 * replyFrom): as LATER_MESSAGE_KEYS, named in the same header and `keys`, left out of every account for a page that does
 * not name them (a status it could not parse would lose every account, not only the address).
 */
export const LATER_ACCOUNT_KEYS = ["replyFrom"] as const;
/**
 * Kinds of agent (mcp-agents.ts MCP_PROVIDERS) added after pages and apps whose lists refuse a kind they do not know (task
 * #561, 2026-12-21: OpenAI dots, Claude Duet, Muse; the iPhone app 1.2.0 and a tab opened before). Named in the same header
 * and `keys`, each kind by its own word: a page that does not name one is given such an agent as a plain MCP agent (`mcp`),
 * under the agent's own name, wherever an answer carries its kind. One row it could not read would lose it the whole list.
 */
export const LATER_AGENT_KINDS = ["dots", "duet", "muse"] as const;
/** Ways to wake an agent (mcp-agents.ts WAKE_KINDS) added after them, the same way; a page that does not name one is told `webhook`. Task #561: Muse's check, Claude Duet's wait. */
export const LATER_WAKE_KINDS = ["check", "task"] as const;
/** AskView keys (send-card.ts) added after pages and apps that refuse a key they do not know (task #591): as LATER_MESSAGE_KEYS, named in the same header and `keys`. */
export const LATER_ASK_KEYS = ["earlier", "overtaken"] as const;
/** xPost keys a page from before refuses (task #602): POST /api/unfurl gives them only to a page that names them in the same header; to any other they are words in the post's `text`. */
export const LATER_POST_KEYS = ["photos", "quote"] as const;
/** Every later key a page that reads them all names (MESSAGE_KEYS_HEADER, `keys` on /live's URL). */
export const LATER_KEYS = [...LATER_MESSAGE_KEYS, ...LATER_CHAT_KEYS, ...LATER_ACCOUNT_KEYS, ...LATER_AGENT_KINDS, ...LATER_WAKE_KINDS, ...LATER_ASK_KEYS, ...LATER_POST_KEYS] as const;
export const MESSAGE_KEYS_HEADER = "x-j-inbox-message-keys";
/** Close codes the room uses on /live sockets (connector sockets use CLOSE_CODES). */
export const LIVE_CLOSE_CODES = {
  /** Evicted because the owner has too many /live sockets open: do not reconnect on your own. */
  TOO_MANY_TABS: 4429,
} as const;

/**
 * Task #293: GET /api/me with this header ("1") also says the device's kind and the oldest connector the cloud supports
 * (meResponse device.kind, device.minVersion). Only to a client that asks: pages and iPhone builds from before parse
 * /api/me strictly.
 */
export const ME_DEVICE_KIND_HEADER = "x-j-inbox-device-kind";

// --- a person's own profile picture (task #365, 2026-12-06: "like Notion") ---
// Settings > Account: the avatar is a button; a picture picked is cut to its middle square and made PROFILE_PICTURE_SIDE
// pixels by the page, then uploaded (API_ROUTES.uploadPicture). The cloud keeps it in its bucket, one per person (not per
// workspace), and serves it in place of the Google sign-in's (API_ROUTES.mePicture, API_ROUTES.teamPicture).
/**
 * Task #365: GET /api/me and API_ROUTES.team (and the team's changes, which answer the team) with this header ("1") also
 * say when each person uploaded their picture (meResponse.pictureAt, teamPerson.pictureAt). Only to a client that asks:
 * pages and iPhone builds from before parse both strictly.
 */
export const PICTURE_AT_HEADER = "x-j-inbox-picture-at";

// --- several spaces (task #542) ---
// A person may be in several spaces (workspaces): their own (its id is theirs) and teams they joined. Each request works
// in one of them, its ACTIVE space: the one the client names, or with none named the person's default one (their own
// first: what every client from before gets, unchanged).
/**
 * The space an /api request works in (its id: /api/me's spaces[].id). Present means checked: a space the person is not
 * in is refused (403 NOT_ALLOWED), never swapped for another; a value that is no id is BAD_PARAMS. Absent: the default.
 */
export const SPACE_HEADER = "x-hachi-workspace";
/** The same for /live (a WebSocket cannot send a header): the query parameter `?w=<id>` on LIVE_PATH. */
export const LIVE_SPACE_PARAM = "w";
/**
 * The same for a page the browser opens itself (no header goes with a navigation), the same letter: `?w=<id>` on the start
 * of each sign-in that connects something (Gmail, Outlook, DocuSign, Google's tools, Raft, the spreadsheet pick page, an
 * agent's consent and device pages). Checked as SPACE_HEADER (403 NOT_ALLOWED / 400 BAD_PARAMS); the sign-in keeps it in
 * its own sealed state (never the way back's query) and the way back to the app's page says it again with `?w=`.
 * Absent: the default space, as before.
 */
export const SPACE_PARAM = LIVE_SPACE_PARAM;
/**
 * GET /api/me with this header ("1") also says the person's spaces (meResponse.spaces) and the one this request works in
 * (meResponse.activeSpace). Only to a client that asks: pages and iPhone builds from before parse /api/me strictly.
 */
export const ME_SPACES_HEADER = "x-hachi-spaces";
/** A space as /api/me lists it. */
export const meSpace = object({
  id: accountUserID,
  /** The team's name, else its Owner's name; null: neither. */
  name: nullable(string({ min: 1, max: MAX_NAME_LENGTH })),
  role: teamRole,
  /** The person's own space: they are its Owner and its id is theirs. */
  personal: boolean(),
  /** A Guest's end (it may be past: the space then refuses them); null for the Owner and a Member. */
  endsAt: nullable(isoDateTime()),
});
export type MeSpace = Infer<typeof meSpace>;
/** The most an uploaded picture may weigh (the page sends about a tenth of it). */
export const PROFILE_PICTURE_MAX_BYTES = 512 * 1024;
/** The side, in pixels, of the square the page makes of a picture before it uploads it. */
export const PROFILE_PICTURE_SIDE = 256;
/** The types an uploaded picture may be (declared and by its first bytes: file-types.ts profile "picture"). */
export const PROFILE_PICTURE_TYPES = ["image/png", "image/jpeg", "image/webp"] as const;
/** When a person uploaded their picture (ms since the epoch); null: none (their Google sign-in's, if any, stands). */
export const pictureAt = nullable(integer({ min: 0, max: Number.MAX_SAFE_INTEGER }));
/** POST API_ROUTES.uploadPicture and API_ROUTES.removePicture: when the picture now shown was uploaded (null: removed). */
export const pictureChanged = object({ pictureAt });
export type PictureChanged = Infer<typeof pictureChanged>;
/**
 * The address a person's picture is shown from: theirs (`own`: API_ROUTES.mePicture) or a person's of the workspace
 * (API_ROUTES.teamPicture), with `?v=<pictureAt>` once one was uploaded: a new upload is a new address, so no browser
 * shows the old one from its cache.
 */
export function profilePicturePath(who: { own: true } | { id: string }, at?: number | null): string {
  const path = "own" in who ? API_ROUTES.mePicture.path : API_ROUTES.teamPicture.path.replace("{id}", encodeURIComponent(who.id));
  return typeof at === "number" ? `${path}?v=${at}` : path;
}

export const API_ROUTES = {
  me: { method: "GET", path: "/api/me" },
  /** Task:#567: body setupStepBody (setup-steps.ts): a step of setting up that only the page sees, for product analytics. Response: {}. Sent once and never waited for. */
  setupStep: { method: "POST", path: "/api/setup-step" },
  /** Task:#570: body loginScreenBody (login-track.ts): the screens a chat app's sign-in showed, for product analytics. Response: {}. In batches, each record known by its attempt and `n`: one sent again counts once. */
  loginScreen: { method: "POST", path: "/api/login-screen" },
  /** Task #577: body waitsBody (waits.ts): how long this page's person waited, for product analytics. Response: {}. Sent once a page and never waited for. */
  waits: { method: "POST", path: "/api/waits" },
  /** Body: the action's params. Response: apiResponse(action result). Humans never need approval. */
  action: { method: "POST", path: "/api/actions/{action}" },
  /**
   * Body: mediaRequest {url, lane?}. Response: raw bytes with mediaResponseHeaders(mimeType), or a JSON error.
   * POST (not GET) so the CSRF header is required and the asset URL never appears in a URL or log.
   * The web UI shows the bytes through a blob: object URL.
   */
  media: { method: "POST", path: "/api/media" },
  /**
   * Body (application/octet-stream): one line of uploadHead JSON {fileName, mimeType, size}, "\n",
   * then exactly `size` bytes of the file. The file name stays out of the URL and the headers. The
   * Worker relays the bytes to the owner's computer in chunks (upload_store_*), keeping none of it.
   * Response: apiResponse(uploadInfo). Owner only; needs "attachments.v1" (NOT_SUPPORTED otherwise).
   */
  upload: { method: "POST", path: "/api/upload" },
  /**
   * Body: uploadReadRequest {uploadId}. Response: the file's raw bytes with mediaResponseHeaders(its
   * type), or a JSON error, like media. The owner's preview of a file in the connector's upload store
   * (a draft's, or the composer's): relayed chunk by chunk, keeping none of it. Owner only; needs
   * "upload-read.v1" (NOT_SUPPORTED otherwise). The id stays out of the URL.
   */
  uploadRead: { method: "POST", path: "/api/upload/read" },
  /**
   * Body: emailHtmlRequest {chatID, messageID, sanitizer: 2}. Response: 200 with the email's HTML as text, streamed as it comes
   * from the computer, with EMAIL_HTML_HEADERS (email-inline.ts), or a JSON error (apiResponse, httpStatusForError:
   * OFFLINE, NOT_SUPPORTED, RATE_LIMITED, TOO_LARGE, NOT_FOUND, ...). The HTML is the email's own, not sanitized:
   * the connector only caps its size and puts the message's cid: pictures in as data: URIs. The page sanitizes it
   * (DOMPurify, trackers out) and draws it in a shadow root under its CSP, keeping it in memory (EMAIL_INLINE_LRU).
   * A stream cut short errors the body: the page shows the text. Our own page only (Sec-Fetch-Site same-origin when
   * sent). Owner only; needs "email-html.v1" (NOT_SUPPORTED otherwise). Nothing kept in the cloud.
   */
  emailHtml: { method: "POST", path: "/api/email/html" },
  devices: { method: "GET", path: "/api/devices" },
  /**
   * Before answering {revoked:true} the room closes the device's live /connect socket with 4403
   * REVOKED and stops routing requests to it; in-flight requests to it fail (writes:
   * UNKNOWN_OUTCOME). Marking the D1 row alone is not enough: a connected socket would keep
   * receiving every req frame.
   */
  revokeDevice: { method: "POST", path: "/api/devices/{id}/revoke" },
  /** Body: iosDraftAlertSetting. Saves the iPhone's selected alert categories. */
  iosDraftAlerts: { method: "POST", path: "/api/ios/draft-alerts" },
  /** Where the owner is signed in (added 2026-11-14): the account's live sessions, this one first. Response: sessionsResponse. */
  sessions: { method: "GET", path: "/api/sessions" },
  /**
   * Signs one other session out: its row goes, with the agent tokens it approved, its /live sockets close, and its next
   * request is UNAUTHENTICATED on every server at once (as with a sign-out). This one's own: BAD_PARAMS (use logout).
   * Response: endSessionsResponse. Audited as account.session_end.
   */
  endSession: { method: "POST", path: "/api/sessions/{id}/end" },
  /** Signs every other session out, as endSession. Response: endSessionsResponse. Audited as account.sessions_end_others. */
  endOtherSessions: { method: "POST", path: "/api/sessions/end-others" },
  /** Every waiting request, and the decided ones still kept (APPROVAL_DONE_MAX, APPROVAL_DONE_KEEP_MS). */
  approvals: { method: "GET", path: "/api/approvals" },
  /** Body: approvalDecisionRequest. Approve schedules the run APPROVAL_UNDO_MS later (status scheduled); deny is immediate. Both undoable until then. */
  decideApproval: { method: "POST", path: "/api/approvals/{id}/decision" },
  /** Body: approvalBatchRequest (up to MAX_APPROVAL_BATCH). Response: approvalBatchResponse, one result per id, in order. */
  decideApprovals: { method: "POST", path: "/api/approvals/decisions" },
  /** Takes back a decision within APPROVAL_UNDO_MS (scheduled, or denied by the owner): the request waits again. CONFLICT once it ran. Response: approvalDecisionResponse. */
  undoApproval: { method: "POST", path: "/api/approvals/{id}/undo" },
  /** Query: ?cursor&limit (limit 1-100, default 50). */
  audit: { method: "GET", path: "/api/audit" },
  pairLookup: { method: "POST", path: "/api/pair/lookup" },
  pairConfirm: { method: "POST", path: "/api/pair/confirm" },
  /** The owner's agent-access switch (on by default after pairing). Response: settingsResponse. */
  settings: { method: "GET", path: "/api/settings" },
  /** Body: settingsRequest. Response: settingsResponse. */
  updateSettings: { method: "POST", path: "/api/settings" },
  /**
   * A Raft agent's picture (Settings > Agents, the draft picker), fetched by the cloud from the
   * avatar URL in the stored directory (Raft's origin only, images only, capped) and served from
   * the app's origin, so the page asks no one else for it. {id} is a raftAgentID (server
   * metadata, not chat content). 404 when there is none.
   */
  agentAvatar: { method: "GET", path: "/api/agent-avatar/{id}" },
  /**
   * Body: senderPictureRequest {address, bimi?}. Response: a Gmail sender's picture as raw bytes with senderPictureHeaders, or
   * a JSON error (NOT_FOUND: none). The cloud finds it (the domain's BIMI logo when `bimi`, Gravatar, the company site's
   * icon), fetches and caches it, and the browser never asks anyone else. POST: the address stays out of the URL and logs.
   */
  senderPicture: { method: "POST", path: "/api/sender-picture" },
  /** End the account's Raft connection (account.ts "Raft as a connection"), with `?host=workspace` its Hachi workspace's. Response: `{raft: null}`. */
  raftDisconnect: { method: "POST", path: "/api/connections/raft/disconnect" },
  /** Task #129: body redeemBody {code}. Response: apiResponse(redeemResult): the plan the account has now and its end. Web only. */
  redeem: { method: "POST", path: "/api/me/redeem" },
  /** Task #173: response apiResponse(enterpriseView): whether the signed-in account is enterprise now, and when that ends. Web only. */
  enterprise: { method: "GET", path: "/api/enterprise" },
  /**
   * Task #334: response apiResponse(billingView) {on, subscribed, trialDays?}: whether buying a plan is set up on this deployment, and
   * whether the account has a subscription at Stripe that is not over; task #431, the free days its first Checkout gives. Web only; /api/me says nothing of it (older iPhone
   * apps read it strictly).
   */
  billing: { method: "GET", path: "/api/billing" },
  /**
   * Task #334: body billingCheckoutBody {plan: "plus", back?: "setup"} (task #431: Plus only; "pro" and "max" are sold no more).
   * Response: apiResponse(billingRedirect) {url}: Stripe Checkout's page for that plan, a month at a time (an account's first
   * with TRIAL_DAYS free, the card asked all the same); back from it to Settings > Account (`?billing=done` once paid), or with
   * back "setup" (task #340: an account with no inbox yet) to the first run at /. Billing
   * off: NOT_FOUND; an Enterprise account: NOT_ALLOWED; a subscription already: CONFLICT (the page asks billingChange).
   */
  billingCheckout: { method: "POST", path: "/api/billing/checkout" },
  /** Task #334: no body. Response: apiResponse(billingRedirect) {url}: Stripe's customer portal (its card and invoices too), back to Settings > Account. None yet: NOT_FOUND. */
  billingPortal: { method: "POST", path: "/api/billing/portal" },
  /**
   * Task #334 (2026-12-05: "I cannot downgrade from here?"): body billingChangeBody {plan: "free"|"plus"|"pro"|"max"}
   * (task #431: to Pro or Max, sold no more: NOT_ALLOWED; an account on one may go to Plus or Free).
   * Response: apiResponse(billingRedirect) {url}: Stripe's portal on the one page that confirms the change (a paid plan: the
   * new price and its proration; Free: the subscription's end, at the end of the period), back to Settings > Account
   * (`?billing=done` once confirmed). Billing off: NOT_FOUND; Enterprise, or not the workspace's Owner: NOT_ALLOWED; no
   * subscription (billingCheckout is the way), the plan it is on already, or one set to end already: CONFLICT; too many
   * tries: RATE_LIMITED; Stripe failing: UPSTREAM_DOWN.
   */
  billingChange: { method: "POST", path: "/api/billing/change" },
  /**
   * HAC-109 step 3 (team.ts): the workspace's people and open invitations, for every person of it. Response:
   * apiResponse(teamView). Web only; /api/me says nothing of it (older iPhone apps read it strictly).
   */
  team: { method: "GET", path: "/api/team" },
  /** The Owner invites an address (task #542: one with an account too, unless it is in this space already: CONFLICT). Body: teamInviteBody. Response: apiResponse(teamView). The email goes out now. */
  teamInvite: { method: "POST", path: "/api/team/invites" },
  /** The Owner sends an open invitation's email again; its days start again. Response: apiResponse(teamView). */
  teamInviteAgain: { method: "POST", path: "/api/team/invites/{id}/send" },
  /** The Owner takes an open invitation back. Response: apiResponse(teamView). */
  teamInviteEnd: { method: "POST", path: "/api/team/invites/{id}/end" },
  /** The Owner removes a Member or a Guest: their account is closed, what they did stays in the workspace. Response: apiResponse(teamView). */
  teamRemove: { method: "POST", path: "/api/team/people/{id}/remove" },
  /** HACHI-USER-OPS #10: the Owner extends a Guest's access (ended or not): it ends `days` from now. Body: teamExtendBody. Response: apiResponse(teamView). */
  teamExtend: { method: "POST", path: "/api/team/people/{id}/extend" },
  /**
   * A Member or a Guest leaves the space the request works in. Response: `{left: true}`. Task:#542: an
   * account that is in another space too (its own among them) keeps its account and those spaces, and stays signed in;
   * one whose only space this was is closed, as before (the page signs out).
   */
  teamLeave: { method: "POST", path: "/api/team/leave" },
  /**
   * Task:#542: the signed-in account takes an invitation to its own address. Body: teamJoinBody {token}.
   * Response: apiResponse(teamJoinResponse) {space, role}. No such open invitation (ended, taken, taken back, teams off):
   * NOT_FOUND; one for another address: NOT_ALLOWED; already in that space: CONFLICT; no place left: CONFLICT; too many
   * tries: RATE_LIMITED.
   */
  teamJoin: { method: "POST", path: "/api/team/join" },
  /**
   * Task:#542: an account that is only in others' spaces (it joined a team by invitation) makes its own
   * space, as a new account gets (the default plan). No body. Response: apiResponse(meSpace). It has one already: CONFLICT.
   */
  spacePersonal: { method: "POST", path: "/api/spaces/personal" },
  /**
   * Task #343: the signed-in person deletes their own account (Settings, under Sign out). Body: deleteAccountBody.
   * Response: deleteAccountResponse. An Owner with Members: CONFLICT (remove them first). Web pages, the iPhone app's among them.
   */
  deleteAccount: { method: "POST", path: "/api/me/delete" },
  /** The Owner names the team. Body: teamNameBody. Response: apiResponse(teamView). */
  teamName: { method: "POST", path: "/api/team/name" },
  /**
   * HAC-109 step 4: the profile picture of a person of the workspace (their Google sign-in's), for every person of it:
   * the picture's bytes, as /api/me/picture gives the person's own, or 404 when they have none (the page shows their
   * initial) or are not of this workspace.
   */
  teamPicture: { method: "GET", path: "/api/team/people/{id}/picture" },
  /**
   * Task #105: the signed-in person's own picture's bytes, or 404 when there is none (the page shows their initial).
   * Task #365: the one they uploaded (API_ROUTES.uploadPicture), else their Google sign-in's. `?v=<pictureAt>`
   * (profilePicturePath): the browser keeps it a day; without it (or an older v) an uploaded one for 5 minutes.
   */
  mePicture: { method: "GET", path: "/api/me/picture" },
  /**
   * Task #365: the body is the picture's bytes (Content-Type one of PROFILE_PICTURE_TYPES, at most PROFILE_PICTURE_MAX_BYTES;
   * its first bytes must be of that type). Response: apiResponse(pictureChanged). Refused: NOT_SUPPORTED (another type, or
   * bytes that are not one; a cloud with no bucket for them), TOO_LARGE, BAD_PARAMS (empty), RATE_LIMITED. Web only.
   */
  uploadPicture: { method: "POST", path: "/api/me/picture" },
  /**
   * Task #365: the uploaded picture removed (the Google sign-in's, or the initial, again). No body. Response:
   * apiResponse(pictureChanged) {pictureAt: null}. POST, as every change here (the route table has GET and POST only).
   */
  removePicture: { method: "POST", path: "/api/me/picture/remove" },
  /**
   * Body: unfurlRequest {url}, a link in a message the owner is looking at. Response: apiResponse(linkPreview): what the
   * page says of itself (its og: and twitter: tags, else its <title>), read by the cloud (https, public hosts only,
   * capped, kept nowhere: the answer only passes through), never by the browser. Empty when the page says nothing. The
   * link stays out of the URL. Over the account's budget: RATE_LIMITED (the page asks again the next time it shows the link).
   */
  unfurl: { method: "POST", path: "/api/unfurl" },
  /**
   * Body: unfurlRequest {url} of the page, never of a picture. Response: the picture that page names (linkPreview.image),
   * its bytes with mediaResponseHeaders-like headers (images only, capped), or a JSON error: the page's CSP stays
   * img-src 'self' blob:, and the cloud is no proxy for any other address.
   */
  unfurlImage: { method: "POST", path: "/api/unfurl/image" },
  /**
   * Task #296 (HAC-110, 2026-12-02): whether voice input is on in this deployment (the cloud's VOICE_ON "on" and its
   * ElevenLabs key). Response: apiResponse(voiceStatusResponse) {on: true}; off: NOT_FOUND. The page asks once per load and
   * shows the Hachi chat composer's mic only on {on: true}. /api/me says nothing of it (older iPhone apps read it strictly).
   */
  voice: { method: "GET", path: "/api/voice" },
  /**
   * Task #296: no body. Response: apiResponse(voiceTokenResponse): a single-use ElevenLabs token (15 minutes, consumed by
   * the one recording it opens), with which the page talks to ElevenLabs Scribe itself (VOICE_REALTIME_URL): the audio never
   * passes through us and we keep none of it. Off: NOT_FOUND; over VOICE_TOKENS_PER_WINDOW: RATE_LIMITED; ElevenLabs down:
   * UPSTREAM_DOWN. Owner only, CSRF as every non-GET.
   */
  voiceToken: { method: "POST", path: "/api/voice/token" },
  /**
   * Task #296 (v2, 2026-12-02): body voiceCleanupRequest {text, names?}: one finished recording's raw words (and the
   * names to spell right). Response: apiResponse(voiceCleanupResponse) {text}: the same words lightly tidied by a fast model
   * (Cerebras, VOICE_CLEANUP_MODEL): fillers, stutters and spoken corrections out, punctuation in, nothing added. Kept
   * nowhere. Off (or no Cerebras key): NOT_FOUND; over VOICE_CLEANUPS_PER_WINDOW: RATE_LIMITED; the model down, slow or
   * rambling: UPSTREAM_DOWN. On any failure the page keeps the raw words, silently. Owner only, CSRF as every non-GET.
   */
  voiceCleanup: { method: "POST", path: "/api/voice/cleanup" },
} as const;

export function agentAvatarPath(agentID: string): string {
  if (!parse(raftAgentID, agentID).ok) throw new Error("invalid agent id");
  return `/api/agent-avatar/${encodeURIComponent(agentID)}`;
}

// --- voice input (task #296, HAC-110, 2026-12-02) ---
// The Hachi chat composer's mic, web only: tap to start, tap to stop; the words come in live and stay in the box for the
// owner to edit and send (never sent on their own). The page talks to ElevenLabs Scribe directly, with a single-use token
// the cloud asks ElevenLabs for (API_ROUTES.voiceToken), so the audio never passes through our servers and is never stored.
/** ElevenLabs' realtime speech-to-text model the page asks for. */
export const VOICE_MODEL_ID = "scribe_v3_live";
/** One recording's longest time, in seconds: the token's session ends there (max_session_duration_seconds) and the page stops. */
export const VOICE_MAX_SECONDS = 300;
/** Where the page opens its WebSocket (the CSP's connect-src names VOICE_ORIGIN). */
export const VOICE_ORIGIN = "wss://api.elevenlabs.io";
export const VOICE_REALTIME_URL = `${VOICE_ORIGIN}/v1/speech-to-text/realtime`;
/** Words that help the model spell the owner's names right: at most this many, each 1 to VOICE_KEYTERM_MAX characters. */
export const VOICE_KEYTERMS_MAX = 100;
export const VOICE_KEYTERM_MAX = 50;
/** Tokens one account may ask for in VOICE_TOKEN_WINDOW_MS (the cloud's, per isolate); more: RATE_LIMITED. */
export const VOICE_TOKENS_PER_WINDOW = 30;
export const VOICE_TOKEN_WINDOW_MS = 10 * 60_000;
/** GET API_ROUTES.voice when the switch is on (off: NOT_FOUND, so there is no false answer). */
export const voiceStatusResponse = object({ on: literal(true) });
export type VoiceStatusResponse = Infer<typeof voiceStatusResponse>;
/** POST API_ROUTES.voiceToken: the token for one recording, the model, its longest time and the keyterms (may be empty). */
export const voiceTokenResponse = object({
  token: string({ min: 1, max: 4096 }),
  modelId: literal(VOICE_MODEL_ID),
  maxSeconds: literal(VOICE_MAX_SECONDS),
  keyterms: array(string({ min: 1, max: VOICE_KEYTERM_MAX }), { max: VOICE_KEYTERMS_MAX }),
});
export type VoiceTokenResponse = Infer<typeof voiceTokenResponse>;
// Task #296 (v2, 2026-12-02): after the owner taps done, the words are tidied once (API_ROUTES.voiceCleanup) before
// they land in the box. Multi-line text both ways: a model may answer in two paragraphs, and the page must not refuse that.
/** The longest text tidied, in characters, both what the page sends and what the cloud gives back (5 minutes of speech fit). */
export const VOICE_CLEANUP_TEXT_MAX = 8000;
/** Cleanups one account may ask for in VOICE_TOKEN_WINDOW_MS (the cloud's, per isolate); more: RATE_LIMITED. */
export const VOICE_CLEANUPS_PER_WINDOW = 60;
/** Cerebras' model that tidies the words (fast enough to answer within the page's short wait). */
export const VOICE_CLEANUP_MODEL = "qwen-3.8-27b";
/** POST API_ROUTES.voiceCleanup: the raw words and, if the page has them, the names to spell right (the token's keyterms). */
export const voiceCleanupRequest = object({
  text: text({ min: 1, max: VOICE_CLEANUP_TEXT_MAX }),
  names: optional(array(string({ min: 1, max: VOICE_KEYTERM_MAX }), { max: VOICE_KEYTERMS_MAX })),
});
export type VoiceCleanupRequest = Infer<typeof voiceCleanupRequest>;
/** POST API_ROUTES.voiceCleanup: the tidied words. */
export const voiceCleanupResponse = object({ text: text({ min: 1, max: VOICE_CLEANUP_TEXT_MAX }) });
export type VoiceCleanupResponse = Infer<typeof voiceCleanupResponse>;

export const settingsResponse = object({ agentAccess: boolean() });
export const settingsRequest = object({ agentAccess: boolean() });
export type SettingsResponse = Infer<typeof settingsResponse>;
export type SettingsRequest = Infer<typeof settingsRequest>;

/**
 * Pages of the web UI. The cloud serves index.html for each and builds its links from them
 * (approveURL, owner notices); the UI routes on the same paths. Only J-Inbox's own ids appear.
 */
export const WEB_PAGES = {
  inbox: "/",
  pair: "/pair",
  /** The Agents page's older address (2026-11-14; gone from the web in task #122 and from the iPhone app in task #205): it opens the inbox's Needs you. Build no new link to it. */
  agentsHome: "/agents",
  /** Older addresses (HAC-82, 2026-11-25: there is no requests page any more): they open the inbox's Needs you, `approval` with that request open. Build no new link to them but the iPhone app's own (its web screen shows a request on its page at `approval`, task #205). */
  approvals: "/approvals",
  approval: "/approvals/{id}",
  /** An agent's request, in the inbox (HAC-82): a new email open in the right pane, a request on a chat in that chat. `approveURL` and every new link to a request. */
  request: "/?request={id}",
  email: "/settings/email",
  chats: "/settings/chats",
  devices: "/settings/devices",
  /** Settings > Privacy & Security: where the account is signed in (each session, with Sign out), Activity, and how Hachi keeps the owner's data (added 2026-11-14). */
  security: "/settings/security",
  behavior: "/settings/behavior",
  /** The Raft server's agents that may draft replies (added 2026-10-28). */
  agents: "/settings/agents",
  activity: "/settings/activity",
  appearance: "/settings/appearance",
  account: "/settings/account",
  /** Settings > Team (HAC-109 step 3): the workspace's people, the Owner's invitations. In the navigation only where teams are on or the workspace has more than one person; the address itself opens for anyone (a workspace of one sees its Owner alone). */
  team: "/settings/team",
  /** Settings > Connections: Raft (connect, connected as @handle on its server, disconnect). Added 2026-11-08 (task #13). */
  connections: "/settings/connections",
  /** Settings > Feedback: the account's feedback to the Hachi team and their replies (Hands, through /api/feedback). Added 2026-11-09 (task #15). */
  feedback: "/settings/feedback",
  /** Settings > Preferences: Appearance and Behavior on one page (2026-11-14); their own addresses still open it. */
  preferences: "/settings/preferences",
  /** Sign-in (Google or a code by email). Google's way back sends errors here as `?error=<code>`. Added 2026-11-08 (task #13). */
  signIn: "/sign-in",
  /** Raft Desktop's Google sign-in, in the system browser (account.ts RAFT_HANDOFF): `?h=<handoff id>` (and `&error=<code>` back from Google). */
  raftSignIn: "/signin/raft",
  /** Where that browser lands once signed in: "You're signed in. Go back to Raft." */
  raftSignInDone: "/signin/raft/done",
  /** Onboarding's last step (2026-11-08): connect Raft and choose agents, or skip it. */
  welcomeAgents: "/welcome/agents",
  /** Settings > Dynamic delegation: a section of its own, out of Agents (2026-11-16): the switch, who handles what, pinned senders, the owner's rules. */
  delegation: "/settings/delegation",
  /** Settings > Hachi (task #61, 2026-11-19): the usage bar, Hachi's own agent (on, its model: task #283), its computer and its memory. */
  hachi: "/settings/hachi",
  /** Settings > Tools (task #174, 2026-11-25): a switch for each tool of Hachi's own agent, and DocuSign's sign-in (tools.ts TOOL_BACK_PATHS.tools). */
  tools: "/settings/tools",
  /** Settings > Skills (task #222, 2026-11-27): a switch for each skill of Hachi's own agent (protocol skills.ts), beside Tools. */
  skills: "/settings/skills",
  /** One skill, read only (task #222, 2026-11-27: "at least allow viewing the skill's content"): its SKILL.md how-to and its other files, opened from its row on Settings > Skills (Back goes there). `{id}` is a skill's id. */
  skill: "/settings/skills/{id}",
  /** The owner's own chat with Hachi (task #98, 2026-11-21): its row stands above Unread. */
  hachiChat: "/hachi",
  /** The owner's Vault (task #173 part C): an Enterprise account's alone; for any other the page is Not found and nothing links to it. */
  vault: "/library",
  /** An older address of Settings > Email (until 2026-11-04): it still opens, and the UI puts the new one in the address bar. Build no new link to it. */
  accounts: "/settings/accounts",
  /** An older address of Settings > Behavior, the same way. */
  general: "/settings/general",
} as const;
export type WebPage = keyof typeof WEB_PAGES;

const OWN_ID_RE = /^[A-Za-z0-9_-]{1,64}$/;

export function webPagePath(page: WebPage, id?: string): string {
  const tpl: string = WEB_PAGES[page];
  if (tpl === undefined) throw new Error("unknown page");
  if (!tpl.includes("{id}")) {
    if (id !== undefined) throw new Error("this page takes no id");
    return tpl;
  }
  if (typeof id !== "string" || !OWN_ID_RE.test(id)) throw new Error("invalid id");
  return tpl.replace("{id}", id);
}

export function webPageURL(appOrigin: string, page: WebPage, id?: string): string {
  return canonicalOrigin(appOrigin) + webPagePath(page, id);
}

/**
 * The privacy policy and the terms (2026-11-08): on the marketing site only, kept there, not in this repo.
 * Every link to them is one of these; the app answers the paths it served them on with 301 here (LEGAL_REDIRECTS).
 */
export const PRIVACY_URL = "https://hachi.im/privacy";
export const TERMS_URL = "https://hachi.im/terms";

/**
 * The paths the app served its own legal pages on until 2026-11-08 (web/static/*.html through the assets, which
 * answered /privacy and sent /privacy.html and /privacy/ there): each is now 301 to its page on hachi.im, on any of
 * the app's hosts.
 */
export const LEGAL_REDIRECTS: Readonly<Record<string, string>> = {
  "/privacy": PRIVACY_URL,
  "/privacy/": PRIVACY_URL,
  "/privacy.html": PRIVACY_URL,
  "/terms": TERMS_URL,
  "/terms/": TERMS_URL,
  "/terms.html": TERMS_URL,
};

/** Where an old legal page's path moved (LEGAL_REDIRECTS), or null. */
export function legalRedirectOf(pathname: string): string | null {
  return Object.hasOwn(LEGAL_REDIRECTS, pathname) ? LEGAL_REDIRECTS[pathname]! : null;
}

/** Sign out: expire the session cookie (expiredSessionCookie), drop the server-side session, send LOGOUT_RESPONSE_HEADERS. CSRF header required. */
export const AUTH_LOGOUT = { method: "POST", path: "/auth/logout" } as const;
/** In a seat (seat.ts), on the answer: "1" when the browser's own tabs were signed out with it (its last seat of that account), so the page drops what they kept. */
export const AUTH_LOGOUT_TABS_HEADER = "x-hachi-tabs-out";

/** `lane: "avatar"`: a picture of a person or a chat, in the room's avatar lane (media-lanes.ts); absent: a file. */
export const mediaRequest = object({ url: assetUrl(), lane: optional(literal("avatar")) });
export type MediaRequest = Infer<typeof mediaRequest>;

/** `bimi`: the email passed DMARC for this address's domain (emailHeaders.dmarcPass), so the domain's BIMI logo may be its picture. */
export const senderPictureRequest = object({ address: emailRecipient, bimi: optional(boolean()) });
export type SenderPictureRequest = Infer<typeof senderPictureRequest>;
/** What a sender's picture may be. The page redraws svg and ico as a PNG before showing one: it never makes a source of them. */
export const SENDER_PICTURE_TYPES = ["image/png", "image/jpeg", "image/gif", "image/webp", "image/x-icon", "image/svg+xml"] as const;
export type SenderPictureType = (typeof SENDER_PICTURE_TYPES)[number];
/** On POST /api/sender-picture's bytes: inert if opened (sandbox, nosniff), never cached by the browser (the page keeps it in memory). */
export function senderPictureHeaders(type: SenderPictureType): Record<string, string> {
  return { ...API_NO_STORE_HEADERS, "Content-Type": type, "Content-Disposition": "inline", "Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'; sandbox", "Cross-Origin-Resource-Policy": "same-origin" };
}
/**
 * A link to read for its preview: https only, as a message has it (the cloud decides whether it may go there). `rich`
 * (2026-11-12): the answer may carry linkPreview's later keys (an older page or app, which does not ask, would refuse them).
 * `n` (task #602): on unfurlImage, which of an X post's pictures (asked only of a cloud that said xPost.photos); absent: the first.
 */
export const unfurlRequest = object({
  url: string({ min: 9, max: 2048, pattern: /^https:\/\/[^\s<>"'`]+$/, format: "https-url" }),
  rich: optional(literal(true)),
  n: optional(integer({ min: 2, max: X_POST_PHOTOS_MAX })),
});
export type UnfurlRequest = Infer<typeof unfurlRequest>;
const xPostBy = {
  name: string({ min: 1, max: X_POST_NAME_MAX }),
  handle: string({ min: 1, max: 15, pattern: /^[A-Za-z0-9_]+$/ }),
  text: optional(string({ min: 1, max: X_POST_TEXT_MAX })),
};
/** An X post as X's public embed data has it (the cloud reads it: x.com's own page says little): plain text. */
export const xPost = object({
  id: string({ min: 1, max: 25, pattern: /^\d+$/ }),
  ...xPostBy,
  /** Its first picture or video (the preview's `image` is it, or its video's poster). */
  media: optional(enumOf(["photo", "video"] as const)),
  at: optional(isoDateTime()),
  // LATER_POST_KEYS: only to a page that names them. `text` is then the post's own words alone.
  /** How many pictures it has, when more than one. */
  photos: optional(integer({ min: 2, max: X_POST_PHOTOS_MAX })),
  /** The post it quotes. `media`: it has a picture or video, which is not shown. */
  quote: optional(object({ ...xPostBy, media: optional(enumOf(["photo", "video"] as const)) })),
});
export type XPost = Infer<typeof xPost>;

/**
 * What a page says of itself, plain text, each part optional; `image`: POST /api/unfurl/image has its picture. Only to a
 * `rich` request: `imageWidth`/`imageHeight` (the picture's size as the page says it), `large` (the page asks for a large
 * picture: twitter:card summary_large_image) and `xPost` (an X post's link: the post).
 */
export const linkPreview = object({
  siteName: optional(string({ min: 1, max: LINK_PREVIEW_SITE_MAX })),
  title: optional(string({ min: 1, max: LINK_PREVIEW_TITLE_MAX })),
  description: optional(string({ min: 1, max: LINK_PREVIEW_DESCRIPTION_MAX })),
  image: optional(literal(true)),
  imageWidth: optional(integer({ min: 1, max: 100_000 })),
  imageHeight: optional(integer({ min: 1, max: 100_000 })),
  large: optional(literal(true)),
  xPost: optional(xPost),
});
export type LinkPreview = Infer<typeof linkPreview>;

/**
 * `sanitizer: 2`: the page sanitizes the email itself (DOMPurify, trackers out; since 2026-11-12 the connector sends the
 * HTML as Gmail has it). A page from before (no field) gets NOT_SUPPORTED and shows the text: it expected HTML already
 * cleaned by the connector, and a tab left open across the release must not draw raw HTML with its older rules.
 */
export const EMAIL_HTML_SANITIZER = 2;
export const emailHtmlRequest = object({ chatID, messageID, sanitizer: literal(EMAIL_HTML_SANITIZER) });
export type EmailHtmlRequest = Infer<typeof emailHtmlRequest>;

/** On every /api response (JSON and media). */
export const API_NO_STORE_HEADERS = { "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff" } as const;

export const LOGOUT_RESPONSE_HEADERS = { "Clear-Site-Data": '"cache", "storage"', "Cache-Control": "no-store" } as const;

const INERT_MEDIA_RE = /^(image|video|audio)\/(?!svg|lottie)[a-z0-9][a-z0-9.-]{0,126}$/;

/**
 * The one rule for a file's type: what a browser may be given to draw or play, as bytes it decodes and never runs; whether
 * it can is the browser's to find out. No "+": image/svg+xml is a document, video/lottie+json is no video. null: a
 * download (html, pdf, scripts, text, anything unknown).
 */
export function inertMedia(mimeType: unknown): "image" | "video" | "audio" | null {
  const m = typeof mimeType === "string" ? INERT_MEDIA_RE.exec(mimeType.trim().toLowerCase()) : null;
  return m ? (m[1] as "image" | "video" | "audio") : null;
}

/**
 * Headers for every /api/media response (the app origin). Attacker-supplied bytes (a contact can
 * send any file) must never run as a page here: nosniff, sandbox CSP, no inline rendering of
 * active types, no caching, and no attacker-chosen file name in headers.
 */
export function mediaResponseHeaders(mimeType: string): Record<string, string> {
  const inline = inertMedia(mimeType) !== null;
  return {
    "Content-Type": inline ? mimeType.trim().toLowerCase() : "application/octet-stream",
    "Content-Disposition": inline ? "inline" : "attachment",
    "X-Content-Type-Options": "nosniff",
    "Content-Security-Policy": "sandbox; default-src 'none'",
    "Cache-Control": "no-store",
    "Cross-Origin-Resource-Policy": "same-origin",
  };
}

/**
 * On every HTML response of the app (/, /pair, the approval page, ...). The approve and pair pages
 * act on one click, so they must never be framed (clickjacking), and the UI renders hostile chat
 * text, so no inline script may ever run. Images and media are shown through blob: object URLs
 * made from POST /api/media, so img-src and media-src also allow blob:. An email drawn in the page
 * (email-inline.ts) shows its own pictures as data:, and the others through the cloud (EMAIL_IMAGE_PATH, task #201:
 * never from where they are, so img-src has no https:). A shared
 * Instagram reel plays straight from Instagram's CDN (reel_stream), so media-src allows its two hosts' subdomains.
 * Nothing else: no inline style either (the email's styles go through the CSSOM).
 */
export const WEB_HTML_HEADERS = {
  "Content-Security-Policy": "default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'; img-src 'self' blob: data:; media-src 'self' blob: https://*.cdninstagram.com https://*.fbcdn.net",
  "X-Frame-Options": "DENY",
  "Referrer-Policy": "no-referrer",
  "X-Content-Type-Options": "nosniff",
  "Cache-Control": "no-store",
  // CASA (task #201): no other site reads these pages or holds a window on them, and no powerful feature the app does
  // not use (it reads and writes the clipboard, which these leave on). Task #296 (HAC-110, 2026-12-02): the Hachi
  // chat's voice input uses the microphone, so our own pages may ask for it (microphone=(self)); no frame of anyone's may.
  "Cross-Origin-Resource-Policy": "same-origin",
  "Cross-Origin-Opener-Policy": "same-origin",
  "Permissions-Policy": "camera=(), microphone=(self), geolocation=(), payment=(), usb=()",
} as const;

/**
 * hUI v0 (task #213, 2026-11-30): the kit look is on in an environment whose answer of the app's page says so on
 * its <html>, and nowhere else (the cloud's KIT_ON: dev; production leaves it unset). It is only the environment's say:
 * the page itself turns the look on from it where the look is drawn (768px and wider: web/src/lib/kit-boot.ts), before
 * its first frame. A page without it is exactly what it was.
 */
export const KIT_ENV_ATTR = "data-kit-env";
/** The app's page with the environment's say on its <html> (the first tag of the kind; a page without one is left as it is). */
export const withKitEnv = (html: string): string => html.replace(/<html(?=[\s>])/, `<html ${KIT_ENV_ATTR}="on"`);

/** Production and dev mark the fast page before any scripts run. Only dev offers a switch in Settings. */
export const SPEED_ENV_ATTR = "data-speed-env";
/**
 * Task #361 step 1: the page's first script where the speed experiments are on (web/src/speed-boot.ts): a plain script
 * before app.js, of the same build (its `?v=`), which sends the boot's first reads before app.js has come and run.
 */
export const SPEED_BOOT_PATH = "/speed-boot.js";
/**
 * The app's page with the environment's say on its <html> (the first tag of the kind; a page without one is left as it
 * is), and speed-boot.js named with app.js's own build id (a page that names no app.js gets none): before the stylesheet,
 * so that it runs as soon as it is here (a script after a stylesheet waits for it), else just before app.js.
 */
export function withSpeedEnv(html: string): string {
  const marked = html.replace(/<html(?=[\s>])/, `<html ${SPEED_ENV_ATTR}="on"`);
  const app = /<script type="module" src="\/app\.js(\?v=[0-9a-f]{16})?"/.exec(marked);
  if (!app) return marked;
  const boot = `<script src="${SPEED_BOOT_PATH}${app[1] ?? ""}"></script>`;
  const css = marked.search(/<link rel="stylesheet"/);
  return css >= 0 && css < app.index ? marked.slice(0, css) + boot + marked.slice(css) : marked.slice(0, app.index) + boot + marked.slice(app.index);
}

/**
 * Task #348 (rUI theme in Raft Desktop): Hachi opened inside Raft Desktop is drawn in the "rui" theme; everywhere else
 * it stays "hachi". Raft Desktop sends `Raft-Host: desktop` on the app's top-level page loads (not visible to page
 * script); the cloud keeps it in a first-party cookie (Raft's own web-preview storage, so it never reaches the person's
 * browser) for the loads that come without it, and marks the page's <html> (withRaftHostPage). The page itself falls
 * back to Raft Desktop's user agent where neither came (web/src/lib/kit-boot.ts bootRaftHost). Only desktop draws the
 * theme for now; ios and android are parsed but leave the page as it is.
 */
export const RAFT_HOST_HEADER = "Raft-Host";
/** The Raft clients that send RAFT_HOST_HEADER: raft-sdk's RAFT_HOST_PLATFORMS. */
export const RAFT_HOST_PLATFORMS = ["desktop", "ios", "android"] as const;
export type RaftHostPlatform = (typeof RAFT_HOST_PLATFORMS)[number];
/** On <html>: the Raft client the page is shown in ("desktop" only, for now). */
export const RAFT_HOST_ATTR = "data-raft-host";
/** The cookie that remembers a Raft Desktop page load for the loads without the header. Its only value: "desktop". */
export const IN_RAFT_COOKIE = "hachi_in_raft";
/** The cookie's life: a year. */
export const IN_RAFT_COOKIE_MAX_AGE = 31536000;
/** The theme drawn inside Raft Desktop (<html data-theme>), instead of "hachi". */
export const RUI_THEME = "rui";
/**
 * Raft Desktop's user agent marks (its Electron product names: release, canary, preview). Never plain "Electron/":
 * every Electron app has it.
 */
export const RAFT_DESKTOP_UA_MARKS = ["@botiverse/raft-desktop-electron/", "raft-desktop-canary", "raft-desktop-preview"] as const;

/** One Raft-Host value, as raft-sdk's parseRaftHost reads it: trimmed, any case, one of the three; anything else null. */
export function parseRaftHostValue(raw: string | null | undefined): RaftHostPlatform | null {
  if (raw === null || raw === undefined) return null;
  const v = raw.trim().toLowerCase();
  return (RAFT_HOST_PLATFORMS as readonly string[]).includes(v) ? (v as RaftHostPlatform) : null;
}

/** IN_RAFT_COOKIE in a Cookie header, when it says "desktop" exactly; anything else (absent, another value) false. */
export function inRaftCookie(cookieHeader: string | null | undefined): boolean {
  if (!cookieHeader) return false;
  for (const part of cookieHeader.split(";")) {
    const eq = part.indexOf("=");
    if (eq < 0 || part.slice(0, eq).trim() !== IN_RAFT_COOKIE) continue;
    if (part.slice(eq + 1).trim() === "desktop") return true;
  }
  return false;
}

/** The Set-Cookie that remembers Raft Desktop (Secure where the app is on https; never read by the page's script). */
export function inRaftSetCookie(https: boolean): string {
  return `${IN_RAFT_COOKIE}=desktop; Path=/; Max-Age=${IN_RAFT_COOKIE_MAX_AGE}; HttpOnly${https ? "; Secure" : ""}; SameSite=Lax`;
}

/** Whether a user agent is Raft Desktop's (RAFT_DESKTOP_UA_MARKS). */
export function isRaftDesktopUA(ua: string | null | undefined): boolean {
  return !!ua && RAFT_DESKTOP_UA_MARKS.some((m) => ua.includes(m));
}

/**
 * The app's page as shown in Raft Desktop: its first <html> tag says data-theme="rui" (in place of any data-theme it
 * had) and data-raft-host="desktop" (in place of any it had). A page without an <html> tag is left as it is.
 */
export function withRaftHost(html: string): string {
  return html.replace(/<html(?=[\s>])([^>]*)>/i, (_m, attrs: string) => {
    const rest = attrs.replace(/\s+(?:data-theme|data-raft-host)\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)/gi, "");
    return `<html${rest} data-theme="${RUI_THEME}" ${RAFT_HOST_ATTR}="desktop">`;
  });
}

/** appHtmlHeaders' pageFrameSrc (task #305): artifactPageFrameSrc's shape, a scheme, "*." and a lowercase domain, maybe a port. */
const PAGE_FRAME_SRC_RE = /^https?:\/\/\*\.[a-z0-9-]+(?:\.[a-z0-9-]+)*(?::\d{1,5})?$/;

/**
 * WEB_HTML_HEADERS for the app's pages: frames only from Instagram's embeds and X's, nothing else of ours or anyone's
 * (since 2026-11-12 an email is drawn in the page itself); and, besides our own address, one connection: ElevenLabs'
 * speech-to-text (task #296: the Hachi chat's voice input, VOICE_ORIGIN, with a single-use token of ours). HAC-207 PR-7:
 * the stream of Hachi's computer's screen (task #97) is gone with that computer.
 * The end-to-end run (e2e/flow/browser_flow.py) checks that the policy ends with this whole connect-src, in this order.
 * Task #305: `pageFrameSrc` (artifactPageFrameSrc, e.g. "https://*.hachiusercontent.com"), given only while Pages are
 * on, also lets the artifact pane frame the Pages' sandbox. It goes last in frame-src, before connect-src, which stays
 * last. The frame's own navigations are held to frame-src too, so a page cannot take its frame to any other site.
 * Without it the policy is exactly what it was.
 */
export function appHtmlHeaders(o: { pageFrameSrc?: string; frameAncestor?: string } = {}): Record<string, string> {
  // One wildcard host source and nothing else: a ";" or a space would add to the policy, not to frame-src.
  if (o.pageFrameSrc !== undefined && !PAGE_FRAME_SRC_RE.test(o.pageFrameSrc)) throw new Error("bad page frame-src");
  if (o.frameAncestor !== undefined && !isFrameAncestor(o.frameAncestor)) throw new Error("bad frame ancestor");
  const page = o.pageFrameSrc ? ` ${o.pageFrameSrc}` : "";
  const base = o.frameAncestor ? WEB_HTML_HEADERS["Content-Security-Policy"].replace("frame-ancestors 'none'", `frame-ancestors ${o.frameAncestor}`) : WEB_HTML_HEADERS["Content-Security-Policy"];
  const { "X-Frame-Options": xfo, ...rest } = WEB_HTML_HEADERS;
  return { ...rest, ...(o.frameAncestor ? {} : { "X-Frame-Options": xfo }), "Content-Security-Policy": `${base}; frame-src ${INSTAGRAM_EMBED_ORIGIN}/ ${X_EMBED_ORIGIN}/embed/ ${HACHI_BROWSER_LIVE_ORIGIN}/${page}; connect-src 'self' ${VOICE_ORIGIN}` };
}


/**
 * On the file preview's own files (/preview.js, /pdfjs/*). The page's CSP is not changed for them: a worker from
 * 'self' falls under its script-src 'self'. A worker takes its CSP from its own response, not the page's, so this
 * holds pdf.js's workers, which parse hostile bytes, to no more than the page: nothing runs but our files, no eval
 * and no WebAssembly, and nothing is asked of anyone but us.
 */
export const PREVIEW_ASSET_CSP = "default-src 'none'; script-src 'self'; connect-src 'self'";

export function isPreviewAsset(pathname: string): boolean {
  return pathname === "/preview.js" || pathname.startsWith("/pdfjs/");
}

/**
 * On an HTML page's response, Server-Timing: no live session came with this request. All the first frame may know before /api/me says more: a word, not a fact about anyone, and it opens nothing (it only keeps a frame for the signed-in from being drawn). The page reads it from its navigation's timing entry: no cookie, nothing in the page, the CSP as it is.
 */
export const NO_SESSION_TIMING = "jinbox-no-session";
/**
 * Whether the page is sent before its session is looked up (:#577, 2026-12-22), with nothing said:
 * the inbox's own address and nothing after it, asked for with a session's cookie. Its first frame holds no chat, name or
 * address, and /api/me decides. Every other page is looked up first: Hachi's chats draw their kept titles before /api/me.
 */
export const sentBeforeSession = (pathname: string, search: string, cookie: string | null | undefined): boolean => pathname === WEB_PAGES.inbox && search === "" && !!cookie;

// ---- session cookies ----
// Two kinds, two names, two server-side stores (or a stored kind that is checked): the web surface
// reads only the human cookie, /api/raft/actions/* only the agent cookie, and authorizeSurface()
// refuses the wrong principal type on each. The agent cookie keeps Path=/ (required by the
// __Host- prefix, and what the Raft CLI is known to send to action URLs); the name and the
// server-side kind check keep it off the web surface.

export type SessionKind = "human" | "agent";

const COOKIE_VALUE_RE = /^[A-Za-z0-9_-]{1,256}$/;
const MAX_AGE_CAP: Record<SessionKind, number> = { human: HUMAN_SESSION_ABSOLUTE_SECONDS, agent: AGENT_SESSION_MAX_AGE_SECONDS };

/** `__Host-` (Secure, Path=/, no Domain) on https so sibling subdomains cannot set or shadow it; plain name on loopback http dev. */
export function sessionCookieName(origin: string, kind: SessionKind = "human"): string {
  if (kind !== "human" && kind !== "agent") throw new Error("invalid session kind");
  const base = kind === "human" ? "jinbox_session" : "jinbox_agent";
  return canonicalOrigin(origin).startsWith("https:") ? `__Host-${base}` : base;
}

/** Max-Age may not exceed the kind's cap (agents AGENT_SESSION_MAX_AGE_SECONDS, humans HUMAN_SESSION_ABSOLUTE_SECONDS). */
export function sessionCookie(origin: string, value: string, maxAgeSeconds: number, kind: SessionKind = "human"): string {
  if (!COOKIE_VALUE_RE.test(value)) throw new Error("invalid session cookie value");
  const name = sessionCookieName(origin, kind);
  if (!Number.isSafeInteger(maxAgeSeconds) || maxAgeSeconds < 0 || maxAgeSeconds > MAX_AGE_CAP[kind]) throw new Error("invalid max-age");
  const secure = canonicalOrigin(origin).startsWith("https:");
  return `${name}=${value}; Path=/; HttpOnly; SameSite=Lax${secure ? "; Secure" : ""}; Max-Age=${maxAgeSeconds}`;
}

export function expiredSessionCookie(origin: string, kind: SessionKind = "human"): string {
  const secure = canonicalOrigin(origin).startsWith("https:");
  return `${sessionCookieName(origin, kind)}=; Path=/; HttpOnly; SameSite=Lax${secure ? "; Secure" : ""}; Max-Age=0`;
}

// ---- browser-side cache (plan 2.5: instant open) ----

/**
 * Any IndexedDB / localStorage entry is keyed by the account's user id (/api/me user.id). The UI
 * keeps cached data only while /api/me returns the same id (shouldKeepLocalCache), and wipes it on
 * logout, on any 401, and on a mismatch, before rendering anything from it.
 */
export function localCacheKey(sub: string, key: string): string {
  if (typeof sub !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(sub)) throw new Error("invalid sub");
  if (typeof key !== "string" || !/^[a-z0-9_.:-]{1,128}$/i.test(key)) throw new Error("invalid cache key");
  return `jinbox:v1:${sub}:${key}`;
}

export function shouldKeepLocalCache(cachedSub: string | null, meSub: string | null): boolean {
  return typeof cachedSub === "string" && cachedSub.length > 0 && cachedSub === meSub;
}

// ---- WebSocket upgrade Origin checks ----

/**
 * CORS does not protect WebSockets and SameSite=Lax cookies ride on same-site upgrades, so a page
 * on a sibling subdomain could open /live as the owner. /live: Origin must equal the app origin
 * exactly. /connect: the connector (not a browser) authenticates with a Bearer token and may omit
 * Origin, but a present Origin must still be the app origin. Reject with 403 otherwise.
 */
export function isAllowedUpgradeOrigin(path: "live" | "connect", origin: string | null, appOrigin: string): boolean {
  const app = canonicalOrigin(appOrigin);
  if (origin === null || origin === undefined) return path === "connect";
  return origin === app;
}

export function webActionPath(action: ActionName): string {
  return `/api/actions/${action}`;
}

/** `{ok:true, data}` or `{ok:false, error}`; HTTP status follows httpStatusForError. */
export function apiResponse<T>(data: Schema<T>) {
  return discriminated("ok", {
    true: object({ ok: literal(true), data }),
    false: object({ ok: literal(false), error: errorBody }),
  });
}

const name = nullable(string({ min: 0, max: 200 }));
/** hello.capabilities as the web sees them (CAPABILITIES values). */
export const connectorCapabilities = array(string({ min: 1, max: 64, pattern: /^[a-z0-9._-]+$/ }), { max: 32 });

export const meResponse = object({
  /** The account (task #13): its id, name and sign-in email. */
  user: object({ id: accountUserID, name, email: accountEmail }),
  /** The account's Raft connection (agents need it), or null. */
  raft: nullable(object({ serverSlug: string({ min: 1, max: 100 }), handle: nullable(string({ min: 1, max: 64 })) })),
  /** Its Hachi workspace's connection (task #38): apart from Raft's, either or both. Absent: none, or an older cloud. */
  workspace: optional(object({ serverSlug: string({ min: 1, max: 100 }), handle: nullable(string({ min: 1, max: 64 })) })),
  flags: userFlags,
  device: nullable(
    object({
      id: ownId,
      name: string({ min: 1, max: MAX_DEVICE_NAME_LENGTH }),
      online: boolean(),
      lastSeenAt: nullable(isoDateTime()),
      connectorVersion: nullable(versionString),
      /** What the online connector can do (its hello.capabilities, e.g. "attachments.v1"); absent while it is offline. */
      capabilities: optional(connectorCapabilities),
      /** Task #293, only with ME_DEVICE_KIND_HEADER: what the device is (pairing.ts DEVICE_KINDS). Absent: a cloud or a request from before (hosting.ts deviceKindOf). */
      kind: optional(deviceKind),
      /** Task #293, only with ME_DEVICE_KIND_HEADER: the oldest connector this cloud supports (hosting.ts MIN_CONNECTOR_VERSION). */
      minVersion: optional(versionString),
    }),
  ),
  pendingApprovals: integer({ min: 0, max: 10_000 }),
  /** Settings > Feedback is set up on this cloud (Hands configured: cloud feedback.ts). Absent or false: the page shows no way to it. Added 2026-11-09. */
  feedback: optional(boolean()),
  /** The agent island (web/src/ui/agent-island.tsx) is on for this cloud (Worker var AGENT_ISLAND = "on"; task #113, 2026-11-22). Absent or false: the old full-width agent pill. */
  agentIsland: optional(boolean()),
  /** The account's plan (task #105, added 2026-11-21: plans.ts). Absent: a cloud from before plans. */
  plan: optional(plan),
  /** When that plan ends, the deployment's default applies after it (added 2026-11-22: a tester's plan given until a date); null or absent: it does not end. */
  planEndsAt: optional(nullable(isoDateTime())),
  /**
   * Task #293: when a Free account's cloud inbox stops (14 days after the page first said so: cloud fleet.ts
   * FREE_CLOUD_GRACE_MS). Only with ME_DEVICE_KIND_HEADER; null or absent: it does not stop. The page reads it in one
   * place (web lib/store.ts cloudInboxEndsAt).
   */
  cloudInboxEndsAt: optional(nullable(isoDateTime())),
  /** The account's profile picture from its Google sign-in (plans.ts profilePicture); null: none (an email code's account, or not kept yet). */
  picture: optional(nullable(profilePicture)),
  /**
   * Task #365, only with PICTURE_AT_HEADER: when the person uploaded their own picture, shown in place of `picture`; null:
   * none. Absent: this cloud cannot keep one (no bucket: the page offers no upload), or the client did not ask.
   */
  pictureAt: optional(pictureAt),
  /** Hachi's own agent is open to this account (task #123, 2026-11-23): the Worker var HACHI_AGENT_ON ("on": every Enterprise account; "team": the Enterprise accounts in HACHI_AGENT_TEAM; HAC-207: Enterprise only, no plan has it). Absent or false: the web shows nothing of it. */
  hachiAgent: optional(boolean()),
  /** Each active draft request's metadata (added 2026-11-03), from the cloud alone: what a chat's first frame needs of them, with the account confirmed and nothing read from the computer. Absent: a cloud that does not say yet; list_drafts then has the first word. */
  drafts: optional(array(draftMeta, { max: MAX_ACTIVE_DRAFTS })),
  /** Task:#542, only with ME_SPACES_HEADER: the person's spaces, their default one first. */
  spaces: optional(array(meSpace, { min: 1, max: ME_SPACES_MAX })),
  /** Task:#542, only with ME_SPACES_HEADER: the space this request worked in (SPACE_HEADER, or the default). */
  activeSpace: optional(accountUserID),
});

export const deviceView = object({
  id: ownId,
  name: string({ min: 1, max: MAX_DEVICE_NAME_LENGTH }),
  createdAt: isoDateTime(),
  lastSeenAt: nullable(isoDateTime()),
  revoked: boolean(),
  online: boolean(),
  connectorVersion: nullable(versionString),
  platform: nullable(object({ os: string({ min: 1, max: 32 }), arch: string({ min: 1, max: 32 }) })),
});
export const devicesResponse = object({ items: array(deviceView, { max: 100 }) });
export const revokeDeviceResponse = object({ revoked: literal(true) });

/**
 * Where the owner is signed in (added 2026-11-14, Settings > Privacy & Security): one of the account's live
 * sessions. `device` is a coarse name made at sign-in from the browser's own words ("Hachi app on iPhone", "Safari on
 * Mac"), never the user agent itself or an address; null for a session from before it was kept. `current`: this one.
 */
export const sessionView = object({
  id: ownId,
  device: nullable(string({ min: 1, max: 64 })),
  signedInAt: isoDateTime(),
  lastActiveAt: isoDateTime(),
  current: boolean(),
});
export const sessionsResponse = object({ items: array(sessionView, { max: 100 }) });
/** How many sessions were signed out (endSession: 1, or 0 when it had ended already; endOtherSessions: every other one). */
export const endSessionsResponse = object({ ended: integer({ min: 0, max: 100 }) });

/** Waiting ones (at most MAX_PENDING_APPROVALS_PER_ROOM) and kept decided ones (at most APPROVAL_DONE_MAX). */
export const approvalsResponse = object({ items: array(approvalView, { max: MAX_PENDING_APPROVALS_PER_ROOM + APPROVAL_DONE_MAX }) });
/** What the owner changed before approving: the send card's edits (send-card.ts askEdits). */
export const approvalEdits = askEdits;
export const approvalDecisionRequest = object({ decision: enumOf(["approve", "deny"] as const), edits: optional(approvalEdits) });
export const approvalBatchRequest = object({ decisions: array(object({ id: ownId, decision: enumOf(["approve", "deny"] as const), edits: optional(approvalEdits) }), { min: 1, max: MAX_APPROVAL_BATCH }) });
/** One per decision, in order: the request's view, or why that one was refused (the others still went through). */
export const approvalBatchResponse = object({ results: array(object({ id: ownId, approval: optional(approvalView), error: optional(errorBody) }), { max: MAX_APPROVAL_BATCH }) });

/** Metadata only: never params, message text, chat names/ids or media. */
export const auditEntry = object({
  at: isoDateTime(),
  actor: object({ type: enumOf(["human", "agent", "connector", "system"] as const), id: string({ min: 1, max: 128 }), name }),
  /** Catalogue action name or a lifecycle verb like login, pair, revoke, approval.approve. */
  action: string({ min: 1, max: 64, pattern: /^[a-z][a-z0-9_.]*$/ }),
  ok: boolean(),
  errorCode: optional(errorCode),
  approvalID: optional(ownId),
  /** approval.approve: the owner changed the text before approving (which text is never said). */
  edited: optional(boolean()),
  durationMs: optional(integer({ min: 0, max: 86_400_000 })),
  /**
   * Task #508: an agent's call: from its request's arrival at the cloud to the start of `durationMs` (the sign-in, the
   * account, the way to the room, the gate). Only to a client that asked (`?timing=1`), as `for` below.
   */
  cloudMs: optional(integer({ min: 0, max: 86_400_000 })),
  /**
   * HAC-109 step 5: the person an agent's action was for (who started the request it ran in). Only in an answer to a
   * client that asked (`?who=1`: a page or iPhone build from before parses strictly), and only where it was kept: a
   * person's own row, the connector's, and an agent's row from before HAC-109 have none.
   */
  for: optional(object({ id: string({ min: 1, max: 128 }), name })),
});
export const auditResponse = object({ items: array(auditEntry, { max: 100 }), nextCursor: nullable(cursor()) });

// ---- /live ----

const epochMs = integer({ min: 0, max: Number.MAX_SAFE_INTEGER });

export const liveServerMessage = discriminated("type", {
  /** First message after connect. */
  snapshot: object({
    type: literal("snapshot"),
    online: boolean(),
    lastSeenAt: nullable(isoDateTime()),
    connectorVersion: nullable(versionString),
    beeper: nullable(beeperHealth),
    pendingApprovals: integer({ min: 0, max: 10_000 }),
    /** The online connector's capabilities (added 2026-10-29: the web hides what it cannot do). */
    capabilities: optional(connectorCapabilities),
  }),
  /** Connector connected or disconnected. On online=true after offline, refetch what is on screen. */
  presence: object({ type: literal("presence"), online: boolean(), lastSeenAt: nullable(isoDateTime()), capabilities: optional(connectorCapabilities) }),
  /** A connector event relayed as-is (metadata only). */
  event: object({ type: literal("event"), event: eventFrame }),
  /** An approval was created or changed. */
  approval: object({ type: literal("approval"), approval: approvalView }),
  /**
   * An ask (send-card.ts) was made or changed: its whole view, words included, only to the people who may see it. Sent
   * next to the old `approval` / `draft` message for the same change. A page from before this drops the message.
   */
  ask: object({ type: literal("ask"), ask: askView }),
  pong: object({ type: literal("pong"), t: epochMs }),
  /** The room dropped connector events (rate limit): refetch what is on screen. */
  resync: object({ type: literal("resync"), reason: enumOf(["events_dropped"] as const) }),
  /**
   * A chat's snooze changed (added 2026-10-28). reason "snoozed": set or moved, `until` is when it
   * comes back. Otherwise it was cleared (`until` null): "due" (back, unarchived and marked unread),
   * "early" (someone wrote: back the same way), "unsnoozed", "unarchived" (moved back to the inbox
   * another way), "dropped" (could not be brought back: the chat is gone).
   */
  snooze: object({ type: literal("snooze"), chatID, until: nullable(isoDateTime()), reason: enumOf(SNOOZE_REASONS) }),
  /**
   * A draft request was made or changed (added 2026-10-28): metadata only. When `status` is
   * drafted the page reads the draft with list_drafts {chatID}.
   */
  draft: object({ type: literal("draft"), request: draftMeta }),
  /** The allowed agents or the agent directory changed (Settings > Agents in another tab). */
  draft_agents: object({ type: literal("draft_agents") }),
  /**
   * A delegation request was made or changed (added 2026-10-29): metadata only (the channel, the
   * task number once the agent reported it). The page reads an open one's instruction with
   * list_delegations {chatID}.
   */
  delegation: object({ type: literal("delegation"), request: delegationMeta }),
  /**
   * A request's story changed (stories.ts, added 2026-11-15: a progress note, an agent's question, the owner's answer):
   * the page reads it again with list_request_stories {chatID}. A page from before this drops the message.
   */
  story: object({ type: literal("story"), chatID, key: storyKey }),
  /**
   * The owner's own chat with Hachi changed (task #98, hachi-chat.ts: a message, a turn began or ended): the page reads it
   * again with get_hachi_chat. Nothing else in it. A page from before this drops the message. HAC-102: a pup's session's
   * chat changed: `pup` and `session` name it (the page reads that one); Hachi Main's message never has them, so a page or
   * iPhone build from before reads Main as ever and drops a session's message (it shows no sessions).
   */
  hachi_chat: object({ type: literal("hachi_chat"), ...hachiChatAt }),
  /**
   * HAC-93: Hachi's answer while it is written (a turn of the owner's own chat with Hachi): the whole text so far, each
   * time, with `n` counting up within the turn (a page keeps the highest it saw). Kept nowhere: the room passes it on to
   * the pages that are open and forgets it; the answer the chat keeps is the finished one (hachi_chat, then
   * get_hachi_chat). A page from before this drops the message and shows the answer when it is finished, as before.
   */
  hachi_writing: object({ type: literal("hachi_writing"), requestId: hachiChatRequestID, n: integer({ min: 0, max: 1_000_000 }), text: text({ min: 0, max: HACHI_CHAT_WRITING_MAX }), ...hachiChatAt }),
  /**
   * Task #510: the message of a hub turn being written now, on its own (it comes after its turn's hachi_writing, which
   * stays as it was): its `index` in the turn (hachiChatMessage.parts: the saved answer's part of that index), all its
   * text so far, and `at`, the room's time it began (set once: the saved part has the same). `n` is its hachi_writing's: a
   * page keeps the highest it saw of each index, and forgets them when the turn ends. Kept nowhere. A page from before
   * this drops the message, and reads the turn's words from hachi_writing as before.
   */
  hachi_part: object({ type: literal("hachi_part"), requestId: hachiChatRequestID, n: integer({ min: 0, max: 1_000_000 }), index: integer({ min: 0, max: HACHI_CHAT_PARTS_MAX - 1 }), at: isoDateTime(), text: text({ min: 0, max: HACHI_CHAT_WRITING_MAX }), ...hachiChatAt }),
  /**
   * The owner's Vault changed (task #173 part C, vault.ts: a file or a folder written or deleted, by someone in another tab
   * or by Hachi's own agent): a page showing the Vault reads it again. Nothing else in it, and only an Enterprise account's
   * room ever sends it. A page from before this drops the message.
   */
  vault: object({ type: literal("vault") }),
  /** Task #202: the owner's artifacts changed (a version became ready, one was deleted): the page reads list_hachi_artifacts again. HAC-102: `pup` and `session` name a pup's session's artifacts; Hachi Main's message never has them. A page from before this drops the message. */
  artifacts: object({ type: literal("artifacts"), ...hachiChatAt }),
  /** Task #223: the Context list of the owner's chat with Hachi changed (a read, or the chat cleared): the page reads list_hachi_context again. HAC-102: `pup` and `session` name a pup's session's list; Hachi Main's message never has them. A page from before this drops the message. */
  hachi_context: object({ type: literal("hachi_context"), ...hachiChatAt }),
  /**
   * HAC-102: the owner's pups or their sessions changed (one made, renamed or deleted, a session got its title): the page
   * reads list_pups again. Nothing else in it. A page from before this drops the message.
   */
  hachi_pups: object({ type: literal("hachi_pups") }),
  /**
   * The owner's preferences changed on another device (task #140, get_prefs): the page reads them again. Nothing else
   * in it. A page from before this drops the message.
   */
  prefs: object({ type: literal("prefs") }),
  /**
   * Task #344: the workspace's answer to "Allow Hachi to use AI?" changed (set_ai_consent; not allowed also turned sorting
   * and Hachi's own agent off): the page reads get_ai_consent again, and those two. Nothing else in it. A page from
   * before this drops the message.
   */
  ai_consent: object({ type: literal("ai_consent") }),
  /** Changes to the inbox ("sync.v1", added 2026-11-06): the connector's `sync` frame relayed as-is (sync.ts). */
  sync: syncFrame,
  // --- dynamic delegation (triage) ---
  /**
   * A chat got a new label from the classifier, or the owner changed it (added 2026-11-15, triage.ts):
   * metadata only, to the owner's pages.
   */
  triage: object({ type: literal("triage"), ...triageLiveFields }),
  /**
   * v2 (HAC-118, added 2026-12-03, triage.ts): a chat's v2 view changed (where its newest message went, noise, needs a
   * reply), metadata only, to the owner's pages. Sent before the v1 `triage` frame for the same change, with the same `at`.
   * A page from before this drops the message.
   */
  triage_route: object({ type: literal("triage_route"), ...triageRouteLiveFields }),
  /**
   * The owner's pins or rules changed (added 2026-11-16, triage.ts): the page reads them again
   * (list_triage_pins, get_triage_rules). Nothing else in it. A page from before this drops the message.
   * v2 (HAC-118): "pins" also covers the Overrides (list_triage_overrides); "routing" (get_triage_routing) is dropped by an older page.
   */
  triage_taught: object({ type: literal("triage_taught"), what: enumOf(TRIAGE_TAUGHT) }),
  // --- read marks (HAC-65) ---
  /**
   * The owner set read marks (added 2026-11-15, read-marks.ts): the marks just set, to the owner's
   * pages so other tabs follow. A page from before this drops the message.
   */
  readMarks: object({ type: literal("readMarks"), ...readMarksLiveFields }),
  /**
   * Task #289 (added 2026-12-01): the owner read whole lists (Mark all read on All chats or an app's list): the list marks
   * just set (read-marks.ts), to the owner's pages. A page from before this drops the message (it never asked for them).
   */
  readLists: object({ type: literal("readLists"), ...readListsLiveFields }),
  /**
   * Task #602 (chat-drafts.ts): a person's unsent words changed on one of their devices: those chats, to that person's own
   * pages. A page from before this drops the message.
   */
  chatDrafts: object({ type: literal("chatDrafts"), ...chatDraftsLiveFields }),
  /**
   * Contract B (2026-12-11): the workspace's picked Google Sheets or their proposals changed (a pick, a removal, a
   * proposal made, answered or ended): the page reads list_sheet_sources and list_sheet_proposals again. Nothing else in
   * it; to every person's pages of the workspace. A page from before this drops the message.
   */
  sheets: object({ type: literal("sheets") }),
  // --- Hachi on the company's machine (hachi-hub.ts) --- only to a workspace whose hub is on (switch and daemon key);
  // a page from before drops each of them, and hachi_writing, story and hachi_chat still come as ever.
  /** A hub turn's state as it changes (queued, running, waiting, ended with why): what the page shows in place of its own timer. */
  hachi_turn: object({ type: literal("hachi_turn"), ...hachiTurnLiveFields, ...hachiChatAt }),
  /** A step of a hub turn as it happens (a tool of Hachi's, a command, an edit, a web search): no refetch needed. */
  hachi_step: object({ type: literal("hachi_step"), ...hachiStepLiveFields, ...hachiChatAt }),
  /** The machine connected or went away, its model's state changed, or another machine tried its key; also right after `snapshot` (the page's sign that the hub is on). */
  hachi_daemon: object({ type: literal("hachi_daemon"), ...hachiDaemonLiveFields }),
  /**
   * T-B2 stage 2 (added 2026-12-12): the Owner's ChatGPT sign-in on the machine (its code, then its end), to the Owner's
   * pages only, and in the Owner's snapshot while a code is open. A page from before this drops the message.
   */
  hachi_daemon_login: object({ type: literal("hachi_daemon_login"), ...hachiDaemonLoginLiveFields }),
});

export const liveClientMessage = discriminated("type", {
  ping: object({ type: literal("ping"), t: epochMs }),
});

export type MeResponse = Infer<typeof meResponse>;
export type DeviceView = Infer<typeof deviceView>;
export type DevicesResponse = Infer<typeof devicesResponse>;
export type SessionView = Infer<typeof sessionView>;
export type SessionsResponse = Infer<typeof sessionsResponse>;
export type EndSessionsResponse = Infer<typeof endSessionsResponse>;
export type ApprovalsResponse = Infer<typeof approvalsResponse>;
export type ApprovalDecisionRequest = Infer<typeof approvalDecisionRequest>;
export type ApprovalEdits = Infer<typeof approvalEdits>;
export type ApprovalBatchRequest = Infer<typeof approvalBatchRequest>;
export type ApprovalBatchResponse = Infer<typeof approvalBatchResponse>;
export type AuditEntry = Infer<typeof auditEntry>;
export type AuditResponse = Infer<typeof auditResponse>;
export type LiveServerMessage = Infer<typeof liveServerMessage>;
export type LiveClientMessage = Infer<typeof liveClientMessage>;

const MAX_LIVE_CLIENT_BYTES = 4096;
type LiveResult<T> = { ok: true; value: T } | { ok: false; message: string; issues?: Issue[] };

function parseJsonMessage<T>(schema: Schema<T>, text: string, maxChars: number): LiveResult<T> {
  if (typeof text !== "string" || text.length > maxChars) return { ok: false, message: "message too large" };
  let json: unknown;
  try {
    json = JSON.parse(text);
  } catch {
    return { ok: false, message: "not JSON" };
  }
  const r = parse(schema, json);
  return r.ok ? r : { ok: false, message: formatIssues(r.issues), issues: r.issues };
}

export function parseLiveServerMessage(text: string): LiveResult<LiveServerMessage> {
  return parseJsonMessage(liveServerMessage, text, MAX_FRAME_BYTES);
}

export function parseLiveClientMessage(text: string): LiveResult<LiveClientMessage> {
  return parseJsonMessage(liveClientMessage, text, MAX_LIVE_CLIENT_BYTES);
}
