// Task #174 (2026-11-25): Settings > Tools. The catalogue of the tools Hachi's own agent may use, one switch each,
// and the card in Hachi's chat that asks the owner to turn one on or connect it. Two kinds: "switch" (on or off; today's
// web tools, run by the agent Worker) and "signin" (connect an account first; DocuSign, run by the cloud). Tools are for
// Hachi's own agent only: the owner's other agents never see them. In words and code the word is "tool", never
// "connector" (that is the chat and email bridge).
// Task #201 (2026-11-26): Google Calendar and Google Drive, two more sign-in tools run by the cloud (google-tools.ts),
// listed only to the accounts in GOOGLE_AGENT_TEAM (gated); and the confirm card (qst_ok_): a Calendar write Hachi
// proposed, which the cloud makes only when the owner taps its first choice.
// It imports only ./schema.ts and its words (./i18n/tools.ts): the agent's parity test reads this file as text.
// Task #200: the words people read come from the catalog (inWords); the literals below are the same English, the
// agent's mirror's (agent/src/tool-switches.ts).
import { array, boolean, enumOf, object, optional, string, text, type Infer } from "./schema.ts";
import { m } from "./i18n/tools.ts";

export const TOOL_KINDS = ["switch", "signin"] as const;
export type ToolKind = (typeof TOOL_KINDS)[number];
/** Stable forever (additive only). Order = catalogue order. */
export const TOOL_IDS = ["web_search", "web_pages", "news", "places", "weather", "lookups", "docusign", "google_calendar", "google_drive"] as const;
export type ToolID = (typeof TOOL_IDS)[number];
export type ToolIcon = "search" | "globe" | "newspaper" | "map-pin" | "cloud-sun" | "database" | "docusign" | "google-calendar" | "google-drive";
export type ToolEntry = {
  readonly id: ToolID;
  readonly name: string;
  /** One sentence for the owner (rule 10). */
  readonly sentence: string;
  readonly icon: ToolIcon;
  readonly kind: ToolKind;
  readonly defaultOn: boolean;
  /** The agent's tool names it switches; never shown by the web. */
  readonly agentTools: readonly string[];
  /** Who runs it: the agent Worker (left out of a run when off) or the cloud's /mcp (only to Hachi's grant). */
  readonly where: "worker" | "cloud";
  /** The card's line, fixed words: never the model's. */
  readonly want: string;
  /** The step's done words in the chat, per agent tool. */
  readonly steps: Readonly<Record<string, string>>;
  /** Sign-in tools only: a line under the row and the card. */
  readonly note?: string;
  /** Task #201: the cloud lists it only to some accounts (GOOGLE_AGENT_TEAM): the web draws it only when get_tools has it. */
  readonly gated?: true;
};

/** `web_search` -> `webSearch`: a tool's or an agent tool's key in the catalog. */
const camel = (id: string) => id.replace(/_([a-z])/g, (_, c: string) => c.toUpperCase());
/** Task #200: the catalogue with its words in the page's language (protocol/src/i18n/tools.ts), the rest as it is. */
function inWords(entries: readonly ToolEntry[]): readonly ToolEntry[] {
  const w = m as unknown as Record<string, string>;
  return entries.map((e) => {
    const k = camel(e.id);
    const steps = Object.fromEntries(Object.keys(e.steps).map((t) => [t, w[`${camel(t)}Step`]!]));
    return { ...e, name: w[`${k}Name`]!, sentence: w[`${k}Sentence`]!, want: w[`${k}Want`]!, steps, ...(e.note !== undefined ? { note: w[`${k}Note`]! } : {}) };
  });
}

export const TOOLS: readonly ToolEntry[] = /* @__PURE__ */ inWords([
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
  // Task #201 (2026-11-26): the key order is the agent parity test's (id, name, sentence ... kind ... agentTools ... want).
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
    sentence: "Finds and reads your files, saves new ones",
    icon: "google-drive",
    kind: "signin",
    defaultOn: false,
    agentTools: ["gdrive_search", "gdrive_list_recent", "gdrive_get_file", "gdrive_read_file", "gdrive_download_file", "gdrive_create_file"],
    where: "cloud",
    want: "Hachi wants to find or save a file in your Drive.",
    note: "Hachi reads your files and saves only new files it made. It never changes, deletes or shares your files. Text in files shared with you could try to steer Hachi, for example to a website.",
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
]);
export const toolEntry = (id: ToolID): ToolEntry => TOOLS.find((t) => t.id === id)!;

export const toolID = enumOf(TOOL_IDS);

// ---- the owner's view (get_tools, set_tool, disconnect_tool) ----

export const SIGNIN_STATES = ["off", "connected", "reconnect"] as const;
export type SignInState = (typeof SIGNIN_STATES)[number];
/** A sign-in tool's account: off (not connected, or the cloud has it switched off), connected, or reconnect (the sign-in expired). */
export const toolSignInView = object({ state: enumOf(SIGNIN_STATES), accountName: optional(text({ min: 1, max: 200 })), email: optional(string({ min: 3, max: 320 })) });
/** on = the owner's stored switch (default = catalogue); usable = on && (switch || signIn.state==="connected"). signIn: signin kinds only. */
export const toolView = object({ id: toolID, on: boolean(), usable: boolean(), signIn: optional(toolSignInView) });
export const toolsView = object({ tools: array(toolView, { max: 32 }) });
export type ToolSignInView = Infer<typeof toolSignInView>;
export type ToolView = Infer<typeof toolView>;
export type ToolsView = Infer<typeof toolsView>;

// ---- the card question ----
// Its id says its tool (qst_tl_<tool>_<16 random>), so an app needs no new story field: an app from before shows the
// question's words and its two choices, and both choices of a Connect card end the question.

export const TOOL_QUESTION_PREFIX = "qst_tl_";
/** 16 base64url characters: "qst_tl_web_search_" + 16 = 34, within questionID's 40. */
export const TOOL_QUESTION_RANDOM_BYTES = 12;
const TOOL_QUESTION_TAIL = /^[A-Za-z0-9_-]{16}$/;
export const toolQuestionPrefix = (id: ToolID) => `${TOOL_QUESTION_PREFIX}${id}_` as const;
/** The tool a question asks about, or null when it is not a tool question. */
export function toolOfQuestion(qid: string | null | undefined): ToolID | null {
  if (typeof qid !== "string" || !qid.startsWith(TOOL_QUESTION_PREFIX) || qid.length < TOOL_QUESTION_PREFIX.length + 18) return null;
  if (qid.at(-17) !== "_" || !TOOL_QUESTION_TAIL.test(qid.slice(-16))) return null;
  const id = qid.slice(TOOL_QUESTION_PREFIX.length, -17);
  return (TOOL_IDS as readonly string[]).includes(id) ? (id as ToolID) : null;
}
export const isToolQuestion = (qid: string | null | undefined) => toolOfQuestion(qid) !== null;
export const TOOL_ON_CHOICE = "Turn on";
export type ToolAction = "turn_on" | "connect";
/** A Connect card offers no "Connect" choice: in an app from before it would do nothing. The button is the app's own. */
export const TOOL_CHOICES = { turn_on: ["Turn on", "Not now"], connect: ["Not now", "Skip it"] } as const;
export function toolQuestionText(e: ToolEntry, a: ToolAction): string {
  return a === "turn_on" ? m.turnOnQuestion(e.name, e.want) : m.connectQuestion(e.name, e.want);
}
/** A question's tool and what its card does: its choices say it ("Turn on" there: turn_on; else connect). */
export function toolQuestionOf(q: { questionId?: string | null; choices?: readonly string[] | null } | null | undefined): { id: ToolID; action: ToolAction } | null {
  const id = toolOfQuestion(q?.questionId);
  if (!id) return null;
  return { id, action: q?.choices?.includes(TOOL_ON_CHOICE) ? "turn_on" : "connect" };
}

// ---- the confirm card (task #201) ----
// A Calendar write Hachi proposed: qst_ok_<tool>_<16 random>. Its words and choices are the cloud's own; the cloud makes
// the change only when the owner taps the first choice (answer_agent), then tells Hachi the outcome as the answer. It
// does not start with qst_tl_, so it is never drawn as a Connect card; an app from before shows its words and choices.

export const CONFIRM_QUESTION_PREFIX = "qst_ok_";
/** "qst_ok_google_calendar_" + 16 = 39, within questionID's 40. */
export const confirmQuestionPrefix = (id: ToolID) => `${CONFIRM_QUESTION_PREFIX}${id}_` as const;
/** The tool a confirm card is for, or null when it is not one (the same checks as toolOfQuestion). */
export function confirmOfQuestion(qid: string | null | undefined): ToolID | null {
  if (typeof qid !== "string" || !qid.startsWith(CONFIRM_QUESTION_PREFIX) || qid.length < CONFIRM_QUESTION_PREFIX.length + 18) return null;
  if (qid.at(-17) !== "_" || !TOOL_QUESTION_TAIL.test(qid.slice(-16))) return null;
  const id = qid.slice(CONFIRM_QUESTION_PREFIX.length, -17);
  return (TOOL_IDS as readonly string[]).includes(id) ? (id as ToolID) : null;
}
export const isConfirmQuestion = (qid: string | null | undefined) => confirmOfQuestion(qid) !== null;
/** create / update: Hachi's proposal; google: Google's own extra confirmation (its words, shown whole). */
export const CONFIRM_CHOICES = { create: ["Add to calendar", "Not now"], update: ["Change event", "Not now"], google: ["Allow once", "Don't allow"] } as const;
/** The choices that make the change (each card's first). */
export const CONFIRM_YES: ReadonlySet<string> = new Set(["Add to calendar", "Change event", "Allow once"]);
/** How long the app waits for answer_agent on a confirm card: the cloud's approve budget (35 s) and 5 s more. */
export const CONFIRM_ANSWER_TIMEOUT_MS = 40_000;

// ---- the way back from a sign-in (the cloud writes it, the web reads it) ----

/**
 * `?<tool>_error=<code>` on the way back (DocuSign: `?docusign_error=`); never the other side's own words. Task #201:
 * "google" (Google did not complete the sign-in) and "scope" (not every permission was ticked).
 */
export const TOOL_CONNECT_ERRORS = ["unavailable", "refused", "state", "denied", "docusign", "account", "rate_limited", "gone", "google", "scope"] as const;
export type ToolConnectError = (typeof TOOL_CONNECT_ERRORS)[number];
/** Where a sign-in started: Settings > Tools, or the card in Hachi's chat. */
export const TOOL_CONNECT_BACK = ["tools", "hachi"] as const;
export type ToolConnectBack = (typeof TOOL_CONNECT_BACK)[number];
/** Where the callback sends the owner back. A literal here, so the cloud need not wait for WEB_PAGES.tools (the web tests they agree). */
export const TOOL_BACK_PATHS = { tools: "/settings/tools", hachi: "/hachi" } as const satisfies Record<ToolConnectBack, string>;
/** The tools served by the cloud's /mcp (only to Hachi's grant), from the catalogue: mcp.ts names no tool itself. */
export const CLOUD_TOOL_NAMES: ReadonlySet<string> = new Set(TOOLS.filter((t) => t.where === "cloud").flatMap((t) => t.agentTools));
