// The Hachi hub: a machine the company keeps on runs hachi-daemon, which keeps one outbound WebSocket open to its owner's
// Room (wss://<app>/hachi/daemon) and runs Hachi's chats there: one long session per chat (the Owner's Hachi Main, each
// pup's session, and each Member's own Main). A turn of a chat whose account has the switch on goes down this socket instead of to Hachi's agent
// Worker; what the model writes and does comes back up it, and the room turns it into the frames the page already reads
// (hachi_writing, story, hachi_chat) plus the live ones below (hachi_turn, hachi_step, hachi_daemon).
//
// The daemon holds no key of the owner's: Hachi's tools are listed and called over this same socket (`mcp`), and the room
// runs them through the cloud's own MCP path, so the approval card on sends stays where it is: in the cloud.
//
// The daemon authenticates the upgrade with `Authorization: Bearer <daemon key>` (DAEMON_KEY_RE, shown once to the Owner;
// the room keeps its hash), sends `hello` first, and the room answers `welcome` or closes with a HUB_CLOSE_CODES value.
// Self-contained on purpose (schema.ts, limits.ts, shapes.ts and pup-ref.ts only): the daemon imports this file and nothing
// else of the protocol. The limits it shares with other files (an answer's, a step's detail, a pup's instructions) are
// limits.ts's, the one number, and the patterns and lists it shares are shapes.ts's. What it still writes again of other
// files (the limits and the name rules of a pup's Files) is held to them by protocol/test/hachi-hub.test.ts.
import { array, base64, boolean, discriminated, enumOf, formatIssues, id, integer, isoDateTime, jsonObject, literal, nullable, number, object, optional, parse, refine, string, text, type Infer, type Issue, type Schema } from "./schema.ts";
import { AGENT_REQUEST_ID_MAX, AGENT_REQUEST_ID_MIN, HACHI_CHAT_ANSWER_MAX, HACHI_CHAT_EPOCH_MAX, HACHI_CHAT_EPOCH_MIN, HACHI_CHAT_PARTS_MAX, HACHI_CHAT_WRITING_MAX, HACHI_DELIVERY_ID_MAX, HACHI_DELIVERY_ID_MIN, HUB_STEERS_MAX, MAX_FRAME_BYTES, PUP_INSTRUCTIONS_MAX, RECONNECT_MAX_MS, RECONNECT_MIN_MS, SKILL_NAME_MAX, SKILL_SENTENCE_MAX, STEP_DETAIL_MAX } from "./limits.ts";
import { BOX_SKILL_STAGING_PREFIX, CONTROL_CHARS_RE, CUSTOM_SKILL_ID_RE, HACHI_CHAT_EPOCH_RE, HACHI_CHAT_REQUEST_ID_RE, HACHI_DELIVERY_ID_RE, HACHI_SKIP_TOOLS, HUB_PROXY_COUNTRY_RE, LONE_SURROGATE_RE, NAME_FORMAT_CHARS_RE, PUP_FILES_HIDDEN_ANY, PUP_FILES_HIDDEN_ROOT, PUP_ID_PATTERN, TOOL_NAME_RE } from "./shapes.ts";
import { pupID, pupName } from "./pup-ref.ts";

// ---------- version, paths, keys ----------

/**
 * The hub protocol's version: the one this file speaks, and the newest the room serves (from HUB_PROTOCOL_MIN).
 * Both sides check every frame strictly (an unknown field is refused), so a newer side never sends an older one what it
 * does not know: the daemon says its version in hello.v, the room answers welcome.v = that version. A hello.v the room
 * does not serve (hubVersionServed): closed with TOO_OLD (the daemon dials again after HUB_TOO_OLD_WAIT_MS). The room
 * ships first. A daemon says the version its own code implements (its own constant, never this one).
 *
 * The protocol as it is:
 *  - Chats. A turn's chat is "main" (the Owner's Hachi Main), "<pup>/hcs_<...>" (a pup's session) or "@p_<22>" (a Member's
 *    own Main: HUB_CHAT_RE, hubChatPerson). All of a pup's sessions run in one thread, one queue and one folder on the
 *    machine; a session's turn carries turn.threadEpoch (the generation of that thread) and the room starts its input with
 *    the tab it was written in (hubTabLine).
 *  - Tools. The daemon serves its own (HUB_DAEMON_TOOLS), uploads the files of HUB_PUT_TOOLS itself, and drives the
 *    turn's browser in the cloud with hachi-browser (HUB_BROWSER_TOOL, hubBrowserArgs), whose address it asks with mcp
 *    method "browser/open" (answered hubBrowserOpened, to the daemon alone: never to the model, a log or the machine's
 *    disk). The room's handoff_browser (HUB_ROOM_TOOLS) hands that browser to the owner. The agent Worker's remember
 *    and forget are not listed (hubWorkerToolListed).
 *  - The machine's ChatGPT account: account_op (room -> daemon: login, usage, logout), answered by `account`;
 *    turn_end.resetsAt; hachi_daemon.model "limited".
 *  - Memory is files on the machine (hubMemoryLane). Each lane (the Owner's Main, a Member's Main, a pup) keeps MEMORY.md
 *    (an index) and notes/*.md in its own folder, read and written by the model itself with its file tools; the daemon
 *    shows MEMORY.md at the start of a turn (whole up to HUB_MEMORY_INDEX_MAX bytes). A lane starts with no MEMORY.md
 *    and the model makes it when it first has something to keep. file_op (room -> daemon: get or put a lane's MEMORY.md,
 *    a put only over the `base` it was edited from) is answered `file`; memory_file (daemon -> room) says a lane's
 *    MEMORY.md as it is now (the room keeps a read-only copy for the page).
 *  - A lane's folder for a person's page: dir_op (room -> daemon: the names in one folder of a lane's own folder, read
 *    only) is answered `dir`. The daemon reads the folder only through the machine's files door (its `list`), and names
 *    only folders and plain files (hubDirName).
 *  - A pup is one folder on the machine. pup_op (room -> daemon, answered pup_result): make a pup's folder (with
 *    `install`: copy a template's files into it, all or nothing) or drop it (the folder and everything in it). The daemon
 *    fetches an install's files from the room itself, a chunk at a time (pull, answered pull_result), so no frame
 *    carries more than HUB_CHUNK_BYTES of a file. lane_file_op (room -> daemon, answered lane_file): get (a chunk), put
 *    (a whole file, over the `base` it was edited from), delete (a file, or a folder with what is in it) or move any
 *    path inside a lane's folder. move: what is at `path` (a file, or a folder with all in it) gets the name `to` in the
 *    same folder of the lane (or the shared one), one rename on the machine (the files door's renameat2): never over
 *    anything there (conflict), or with `exchange` the two swap places atomically when `to` is taken (RENAME_EXCHANGE),
 *    so a replaced skill is the old or the new one whole, never none.
 *  - Skills are folders on the machine for every agent. At each turn's start the daemon lists, for every lane, three
 *    tiers of skills the model reads itself from their SKILL.md (hubSkillFoldersBlock): its own (skills/ in its folder),
 *    the company's shared ones (HUB_SHARED_SKILLS_DIR, written only by the daemon for the Owner's page: the files door's
 *    root "shared") and the built-in ones baked into the machine image (HUB_BUILT_IN_SKILLS_DIR, read only); a shared
 *    folder of a built-in's name hides that built-in. A pup's own skills are the folders of its skills/. dir_op and
 *    lane_file_op may name the shared folder (`root: "shared"`, no lane) or a Main's lane ("main", "@p_<22>"), each only
 *    inside skills/ (hubSkillsPath), so a person's page lists, reads, saves and deletes the company's skills and their
 *    own Main's. The room's own skills (u-, fill-form) reach no agent.
 *  - v13 (task #26): turn.restricted, a turn of an automatic hand-off for a sender the owner does not know, which runs with
 *    the restricted tool tier (restricted-tier.ts). The room sends it only to a daemon whose hello said v13 or newer
 *    (HUB_RESTRICTED_V); such a turn is never sent to an older one: it ends at once with Hachi's error line.
 *  - v14 (HAC-207): Hachi's own sessions, "main/hcs_<...>" (hubHachiSession): a hand-off to Hachi (an Enterprise
 *    workspace's draft or ask, as a pup's) is the owner's line in a session of Hachi's, one per incoming chat. All of them
 *    run in the Owner's Main's lane: one thread (turn.threadEpoch is Main's generation), one queue, one folder and one
 *    memory lane ("main"), as a pup's sessions run in their pup's. The room sends such a turn only to a daemon whose hello
 *    said v14 or newer (HUB_HACHI_SESSIONS_V): an older one would run it as a pup's ("main/*"). HAC-207 PR-4: hand-offs
 *    have no other path, so v14 is the oldest version served (HUB_PROTOCOL_MIN).
 *  - v15 (task #510): steering. While a turn runs, the room sends each new line of its chat into it at once (`steer`, with
 *    the room's own UUID `inputId`), never to an older daemon (hubSteers). The daemon gives it to the model inside the
 *    same running turn and answers every steer once with `steered`: delivered only when the model runtime echoed that
 *    input back (it is in the conversation now); else rejected (it never went in) or dropped (it went in and was lost:
 *    the turn was interrupted, or ended with no echo). Always before that turn's turn_end, whose `given` lists the
 *    delivered ones again (`steered` is not kept: a socket lost in between loses it). A line that was not delivered is
 *    the room's again: the next turn takes it, as before. A restricted turn takes none (rejected, restricted).
 *    Each message the turn writes is a part with the daemon's time it began: writing.part (the part being written now)
 *    and turn_end.parts (all of them: hubFitParts), each with its frame's `sentAt`, so the room sets a part's time on its
 *    own clock (hubPartRoomAt).
 */
export const HUB_PROTOCOL_VERSION = 15;
/** Task #26: the first hello.v that knows turn.restricted. */
export const HUB_RESTRICTED_V = 13;
/** HAC-207: the first hello.v that runs Hachi's own sessions ("main/hcs_...") in the Owner's Main's lane. */
export const HUB_HACHI_SESSIONS_V = 14;
/** Task #510: the first hello.v that takes `steer` (and sends `steered`, writing.part, and turn_end's given, parts and sentAt). */
export const HUB_STEER_V = 15;
/** Task #510: whether the room may send `steer` to a daemon whose hello said `v`: a version it serves, HUB_STEER_V or newer. */
export function hubSteers(v: number | null | undefined): boolean {
  return typeof v === "number" && v >= HUB_STEER_V && hubVersionServed(v);
}
/** HAC-207: the chat of a session of Hachi's own ("main/hcs_<...>"): Hachi Main's lane, never a pup's. */
export function hubHachiSession(chat: unknown): boolean {
  return typeof chat === "string" && chat.startsWith("main/") && HUB_CHAT_RE.test(chat);
}
/**
 * HAC-207: the line after hubTabLine in a turn of one of Hachi's own sessions (the Owner's Main's prompt says nothing of
 * tabs, and is left as it is so no Main's thread starts again).
 */
export const HUB_HACHI_TAB_NOTE = "(This tab is one more view of your one conversation with the owner, like Main: everything said in Main and in every tab is yours to use here. Your answer goes to this tab.)";
/** The line after "[Hachi request <id>]" of a pup's turn: the tab the owner wrote in. */
export function hubTabLine(tab: { main: true } | { title: string; session: string }): string {
  return "main" in tab ? "[tab: Main]" : `[tab: ${tab.title.replace(/[\[\]\r\n]+/g, " ").trim().slice(0, 80) || "Untitled"} (${tab.session})]`;
}
/**
 * The oldest hello.v the room still serves. HAC-207 PR-4: HUB_HACHI_SESSIONS_V, since Hachi's hand-offs run only on the
 * machine (there is no old path left for a workspace whose machine is older): an older daemon is closed TOO_OLD.
 */
export const HUB_PROTOCOL_MIN = HUB_HACHI_SESSIONS_V;
/** Whether the room serves a daemon that says hello with version `v`. */
export function hubVersionServed(v: number): boolean {
  return Number.isInteger(v) && v >= HUB_PROTOCOL_MIN && v <= HUB_PROTOCOL_VERSION;
}

export const HACHI_DAEMON_PATHS = {
  /** WebSocket: the daemon dials in, `Authorization: Bearer <daemon key>`. Always upgraded; a bad key is closed UNAUTHENTICATED. */
  connect: "/hachi/daemon",
  /** POST {} (signed in, the Owner, switch on): a new daemon key, shown once (the one before stops working). POST {revoke: true}: none. */
  key: "/api/hachi/daemon-key",
  /**
   * POST hachiDaemonAccountBody: the machine's ChatGPT account, asked of the daemon each time. op "login" (the
   * Owner only): a new device-code sign-in (it supersedes a running one), answered hachiDaemonLoginAnswer once the code
   * came (within HUB_LOGIN_CODE_WAIT_MS); its end comes as the live hachi_daemon_login. op "usage" (any person):
   * hachiDaemonUsageAnswer (within HUB_USAGE_WAIT_MS; `email` only to the Owner). No daemon: OFFLINE.
   */
  account: "/api/hachi/daemon/account",
} as const;

/**
 * A daemon key: hdk_<Hachi's agent id after "mcp:">.<43 random characters>. The Worker finds the account by the agent's
 * grant (as a Hermes wake key: mcp-agents.ts WAKE_KEY_RE); the room keeps only the key's SHA-256. Turning Hachi off and
 * on (a new grant) or a new key makes the old one fail.
 */
export const DAEMON_KEY_RE = /^hdk_([A-Za-z0-9_-]{8,60})\.([A-Za-z0-9_-]{43})$/;
export const daemonKey = string({ min: 56, max: 108, pattern: DAEMON_KEY_RE, format: "daemon-key" });
/** The agent id (mcp:<...>) a daemon key names, or null when it is not one. */
export function daemonKeyAgent(key: unknown): string | null {
  const m = typeof key === "string" ? DAEMON_KEY_RE.exec(key) : null;
  return m ? `mcp:${m[1]}` : null;
}

/** The key route's body and answers (HACHI_DAEMON_PATHS.key). */
export const hachiDaemonKeyBody = object({ revoke: optional(literal(true)) });
export const hachiDaemonKeyIssued = object({ key: daemonKey, url: string({ min: 8, max: 2048, pattern: /^wss?:\/\/[^\s]+$/, format: "ws-url" }) });
export const hachiDaemonKeyRevoked = object({ revoked: literal(true) });
export type HachiDaemonKeyIssued = Infer<typeof hachiDaemonKeyIssued>;

// ---------- limits ----------

/** The daemon sends the exact text HUB_PING this often; the room's auto-response answers HUB_PONG without waking. */
export const HUB_HEARTBEAT_MS = 25_000;
/** Nothing at all from the other side this long: the socket is dead (the daemon redials; the room counts it offline). */
export const HUB_SILENT_MS = 70_000;
/** No hello this long after the upgrade: closed with HELLO_TIMEOUT. */
export const HUB_HELLO_TIMEOUT_MS = 10_000;
/** A turn delivered while no daemon is connected is tried again (the alarm) for this long after it went away, then fails. */
export const HUB_OFFLINE_GRACE_MS = 30_000;
/** While it holds a turn (waiting to start or running) the daemon says `alive` this often; the room moves the deadline on. */
export const HUB_ALIVE_MS = 60_000;
/**
 * A turn pushed to the daemon, or held by one that went away, must be heard of (`started`, `alive`) within this long:
 * the room caps the turn's deadline at now + HUB_START_MS, and `started` / `alive` move it on (a dead socket's turn
 * ends at that deadline, not 20 minutes later).
 */
export const HUB_START_MS = HUB_SILENT_MS + HUB_OFFLINE_GRACE_MS;
/** A tool call (`mcp`) with no `mcp_result` this long fails on the daemon; under the model runtime's own 60 s tool limit. */
export const HUB_TOOL_TIMEOUT_MS = 55_000;
/** The daemon sends `writing` at once for a turn's first text, then at most once per this gap (the last one always goes). */
export const HUB_WRITING_GAP_MS = 100;
/** Turns one daemon holds at once (hello.turns, alive), one per chat. */
export const HUB_TURNS_MAX = 32;
/** A turn's input (the owner's new messages) and its context (the chat so far, used only when a fresh thread opens). */
export const HUB_INPUT_MAX = 100_000;
export const HUB_CONTEXT_MAX = 150_000;
/**
 * MEMORY.md's bytes (UTF-8) a turn is shown whole. A longer one is shown up to here (cut at a line), marked
 * complete="false", with a line asking the model to move detail into notes/*.md: MEMORY.md is an index.
 */
export const HUB_MEMORY_INDEX_MAX = 16_384;
/**
 * The most of MEMORY.md (UTF-8 bytes) a frame carries: memory_file and file give a longer one's start (`cut`), and a
 * file_op put saves at most this. A file longer than this on the machine is never saved over from the page (too_big):
 * nobody edited it whole.
 */
export const HUB_MEMORY_FILE_MAX = 65_536;
/** The room waits this long for the answer to a file_op. */
export const HUB_FILE_WAIT_MS = 15_000;
/** hachi_writing's text and an answer: the chat's own limits (limits.ts HACHI_CHAT_WRITING_MAX, HACHI_CHAT_ANSWER_MAX). */
export const HUB_WRITING_MAX = HACHI_CHAT_WRITING_MAX;
export const HUB_ANSWER_MAX = HACHI_CHAT_ANSWER_MAX;
/** A step's detail: a story line's detail (limits.ts STEP_DETAIL_MAX). */
export const HUB_STEP_DETAIL_MAX = STEP_DETAIL_MAX;
/**
 * Task #510: the steers of one turn (limits.ts HUB_STEERS_MAX) and the parts of one turn's text: the chat's own number
 * (limits.ts HACHI_CHAT_PARTS_MAX; part indexes 0 to HUB_PARTS_MAX - 1, the last one holds every message after it).
 */
export { HUB_STEERS_MAX } from "./limits.ts";
export const HUB_PARTS_MAX = HACHI_CHAT_PARTS_MAX;
/** Tools Hachi's cloud lists (mcp.ts toolsFor) at most, for the daemon's MCP server. */
export const HUB_TOOLS_MAX = 256;
/** The oldest model runtime (its CLI's x.y.z) the daemon runs on; older: hachi_daemon.model "outdated", turns fail at once. */
export const HUB_CODEX_MIN = "0.166.0";
/** The exact heartbeat texts (Room: ctx.setWebSocketAutoResponse). Not frames: never parsed as one. */
export const HUB_PING = '{"type":"ping"}';
export const HUB_PONG = '{"type":"pong"}';

/**
 * Tools of /mcp the daemon's model is never offered: the setup a connected agent does for itself and the base64 uploads
 * (shapes.ts HACHI_SKIP_TOOLS, the one list that agent/runner/runner.ts SKIP is made from too), and the request tools a
 * hub turn does without (its input comes in `turn`, its answer is the turn's last text). The room leaves them out of
 * tools/list and refuses a call of one (but HUB_DAEMON_CALLS's: hubToolCallable).
 */
export const HUB_SKIP_TOOLS: ReadonlySet<string> = new Set([...HACHI_SKIP_TOOLS, "get_request", "submit_result", "report_task"]);
/**
 * Of HUB_SKIP_TOOLS, the ones the daemon itself calls (never the model: they are never listed): the chunked upload,
 * for its own upload_local_file (upload_begin's answer gives the chunk size; the room enforces the file's size).
 */
export const HUB_DAEMON_CALLS: ReadonlySet<string> = new Set(["upload_begin", "upload_chunk", "upload_commit"]);
/**
 * Tools the daemon lists and runs itself, on the machine (their description and schema are the daemon's own): no
 * tool of /mcp's. upload_local_file: a file of the chat's folder, up through HUB_DAEMON_CALLS, for a draft's or a
 * DocuSign envelope's uploadId. hachi-browser: the turn's browser in the cloud (HUB_BROWSER_TOOL). The room never
 * lists them and refuses a tools/call of one.
 */
export const HUB_DAEMON_TOOLS: ReadonlySet<string> = new Set(["upload_local_file", "hachi-browser"]);
/** Whether the room runs a daemon's tools/call of `name` (a skipped tool only when the daemon itself makes it). */
export function hubToolCallable(name: string): boolean {
  return !HUB_DAEMON_TOOLS.has(name) && (!HUB_SKIP_TOOLS.has(name) || HUB_DAEMON_CALLS.has(name));
}
/**
 * Tools of /mcp whose answer gives an `uploadUrl` for each file the model named by size (a top-level one, or one per
 * `files[]` entry): the sandboxed shell has no network for the curl their description says, so the daemon adds an
 * optional `path` (a file of the chat's folder) to that file in the tool's schema, takes it out of the call, and PUTs the
 * file to its uploadUrl itself (Hachi's own origin only).
 */
export const HUB_PUT_TOOLS: ReadonlySet<string> = new Set(["artifact_create", "artifact_update", "vault_push"]);
/**
 * Tools the room itself lists and runs for a hub turn only (no tool of /mcp's, never the daemon's).
 * mark_session_done {}: the turn's own pup session is marked done (listed on a pup session's turn only; never another
 * session, never Main). handoff_browser {message}: the turn's browser handed to the owner for one step, on the
 * old path's hand-off card; task #510: the turn then ends (it waits for nothing), the browser stays open, and their Done or
 * Skip comes later as a new message. withdraw_card {questionId}: one of this chat's open cards taken back (the owner
 * answered in the chat instead): closed with no message and no turn. ask_tool {tool}: a card to turn a tool or a skill on
 * (or connect a tool); the turn ends, and turning it on comes later as a new message.
 * (#456) create_task {title}, update_task {task, title?, done?} and list_tasks {}: a pup's turn opens a new session of its
 * own pup (a task tab), renames, closes or reopens one, or lists them (listed on a pup's turn only; never another pup's;
 * HACHI-AX #9: never on Hachi's own turns, which are refused a call of one).
 * Task:#8 draft_feedback {kind, message}: a card with feedback to Hachi's team the agent drafted for the owner,
 * whose button opens the page's feedback form with it (the owner sends it there); neither of its answers starts a turn.
 * Task:#27 report_misrouted {chatID, why}: a pup's turn hands back a chat dynamic delegation sorted to it
 * (listed on a pup's turn only; only an automatic hand-off the turn takes up, of a chat it read): the chat goes back to the
 * owner (You) and the hand-off ends; the why is kept for Hachi's team, never shown to the owner.
 *:#27 draft_pup {name, instructions, avatar?}: a card with a new pup Hachi drafted, which the person
 * reviews and creates on the web (create_pup {card}); pups_overview {}: the workspace's pups, read only (how many of
 * MAX_PUPS, each one's id, name and the start of its instructions, and whether one more can be made). Both are Hachi's
 * alone: never listed on a pup's turn (refused there), and draft_pup is refused in a session of Hachi's own (a hand-off's).
 */
/** HAC-235: the room's reminder tools of a hub turn (room-reminders.ts): an agent's own reminders, set, read and changed by it. */
export const HUB_REMINDER_TOOLS_LIST = ["schedule_reminder", "list_reminders", "snooze_reminder", "update_reminder", "cancel_reminder", "reminder_log"] as const;
export const HUB_ROOM_TOOLS: ReadonlySet<string> = new Set(["mark_session_done", "handoff_browser", "create_task", "update_task", "list_tasks", "withdraw_card", "ask_tool", ...HUB_REMINDER_TOOLS_LIST, "draft_feedback", "report_misrouted", "draft_pup", "pups_overview"]);
/**
 * HAC-235: the agent Worker's old routine tools, which the room's reminder tools replaced (step 6). The Worker no longer has
 * them (HAC-207 PR-8; PR-9 deleted the routines it kept, all moved to reminders first); the names stay refused (neither
 * listed nor run) so a stale model call never reaches the Worker.
 */
export const HUB_WORKER_ROUTINE_TOOLS: ReadonlySet<string> = new Set(["schedule_routine", "list_routines", "cancel_routine"]);
/** The one built-in skill a hub chat may read (the generic PDF-form guide): the others name tools the machine lacks. */
export const HUB_BUILT_IN_SKILL = "fill-form";
/**
 * #459 (G7): whether the "/" menu offers skill `id` while the machine runs Hachi (its hachi_daemon message says so): the
 * person's own (u-) and HUB_BUILT_IN_SKILL. A pup's own skills are files in its folder's skills/ (hubSkillFoldersBlock),
 * read by the model itself.
 */
export function hubSkillReadable(id: unknown): id is string {
  return typeof id === "string" && (id === HUB_BUILT_IN_SKILL || CUSTOM_SKILL_ID_RE.test(id));
}
/**
 * The agent Worker's old memory tools. A daemon is never listed them, and the room refuses its call of one: its memory is
 * files the model writes itself. The Worker no longer has them (HAC-207 PR-8; PR-9 deleted the legacy memory they wrote);
 * the names stay refused so a stale model call never reaches the Worker.
 */
export const HUB_WORKER_MEMORY_TOOLS: ReadonlySet<string> = new Set(["remember", "forget"]);
/** Whether the room lists (and runs) the agent Worker's tool `name`. */
export function hubWorkerToolListed(name: string): boolean {
  return !HUB_WORKER_MEMORY_TOOLS.has(name);
}

// ---------- memory as files ----------
//
// A lane's memory is its folder's MEMORY.md (an index, kept short) and notes/*.md (the detail). The model reads and writes
// them with its own file tools; the daemon reads MEMORY.md (never anything else of it) only through the machine's files
// door, to show it at a turn's start, to report it (memory_file), and for the page's file_op.

/**
 * Whose memory: "main" (the Owner's Hachi Main), "@p_<22>" (a Member's own Main) or "<pup>/*" (a pup: all its
 * sessions keep one folder, as they keep one thread). hubMemoryLane gives a chat's.
 */
export const HUB_LANE_RE = /^(main|@p_[A-Za-z0-9_-]{22}|[a-z][a-z0-9-]{0,31}\/\*)$/;
export const hubLane = string({ min: 3, max: 40, pattern: HUB_LANE_RE, format: "hub-lane" });
/**
 * The memory lane of a chat (HUB_CHAT_RE): a pup's session's is its pup's; the Owner's and a Member's Main are their own.
 * HAC-207: a session of Hachi's own ("main/hcs_...") is the Owner's Main's ("main").
 */
export function hubMemoryLane(chat: string): string {
  if (hubHachiSession(chat)) return "main";
  const i = chat.indexOf("/");
  return i > 0 ? `${chat.slice(0, i)}/*` : chat;
}
/** A file's version: the SHA-256 of its bytes, in hex. */
export const hubFileHash = string({ min: 64, max: 64, pattern: /^[0-9a-f]{64}$/, format: "sha256-hex" });
/** Why a file_op did not do what it asked (file.error). */
export const HUB_FILE_ERRORS = ["conflict", "missing", "too_big", "failed"] as const;
export type HubFileError = (typeof HUB_FILE_ERRORS)[number];
const fileSize = integer({ min: 0, max: 67_108_864 });
const fileText = text({ max: HUB_MEMORY_FILE_MAX });

/**
 * get_memory_file and put_memory_file's answer (cloud actions): a lane's MEMORY.md for a person's page. `own`: whose
 * ("main": the caller's own Main, a pup's id: that pup's). `state`: file (text, hash, size; `cut`: only its start, the
 * file is longer than HUB_MEMORY_FILE_MAX bytes, and is never saved over from the page), none (the machine has no
 * MEMORY.md there), unknown (no copy here and the machine was not asked or did not answer). `source`: machine (read or
 * saved on the machine just now) or copy (the room's last copy, as the machine reported it at `at`).
 */
export const HACHI_MEMORY_FILE_STATES = ["file", "none", "unknown"] as const;
export const hachiMemoryFile = refine(
  object({
    own: string({ min: 1, max: 32, pattern: PUP_ID_PATTERN, format: "hachi-memory-own" }),
    state: enumOf(HACHI_MEMORY_FILE_STATES),
    text: optional(text({ max: HUB_MEMORY_FILE_MAX })),
    hash: optional(string({ min: 64, max: 64, pattern: /^[0-9a-f]{64}$/, format: "sha256-hex" })),
    size: optional(integer({ min: 0, max: 67_108_864 })),
    cut: optional(literal(true)),
    source: enumOf(["machine", "copy"] as const),
    at: nullable(isoDateTime()),
  }),
  (f) => (f.state === "file" ? (f.text === undefined || f.hash === undefined || f.size === undefined ? "a file needs text, hash and size" : null) : f.text !== undefined || f.hash !== undefined || f.size !== undefined || f.cut !== undefined ? "only a file has text" : null),
);
export type HachiMemoryFile = Infer<typeof hachiMemoryFile>;

// ---------- a lane's folder, for a person's page ----------
//
// The "About this pup" dialog's Files tab (list_pup_files, hachi-chat.ts) on a company with its own machine: one folder of
// the pup's own folder there (its MEMORY.md, notes/ and what it made), read only, one folder per dir_op. The limits and
// the names never listed are hachi-chat.ts's (MAX_PUP_FILES, PUP_FILE_*, PUP_FILES_HIDDEN_*, pupFilePath, pupFileEntry).
// The hidden names and the three patterns of a name (control, zero-width or direction-changing characters, half a surrogate
// pair) are shapes.ts's, written there only; the limits and the name rules are written again here (this file imports
// nothing of hachi-chat.ts) and held equal by protocol/test/hachi-hub.test.ts.

/** The most entries a `dir` names (`more`: the folder holds more). */
export const HUB_DIR_MAX = 500;
/** How long the room waits for a `dir` (under list_pup_files' own time, so the page hears the room's words). */
export const HUB_DIR_WAIT_MS = 8_000;
export const HUB_DIR_PATH_MAX = 1024;
export const HUB_DIR_PATH_PARTS_MAX = 16;
export const HUB_DIR_NAME_MAX_BYTES = 255;
/** Never named right in the lane's folder; never named at any level, as is any name starting with "." ("." and ".." too). The two lists: shapes.ts. */
export const HUB_DIR_HIDDEN_ROOT = PUP_FILES_HIDDEN_ROOT;
export const HUB_DIR_HIDDEN_ANY = PUP_FILES_HIDDEN_ANY;
const dirUtf8 = new TextEncoder();
/** Whether a name is hidden: `root` says it is right in the lane's folder. */
export function hubDirHidden(name: string, root: boolean): boolean {
  return name.startsWith(".") || (HUB_DIR_HIDDEN_ANY as readonly string[]).includes(name) || (root && (HUB_DIR_HIDDEN_ROOT as readonly string[]).includes(name));
}
/**
 * Whether `name` is one a `dir` names and a dir_op's path may hold as a part (`root`: its first): not empty, no "/", no
 * control, zero-width or direction-changing character, whole UTF-8, not hidden, at most HUB_DIR_NAME_MAX_BYTES bytes.
 */
export function hubDirName(name: string, root: boolean): boolean {
  return name !== "" && !name.includes("/") && !CONTROL_CHARS_RE.test(name) && !NAME_FORMAT_CHARS_RE.test(name) && !LONE_SURROGATE_RE.test(name) && !hubDirHidden(name, root) && dirUtf8.encode(name).byteLength <= HUB_DIR_NAME_MAX_BYTES;
}
/** A folder inside a lane's folder: "a/b/c" (hachi-chat.ts pupFilePath's rules: relative, 1..16 parts, no "." or "..", none hidden). */
export const hubDirPath = refine(string({ min: 1, max: HUB_DIR_PATH_MAX, format: "hub-dir-path" }), (v) => {
  const parts = v.split("/");
  if (parts.length > HUB_DIR_PATH_PARTS_MAX) return `must have at most ${HUB_DIR_PATH_PARTS_MAX} parts`;
  return parts.every((part, i) => hubDirName(part, i === 0)) ? null : "each part must be a name a folder lists";
});
/** One entry of a folder (hachi-chat.ts pupFileEntry): a folder or a plain file (`size` in bytes, files only). Never a link or anything else. */
export const hubDirEntry = refine(
  object({
    name: refine(string({ min: 1, max: HUB_DIR_NAME_MAX_BYTES }), (v) => (hubDirName(v, false) ? null : "not a name a folder lists")),
    kind: enumOf(["folder", "file"] as const),
    size: optional(integer({ min: 0, max: Number.MAX_SAFE_INTEGER })),
    modifiedAt: isoDateTime(),
  }),
  (e) => ((e.kind === "file") === (e.size !== undefined) ? null : "a file has a size, a folder none"),
);
export type HubDirEntry = Infer<typeof hubDirEntry>;
/** Why a dir_op gave no list (dir.error): missing (no such folder there, or a link or a file on its way: one answer for all), failed (the machine could not read it). */
export const HUB_DIR_ERRORS = ["missing", "failed"] as const;

// ---------- a pup is one folder ----------
//
// Task #471 (2026-12-14): a pup is one folder on the machine, /data/agents/<pup>/: MEMORY.md (its Role, then the
// index), notes/, skills/<name>/SKILL.md (and that skill's other files), forms/. A template from the Pup library
// (pup-library.ts) is a folder of the same shape; adding it is copying its files into the new pup's folder (pup_op make
// with `install`), all or nothing, and the copy is the pup's own from then on. The daemon touches the folder only through
// the machine's files door, never following a link, and nothing it is asked names a path outside the lane's folder.

/**
 * The most bytes of a file one frame carries: a pull_result's chunk of a template's file, a lane_file's chunk of a
 * get, a lane_file_op put's whole file. As base64 (HUB_CHUNK_BASE64_MAX) with the rest of its frame it fits MAX_FRAME_BYTES.
 */
export const HUB_CHUNK_BYTES = 524_288;
export const HUB_CHUNK_BASE64_MAX = Math.ceil(HUB_CHUNK_BYTES / 3) * 4;
/** A template's files at most: this many, each at most HUB_TEMPLATE_FILE_MAX bytes, HUB_TEMPLATE_BYTES_MAX in all. */
export const HUB_TEMPLATE_FILES_MAX = 200;
export const HUB_TEMPLATE_FILE_MAX = 16 * 1024 * 1024;
export const HUB_TEMPLATE_BYTES_MAX = 64 * 1024 * 1024;
/** The largest file a lane_file_op get reads (a chunk at a time): a bigger one is too_big. */
export const HUB_LANE_FILE_MAX = 16 * 1024 * 1024;
/** The room waits this long for a lane_file (but a delete's), and for the pup_result of a make without install. */
export const HUB_LANE_FILE_WAIT_MS = 15_000;
/**
 * The room waits this long for the pup_result of a drop and for the lane_file of a delete: the files door may take
 * its whole 120 s on a big folder (100000 names), and a little more.
 */
export const HUB_DROP_WAIT_MS = 130_000;
/** The room waits this long for the pup_result of an install, from when it sent the pup_op. */
export const HUB_INSTALL_WAIT_MS = 180_000;
/** For an install, a machine that is away is woken (room-box heal) and its hello waited for this long. */
export const HUB_WAKE_WAIT_MS = 90_000;
/** The daemon waits this long for one pull_result; none in time fails the install (error "pull"). */
export const HUB_PULL_WAIT_MS = 30_000;
/** A template's id (pup-library.ts PUP_TEMPLATE_ID_RE is this one): lower-case words joined by "-". */
export const HUB_TEMPLATE_ID_RE = /^[a-z0-9]+(?:-[a-z0-9]+){0,7}$/;
export const HUB_TEMPLATE_VERSION_MAX = 1_000_000;

/**
 * A path inside a lane's folder, of a file or a folder: hubDirPath's rules (relative, 1 to 16 parts, no "." or "..",
 * no part hidden, none that could show as another), so ".hachi" and "sessions" right in the folder are never reached.
 */
export const hubFilePath = hubDirPath;
/** One file of an install: its path in the pup's folder, its size and the SHA-256 of its bytes (hex). */
export const hubInstallFile = object({ path: hubFilePath, size: integer({ min: 0, max: HUB_TEMPLATE_FILE_MAX }), sha256: hubFileHash });
export type HubInstallFile = Infer<typeof hubInstallFile>;
/**
 * Whether a list of files can be one folder: each path once, none a folder of another ("a" and "a/b"), at most
 * HUB_TEMPLATE_FILES_MAX files and HUB_TEMPLATE_BYTES_MAX bytes in all. Null when it can; else what is wrong.
 */
export function hubFilesProblem(files: readonly { path: string; size: number }[]): string | null {
  if (files.length > HUB_TEMPLATE_FILES_MAX) return `at most ${HUB_TEMPLATE_FILES_MAX} files`;
  const paths = new Set<string>();
  let total = 0;
  for (const f of files) {
    if (paths.has(f.path)) return `${f.path} is named twice`;
    paths.add(f.path);
    total += f.size;
  }
  if (total > HUB_TEMPLATE_BYTES_MAX) return `at most ${HUB_TEMPLATE_BYTES_MAX} bytes in all`;
  for (const p of paths) {
    const parts = p.split("/");
    for (let i = 1; i < parts.length; i++) if (paths.has(parts.slice(0, i).join("/"))) return `${parts.slice(0, i).join("/")} is a file and a folder`;
  }
  return null;
}
/**
 * What a pup_op make installs: the template (its id and version, for the daemon's log) and its files. Each file's
 * bytes are fetched with pull (this pup_op's id as `install`, the file's path), checked against its size and SHA-256,
 * then written.
 */
export const hubInstall = refine(
  object({
    template: string({ min: 3, max: 48, pattern: HUB_TEMPLATE_ID_RE, format: "pup-template-id" }),
    version: integer({ min: 1, max: HUB_TEMPLATE_VERSION_MAX }),
    files: array(hubInstallFile, { min: 1, max: HUB_TEMPLATE_FILES_MAX }),
  }),
  (i) => hubFilesProblem(i.files),
);
export type HubInstall = Infer<typeof hubInstall>;
/**
 * Why a pup_op did not do what it asked (pup_result.error): exists (an install into a folder that already holds
 * something: the folder is left as it is), pull (a file could not be fetched: pull_result not ok, or none in time),
 * verify (a file fetched is not the size or SHA-256 the install says), failed (the machine could not make, write or
 * delete). After any error of an install the daemon has taken away everything it wrote (and the folder, which it made).
 */
export const HUB_PUP_ERRORS = ["exists", "pull", "verify", "failed"] as const;
export type HubPupError = (typeof HUB_PUP_ERRORS)[number];
/** Why a pull got no bytes (pull_result.error): missing (no such install waiting, or no such file in it), failed (the room could not read it). */
export const HUB_PULL_ERRORS = ["missing", "failed"] as const;
/**
 * Why a lane_file_op did not do what it asked (lane_file.error): missing (get: no plain file there; delete: nothing
 * there; a link, or anything that is no folder, on the way is "missing" too), conflict (put: what is there is not the
 * `base` version: another file, a folder, a link, or nothing where a base was given), too_big (get: the file is over
 * HUB_LANE_FILE_MAX), failed (the machine could not read, write or delete). move: missing (nothing at its path),
 * conflict (something at `to` and no `exchange`), failed.
 */
export const HUB_LANE_FILE_ERRORS = ["missing", "conflict", "too_big", "failed"] as const;
export type HubLaneFileError = (typeof HUB_LANE_FILE_ERRORS)[number];
const chunk = base64({ max: HUB_CHUNK_BASE64_MAX });
const laneFileSize = integer({ min: 0, max: Number.MAX_SAFE_INTEGER });

// ---------- a skill folder's SKILL.md ----------
//
// A skill is a folder of skills/ that holds a SKILL.md (the open Agent Skills format). The daemon lists them through the
// files door (at most HUB_PUP_SKILLS_MAX folders a tier, by name, each SKILL.md read only when it is a plain file of at
// most HUB_PUP_SKILL_MD_MAX bytes). The model reads a skill's files itself (its working folder is the lane's).

export const HUB_PUP_SKILLS_DIR = "skills";
export const HUB_PUP_SKILL_FILE = "SKILL.md";
/** The most of a pup's skills listed (the first by name); more: the block says so. */
export const HUB_PUP_SKILLS_MAX = 32;
/** A SKILL.md longer than this is not read: its skill is listed with HUB_PUP_SKILL_UNREAD. */
export const HUB_PUP_SKILL_MD_MAX = 65_536;
/** A skill's name and description as listed, cut to these (the Agent Skills format's own maximums, limits.ts). */
export const HUB_PUP_SKILL_NAME_MAX = SKILL_NAME_MAX;
export const HUB_PUP_SKILL_DESC_MAX = SKILL_SENTENCE_MAX;
/** The description of a skill whose SKILL.md has none, or could not be read. */
export const HUB_PUP_SKILL_NO_DESC = "(no description: read its SKILL.md)";
export const HUB_PUP_SKILL_UNREAD = "(its SKILL.md could not be read here: read it yourself)";
export type HubPupSkill = { name: string; description: string; path: string };

const unquote = (v: string) => {
  const q = /^(["'])([\s\S]*)\1$/.exec(v);
  return !q ? v : q[1] === "'" ? q[2]!.replace(/''/g, "'") : q[2]!;
};
/** `s` as one line: every run of white space (line breaks too) one space, trimmed, control characters dropped, cut to `max`. */
const oneLine = (s: string, max: number) => hubText(s.replace(/\s+/g, " ").trim(), max).trim();
/**
 * `name` and `description` of a SKILL.md's front matter: it starts the file ("---" alone on the first line, a BOM
 * and CRLF taken) and ends at the next "---" line; `key: value` lines at the top level, quotes around a value taken off; a
 * block value (`>` or `|` and its indented lines) and a plain value going on in indented lines are made one line. Nested
 * keys, lists and every other key are skipped. Null: no front matter.
 */
export function hubSkillFront(textIn: string): { name?: string; description?: string } | null {
  const t = textIn.replace(/^﻿/, "").replace(/\r\n?/g, "\n");
  const fm = /^---[ \t]*\n(?:([\s\S]*?)\n)?---[ \t]*(?:\n|$)/.exec(t);
  if (!fm) return null;
  const out: { name?: string; description?: string } = {};
  let block: { key: "name" | "description"; lines: string[] } | null = null;
  const done = () => {
    const v = block ? block.lines.map((l) => l.trim()).filter(Boolean).join(" ") : "";
    if (block && v) out[block.key] = v;
    block = null;
  };
  for (const line of (fm[1] ?? "").split("\n")) {
    if (block && (!line.trim() || /^\s/.test(line))) {
      block.lines.push(line);
      continue;
    }
    done();
    const kv = /^(name|description):\s*(.*)$/.exec(line);
    if (!kv) continue;
    const key = kv[1] as "name" | "description";
    const raw = kv[2]!.trim();
    if (/^[|>][+-]?$/.test(raw)) block = { key, lines: [] };
    else if (/^["']/.test(raw)) out[key] = unquote(raw);
    else if (raw) block = { key, lines: [raw] };
  }
  done();
  return out;
}
/**
 * One of a pup's skills as listed: the folder `folder` of skills/ and its SKILL.md's text (null: it could not be
 * read, or is over HUB_PUP_SKILL_MD_MAX). Its name is the front matter's (else the folder's), its description the front
 * matter's (else HUB_PUP_SKILL_NO_DESC), each one line within its maximum.
 */
export function hubPupSkill(folder: string, skillMd: string | null): HubPupSkill {
  const front = skillMd === null ? null : hubSkillFront(skillMd);
  const name = oneLine(front?.name ?? "", HUB_PUP_SKILL_NAME_MAX) || oneLine(folder, HUB_PUP_SKILL_NAME_MAX);
  const description = skillMd === null ? HUB_PUP_SKILL_UNREAD : oneLine(front?.description ?? "", HUB_PUP_SKILL_DESC_MAX) || HUB_PUP_SKILL_NO_DESC;
  return { name, description, path: `${HUB_PUP_SKILLS_DIR}/${folder}/${HUB_PUP_SKILL_FILE}` };
}
// ---------- every agent's skills are folders, listed by the daemon ----------
//
// Task #472 (2026-12-14): on the machine every agent (the Owner's Main, a Member's Main, a pup) has three tiers of
// skills, each a folder with a SKILL.md that the model reads itself: its own (skills/ in its folder, which it may write),
// the company's shared ones (/data/shared/skills, which only the daemon writes, through the files door's root "shared",
// for the Owner's page) and the built-in ones baked into the machine image (/opt/hachi/skills, root's). A shared folder
// with a built-in's name hides that built-in. An agent's own and a shared one of the same name are both listed: the model
// picks (no switch). At a turn's start the daemon lists them as it lists a pup's (at most HUB_PUP_SKILLS_MAX a tier, by
// folder name, a SKILL.md read only when it is a plain file of at most HUB_PUP_SKILL_MD_MAX bytes) and shows
// hubSkillFoldersBlock on a fresh thread, after a compaction and when it changed. No skill of the room's (u-, fill-form)
// and no person's skill reaches another agent.

/** The files door's root of the company's shared folder (/data/shared): dir_op's and lane_file_op's `root`. */
export const HUB_SHARED_ROOT = "shared";
/** Where the model reads the company's shared skills on the machine image (the root "shared", its skills/). */
export const HUB_SHARED_SKILLS_DIR = "/data/shared/skills";
/** Where the machine image keeps the built-in skills (box/image/bake.sh install_skills): root's, read only. */
export const HUB_BUILT_IN_SKILLS_DIR = "/opt/hachi/skills";
/**
 * Whether `path` is one a dir_op (`file` false: skills/ itself or a folder in it) or a lane_file_op (`file` true: a
 * file or folder inside skills/) of the shared folder or of a Main's lane may name: nothing of those outside skills/.
 */
export function hubSkillsPath(path: string | undefined, file: boolean): boolean {
  const parts = (path ?? "").split("/");
  return parts[0] === HUB_PUP_SKILLS_DIR && parts.length >= (file ? 2 : 1);
}
/** Whether a dir_op or a lane_file_op names the shared folder or a Main's lane (not a pup's): inside skills/ only. */
export function hubSkillsTarget(f: { lane?: string | undefined; root?: string | undefined }): boolean {
  return f.root !== undefined || (f.lane !== undefined && !f.lane.endsWith("/*"));
}
/** The start of a staging folder's name in skills/ (put_box_skill): never a skill's folder (skillFolderOf makes no "_"). The word: shapes.ts. */
export { BOX_SKILL_STAGING_PREFIX } from "./shapes.ts";
/** A staging folder this old (by its time) is one a put left behind: the next put takes it away. */
export const BOX_SKILL_STAGING_STALE_MS = 10 * 60_000;
/** Names the backup never packs, at any depth (cloud room-box-backup.ts EXCLUDE, and the tar line's node_modules). */
export const BOX_SKILL_UNBACKED = ["auth.json", "node_modules"] as const;
/** A staging folder's name: the prefix and 8 hex digits. */
export const boxSkillStagingName = (id: string) => `${BOX_SKILL_STAGING_PREFIX}${id}`;
export const isBoxSkillStaging = (name: string) => /^_staging-[0-9a-f]{8}$/.test(name);

/** Whether `name` may be a skill's folder in skills/: hubDirName's, and no name the machine keeps (as a lane's own top would). */
export function boxSkillFolderName(name: string): boolean {
  return hubDirName(name, true) && !name.startsWith(BOX_SKILL_STAGING_PREFIX) && !(BOX_SKILL_UNBACKED as readonly string[]).includes(name);
}
/**
 * Whether `path` (relative to skills/: "<folder>" or "<folder>/<path in the skill>") is one every op may name: its folder
 * boxSkillFolderName's, each other part hubDirName's and none the backup leaves out, and its staged form
 * ("skills/_staging-xxxxxxxx/<path>") within HUB_DIR_PATH_PARTS_MAX parts and HUB_DIR_PATH_MAX bytes.
 */
export function boxSkillPathOk(path: string): boolean {
  const parts = path.split("/");
  if (!boxSkillFolderName(parts[0]!)) return false;
  if (!parts.every((x) => hubDirName(x, false) && !(BOX_SKILL_UNBACKED as readonly string[]).includes(x))) return false;
  const staged = `${HUB_PUP_SKILLS_DIR}/${boxSkillStagingName("00000000")}/${path}`;
  return parts.length + 2 <= HUB_DIR_PATH_PARTS_MAX && dirUtf8.encode(staged).byteLength <= HUB_DIR_PATH_MAX;
}
/**
 * The same rule for a path of an op on the machine (lane_file_op, dir_op: the daemon checks it, the cloud asks only such
 * paths): "skills" itself, "skills/<path>" with a boxSkillPathOk path, or a staging folder of a put
 * ("skills/_staging-<8 hex>", and "skills/_staging-<8 hex>/<path>" with a boxSkillPathOk path).
 */
export function boxSkillOpPathOk(path: string): boolean {
  if (path === HUB_PUP_SKILLS_DIR) return true;
  if (!path.startsWith(`${HUB_PUP_SKILLS_DIR}/`)) return false;
  const rest = path.slice(HUB_PUP_SKILLS_DIR.length + 1);
  const slash = rest.indexOf("/");
  const top = slash < 0 ? rest : rest.slice(0, slash);
  if (isBoxSkillStaging(top)) return slash < 0 || boxSkillPathOk(rest.slice(slash + 1));
  return boxSkillPathOk(rest);
}
/** One skill as hubSkillFoldersBlock lists it: hubPupSkill's, its path in its tier's folder `dir`, and its folder. */
export type HubListedSkill = HubPupSkill & { folder: string };
export function hubListedSkill(dir: string, folder: string, skillMd: string | null): HubListedSkill {
  return { ...hubPupSkill(folder, skillMd), path: `${dir}/${folder}/${HUB_PUP_SKILL_FILE}`, folder };
}
/** A tier: the folder its paths are in ("skills" for an agent's own: its working folder's), its skills, and whether it holds more than listed. */
export type HubSkillsTier = { dir: string; skills: readonly HubListedSkill[]; more: boolean };
/**
 * The block every turn starts with for its skills now: the agent's own, the company's shared ones and the built-in
 * ones, one line each ("- <name>: <description> (<path>)"), in the order given (the daemon gives them by folder name), each
 * tier "(none)" when empty and saying when it holds more than listed. A built-in whose folder a shared skill has is left
 * out (the shared one hides it). An own and a shared skill of the same folder or name: one line says the model picks.
 * The skills' own words can never close the block early.
 */
export function hubSkillFoldersBlock(t: { own: HubSkillsTier; shared: HubSkillsTier; builtIn: HubSkillsTier }): string {
  const safe = (s: string) => s.replace(/<\/(skill-folders)/giu, "<\\/$1");
  const shared = new Set(t.shared.skills.map((s) => s.folder));
  const tier = (head: string, x: HubSkillsTier, skills: readonly HubListedSkill[]) => {
    const lines = [head, ...skills.map((s) => `- ${safe(s.name)}: ${safe(s.description)} (${safe(s.path)})`)];
    if (!skills.length) lines.push("(none)");
    if (x.more) lines.push(`(only the first ${skills.length} are listed: see ${safe(x.dir)}/ for the rest)`);
    return lines;
  };
  const key = (s: HubListedSkill) => [s.folder.toLowerCase(), s.name.toLowerCase()];
  const sharedKeys = new Set(t.shared.skills.flatMap(key));
  const clash = t.own.skills.some((s) => key(s).some((k) => sharedKeys.has(k)));
  return [
    "<skill-folders>",
    `Your skills: each is a folder with a ${HUB_PUP_SKILL_FILE}. Before you do work one of them is for, read its ${HUB_PUP_SKILL_FILE} (the path below) and follow it; its other files are in the same folder.`,
    ...tier(`Your own (${HUB_PUP_SKILLS_DIR}/ in your folder: yours to add to and change):`, t.own, t.own.skills),
    ...tier("The company's (shared by every agent of the company; read only):", t.shared, t.shared.skills),
    ...tier("Built in (read only):", t.builtIn, t.builtIn.skills.filter((s) => !shared.has(s.folder))),
    ...(clash ? ["One of your own and one of the company's have the same name: pick the one that fits the work."] : []),
    "</skill-folders>",
  ].join("\n");
}

/** UTF-8 bytes of one code point (a lone surrogate: the replacement character's 3). */
const utf8Len = (cp: number) => (cp < 0x80 ? 1 : cp < 0x800 ? 2 : cp < 0x10000 ? 3 : 4);
/**
 * The start of `s` within `maxBytes` bytes of UTF-8, and whether it is cut: never inside a character, and at the end of
 * its last whole line when it has one.
 */
export function hubHead(s: string, maxBytes: number): { text: string; cut: boolean } {
  if (s.length * 3 <= maxBytes) return { text: s, cut: false };
  let bytes = 0;
  let end = 0;
  for (const ch of s) {
    const b = utf8Len(ch.codePointAt(0)!);
    if (bytes + b > maxBytes) {
      const head = s.slice(0, end);
      const nl = head.lastIndexOf("\n");
      return { text: nl > 0 ? head.slice(0, nl + 1) : head, cut: true };
    }
    bytes += b;
    end += ch.length;
  }
  return { text: s, cut: false };
}

// ---------- the cloud browser ----------
//
// The turn's browser runs in the cloud (Browser Use, the owner's profile: their sign-ins); its DevTools address is a
// bearer capability. The daemon asks the room for it (mcp method "browser/open", no params; answered hubBrowserOpened)
// at the turn's first hachi-browser command, and again only when the browser tool reports the connection gone. The room
// asks the agent Worker (its /hub/tool op browser_open) and gives the address to the daemon alone. The daemon hands it
// to the browser tool's background process on stdin only (never argv, env or a file), runs every command with an empty
// environment but a private HOME, and takes it out of everything it says (hubBrowserRedact). The model's shell never
// reaches it: the model drives the browser through hachi-browser's args alone (hubBrowserArgs).

/** The answer to mcp "browser/open": the turn's browser's DevTools address (to the daemon only). */
export const hubBrowserOpened = object({ cdp: string({ min: 10, max: 2048, pattern: /^(?:wss|https):\/\/[^\s]+$/, format: "cdp-url" }) });
export type HubBrowserOpened = Infer<typeof hubBrowserOpened>;
/** Optional two-letter ISO country code for a residential proxy on browser/open (normalized lowercase for Browser Use v4). */
export const hubBrowserProxy = string({ min: 2, max: 2, pattern: HUB_PROXY_COUNTRY_RE, format: "country-code" });
/** Optional params of mcp "browser/open": residential proxy country (null/absent: default no proxy). */
export const hubBrowserOpenParams = object({ proxyCountry: optional(nullable(hubBrowserProxy)) });
export type HubBrowserOpenParams = Infer<typeof hubBrowserOpenParams>;
/** One hachi-browser call ends within this long, the address asked included (under the model runtime's 60 s). */
export const HUB_BROWSER_CALL_MS = 50_000;
/** A hachi-browser call's arguments: at most this many, each at most HUB_BROWSER_ARG_MAX long. */
export const HUB_BROWSER_ARGS_MAX = 16;
export const HUB_BROWSER_ARG_MAX = 4000;
/** Limits for `hachi-browser upload`: files per call, bytes per file, and total bytes per call. */
export const HUB_BROWSER_UPLOAD_FILES_MAX = 10;
export const HUB_BROWSER_UPLOAD_FILE_MAX = 10 * 1024 * 1024;
export const HUB_BROWSER_UPLOAD_TOTAL_MAX = 25 * 1024 * 1024;
/**
 * The browser tool's commands the model may run, each with the check of the arguments after it (beyond the rules
 * for all: no argument starting with "-", none empty or holding a NUL or line break but fill's and type's text). Only
 * `upload` names local files (checked by the daemon through the conversation's files Door, strictly inside its folder;
 * no `..` traversal segments). No command reads the address (`get cdp-url`), connects, streams, starts a session or a
 * batch, runs script (eval), downloads or installs anything.
 */
const URL_ARG = (a: string): boolean => {
  try {
    const u = new URL(a);
    return (u.protocol === "https:" || u.protocol === "http:") && !!u.hostname && !u.username && !u.password;
  } catch {
    return false;
  }
};
const NO_DOTDOT = (p: string): boolean => !/(?:^|[\\/])\.\.(?:[\\/]|$)/.test(p);
const BROWSER_COMMANDS: Readonly<Record<string, (rest: readonly string[]) => boolean>> = {
  open: (r) => r.length === 1 && URL_ARG(r[0]!),
  snapshot: (r) => r.length === 0,
  click: (r) => r.length === 1,
  fill: (r) => r.length === 2,
  type: (r) => r.length === 2,
  press: (r) => r.length >= 1 && r.length <= 2,
  select: (r) => r.length >= 2,
  check: (r) => r.length === 1,
  uncheck: (r) => r.length === 1,
  scroll: (r) => r.length <= 2,
  wait: (r) => r.length === 1,
  get: (r) => (r.length === 1 && ["title", "url"].includes(r[0]!)) || (r.length === 2 && ["text", "value"].includes(r[0]!)),
  back: (r) => r.length === 0,
  forward: (r) => r.length === 0,
  reload: (r) => r.length === 0,
  tab: (r) => (r.length === 1 && ["list", "new", "close"].includes(r[0]!)) || (r.length === 2 && ((r[0] === "new" && URL_ARG(r[1]!)) || ((r[0] === "switch" || r[0] === "close") && /^[0-9]{1,3}$/.test(r[1]!)))),
  find: (r) => r.length >= 3 && r.length <= 4,
  screenshot: (r) => r.length === 0,
  upload: (r) => r.length >= 2 && r.length <= 1 + HUB_BROWSER_UPLOAD_FILES_MAX && r.slice(1).every(NO_DOTDOT),
};
/** The commands hachi-browser runs, in the order its description names them. */
export const HUB_BROWSER_COMMANDS: readonly string[] = Object.keys(BROWSER_COMMANDS);
/** Commands whose last argument is text typed into the page (it may hold line breaks). */
const TEXT_LAST = new Set(["fill", "type"]);

/**
 * The model's hachi-browser args as the browser tool may get them (the daemon puts its own `--config` and
 * `--session` before them), or why not: a command not in HUB_BROWSER_COMMANDS (connect, stream, session, batch,
 * dashboard, install, upgrade, eval, download, pdf, cookies, state and the rest), a wrong argument for it, any
 * argument starting with "-", empty, or holding a NUL or (but the text of fill and type) a line break.
 */
export function hubBrowserArgs(args: unknown): { ok: true; args: string[] } | { ok: false; message: string } {
  const no = (why: string) => ({ ok: false as const, message: `hachi-browser refused this: ${why}` });
  if (!Array.isArray(args) || args.length < 1 || args.length > HUB_BROWSER_ARGS_MAX || !args.every((a) => typeof a === "string")) return no(`give args as a list of 1 to ${HUB_BROWSER_ARGS_MAX} strings, e.g. ["open", "https://example.com"].`);
  const [cmd, ...rest] = args as string[];
  const check = Object.hasOwn(BROWSER_COMMANDS, cmd!) ? BROWSER_COMMANDS[cmd!] : undefined;
  if (!check) return no(`"${hubText(cmd!, 40)}" is not one of its commands (${HUB_BROWSER_COMMANDS.join(", ")}).`);
  for (const [i, a] of (args as string[]).entries()) {
    if (!a || a.length > HUB_BROWSER_ARG_MAX) return no(`each argument is 1 to ${HUB_BROWSER_ARG_MAX} characters.`);
    if (a.startsWith("-")) return no("no options (an argument starting with \"-\").");
    if (a.includes("\u0000") || (/[\r\n]/.test(a) && !(TEXT_LAST.has(cmd!) && i === args.length - 1))) return no("no line breaks but in the text of fill and type.");
  }
  if (!check(rest)) return no(`wrong arguments for ${cmd} (open and tab new take one http or https address; upload takes a selector/@ref and 1 to ${HUB_BROWSER_UPLOAD_FILES_MAX} paths inside this folder; screenshot, snapshot, back, forward and reload take none; get takes text, title, url or value).`);
  return { ok: true, args: args as string[] };
}

/**
 * Validates the optional `proxy` parameter of hachi-browser: undefined (keep current / default no proxy), null or
 * "none"/"off" (disable proxy), or a two-letter ISO country code normalized to lowercase (e.g. "ca", "us").
 */
export function hubBrowserProxyArg(proxy: unknown): { ok: true; proxy: string | null | undefined } | { ok: false; message: string } {
  if (proxy === undefined) return { ok: true, proxy: undefined };
  if (proxy === null) return { ok: true, proxy: null };
  if (typeof proxy === "string") {
    const low = proxy.trim().toLowerCase();
    if (low === "none" || low === "off") return { ok: true, proxy: null };
    if (/^[a-z]{2}$/.test(low)) return { ok: true, proxy: low };
  }
  return { ok: false, message: 'hachi-browser refused this: proxy must be a two-letter country code (e.g. "ca", "us") or "none".' };
}

/**
 * `s` with the browser's DevTools address `cdp` taken out: the whole address (as it is and URL-encoded), its host,
 * and each part of its path and query that may be an id or a token alone (8 characters or more with a digit, or 16 or
 * more), each replaced by "[browser]". For everything the browser tool says before it goes to the model or a log.
 */
export function hubBrowserRedact(s: string, cdp: string): string {
  const parts = new Set<string>([cdp, encodeURIComponent(cdp)]);
  try {
    const u = new URL(cdp);
    if (u.host) parts.add(u.host);
    if (u.hostname) parts.add(u.hostname);
    for (const p of [...u.pathname.split("/"), ...[...u.searchParams.values()], ...u.hash.slice(1).split(/[&=]/)]) if ((p.length >= 8 && /[0-9]/.test(p)) || p.length >= 16) parts.add(p);
  } catch {
    // Not a URL: the whole of it only.
  }
  // Longest first (the whole address before its host); any case (a host may come back lower-cased).
  const found = [...parts].filter((p) => p.length >= 4).sort((a, b) => b.length - a.length);
  return found.length ? s.replace(new RegExp(found.map((p) => p.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|"), "gi"), "[browser]") : s;
}

/** The daemon's hachi-browser tool as it lists it (its annotations are the daemon's, as for every tool it lists). */
export const HUB_BROWSER_TOOL = {
  name: "hachi-browser",
  description:
    "Your browser in the cloud (signed in where the owner signed in), for this request. Give the command and its arguments as args, e.g. [\"open\", \"https://example.com\"], [\"snapshot\"], [\"click\", \"@e2\"], [\"fill\", \"@e3\", \"some text\"], [\"upload\", \"@e5\", \"files/photo.jpg\"], [\"get\", \"text\", \"@e1\"], [\"screenshot\"]. Commands: open <http(s) address>, snapshot, click, fill, type, press, select, check, uncheck, scroll, wait, get text|title|url|value, back, forward, reload, tab list|new|switch|close, find, screenshot (answered as a picture), upload <selector|@ref> <file>... (files inside this conversation's folder into a page's file field). No options (nothing starting with \"-\") in args. Optional proxy: two-letter country code (e.g. \"ca\", \"us\") for a residential proxy, or \"none\" to turn it off; leave unset by default to save cost, and set only when a skill asks for it or a site blocks the default IP. Where a page needs the owner's own hands (a picture code, a code sent to their phone, a payment), fill everything else, then call handoff_browser.",
  inputSchema: {
    type: "object",
    properties: {
      args: { type: "array", items: { type: "string" }, minItems: 1, maxItems: HUB_BROWSER_ARGS_MAX, description: "The command, then its arguments, one string each." },
      proxy: { type: "string", pattern: "^([a-zA-Z]{2}|[nN][oO][nN][eE]|[oO][fF][fF])$", description: "Optional residential proxy country code (e.g. \"ca\", \"us\"), or \"none\" to turn off. Leave unset by default (no proxy) to save cost; set only when a skill asks for it or a site blocks the default IP." },
    },
    required: ["args"],
    additionalProperties: false,
  },
} as const;

export const HUB_CLOSE_CODES = {
  BAD_FRAME: 4400,
  /** No key, a key that is not this account's current one, or Hachi off: after 3 in a row the daemon stops. */
  UNAUTHENTICATED: 4401,
  /** The Owner revoked the key or made a new one: stop. */
  REVOKED: 4403,
  /** No hello in time, or the room found the socket silent. */
  HELLO_TIMEOUT: 4408,
  /** Another daemon is connected with this key and alive: this one (the newcomer) waits HUB_IN_USE_WAIT_MS, then dials again. */
  IN_USE: 4410,
  TOO_LARGE: 4413,
  /** The account's switch is off (task #477: the workspace is not Enterprise now): dial again after HUB_OFF_WAIT_MS. */
  OFF: 4423,
  /** hello.v is a version this room does not serve (hubVersionServed): dial again after HUB_TOO_OLD_WAIT_MS (a cloud deploy or rollback may come). */
  TOO_OLD: 4426,
} as const;
export const HUB_IN_USE_WAIT_MS = 60_000;
export const HUB_OFF_WAIT_MS = 10 * 60_000;
export const HUB_TOO_OLD_WAIT_MS = 10 * 60_000;
const HUB_STOP = new Set<number>([HUB_CLOSE_CODES.REVOKED]);

/**
 * How long the daemon waits before dialling again after a close with `code` (`attempt`: closes in a row, from 0), or null:
 * stop (the process exits 0: its supervisor restarts only a failure). Unauthenticated three times in a row stops too.
 * TOO_OLD: HUB_TOO_OLD_WAIT_MS (the room may be deployed or rolled back meanwhile; never a stop for good). Otherwise 1 s doubling to 60 s, +/-20% jitter (frames.ts backoffDelay's rule).
 */
export function hubReconnectDelay(code: number, attempt: number, random: () => number = Math.random): number | null {
  if (HUB_STOP.has(code)) return null;
  if (code === HUB_CLOSE_CODES.UNAUTHENTICATED && attempt >= 2) return null;
  if (code === HUB_CLOSE_CODES.OFF) return HUB_OFF_WAIT_MS;
  if (code === HUB_CLOSE_CODES.TOO_OLD) return HUB_TOO_OLD_WAIT_MS;
  const n = Number.isFinite(attempt) && attempt > 0 ? Math.min(Math.floor(attempt), 30) : 0;
  const base = Math.min(RECONNECT_MAX_MS, RECONNECT_MIN_MS * 2 ** n);
  const jittered = Math.round(Math.min(RECONNECT_MAX_MS, Math.max(RECONNECT_MIN_MS, base * (0.8 + 0.4 * random()))));
  return code === HUB_CLOSE_CODES.IN_USE ? Math.max(HUB_IN_USE_WAIT_MS, jittered) : jittered;
}

// ---------- text both sides send ----------

const REFUSED_CHARS = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]|[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/g;
/**
 * `s` as a frame's free text takes it (schema text()): the control characters it refuses (an ANSI escape in a command's
 * output) and lone surrogates dropped, then cut to at most `max` UTF-16 units without splitting a surrogate pair.
 */
export function hubText(s: string, max: number): string {
  const clean = s.replace(REFUSED_CHARS, "");
  if (clean.length <= max) return clean;
  const cut = clean.charCodeAt(max - 1);
  return clean.slice(0, cut >= 0xd800 && cut <= 0xdbff ? max - 1 : max);
}

// ---------- identifiers ----------

/** A turn of one of Hachi's chats (hachi-chat.ts hachiChatRequestID). */
export const hubRequestID = string({ min: AGENT_REQUEST_ID_MIN, max: AGENT_REQUEST_ID_MAX, pattern: HACHI_CHAT_REQUEST_ID_RE, format: "hachi-chat-request-id" });
/** One wake-up of a turn (hachi-agent.ts hachiDeliveryId): the daemon's idempotency key for `turn`. Its pattern: shapes.ts; its length: limits.ts. */
export const hubDeliveryID = string({ min: HACHI_DELIVERY_ID_MIN, max: HACHI_DELIVERY_ID_MAX, pattern: HACHI_DELIVERY_ID_RE, format: "delivery-id" });
/**
 * Task #510: one steer's input, a UUID the room makes (crypto.randomUUID(), lower case): `steer`'s idempotency key, and the
 * id the model runtime echoes when the input entered the conversation (OAR session.steer's inputId takes a UUID only).
 */
export const HUB_INPUT_ID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
export const hubInputID = string({ min: 36, max: 36, pattern: HUB_INPUT_ID_RE, format: "uuid" });
export const isHubInputID = (v: unknown): v is string => typeof v === "string" && HUB_INPUT_ID_RE.test(v);
/**
 * A chat, as the room keys it (cloud hachi-pups.ts MAIN_CHAT, sessionKey; hachi-people.ts personChatKey): "main" (the
 * Owner's Hachi Main), "<pup>/hcs_<...>" (a pup's session), "main/hcs_<...>" (HAC-207, v14: a session of Hachi's own;
 * "main" is no pup's id, PUP_ID_RESERVED) or "@p_<22>" (a Member's own Main, by its opaque person key). Its privacy is the cloud's (every tool call is checked by the turn's requestId, its chat and its person), as on
 * Hachi's own computer.
 */
export const HUB_CHAT_RE = /^(main|[a-z][a-z0-9-]{0,31}\/hcs_[A-Za-z0-9_-]{8,40}|@p_[A-Za-z0-9_-]{22})$/;
export const hubChat = string({ min: 4, max: 80, pattern: HUB_CHAT_RE, format: "hub-chat" });
/** The person key ("p_<22>") of a Member's Main's chat ("@p_<22>"), or null for any other chat. */
export function hubChatPerson(chat: unknown): string | null {
  return typeof chat === "string" && chat.startsWith("@") && HUB_CHAT_RE.test(chat) ? chat.slice(1) : null;
}
/** The chat's generation (hachi-chat.ts epoch): a clear makes a new one, and with it a new thread on the machine. Its pattern: shapes.ts; its length: limits.ts. */
export const hubEpoch = string({ min: HACHI_CHAT_EPOCH_MIN, max: HACHI_CHAT_EPOCH_MAX, pattern: HACHI_CHAT_EPOCH_RE, format: "chat-epoch" });
const versionLike = string({ min: 1, max: 64, pattern: /^[0-9A-Za-z.+_-]+$/, format: "version" });
/** A tool's name as the daemon reports a step (Hachi's own: read_chat; the runtime's own: commandExecution, webSearch). */
const toolName = string({ min: 1, max: 64, pattern: TOOL_NAME_RE, format: "tool-name" });
/** `name` as a step's tool, or "other" when the frame would refuse it. */
export function hubTool(name: unknown): string {
  return typeof name === "string" && TOOL_NAME_RE.test(name) ? name : "other";
}
const callID = integer({ min: 1, max: Number.MAX_SAFE_INTEGER });
const JSON_LIMITS = { maxDepth: 32, maxKeys: 50_000 };

// ---------- the machine's model runtime ----------

/** What the daemon found of the model runtime at its start: installed (and its version) and signed in. */
export const hubCodex = object({
  installed: boolean(),
  version: nullable(versionLike),
  login: enumOf(["logged_in", "logged_out", "unknown"] as const),
});
export type HubCodex = Infer<typeof hubCodex>;
/**
 * What the page is told of the machine's model (hachi_daemon.model). limited: the ChatGPT plan's limit is reached
 * (a turn failed with quota); the room sets it until the limit resets, never hubModelState.
 */
export const HUB_MODEL_STATES = ["ready", "logged_out", "missing", "outdated", "unknown", "limited"] as const;
export type HubModelState = (typeof HUB_MODEL_STATES)[number];

/** Whether x.y.z `v` (leading digits of each part; anything before the first digit ignored) is at least `min`. */
export function hubVersionAtLeast(v: string | null, min: string): boolean {
  const nums = (s: string) => (s.replace(/^[^0-9]*/, "").split(/[.+-]/).slice(0, 3).map((p) => Number.parseInt(p, 10)));
  if (!v || !/[0-9]/.test(v)) return false;
  const a = nums(v);
  const b = nums(min);
  for (let i = 0; i < 3; i++) {
    const x = Number.isFinite(a[i]) ? a[i]! : 0;
    const y = b[i] ?? 0;
    if (x !== y) return x > y;
  }
  return true;
}

/** The page's model state. Only missing and outdated make the room fail a turn at once; a sign-in is tried by the turn itself. */
export function hubModelState(c: HubCodex | null): HubModelState {
  if (!c) return "unknown";
  if (!c.installed) return "missing";
  if (!hubVersionAtLeast(c.version, HUB_CODEX_MIN)) return "outdated";
  return c.login === "logged_in" ? "ready" : c.login;
}

// ---------- the machine's ChatGPT account ----------

/** The room waits this long for a login's code (account with login.state "code") before it answers the HTTP route TIMEOUT. */
export const HUB_LOGIN_CODE_WAIT_MS = 15_000;
/** A login's code works this long (the model runtime's device code): the daemon sets expiresAt = now + this. */
export const HUB_LOGIN_CODE_TTL_MS = 15 * 60_000;
/** The room waits this long for the answer to account_op "usage". */
export const HUB_USAGE_WAIT_MS = 10_000;
/** The room waits this long for the answer to account_op "logout". */
export const HUB_LOGOUT_WAIT_MS = 15_000;
/**
 * Where the Owner enters a login's code: the only verificationUri the room passes on (any other: the login fails,
 * reason "refused"). Codex's device-code flow (its app-server's account/login/start {type: "chatgptDeviceCode"}, relayed
 * unchanged by OAR's runtimes/codex/login.js as the device_code event) answers `${issuer}/codex/device` with issuer
 * https://auth.openai.com (codex-cli 0.177.3: login/src/device_code_auth.rs).
 */
export const HUB_LOGIN_VERIFICATION_URI = "https://auth.openai.com/codex/device";
/**
 * A login's user code as the room passes it on: groups of capital letters and digits joined by "-" (RFC 8628's form;
 * the vendor makes it, neither OAR nor Codex shapes it). Anything else (a link, words, spaces): the login fails.
 */
export const HUB_LOGIN_USER_CODE_RE = /^[A-Z0-9]{3,12}(?:-[A-Z0-9]{3,12}){0,3}$/;
/** Whether a login's code and link are the ones the room shows the Owner (the pinned link, a well-formed code). */
export function hubLoginCodeOk(userCode: unknown, verificationUri: unknown): boolean {
  return verificationUri === HUB_LOGIN_VERIFICATION_URI && typeof userCode === "string" && userCode.length <= 32 && HUB_LOGIN_USER_CODE_RE.test(userCode);
}

/** Where a login is: its code came, it ended signed in, it failed (reason), or a newer login (or the daemon) stopped it. */
export const HUB_LOGIN_STATES = ["code", "logged_in", "failed", "cancelled"] as const;
/**
 * Why a login failed: OAR's LoginResult failed reasons (contracts/login.d.ts), unsupported (the runtime cannot sign in
 * this way), and refused (the room's: the code or its link is not hubLoginCodeOk's).
 */
export const HUB_LOGIN_FAILURES = ["timed_out", "rejected", "not_logged_in", "interaction_failed", "process_failed", "unsupported", "refused"] as const;
const loginNotice = text({ min: 1, max: 500 });
/** The ChatGPT plan's name as the runtime reports it (account/read planType: plus, pro, team, ...). */
export const hubPlan = string({ min: 1, max: 64, pattern: /^[A-Za-z0-9][A-Za-z0-9 ._-]*$/, format: "plan" });
const hubEmail = string({ min: 3, max: 254, pattern: /^[^\s@]+@[^\s@]+$/, format: "email" });

/**
 * A login as the daemon reports it (account.login). state "code": `userCode`, `verificationUri` and `expiresAt` set,
 * `notice` the runtime's line for the Owner (device-code sign-in must be allowed in ChatGPT's security settings).
 * "failed": `reason`. Loose on purpose: the room checks the code with hubLoginCodeOk (a mismatch fails the login, the
 * socket stays).
 */
export const hubLogin = object({
  state: enumOf(HUB_LOGIN_STATES),
  userCode: optional(string({ min: 1, max: 64, pattern: /^[\x21-\x7e]+$/, format: "user-code" })),
  verificationUri: optional(string({ min: 8, max: 2048, pattern: /^https:\/\/[^\s]+$/, format: "https-url" })),
  expiresAt: optional(isoDateTime()),
  reason: optional(enumOf(HUB_LOGIN_FAILURES)),
  notice: optional(loginNotice),
});
export type HubLogin = Infer<typeof hubLogin>;

/** The most usage windows a reading carries (the runtime's 5-hour and weekly ones, and a few more). */
export const HUB_USAGE_WINDOWS_MAX = 8;
/**
 * The ChatGPT plan's usage as the runtime reads it (OAR accountUsage, trimmed). kind available: `windows` (each
 * `usedRatio` 0..1, `resetsAt` when known), `rateLimited`, `plan`; reauth_required: the Owner must sign in again;
 * unavailable / unsupported: the runtime cannot tell (an API-key login); error: the read failed.
 */
export const hubUsage = object({
  kind: enumOf(["available", "reauth_required", "unavailable", "unsupported", "error"] as const),
  rateLimited: optional(boolean()),
  windows: array(object({ label: text({ min: 1, max: 64 }), usedRatio: number({ min: 0, max: 1 }), resetsAt: optional(isoDateTime()) }), { max: HUB_USAGE_WINDOWS_MAX }),
  plan: optional(hubPlan),
});
export type HubUsage = Infer<typeof hubUsage>;

/** The account route's body (HACHI_DAEMON_PATHS.account) and its answers. */
export const hachiDaemonAccountBody = object({ op: enumOf(["login", "usage", "logout"] as const) });
export type HachiDaemonAccountBody = Infer<typeof hachiDaemonAccountBody>;
const pinnedUserCode = string({ min: 3, max: 32, pattern: HUB_LOGIN_USER_CODE_RE, format: "user-code" });
const pinnedVerificationUri = literal(HUB_LOGIN_VERIFICATION_URI);
/** op "login": the code to enter at verificationUri before expiresAt; `loginId` = the account_op's id. */
export const hachiDaemonLoginAnswer = object({ loginId: integer({ min: 1, max: Number.MAX_SAFE_INTEGER }), userCode: pinnedUserCode, verificationUri: pinnedVerificationUri, expiresAt: isoDateTime() });
export type HachiDaemonLoginAnswer = Infer<typeof hachiDaemonLoginAnswer>;
/** op "usage": the reading, the plan, and the account's email (every person's: task #483). */
export const hachiDaemonUsageAnswer = object({ usage: hubUsage, plan: optional(hubPlan), email: optional(hubEmail) });
export type HachiDaemonUsageAnswer = Infer<typeof hachiDaemonUsageAnswer>;
/** op "logout" (task #477): the machine is signed out of its ChatGPT account (a machine that was not signed in answers the same). */
export const hachiDaemonLogoutAnswer = object({ signedOut: literal(true) });
export type HachiDaemonLogoutAnswer = Infer<typeof hachiDaemonLogoutAnswer>;

// ---------- steering and the parts of a turn's text (task #510, v15) ----------

/**
 * What became of a steer (`steered.state`): delivered, the model runtime echoed the input (it is in the turn's
 * conversation: the line is given); rejected, it never went in; dropped, it went in and was lost before the model took it.
 * A line rejected or dropped is not given: the room keeps it for the next turn, as a line written while a turn ran before.
 */
export const HUB_STEER_STATES = ["delivered", "rejected", "dropped"] as const;
export type HubSteerState = (typeof HUB_STEER_STATES)[number];
/**
 * Why a steer was rejected: not_running (the daemon runs no turn of that requestId and deliveryId), ended (the turn was
 * ending, or over, before the input could go in), restricted (a restricted turn takes no steer), refused (the model
 * runtime refused it: no active turn, busy, or it cannot steer), too_many (HUB_STEERS_MAX of the turn already).
 */
export const HUB_STEER_REJECTED = ["not_running", "ended", "restricted", "refused", "too_many"] as const;
/** Why a steer was dropped: interrupted (the turn was stopped first), unconfirmed (the turn ended with no echo of it). */
export const HUB_STEER_DROPPED = ["interrupted", "unconfirmed"] as const;
export const HUB_STEER_REASONS = [...HUB_STEER_REJECTED, ...HUB_STEER_DROPPED] as const;
export type HubSteerReason = (typeof HUB_STEER_REASONS)[number];

/** A time on the daemon's clock, ms since 1970 (`sentAt`, a part's `at`). */
const daemonMs = integer({ min: 0, max: Number.MAX_SAFE_INTEGER });
/**
 * The part being written (writing.part): its `index` in the turn (0 up; every message past the last index goes into the
 * last one, whose `at` stays), when it began on the daemon's clock (`at`) and all of its text so far (cut to HUB_WRITING_MAX).
 */
export const hubWritingPart = object({ index: integer({ min: 0, max: HUB_PARTS_MAX - 1 }), at: daemonMs, text: text({ max: HUB_WRITING_MAX }) });
export type HubWritingPart = Infer<typeof hubWritingPart>;
/** One part of a finished turn (turn_end.parts): a message's text and when it began on the daemon's clock. */
export const hubTurnPart = object({ text: text({ min: 1, max: HUB_ANSWER_MAX }), at: daemonMs });
export type HubTurnPart = Infer<typeof hubTurnPart>;

/** Parts as one text, a blank line between two (as writing.text joins a turn's messages): the answer of a client that asks no parts. */
export function hubPartsText(parts: readonly { text: string }[]): string {
  return parts.map((p) => p.text).join("\n\n");
}

/**
 * The parts a turn_end carries, from the messages the turn wrote (oldest first): each text cleaned (hubText) and trimmed,
 * the blank ones left out; times never going back (a clock set back keeps the one before); at most HUB_PARTS_MAX (every
 * message past the last slot joins it, which keeps its time); and hubPartsText within HUB_ANSWER_MAX: the oldest parts go
 * first, never the final one (cut to the budget when it alone is longer). Undefined when nothing is left.
 */
export function hubFitParts(parts: readonly { text: string; at: number }[]): HubTurnPart[] | undefined {
  const out: HubTurnPart[] = [];
  for (const p of parts) {
    const t = hubText(p.text, HUB_ANSWER_MAX).trim();
    if (!t) continue;
    const at = Math.max(out.at(-1)?.at ?? 0, Number.isFinite(p.at) ? Math.min(Number.MAX_SAFE_INTEGER, Math.max(0, Math.floor(p.at))) : 0);
    if (out.length < HUB_PARTS_MAX) out.push({ text: t, at });
    else out[out.length - 1] = { ...out.at(-1)!, text: hubText(`${out.at(-1)!.text}\n\n${t}`, HUB_ANSWER_MAX) };
  }
  let total = hubPartsText(out).length;
  while (out.length > 1 && total > HUB_ANSWER_MAX) total -= out.shift()!.text.length + 2;
  if (out.length === 1 && out[0]!.text.length > HUB_ANSWER_MAX) out[0] = { ...out[0]!, text: hubText(out[0]!.text, HUB_ANSWER_MAX).trimEnd() };
  return out.length ? out : undefined;
}

/**
 * Where a part goes on the room's clock (ms): its daemon time moved by the frame's transit (`receivedAt` - `sentAt`, the two
 * clocks' difference with the time on the wire), kept within [floor, receivedAt] (floor: the turn's start, or the part
 * before's time). The room sets it once, at the first frame it hears a part in, and keeps it.
 */
export function hubPartRoomAt(o: { at: number; sentAt: number; receivedAt: number; floor: number }): number {
  return Math.min(o.receivedAt, Math.max(o.floor, o.at + (o.receivedAt - o.sentAt)));
}

// ---------- daemon -> room ----------

/** Why a turn the daemon ran did not complete (the runtime's failure, folded; busy: no session could take it). */
export const HUB_FAILURES = ["auth", "quota", "rate_limited", "runtime_exited", "busy", "other"] as const;
export const hubFailure = enumOf(HUB_FAILURES);
export type HubFailure = Infer<typeof hubFailure>;

/** A turn the daemon holds (hello.turns): waiting to start or running, or ended with its turn_end not acknowledged yet. */
export const hubHeldTurn = object({ deliveryId: hubDeliveryID, requestId: hubRequestID, state: enumOf(["running", "ended"] as const) });

/** What a step is: one of Hachi's tools (over `mcp`), a shell command, file edits, a web search, anything else. */
export const HUB_STEP_KINDS = ["hachi", "command", "files", "web", "other"] as const;

/** The methods of a daemon's `mcp` frame; browser/open. */
export const HUB_MCP_METHODS = ["tools/list", "tools/call", "browser/open"] as const;

export const daemonFrame = discriminated("type", {
  hello: object({
    type: literal("hello"),
    v: integer({ min: 1, max: 1000 }),
    daemonVersion: versionLike,
    // "node" quoted: the portability test refuses the text node-colon (a Node built-in's import) anywhere in src.
    platform: object({ os: string({ min: 1, max: 32 }), arch: string({ min: 1, max: 32 }), "node": versionLike }),
    codex: hubCodex,
    turns: array(hubHeldTurn, { max: HUB_TURNS_MAX }),
  }),
  /** The model began working on it (the daemon prompted it). */
  started: object({ type: literal("started"), requestId: hubRequestID }),
  /**
   * The answer so far: all the turn said so far (its earlier messages, then the current one, a blank line between), cut to HUB_WRITING_MAX; `n` counts up in the turn.
   * `sentAt`: the daemon's clock (ms since 1970) when sent, for the room's transit log (and, v15, a part's time).
   * `part` (v15, task #510): the message being written now, on its own (hubWritingPart); only with `sentAt`.
   */
  writing: refine(
    object({ type: literal("writing"), requestId: hubRequestID, n: integer({ min: 0, max: 1_000_000 }), text: text({ max: HUB_WRITING_MAX }), sentAt: optional(daemonMs), part: optional(hubWritingPart) }),
    (f) => (f.part !== undefined && f.sentAt === undefined ? "part needs sentAt" : null),
  ),
  /** A step began (live) or ended (done, failed). `stepId`: the daemon's own per turn (s1, s2, ...). */
  step: object({
    type: literal("step"),
    requestId: hubRequestID,
    stepId: id(128),
    kind: enumOf(HUB_STEP_KINDS),
    tool: toolName,
    state: enumOf(["live", "done", "failed"] as const),
    detail: optional(text({ max: HUB_STEP_DETAIL_MAX })),
  }),
  /** Turns the daemon holds and has not ended (waiting to start or running), every HUB_ALIVE_MS. */
  alive: object({ type: literal("alive"), requestIds: array(hubRequestID, { min: 1, max: HUB_TURNS_MAX }) }),
  /**
   * The turn is over on the machine. completed: `text` is the answer (its final message's text). aborted: cancelled.
   * failed: why (`failure`). Kept on the machine's disk and sent again after every welcome until the room's `ack`.
   * `lead` (HACHI-USER-OPS #20): with `text`, what the turn said before its answer; the two together within HUB_ANSWER_MAX.
   * `resetsAt`: with failure quota only, when the plan's limit resets (the runtime's, when it is in the future).
   * v15 (task #510): `given`, the inputIds of the turn's steers that were delivered (each answered `steered` delivered
   * before, which a lost socket may have lost); `parts`, every message of the turn with the daemon's time it began
   * (hubFitParts: hubPartsText within HUB_ANSWER_MAX; `text` and `lead` stay as they were), only with `sentAt`, the
   * daemon's clock when sent (set again when the kept frame is sent again).
   */
  turn_end: refine(
    object({
      type: literal("turn_end"),
      deliveryId: hubDeliveryID,
      requestId: hubRequestID,
      outcome: enumOf(["completed", "aborted", "failed"] as const),
      text: optional(text({ max: HUB_ANSWER_MAX })),
      lead: optional(text({ max: HUB_ANSWER_MAX })),
      failure: optional(hubFailure),
      resetsAt: optional(isoDateTime()),
      given: optional(array(hubInputID, { min: 1, max: HUB_STEERS_MAX })),
      parts: optional(array(hubTurnPart, { min: 1, max: HUB_PARTS_MAX })),
      sentAt: optional(daemonMs),
    }),
    (f) =>
      f.parts !== undefined && f.sentAt === undefined
        ? "parts need sentAt"
        : f.parts !== undefined && hubPartsText(f.parts).length > HUB_ANSWER_MAX
          ? "parts over HUB_ANSWER_MAX"
          : f.given !== undefined && new Set(f.given).size !== f.given.length
            ? "given twice"
            : null,
  ),
  /**
   * v15 (task #510): what became of `steer` `inputId` (HUB_STEER_STATES), sent once for each steer (a steer sent again
   * gets the same answer again), always before its turn's turn_end. Delivered: the model runtime echoed the input (never
   * sooner). Rejected and dropped say why (`reason`: HUB_STEER_REJECTED, HUB_STEER_DROPPED); delivered says none. Not
   * kept on the machine: the room settles a steer it heard nothing of by turn_end (given, or not given).
   */
  steered: refine(
    object({ type: literal("steered"), requestId: hubRequestID, inputId: hubInputID, state: enumOf(HUB_STEER_STATES), reason: optional(enumOf(HUB_STEER_REASONS)) }),
    (f) =>
      f.state === "delivered"
        ? f.reason !== undefined
          ? "delivered takes no reason"
          : null
        : f.reason === undefined
          ? `${f.state} needs a reason`
          : !(f.state === "rejected" ? (HUB_STEER_REJECTED as readonly string[]) : (HUB_STEER_DROPPED as readonly string[])).includes(f.reason)
            ? `not a reason a steer is ${f.state} for`
            : null,
  ),
  /**
   * One MCP request of Hachi's tools, made in a turn: tools/list (no params) or tools/call {name, arguments}; 
   * browser/open (no params): the turn's browser's address, for the daemon itself (hubBrowserOpened), never a tool's.
   */
  mcp: object({
    type: literal("mcp"),
    id: callID,
    requestId: hubRequestID,
    method: enumOf(HUB_MCP_METHODS),
    params: optional(jsonObject(JSON_LIMITS)),
  }),
  /**
   * The machine's ChatGPT account: the answer to account_op `id` (a login sends one with login.state "code", then one
   * when it ends; usage one with `usage`), or, without `id`, a change the daemon saw itself. `codex`: the runtime's state
   * now (the room's hello copy is replaced); `plan` and `email`: the signed-in account's, when known.
   */
  account: object({
    type: literal("account"),
    id: optional(callID),
    codex: hubCodex,
    login: optional(hubLogin),
    plan: optional(hubPlan),
    email: optional(hubEmail),
    usage: optional(hubUsage),
  }),
  /**
   * The answer to file_op `id`. ok, get: the file's `text` (its start when longer than HUB_MEMORY_FILE_MAX bytes:
   * `cut`), the whole file's `hash` and `size` in bytes; ok, put: the saved file's `hash` and `size`. Not ok: `error`:
   * conflict (the file is not the put's `base`, or a put with none found a file: `hash` then the file's now), missing (no
   * MEMORY.md), too_big (over HUB_MEMORY_FILE_MAX: the put's text, or the file a put would replace), failed (the machine
   * could not read or write it).
   */
  file: refine(
    object({
      type: literal("file"),
      id: callID,
      ok: boolean(),
      text: optional(fileText),
      hash: optional(hubFileHash),
      size: optional(fileSize),
      cut: optional(literal(true)),
      error: optional(enumOf(HUB_FILE_ERRORS)),
    }),
    (f) => (f.ok ? (f.error !== undefined ? "ok takes no error" : f.hash === undefined || f.size === undefined ? "ok needs hash and size" : null) : f.error === undefined ? "not ok needs error" : f.text !== undefined || f.cut !== undefined ? "not ok takes no text" : null),
  ),
  /**
   * The answer to dir_op `id`. ok: the folder's `items` (folders first, then files, each by name; at most
   * HUB_DIR_MAX) and `more` (it holds more than those). A lane's own folder not made yet is an empty list. Not ok:
   * `error` (HUB_DIR_ERRORS), nothing else.
   */
  dir: refine(
    object({ type: literal("dir"), id: callID, ok: boolean(), items: optional(array(hubDirEntry, { max: HUB_DIR_MAX })), more: optional(boolean()), error: optional(enumOf(HUB_DIR_ERRORS)) }),
    (f) => (f.ok ? (f.error !== undefined ? "ok takes no error" : f.items === undefined || f.more === undefined ? "ok needs items and more" : null) : f.error === undefined ? "not ok needs error" : f.items !== undefined || f.more !== undefined ? "not ok takes no items" : null),
  ),
  /**
   * A lane's MEMORY.md as it is on the machine now, sent when it is not the one last sent (after each turn of the
   * lane, and at its first read since the daemon started): `text` (its start when longer than HUB_MEMORY_FILE_MAX bytes:
   * `cut`), the whole file's `hash` and `size`; or `missing`: there is none (nothing else then).
   */
  memory_file: refine(
    object({
      type: literal("memory_file"),
      lane: hubLane,
      text: optional(fileText),
      hash: optional(hubFileHash),
      size: optional(fileSize),
      cut: optional(literal(true)),
      missing: optional(literal(true)),
    }),
    (f) => (f.missing ? (f.text !== undefined || f.hash !== undefined || f.size !== undefined || f.cut !== undefined ? "missing takes nothing else" : null) : f.text === undefined || f.hash === undefined || f.size === undefined ? "text, hash and size, or missing" : null),
  ),
  /**
   * The answer to pup_op `id`. ok: done (make: the folder is there, with every file of its install written; drop:
   * the folder is gone, or was never there). Not ok: `error` (HUB_PUP_ERRORS) and, when one file is the cause, its `path`.
   */
  pup_result: refine(
    object({ type: literal("pup_result"), id: callID, ok: boolean(), error: optional(enumOf(HUB_PUP_ERRORS)), path: optional(hubFilePath) }),
    (f) => (f.ok ? (f.error !== undefined || f.path !== undefined ? "ok takes no error" : null) : f.error === undefined ? "not ok needs error" : null),
  ),
  /**
   * A chunk of one file of the install the room is waiting on (`install`: that pup_op's id): the bytes of `path`
   * from `offset`, answered pull_result with this `id` (the daemon's own numbering, apart from mcp's).
   */
  pull: object({ type: literal("pull"), id: callID, install: callID, path: hubFilePath, offset: integer({ min: 0, max: HUB_TEMPLATE_FILE_MAX }) }),
  /**
   * The answer to lane_file_op `id`. ok, get: the whole file's `size` and `hash`, the chunk's `offset` (the get's)
   * and `data` (at most HUB_CHUNK_BYTES from there; empty past the end), `more` (the file goes on after it). ok, put: the
   * saved file's `size` and `hash`. ok, delete: nothing more. ok, move: nothing more. Not ok: `error`
   * (HUB_LANE_FILE_ERRORS); with conflict, the `hash` and `size` of the file there when it is one.
   */
  lane_file: refine(
    object({
      type: literal("lane_file"),
      id: callID,
      ok: boolean(),
      size: optional(laneFileSize),
      hash: optional(hubFileHash),
      offset: optional(laneFileSize),
      data: optional(chunk),
      more: optional(boolean()),
      error: optional(enumOf(HUB_LANE_FILE_ERRORS)),
    }),
    (f) => {
      const read = f.offset !== undefined || f.data !== undefined || f.more !== undefined;
      if (!f.ok) return f.error === undefined ? "not ok needs error" : read ? "not ok takes no data" : null;
      if (f.error !== undefined) return "ok takes no error";
      if (read && (f.offset === undefined || f.data === undefined || f.more === undefined)) return "a chunk needs offset, data and more";
      return (f.size === undefined) !== (f.hash === undefined) ? "size and hash go together" : read && f.size === undefined ? "a chunk needs size and hash" : null;
    },
  ),
});
export type DaemonFrame = Infer<typeof daemonFrame>;

// ---------- room -> daemon ----------

export const hubFrame = discriminated("type", {
  welcome: object({
    type: literal("welcome"),
    v: integer({ min: 1, max: 1000 }),
    serverTime: isoDateTime(),
    heartbeatMs: integer({ min: 1000, max: 600_000 }),
    silentMs: integer({ min: 1000, max: 600_000 }),
    maxFrameBytes: integer({ min: 1024, max: MAX_FRAME_BYTES }),
  }),
  /**
   * A turn to run (idempotent by deliveryId). `input`: what to prompt the model with (the owner's new messages).
   * `context`: the chat so far, put before the input only when the daemon opens a fresh thread for the chat. `pup`: a
   * pup's session's turn. `webOff`: the owner turned web search or web pages off (Settings > Tools); the daemon ignores
   * it (it always turns the model runtime's own web search off: Hachi's web tools obey Settings > Tools at call time).
   * Neither memory nor skills: the daemon shows the lane's MEMORY.md and lists the skills itself (hubSkillFoldersBlock).
   */
  turn: object({
    type: literal("turn"),
    deliveryId: hubDeliveryID,
    requestId: hubRequestID,
    chat: hubChat,
    epoch: hubEpoch,
    input: text({ min: 1, max: HUB_INPUT_MAX }),
    context: optional(text({ min: 1, max: HUB_CONTEXT_MAX })),
    pup: optional(object({ pup: pupID, name: pupName, instructions: optional(text({ max: PUP_INSTRUCTIONS_MAX })) })),
    webOff: optional(literal(true)),
    /** A pup's session's turn: the generation of the pup's one thread (all its sessions run in it, one at a time). */
    threadEpoch: optional(hubEpoch),
    /**
     * v13 (task #26): this turn runs with the restricted tool tier (restricted-tier.ts): a read-only shell with no network,
     * no file writes, the room's tools as the tier allows. This turn only: the next one has the full tools again.
     */
    restricted: optional(literal(true)),
  }),
  /**
   * v15 (task #510), only to a daemon of HUB_STEER_V or newer (hubSteers): new lines of the chat for the turn `requestId`
   * of `deliveryId` while it runs, to give the model in that same turn (`text`, what hubInput would say of them).
   * Idempotent by `inputId` (sent again after a reconnect: the daemon answers the first answer again). Answered `steered`.
   */
  steer: object({ type: literal("steer"), deliveryId: hubDeliveryID, requestId: hubRequestID, inputId: hubInputID, text: text({ min: 1, max: HUB_INPUT_MAX }) }),
  /** Stop the turn (the owner stopped it, its time ran out, the chat was cleared). Nothing is answered for it. */
  cancel: object({ type: literal("cancel"), requestId: hubRequestID }),
  /** The room took this turn's turn_end (or it was over already): the daemon forgets it. */
  ack: object({ type: literal("ack"), requestId: hubRequestID }),
  /** The answer to `mcp` `id`: the MCP result (tools/list: {tools}; tools/call: {content, structuredContent?, isError}), or an error. */
  mcp_result: object({
    type: literal("mcp_result"),
    id: callID,
    result: optional(jsonObject(JSON_LIMITS)),
    error: optional(object({ code: integer({ min: -100_000, max: 100_000 }), message: string({ min: 1, max: 500 }) })),
  }),
  /**
   * The Owner's request about the machine's ChatGPT account, answered by `account` with this `id`. login: a
   * device-code sign-in (a running one is stopped first: it ends "cancelled"); usage: read the plan's usage now.
   * logout (task #477): sign the machine out (a running login is stopped
   * first), answered by `account` whose `codex` is the runtime's state after it.
   */
  account_op: object({ type: literal("account_op"), id: callID, op: enumOf(["login", "usage", "logout"] as const) }),
  /**
   * A read or a save of a lane's MEMORY.md for a person's page, answered by `file` with this `id`. get: the file now.
   * put: `text` as the whole file, only while the file's hash is `base` (the version the editor started from); no
   * `base`: only where there is no file. Anything else is refused (file.error conflict), nothing written.
   */
  file_op: refine(
    object({ type: literal("file_op"), id: callID, lane: hubLane, op: enumOf(["get", "put"] as const), text: optional(fileText), base: optional(hubFileHash) }),
    (f) => (f.op === "put" ? (f.text === undefined ? "put needs text" : null) : f.text !== undefined || f.base !== undefined ? "get takes no text or base" : null),
  ),
  /**
   * The names in one folder of a lane's own folder for a person's page, read only, answered by `dir` with this `id`.
   * `path`: the folder inside the lane's (none: the lane's folder itself). `root` "shared" instead of a lane: the
   * company's shared folder, only skills/ or a folder in it (hubSkillsPath); a Main's lane is asked only inside skills/ too.
   */
  dir_op: refine(
    object({ type: literal("dir_op"), id: callID, lane: optional(hubLane), root: optional(literal(HUB_SHARED_ROOT)), path: optional(hubDirPath) }),
    (f) => ((f.lane === undefined) === (f.root === undefined) ? "a lane or the root, one of them" : f.root !== undefined && !hubSkillsPath(f.path, false) ? "the shared folder only inside skills/" : null),
  ),
  /**
   * A pup's folder (agents/<pup> on the machine), answered pup_result with this `id`. make: the folder made when it
   * is not there (nothing else changes); with `install`, only where there is no folder or an empty one (else "exists"),
   * then each file of it fetched (pull), checked and written, all or nothing. drop: the folder deleted with everything in
   * it (none there: ok). The daemon runs one pup_op of a pup at a time, in the order they came, and runs no turn of that
   * pup while its install is at work.
   */
  pup_op: refine(
    object({ type: literal("pup_op"), id: callID, op: enumOf(["make", "drop"] as const), pup: pupID, install: optional(hubInstall) }),
    (f) => (f.op === "drop" && f.install !== undefined ? "drop takes no install" : null),
  ),
  /** The answer to pull `id`: ok, the chunk's bytes (`data`, at most HUB_CHUNK_BYTES; empty past the file's end); not ok, `error` (HUB_PULL_ERRORS). */
  pull_result: refine(
    object({ type: literal("pull_result"), id: callID, ok: boolean(), data: optional(chunk), error: optional(enumOf(HUB_PULL_ERRORS)) }),
    (f) => (f.ok ? (f.data === undefined || f.error !== undefined ? "ok needs data and no error" : null) : f.error === undefined || f.data !== undefined ? "not ok needs error and no data" : null),
  ),
  /**
   * One file (or, for delete, a file or a folder) inside a lane's folder for a person's page or the pack tool,
   * answered lane_file with this `id`. get: the chunk from `offset` (absent: 0) of the plain file at `path`. put: `data` as
   * the whole file, folders on its way made, only while what is at `path` is the file whose hash is `base` (no base: only
   * where nothing is). delete: the file, or the folder with everything in it (a link in it is taken away as a link, never
   * followed). `root` "shared" instead of a lane: a path inside the company's shared folder's skills/ (hubSkillsPath);
   * a Main's lane is asked only inside skills/ too.
   */
  lane_file_op: refine(
    object({ type: literal("lane_file_op"), id: callID, lane: optional(hubLane), root: optional(literal(HUB_SHARED_ROOT)), op: enumOf(["get", "put", "delete", "move"] as const), path: hubFilePath, offset: optional(integer({ min: 0, max: HUB_LANE_FILE_MAX })), data: optional(chunk), base: optional(hubFileHash), to: optional(hubFilePath), exchange: optional(literal(true)) }),
    (f) =>
      (f.lane === undefined) === (f.root === undefined)
        ? "a lane or the root, one of them"
        : f.root !== undefined && (!hubSkillsPath(f.path, true) || (f.to !== undefined && !hubSkillsPath(f.to, true)))
          ? "the shared folder only inside skills/"
          : f.op === "move"
            ? f.to === undefined
              ? "move needs to"
              : f.offset !== undefined || f.data !== undefined || f.base !== undefined
                ? "move takes no offset, data or base"
                : f.to === f.path || f.to.startsWith(`${f.path}/`)
                  ? "move's to is its path or inside it"
                  : null
            : f.to !== undefined || f.exchange !== undefined
              ? "only move takes to or exchange"
              : f.op === "get"
            ? f.data !== undefined || f.base !== undefined
              ? "get takes no data or base"
              : null
            : f.op === "put"
              ? f.data === undefined
                ? "put needs data"
                : f.offset !== undefined
                  ? "put takes no offset"
                  : null
              : f.offset !== undefined || f.data !== undefined || f.base !== undefined
                ? "delete takes no offset, data or base"
                : null,
  ),
});
export type HubFrame = Infer<typeof hubFrame>;
export type AnyHubFrame = DaemonFrame | HubFrame;

// ---------- parse and encode ----------

export type HubFrameResult<T> = { ok: true; value: T } | { ok: false; error: "TOO_LARGE" | "BAD_JSON" | "BAD_FRAME"; message: string; issues?: Issue[] };

const encoder = new TextEncoder();
const decoder = new TextDecoder("utf-8", { fatal: true, ignoreBOM: false });
function fits(s: string): boolean {
  return s.length <= MAX_FRAME_BYTES && (s.length * 3 <= MAX_FRAME_BYTES || encoder.encode(s).byteLength <= MAX_FRAME_BYTES);
}

function parseWith<T>(schema: Schema<T>, data: string | ArrayBuffer | ArrayBufferView): HubFrameResult<T> {
  let raw: string;
  if (typeof data === "string") raw = data;
  else {
    const bytes = data instanceof ArrayBuffer ? new Uint8Array(data) : new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
    if (bytes.byteLength > MAX_FRAME_BYTES) return { ok: false, error: "TOO_LARGE", message: "frame too large" };
    try {
      raw = decoder.decode(bytes);
    } catch {
      return { ok: false, error: "BAD_FRAME", message: "frame is not valid UTF-8" };
    }
  }
  if (!fits(raw)) return { ok: false, error: "TOO_LARGE", message: "frame too large" };
  let json: unknown;
  try {
    json = JSON.parse(raw);
  } catch {
    return { ok: false, error: "BAD_JSON", message: "frame is not JSON" };
  }
  const r = parse(schema, json);
  return r.ok ? r : { ok: false, error: "BAD_FRAME", message: formatIssues(r.issues), issues: r.issues };
}

/** A frame the room received from a daemon. */
export function parseDaemonFrame(data: string | ArrayBuffer | ArrayBufferView): HubFrameResult<DaemonFrame> {
  return parseWith(daemonFrame, data);
}
/** A frame the daemon received from the room. */
export function parseHubFrame(data: string | ArrayBuffer | ArrayBufferView): HubFrameResult<HubFrame> {
  return parseWith(hubFrame, data);
}
/** Validate and serialize a frame of either side; refuses an invalid or oversized one instead of sending it. */
export function encodeHubFrame(frame: AnyHubFrame): HubFrameResult<string> {
  const r = parse(daemonFrame, frame);
  if (!r.ok && !parse(hubFrame, frame).ok) return { ok: false, error: "BAD_FRAME", message: formatIssues(r.issues), issues: r.issues };
  const text = JSON.stringify(frame);
  return fits(text) ? { ok: true, value: text } : { ok: false, error: "TOO_LARGE", message: "frame too large" };
}

// ---------- /live (protocol web.ts liveServerMessage spreads these) ----------

/**
 * hachi_turn: where a hub turn is (queued: sent to the machine; running: the model took it; waiting: it asked the owner
 * and waits for their answer on a card; ended: why).
 */
export const hachiTurnLiveFields = {
  requestId: hubRequestID,
  state: enumOf(["queued", "running", "waiting", "ended"] as const),
  why: optional(enumOf(["answered", "failed", "stopped"] as const)),
  at: isoDateTime(),
};
/** hachi_step: one step of a hub turn as it happens (no refetch); the story keeps its own lines as before. */
export const hachiStepLiveFields = {
  requestId: hubRequestID,
  stepId: id(128),
  kind: enumOf(HUB_STEP_KINDS),
  tool: toolName,
  state: enumOf(["live", "done", "failed"] as const),
  detail: optional(text({ max: HUB_STEP_DETAIL_MAX })),
  at: isoDateTime(),
};
/**
 * hachi_daemon: the machine's presence and its model, to every page of a workspace whose hub is on (also right after
 * `snapshot`: its first one tells the page the hub is on). `refusedAt`: the last time another machine tried this key
 * while this one was connected (a copied key: the Owner may make a new one).
 */
export const hachiDaemonLiveFields = {
  online: boolean(),
  lastSeenAt: nullable(isoDateTime()),
  version: nullable(versionLike),
  model: enumOf(HUB_MODEL_STATES),
  refusedAt: optional(isoDateTime()),
};
/**
 * hachi_daemon_login: a ChatGPT sign-in the Owner started, to the Owner's pages only (never in hachi_daemon, nor a
 * Member's snapshot). state code: the code to enter at the pinned link before expiresAt, with the runtime's `notice`;
 * logged_in, failed (reason), cancelled: its end. Only codes hubLoginCodeOk passes reach a page.
 */
export const hachiDaemonLoginLiveFields = {
  state: enumOf(HUB_LOGIN_STATES),
  userCode: optional(pinnedUserCode),
  verificationUri: optional(pinnedVerificationUri),
  expiresAt: optional(isoDateTime()),
  reason: optional(enumOf(HUB_LOGIN_FAILURES)),
  notice: optional(loginNotice),
};
