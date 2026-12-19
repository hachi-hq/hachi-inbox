// Task #98 (2026-11-21: "chat to Hachi as an agent like Grok Bot", a row of its own above Unread): the owner's own
// chat with Hachi's agent. One ongoing conversation per owner, apart from the hand-offs (those stay as they are).
//
// - The owner writes (send_hachi_chat); each message they send while Hachi is not already working starts one turn: a
//   request of its own kind (hch_), woken like any of Hachi's requests (its run kind "chat"). Messages sent while a turn
//   runs wait, and the next turn starts when this one ends, with all of them.
// - In its turn Hachi reads the conversation with get_request (the latest messages, and its own summary of what came
//   before), works with its usual tools (the inbox, the web, its computer, its memory) and answers with submit_result
//   `answer`: one message from Hachi in the chat. It may also hand back an updated `summary` of the earlier conversation.
// - While a turn runs, its story (stories.ts) shows what Hachi is doing (its steps), its question (ask_owner) and a
//   sign-in card, as a hand-off's card does; the story's chat is HACHI_CHAT_STORY_CHAT, never a chat of the inbox.
// - The conversation is the owner's: kept in their room in the cloud, sealed (as stories are), only the latest
//   HACHI_CHAT_KEEP messages; get_hachi_chat reads it, clear_hachi_chat deletes it, and turning Hachi off deletes it too.
//   Nobody but the owner writes in it, so nothing anyone else wrote reaches Hachi as the owner's words.
import { array, base64, boolean, enumOf, id, integer, isoDateTime, literal, nullable, object, optional, refine, string, text, type Infer } from "./schema.ts";
import {
  HACHI_CHAT_ANSWER_MAX,
  HACHI_CHAT_PARTS_MAX,
  HACHI_CHAT_SUMMARY_MAX,
  MAX_PUP_FILES,
  PUP_CONFIG_FILE_TEXT_MAX,
  PUP_CONFIG_PROMPT_MAX,
  PUP_CONFIG_SKILLS_MAX,
  PUP_CONFIG_SKILL_FILES_MAX,
  PUP_CONFIG_TOOLS_MAX,
  PUP_CONFIG_TOOL_TEXT_MAX,
  PUP_FILE_NAME_MAX_BYTES,
  PUP_FILE_PATH_MAX,
  PUP_FILE_PATH_PARTS_MAX,
  PUP_INSTRUCTIONS_MAX,
  AGENT_REQUEST_ID_MAX,
  AGENT_REQUEST_ID_MIN,
  HACHI_CHAT_MESSAGE_ID_MAX,
  HACHI_CHAT_MESSAGE_ID_MIN,
} from "./limits.ts";
import { HACHI_CHAT_MESSAGE_ID_RE, HACHI_CHAT_NEXT_FOLD, HACHI_CHAT_NEXT_START, HACHI_CHAT_REQUEST_ID_RE, HACHI_CHAT_STORY_CHAT, HACHI_SESSION_ID_PATTERN, NAME_FORMAT_CHARS_RE } from "./shapes.ts";
import { isPupFileHidden } from "./shapes-fn.ts";
import { isSkillID, skillEntry, skillIDShape } from "./skills.ts";
import { ASK_FILES_MAX, ASK_FILE_MAX_BYTES } from "./stories.ts";
import { mimeType } from "./model.ts";
import { MAX_UPLOAD_BYTES, fileName, uploadID } from "./uploads.ts";
import { AVATAR_CODE_MAX, avatarCode, isPupID, isSessionOwnerID, pupID, pupName, sessionOwnerID } from "./pup-ref.ts";
import { pupTemplateRef } from "./pup-library.ts";
import { DOCUSIGN_TURN_PREFIX, ROUTINE_TURN_PREFIX } from "./docusign.ts";

/** The story chat of the turns (stories.ts requestStory.chatID): no chat of the inbox has this id. The word: shapes.ts. */
export { HACHI_CHAT_STORY_CHAT } from "./shapes.ts";
/**
 * A turn's request id (its pattern: shapes.ts), as long as any request's (limits.ts AGENT_REQUEST_ID_MIN and _MAX; task
 * #489: it was 12 at least here, 8 at least for every other request). Tested outside a schema: shapes-fn.ts isHachiChatRequest.
 */
export const hachiChatRequestID = string({ min: AGENT_REQUEST_ID_MIN, max: AGENT_REQUEST_ID_MAX, pattern: HACHI_CHAT_REQUEST_ID_RE, format: "hachi-chat-request-id" });
export { isHachiChatRequest } from "./shapes-fn.ts";

/**
 * The most one message of the owner's says, and the most one answer of Hachi's says (task #275, 2026-12-01: they
 * were 4,000 and 6,000: a long text could not be pasted, and a long answer was refused and had to be written again
 * shorter).
 */
export const HACHI_CHAT_MESSAGE_MAX = 32_000;
export { HACHI_CHAT_ANSWER_MAX } from "./limits.ts";
/**
 * The most a message said before task #275. A page or iPhone build from before parses a message strictly against it and
 * would refuse the whole chat for one longer message, so only a client that asks (the chat actions' `withLong: true`)
 * gets a message whole; any other gets its first part and a line that says so (hachiChatTextBefore).
 */
export const HACHI_CHAT_TEXT_BEFORE_MAX = 6000;
const CUT_TAIL = "\n\n[…] This message is longer. Open Hachi on the web to read all of it.";
/** A message's words for a client that did not ask for long ones: whole when they fit what it parses, else cut with a line that says so. */
export function hachiChatTextBefore(text: string): string {
  return text.length <= HACHI_CHAT_TEXT_BEFORE_MAX ? text : text.slice(0, HACHI_CHAT_TEXT_BEFORE_MAX - CUT_TAIL.length) + CUT_TAIL;
}
/** The most of an answer shown while it is written, and the most Hachi's summary of the earlier conversation says: limits.ts. */
export { HACHI_CHAT_SUMMARY_MAX, HACHI_CHAT_WRITING_MAX } from "./limits.ts";
/** Task #510: the most parts one answer is kept in (hachiChatMessage.parts): limits.ts. */
export { HACHI_CHAT_PARTS_MAX } from "./limits.ts";
/** The messages kept: the oldest go first. */
export const HACHI_CHAT_KEEP = 200;
/** The latest messages a turn reads in full (get_request); the ones before are its summary's. */
export const HACHI_CHAT_WINDOW = 30;
/** Messages that left the window and are not in the summary yet: read with it, at most this many (older ones are let go). */
export const HACHI_CHAT_FOLD_MAX = 30;
/** A turn's time: it ends as failed after this (a question gives it the wait a question gives any request). */
export const HACHI_CHAT_TURN_MS = 20 * 60_000;

export const hachiChatText = text({ min: 1, max: HACHI_CHAT_MESSAGE_MAX });
/** send_hachi_chat's words: none when files go with the message (the room refuses a message with neither). */
export const hachiChatTextOrNone = text({ min: 0, max: HACHI_CHAT_MESSAGE_MAX });

/**
 * Task #238 (2026-11-30: "upload pictures and files" in the chat with Hachi): the files of one message of the
 * owner's: finished uploads of the owner's on their computer, which keeps one about an hour (uploads.ts UPLOAD_TTL_MS).
 * Hachi reads them in the turn that answers the message (get_request_file) and they are saved on its own computer; the
 * chat keeps each one's name, type and size.
 * Task #362 (2026-12-06): and the cloud keeps their bytes while the message is kept (the third exception to
 * "the cloud keeps no content", after the Vault and the artifacts: cloud room-hachi-chat-files.ts), up to 1 GiB for an
 * account (the oldest go first), so the owner's page and Hachi read them after the hour too. Nothing in this schema
 * changed: a message names its files by their upload id as before, and the same reads find them.
 * Task #281 (2026-12-01): the owner's chat no longer shares an ask's limits (stories.ts ASK_FILES_MAX,
 * ASK_FILE_MAX_BYTES, which stay 3 of 4 MiB for the agents asked): ten files of up to what an upload may be (25 MiB). A file
 * over HACHI_CHAT_FILE_INLINE_MAX_BYTES comes to Hachi's computer through a one-time download address, not in the answer.
 */
export const HACHI_CHAT_FILES_MAX = 10;
export const HACHI_CHAT_FILE_MAX_BYTES = MAX_UPLOAD_BYTES;
/**
 * Task #281: what a message's files were before (an ask's limits). A page or iPhone build from before parses a message
 * strictly against them and would refuse the whole chat for one more file or one bigger, so only a client that asks (the
 * chat actions' `withBigFiles: true`) gets them all; any other gets those that fit, the rest named in the words
 * (hachiChatFilesBefore).
 */
export const HACHI_CHAT_FILES_BEFORE_MAX = ASK_FILES_MAX;
export const HACHI_CHAT_FILE_BEFORE_MAX_BYTES = ASK_FILE_MAX_BYTES;
/**
 * Task #281: get_request_file hands a file of the owner's chat of this size or smaller whole in its answer, as before; a
 * bigger one as a one-time download address (HACHI_FILE_TRANSFER_PATH), which Hachi's runner fetches and saves.
 */
export const HACHI_CHAT_FILE_INLINE_MAX_BYTES = ASK_FILE_MAX_BYTES;
/**
 * The most files one turn reads (several messages written while Hachi worked are one turn's): the later ones are named only.
 * Task #281: 20 (two full messages); it was 12.
 */
export const HACHI_CHAT_TURN_FILES_MAX = 20;
/**
 * Task #281: the one-time download address of a big file of the owner's chat: `${HACHI_FILE_TRANSFER_PATH}/<account id>/<token>`,
 * GET once, for HACHI_FILE_TRANSFER_TTL_MS, while the turn that was given it runs. The token is as the Vault's
 * (vault.ts VAULT_TRANSFER_TOKEN_PATTERN).
 */
export const HACHI_FILE_TRANSFER_PATH = "/hachi-file/transfer";
export const HACHI_FILE_TRANSFER_TTL_MS = 5 * 60_000;
/** The longest side a picture's size may say (task #238, `dims`). */
export const HACHI_CHAT_IMAGE_SIDE_MAX = 16384;
const imageSide = integer({ min: 1, max: HACHI_CHAT_IMAGE_SIDE_MAX });
/**
 * A file of a message as the owner's page reads it. `uploadId`: the upload, for a preview while the computer still has it.
 * `width` and `height` (pixels): a picture's size as the page that sent it measured it (send_hachi_chat `dims`), so a page
 * keeps its place before it has its bytes. Only in an answer to a client that asked for them (`withDims: true`): a page
 * from before parses strictly and would refuse the whole chat for the two fields.
 */
export const hachiChatFile = object({ uploadId: uploadID, name: fileName, mimeType, size: integer({ min: 0, max: HACHI_CHAT_FILE_MAX_BYTES }), width: optional(imageSide), height: optional(imageSide) });
export type HachiChatFile = Infer<typeof hachiChatFile>;
/** send_hachi_chat `dims` (task #238): the size of one of the message's pictures, by its upload. */
export const hachiChatFileDims = object({ uploadId: uploadID, width: imageSide, height: imageSide });
export type HachiChatFileDims = Infer<typeof hachiChatFileDims>;
/** What a message with files and no words says to a client that did not ask for files (an older page's schema wants words). */
export function hachiChatFilesText(files: readonly { name: string }[]): string {
  return files.map((f) => `[${f.name}]`).join(" ").slice(0, HACHI_CHAT_TEXT_BEFORE_MAX) || "[file]";
}
/**
 * Task #281: a message for a client that did not ask for big files (`withBigFiles`): the first files that fit what it
 * parses (at most HACHI_CHAT_FILES_BEFORE_MAX, each at most HACHI_CHAT_FILE_BEFORE_MAX_BYTES), in order; the others are
 * named after its words (hachiChatFilesText), all within HACHI_CHAT_MESSAGE_MAX. A message whose files all fit comes back
 * as it is.
 */
export function hachiChatFilesBefore(m: HachiChatMessage): HachiChatMessage {
  if (!m.files) return m;
  const kept: HachiChatFile[] = [];
  const rest: HachiChatFile[] = [];
  for (const f of m.files) (kept.length < HACHI_CHAT_FILES_BEFORE_MAX && f.size <= HACHI_CHAT_FILE_BEFORE_MAX_BYTES ? kept : rest).push(f);
  if (!rest.length) return m;
  const names = hachiChatFilesText(rest);
  const text = (m.text ? `${m.text}\n\n${names}` : names).slice(0, HACHI_CHAT_MESSAGE_MAX);
  const { files: _files, ...base } = m;
  return { ...base, text, ...(kept.length ? { files: kept } : {}) };
}
export const hachiChatAnswerText = text({ min: 1, max: HACHI_CHAT_ANSWER_MAX });
export const hachiChatSummaryText = text({ min: 1, max: HACHI_CHAT_SUMMARY_MAX });

/**
 * One message. `from`: the owner or Hachi. `requestId`: the turn it started or answered. `failed`: Hachi's line for a turn
 * that ended with no answer (its words are Hachi's own plain ones: out of time, its computer did not start, stopped).
 * `skill` (task #222): an owner's message that named one of Hachi's skills (send_hachi_chat `skill`). Only in an answer to
 * a client that asked for it (the chat actions' `skills: true`): a page or iPhone build from before parses strictly and
 * would refuse the whole chat for the field. Its shape only (skillIDShape), so a skill added later is still read.
 * `files` (task #238): the files the owner sent with the message, only in an answer to a client that asked (the chat
 * actions' `withFiles: true`), for the same reason; only then may `text` be empty (a message of files alone). A client
 * that did not ask reads such a message's words as its files' names (hachiChatFilesText).
 * `text` (task #275): up to HACHI_CHAT_ANSWER_MAX only in an answer to a client that asked (`withLong: true`); any other
 * gets at most HACHI_CHAT_TEXT_BEFORE_MAX (hachiChatTextBefore).
 * `by` (HAC-109 step 4): the person who wrote a message that is not Hachi's (`from: "owner"` says "a person of the
 * workspace": the name is from before there were several). Only in an answer to a client that asked (`withPeople: true`),
 * and then on every message a person wrote (task #503: one kept from before HAC-109, with no writer, is answered as the
 * workspace's Owner's). A line the room wrote itself (a routine's) has none, and is no person's.
 * `for` (HAC-109 step 5): on a message of Hachi's, the person whose words its turn answered (the newest writer among
 * them). Only in an answer to a client that asked (`withWho: true`), and only where it was kept (the newest
 * requests): an answer from before HAC-109, or to a line the room wrote itself, has none.
 * `why` (task #460): on a failed line of Hachi's, what ended its turn, where the page has something to offer for it
 * (model_login: the ChatGPT sign-in expired, so the Owner's page links to signing in again). Only in an answer to a
 * client that asked (`withWhy: true`); a failed line of any other kind has none.
 * `during` (HACHI-USER-OPS #20): on a message a person wrote while a turn was at work (not while it waited for an answer),
 * that turn's request: every page draws the message under that turn's answer, whenever it was opened. Only in an answer
 * to a client that asked (`withDuring: true`), and none is there on a message from before it was kept.
 * `parts` (task #510): on an answer of a turn on the company's machine, each message the turn wrote with the time it
 * began (hachiChatPart, oldest first), so a page draws each at its own time, a line steered into the turn between two.
 * Only to a client that asked (`withParts: true`); then `text` and `lead` are as they were kept. A client that did not
 * ask gets such an answer's whole words in `text` (hachiChatPartsText) and no `lead`.
 */
export const HACHI_CHAT_WHYS = ["model_login"] as const;
/**
 * Task #510: one part of an answer: a message the turn wrote, and when it began (the room's clock). `index`: its index in
 * the turn as it was written live (web.ts hachi_part's), when the room heard it then: a page keys a part's row by it, so the
 * row drawn while it was written is the saved part's (a part left out for the budget, or with no words, moves no other).
 * None: never heard live (and an answer kept before it).
 */
export const hachiChatPart = object({ text: text({ min: 1, max: HACHI_CHAT_ANSWER_MAX }), at: isoDateTime(), index: optional(integer({ min: 0, max: HACHI_CHAT_PARTS_MAX - 1 })) });
export type HachiChatPart = Infer<typeof hachiChatPart>;
/**
 * Task #510: an answer's parts as one text, a blank line between two (hachi-hub.ts hubPartsText: the room keeps no more than
 * HACHI_CHAT_ANSWER_MAX of it): what a client that asked no parts reads as the answer's `text`.
 */
export function hachiChatPartsText(parts: readonly { text: string }[]): string {
  return parts.map((p) => p.text).join("\n\n");
}
export type HachiChatWhy = (typeof HACHI_CHAT_WHYS)[number];
export const hachiChatPerson = object({ id: id(64), name: nullable(string({ max: 200 })) });
export type HachiChatPerson = Infer<typeof hachiChatPerson>;
export const hachiChatMessage = object({
  id: string({ min: HACHI_CHAT_MESSAGE_ID_MIN, max: HACHI_CHAT_MESSAGE_ID_MAX, pattern: HACHI_CHAT_MESSAGE_ID_RE, format: "hachi-chat-message-id" }),
  from: enumOf(["owner", "hachi"] as const),
  text: text({ min: 0, max: Math.max(HACHI_CHAT_ANSWER_MAX, HACHI_CHAT_MESSAGE_MAX) }),
  at: isoDateTime(),
  requestId: optional(hachiChatRequestID),
  failed: optional(boolean()),
  skill: optional(skillIDShape),
  files: optional(array(hachiChatFile, { min: 1, max: HACHI_CHAT_FILES_MAX })),
  by: optional(hachiChatPerson),
  for: optional(hachiChatPerson),
  why: optional(enumOf(HACHI_CHAT_WHYS)),
  during: optional(hachiChatRequestID),
  /**
   * HACHI-USER-OPS #20: on an answer, what the turn said before it (its earlier messages, a blank line between two), as the
   * page showed it while the turn worked. With `text` at most HACHI_CHAT_ANSWER_MAX. Only to a client that asked
   * (`withLead: true`).
   */
  lead: optional(text({ max: HACHI_CHAT_ANSWER_MAX })),
  /** Task #510: the answer's parts, each at its own time (see above). Only to a client that asked (`withParts: true`). */
  parts: optional(array(hachiChatPart, { min: 1, max: HACHI_CHAT_PARTS_MAX })),
});
export type HachiChatMessage = Infer<typeof hachiChatMessage>;
/** How the room's own line for an automatic hand-off to a pup starts (cloud room.ts pupAsk; a person's ask has the same words, and its writer). */
export const PUP_ASK_PREFIX = "About the chat (chatID ";
/**
 * Task #510: how a card's answer, the new owner-side line of a hub chat, starts (cloud room.ts cardAnswerWords: `Answer to
 * "<question>": <answer>`). One the room wrote itself (an outcome no person gave: no `by`) is drawn as a quiet note.
 */
export const CARD_ANSWER_PREFIX = 'Answer to "';
/**
 * Task #503: whether a message kept with no word of who wrote it (from before that was kept) is a line the room wrote itself,
 * by how it starts. Any other such message is the workspace's Owner's: the cloud's answer says so (hachi-chat.ts view).
 * A page draws such a line, which names nobody, as a quiet note.
 */
export const roomLineBefore = (text: string): boolean => [ROUTINE_TURN_PREFIX, DOCUSIGN_TURN_PREFIX, PUP_ASK_PREFIX, CARD_ANSWER_PREFIX].some((p) => text.startsWith(p));

/**
 * The chat as the owner's page reads it: its messages, oldest first; the turn running now (its request id: its story
 * is in list_request_stories {chatID: HACHI_CHAT_STORY_CHAT}), and whether Hachi wrote since the owner last read it.
 * `available`: Hachi's own agent is on (else the page offers to turn it on and nothing can be sent).
 * HAC-109 step 4: `unread` and `seenAt` are the reader's own: each person of the workspace has their own last read, and
 * the chat is unread for them when Hachi, or another person, wrote since.
 */
export const hachiChatView = object({
  available: boolean(),
  messages: array(hachiChatMessage, { max: HACHI_CHAT_KEEP }),
  working: nullable(object({ requestId: hachiChatRequestID, since: isoDateTime() })),
  unread: boolean(),
  seenAt: nullable(isoDateTime()),
});
export type HachiChatView = Infer<typeof hachiChatView>;

/**
 * What a turn's get_request tells Hachi of `next`: who the owner is to it here, what to answer with, and what to do with
 * the summary. `fold`: earlier messages to fold into the summary. `artifacts` (task #202, only where the cloud's switch
 * is on): one sentence on making artifacts (artifacts.ts), and (step 2a) one on PDF forms: fill with hachi-pdf, report
 * each field with form, change one on the latest version with base. It is per-turn input, not the agent's system
 * prompt, so the long chat session does not restart; without it the words are exactly what they were. `skill` (task #222):
 * the skill the owner named for their newest message: one sentence more (hachiChatSkillLine); without it, the same words.
 * `replaces` (task #222 review): the skill the run's own prompt named when it was woken, when the owner's newest message
 * (written after that) names another or none: one sentence more saying which one now holds (hachiChatSkillChange).
 * Task #267: `skill` and `replaces` may be one of the owner's own skills (u-...); `skillNames` gives their names (a skill of
 * the catalogue is named as the catalogue says, so the words for those are what they were).
 * `team` (HAC-109 step 4): the workspace has more than one person: the words that say so come first (hachiChatTeamLine),
 * before the chat's standing words, which stay exactly what they were; without it nothing is added.
 */
export function hachiChatNext(o: { fold: boolean; artifacts?: boolean; skill?: string; replaces?: string; files?: number; skillNames?: Readonly<Record<string, string>>; team?: HachiChatTeam }): string {
  return [
    o.team ? hachiChatTeamLine(o.team) : "",
    // The start of this sentence, and of the fold one below, is shapes.ts's: the agent's runner finds the fixed part by them.
    `${HACHI_CHAT_NEXT_START} (not a chat of their inbox): messages is the conversation so far, oldest first, and the owner's messages marked new are the ones to answer now (one may come after your last answer: they wrote it while you worked).`,
    "Do what they ask with your tools (their chats and email, the web, your computer, your memory) and answer them with submit_result: requestId and answer (your message to them, in their language; short unless they asked for more. Use Markdown where it helps them read: a list for steps, a table to compare things, a code block for code or a command, links with a name; no heading on an answer of one or two paragraphs). Never give text (there is no other side to draft for).",
    "Their chats are the inbox's: a reply for someone else is a draft in that chat (draft_reply), and anything sent waits for their approval.",
    o.artifacts === true
      ? "Something the owner will keep or reuse (a document, a table, a file, anything longer than a short answer) is an artifact: make it with artifact_create and say in your answer, in a line, what you made; a change they ask for to one is artifact_update on that artifact (artifact_list finds it), never a new one. A PDF form you fill for the owner is an artifact too: fill it with hachi-pdf (never --flatten) and give form with the file, an entry for every field you filled or could not fill, the value you put in, and where it came from; never guess a value, leave signature fields empty, and to change a field fill the latest version's file and give base, its version."
      : "",
    // Task #222: the owner named a skill for their new message (its line in messages has `skill`).
    o.replaces && o.replaces !== o.skill ? hachiChatSkillChange(o.replaces, o.skill, o.skillNames) : "",
    o.skill ? hachiChatSkillLine(o.skill, skillName(o.skill, o.skillNames)) : "",
    // Task #238: the owner sent files with their new messages (each such line in messages has `files`).
    o.files ? hachiChatFilesLine(o.files) : "",
    "While you work, nothing else is needed: Hachi shows your steps. Ask the owner (ask_owner) only when you cannot go on without their answer; several things to decide go in one ask as its questions, each with its choices, never as one paragraph.",
    o.fold
      ? `${HACHI_CHAT_NEXT_FOLD}: with your answer, give summary, your short summary of everything before messages (what was asked, decided and still open), updated with fold, in your own words.`
      : "",
  ]
    .filter(Boolean)
    .join(" ");
}

/**
 * HAC-109 step 4: what a turn is told of the people when the workspace has more than one. `owner`: the workspace's
 * Owner as a turn names them (hachiChatPersonName of their name; null: no name known); `writers`: the people who wrote
 * the new messages, each as their line's `by` says (hachiChatLabels), in order.
 */
export type HachiChatTeam = { owner: string | null; writers: readonly string[] };
/** What `by` says on the line of a person who gave no name. */
export const HACHI_CHAT_NO_NAME = "(no name)";
/** What follows the name on the lines of the workspace's Owner: said by who they are (their id), never by their name. */
export const HACHI_CHAT_OWNER_MARK = "(Owner)";
/**
 * A person's name as a turn reads it. A name is a person's own text and goes into words Hachi reads as its instructions:
 * one line, without the marks that end a sentence or open a quote or a bracket (so it cannot pass for more than a name,
 * nor for the Owner's mark), cut. None left: HACHI_CHAT_NO_NAME.
 */
export function hachiChatPersonName(name: string | null | undefined): string {
  const t = (name ?? "").replace(/[\u0000-\u001f\u007f"\u201c\u201d\u2018`()[\]{}<>:;.!?,*#\\]/g, " ").replace(/\s+/g, " ").trim().slice(0, 60).trim();
  return t || HACHI_CHAT_NO_NAME;
}
/**
 * What `by` says for each person on a turn's lines, by their id: their name (hachiChatPersonName); a second person of
 * the same name gets a number after it (people are told apart by who they are, not by what they call themselves); the
 * workspace's Owner (`ownerSub`) gets HACHI_CHAT_OWNER_MARK. `people`: the lines' writers, in the lines' order.
 */
export function hachiChatLabels(people: readonly { sub: string; name: string | null }[], ownerSub: string): Map<string, string> {
  const out = new Map<string, string>();
  const taken = new Map<string, number>();
  for (const p of people) {
    if (out.has(p.sub)) continue;
    const base = hachiChatPersonName(p.name);
    const n = (taken.get(base) ?? 0) + 1;
    taken.set(base, n);
    out.set(p.sub, `${n > 1 ? `${base} ${n}` : base}${p.sub === ownerSub ? ` ${HACHI_CHAT_OWNER_MARK}` : ""}`);
  }
  return out;
}
/** A list of names in a sentence, each in quotes: "Jia", "Jia" and "Michael", "Jia", "Michael" and "Sam". */
const namesInWords = (names: readonly string[]): string => {
  const q = names.map((n) => `"${n}"`);
  return q.length <= 1 ? (q[0] ?? "") : `${q.slice(0, -1).join(", ")} and ${q.at(-1)}`;
};
/**
 * HAC-109 step 4 (a chat with Hachi is a group chat): the words a turn's next begins with in a workspace of several
 * people. They are per-turn input, not the agent's system prompt (which speaks of "the owner" and stays as it is, so a
 * workspace of one reads exactly the words it read before): who the lines are from, that "the owner" there means each
 * of these people, whom to answer, and whose the memory's own facts are. The names are given as hachiChatPersonName
 * and hachiChatLabels make them; a quote or a line break in one is taken out here all the same.
 */
export function hachiChatTeamLine(team: HachiChatTeam): string {
  const plain = (name: string) => name.replace(/["\r\n]/g, " ").replace(/\s+/g, " ").trim();
  const writers = [...new Set(team.writers.map(plain).filter(Boolean))];
  const owner = team.owner ? plain(team.owner) : "";
  return [
    `This workspace is a team: several people share this chat, your memory and everything you reach. Each line a person wrote says who in by (their name; ${HACHI_CHAT_NO_NAME} for a person who gave none; two people of one name are told apart by a number); a line without it is from before, or the chat's own.`,
    'Where your instructions say "the owner", read "the people of this workspace": each of them may ask you things here, and what each one writes is theirs to ask, as the owner\'s is.',
    writers.length ? `The new messages are from ${namesInWords(writers)}: do what they ask and answer them, by name when more than one person is in the conversation.` : "",
    `The lines of the workspace's Owner${owner ? `, "${owner}",` : ""} are marked ${HACHI_CHAT_OWNER_MARK} after the name: what your memory says of the owner as a person is about them, not about whoever writes. When you keep something about a person, say whom it is about.`,
  ]
    .filter(Boolean)
    .join(" ");
}

/**
 * Task #238: the sentence a turn's next has when the owner's new messages came with files (send_hachi_chat `files`): each
 * is read with get_request_file by its `index` on its line, and is then a file on Hachi's computer.
 */
export function hachiChatFilesLine(files: number): string {
  return `The owner sent ${files === 1 ? "a file" : `${files} files`} with their new ${files === 1 ? "message" : "messages"} (files on ${files === 1 ? "its line" : "their lines"} in messages): before you answer, get ${files === 1 ? "it" : "each one"} with get_request_file (this requestId and the file's index), which saves it on your computer and gives its savedPath; then open it there (read a picture with your read tool to see it).`;
}

/**
 * Task #267: a skill's name for next: the one given (the owner's own skills: theirs), else the catalogue's, else its id
 * (one of the owner's own that was deleted since).
 */
function skillName(id: string, names?: Readonly<Record<string, string>>): string {
  const given = names && Object.hasOwn(names, id) ? names[id] : undefined;
  return given ?? (isSkillID(id) ? skillEntry(id).name : id);
}

/**
 * Task #222: the sentence a turn's next has when the owner named a skill for their message (send_hachi_chat `skill`).
 * Task #267: `id` may be one of the owner's own skills, `name` its name (a catalogue skill's is the catalogue's).
 */
export function hachiChatSkillLine(id: string, name?: string): string {
  return `The owner picked the skill ${name ?? skillName(id)} (${id}) for their message: before anything else, read that skill's SKILL.md (its path is in your skills list) and follow it for this request.`;
}

/**
 * Task #222 review: the sentence a turn's next has when the skill its run was woken with (the run's prompt names it) no
 * longer holds: the owner's newest message, written after the wake, names another or none (the newest message is what
 * they want), or that skill was turned off since.
 */
export function hachiChatSkillChange(told: string, now: string | undefined, names?: Readonly<Record<string, string>>): string {
  const was = `The skill ${skillName(told, names)} (${told}) named at the start of this turn no longer holds`;
  return now ? `${was}: the owner's newest message names another one.` : `${was}: use a skill only if you choose to.`;
}

// Task #277: a pup's id, name and avatar moved to pup-ref.ts (a module that imports nothing of the protocol's but schema.ts),
// so drafts.ts, stories.ts, asks.ts and mcp-agents.ts can name a pup (pupRef) without an import cycle through this file.
// Re-exported here unchanged: every import from hachi-chat.ts keeps working.
export { AVATAR_CODE_MAX, AVATAR_CODE_PATTERN, AVATAR_WORD_MAX, HACHI_OWN_SESSIONS, PUP_ID_PATTERN, PUP_ID_RESERVED, PUP_NAME_MAX, avatarCode, isPupID, isSessionOwnerID, pupID, pupName, pupRef, sessionOwnerID, type PupRef } from "./pup-ref.ts";

// HAC-102 (pups): more than one chat. Hachi Main is the chat above, addressed with no labels at all, exactly as before.
// A pup is a named helper of the owner's (its id a slug the cloud makes from the owner's name for it); a pup has sessions,
// each a chat of its own (its id minted by the cloud). A pup's session is addressed with both labels, `pup` and `session`:
// both absent is Main, both present is that session, one without the other is refused (by the cloud, which checks the
// pair; the schemas keep both optional so a call without labels stays exactly what it was). Results never echo labels.

/** The chat actions' `withFiles` (task #238), in each one's paramDocs. */
export const HACHI_CHAT_WITH_FILES_DOC = "Optional (task #238): true, each message of the owner's that came with files carries them (`files`), and one of files alone has empty words. Without it the messages are as before (such a message's words are its files' names), so a page or iPhone build that parses strictly and never heard of `files` still reads the chat.";
/** The chat actions' `withDims` (task #238), in each one's paramDocs. */
export const HACHI_CHAT_WITH_DIMS_DOC = "Optional (task #238), with withFiles: true, a picture among a message's files carries its `width` and `height` in pixels when the page that sent it gave them (send_hachi_chat `dims`). Without it a file is as before, so a page that parses strictly and never heard of the two fields still reads the chat.";
/** The chat actions' `withLong` (task #275), in each one's paramDocs. */
export const HACHI_CHAT_WITH_LONG_DOC = `Optional (task #275): true, each message is whole (up to ${HACHI_CHAT_ANSWER_MAX} characters). Without it a message longer than ${HACHI_CHAT_TEXT_BEFORE_MAX} characters (what a message could say before) is cut to that with a line that says so, so a page or iPhone build that parses strictly against the old length still reads the chat.`;
/** The chat actions' `withBigFiles` (task #281), in each one's paramDocs. */
export const HACHI_CHAT_WITH_BIG_FILES_DOC = `Optional (task #281): true, each message carries all its files (up to ${HACHI_CHAT_FILES_MAX}, each up to ${HACHI_CHAT_FILE_MAX_BYTES / (1024 * 1024)} MiB). Without it a message carries at most ${HACHI_CHAT_FILES_BEFORE_MAX} files of at most ${HACHI_CHAT_FILE_BEFORE_MAX_BYTES / (1024 * 1024)} MiB (what a message could carry before), the others named in its words, so a page or iPhone build that parses strictly against the old limits still reads the chat.`;
/** A session's id, minted by the cloud (hcs_). The pattern: shapes.ts. */
export { HACHI_SESSION_ID_PATTERN } from "./shapes.ts";
/** Pups an owner may have, and sessions a pup may have (task #281, 2026-12-01: 500; it was 50). */
export const MAX_PUPS = 20;
export const MAX_HACHI_SESSIONS_PER_PUP = 500;
/**
 * Task #281: the sessions a list held before. A page or iPhone build from before parses list_hachi_sessions and list_pups
 * {sessions: true} strictly against it and would refuse the whole list for one more, so only a client that asks
 * (`allSessions: true`) gets all of a pup's sessions; any other gets its newest this many (by their last activity).
 */
export const MAX_HACHI_SESSIONS_BEFORE = 50;
/** list_pups' and list_hachi_sessions' `allSessions` (task #281), in their paramDocs. */
/** The chat actions' and the session lists' `withPeople` (HAC-109 step 4), in each one's paramDocs. */
export const HACHI_CHAT_WITH_PEOPLE_DOC = "Optional (HAC-109 step 4): true, what a person wrote says who (a message's `by`, a session's `last`: the person's id and name). Without it the answer is as before, so a page or iPhone build that parses strictly and never heard of them still reads it.";
/** The chat actions' `withWho` (HAC-109 step 5), in each one's paramDocs. */
export const HACHI_CHAT_WITH_WHO_DOC = "Optional (HAC-109 step 5): true, a message of Hachi's says whom its turn was for (`for`: the person's id and name), where that was kept. Without it the answer is as before, so a page or iPhone build that parses strictly and never heard of it still reads it.";
/** The chat actions' `withWhy` (task #460), in each one's paramDocs. */
export const HACHI_CHAT_WITH_WHY_DOC = "Optional (task #460): true, a failed message of Hachi's says what ended its turn where the page can offer a way on (`why`: model_login, the ChatGPT sign-in expired). Without it the answer is as before, so a page or iPhone build that parses strictly and never heard of it still reads it.";
/** The chat actions' `withLead` (HACHI-USER-OPS #20), in each one's paramDocs. */
export const HACHI_CHAT_WITH_LEAD_DOC = "Optional (HACHI-USER-OPS #20): true, an answer carries what the turn said before it (`lead`), shown over it. Without it the answer is as before, so a page or iPhone build that parses strictly and never heard of `lead` still reads the chat.";
/** The chat actions' `withParts` (task #510), in each one's paramDocs. */
export const HACHI_CHAT_WITH_PARTS_DOC = "Optional (task #510): true, an answer of a turn on the company's machine carries each message the turn wrote with the time it began (`parts`), so the page draws each at its own time. Without it such an answer's `text` is all its parts, a blank line between two, with no `lead`, so a page or iPhone build that parses strictly and never heard of `parts` still reads the whole answer.";
/** The chat actions' `withDuring` (HACHI-USER-OPS #20), in each one's paramDocs. */
export const HACHI_CHAT_WITH_DURING_DOC = "Optional (HACHI-USER-OPS #20): true, a message a person wrote while a turn was at work says which turn (`during`: its request id), so every page draws it in the same place. Without it the answer is as before, so a page or iPhone build that parses strictly and never heard of it still reads it.";
export const HACHI_SESSIONS_ALL_DOC = `Optional (task #281): true, every session of a pup (up to ${MAX_HACHI_SESSIONS_PER_PUP}). Without it a pup's newest ${MAX_HACHI_SESSIONS_BEFORE} sessions by their last activity (what a list held before), so a page or iPhone build that parses strictly against the old length still reads it.`;
export const HACHI_SESSION_TITLE_MAX = 80;
/** What the owner wrote for a pup to follow, at most: limits.ts. */
export { PUP_INSTRUCTIONS_MAX } from "./limits.ts";

export const isHachiSessionID = (v: unknown): v is string => typeof v === "string" && HACHI_SESSION_ID_PATTERN.test(v);
export const hachiSessionID = string({ min: 12, max: 44, pattern: HACHI_SESSION_ID_PATTERN, format: "hachi-session-id" });
export const hachiSessionTitle = text({ min: 1, max: HACHI_SESSION_TITLE_MAX });
export const pupInstructions = text({ min: 0, max: PUP_INSTRUCTIONS_MAX });
/** update_pup's: an avatar, or the empty text (none: the pup's avatar is removed). */
export const avatarCodeOrNone = string({ min: 0, max: AVATAR_CODE_MAX, pattern: /^(?:[a-z0-9-]{0,24}\+[a-z0-9-]{0,24})?$/, format: "avatar-code-or-none" });

// Task #262 (2026-11-30, the "About this pup" dialog's Files tab): the owner looks at a pup's own folder on Hachi's
// computer (/data/agents/<pup>), read only, one folder per call (list_pup_files). Hachi's own parts of that folder (its
// state, its sessions' transcripts) and the hidden names below are never listed and never asked for.

/** The most entries one answer lists, where the computer stops reading a folder, and a path's and a name's lengths: limits.ts. */
export { MAX_PUP_FILES, MAX_PUP_FILES_SCAN, PUP_FILE_NAME_MAX_BYTES, PUP_FILE_PATH_MAX, PUP_FILE_PATH_PARTS_MAX } from "./limits.ts";
/** Task #471: the largest file get_pup_file reads, a chunk at a time (hachi-hub.ts HUB_LANE_FILE_MAX). */
export const MAX_PUP_FILE_BYTES = 16 * 1024 * 1024;
/** Task #471: the most bytes one get_pup_file answer carries, and the largest file put_pup_file writes (hachi-hub.ts HUB_CHUNK_BYTES). */
export const PUP_FILE_CHUNK_BYTES = 524_288;
/**
 * Hidden at the pup folder's root only: Hachi's own state and the sessions' transcripts. Hidden at every level, as is any
 * name starting with "." (Hachi's tools and caches, not the owner's files). The two lists: shapes.ts.
 */
export { PUP_FILES_HIDDEN_ANY, PUP_FILES_HIDDEN_ROOT } from "./shapes.ts";

/** A name list_pup_files never lists: `root` says the name is right in the pup's folder (not in a folder of it). The function: shapes-fn.ts. */
export { isPupFileHidden } from "./shapes-fn.ts";

const utf8 = new TextEncoder();
// Task #262 review: a name with a zero-width or direction-changing character (shapes.ts NAME_FORMAT_CHARS_RE) is never
// listed (the agent leaves such names out), so never in a path either.
function pupFilePathProblem(v: string): string | null {
  if (NAME_FORMAT_CHARS_RE.test(v)) return "must not have a zero-width or direction-changing character";
  if (v.startsWith("/")) return "must be relative to the pup's folder";
  const parts = v.split("/");
  if (parts.length > PUP_FILE_PATH_PARTS_MAX) return `must have at most ${PUP_FILE_PATH_PARTS_MAX} parts`;
  for (const [i, part] of parts.entries()) {
    if (part === "") return "must not have an empty part";
    // "." and ".." start with "." too: no part can climb out of the pup's folder or name the one it is in.
    if (isPupFileHidden(part, i === 0)) return "names a hidden part";
    if (utf8.encode(part).byteLength > PUP_FILE_NAME_MAX_BYTES) return `a part must be at most ${PUP_FILE_NAME_MAX_BYTES} bytes`;
  }
  return null;
}
/**
 * A path inside a pup's folder: "a/b/c". 1..1024 characters, 1..16 parts, each 1..255 UTF-8 bytes; no leading "/", no
 * empty part, no "." or "..", no NUL or control character (string refuses those), no zero-width or direction-changing
 * character (NAME_FORMAT_CHARS_RE), and no hidden name (isPupFileHidden:
 * the root's two only as the first part, since a folder of the pup's own may well be called "sessions").
 */
export const pupFilePath = refine(string({ min: 1, max: PUP_FILE_PATH_MAX, format: "pup-file-path" }), pupFilePathProblem);
/** One entry of a folder: a folder or a file (`size` in bytes, files only). Never a link or anything else. */
export const pupFileEntry = object({
  name: refine(string({ min: 1, max: PUP_FILE_NAME_MAX_BYTES }), (v) => (v.includes("/") ? "a name has no /" : NAME_FORMAT_CHARS_RE.test(v) ? "a name has no zero-width or direction-changing character" : null)),
  kind: enumOf(["folder", "file"] as const),
  size: optional(integer({ min: 0, max: Number.MAX_SAFE_INTEGER })),
  modifiedAt: isoDateTime(),
});
export type PupFileEntry = Infer<typeof pupFileEntry>;
/**
 * list_pup_files' answer. `computer`: awake (the list is read) or none (no computer, Hachi's agent is off, or, HAC-207, the
 * computer asleep: it is never woken); waking (the page asked again in a moment) is no longer sent, kept for older pages:
 * `items` is empty unless awake. `path`: the folder listed ("" is the pup's
 * folder itself). `items`: folders first, then files, each by name. `more`: the folder has more than MAX_PUP_FILES.
 */
export const pupFilesList = object({
  computer: enumOf(["awake", "waking", "none"] as const),
  path: string({ max: PUP_FILE_PATH_MAX }),
  items: array(pupFileEntry, { max: MAX_PUP_FILES }),
  more: boolean(),
});
export type PupFilesList = Infer<typeof pupFilesList>;

// Task #471 (2026-12-14): the Files tab opens, edits, makes and deletes the files of a pup's folder on the company's
// machine (get_pup_file, put_pup_file, delete_pup_file), and the pack tool reads a tuned pup's folder with them. A file
// goes a chunk (PUP_FILE_CHUNK_BYTES) at a time; a save is a whole file of at most one chunk, made only over the version
// it was edited from (`base`, the hash get_pup_file gave), or only where nothing is (no base).

const pupFileHash = string({ min: 64, max: 64, pattern: /^[0-9a-f]{64}$/, format: "sha256-hex" });
const pupFileBytes = integer({ min: 0, max: Number.MAX_SAFE_INTEGER });
/**
 * get_pup_file's answer: the whole file's `size` and `hash` (SHA-256 of its bytes, hex: a hash that changes between two
 * chunks says the file changed meanwhile), and the chunk from `offset`: `text` when it is the whole file (offset 0, no
 * more) and that file is UTF-8 text (no NUL, no character schema text() refuses), else `base64`; `more`: the file goes on
 * after it.
 */
export const pupFile = refine(
  object({ path: pupFilePath, size: pupFileBytes, hash: pupFileHash, offset: pupFileBytes, more: boolean(), text: optional(text({ max: PUP_FILE_CHUNK_BYTES })), base64: optional(base64({ max: Math.ceil(PUP_FILE_CHUNK_BYTES / 3) * 4 })) }),
  (f) => ((f.text === undefined) === (f.base64 === undefined) ? "text or base64, one of them" : f.text !== undefined && (f.offset !== 0 || f.more) ? "text is a whole file" : null),
);
export type PupFile = Infer<typeof pupFile>;
/** put_pup_file's answer: the saved file's size and hash (the next save's base). */
export const pupFileSaved = object({ path: pupFilePath, size: pupFileBytes, hash: pupFileHash });
export type PupFileSaved = Infer<typeof pupFileSaved>;

// Pup Tests, task #11: what a pup really gets on a run, for the owner's read-only look (get_pup_config,
// ops.hachi.im's Pup Tests tab). Made by the agent Worker from the run's own code (agent/src/pup-config.ts, which reads
// its limits where this file does: limits.ts).

/** The longest prompt, a tool's description, a skill file's text, and how many tools, skills and files of one skill: limits.ts. */
export { PUP_CONFIG_FILE_TEXT_MAX, PUP_CONFIG_PROMPT_MAX, PUP_CONFIG_SKILLS_MAX, PUP_CONFIG_SKILL_FILES_MAX, PUP_CONFIG_TOOLS_MAX, PUP_CONFIG_TOOL_TEXT_MAX } from "./limits.ts";
/** At most this many of the inbox's tools. */
export const PUP_CONFIG_CLOUD_TOOLS_MAX = 256;
/** A tool's name (the Worker's and the inbox's are snake_case). */
const pupConfigToolName = string({ min: 1, max: 64, pattern: /^[a-z][a-z0-9_]*$/, format: "tool-name" });
/**
 * get_pup_config's answer. `systemPrompt`: the whole system prompt of a chat turn of that pup, with its Memory as a turn
 * starting now reads it. `instructions`: what the owner wrote for the pup (also inside the prompt), when there is some.
 * `skills`: the built-in skills (`on`: not turned off or deleted by the owner; a run lists those on and installed on its
 * computer), each file with its text. `tools`: the agent Worker's own tools that turn is offered, by name and description.
 * `cloudTools`: the names of the inbox's tools that turn sees over MCP.
 */
export const pupConfig = object({
  systemPrompt: text({ min: 1, max: PUP_CONFIG_PROMPT_MAX }),
  instructions: optional(pupInstructions),
  skills: array(object({ id: skillIDShape, name: string({ min: 1, max: 120 }), description: text({ max: 1024 }), on: boolean(), files: array(object({ path: string({ min: 1, max: 200 }), text: text({ max: PUP_CONFIG_FILE_TEXT_MAX }) }), { max: PUP_CONFIG_SKILL_FILES_MAX }) }), { max: PUP_CONFIG_SKILLS_MAX }),
  tools: array(object({ name: pupConfigToolName, description: text({ max: PUP_CONFIG_TOOL_TEXT_MAX }) }), { max: PUP_CONFIG_TOOLS_MAX }),
  cloudTools: array(pupConfigToolName, { max: PUP_CONFIG_CLOUD_TOOLS_MAX }),
});
export type PupConfig = Infer<typeof pupConfig>;

/** Spread into the params of the chat's actions: which chat. Both absent: Main. */
export const hachiChatAt = { pup: optional(sessionOwnerID), session: optional(hachiSessionID) };
export const HACHI_CHAT_AT_DOCS = {
  pup: "Optional (HAC-102): the pup whose session this is, with session (HAC-207: \"main\", a session of Hachi's own). Both absent: Hachi Main's chat, as before. One without the other is refused.",
  session: "Optional (HAC-102): the session of that pup (hcs_), with pup. Both absent: Hachi Main's chat, as before.",
};

/**
 * Where a pup's session's work is (T-B2 stage 3b, a workspace whose machine runs Hachi only): done (someone, or Hachi
 * itself, marked it done and no turn runs), waiting (its running turn waits for a person's answer: hachi_turn state
 * "waiting"), else open. A new message in it opens it again.
 */
export const HACHI_SESSION_STATUSES = ["open", "waiting", "done"] as const;
export type HachiSessionStatus = (typeof HACHI_SESSION_STATUSES)[number];
/**
 * A pup's session as the owner's page lists it: whether a turn runs in it and whether Hachi wrote since the owner read it.
 * HAC-109 step 4: `unread` is the reader's own (hachiChatView); `last`, the person who wrote in it last, only to a client
 * that asked (`withPeople: true`) and only once a person wrote in it since HAC-109. T-B2 stage 3b, only where the
 * machine runs Hachi (absent elsewhere: the page shows neither): `status` (HACHI_SESSION_STATUSES), and `hidden` (true
 * only) once a person hid it (set_hachi_session_state); a hidden session is still listed, the page leaves it out. And
 * `main` (true only) on the pup's Main: its earliest session (by createdAt, then by its id), never done nor hidden (once
 * it is deleted the next earliest is the Main, open and shown).
 */
export const hachiSessionView = object({
  session: hachiSessionID,
  title: optional(hachiSessionTitle),
  createdAt: isoDateTime(),
  updatedAt: isoDateTime(),
  working: boolean(),
  unread: boolean(),
  last: optional(hachiChatPerson),
  status: optional(enumOf(HACHI_SESSION_STATUSES)),
  hidden: optional(literal(true)),
  main: optional(literal(true)),
});
export type HachiSessionView = Infer<typeof hachiSessionView>;
/**
 * A pup as the owner's page lists it. `instructions`: what the owner wrote for it, only when there are some. `avatar`: the
 * one the owner picked for it, only when there is one. `sessions`: its sessions, newest first, only from list_pups
 * {sessions: true}. Task #471: `template`, the Pup library's template it was made from (its id and the version copied),
 * only for a pup made from one.
 */
export const hachiPupView = object({
  pup: pupID,
  name: pupName,
  createdAt: isoDateTime(),
  instructions: optional(pupInstructions),
  avatar: optional(avatarCode),
  sessions: optional(array(hachiSessionView, { max: MAX_HACHI_SESSIONS_PER_PUP })),
  template: optional(pupTemplateRef),
});
export type HachiPupView = Infer<typeof hachiPupView>;

/**
 * The story chat of a chat's turns: Main's is HACHI_CHAT_STORY_CHAT, as before; a pup's session's is
 * `hachi:chat:<pup>:<session>`. Half a pair or a malformed label throws (never Main's by mistake).
 */
export function hachiStoryChat(pup?: string, session?: string): string {
  if (pup === undefined && session === undefined) return HACHI_CHAT_STORY_CHAT;
  if (!isSessionOwnerID(pup) || !isHachiSessionID(session)) throw new Error("hachiStoryChat: bad labels");
  return `${HACHI_CHAT_STORY_CHAT}:${pup}:${session}`;
}

/** A pup's session's story chat: its labels; anything else (Main's included) is null. */
export function parseHachiStoryChat(id: unknown): { pup: string; session: string } | null {
  if (typeof id !== "string" || !id.startsWith(`${HACHI_CHAT_STORY_CHAT}:`)) return null;
  const parts = id.slice(HACHI_CHAT_STORY_CHAT.length + 1).split(":");
  if (parts.length !== 2) return null;
  const [pup, session] = parts as [string, string];
  return isSessionOwnerID(pup) && isHachiSessionID(session) ? { pup, session } : null;
}

/** The story chat of any of Hachi's chats: Main's or a pup's session's. */
export const isHachiStoryChat = (id: unknown): id is string => id === HACHI_CHAT_STORY_CHAT || parseHachiStoryChat(id) !== null;
