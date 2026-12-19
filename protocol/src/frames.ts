// Connector <-> cloud WebSocket frames (wss://<app>/connect).
// The connector authenticates the upgrade request with `Authorization: Bearer <deviceToken>`
// and sends `hello` first; the cloud answers `welcome` (or closes with a CLOSE_CODES value).
import {
  array,
  base64,
  boolean,
  discriminated,
  enumOf,
  formatIssues,
  integer,
  isoDateTime,
  jsonObject,
  jsonValue,
  literal,
  nullable,
  object,
  optional,
  parse,
  refine,
  string,
  type Infer,
  type Issue,
  type Result,
} from "./schema.ts";
import { CONNECTOR_ACTION_NAMES } from "./actions.ts";
import { errorBody, type ErrorCode } from "./errors.ts";
import { accountHealth, beeperHealth, chatID, messageID, networkName, ownId, userID, versionString } from "./model.ts";
import { syncFrame, syncOpId } from "./sync.ts";
import {
  MAX_ACCOUNTS,
  MAX_CHUNKS,
  MAX_CHUNK_BASE64_LENGTH,
  MAX_CHUNK_BYTES,
  MAX_EVENT_IDS,
  MAX_FRAME_BYTES,
  MAX_MEDIA_BYTES,
  MAX_NAME_LENGTH,
  MAX_REQUEST_ID_LENGTH,
  MAX_TYPING_PEOPLE,
  MEDIA_MAX_TOTAL_MS,
  MEDIA_MIN_BYTES_PER_SECOND,
  MEDIA_TIMEOUT_MS,
  MEDIA_WINDOW_CHUNKS,
  RECONNECT_MAX_MS,
  RECONNECT_MIN_MS,
} from "./limits.ts";

export const requestId = string({ min: 1, max: MAX_REQUEST_ID_LENGTH, pattern: /^[A-Za-z0-9_-]+$/, format: "request-id" });
const epochMs = integer({ min: 0, max: Number.MAX_SAFE_INTEGER });
const JSON_LIMITS = { maxDepth: 32, maxKeys: 50_000 };

// ---- connector -> cloud ----

/**
 * Values for hello.capabilities. "media.v1": get_media streams chunks under ack flow control
 * (ChunkWindow). "gmail.v1": the connector runs Gmail accounts (gmail_connect, compose_email, Gmail chats).
 * "drafts.v1": the connector keeps draft requests' texts (draft_store_put / _get / _set_text / _delete).
 * "delegations.v1": its request store also takes delegation requests (dlg_ ids) in draft_store_put / _get / _delete.
 * "attachments.v1": it keeps uploads (upload_store_*, discard_upload), sends them (send_message /
 * compose_email attachmentId) and keeps one with a draft (draft_store_set_text attachmentId).
 * "viewers.v1" (added 2026-10-31): it takes the cloud's `viewers` frame (how many browser /live
 * sockets are open) and polls Gmail faster while one is.
 * "list-source.v1" (added 2026-10-31): list_chats takes `source` (beeper or gmail, first page only).
 * "email-html.v1" (added 2026-11-04): it answers get_email_html, so the owner's page can show an email's HTML.
 * "chat-login.v1" (added 2026-11-05): it lists J-Inbox's chat apps and connects, reconnects them through Beeper's own sign-in
 * (chat_apps, chat_login_start, chat_login_poll, chat_login_submit, chat_login_cancel), and status leaves out Beeper's own
 * account and its network.
 * "chat-login-website.v1" (added 2026-11-12, HAC-55): chat_login_start takes appWindow, a website sign-in then comes back as
 * a website step for the iPhone app to show, and chat_login_website takes what the app collected.
 * "chat-login-request.v1" (added 2026-11-16, task #16): chat_login_start takes appRequests, the sign-in's own requests to the
 * chat app then come back as request steps for the iPhone app to make, and chat_login_request takes each answer. Only a
 * connector on hachi-bridged says it.
 * Gone (2026-11-08, task #10): "noise.v1" and "noise-senders.v1", Noise was taken out; a connector that still says them is not asked.
 * "sync.v1" (added 2026-11-06, task #57): it keeps the inbox materialized and numbered (sync.ts): it answers sync_pull,
 * sends `sync` frames, and puts a request's opId on the changes it causes.
 * "media-resolve.v1" (added 2026-11-12): it answers resolve_media (a shared Instagram reel's own video, through the owner's
 * session). Only a connector on hachi-bridged says it.
 * "reel-stream.v1" (added 2026-11-12): it answers reel_stream (a shared Instagram reel's link on Instagram's CDN, for the
 * owner's page or app to stream). Only a connector on hachi-bridged says it.
 * "pin.v1" (added 2026-11-12): it answers pin_chat (the owner pins a chat to the top of their lists, or unpins it: a flag
 * kept on the owner's computer, the network not told). Only a connector on hachi-bridged says it.
 * "media-lanes.v1" (added 2026-11-11): it streams MAX_MEDIA_STREAMS_TOTAL downloads at once (not only
 * MAX_CONCURRENT_MEDIA_STREAMS), and they do not count toward its MAX_INFLIGHT_REQUESTS: the room gives each lane its own streams (media-lanes.ts).
 * "upload-hold.v1" (added 2026-11-18, task #47): it answers upload_store_hold (an agent's own upload kept with its
 * compose_email approval until the owner decides, at most 7 days), so an agent may attach a file to a new email.
 * "draft-recipient-preview.v1" (task #132): it answers draft_recipient_preview for the room's owner notification.
 * "email-forward.v1" (task #181): it answers forward_email and send_message's replyAll false (Gmail). The web shows
 * Forward and Reply (to the sender only) only for such a computer.
 * "typing.v1" (task #239): it takes the cloud's `typing_ok` frame, and sends `typing` events only once that came on the
 * socket (a cloud that never says it, an older one, would close the socket on the unknown kind).
 * "gmail-folders.v1" (task #356): Gmail threads carry mailCategory and mailLabels (mail.ts), list_chats takes mailFolder and
 * mailInbox (a Gmail folder of one address or all of them; Hachi's Inbox per the owner's Show in Inbox), and it answers
 * email_label (star, trash, spam and their way back). The web shows the folders and those actions only for such a computer.
 * "gmail-unsubscribe.v1" (task #356): emails carry `unsubscribe` (their List-Unsubscribe) and it answers email_unsubscribe
 * (RFC 8058's one-click POST, or the mailto: email, from the owner's computer, which holds the Gmail token).
 * "gmail-drafts.v1" (task #356, mail-compose.ts): it answers email_draft_save, email_draft_get and email_draft_delete (real
 * Gmail drafts), send_message and compose_email take mailDraftId and dropFiles (send that draft), it mirrors agents' email
 * drafts into Gmail's Drafts (draft_store_set_text; draft_store_delete deletes the mirror), and draft_store_get takes `mail`.
 * "gmail-compose.v1" (task #356): send_message, compose_email and forward_email take bcc and attachmentIds (several files),
 * send_message takes to and cc (a Gmail reply's own recipients), and it answers mail_recipients (recipient suggestions).
 * "mail-signature.v1" (task #507): it puts the owner's Gmail signature under every email it sends from that account, and
 * answers mail_signature (the signature as text, for the page to show before a send). The page asks only a computer that says it.
 * "read-up-to.v1" (task #508): list_chats and unread_summary take skipReadUpTo (actions.ts, a cloudParam: the owner's list
 * marks, read-marks.ts), and it leaves out the chats a Mark all read in HACHI already made read (Gmail is asked with after:,
 * so the older threads are never listed). The cloud sends skipReadUpTo only to a computer that says it: an older one refuses
 * the unknown param (BAD_PARAMS). A connector leaves it out of a hello to a cloud that takes only HELLO_CAPABILITIES_BEFORE.
 * "read-up-to.v2" (task #508, HAC-231): all "read-up-to.v1" says, and list_chats takes pageLimit
 * (actions.ts, a cloudParam: a page of up to MAX_WALK_PAGE_LIMIT chats the cloud asks for itself). It takes v1's place in the
 * hello, so the hello says no more than before; the cloud still takes v1 (READ_UP_TO_V1) from an older computer, and asks it
 * pages of MAX_PAGE_LIMIT as before.
 * "read-up-to.v3" (task #508, cloud-1; CAPABILITIES.readUpTo now): all "read-up-to.v2" says, and list_chats takes skipReadChats
 * (actions.ts, a cloudParam: the owner's own read marks of chats, read-marks.ts chatReadUpTo), and leaves out the chats they
 * read while it builds the page (Gmail and the chat apps; an Outlook mailbox lists as before), so the cloud need not ask for
 * more pages to fill an agent's unread list. It takes v2's place in the hello (a new name beside it would be a 33rd for a
 * hosted inbox, which a cloud from before refuses: HELLO_CAPABILITIES_BEFORE); the cloud still takes v2 (READ_UP_TO_V2) and v1
 * from an older computer, and asks it as before.
 * "outlook.v1" (HAC-152) enables direct primary mailboxes. "outlook-inventory.v1" answers the Worker's complete
 * directory check. "outlook-draft-key.v1" accepts the editor's creation key. "upload-release.v1" checks a single
 * upload's approvalId before deletion, including after a lost hold response.
 * "chat-login-mac-window.v1" (task #414): a cloud-like inbox (`j-inbox hosted run`) that opens a website sign-in in a window
 * on the Mac it runs on, as a Mac's connector always did: chat_login_start with macWindow true then answers a `browser` step,
 * and the site's values go from that window to the bridge, on the Mac's own network. Only the self-hosted Mac app says it
 * (hosting/mac, which brings the window); never Hachi's cloud, Linux or Docker. A Mac's own connector (`j-inbox run`) has
 * the window without saying it (the page gives it macWindow already).
 * "outlook-unread-list.v1" (task #508): an Outlook mailbox's unread list (list_chats {inbox: "primary", unreadOnly: true}, no
 * folder) in the cloud's walk (its pages, with pageLimit) ends: it is the chats unread_summary counts, read from what the computer
 * has synced (no Microsoft Graph page), newest first, and says hasMore false at its end. Everyone else's (no pageLimit: the
 * owner's, triage's, an agent's own) pages Graph as before. The cloud lists unread first (room.ts relayInner walkFirst) on a computer with
 * an Outlook mailbox only when it says this (room-read-marks.ts unreadListEnds). Said with "outlook.v1"; a connector leaves
 * it out first of a hello to a cloud that takes only HELLO_CAPABILITIES_BEFORE, which never reads it.
 */
export const CAPABILITIES = { media: "media.v1", gmail: "gmail.v1", outlook: "outlook.v1", outlookInventory: "outlook-inventory.v1", outlookDraftKey: "outlook-draft-key.v1", drafts: "drafts.v1", delegations: "delegations.v1", attachments: "attachments.v1", viewers: "viewers.v1", listSource: "list-source.v1", uploadRead: "upload-read.v1", emailHtml: "email-html.v1", chatLogin: "chat-login.v1", chatLoginWebsite: "chat-login-website.v1", chatLoginRequest: "chat-login-request.v1", sync: "sync.v1", mediaLanes: "media-lanes.v1", mediaResolve: "media-resolve.v1", reelStream: "reel-stream.v1", pin: "pin.v1", uploadHold: "upload-hold.v1", uploadRelease: "upload-release.v1", draftRecipientPreview: "draft-recipient-preview.v1", emailForward: "email-forward.v1", typing: "typing.v1", gmailFolders: "gmail-folders.v1", gmailUnsubscribe: "gmail-unsubscribe.v1", gmailDrafts: "gmail-drafts.v1", gmailCompose: "gmail-compose.v1", mailSignature: "mail-signature.v1", readUpTo: "read-up-to.v3", chatLoginMacWindow: "chat-login-mac-window.v1", outlookUnreadList: "outlook-unread-list.v1" } as const;

/**
 * Task #508 (HAC-231): what a computer from before "read-up-to.v2" says: it takes skipReadUpTo, not pageLimit. The cloud
 * reads it as v2 without the bigger pages.
 */
export const READ_UP_TO_V1 = "read-up-to.v1";
/**
 * Task #508 (cloud-1): what a computer from before "read-up-to.v3" says: it takes skipReadUpTo and pageLimit, not
 * skipReadChats. The cloud reads it as v3 without the chats' own marks (it leaves those chats out itself, as before).
 */
export const READ_UP_TO_V2 = "read-up-to.v2";

/** hello.capabilities' most (task #508: was 32, which every capability and BRIDGED_CAPABILITY together had reached). */
export const MAX_HELLO_CAPABILITIES = 64;
/**
 * Task #508: what a cloud from before takes in hello.capabilities at most; it refuses a hello with more as an invalid frame
 * (closes with CLOSE_CODES.BAD_FRAME, "Invalid frame.", before any welcome; a connector takes a 4400 there with no reason, which
 * something on the way dropped, as that too). A connector says everything (up to
 * MAX_HELLO_CAPABILITIES), and to a cloud that refused that, at most this many, leaving out first what the cloud does without
 * as before (connector cloud-link.ts HELLO_LEAVE_OUT: "outlook-unread-list.v1", then "read-up-to.v3"), until a connection
 * welcomed with it ends: then everything again.
 */
export const HELLO_CAPABILITIES_BEFORE = 32;

/**
 * In hello.capabilities beside CAPABILITIES (added 2026-11-11), not one of them: the connector's chats go
 * through hachi-bridged (the bridged engine, protocol hosting.ts HOSTED_ENGINES), not Beeper. The page
 * then says nothing about Beeper (no Beeper account, no Beeper limits). Absent: Beeper, as before.
 */
export const BRIDGED_CAPABILITY = "bridged.v1";

export const helloFrame = object({
  type: literal("hello"),
  /** Protocol version the connector speaks. The cloud closes with VERSION_UNSUPPORTED if it cannot serve it. */
  v: integer({ min: 1, max: 1000 }),
  deviceID: ownId,
  connectorVersion: versionString,
  beeperVersion: nullable(versionString),
  platform: object({ os: string({ min: 1, max: 32 }), arch: string({ min: 1, max: 32 }) }),
  /** Connected network display names, e.g. ["WhatsApp","iMessage"]. */
  networks: array(networkName, { max: 50 }),
  /** Optional feature flags for additive evolution, e.g. "media.v1". At most MAX_HELLO_CAPABILITIES (a cloud from before: 32). */
  capabilities: optional(array(string({ min: 1, max: 64, pattern: /^[a-z0-9._-]+$/ }), { max: MAX_HELLO_CAPABILITIES })),
});

export const resFrame = refine(
  object({
    type: literal("res"),
    id: requestId,
    ok: boolean(),
    data: optional(jsonValue(JSON_LIMITS)),
    error: optional(errorBody),
  }),
  (f) => {
    if (f.ok && (f.data === undefined || f.error !== undefined)) return "ok res must carry data and no error";
    if (!f.ok && (f.error === undefined || f.data !== undefined)) return "failed res must carry error and no data";
    return null;
  },
);

export const chunkFrame = refine(
  object({
    type: literal("chunk"),
    id: requestId,
    seq: integer({ min: 0, max: MAX_CHUNKS }),
    data: base64({ max: MAX_CHUNK_BASE64_LENGTH }),
    last: boolean(),
    /** Only on the last chunk: the stream failed part way. */
    error: optional(errorBody),
  }),
  (f) => (f.error && !f.last ? "error is only allowed on the last chunk" : null),
);

const eventTs = isoDateTime();
export const messageEvent = object({
  type: literal("event"),
  kind: literal("message"),
  op: enumOf(["upserted", "deleted"] as const),
  chatID,
  messageIDs: array(messageID, { min: 1, max: MAX_EVENT_IDS }),
  ts: eventTs,
  /**
   * Optional (added 2026-10-28, for snooze's early return): who sent the upserted messages, as far
   * as the connector knows. A time: the newest timestamp among them sent by someone else (not the
   * owner). null: none was (the owner's own sends, their status updates). Absent: not known (an
   * older connector, Beeper sent no message entries, deletions). Metadata only, never a sender.
   */
  othersAt: optional(nullable(isoDateTime())),
});
export const chatEvent = object({
  type: literal("event"),
  kind: literal("chat"),
  op: enumOf(["upserted", "deleted"] as const),
  chatID,
  ts: eventTs,
  unreadCount: optional(integer({ min: 0, max: 1_000_000_000 })),
  /** @deprecated HAC-63 (2026-11-19): To do is gone; no connector sends it. Was ("todo.v1"): the chat's To do flag changed to this. */
  todo: optional(boolean()),
});
export const statusEvent = object({
  type: literal("event"),
  kind: literal("status"),
  ts: eventTs,
  beeper: beeperHealth,
  /** Task #145: every chat account and its status, when the connector could read them (absent: not known, or an older connector). */
  accounts: optional(array(accountHealth, { max: MAX_ACCOUNTS })),
});
/**
 * Added 2026-11-29 (task #239): who else is typing in a chat now, as the chat service says (hachi-bridged's chat.typing;
 * Beeper Desktop says nothing). `who`: each one's participant id as a message's senderID has it, and name as its
 * senderName; empty: nobody any more. `until`: when the latest of them runs out (at most TYPING_MAX_MS after `ts`, the
 * same computer's clock) unless another event comes; there while someone types. Live only: the cloud relays it to the
 * owner's pages and keeps nothing; the connector never holds one back for later. Sent only by a "typing.v1" connector,
 * only on a socket where the cloud said `typing_ok`.
 */
export const typingEvent = refine(
  object({
    type: literal("event"),
    kind: literal("typing"),
    chatID,
    ts: eventTs,
    who: array(object({ id: userID, name: optional(string({ min: 1, max: MAX_NAME_LENGTH })) }), { max: MAX_TYPING_PEOPLE }),
    until: optional(isoDateTime()),
  }),
  (f) => (f.who.length && !f.until ? "until is required while someone is typing" : null),
);
/** Metadata only. Message text never rides on events (a typing event names who types, as a message names its sender): clients refetch with read_chat. */
export const eventFrame = discriminated("kind", { message: messageEvent, chat: chatEvent, status: statusEvent, typing: typingEvent });

export const pingFrame = object({ type: literal("ping"), t: epochMs });
export const pongFrame = object({ type: literal("pong"), t: epochMs });

export const connectorFrame = discriminated("type", {
  hello: helloFrame,
  ping: pingFrame,
  pong: pongFrame,
  res: resFrame,
  chunk: chunkFrame,
  event: eventFrame,
  sync: syncFrame,
});

// ---- cloud -> connector ----

export const welcomeFrame = object({
  type: literal("welcome"),
  v: integer({ min: 1, max: 1000 }),
  serverTime: isoDateTime(),
  heartbeatMs: integer({ min: 1000, max: 600_000 }),
  requestTimeoutMs: integer({ min: 1000, max: 600_000 }),
  maxFrameBytes: integer({ min: 1024, max: MAX_FRAME_BYTES }),
});

/**
 * params is any bounded JSON object here; the connector validates it with parseActionParams and
 * answers BAD_PARAMS. The cloud's own actions (CLOUD_ACTION_NAMES, the snooze store) never ride here.
 */
export const reqFrame = object({
  type: literal("req"),
  id: requestId,
  action: enumOf(CONNECTOR_ACTION_NAMES),
  params: jsonObject(JSON_LIMITS),
  /**
   * Optional (added 2026-10-26): who asked, for the connector's local audit log only. The name is
   * the Raft display name (sanitizeLine'd by the cloud), never a chat or message value.
   */
  caller: optional(object({ type: enumOf(["human", "agent"] as const), name: optional(string({ min: 1, max: 200 })) })),
  /** Optional ("sync.v1", added 2026-11-06): the page's id for this request; the changes it causes carry it (sync.ts). */
  opId: optional(syncOpId),
  /** Only to outlook.v1. Binds a human approval to the resolved account, original and recipients. */
  outlookVersion: optional(string({ min: 32, max: 32, pattern: /^[0-9a-f]{32}$/ })),
});

/** The cloud no longer needs the answer (caller gone or timed out). */
export const cancelFrame = object({ type: literal("cancel"), id: requestId });

/** Flow control for get_media: the cloud has written chunk `seq` onward; the connector may send up to seq + MEDIA_WINDOW_CHUNKS. */
export const ackFrame = object({ type: literal("ack"), id: requestId, seq: integer({ min: 0, max: MAX_CHUNKS }) });

/**
 * Added 2026-10-31 ("viewers.v1" connectors only): how many of the owner's browser /live sockets
 * are open, sent after welcome and whenever it changes between none and some. A count, nothing
 * else (no session, no tab). The connector polls Gmail every GMAIL_POLL_ACTIVE_INTERVAL_MS while
 * count > 0, else every GMAIL_POLL_INTERVAL_MS; a connector that never got one assumes none.
 */
export const viewersFrame = object({ type: literal("viewers"), count: integer({ min: 0, max: 1000 }) });

/**
 * Added 2026-11-29 (task #239, "typing.v1" connectors only): this cloud takes `typing` events. Sent once, right after
 * welcome; the connector sends none on a socket that did not get it (an older cloud closes the socket on the unknown
 * kind), so the two may be deployed in either order.
 */
export const typingOkFrame = object({ type: literal("typing_ok") });

export const cloudFrame = discriminated("type", {
  welcome: welcomeFrame,
  req: reqFrame,
  cancel: cancelFrame,
  ack: ackFrame,
  ping: pingFrame,
  pong: pongFrame,
  viewers: viewersFrame,
  typing_ok: typingOkFrame,
});

export type HelloFrame = Infer<typeof helloFrame>;
export type ResFrame = Infer<typeof resFrame>;
export type ChunkFrame = Infer<typeof chunkFrame>;
export type EventFrame = Infer<typeof eventFrame>;
export type MessageEvent = Infer<typeof messageEvent>;
export type ChatEvent = Infer<typeof chatEvent>;
export type StatusEvent = Infer<typeof statusEvent>;
export type TypingEvent = Infer<typeof typingEvent>;
export type PingFrame = Infer<typeof pingFrame>;
export type PongFrame = Infer<typeof pongFrame>;
export type ConnectorFrame = Infer<typeof connectorFrame>;
export type WelcomeFrame = Infer<typeof welcomeFrame>;
export type ReqFrame = Infer<typeof reqFrame>;
export type CancelFrame = Infer<typeof cancelFrame>;
export type ViewersFrame = Infer<typeof viewersFrame>;
export type AckFrame = Infer<typeof ackFrame>;
export type CloudFrame = Infer<typeof cloudFrame>;
export type AnyFrame = ConnectorFrame | CloudFrame;

export type FrameError = "TOO_LARGE" | "BAD_JSON" | "BAD_FRAME";
export type FrameResult<T> = { ok: true; value: T } | { ok: false; error: FrameError; message: string; issues?: Issue[] };

const encoder = new TextEncoder();
const decoder = new TextDecoder("utf-8", { fatal: true, ignoreBOM: false });

export function byteLength(s: string): number {
  return encoder.encode(s).byteLength;
}

/** True when the UTF-8 form of `s` is at most `max` bytes, without encoding short strings. */
function fitsBytes(s: string, max: number): boolean {
  if (s.length > max) return false;
  if (s.length * 3 <= max) return true;
  return byteLength(s) <= max;
}

function decodeInput(data: string | ArrayBuffer | ArrayBufferView): FrameResult<string> {
  if (typeof data === "string") return fitsBytes(data, MAX_FRAME_BYTES) ? { ok: true, value: data } : { ok: false, error: "TOO_LARGE", message: "frame too large" };
  const bytes = data instanceof ArrayBuffer ? new Uint8Array(data) : new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
  if (bytes.byteLength > MAX_FRAME_BYTES) return { ok: false, error: "TOO_LARGE", message: "frame too large" };
  try {
    return { ok: true, value: decoder.decode(bytes) };
  } catch {
    return { ok: false, error: "BAD_FRAME", message: "frame is not valid UTF-8" };
  }
}

function parseWith<T>(schema: Parameters<typeof parse<T>>[0], data: string | ArrayBuffer | ArrayBufferView): FrameResult<T> {
  const text = decodeInput(data);
  if (!text.ok) return text;
  let json: unknown;
  try {
    json = JSON.parse(text.value);
  } catch {
    return { ok: false, error: "BAD_JSON", message: "frame is not JSON" };
  }
  const r: Result<T> = parse(schema, json);
  if (!r.ok) return { ok: false, error: "BAD_FRAME", message: formatIssues(r.issues), issues: r.issues };
  return { ok: true, value: r.value };
}

/** Parse a frame received by the cloud from a connector. */
export function parseConnectorFrame(data: string | ArrayBuffer | ArrayBufferView): FrameResult<ConnectorFrame> {
  return parseWith(connectorFrame, data);
}

/** Parse a frame received by the connector from the cloud. */
export function parseCloudFrame(data: string | ArrayBuffer | ArrayBufferView): FrameResult<CloudFrame> {
  return parseWith(cloudFrame, data);
}

/** Validate and serialize a frame. Refuses invalid or oversized frames instead of sending them. */
export function encodeFrame(frame: AnyFrame): FrameResult<string> {
  const r = parse(connectorFrame, frame);
  if (!r.ok && !parse(cloudFrame, frame).ok) return { ok: false, error: "BAD_FRAME", message: formatIssues(r.issues), issues: r.issues };
  let text: string;
  try {
    text = JSON.stringify(frame);
  } catch {
    return { ok: false, error: "BAD_FRAME", message: "frame is not serializable" };
  }
  if (!fitsBytes(text, MAX_FRAME_BYTES)) return { ok: false, error: "TOO_LARGE", message: "frame too large" };
  return { ok: true, value: text };
}

// ---- media chunks ----

export function encodeBase64(bytes: Uint8Array): string {
  let bin = "";
  const STEP = 0x8000;
  for (let i = 0; i < bytes.length; i += STEP) bin += String.fromCharCode(...bytes.subarray(i, i + STEP));
  return btoa(bin);
}

export function decodeBase64(b64: string): Uint8Array {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

/** Split a whole file into chunk frames (seq 0..n, last on the final one). */
export function makeChunkFrames(id: string, bytes: Uint8Array): ChunkFrame[] {
  if (bytes.length === 0) return [{ type: "chunk", id, seq: 0, data: "", last: true }];
  const frames: ChunkFrame[] = [];
  for (let off = 0, seq = 0; off < bytes.length; off += MAX_CHUNK_BYTES, seq++) {
    const end = Math.min(off + MAX_CHUNK_BYTES, bytes.length);
    frames.push({ type: "chunk", id, seq, data: encodeBase64(bytes.subarray(off, end)), last: end === bytes.length });
  }
  return frames;
}

/**
 * Receives chunk frames for one get_media request. Checks order, size against the declared size
 * (or a running MAX_MEDIA_BYTES cap when the size is unknown). Pass onBytes to stream instead of
 * buffering; the cloud uses accept(), which waits for onBytes before returning the `ack` to send.
 */
export class ChunkAssembler {
  private next = 0;
  private received = 0;
  private parts: Uint8Array[] = [];
  done = false;
  error: ErrorCode | undefined;

  constructor(private readonly opts: { expectedSize: number | null; onBytes?: (bytes: Uint8Array) => unknown }) {
    const size = opts.expectedSize;
    if (size !== null && (!(size >= 0) || size > MAX_MEDIA_BYTES)) this.error = "TOO_LARGE";
  }

  /** Synchronous: does not wait for onBytes. Fine for buffered mode and tests. */
  push(frame: ChunkFrame): { error?: ErrorCode } {
    const r = this.take(frame);
    if (r.error) return r;
    if (this.opts.onBytes) void this.opts.onBytes(r.bytes!);
    else this.parts.push(r.bytes!);
    return this.finish(frame);
  }

  /** Validates, waits until onBytes has consumed the bytes, then returns the ack frame to send. */
  async accept(frame: ChunkFrame): Promise<{ error?: ErrorCode; ack?: AckFrame }> {
    const r = this.take(frame);
    if (r.error) return { error: r.error };
    try {
      if (this.opts.onBytes) await this.opts.onBytes(r.bytes!);
      else this.parts.push(r.bytes!);
    } catch {
      return this.fail("INTERNAL");
    }
    const f = this.finish(frame);
    return f.error ? f : { ack: { type: "ack", id: frame.id, seq: frame.seq } };
  }

  bytes(): Uint8Array {
    if (this.opts.onBytes) throw new Error("streaming assembler does not buffer");
    if (!this.done) throw new Error("stream not complete");
    const out = new Uint8Array(this.received);
    let off = 0;
    for (const p of this.parts) {
      out.set(p, off);
      off += p.length;
    }
    this.parts = [out];
    return out;
  }

  private take(frame: ChunkFrame): { error?: ErrorCode; bytes?: Uint8Array } {
    if (this.error) return { error: this.error };
    if (this.done || frame.seq !== this.next) return this.fail("BAD_PARAMS");
    if (frame.error) return this.fail(frame.error.code);
    let bytes: Uint8Array;
    try {
      bytes = decodeBase64(frame.data);
    } catch {
      return this.fail("BAD_PARAMS");
    }
    if (bytes.length > MAX_CHUNK_BYTES) return this.fail("TOO_LARGE");
    this.received += bytes.length;
    if (this.received > (this.opts.expectedSize ?? MAX_MEDIA_BYTES)) return this.fail("TOO_LARGE");
    this.next++;
    return { bytes };
  }

  private finish(frame: ChunkFrame): { error?: ErrorCode } {
    if (this.error) return { error: this.error };
    if (frame.last) {
      if (this.opts.expectedSize !== null && this.received !== this.opts.expectedSize) return this.fail("INTERNAL");
      this.done = true;
    }
    return {};
  }

  private fail(code: ErrorCode) {
    this.error = code;
    this.parts = [];
    return { error: code };
  }
}

/**
 * Connector side of get_media flow control: chunk `seq` may be sent only while
 * seq <= lastAck + window. Await waitFor(seq) before sending each chunk.
 */
export class ChunkWindow {
  private lastAck = -1;
  private closed = false;
  private waiters: { seq: number; resolve: () => void; reject: (e: Error) => void; detach: () => void }[] = [];

  constructor(private readonly window: number = MEDIA_WINDOW_CHUNKS) {}

  canSend(seq: number): boolean {
    return !this.closed && seq <= this.lastAck + this.window;
  }

  ack(seq: number): void {
    if (!Number.isSafeInteger(seq) || seq <= this.lastAck || seq > MAX_CHUNKS) return;
    this.lastAck = seq;
    const ready = this.waiters.filter((w) => this.canSend(w.seq));
    this.waiters = this.waiters.filter((w) => !this.canSend(w.seq));
    for (const w of ready) {
      w.detach();
      w.resolve();
    }
  }

  /** Each wait removes its abort listener when it settles, so a long-lived signal does not collect them. */
  waitFor(seq: number, signal?: AbortSignal): Promise<void> {
    if (this.closed) return Promise.reject(new Error("media stream closed"));
    if (signal?.aborted) return Promise.reject(new Error("media stream aborted"));
    if (this.canSend(seq)) return Promise.resolve();
    return new Promise((resolve, reject) => {
      const onAbort = () => {
        this.waiters = this.waiters.filter((x) => x !== w);
        reject(new Error("media stream aborted"));
      };
      const w = { seq, resolve, reject, detach: () => signal?.removeEventListener("abort", onAbort) };
      this.waiters.push(w);
      signal?.addEventListener("abort", onAbort, { once: true });
    });
  }

  /** Cancel or socket loss: every pending waitFor rejects. */
  close(): void {
    this.closed = true;
    for (const w of this.waiters) {
      w.detach();
      w.reject(new Error("media stream closed"));
    }
    this.waiters = [];
  }
}

/** Total deadline for one get_media stream: head time plus transfer at MEDIA_MIN_BYTES_PER_SECOND, capped. Unknown size gets the cap. */
export function mediaDeadlineMs(size: number | null): number {
  if (size === null) return MEDIA_MAX_TOTAL_MS;
  const bytes = Number.isFinite(size) && size > 0 ? size : 0;
  return Math.min(MEDIA_MAX_TOTAL_MS, MEDIA_TIMEOUT_MS + Math.ceil((bytes / MEDIA_MIN_BYTES_PER_SECOND) * 1000));
}

// ---- connection lifecycle ----

export const CLOSE_CODES = {
  NORMAL: 1000,
  GOING_AWAY: 1001,
  BAD_FRAME: 4400,
  UNAUTHENTICATED: 4401,
  REVOKED: 4403,
  HEARTBEAT_TIMEOUT: 4408,
  /** No hello in time (sleep, slow network): a timeout like a missed heartbeat, so reconnect. Never sent for a rejected token. */
  HELLO_TIMEOUT: 4408,
  /** Another computer was paired to this inbox; this one should stop. */
  REPLACED: 4409,
  /** The same device connected again (a newer socket, or a second process); this socket closes. Reconnect, after a long backoff. */
  SUPERSEDED: 4410,
  TOO_LARGE: 4413,
  VERSION_UNSUPPORTED: 4426,
} as const;

const NO_RECONNECT = new Set<number>([CLOSE_CODES.UNAUTHENTICATED, CLOSE_CODES.REVOKED, CLOSE_CODES.VERSION_UNSUPPORTED, CLOSE_CODES.REPLACED]);

export function shouldReconnect(closeCode: number): boolean {
  return !NO_RECONNECT.has(closeCode);
}

/** Exponential backoff 1s, 2s, 4s ... capped at 60s, with +/-20% jitter. `attempt` starts at 0. */
export function backoffDelay(attempt: number, random: () => number = Math.random): number {
  const n = Number.isFinite(attempt) && attempt > 0 ? Math.min(Math.floor(attempt), 30) : 0;
  const base = Math.min(RECONNECT_MAX_MS, RECONNECT_MIN_MS * 2 ** n);
  const jittered = base * (0.8 + 0.4 * random());
  return Math.round(Math.min(RECONNECT_MAX_MS, Math.max(RECONNECT_MIN_MS, jittered)));
}
