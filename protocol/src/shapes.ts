// Shared patterns, lists and fixed words (task #489): the ones that code outside the protocol's schemas reads too (Hachi's
// agent Worker and its runner in agent/, the cloud, the daemon). Each is written here only. The file it belongs to exports
// it again under the same name, and its schema reads it from here. Changing one is a protocol change: note it in the root
// README changelog.
//
// Two rules, held by protocol/test/shapes.test.ts:
// 1. This file imports nothing. A file that imports it gets this file alone, never the schema code.
// 2. Every line is a plain literal: a string, a number, a regex written as /.../, a list or an object of those. Not a
//    spread ([...A, "x"]), not `new Set` or `new RegExp`, not a template with ${}, not arithmetic, not a call, not a
//    property read. Why: the runner's build (agent/build-runner.ts) drops a literal that the runner does not use, but it
//    keeps every other kind of line, used or not. One such line here would change the runner's text, and with it the
//    runner's version on every owner's computer, for nothing. A value that is made from others stays in its own file; a
//    list that is made from the lists here (one list and one more name) is in shapes-made.ts; a function over the values
//    here is in shapes-fn.ts.

// ---------- Settings > Tools (tools.ts) ----------

/** The tools of Settings > Tools. Stable forever (additive only). Order = catalogue order. */
export const TOOL_IDS = ["web_search", "web_pages", "news", "places", "weather", "lookups", "docusign", "google_calendar", "google_drive", "google_sheets"] as const;
/**
 * The catalogue's rows, one per tool, in TOOL_IDS order (protocol/test/shapes.test.ts holds the ids and their order the
 * same). tools.ts makes TOOLS from them, with its type (ToolEntry says what each field is) and with the words in the page's
 * language; the agent Worker makes its switches from them (agent/src/tool-switches.ts). The words here are the English: the
 * same English is in i18n/tools.ts, where the translations are (test/i18n.test.ts holds the two the same).
 */
export const TOOL_ROWS = [
  { id: "web_search", name: "Web search", sentence: "Search the web", icon: "search", kind: "switch", defaultOn: true, agentTools: ["web_search"], where: "worker", want: "Hachi wants to search the web.", steps: { web_search: "Searched the web" } },
  { id: "web_pages", name: "Web pages", sentence: "Read a page you or a result points to", icon: "globe", kind: "switch", defaultOn: true, agentTools: ["read_page"], where: "worker", want: "Hachi wants to read a web page.", steps: { read_page: "Read a web page" } },
  { id: "news", name: "News", sentence: "Search recent news", icon: "newspaper", kind: "switch", defaultOn: true, agentTools: ["news_search"], where: "worker", want: "Hachi wants to search the news.", steps: { news_search: "Searched the news" } },
  { id: "places", name: "Places and directions", sentence: "Find places, travel time", icon: "map-pin", kind: "switch", defaultOn: true, agentTools: ["find_places", "directions"], where: "worker", want: "Hachi wants to look up places and travel times.", steps: { find_places: "Looked up places", directions: "Looked up places" } },
  { id: "weather", name: "Weather", sentence: "Forecasts", icon: "cloud-sun", kind: "switch", defaultOn: true, agentTools: ["weather"], where: "worker", want: "Hachi wants to check the forecast.", steps: { weather: "Checked the weather" } },
  { id: "lookups", name: "More lookups", sentence: "Hachi finds a data source when no tool here fits", icon: "database", kind: "switch", defaultOn: true, agentTools: ["find_data_tool", "use_data_tool"], where: "worker", want: "Hachi wants to look this up in another data source.", steps: { find_data_tool: "Looked it up", use_data_tool: "Looked it up" } },
  {
    id: "docusign",
    name: "DocuSign",
    sentence: "Drafts envelopes for you to send",
    icon: "docusign",
    kind: "signin",
    defaultOn: false,
    agentTools: ["docusign_create_draft", "docusign_get_status", "docusign_get_signed_file"],
    where: "cloud",
    want: "Hachi wants to make a draft there.",
    note: "Hachi makes drafts only. You press Send in DocuSign.",
    steps: { docusign_create_draft: "Made a draft in DocuSign", docusign_get_status: "Checked a draft in DocuSign", docusign_get_signed_file: "Got the signed file from DocuSign" },
  },
  {
    id: "google_calendar",
    name: "Google Calendar",
    sentence: "Reads your calendar and suggests events for you to approve",
    icon: "google-calendar",
    kind: "signin",
    defaultOn: false,
    agentTools: ["gcal_list_events", "gcal_get_event", "gcal_search_events", "gcal_list_calendars", "gcal_suggest_time", "gcal_propose_create_event", "gcal_propose_update_event"],
    where: "cloud",
    want: "Hachi wants to check or plan your calendar.",
    // Review 2026-11-26 (S1): the owner is told that others' text reaches Hachi through it.
    note: "Hachi adds or changes an event only after you approve it. It never deletes events. Text in invites from others could try to steer Hachi, for example to a website.",
    gated: true,
    steps: {
      gcal_list_events: "Checked your calendar",
      gcal_get_event: "Checked an event",
      gcal_search_events: "Searched your calendar",
      gcal_list_calendars: "Checked your calendars",
      gcal_suggest_time: "Looked for free time",
      gcal_propose_create_event: "Suggested an event (it waits for you)",
      gcal_propose_update_event: "Suggested a change to an event (it waits for you)",
    },
  },
  {
    id: "google_drive",
    name: "Google Drive",
    sentence: "Saves new files and reads the ones it made",
    icon: "google-drive",
    kind: "signin",
    defaultOn: false,
    agentTools: ["gdrive_search", "gdrive_list_recent", "gdrive_get_file", "gdrive_read_file", "gdrive_download_file", "gdrive_create_file"],
    where: "cloud",
    want: "Hachi wants to save or read a file in your Drive.",
    note: "Hachi sees only the files it made and the ones you picked for it, never the rest of your Drive. It never changes, deletes or shares your files. Text in a file you picked could try to steer Hachi, for example to a website.",
    gated: true,
    steps: {
      gdrive_search: "Searched your Drive",
      gdrive_list_recent: "Checked recent files in Drive",
      gdrive_get_file: "Checked a file in Drive",
      gdrive_read_file: "Read a file in Drive",
      gdrive_download_file: "Got a file from Drive",
      gdrive_create_file: "Saved a new file to Drive",
    },
  },
  {
    id: "google_sheets",
    name: "Google Sheets",
    sentence: "Reads the sheets you pick and suggests changes for you to approve",
    icon: "google-sheets",
    kind: "signin",
    defaultOn: false,
    agentTools: ["sheets_list", "sheets_read", "sheets_propose_update", "sheets_propose_append", "sheets_proposals"],
    where: "cloud",
    want: "Hachi wants to read or update your Google Sheets.",
    note: "Hachi sees only the spreadsheets you pick. A cell changes only after someone in the workspace taps Write to sheet. Text in a sheet could try to steer Hachi, for example to a website.",
    gated: true,
    steps: {
      sheets_list: "Checked your picked sheets",
      sheets_read: "Read a sheet",
      sheets_propose_update: "Suggested a change to a sheet (it waits for you)",
      sheets_propose_append: "Suggested new rows for a sheet (it waits for you)",
      sheets_proposals: "Checked the sheet proposals",
    },
  },
] as const;

// ---------- the models the owner may pick (mcp-agents.ts) ----------

/** The models the owner may pick for Hachi's own agent, in display order. */
export const HACHI_MODELS = ["gpt-6.2-sol", "claude-haiku-5-5", "gemini-4-neon"] as const;
/** Of those: Enterprise accounts only, and only while the agent Worker has the Google key. */
export const HACHI_ENTERPRISE_MODELS: readonly (typeof HACHI_MODELS)[number][] = ["gemini-4-neon"];
/** The older form of the model, still sent beside it (mcp-agents.ts says why; shapes-fn.ts hachiModelOfLevel: the model a level means). */
export const HACHI_AGENT_LEVELS = ["low", "medium", "high"] as const;
/** What a run of Hachi's own agent is for (hachi-run.ts HachiRun.kind): a draft, a task, a synthetic test, or a turn of a chat with Hachi. The agent Worker refuses a run of any other kind. */
export const HACHI_RUN_KINDS = ["draft", "task", "test", "chat"] as const;

// ---------- ids (pup-ref.ts, hachi-chat.ts, hachi-hub.ts, mcp-agents.ts) ----------

/** A pup's id: a slug, as a file name too (/data/agents/<pup>). */
export const PUP_ID_PATTERN = /^[a-z][a-z0-9-]{0,31}$/;
/** Pup ids refused: Main has one spelling, none. */
export const PUP_ID_RESERVED: readonly string[] = ["hachi", "main"];
/** A session's id, minted by the cloud (hcs_). */
export const HACHI_SESSION_ID_PATTERN = /^hcs_[A-Za-z0-9_-]{8,40}$/;
/** A person's key (the cloud's hachi-people.ts personKeyOf): the Hachi Main of a Member of the workspace. Opaque. */
export const PERSON_KEY_RE = /^p_[A-Za-z0-9_-]{22}$/;
/**
 * A request to an agent: a draft or an ask (drq_), a task (dlg_), a synthetic test (tst_) or a turn of one of Hachi's chats
 * (hch_). Its length: limits.ts AGENT_REQUEST_ID_MIN and AGENT_REQUEST_ID_MAX (shapes-fn.ts isAgentRequestID tests both).
 */
export const AGENT_REQUEST_ID_RE = /^(?:drq|dlg|tst|hch)_[A-Za-z0-9_-]+$/;
/** A turn's request id, of one of Hachi's chats (hch_). Its length as any request's (shapes-fn.ts isHachiChatRequest). */
export const HACHI_CHAT_REQUEST_ID_RE = /^hch_[A-Za-z0-9_-]+$/;
/** A generation of a chat with Hachi (hce_). Its length: limits.ts HACHI_CHAT_EPOCH_MIN and _MAX (shapes-fn.ts isHachiChatEpoch). */
export const HACHI_CHAT_EPOCH_RE = /^hce_[A-Za-z0-9_-]+$/;
/** One wake-up of a run (hdl_). Its length: limits.ts HACHI_DELIVERY_ID_MIN and _MAX (shapes-fn.ts isHachiDeliveryID). */
export const HACHI_DELIVERY_ID_RE = /^hdl_[A-Za-z0-9_-]+$/;
/** A message of a chat with Hachi (hcm_). Its length: limits.ts HACHI_CHAT_MESSAGE_ID_MIN and _MAX (shapes-fn.ts isHachiChatMessageID). */
export const HACHI_CHAT_MESSAGE_ID_RE = /^hcm_[A-Za-z0-9_-]+$/;
/** A question to the owner (qst_). Its length: limits.ts QUESTION_ID_MIN and QUESTION_ID_MAX. */
export const QUESTION_ID_RE = /^qst_[A-Za-z0-9_-]+$/;
/**
 * How the id of a question of its own kind starts (stories.ts, tools.ts, skills.ts): Hachi's own agent asks the owner to
 * sign in (qst_si_) or hands its browser over (qst_hb_); a tool's card (qst_tl_<tool>_) and a skill's (qst_sk_<skill>_).
 */
export const SIGN_IN_QUESTION_PREFIX = "qst_si_";
export const HANDOFF_QUESTION_PREFIX = "qst_hb_";
export const TOOL_QUESTION_PREFIX = "qst_tl_";
export const SKILL_QUESTION_PREFIX = "qst_sk_";
/** A sign-in's and a hand-off's question id. Its length: limits.ts CARD_QUESTION_ID_MIN and QUESTION_ID_MAX (shapes-fn.ts isSignInQuestionID, isHandoffQuestionID). */
export const SIGN_IN_QUESTION_ID_RE = /^qst_si_[A-Za-z0-9_-]+$/;
export const HANDOFF_QUESTION_ID_RE = /^qst_hb_[A-Za-z0-9_-]+$/;
/**
 * An opaque id's characters (schema.ts id(): a chat's, a message's, an account's): no space, no control character, no
 * zero-width or direction-changing character. Its length is each id's own (model.ts chatID: limits.ts MAX_ID_LENGTH).
 */
export const ID_CHARS_RE = /^[^\s\u0000-\u001f\u007f-\u009f\u200b-\u200f\u2028-\u202e\u2060-\u206f\ufeff]+$/;
/** A connected agent's id (mcp:): the grant, minted by the cloud. */
export const MCP_AGENT_ID_RE = /^mcp:[A-Za-z0-9_-]{8,60}$/;
/** An access token of /mcp (hma_), minted by the cloud (its oauth.ts). The agent Worker checks the one a run comes with. */
export const MCP_ACCESS_TOKEN_RE = /^hma_[A-Za-z0-9_-]{43}$/;
/**
 * An ask's id (drafts.ts askID): an agent's written draft keeps its request id (drq_), an agent's approval request has its
 * own (apr_). Its length: limits.ts AGENT_REQUEST_ID_MIN and AGENT_REQUEST_ID_MAX, as any request's (shapes-fn.ts isAskID).
 */
export const ASK_ID_RE = /^(?:drq|apr)_[A-Za-z0-9_-]+$/;
/** A tool's name as MCP calls it, and as the daemon reports a step. */
export const TOOL_NAME_RE = /^[A-Za-z0-9_.:-]{1,64}$/;
/** A two-letter country code for the browser's residential proxy. */
export const HUB_PROXY_COUNTRY_RE = /^[a-zA-Z]{2}$/;
/** The owner's IANA time zone as their device has it (set_time_zone). */
export const TIME_ZONE_RE = /^[A-Za-z][A-Za-z0-9_+\-/]{0,63}$/;

// ---------- fixed words ----------

/** The MCP endpoint's path. */
export const MCP_PATH = "/mcp";
/** The story chat of the turns of the owner's chat with Hachi: no chat of the inbox has this id. */
export const HACHI_CHAT_STORY_CHAT = "hachi:chat";
/**
 * Where the fixed part of a chat turn's `next` begins, and how its last sentence begins when messages left the
 * conversation (hachi-chat.ts hachiChatNext builds its two sentences from these). The runner finds the fixed part by them.
 */
export const HACHI_CHAT_NEXT_START = "This is the owner's own chat with you";
export const HACHI_CHAT_NEXT_FOLD = "Older messages left the conversation (fold)";
/** How a hand-off preview's picture (a data: URL) starts. */
export const HACHI_HANDOFF_PREVIEW_PREFIX = "data:image/jpeg;base64,";
/** What Hachi answers on a scheduled task's turn with nothing worth saying: the room then shows no message and sends no notification. The agent Worker's prompt names it. */
export const ROUTINE_NOTHING = "[nothing]";
/** The start of a staging folder's name in skills/ (hachi-hub.ts, put_box_skill): never a skill's folder. The backup leaves such a folder out. */
export const BOX_SKILL_STAGING_PREFIX = "_staging-";

/** The tag a model sometimes wraps its whole answer in: at the very start, and its end at the very end (shapes-fn.ts stripAnswerTag). */
export const ANSWER_TAG_OPEN_RE = /^<answer>/i;
export const ANSWER_TAG_CLOSE_RE = /<\/answer>$/i;

// ---------- the model's tools (hachi-hub.ts, stories.ts) ----------

/**
 * Tools of /mcp that Hachi's own agent is never offered, wherever it runs: the setup a connected agent does for itself,
 * and the uploads that take a file's bytes as base64. Each place adds its own names: the daemon's room (hachi-hub.ts
 * HUB_SKIP_TOOLS), the agent's runner and the agent Worker's own runs.
 */
export const HACHI_SKIP_TOOLS: readonly string[] = ["hachi_setup", "register_wake_email", "register_wake_webhook", "register_wake_push", "upload_file", "upload_begin", "upload_chunk", "upload_commit"];
/** The agent Worker's memory tools, which are also the two kinds of a memory ask (stories.ts MEMORY_ASK_KINDS). */
export const HACHI_MEMORY_TOOLS = ["remember", "forget"] as const;
/**
 * The kinds of step Hachi's own agent tells as it works, for the live progress on a card. The agent Worker sends the
 * kind; the cloud has the words for each (its stories.ts HACHI_STEP_WORDS, typed over this list).
 */
export const HACHI_STEP_KINDS = ["computer", "web", "news", "page", "places", "weather", "x", "data", "command", "files", "file", "memory", "writing", "waiting", "retrying"] as const;
/**
 * The kind of step each tool call tells (one of HACHI_STEP_KINDS): the agent Worker's own tools and its runner's file and
 * shell tools. A tool not named here tells no step of its own (the inbox tells its own tools' steps itself).
 */
export const HACHI_TOOL_STEPS = { web_search: "web", news_search: "news", read_page: "page", find_places: "places", directions: "places", weather: "weather", find_data_tool: "data", use_data_tool: "data", bash: "command", read: "files", grep: "files", find: "files", ls: "files", write: "file", edit: "file", remember: "memory", forget: "memory" } as const;
/** Of those tools, the agent Worker's that a turn on the daemon calls through the room: the cloud tells their steps (its hub-tools.ts), in this order. */
export const HUB_WORKER_STEP_TOOLS = ["web_search", "news_search", "read_page", "find_places", "directions", "weather", "find_data_tool", "use_data_tool", "remember", "forget"] as const;
/** use_data_tool on X's data (its provider and endpoint, one space between them) tells the step "x", not "data" (shapes-fn.ts isXDataCall). */
export const X_DATA_RE = /(^|[^a-z])(x|twitter|tweets?)([^a-z]|$)/i;
/** The "www." a page's host starts with: a step's detail names the site without it (shapes-fn.ts pageSite). */
export const WWW_PREFIX_RE = /^www\./;

// ---------- the turn's browser: fixed answers (the agent Worker says them, the cloud passes them on) ----------

/** handoff_browser's two refusals: no browser is open, or the one open closes too soon to hand over. */
export const HANDOFF_NO_BROWSER = "Your browser is not open, so there is nothing to hand over. Open the page with hachi-browser, fill what you can, then call handoff_browser.";
export const HANDOFF_NEAR_END = "Your browser closes in a minute or two (each lasts 20 minutes from when you first used it), too soon to hand it to the owner. Go on without this step, and say in your answer what was not done, with the page's link.";
/**
 * The agent Worker's fixed refusals for a turn's browser on the company's machine. They are fixed words with no address,
 * so the cloud passes them on to the model as they are (its hub-tools.ts WORKER_SAYS) and no other text of the Worker's.
 */
export const HUB_BROWSERS_FULL = "Two cloud browsers are open already; try again in a few minutes.";
export const HUB_NO_BROWSER = "Hachi's cloud browser is not available.";
/** The browser's service failed, or its project stayed full. */
export const HUB_BROWSER_FAILED = "Hachi's cloud browser could not be opened; try again in a few minutes.";
export const HUB_BROWSER_OFF = "Hachi was turned off.";
/** The turn's browser was closed (the room ended the turn): none is made for it again. */
export const HUB_BROWSER_CLOSED = "This turn's browser was closed.";
/** The Worker's call for the browser failed. */
export const HUB_BROWSER_UNREACHED = "Hachi's cloud browser could not be reached.";
/** A tool's call ran too long. */
export const HUB_TOO_LONG = "The tool took too long: try again, or do without it.";

// ---------- skills (custom-skills.ts) ----------

/** Every custom skill's id starts with this; no id of the catalogue ever does. */
export const CUSTOM_SKILL_PREFIX = "u-";
/** A custom skill's id: "u-" and 1 to 14 of [a-z0-9-], not ending in "-". */
export const CUSTOM_SKILL_ID_RE = /^u-[a-z0-9](?:[a-z0-9-]{0,12}[a-z0-9])?$/;
/** A built-in skill's id, as the guard's skill-install takes it (short enough for a card's question id, qst_sk_<id>_<16>). */
export const SKILL_ID_RE = /^[a-z0-9](?:[a-z0-9-]{0,14}[a-z0-9])?$/;
/** A skill id's loose shape (a catalogue id or a custom one): a message's stored skill, the ids a run is told. */
export const SKILL_ID_SHAPE_RE = /^[a-z0-9-]{1,16}$/;
/** A path inside a skill: plain segments, no dot files, no "..": build-runner's and skill-install's rule. */
export const SKILL_PATH_RE = /^[A-Za-z0-9_][A-Za-z0-9._-]*(?:\/[A-Za-z0-9_][A-Za-z0-9._-]*)*$/;
/** Not text: C0 controls other than \t \n \r, DEL and C1 (schema.ts text()'s rule), a lone surrogate. */
export const NOT_TEXT_RE = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]|[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/;

// ---------- a one-line string, a file's name (schema.ts, hachi-chat.ts, hachi-hub.ts) ----------

/** Any control character: C0, DEL and C1. Not in a single-line string (schema.ts string()), not in a file's or a folder's name. */
export const CONTROL_CHARS_RE = /[\u0000-\u001f\u007f-\u009f]/;
/** Half of a surrogate pair on its own: not whole UTF-16, so not in a string of the protocol and not in a name. */
export const LONE_SURROGATE_RE = /[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/;
/**
 * The zero-width and direction-changing characters (the ids refuse them too: schema.ts ID_RE). A file's or a folder's name
 * with one could show as another ("invoice\u202Efdp.exe" as "invoiceexe.pdf"), so such a name is never listed or asked for.
 */
export const NAME_FORMAT_CHARS_RE = /[\u200b-\u200f\u2028-\u202e\u2060-\u206f\ufeff]/;

// ---------- a pup's Files (hachi-chat.ts, hachi-hub.ts) ----------

/** Hidden at the pup folder's root only: Hachi's own state and the sessions' transcripts. */
export const PUP_FILES_HIDDEN_ROOT = [".hachi", "sessions"] as const;
/** Hidden at every level, as is any name starting with "." (Hachi's tools and caches, not the owner's files). */
export const PUP_FILES_HIDDEN_ANY = ["node_modules"] as const;

// ---------- where Hachi lives on its computer (the agent Worker's guard and labels, the cloud's backup of the company's machine) ----------
// The same five words are also in the image's own shell scripts and units (box/image), which cannot read this file.

/** The user Hachi works as. */
export const HACHI_USER = "hachi";
/** Hachi Main's home, where it works and keeps its files. */
export const HACHI_HOME = "/data/agent";
/** Where pups live: each one's home, <pup>/, with its sessions. */
export const HACHI_AGENTS_ROOT = "/data/agents";
/** Where each Member's Hachi Main lives: <person key>/. */
export const HACHI_PEOPLE_ROOT = "/data/people";
/** Beside its home, never inside it: what runs Hachi is kept here (the installed agent and its runner), with the logs and the backup's marker. */
export const HACHI_STATE_DIR = "/data/hachi";

// ---------- states ----------

/** A plan item's states (stories.ts). */
export const PLAN_STATES = ["todo", "doing", "done"] as const;
/** A hand-off (web-apps.ts). waiting: the owner may act; done: Done pressed, or a tested page showed its result; skipped; timeout: the time ran out. */
export const HACHI_HANDOFF_STATES = ["waiting", "done", "skipped", "timeout"] as const;
/** What the hand-off card may do (web-apps.ts): read it, the owner is done, the owner skips it, read it with a small picture of the page. */
export const HACHI_HANDOFF_OPS = ["status", "done", "skip", "preview"] as const;
/** What the sign-in card may do (mcp-agents.ts): read it, send what the owner typed, "Not now", open Hachi's screen instead, the owner finished there. */
export const HACHI_SIGN_IN_OPS = ["status", "fill", "cancel", "computer", "done"] as const;
/** The sign-in card's states (mcp-agents.ts). */
export const HACHI_SIGN_IN_STATES = ["preparing", "ready", "working", "code", "failed", "done", "cancelled"] as const;
/** The fields the sign-in card may ask for. */
export const HACHI_SIGN_IN_FIELDS = ["username", "password", "code"] as const;

// ---------- how a draft or an ask ended (drafts.ts) ----------

/** How the owner decided an agent's written draft: sent as written, sent after a change, thrown away, or cleared because the owner answered without it. */
export const DRAFT_OUTCOMES = ["sent", "sent_edited", "discarded", "owner_replied"] as const;
/** The ends only an ask has, beside a draft's four (shapes-made.ts ASK_EVENT_OUTCOMES is both lists, in this order). */
export const ASK_EVENT_OWN_OUTCOMES = ["executed", "failed", "replaced", "file_gone"] as const;

// ---------- web apps the owner signs in to once (web-apps.ts) ----------

/** Stable preset IDs (additive only). */
export const WEB_APP_IDS = ["singlekey"] as const;
/**
 * The preset websites, one row each. web-apps.ts exports them as WEB_APP_PRESETS with its type; the agent Worker makes its
 * own presets from these rows (it leaves `icon` out and adds where the signed-in account's name is read).
 */
export const WEB_APP_PRESET_ROWS = [{ id: "singlekey", name: "SingleKey", host: "app.singlekey.com", loginUrl: "https://app.singlekey.com/login", loggedInPath: "/l/", proxyCountry: null, icon: "singlekey" }] as const;

// ---------- routines (mcp-agents.ts) ----------

export const HACHI_ROUTINE_REPEATS = ["once", "daily", "weekdays", "weekly", "monthly"] as const;
export const HACHI_ROUTINE_DAYS = ["mon", "tue", "wed", "thu", "fri", "sat", "sun"] as const;
/** A routine's id: one the owner asked for (rtn_), or the morning brief. */
export const HACHI_ROUTINE_ID_RE = /^(?:rtn_[a-f0-9]{16}|brief)$/;
/** A routine's time: HH:MM on a 24-hour clock. */
export const HACHI_ROUTINE_TIME_RE = /^([01]\d|2[0-3]):[0-5]\d$/;

// ---------- Hachi's memory (mcp-agents.ts) ----------

/** The shared sections: about the owner, people, ongoing topics, how they write, standing instructions. */
export const HACHI_MEMORY_SECTIONS = ["about", "people", "topics", "style", "instructions"] as const;
/** The one section an agent keeps for itself. */
export const HACHI_MEMORY_NOTES = "notes";
/** Whose own layer: Hachi Main's (any other is a pup's id). */
export const HACHI_MEMORY_OWN_MAIN = "main";

// ---------- the proxy pool's warning (the cloud's fleet.ts; the ops page's summary.ts, through shapes-fn.ts proxyPoolLowAt) ----------
// Task #489 (round 3): the ops page warned at a fixed 2 free places while the Fleet's proxy_pool_low had moved to a share
// (task #438); both now read these and proxyPoolLowAt, so they warn at the same count. Here, not in limits.ts: they are
// warning lines, not limits, and a count limit of 2 in limits.ts would make the limits guard read every "2 files" or
// "2 people" in a sentence as that limit typed again.

/** Free places left in the whole pool at or below which proxy_pool_low opens at the least (buy addresses before it is full). (cloud fleet.ts) */
export const PROXY_POOL_LOW_SLOTS = 2;
/** Task #438 (2026-12-10): the share of places (percent) left free at or below which the pool, or a country of it, warns. (cloud fleet.ts) */
export const PROXY_LOW_PERCENT = 20;
