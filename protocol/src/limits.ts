// Shared numeric limits. Changing one is a protocol change: note it in the root README changelog.

export const PROTOCOL_VERSION = 1;

/** Largest serialized WebSocket frame (UTF-8 bytes) either side may send. Cloudflare caps messages at 1 MiB. */
export const MAX_FRAME_BYTES = 1_000_000;
/** Raw bytes carried by one media chunk (before base64). */
export const MAX_CHUNK_BYTES = 256 * 1024;
export const MAX_CHUNK_BASE64_LENGTH = Math.ceil(MAX_CHUNK_BYTES / 3) * 4;
/** Largest media file relayed by get_media. Bigger files fail with TOO_LARGE. */
export const MAX_MEDIA_BYTES = 25 * 1024 * 1024;
export const MAX_CHUNKS = Math.ceil(MAX_MEDIA_BYTES / MAX_CHUNK_BYTES);

/** Cloud waits this long for a `res` before answering TIMEOUT. */
export const REQUEST_TIMEOUT_MS = 15_000;
/** get_media: time until the `res` (media head). Beeper may download the file first. */
export const MEDIA_TIMEOUT_MS = 60_000;
/** get_media: no chunk for this long fails the stream with TIMEOUT. */
export const MEDIA_IDLE_TIMEOUT_MS = 20_000;
/** get_media: slowest sustained uplink the total deadline allows for (32 KiB/s, about 256 kbit/s). */
export const MEDIA_MIN_BYTES_PER_SECOND = 32 * 1024;
/** get_media: hard cap on one stream, whatever the size. */
export const MEDIA_MAX_TOTAL_MS = 15 * 60_000;
/** Chunks the connector may send beyond the last `ack` (flow control). 8 x 256 KiB = 2 MiB per stream. */
export const MEDIA_WINDOW_CHUNKS = 8;
/**
 * Streams (get_media, upload_store_read) in the room's file lane at once. Also all streams together, whatever
 * their lane, to a connector without "media-lanes.v1": it refuses a fifth itself.
 */
export const MAX_CONCURRENT_MEDIA_STREAMS = 4;
/**
 * Download lanes ("media-lanes.v1", media-lanes.ts): streams at once in each lane, and how long one waits
 * in its lane's line for a free stream before RATE_LIMITED. email: get_email_html; avatar: get_media the
 * owner's page marks as a picture of a person or chat; file: the rest (images, files, upload_store_read, agents').
 */
export const MEDIA_LANES = {
  email: { streams: 4, waitMs: 8_000 },
  file: { streams: MAX_CONCURRENT_MEDIA_STREAMS, waitMs: 15_000 },
  avatar: { streams: 4, waitMs: 10_000 },
} as const;
/** Downloads waiting in one lane's line at most; more are answered RATE_LIMITED at once. */
export const MEDIA_LANE_QUEUE_MAX = 64;
/** All lanes' streams together (their sum): what a connector with "media-lanes.v1" streams at once; more it refuses. */
export const MAX_MEDIA_STREAMS_TOTAL = MEDIA_LANES.email.streams + MEDIA_LANES.file.streams + MEDIA_LANES.avatar.streams;
export const HEARTBEAT_INTERVAL_MS = 25_000;
/** No frame at all for this long means the peer is gone. */
export const HEARTBEAT_TIMEOUT_MS = 60_000;
/** Requests in flight per connector; more are answered RATE_LIMITED. Streams are not counted ("media-lanes.v1": they have MAX_MEDIA_STREAMS_TOTAL). */
export const MAX_INFLIGHT_REQUESTS = 32;
export const RECONNECT_MIN_MS = 1_000;
export const RECONNECT_MAX_MS = 60_000;
/** The connector checks Beeper health this often. */
export const BEEPER_HEALTH_INTERVAL_MS = 30_000;

export const MAX_ID_LENGTH = 512;
export const MAX_REQUEST_ID_LENGTH = 64;
export const MAX_CURSOR_LENGTH = 1024;
export const MAX_URL_LENGTH = 2048;
export const MAX_QUERY_LENGTH = 200;
/** Outgoing message / draft text. */
export const MAX_SEND_TEXT_LENGTH = 10_000;
/** Message text inside results is truncated to this many UTF-16 units (textTruncated: true). */
export const MAX_RESULT_TEXT_LENGTH = 4_000;
/** Email bodies (and a reply's quoted history) are longer than chat messages: their own cap. */
export const MAX_EMAIL_TEXT_LENGTH = 20_000;
export const MAX_TITLE_LENGTH = 500;
export const MAX_NAME_LENGTH = 200;
export const MAX_REACTION_KEY_LENGTH = 256;
export const MAX_PAGE_LIMIT = 50;
export const MAX_ERROR_MESSAGE_LENGTH = 500;
export const MAX_ACCOUNTS = 50;
export const MAX_FILTER_IDS = 20;
export const MAX_ATTACHMENTS_PER_MESSAGE = 20;
export const MAX_REACTIONS_PER_MESSAGE = 50;
/** Readers listed on one of the owner's messages (MessageItem.seenBy): a big group's are cut to this many. */
export const MAX_SEEN_BY = 32;
export const MAX_EVENT_IDS = 100;
/** A `typing` event's people (frames.ts typingEvent): a big group's are cut to this many. */
export const MAX_TYPING_PEOPLE = 10;
/** The longest one `typing` event holds (its `until` at most this long after its `ts`): a page hides it then. */
export const TYPING_MAX_MS = 30_000;
export const MAX_SEARCH_LIMIT = 20;
/** @deprecated HAC-63 (2026-11-19): To do is gone. Was: to do's first run takes a source's unread chats active this many days before it was first seen (the owner's decision, 2026-11-05). */
export const TODO_FIRST_RUN_DAYS = 7;

/** Pairing (device-code flow). */
export const PAIRING_CODE_TTL_SECONDS = 600;
export const PAIRING_POLL_INTERVAL_SECONDS = 5;
/** An approval or a denial runs (and counts) this long after the owner's click; until then Undo takes it back (task #62). Requests themselves never expire. */
export const APPROVAL_UNDO_MS = 5_000;
/** Decided approvals stay listed (Done) this long, and at most APPROVAL_DONE_MAX of them; waiting ones are never dropped. */
export const APPROVAL_DONE_KEEP_MS = 7 * 24 * 3600_000;
export const APPROVAL_DONE_MAX = 100;
/** The most approvals one batch decision names. */
export const MAX_APPROVAL_BATCH = 50;
/** Connector remembers write results by idempotency key this long. */
export const IDEMPOTENCY_TTL_MS = 60 * 60_000;
export const IDEMPOTENCY_MAX_ENTRIES = 1000;
/**
 * Agents get get_media bytes inline (base64 JSON) up to this size; bigger files are TOO_LARGE. 4 MiB since 2026-11-22
 * (was 1 MiB), as the owner's files for a request (stories.ts ASK_FILE_MAX_BYTES): a phone's photo fits. The room
 * buffers the whole file and its base64 (about 5.6 MB of JSON) per agent download, at most MAX_CONCURRENT_MEDIA_STREAMS
 * at once in its file lane.
 */
export const AGENT_MEDIA_INLINE_MAX_BYTES = 4 * 1024 * 1024;
/** Connector-side filtered paging (list_chats network/pinnedOnly, unread_summary): stop scanning after this. */
export const LIST_SCAN_BUDGET_MS = 8_000;
export const LIST_SCAN_MAX_PAGES = 20;

/** Sessions. Raft access tokens last 1 h and Raft issues no refresh tokens, so an agent session never outlives its token (and never 1 h). */
export const AGENT_SESSION_MAX_AGE_SECONDS = 3600;
/**
 * A human session ends after this long without a request (every use moves the end on), so someone who opens Hachi at
 * least once in 30 days stays signed in (2026-11-19, task #62: 12 h idle and a weekly sign-in were too strict).
 * Settings > Privacy & Security lists every signed-in device with Sign Out, and each new sign-in is emailed...
 */
export const HUMAN_SESSION_IDLE_SECONDS = 30 * 24 * 3600;
/** ...and in any case this long after login. */
export const HUMAN_SESSION_ABSOLUTE_SECONDS = 365 * 24 * 3600;
/** Human login-init state (state, nonce, PKCE verifier) lives this long in its cookie. */
export const LOGIN_INIT_TTL_SECONDS = 600;
