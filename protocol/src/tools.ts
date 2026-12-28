// Task #174 (2026-11-25): Settings > Tools. The catalogue of the tools Hachi's own agent may use, one switch each,
// and the card in Hachi's chat that asks the owner to turn one on or connect it. Two kinds: "switch" (on or off; today's
// web tools, run by the agent Worker) and "signin" (connect an account first; DocuSign, run by the cloud). Tools are for
// Hachi's own agent only: the owner's other agents never see them. In words and code the word is "tool", never
// "connector" (that is the chat and email bridge).
// Task #201 (2026-11-26): Google Calendar and Google Drive, two more sign-in tools run by the cloud (google-tools.ts),
// listed only to the accounts in GOOGLE_AGENT_TEAM (gated); and the confirm card (qst_ok_): a Calendar write Hachi
// proposed, which the cloud makes only when the owner taps its first choice.
// Contract B (2026-12-11): Google Sheets, a third gated Google sign-in tool (google-tools.ts, sheets.ts). Its proposals
// are no confirm card: they wait in the workspace's list for anyone's tap, and the agent's turn ends as usual.
// The ids (TOOL_IDS) and the catalogue's rows (TOOL_ROWS: names, sentences, which agent tools a switch holds) are written
// in ./shapes.ts, which the agent Worker reads too (task #489): its switches (agent/src/tool-switches.ts) are made from
// the same rows.
// Task #200: the words people read come from the catalog (inWords); the rows hold the same English.
import { array, boolean, enumOf, object, optional, string, text, type Infer } from "./schema.ts";
import { TOOL_IDS, TOOL_QUESTION_PREFIX, TOOL_ROWS } from "./shapes.ts";
import { m } from "./i18n/tools.ts";
import { wordsFrom } from "./i18n.ts";

export const TOOL_KINDS = ["switch", "signin"] as const;
export type ToolKind = (typeof TOOL_KINDS)[number];
/** Stable forever (additive only). Order = catalogue order. The list: shapes.ts. */
export { TOOL_IDS } from "./shapes.ts";
export type ToolID = (typeof TOOL_IDS)[number];
export type ToolIcon = "search" | "globe" | "newspaper" | "map-pin" | "cloud-sun" | "database" | "docusign" | "google-calendar" | "google-drive" | "google-sheets";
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

/**
 * The rows are plain literals in shapes.ts, which has no types, so the compiler cannot say there that a row has a field
 * ToolEntry does not have. It says so here: such a row makes this line an error. (A field of the wrong kind is an error
 * at inWords(TOOL_ROWS) below.) Types only: nothing of this is in a bundle.
 */
type RowField<Row> = Row extends unknown ? keyof Row : never;
type Holds<Yes extends true> = Yes;
type RowsHaveOnlyKnownFields = Holds<[Exclude<RowField<(typeof TOOL_ROWS)[number]>, keyof ToolEntry>] extends [never] ? true : false>;

export const TOOLS: readonly ToolEntry[] = /* @__PURE__ */ wordsFrom(() => inWords(TOOL_ROWS));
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

/** How its id starts. The word: shapes.ts (the agent Worker makes its self-test's question id with it). */
export { TOOL_QUESTION_PREFIX } from "./shapes.ts";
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
export const TOOL_CONNECT_ERRORS = ["unavailable", "refused", "state", "denied", "docusign", "account", "rate_limited", "gone", "google", "scope", "in_use"] as const;
export type ToolConnectError = (typeof TOOL_CONNECT_ERRORS)[number];
/**
 * Where a sign-in started: Settings > Tools, the card in Hachi's chat, or (task #471) the New pup page, whose card of the
 * Pup library names the app ("newpup": an app's Connect there, and on a pup's "finish setup").
 */
export const TOOL_CONNECT_BACK = ["tools", "hachi", "newpup"] as const;
export type ToolConnectBack = (typeof TOOL_CONNECT_BACK)[number];
/** Where the callback sends the owner back. A literal here, so the cloud need not wait for WEB_PAGES.tools (the web tests they agree). */
export const TOOL_BACK_PATHS = { tools: "/settings/tools", hachi: "/hachi", newpup: "/hachi/new" } as const satisfies Record<ToolConnectBack, string>;
/** The tools served by the cloud's /mcp (only to Hachi's grant), from the catalogue: mcp.ts names no tool itself. */
export const CLOUD_TOOL_NAMES: ReadonlySet<string> = new Set(TOOLS.filter((t) => t.where === "cloud").flatMap((t) => t.agentTools));
