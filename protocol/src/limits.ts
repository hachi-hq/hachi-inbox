// Shared numeric limits. Changing one is a protocol change: note it in the root README changelog.

export const PROTOCOL_VERSION = 1;

/** Largest serialized WebSocket frame (UTF-8 bytes) either side may send. Cloudflare caps messages at 1 MiB. */
export const MAX_FRAME_BYTES = 1_000_000;
/** Raw bytes carried by one media chunk (before base64). */
export const MAX_CHUNK_BYTES = 256 * 1024;
export const MAX_CHUNK_BASE64_LENGTH = Math.ceil(MAX_CHUNK_BYTES / 3) * 4;
/** Largest media file relayed to be looked at (get_media). Bigger files fail with TOO_LARGE. What is sent: MAX_UPLOAD_BYTES. */
export const MAX_MEDIA_BYTES = 100 * 1024 * 1024;
export const MAX_CHUNKS = Math.ceil(MAX_MEDIA_BYTES / MAX_CHUNK_BYTES);

/** Cloud waits this long for a `res` before answering TIMEOUT. */
export const REQUEST_TIMEOUT_MS = 15_000;
/**
 * Task #612: a save or a send of a Gmail draft waits this long for the ones before it on that draft (the cloud's room, off
 * the request's own time); then it is refused and never goes. Not the time Gmail needs: nothing says how long that is.
 */
export const MAIL_DRAFT_TURN_WAIT_MS = 20_000;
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
 * Streams (get_media, upload_store_read) in the room's file lane at once.
 */
export const MAX_CONCURRENT_MEDIA_STREAMS = 4;
/**
 * Download lanes (media-lanes.ts): streams at once in each lane, and how long one waits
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
/** All lanes' streams together (their sum): what a connector streams at once; more it refuses. */
export const MAX_MEDIA_STREAMS_TOTAL = MEDIA_LANES.email.streams + MEDIA_LANES.file.streams + MEDIA_LANES.avatar.streams;
export const HEARTBEAT_INTERVAL_MS = 25_000;
/** No frame at all for this long means the peer is gone. */
export const HEARTBEAT_TIMEOUT_MS = 60_000;
/** Requests in flight per connector; more are answered RATE_LIMITED. Streams are not counted (they have MAX_MEDIA_STREAMS_TOTAL). */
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
/** People in a chat started from here (start_chat): what Messages takes in a group. */
export const MAX_START_CHAT_PEOPLE = 31;
/** Apple's own limits after an iMessage is sent: it can be edited, and taken back, for this long. */
export const MAC_EDIT_MS = 15 * 60_000;
export const MAC_UNSEND_MS = 2 * 60_000;
/** A message's text (chat or email) is cut to this many UTF-16 units (textTruncated: true). */
export const MAX_MESSAGE_TEXT_LENGTH = 20_000;
/** An agent gets this much of a chat message's text (agent-read.ts agentMessage). */
export const MAX_RESULT_TEXT_LENGTH = 4_000;
/** An email's body, and a reply's quoted history. */
export const MAX_EMAIL_TEXT_LENGTH = MAX_MESSAGE_TEXT_LENGTH;
/** MessageItem.content (message-content.ts): marks on one text, the length of all their addresses together (href and src), the words of what it is about. */
export const MESSAGE_MARKS_MAX = 500;
export const MESSAGE_HREFS_MAX = 40_000;
export const MESSAGE_ABOUT_TEXT_MAX = 300;
/** Its small pictures, the length of its group's name, and the reactions counted under a post, at most. */
export const MESSAGE_PICTURES_MAX = 6;
export const MESSAGE_GROUP_MAX = 64;
export const MESSAGE_POST_REACTIONS_MAX = 20;
/** What a chat takes (model.ts chatSummaryFacts): the reactions it lists and the file types of one kind, at most. */
export const CHAT_REACTIONS_MAX = 300;
export const CHAT_FILE_TYPES_MAX = 100;
/** A person's unsent words that their other devices show (chat-drafts.ts): chats at most, and how long the cloud keeps one nobody changes: 30 days, in milliseconds. */
export const MAX_CHAT_DRAFTS = 100;
export const CHAT_DRAFT_KEEP_MS = 2_592_000_000;
export const MAX_TITLE_LENGTH = 500;
export const MAX_NAME_LENGTH = 200;
export const MAX_REACTION_KEY_LENGTH = 256;
export const MAX_PAGE_LIMIT = 50;
/**
 *:#11 (2026-12-20): the most messages one read_chat call answers. The cloud asks the computer for at most
 * MAX_PAGE_LIMIT at a time (an older computer refuses more), so an agent's call past it is two pages, joined in the cloud
 * (agent-api.ts runAgentAction).
 */
export const READ_CHAT_MAX_LIMIT = 100;
/**
 * Task #508 (HAC-231): the most chats a list_chats page the cloud asks for itself may have (pageLimit, a cloudParam: its walk
 * of an agent's unread chats, room-read-marks.ts walkUnread). A page costs the computer about the same for 5 chats as for 50
 * (a request to the chat bridge and to Gmail each), so fewer, bigger pages make the walk shorter.
 */
export const MAX_WALK_PAGE_LIMIT = 200;
export const MAX_ERROR_MESSAGE_LENGTH = 500;
export const MAX_ACCOUNTS = 50;
/** Outlook mailboxes one connector keeps (outlook_connect): one more is refused before its token exchange (OUTLOOK_LIMIT_MESSAGE). */
export const MAX_OUTLOOK_ACCOUNTS = 20;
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

/** Pairing (device-code flow). */
export const PAIRING_CODE_TTL_SECONDS = 600;
export const PAIRING_POLL_INTERVAL_SECONDS = 5;
/**
 * A paired computer's name, at most (pairing.ts deviceName, web.ts deviceView and meResponse's device). The computer cuts
 * its name to this before it asks to pair, the cloud cuts what it keeps, and the pair page shows no more of it.
 */
export const MAX_DEVICE_NAME_LENGTH = 64;
/** An approval or a denial runs (and counts) this long after the owner's click; until then Undo takes it back (task #62). Requests themselves never expire. */
export const APPROVAL_UNDO_MS = 5_000;
/** Decided approvals stay listed (Done) this long, and at most APPROVAL_DONE_MAX of them; waiting ones are never dropped. */
export const APPROVAL_DONE_KEEP_MS = 7 * 24 * 3600_000;
export const APPROVAL_DONE_MAX = 100;
/** Approvals waiting in one room at most (a looping or prompt-injected agent must not flood the owner or the room). */
export const MAX_PENDING_APPROVALS_PER_ROOM = 200;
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
/** A request's Cookie header, characters at most: a longer one is read as no cookie at all (shapes-fn.ts readCookie). */
export const COOKIE_HEADER_MAX = 16_384;
/** A seat's server id (seat.ts), characters at most. */
export const SEAT_SERVER_ID_MAX = 64;
/**
 * Seats one browser is signed in to at most (seat.ts): a new one past it signs the oldest out. With SEAT_MARKS_MAX it keeps
 * the cookies (some 125 characters a sign-in, 45 a mark) far below COOKIE_HEADER_MAX and a browser's own limit for a site.
 */
export const SEATS_MAX = 20;
/** Seats a browser keeps as signed out at most; past it the oldest are forgotten. */
export const SEAT_MARKS_MAX = 40;

// ---------- Hachi's own agent: its chat, its pups, its skills, its memory ----------
// These limits are read by the cloud, the pages and Hachi's agent Worker (agent/). The Worker takes this file and no
// other file of the protocol: this file imports nothing, so it brings no code with it. Each number is written here
// only; the file it belongs to (named in its comment) exports it again under the same name.

/** The most one answer of Hachi's says in the owner's chat with it (hachi-chat.ts: HACHI_CHAT_MESSAGE_MAX's comment says why, task #275). */
export const HACHI_CHAT_ANSWER_MAX = 32_000;
/**
 * The most of an answer shown while it is written (the live frame hachi_writing, which a client from before parses
 * strictly too): the first part of a longer one; the whole answer comes with the chat when it is handed in. (hachi-chat.ts)
 */
export const HACHI_CHAT_WRITING_MAX = 32_000;
/** The most Hachi's summary of the earlier conversation says. (hachi-chat.ts) */
export const HACHI_CHAT_SUMMARY_MAX = 3000;
/**
 * Task #510: the most pieces one answer of Hachi's is kept in (each of the turn's messages with the time it began:
 * hachi-chat.ts hachiChatMessage.parts, web.ts hachi_part), and the most a turn on the company's machine sends
 * (hachi-hub.ts HUB_PARTS_MAX: the daemon puts every message past the last slot into it).
 */
export const HACHI_CHAT_PARTS_MAX = 64;

/** A pup's name, at most. (pup-ref.ts pupName) */
export const PUP_NAME_MAX = 60;
/** What the owner wrote for a pup to follow (a whole procedure fits); none is the empty text. (hachi-chat.ts pupInstructions) */
export const PUP_INSTRUCTIONS_MAX = 20_000;

// A pup's files (hachi-chat.ts list_pup_files, task #262).
/** The most entries one answer lists (`more` says the folder has more). */
export const MAX_PUP_FILES = 500;
/** The computer stops reading a folder here (a huge folder costs no more than this). */
export const MAX_PUP_FILES_SCAN = 5000;
export const PUP_FILE_PATH_MAX = 1024;
export const PUP_FILE_PATH_PARTS_MAX = 16;
/** A name's limit in UTF-8 bytes, as Linux's. */
export const PUP_FILE_NAME_MAX_BYTES = 255;

/** A step's detail, at most: a few words on a line of a request's story (stories.ts), and on a hub turn's step (hachi-hub.ts). */
export const STEP_DETAIL_MAX = 120;
/** A request's plan (stories.ts storyPlan, task #202): its items at most, and the characters of one item's text. */
export const PLAN_ITEMS_MAX = 12;
export const PLAN_ITEM_TEXT_MAX = 80;

// A skill's limits (custom-skills.ts): the owner's own skills, and Hachi's own (web/scripts/build-skills.ts; agent/build-runner.ts until HAC-207 PR-8).
/** The most skills of their own one owner can have. */
export const CUSTOM_SKILLS_MAX = 20;
/** UTF-8 bytes per file. */
export const SKILL_FILE_MAX = 64 * 1024;
/** UTF-8 bytes per skill, all its files. */
export const SKILL_MAX = 256 * 1024;
/** Files per skill. */
export const SKILL_FILES_MAX = 64;
/** Characters of a file's path inside its skill. */
export const SKILL_PATH_MAX = 200;
/** Characters of a skill's name as shown (front matter metadata.title, else name). */
export const SKILL_NAME_MAX = 64;
/** Characters of a skill's sentence (front matter description; the Agent Skills format's own maximum). */
export const SKILL_SENTENCE_MAX = 1024;

/** Task #130 (plan §3.1): the most of the owner's sent text (mark_draft_sent `final`) Hachi's own agent keeps. (drafts.ts) */
export const MAX_DRAFT_FINAL_LENGTH = 1000;

/** Largest file J-Inbox sends, and an email's files all together. (uploads.ts) */
export const MAX_UPLOAD_BYTES = 25 * 1024 * 1024;
/**
 * upload_file (an agent's small file in one call). 512 KiB raw is about 700,000 base64 characters:
 * it stays well under macOS's 1 MiB limit for a command line (`raft integration invoke --data-json`). (uploads.ts)
 */
export const AGENT_UPLOAD_FILE_MAX_BYTES = 512 * 1024;
/**
 * An upload not attached to a draft (the owner's, or an agent's not used yet) is forgotten this long after it began: one
 * hour, in milliseconds. The runner's upload_local_file text says it in minutes. (uploads.ts)
 */
export const UPLOAD_TTL_MS = 3_600_000;

// The owner's turn in Hachi's browser (web-apps.ts, the hand-off card, task #368).
/** The agent's one sentence for the owner, as the card shows it. */
export const HACHI_HANDOFF_MESSAGE_MAX = 200;
/**
 * The least time a browser must have left to be handed to the owner (2 minutes, in milliseconds): with less, the owner
 * would find it closing. The agent Worker's handoff_browser reads it, and the cloud's for a turn on the company's machine.
 */
export const HANDOFF_MIN_MS = 120_000;
/** The preview's picture at most (its JPEG's bytes): a bigger one is left out (image null), never cut. */
export const HACHI_HANDOFF_PREVIEW_MAX_BYTES = 200_000;

// ---------- Numbers that code outside the protocol checks too (the cloud, the pages, the owner's computer) ----------
// Each one is written here only (task #489): the schema in the file its comment names reads it, and so does the code
// that cuts or checks a value before the schema sees it.

// A link's preview (web.ts linkPreview and xPost). The cloud cuts each text to its number (cloud unfurl.ts), then parses the result.
/** The site's name, at most. */
export const LINK_PREVIEW_SITE_MAX = 80;
/** The page's title, at most. */
export const LINK_PREVIEW_TITLE_MAX = 200;
/** The page's description, at most. */
export const LINK_PREVIEW_DESCRIPTION_MAX = 300;
/** An X post: its writer's name at most, its words, and its pictures (X's own limit). */
export const X_POST_NAME_MAX = 80;
export const X_POST_TEXT_MAX = 1000;
export const X_POST_PHOTOS_MAX = 4;

/**
 * The most an agent may send as a delegation's reason or note (delegations.ts delegationReason). It is cleaned and cut to
 * MAX_DELEGATION_REASON_LENGTH before it is kept. The cloud cuts a task's handed-back text to this (cloud mcp.ts).
 */
export const MAX_DELEGATION_REASON_INPUT = 2000;

/**
 * Task #510: the owner's lines the room steers into one running turn on the company's machine, at most (hachi-hub.ts
 * `steer`; turn_end.given lists at most this many). The room holds every line after them for the next turn; the daemon
 * answers one more too_many.
 */
export const HUB_STEERS_MAX = 64;

/** A snooze ends at most this far ahead: 7 days, in milliseconds. (snooze.ts; its words, i18n/snooze.ts, read it here.) */
export const MAX_SNOOZE_MS = 604_800_000;

// Task #489: numbers a sentence says, moved here from the file whose check reads them. The sentence is in a file that could
// not import that one (the protocol, or a catalogue that file loads), so now the check and the sentence read one number.
// The file each one came from imports it from here.
/** A gift plan's "ends in 7 days" email goes this long before the gift ends: 7 days, in milliseconds. (cloud fleet.ts; its words, cloud i18n/accounts.ts) */
export const GIFT_WARN_MS = 604_800_000;
/** An agent's sign-in code (OAuth's device grant) works this long, in seconds: 10 minutes. (cloud oauth.ts; its words, cloud i18n/oauth.ts) */
export const OAUTH_DEVICE_CODE_SECONDS = 600;
/** DocuSign is read live at most this often for one draft: 10 seconds, in milliseconds. (cloud timing.ts docusignRingGapMs; get_docusign_draft's words, actions.ts) */
export const DOCUSIGN_READ_GAP_MS = 10_000;
/** An answer of Google's MCP servers is read up to this size when the call names no other: 1 MiB. (cloud google-mcp.ts; its words, sheets.ts answerTooLarge) */
export const MCP_DEFAULT_MAX_BYTES = 1_048_576;
/** A category's count of the chats it caught looks this far back: 7 days, in milliseconds. (cloud room-triage.ts caughtWeek; list_triage_categories' words, actions.ts) */
export const TRIAGE_CAUGHT_WEEK_MS = 604_800_000;
/** draft_triage_category: Hachi drafts at most this many categories a day for one owner. (cloud room-triage.ts; its words, actions.ts) */
export const TRIAGE_DRAFTS_PER_DAY = 20;

// A chat app's sign-in (chat-login.ts). The owner's computer checks both before it sends a step (connector chat-login.ts).
/** A step's picture (an emoji picture, a form's captcha), base64 characters at most: a bigger one is left out. */
export const SIGNIN_STEP_IMAGE_MAX = 350_000;
/** The bridge's helper script as a step carries it to the iPhone app (signinRequest extractJS), characters at most: a longer one is left out. */
export const SIGNIN_EXTRACT_JS_MAX = 20_000;
/** The same script as the connector gives it to the sign-in window on the Mac (the self-hosted `j-inbox hosted run`, task #414; signin-window.ts reads it on stdin, no schema checks it), characters at most: a longer one is left out. Its own value, not SIGNIN_EXTRACT_JS_MAX: the window took this much before task #489 (round 3), and X's scripts come close to the iPhone app's. */
export const SIGNIN_WINDOW_EXTRACT_JS_MAX = 100_000;

// Feedback (Settings > Feedback, cloud feedback.ts and the page's web/src/feedback). These are Hands' limits and
// Cloudflare's; no schema of the protocol reads them. The page checks first, the cloud refuses more.
// The two sizes are written as whole numbers, not as 10 * 1024 * 1024: the build of the agent's runner
// (agent/build-runner.ts) copies every product in this file into the runner's source, used there or not, and a new one
// would change the runner's version for nothing.
/** Files on one ticket or reply, at most. */
export const FEEDBACK_MAX_FILES = 3;
/** One file in the ticket's own request, at most (a picture): 10 MiB. */
export const FEEDBACK_MAX_ATTACHMENT_BYTES = 10_485_760;
/** A file sent on its own first (a screen recording), at most: 90 MiB (Cloudflare takes 100 MB in one request). Not MAX_UPLOAD_BYTES: that is a file J-Inbox sends in a chat. */
export const FEEDBACK_MAX_UPLOAD_BYTES = 94_371_840;
/** The words of a ticket or a reply, at most. */
export const FEEDBACK_MAX_MESSAGE_CHARS = 10_000;
/** Task:#8: the feedback drafts a turn's story keeps (stories.ts storyFeedbackDraft), at most: the newest. */
export const FEEDBACK_DRAFTS_MAX = 3;
/**
 *:#27: the pup drafts a turn's story keeps (stories.ts storyPupDraft), at most: as many as a chat's open
 * cards (stories.ts HUB_OPEN_CARDS_MAX), so the open-card cap is the real one (no cap of its own: the owner's call).
 */
export const PUP_DRAFTS_MAX = 20;

// ---------- The lengths of the ids the cloud makes and Hachi's agent Worker checks (task #489) ----------
// Each is an id's whole length, its prefix too. The id's schema reads them, and so does every check outside the schemas
// (shapes-fn.ts, with the id's pattern from shapes.ts), so the cloud, the agent Worker and the protocol take the same ids.
// The ids the cloud makes are well inside them: a request's, a generation's and a message's have 22 characters after the
// prefix, a delivery's 16 or 24.
/** A request to an agent: drq_, dlg_, tst_ or hch_ (stories.ts storyRequestID, mcp-agents.ts get_request, hachi-chat.ts hachiChatRequestID). */
export const AGENT_REQUEST_ID_MIN = 8;
export const AGENT_REQUEST_ID_MAX = 64;
/** A generation of a chat with Hachi, hce_ (hachi-hub.ts hubEpoch): a clear makes a new one. */
export const HACHI_CHAT_EPOCH_MIN = 12;
export const HACHI_CHAT_EPOCH_MAX = 64;
/** One wake-up of a run of Hachi's own agent, hdl_ (hachi-hub.ts hubDeliveryID). */
export const HACHI_DELIVERY_ID_MIN = 12;
export const HACHI_DELIVERY_ID_MAX = 64;
/** A message of a chat with Hachi, hcm_ (hachi-chat.ts hachiChatMessage). Its pattern needs one character after the prefix, so 5 in fact. */
export const HACHI_CHAT_MESSAGE_ID_MIN = 4;
export const HACHI_CHAT_MESSAGE_ID_MAX = 40;
/** A question to the owner, qst_ (stories.ts questionID). */
export const QUESTION_ID_MIN = 8;
export const QUESTION_ID_MAX = 40;
/** A question of its own kind that a page draws as its own card, a sign-in (qst_si_) or a hand-off (qst_hb_), at least (at most QUESTION_ID_MAX). */
export const CARD_QUESTION_ID_MIN = 12;

/** Task:#542: the spaces (workspaces) /api/me lists for a person, at most (web.ts meResponse.spaces). */
export const ME_SPACES_MAX = 20;

// ---------- Muse's check (task #561: mcp-check.ts) ----------
/** How often Muse's hook runs its script (its poll_interval_secs), and how long one run may take (script_timeout_secs). */
export const MUSE_CHECK_EVERY_SECS = 60;
export const MUSE_CHECK_SCRIPT_SECS = 30;
/** curl's own time limit inside the script, and the most of Hachi's answer it reads (an answer is one short line of JSON). */
export const MUSE_CHECK_FETCH_SECS = 20;
export const MUSE_CHECK_ANSWER_BYTES = 1024;
/** Checks one key may make in a minute (its hook asks once; a dry run or a run by hand are a few more). */
export const MUSE_CHECKS_PER_MINUTE = 12;

// ---------- A chat app's sign-in, screen by screen (login-track.ts, task #570) ----------
/** Records of one attempt at most. The page keeps the last two for "too-many" (the rest was cut) and how it ended. */
export const LOGIN_SCREENS_MAX = 200;
/** Attempts of one account a room keeps, so at most this many a day; past it one "too-many" says that day was cut. */
export const LOGIN_ATTEMPTS_MAX = 60;
/** An attempt with no new record for this long and no end was left: a sign-in itself is over sooner (CHAT_LOGIN_MAX_MS). */
export const LOGIN_SCREEN_LEFT_MS = 11 * 60_000;
/** A record's time since its attempt began, at most (a dialog left open; later ones are kept at this). */
export const LOGIN_SCREEN_AT_MAX_MS = 2 * 86_400_000;
/** The bridge's constant code in a record. */
export const LOGIN_CODE_MAX = 64;

// How long people wait (task #577, waits.ts).
/** The chats opened that one page times, at most: its first ones. */
export const WAIT_CHAT_OPENS_MAX = 4;
/** A page's wait counts as this long at most, in milliseconds; the page itself leaves out a longer one (a computer that slept). */
export const WAIT_MAX_MS = 120_000;
/** The pages of one account that may say their waits in a UTC day, at most: later ones are dropped. */
export const WAIT_POSTS_PER_DAY = 100;
