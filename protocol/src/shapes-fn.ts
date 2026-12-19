// Small functions over the values of shapes.ts and limits.ts (task #489): the ones that code outside the protocol's schemas
// runs too (Hachi's agent Worker and its runner in agent/, the cloud). Each is written here only. The file it belongs to
// exports it again under the same name.
//
// Two rules, held by protocol/test/shapes-fn.test.ts:
// 1. This file imports shapes.ts and limits.ts and nothing else. A file that imports it never gets the schema code.
// 2. Every top-level statement is a function: `export function f(...) {...}` or `export const f = (...) => ...`. No
//    constant, no Set, no regex and no call stands outside a function. A pattern a function needs is in shapes.ts under
//    its own name; a pattern with the g flag is written inside its function, so each call has its own (one that all
//    callers share would keep its place between calls). Why: the runner's build (agent/build-runner.ts) drops a function
//    that the runner does not use, but it keeps every other kind of line. So a file the runner uses costs it only the
//    functions it calls, and the runner's text does not change when a function is added here.
import { AGENT_REQUEST_ID_MAX, AGENT_REQUEST_ID_MIN, CARD_QUESTION_ID_MIN, COOKIE_HEADER_MAX, HACHI_CHAT_EPOCH_MAX, HACHI_CHAT_EPOCH_MIN, HACHI_CHAT_MESSAGE_ID_MAX, HACHI_CHAT_MESSAGE_ID_MIN, HACHI_DELIVERY_ID_MAX, HACHI_DELIVERY_ID_MIN, MAX_ID_LENGTH, QUESTION_ID_MAX, STEP_DETAIL_MAX } from "./limits.ts";
import { AGENT_REQUEST_ID_RE, ANSWER_TAG_CLOSE_RE, ANSWER_TAG_OPEN_RE, ASK_ID_RE, HACHI_CHAT_EPOCH_RE, HACHI_CHAT_MESSAGE_ID_RE, HACHI_CHAT_REQUEST_ID_RE, HACHI_DELIVERY_ID_RE, HANDOFF_QUESTION_ID_RE, ID_CHARS_RE, LONE_SURROGATE_RE, PERSON_KEY_RE, PROXY_LOW_PERCENT, PROXY_POOL_LOW_SLOTS, PUP_FILES_HIDDEN_ANY, PUP_FILES_HIDDEN_ROOT, SIGN_IN_QUESTION_ID_RE, WWW_PREFIX_RE, X_DATA_RE, type HACHI_AGENT_LEVELS, type HACHI_MODELS } from "./shapes.ts";

// ---------- a pup's Files (hachi-chat.ts; the agent Worker's pup-files.ts) ----------

/**
 * A name list_pup_files never lists and no path may hold: `root` says the name is right in the pup's folder (not in a
 * folder of it). Hidden at the root only (PUP_FILES_HIDDEN_ROOT): Hachi's own state and the sessions' transcripts. Hidden
 * at every level (PUP_FILES_HIDDEN_ANY), as is any name starting with "." (which "." and ".." do too).
 */
export function isPupFileHidden(name: string, root: boolean): boolean {
  return name.startsWith(".") || (PUP_FILES_HIDDEN_ANY as readonly string[]).includes(name) || (root && (PUP_FILES_HIDDEN_ROOT as readonly string[]).includes(name));
}

// ---------- the model (mcp-agents.ts; the agent Worker's models.ts) ----------

/** Task #283: the model an older level means: low -> Claude Haiku 5.5; medium, high -> GPT-6.2 Sol. */
export function hachiModelOfLevel(level: (typeof HACHI_AGENT_LEVELS)[number]): (typeof HACHI_MODELS)[number] {
  return level === "low" ? "claude-haiku-5-5" : "gpt-6.2-sol";
}

// ---------- a person's key (the cloud's hachi-people.ts; the agent Worker's labels.ts) ----------

/** Whether `v` is a person's key (PERSON_KEY_RE): the Hachi Main of a Member of the workspace. Its shape only. */
export const isPersonKey = (v: unknown): v is string => typeof v === "string" && PERSON_KEY_RE.test(v);

// ---------- an answer (the cloud's hachi-chat.ts; the runner's chat-turn.ts) ----------

/**
 * Task #202: the model sometimes wraps its whole answer in <answer>...</answer> (a real answer on dev ended with a
 * literal "</answer>"), and the owner's page would show the tag. Only a tag at the very start and one at the very end
 * (any case, either alone) go, and the rest is trimmed; a tag inside the text stays, and text without them comes back as
 * it was. The cloud keeps an answer in the chat this way; the runner hashes submit_result's raw answer the same way, so a
 * later turn knows the chat's line for it as Hachi's own answer.
 */
export function stripAnswerTag(text: string): string {
  const t = text.trim();
  const out = t.replace(ANSWER_TAG_OPEN_RE, "").replace(ANSWER_TAG_CLOSE_RE, "");
  return out === t ? text : out.trim();
}

// ---------- a skill (custom-skills.ts; the agent Worker's computer.ts) ----------

/**
 * The one SHA-256 of one of the owner's own skills, as build-runner skillSha and the guard's skill-install make it, with
 * every file mode 0644: a line per file, `644 <sha256 hex of its UTF-8 text> <path>\n`, sorted by path (code-unit order:
 * byte order for these ASCII paths), joined, then hashed. With crypto.subtle (in Workers, in browsers, in Bun). The cloud
 * makes it when a skill is added or edited; the agent Worker checks the files it fetched against it before it stages them.
 */
export async function skillSha256(files: readonly { path: string; content: string }[]): Promise<string> {
  const sha256Hex = async (s: string) => [...new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s)))].map((x) => x.toString(16).padStart(2, "0")).join("");
  const sorted = [...files].sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
  const lines: string[] = [];
  for (const f of sorted) lines.push(`644 ${await sha256Hex(f.content)} ${f.path}\n`);
  return sha256Hex(lines.join(""));
}

// ---------- a step and its detail (the agent Worker's steps.ts; the cloud's hub-tools.ts) ----------

/** Whether a use_data_tool call (its arguments) is on X's data: its step is "x", not "data". */
export function isXDataCall(args: { provider?: unknown; endpoint?: unknown }): boolean {
  return X_DATA_RE.test(`${String(args.provider ?? "")} ${String(args.endpoint ?? "")}`);
}

/**
 * A step's detail as it goes: one line, no control characters, at most STEP_DETAIL_MAX (a longer one is cut and ends in
 * "…"); nothing (not a string, or empty) is none.
 */
export function stepDetailOf(v: unknown): string | undefined {
  if (typeof v !== "string") return undefined;
  const one = v.replace(/[\u0000-\u001f\u007f\u2028\u2029]+/g, " ").replace(/\s+/g, " ").trim();
  if (!one) return undefined;
  const chars = Array.from(one);
  return chars.length <= STEP_DETAIL_MAX ? one : `${chars.slice(0, STEP_DETAIL_MAX - 1).join("").trimEnd()}…`;
}

/** A page's site and path, without its query or fragment (where a key or a session id would be); null for what is not a link. */
export function pageSite(url: unknown): string | null {
  if (typeof url !== "string") return null;
  try {
    const u = new URL(url.trim());
    return `${u.hostname.replace(WWW_PREFIX_RE, "")}${u.pathname === "/" ? "" : u.pathname}`;
  } catch {
    return null;
  }
}

// ---------- ids: the checks outside the schemas (the cloud's routes, the agent Worker) ----------
// Each tests an id as its schema does: the pattern of shapes.ts and the lengths of limits.ts, whole length, prefix too.

/**
 * Whether `v` is the id of a request to an agent of one of `kinds` (stories.ts storyRequestID, mcp-agents.ts get_request):
 * its kind, "_", then letters, digits, "_" and "-", AGENT_REQUEST_ID_MIN to AGENT_REQUEST_ID_MAX characters in all. Which
 * kinds a place takes is that place's own.
 */
export function isAgentRequestID(v: unknown, kinds: readonly ("drq" | "dlg" | "tst" | "hch")[]): v is string {
  return typeof v === "string" && v.length >= AGENT_REQUEST_ID_MIN && v.length <= AGENT_REQUEST_ID_MAX && AGENT_REQUEST_ID_RE.test(v) && (kinds as readonly string[]).includes(v.slice(0, 3));
}

/**
 * Whether `v` is an ask's id (drafts.ts askID): a draft's request id (drq_) or an approval request's (apr_), as long as
 * any request's.
 */
export function isAskID(v: unknown): v is string {
  return typeof v === "string" && v.length >= AGENT_REQUEST_ID_MIN && v.length <= AGENT_REQUEST_ID_MAX && ASK_ID_RE.test(v);
}

/** Whether `v` is a turn's request id, of one of Hachi's chats (hch_): hachi-chat.ts hachiChatRequestID, as long as any request's. */
export function isHachiChatRequest(v: unknown): v is string {
  return typeof v === "string" && v.length >= AGENT_REQUEST_ID_MIN && v.length <= AGENT_REQUEST_ID_MAX && HACHI_CHAT_REQUEST_ID_RE.test(v);
}

/** Whether `v` is a generation of a chat with Hachi (hce_): hachi-hub.ts hubEpoch. */
export function isHachiChatEpoch(v: unknown): v is string {
  return typeof v === "string" && v.length >= HACHI_CHAT_EPOCH_MIN && v.length <= HACHI_CHAT_EPOCH_MAX && HACHI_CHAT_EPOCH_RE.test(v);
}

/** Whether `v` is one wake-up's delivery id (hdl_): hachi-hub.ts hubDeliveryID. */
export function isHachiDeliveryID(v: unknown): v is string {
  return typeof v === "string" && v.length >= HACHI_DELIVERY_ID_MIN && v.length <= HACHI_DELIVERY_ID_MAX && HACHI_DELIVERY_ID_RE.test(v);
}

/** Whether `v` is a message's id in a chat with Hachi (hcm_): hachi-chat.ts hachiChatMessage's id. */
export function isHachiChatMessageID(v: unknown): v is string {
  return typeof v === "string" && v.length >= HACHI_CHAT_MESSAGE_ID_MIN && v.length <= HACHI_CHAT_MESSAGE_ID_MAX && HACHI_CHAT_MESSAGE_ID_RE.test(v);
}

/** Whether `v` is a sign-in question's id (qst_si_): stories.ts signInQuestionID. */
export function isSignInQuestionID(v: unknown): v is string {
  return typeof v === "string" && v.length >= CARD_QUESTION_ID_MIN && v.length <= QUESTION_ID_MAX && SIGN_IN_QUESTION_ID_RE.test(v);
}

/** Whether `v` is a hand-off question's id (qst_hb_): stories.ts handoffQuestionID. */
export function isHandoffQuestionID(v: unknown): v is string {
  return typeof v === "string" && v.length >= CARD_QUESTION_ID_MIN && v.length <= QUESTION_ID_MAX && HANDOFF_QUESTION_ID_RE.test(v);
}

/**
 * Whether `v` is a chat's id as model.ts chatID takes it (schema.ts id(MAX_ID_LENGTH)): 1 to MAX_ID_LENGTH characters of
 * ID_CHARS_RE (none is a control character), and no half of a surrogate pair on its own.
 */
export function isChatID(v: unknown): v is string {
  return typeof v === "string" && v.length <= MAX_ID_LENGTH && ID_CHARS_RE.test(v) && !LONE_SURROGATE_RE.test(v);
}

// ---------- a cookie (auth.ts; the cloud's session.ts) ----------

/**
 * The value of the cookie `name` in a request's Cookie header, or null: none, or a header longer than COOKIE_HEADER_MAX
 * (read as no cookie at all).
 */
export function readCookie(req: Request, name: string): string | null {
  const header = req.headers.get("cookie");
  if (!header || header.length > COOKIE_HEADER_MAX) return null;
  for (const part of header.split(";")) {
    const i = part.indexOf("=");
    if (i > 0 && part.slice(0, i).trim() === name) return part.slice(i + 1).trim();
  }
  return null;
}

// ---------- the proxy pool's warning (the cloud's fleet.ts; the ops page's summary.ts) ----------

/**
 * Task #438 (2026-12-10): proxy_pool_low opens when the whole pool's free places are at most this: PROXY_LOW_PERCENT of
 * its `slots`, rounded up, and never fewer than PROXY_POOL_LOW_SLOTS (2 of 10 warned too late to buy an address in time).
 * Integers only (15 * 0.2 is 3.0000000000000004 in floating point, which rounds up to 4). Task #489 (round 3): written here
 * once, so the ops page warns at the same count as the Fleet's alert (it had kept the old fixed 2).
 */
export function proxyPoolLowAt(slots: number): number {
  return Math.max(PROXY_POOL_LOW_SLOTS, Math.ceil((slots * PROXY_LOW_PERCENT) / 100));
}
