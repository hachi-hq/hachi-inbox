// How a draft should sound (task #214, 2026-11-27, from the humanness bench #211): a draft
// request carries `voice`: how to write it, and a few messages the owner sent lately in other chats, newest first, from
// the same app first. The bench (14 chats, 2 owners, both Hachi models, 5 runs, two blind judges) scored drafts written
// with them 8.4/10 on "sounds like a person typed it", against 6.1 with "in the owner's voice" alone: the model never
// saw how the owner writes. Every agent gets the how; the examples go to Hachi's own agent only (a connected agent is
// someone else's and sees only the chat it was handed). They are read with the request (Hachi's own list_chats of
// Beeper's chats: the last message of each, when the owner sent it), held in the cloud's memory a few minutes at most
// (VOICE_CACHE_MS) and never stored. Gmail is not read for them (its rate limits), so an email gets the how alone.
import { array, object, string } from "./schema.ts";
import type { ChatSummary, MessageItem } from "./model.ts";

/** Examples a request carries at most. */
export const VOICE_EXAMPLES = 6;
/** A text example's own text at most (an email's: VOICE_EMAIL_TEXT_MAX). */
export const VOICE_TEXT_MAX = 280;
export const VOICE_EMAIL_TEXT_MAX = 500;
/** A line at most: the app, whom it went to, the text. */
export const MAX_VOICE_LINE = 700;
/** Recent chats looked at for examples (one list_chats page of Beeper's chats). */
export const VOICE_CHATS = 50;
/** How long the cloud keeps those chats in memory, so a burst of drafts reads them once. */
export const VOICE_CACHE_MS = 3 * 60_000;

/**
 * How to write the reply. The bench's winner: the owner's own messages, the register picked from where the reply goes
 * (LinkedIn, email and work chats get their work voice), and the Humanizer skill's main rules in the same prompt (as a
 * second model call it scored no better and cost twice). Reworded after the bench's round 5 (feedback: "we don't want every
 * message to look like an informal text"): with no email examples (Gmail is not read) a work email lost its greeting and
 * sign-off (6/10 for a professor's), so an email is written as an email, and "say everything asked" comes first (Haiku
 * dropped a name): replies carrying every fact went from 85% to 97%. Every agent gets the same words.
 */
export const VOICE_HOW =
  "Write the reply the way the owner would actually type it to this person, in the chat's own language, and say everything the owner asked you to say (every name, time and fact), nothing they did not. " +
  "How they write: their own lines in conversation (Owner) first, then examples when there are some (what they sent lately in other chats, newest first). Copy their habits: length, capitals, punctuation, apostrophes, slang, emoji, how they start and end. " +
  "Pick the register from where the reply goes and who it is to. An email is written as an email: a greeting and a sign-off as they would write them (\"Hi Greg,\" ... \"Best, Maya\"), formal to a professor or a client, casual to a friend. LinkedIn and work chats get their work voice: full sentences, capitals, the person's name. A landlord, a business or a manager gets polite full sentences in any app. Friends and family get how they text. " +
  "In a text: usually one or two short thoughts, and no greetings, sign-offs, recaps, thanks or offers (\"let me know\", \"want me to\") unless they would write them. Never copy an example. " +
  "Leave out what gives a reply away as AI-written: assistant phrases (\"happy to help\", \"I hope this helps\", \"great question\"), stiff or showy words (delve, crucial, additionally), padding or a recap of what they said, a tidy three-part list, a pep talk or therapist tone, em dashes, punctuation tidier than theirs, and a question at the end out of habit. Never invent facts.";

/** `voice` on a draft request: how to write it, and the owner's recent messages elsewhere (none when there were none to read). */
export const draftVoice = object({
  how: string({ min: 1, max: 2000 }),
  examples: array(string({ min: 1, max: MAX_VOICE_LINE }), { max: VOICE_EXAMPLES }),
});
export type DraftVoice = { how: string; examples: string[] };

function flat(s: string): string {
  return s.replace(/\r\n?/g, "\n").replace(/\n{2,}/g, " / ").replace(/\n/g, " ").replace(/[ \t]+/g, " ").trim();
}

function cut(s: string, max: number): string {
  return s.length <= max ? s : `${s.slice(0, max - 1).trimEnd()}…`;
}

const isEmail = (network: string | null | undefined) => (network ?? "").toLowerCase() === "gmail";
/** Apps where people write for work: a reply there takes examples from the same app only, never the owner's texts elsewhere (2026-11-27: not every message should read like a text). */
const WORK_APPS = new Set(["linkedin", "slack", "teams", "microsoft teams"]);
const isWork = (network: string | null | undefined) => WORK_APPS.has((network ?? "").toLowerCase());

/** Text the owner typed: a plain message of theirs with words in it (not a picture, a sticker or a bare link). */
function ownText(m: MessageItem | null | undefined): string | null {
  if (!m || m.isSender !== true || m.type !== "TEXT" || typeof m.text !== "string") return null;
  const t = flat(m.text);
  if (!/\p{L}/u.test(t.replace(/https?:\/\/\S+/g, ""))) return null;
  return t;
}

/**
 * The examples for a chat, from the owner's recent chats (list_chats, most recent first): the last message of each,
 * when the owner sent it. The same app first, then the others; emails only for an email and texts only for a text
 * chat (an email's habits are not a text's); a work app's chat (LinkedIn, Slack) the same app's only, so it never
 * learns its tone from the owner's texts. One line each: "WhatsApp, to Kev: ya im down". Never this chat's own
 * (its lines are in conversation).
 */
export function voiceExamples(chats: readonly ChatSummary[], o: { chatID: string; network: string | null }): string[] {
  const email = isEmail(o.network);
  const same: string[] = [];
  const other: string[] = [];
  const seen = new Set<string>();
  for (const c of chats) {
    if (c.id === o.chatID || isEmail(c.network) !== email) continue;
    const t = ownText(c.preview);
    if (!t || seen.has(t.toLowerCase())) continue;
    seen.add(t.toLowerCase());
    const to = flat(c.title || "").slice(0, 60);
    const line = cut(`${c.network}${to ? `, to ${to}` : ""}: ${cut(t, email ? VOICE_EMAIL_TEXT_MAX : VOICE_TEXT_MAX)}`, MAX_VOICE_LINE);
    ((o.network && c.network.toLowerCase() === o.network.toLowerCase()) ? same : other).push(line);
  }
  return (isWork(o.network) ? same : [...same, ...other]).slice(0, VOICE_EXAMPLES);
}

export function draftVoiceOf(examples: string[]): DraftVoice {
  return { how: VOICE_HOW, examples };
}
