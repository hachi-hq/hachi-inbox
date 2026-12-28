// The chat as an agent reads it with a request (2026-11-18, task #45: faster hand-offs). get_draft_request,
// get_delegation_request and the MCP get_request carry the chat's latest messages as short plain lines, read in the
// same moment as the request, so an agent drafts from one call instead of a request, a read_chat and one more per
// picture. read_chat's own answer carries every field of every message (ids, sort keys, read receipts, account ids:
// 19 KB of JSON for 545 characters of text, a measurement); an agent drafting a reply needs who, when and what.
// The lines are made in the cloud from the answer of the agent's own read_chat (the same checks, the same audit): they
// are never kept anywhere.
import { messageAboutWord } from "./message-content.ts";
import { array, string } from "./schema.ts";
import type { MessageItem } from "./model.ts";

/** The latest messages a request carries: one read_chat page from Beeper (BEEPER_MESSAGES_PAGE). */
export const CONVERSATION_MESSAGES = 20;
/** A message's own text in a line at most; a longer one says where the rest is. */
export const CONVERSATION_TEXT_MAX = 1500;
/** The newest message from someone else (the one a reply answers): in full, up to this (an email's body). */
export const CONVERSATION_LATEST_TEXT_MAX = 8000;
/** A line at most: its time, sender, what it replies to and attachments around the text. */
export const MAX_CONVERSATION_LINE = 9000;
/** What a reply quotes of the message it answers. */
const QUOTE_MAX = 80;

/** `conversation` on a request an agent reads: its chat's latest messages, oldest first, one line each (conversationLines). */
export const conversationLines = array(string({ min: 1, max: MAX_CONVERSATION_LINE }), { max: CONVERSATION_MESSAGES });

/** What an attachment is called in a line. */
const ATTACHMENT_WORDS: Record<string, string> = { img: "picture", video: "video", audio: "audio", unknown: "file" };
/** A message with no attachment listed, by its type. */
const TYPE_WORDS: Partial<Record<string, string>> = { IMAGE: "picture", VIDEO: "video", VOICE: "voice message", AUDIO: "audio", FILE: "file", STICKER: "sticker", LOCATION: "location" };

/** What Hachi sent and the network has not taken is no answer yet: the line says so. */
const NOT_SENT: Partial<Record<string, string>> = { PENDING: "[still being sent]", FAIL_PERMANENT: "[not sent]", FAIL_RETRIABLE: "[may not have been sent]" };

/** "2026-11-18 08:01Z": minutes are enough to follow a conversation. */
function when(iso: string): string {
  const m = /^(\d{4}-\d{2}-\d{2})T(\d{2}:\d{2})/.exec(iso);
  return m ? `${m[1]} ${m[2]}Z` : iso;
}

/** One line, no line breaks inside (an email's paragraphs become " / "). */
function flat(s: string): string {
  return s.replace(/\r\n?/g, "\n").replace(/\n{2,}/g, " / ").replace(/\n/g, " ").replace(/[ \t]+/g, " ").trim();
}

/** Who wrote a message, as a line says it: "Owner" for the owner's own. */
function senderOf(m: MessageItem): string {
  return m.isSender ? "Owner" : flat(m.senderName || m.email?.from.name || m.email?.from.address || "Someone") || "Someone";
}

/** A message's own words: its text, else a shared post's caption. */
function wordsOf(m: MessageItem): string {
  return flat((m.text ?? "").trim() || (m.sharedPost?.caption ?? "").trim());
}

/**
 * A message as one line: `2026-11-18 08:01Z Alice (replying to Bob: "first words…"): text [picture: <url>]`. The
 * owner's own messages say "Owner". A picture or file says its get_media URL, so an agent opens one straight away when
 * the reply depends on it. An email says its subject first. A text longer than `max` is cut and says so (read_chat has
 * all of it). `replied`: the message it answers, when it is in the same page.
 */
export function conversationLine(m: MessageItem, o: { max?: number; replied?: MessageItem | null } = {}): string {
  const max = o.max ?? CONVERSATION_TEXT_MAX;
  const parts: string[] = [];
  const { about, kind, at, marks = [] } = m.content ?? {};
  if (m.isDeleted) parts.push("[deleted]");
  if (NOT_SENT[m.sendStatus ?? ""]) parts.push(NOT_SENT[m.sendStatus!]!);
  if (kind) parts.push(`[${kind.replaceAll("_", " ")}${at ? ` at ${when(at)}` : ""}]`);
  if (about && !o.replied) parts.push(`[${flat([messageAboutWord(about), about.of !== "forward" && about.name, about.text].filter(Boolean).join(": "))}]`);
  if (m.email?.subject) parts.push(`[subject: ${flat(m.email.subject)}]`);
  let body = wordsOf(m);
  if (body.length > max || m.textTruncated) body = `${body.slice(0, max).trimEnd()}… [cut: read_chat has the rest]`;
  if (m.sharedPost) parts.push("[shared post]");
  if (body) parts.push(body);
  const atts = m.attachments ?? [];
  for (const a of atts) {
    const word = a.isSticker ? "sticker" : a.isVoiceNote ? "voice message" : (ATTACHMENT_WORDS[a.type] ?? "file");
    const name = a.fileName && a.type === "unknown" ? ` ${flat(a.fileName)}` : "";
    parts.push(a.url ? `[${word}${name}: ${a.url}]` : `[${word}${name}]`);
  }
  if (!atts.length && TYPE_WORDS[m.type] && m.type !== "TEXT") parts.push(`[${TYPE_WORDS[m.type]}]`);
  for (const href of new Set(marks.flatMap((k) => (k.href && !body.includes(k.href) ? [k.href] : [])))) parts.push(`[link: ${href}]`);
  if (m.linkPreview?.title) parts.push(`[link: ${flat(m.linkPreview.title)}]`);
  let who = senderOf(m);
  if (o.replied) {
    const q = wordsOf(o.replied);
    who += ` (replying to ${senderOf(o.replied)}${q ? `: "${q.length > QUOTE_MAX ? `${q.slice(0, QUOTE_MAX).trimEnd()}…` : q}"` : ""})`;
  } else if (m.replyToMessageID) who += " (replying to an older message)";
  const line = `${when(m.timestamp)} ${who}: ${parts.join(" ") || "[empty]"}`;
  return line.length > MAX_CONVERSATION_LINE ? `${line.slice(0, MAX_CONVERSATION_LINE - 1)}…` : line;
}

/**
 * The latest messages as lines, oldest first (read_chat's own order), at most CONVERSATION_MESSAGES; reactions left
 * out. The newest message from someone else (what a reply answers) is in full up to CONVERSATION_LATEST_TEXT_MAX.
 */
export function toConversation(items: readonly MessageItem[]): string[] {
  const shown = items.filter((m) => m.type !== "REACTION").slice(-CONVERSATION_MESSAGES);
  const byID = new Map(items.map((m) => [m.id, m] as const));
  let latest: MessageItem | undefined;
  for (const m of shown) if (!m.isSender) latest = m;
  return shown.map((m) => conversationLine(m, { max: m === latest ? CONVERSATION_LATEST_TEXT_MAX : CONVERSATION_TEXT_MAX, replied: m.replyToMessageID ? (byID.get(m.replyToMessageID) ?? null) : null }));
}

/** A web address in a message's text: what the lines show only as words. */
const LINK_RE = /\bhttps?:\/\/\S+/i;

/**
 * What the agent must still open before it writes (2026-11-18: "worried agents will not actually check more
 * messages or photos"; an A/B case #12: the agent guessed what a screenshot said). Said in the request's `next`,
 * so it is no judgement call: the other side's newest messages (after the owner's last one) with a picture, a video, a
 * file or a link say to open it first; and always, that anything their newest message points at which these lines do
 * not show is read before writing.
 */
export function conversationAdvice(items: readonly MessageItem[]): string {
  const shown = items.filter((m) => m.type !== "REACTION").slice(-CONVERSATION_MESSAGES);
  let i = shown.length;
  while (i > 0 && !shown[i - 1]!.isSender) i--;
  const theirs = shown.slice(i);
  const kinds: string[] = [];
  const add = (w: string) => void (kinds.includes(w) || kinds.push(w));
  for (const m of theirs) {
    for (const a of m.attachments ?? []) add(a.isSticker ? "sticker" : a.isVoiceNote ? "voice message" : (ATTACHMENT_WORDS[a.type] ?? "file"));
    if (!m.attachments?.length && TYPE_WORDS[m.type] && m.type !== "TEXT" && m.type !== "LOCATION") add(TYPE_WORDS[m.type]!);
    if (m.linkPreview || m.content?.marks?.some((k) => k.href) || LINK_RE.test(m.text ?? "") || m.sharedPost) add("link");
  }
  const media = kinds.filter((k) => k !== "link");
  const named = kinds.map((k) => (k === "audio" ? "an audio file" : `a ${k}`));
  const what = named.length > 1 ? `${named.slice(0, -1).join(", ")} and ${named.at(-1)}` : named[0];
  const open = !kinds.length
    ? ""
    : `Their newest ${theirs.length > 1 ? "messages include" : "message includes"} ${what}: ${media.length ? "open it (get_media with the URL in its line)" : "look at it"} before you write, and say only what you saw. `;
  return `${open}If their newest message points at something these lines do not show ("this", "that", a link, an earlier topic), open it or read_chat further back before you write.`;
}
