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
import { array, boolean, enumOf, id, integer, isoDateTime, nullable, object, optional, refine, string, text, type Infer } from "./schema.ts";
import { isSkillID, skillEntry, skillIDShape } from "./skills.ts";
import { ASK_FILES_MAX, ASK_FILE_MAX_BYTES } from "./stories.ts";
import { mimeType } from "./model.ts";
import { MAX_UPLOAD_BYTES, fileName, uploadID } from "./uploads.ts";
import { AVATAR_CODE_MAX, avatarCode, isPupID, pupID, pupName } from "./pup-ref.ts";

/** The story chat of the turns (stories.ts requestStory.chatID): no chat of the inbox has this id. */
export const HACHI_CHAT_STORY_CHAT = "hachi:chat";
/** A turn's request id. */
export const hachiChatRequestID = string({ min: 12, max: 64, pattern: /^hch_[A-Za-z0-9_-]{8,60}$/, format: "hachi-chat-request-id" });
export const isHachiChatRequest = (id: unknown): id is string => typeof id === "string" && /^hch_[A-Za-z0-9_-]{8,60}$/.test(id);

/**
 * The most one message of the owner's says, and the most one answer of Hachi's says (task #275, 2026-12-01: they
 * were 4,000 and 6,000: a long text could not be pasted, and a long answer was refused and had to be written again
 * shorter).
 */
export const HACHI_CHAT_MESSAGE_MAX = 32_000;
export const HACHI_CHAT_ANSWER_MAX = 32_000;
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
/**
 * The most of an answer shown while it is written (the live frame hachi_writing, which a client from before parses
 * strictly too): the first part of a longer one; the whole answer comes with the chat when it is handed in.
 */
export const HACHI_CHAT_WRITING_MAX = 6000;
/** The most Hachi's summary of the earlier conversation says. */
export const HACHI_CHAT_SUMMARY_MAX = 3000;
/** The messages kept: the oldest go first. */
export const HACHI_CHAT_KEEP = 200;
/** The latest messages a turn reads in full (get_request); the ones before are its summary's. */
export const HACHI_CHAT_WINDOW = 30;
/** Messages that left the window and are not in the summary yet: read with it, at most this many (older ones are let go). */
export const HACHI_CHAT_FOLD_MAX = 30;
/** A turn's time: it ends as failed after this (a question gives it the wait a question gives any request). */
export const HACHI_CHAT_TURN_MS = 20 * 60_000;
/** Messages the owner may send a minute. */
export const HACHI_CHAT_SENDS_PER_MINUTE = 20;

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
 * and only where it was kept: a message from before HAC-109, or a line the room wrote itself (a routine's), has none, and
 * is then the workspace's Owner's.
 * `for` (HAC-109 step 5): on a message of Hachi's, the person whose words its turn answered (the newest writer among
 * them). Only in an answer to a client that asked (`withWho: true`), and only where it was kept (the newest
 * requests): an answer from before HAC-109, or to a line the room wrote itself, has none.
 */
export const hachiChatPerson = object({ id: id(64), name: nullable(string({ max: 200 })) });
export type HachiChatPerson = Infer<typeof hachiChatPerson>;
export const hachiChatMessage = object({
  id: string({ min: 4, max: 40, pattern: /^hcm_[A-Za-z0-9_-]+$/, format: "hachi-chat-message-id" }),
  from: enumOf(["owner", "hachi"] as const),
  text: text({ min: 0, max: Math.max(HACHI_CHAT_ANSWER_MAX, HACHI_CHAT_MESSAGE_MAX) }),
  at: isoDateTime(),
  requestId: optional(hachiChatRequestID),
  failed: optional(boolean()),
  skill: optional(skillIDShape),
  files: optional(array(hachiChatFile, { min: 1, max: HACHI_CHAT_FILES_MAX })),
  by: optional(hachiChatPerson),
  for: optional(hachiChatPerson),
});
export type HachiChatMessage = Infer<typeof hachiChatMessage>;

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
    "This is the owner's own chat with you (not a chat of their inbox): messages is the conversation so far, oldest first, and the owner's messages marked new are the ones to answer now (one may come after your last answer: they wrote it while you worked).",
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
      ? "Older messages left the conversation (fold): with your answer, give summary, your short summary of everything before messages (what was asked, decided and still open), updated with fold, in your own words."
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
export { AVATAR_CODE_MAX, AVATAR_CODE_PATTERN, AVATAR_WORD_MAX, PUP_ID_PATTERN, PUP_ID_RESERVED, PUP_NAME_MAX, avatarCode, isPupID, pupID, pupName, pupRef, type PupRef } from "./pup-ref.ts";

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
/** A session's id, minted by the cloud (hcs_). */
export const HACHI_SESSION_ID_PATTERN = /^hcs_[A-Za-z0-9_-]{8,40}$/;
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
export const HACHI_SESSIONS_ALL_DOC = `Optional (task #281): true, every session of a pup (up to ${MAX_HACHI_SESSIONS_PER_PUP}). Without it a pup's newest ${MAX_HACHI_SESSIONS_BEFORE} sessions by their last activity (what a list held before), so a page or iPhone build that parses strictly against the old length still reads it.`;
export const HACHI_SESSION_TITLE_MAX = 80;
/** What the owner wrote for a pup to follow (a whole procedure fits); none is the empty text. */
export const PUP_INSTRUCTIONS_MAX = 20_000;

export const isHachiSessionID = (v: unknown): v is string => typeof v === "string" && HACHI_SESSION_ID_PATTERN.test(v);
export const hachiSessionID = string({ min: 12, max: 44, pattern: HACHI_SESSION_ID_PATTERN, format: "hachi-session-id" });
export const hachiSessionTitle = text({ min: 1, max: HACHI_SESSION_TITLE_MAX });
export const pupInstructions = text({ min: 0, max: PUP_INSTRUCTIONS_MAX });
/** update_pup's: an avatar, or the empty text (none: the pup's avatar is removed). */
export const avatarCodeOrNone = string({ min: 0, max: AVATAR_CODE_MAX, pattern: /^(?:[a-z0-9-]{0,24}\+[a-z0-9-]{0,24})?$/, format: "avatar-code-or-none" });

// Task #262 (2026-11-30, the "About this pup" dialog's Files tab): the owner looks at a pup's own folder on Hachi's
// computer (/data/agents/<pup>), read only, one folder per call (list_pup_files). Hachi's own parts of that folder (its
// state, its sessions' transcripts) and the hidden names below are never listed and never asked for.

/** The most entries one answer lists (`more` says the folder has more). */
export const MAX_PUP_FILES = 500;
/** The computer stops reading a folder here (a huge folder costs no more than this). */
export const MAX_PUP_FILES_SCAN = 5000;
/** get_pup_file's cap, for the NEXT build (task #262 cuts open and download): not used yet. */
export const MAX_PUP_FILE_BYTES = 1024 * 1024;
/** Hidden at the pup folder's root only: Hachi's own state and the sessions' transcripts. */
export const PUP_FILES_HIDDEN_ROOT = [".hachi", "sessions"] as const;
/** Hidden at every level, as is any name starting with "." (Hachi's tools and caches, not the owner's files). */
export const PUP_FILES_HIDDEN_ANY = ["node_modules"] as const;
export const PUP_FILE_PATH_MAX = 1024;
export const PUP_FILE_PATH_PARTS_MAX = 16;
/** A name's limit in UTF-8 bytes, as Linux's. */
export const PUP_FILE_NAME_MAX_BYTES = 255;

/** A name list_pup_files never lists: `root` says the name is right in the pup's folder (not in a folder of it). */
export function isPupFileHidden(name: string, root: boolean): boolean {
  return name.startsWith(".") || (PUP_FILES_HIDDEN_ANY as readonly string[]).includes(name) || (root && (PUP_FILES_HIDDEN_ROOT as readonly string[]).includes(name));
}

const utf8 = new TextEncoder();
/**
 * Task #262 review: the zero-width and direction-changing characters the ids refuse too (schema.ts ID_RE): a name with one
 * could show as another ("invoice\u202Efdp.exe" as "invoiceexe.pdf"). Never listed (the agent leaves such names out), so
 * never in a path either.
 */
const PUP_FILE_FORMAT = /[\u200b-\u200f\u2028-\u202e\u2060-\u206f\ufeff]/;
function pupFilePathProblem(v: string): string | null {
  if (PUP_FILE_FORMAT.test(v)) return "must not have a zero-width or direction-changing character";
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
 * character (PUP_FILE_FORMAT), and no hidden name (isPupFileHidden:
 * the root's two only as the first part, since a folder of the pup's own may well be called "sessions").
 */
export const pupFilePath = refine(string({ min: 1, max: PUP_FILE_PATH_MAX, format: "pup-file-path" }), pupFilePathProblem);
/** One entry of a folder: a folder or a file (`size` in bytes, files only). Never a link or anything else. */
export const pupFileEntry = object({
  name: refine(string({ min: 1, max: PUP_FILE_NAME_MAX_BYTES }), (v) => (v.includes("/") ? "a name has no /" : PUP_FILE_FORMAT.test(v) ? "a name has no zero-width or direction-changing character" : null)),
  kind: enumOf(["folder", "file"] as const),
  size: optional(integer({ min: 0, max: Number.MAX_SAFE_INTEGER })),
  modifiedAt: isoDateTime(),
});
export type PupFileEntry = Infer<typeof pupFileEntry>;
/**
 * list_pup_files' answer. `computer`: awake (the list is read), waking (it was asleep: the page asks again in a moment) or
 * none (no computer, or Hachi's agent is off): `items` is empty unless awake. `path`: the folder listed ("" is the pup's
 * folder itself). `items`: folders first, then files, each by name. `more`: the folder has more than MAX_PUP_FILES.
 */
export const pupFilesList = object({
  computer: enumOf(["awake", "waking", "none"] as const),
  path: string({ max: PUP_FILE_PATH_MAX }),
  items: array(pupFileEntry, { max: MAX_PUP_FILES }),
  more: boolean(),
});
export type PupFilesList = Infer<typeof pupFilesList>;

// Pup Tests, task #11: what a pup really gets on a run, for the owner's read-only look (get_pup_config,
// ops.hachi.im's Pup Tests tab). Made by the agent Worker from the run's own code (agent/src/pup-config.ts, whose limits
// are these: a test there reads them here).

/** The longest system prompt answered (a pup's prompt with a full Memory and the longest instructions is far less). */
export const PUP_CONFIG_PROMPT_MAX = 100_000;
/** A tool's description, cut to this. */
export const PUP_CONFIG_TOOL_TEXT_MAX = 8_000;
/** A skill file's text, cut to this (a built-in skill's files are at most 64 KiB). */
export const PUP_CONFIG_FILE_TEXT_MAX = 65_536;
/** At most this many tools (the Worker's, and the inbox's), skills, and files of one skill. */
export const PUP_CONFIG_TOOLS_MAX = 64;
export const PUP_CONFIG_CLOUD_TOOLS_MAX = 256;
export const PUP_CONFIG_SKILLS_MAX = 64;
export const PUP_CONFIG_SKILL_FILES_MAX = 64;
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
export const hachiChatAt = { pup: optional(pupID), session: optional(hachiSessionID) };
export const HACHI_CHAT_AT_DOCS = {
  pup: "Optional (HAC-102): the pup whose session this is, with session. Both absent: Hachi Main's chat, as before. One without the other is refused.",
  session: "Optional (HAC-102): the session of that pup (hcs_), with pup. Both absent: Hachi Main's chat, as before.",
};

/**
 * A pup's session as the owner's page lists it: whether a turn runs in it and whether Hachi wrote since the owner read it.
 * HAC-109 step 4: `unread` is the reader's own (hachiChatView); `last`, the person who wrote in it last, only to a client
 * that asked (`withPeople: true`) and only once a person wrote in it since HAC-109.
 */
export const hachiSessionView = object({
  session: hachiSessionID,
  title: optional(hachiSessionTitle),
  createdAt: isoDateTime(),
  updatedAt: isoDateTime(),
  working: boolean(),
  unread: boolean(),
  last: optional(hachiChatPerson),
});
export type HachiSessionView = Infer<typeof hachiSessionView>;
/**
 * A pup as the owner's page lists it. `instructions`: what the owner wrote for it, only when there are some. `avatar`: the
 * one the owner picked for it, only when there is one. `sessions`: its sessions, newest first, only from list_pups
 * {sessions: true}.
 */
export const hachiPupView = object({
  pup: pupID,
  name: pupName,
  createdAt: isoDateTime(),
  instructions: optional(pupInstructions),
  avatar: optional(avatarCode),
  sessions: optional(array(hachiSessionView, { max: MAX_HACHI_SESSIONS_PER_PUP })),
});
export type HachiPupView = Infer<typeof hachiPupView>;

/**
 * The story chat of a chat's turns: Main's is HACHI_CHAT_STORY_CHAT, as before; a pup's session's is
 * `hachi:chat:<pup>:<session>`. Half a pair or a malformed label throws (never Main's by mistake).
 */
export function hachiStoryChat(pup?: string, session?: string): string {
  if (pup === undefined && session === undefined) return HACHI_CHAT_STORY_CHAT;
  if (!isPupID(pup) || !isHachiSessionID(session)) throw new Error("hachiStoryChat: bad labels");
  return `${HACHI_CHAT_STORY_CHAT}:${pup}:${session}`;
}

/** A pup's session's story chat: its labels; anything else (Main's included) is null. */
export function parseHachiStoryChat(id: unknown): { pup: string; session: string } | null {
  if (typeof id !== "string" || !id.startsWith(`${HACHI_CHAT_STORY_CHAT}:`)) return null;
  const parts = id.slice(HACHI_CHAT_STORY_CHAT.length + 1).split(":");
  if (parts.length !== 2) return null;
  const [pup, session] = parts as [string, string];
  return isPupID(pup) && isHachiSessionID(session) ? { pup, session } : null;
}

/** The story chat of any of Hachi's chats: Main's or a pup's session's. */
export const isHachiStoryChat = (id: unknown): id is string => id === HACHI_CHAT_STORY_CHAT || parseHachiStoryChat(id) !== null;
