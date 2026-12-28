// A request's story (2026-11-15: an agent should be able to ask the owner a question, and the chat should show
// more of what the agent is doing): what happened to one thing the owner asked of an agent, in order. An ask, a draft
// request and a delegated task are one story when they are one ask (asks.ts: drq_X and dlg_X share X, the story's key).
//
// Its events:
// - note: a progress report (report_task's status and note). The request's own shapes (delegations.ts `work`) keep only
//   the latest; the story keeps them in order.
// - question: the agent asks the owner something (the MCP tool ask_owner): words, and how to answer them: a reply box
//   (`reply`), a few choices (`choices`), or both, as the agent chose. One open question per request; a new one takes
//   the place of an open one.
// - answer: what the owner said (the owner's action answer_agent): their own words, or one of the choices.
// The agent stops after it asks and is woken again with the same request id when the owner answers; get_request then
// carries the questions and their answers. Nothing here goes to any chat.
// And the agent's own answer for the owner (task #50): `answer`, apart from the events, shown on the chat's card until
// the owner clears it.
//
// The story is kept in the owner's room in the cloud, sealed (as approvals are), and goes with the request. It is read
// with list_request_stories and told of with the /live message `story` (read it again): the request's own shapes
// (draftMeta, delegationMeta) gain nothing, so pages and apps from before this still read them.
import { array, boolean, enumOf, id, integer, isoDateTime, nullable, object, optional, string, text, type Infer } from "./schema.ts";
import { AGENT_REQUEST_ID_MAX, AGENT_REQUEST_ID_MIN, CARD_QUESTION_ID_MIN, FEEDBACK_DRAFTS_MAX, FEEDBACK_MAX_MESSAGE_CHARS, PLAN_ITEMS_MAX, PUP_DRAFTS_MAX, PUP_INSTRUCTIONS_MAX, PLAN_ITEM_TEXT_MAX, QUESTION_ID_MAX, QUESTION_ID_MIN, STEP_DETAIL_MAX } from "./limits.ts";
import { HANDOFF_QUESTION_ID_RE, HANDOFF_QUESTION_PREFIX, PLAN_STATES, QUESTION_ID_RE, SIGN_IN_QUESTION_ID_RE, SIGN_IN_QUESTION_PREFIX } from "./shapes.ts";
import { isAgentRequestID } from "./shapes-fn.ts";
import { chatID } from "./model.ts";
import { DELEGATION_WORK_STATES } from "./delegations.ts";
import { RAFT_EVENT_SUMMARY_MAX, draftRequestID, ownerLabelForEvent } from "./drafts.ts";
import { avatarCode, pupID, pupName, pupRef } from "./pup-ref.ts";
import { DS_MAX_DOCS, DS_STATUSES, dsDraftID } from "./docusign.ts";
import { SKILL_EDIT_CHANGES_MAX, SKILL_NAME_MAX, skillEditChange, skillEditWhy } from "./custom-skills.ts";
import { skillIDShape } from "./skills.ts";
import { HUB_STEP_DETAIL_MAX, HUB_STEP_KINDS } from "./hachi-hub.ts";

/** The most a question says. */
export const QUESTION_MAX_LENGTH = 500;
/** The most one choice says, and how many there may be (2 at least: one choice is no question). */
export const QUESTION_CHOICE_MAX_LENGTH = 60;
export const QUESTION_CHOICES_MAX = 4;
/** The most the owner's answer says. */
export const ANSWER_MAX_LENGTH = 2000;
/** The events a story keeps: the oldest notes go first when there are more (never a question still open). */
export const STORY_EVENTS_MAX = 20;
/** How long a request waits for the owner's answer before it ends as any request left alone does. */
export const QUESTION_WAIT_MS = 24 * 3600_000;

export const STORY_EVENT_KINDS = ["note", "question", "answer"] as const;
export type StoryEventKind = (typeof STORY_EVENT_KINDS)[number];

/** The most an agent's answer for the owner says (task #50). */
export const AGENT_ANSWER_MAX_LENGTH = 1000;
export const agentAnswerText = text({ min: 1, max: AGENT_ANSWER_MAX_LENGTH });
/**
 * The agent's answer for the owner (task #50, 2026-11-18): what it found or thinks, for the owner only and never
 * sendable (what the other side should get is a reply, a draft). Handed in with submit_draft / submit_result `answer`,
 * with a reply draft or alone. One per story: a later one takes its place. `seen`: the owner cleared it
 * (clear_agent_answer), and the chat no longer shows it.
 */
/**
 * `by`: the agent that answered (its id and name then), for the chat's card. `pup` (task #277): the pup of Hachi's that
 * answered (a pup's turn asked with ask_agent `pup` that ended without a draft), its name and avatar then; the card names
 * it instead of `by.name`. Absent: the agent itself (Hachi Main for Hachi), as before.
 */
export const agentAnswer = object({ text: agentAnswerText, at: isoDateTime(), by: object({ id: string({ min: 1, max: 128 }), name: nullable(string({ min: 0, max: 200 })) }), seen: optional(boolean()), pup: optional(pupRef) });
export type AgentAnswer = Infer<typeof agentAnswer>;

/**
 * A request a story is of, as the owner's page names it (answer_agent, clear_agent_answer, hachi_sign_in): an ask's or a
 * draft request's (drq_), a delegation's (dlg_), or a turn of the owner's own chat with Hachi (hch_, task #98).
 */
export const storyRequestID = string({ min: AGENT_REQUEST_ID_MIN, max: AGENT_REQUEST_ID_MAX, pattern: /^(?:drq|dlg|hch)_[A-Za-z0-9_-]+$/, format: "story-request-id" });
/** A story's key: the request id without its drq_ or dlg_ (one ask's draft and task share it). */
export const storyKey = string({ min: 4, max: 60, pattern: /^[A-Za-z0-9_-]+$/, format: "story-key" });
/** The key of the story a request is in. */
export function storyKeyOf(requestId: string): string {
  return requestId.slice(4);
}

/** A question's id: its pattern, shapes.ts; its length, limits.ts. */
export const questionID = string({ min: QUESTION_ID_MIN, max: QUESTION_ID_MAX, pattern: QUESTION_ID_RE, format: "question-id" });
/**
 * Task #80 (2026-11-21): Hachi's own agent asks the owner to sign in to a site, a question of its own kind: its id
 * starts with this. An app that knows it shows the sign-in card (hidden fields, typed into Hachi's computer, never seen by
 * Hachi) in place of the question; an app from before shows the question's words and its two choices. The word: shapes.ts.
 */
export { SIGN_IN_QUESTION_PREFIX } from "./shapes.ts";
export function isSignInQuestion(id: string | undefined | null): boolean {
  return typeof id === "string" && id.startsWith(SIGN_IN_QUESTION_PREFIX) && id.length > SIGN_IN_QUESTION_PREFIX.length;
}
/** Tested outside a schema (the cloud's routes, the agent Worker): shapes-fn.ts isSignInQuestionID. */
export const signInQuestionID = string({ min: CARD_QUESTION_ID_MIN, max: QUESTION_ID_MAX, pattern: SIGN_IN_QUESTION_ID_RE, format: "question-id" });
/**
 * Task #368 (Browser Handoff, 2026-12-06): Hachi's own agent hands its live browser to the owner for one step (a
 * picture code, a code sent to their phone, a payment), with one sentence for them: a question of its own kind, whose id
 * starts with this. An app that knows it shows the hand-off card (the live browser in a window, Skip and Done) in place
 * of the question; an app from before shows the sentence and its two choices (HANDOFF_CHOICES). The word: shapes.ts.
 */
export { HANDOFF_QUESTION_PREFIX } from "./shapes.ts";
export function isHandoffQuestion(id: string | undefined | null): boolean {
  return typeof id === "string" && id.startsWith(HANDOFF_QUESTION_PREFIX) && id.length > HANDOFF_QUESTION_PREFIX.length;
}
/** Tested outside a schema (the cloud's routes, the agent Worker): shapes-fn.ts isHandoffQuestionID. */
export const handoffQuestionID = string({ min: CARD_QUESTION_ID_MIN, max: QUESTION_ID_MAX, pattern: HANDOFF_QUESTION_ID_RE, format: "question-id" });
export const questionText = text({ min: 1, max: QUESTION_MAX_LENGTH });
export const questionChoice = string({ min: 1, max: QUESTION_CHOICE_MAX_LENGTH });
export const questionChoices = array(questionChoice, { min: 2, max: QUESTION_CHOICES_MAX });
export const answerText = text({ min: 1, max: ANSWER_MAX_LENGTH });

/**
 * Task #274 (2026-12-01): one ask with several small questions, its parts, each answered by itself and all sent
 * together. An agent that packed five decisions into one paragraph left the owner to read, remember and type five answers.
 * A part: its own words, and how to answer it: a few choices (the first one is the agent's suggestion), and always the
 * owner's own words too (the chosen design of the card: every part has "Other…"), so the agent does not say `reply` for a
 * part; a part as kept says it (true), for a page to read.
 */
export const QUESTION_PARTS_MAX = 6;
/** A step's detail, at most: limits.ts (Hachi's agent Worker cuts to the same number, agent/src/steps.ts). */
export { STEP_DETAIL_MAX } from "./limits.ts";
export const QUESTION_PART_MAX_LENGTH = 200;
/** The most the owner's answer to one part says: QUESTION_PARTS_MAX of them, as numbered lines, fit in one answer (ANSWER_MAX_LENGTH). */
export const ANSWER_PART_MAX_LENGTH = 300;
export const questionPartText = text({ min: 1, max: QUESTION_PART_MAX_LENGTH });
/** A part as the agent asks it (ask_owner `questions`). */
export const questionPartAsk = object({ question: questionPartText, choices: optional(questionChoices) });
/** A part as the story keeps it and a page reads it: `reply` always said. */
export const questionPart = object({ question: questionPartText, choices: optional(questionChoices), reply: boolean() });
export type QuestionPart = Infer<typeof questionPart>;
export const answerPartText = text({ min: 1, max: ANSWER_PART_MAX_LENGTH });

/**
 * One event. note: `text` is the agent's note, `state` its status then. question: `text` is the question, `questionId`
 * its id, `choices` and `reply` how it may be answered (neither said: a reply box), `open` true while it waits for the
 * owner. answer: `text` is what the owner said, `questionId` the question it answers.
 * Task #274: a question with parts has `parts` (`text` is then the line above them, and it has no `choices`), and its
 * answer `answers`, one for each part in their order (`text` is then those as numbered lines). Only a page that asks
 * reads them (list_request_stories {parts: true}); any other reads one plain question (plainEvents).
 * Task #561: a note with `reply` true is the one the agent gave with its reply draft (submit_draft `note`): the note a page
 * shows with that draft. The cloud's own lines ("Read this chat") have no `state` either, and never say it.
 */
export const storyEvent = object({
  kind: enumOf(STORY_EVENT_KINDS),
  at: isoDateTime(),
  text: text({ min: 1, max: ANSWER_MAX_LENGTH }),
  state: optional(enumOf(DELEGATION_WORK_STATES)),
  questionId: optional(questionID),
  choices: optional(questionChoices),
  reply: optional(boolean()),
  open: optional(boolean()),
  parts: optional(array(questionPart, { min: 2, max: QUESTION_PARTS_MAX })),
  answers: optional(array(answerPartText, { min: 2, max: QUESTION_PARTS_MAX })),
  /**
   * Task:#11 (2026-12-07: "show more of the tool calls, live"): a step of Hachi's own agent, what it
   * was about in a few words (the site of a page it read, the words it searched, the file it read). Only on a step's line
   * (a note the cloud wrote), and only for a page that asks (list_request_stories {details: true}).
   */
  detail: optional(text({ min: 1, max: STEP_DETAIL_MAX })),
});
export type StoryEvent = Infer<typeof storyEvent>;
/** The events as a page from before the details reads them: no `detail`. */
export function plainDetails(events: readonly StoryEvent[]): StoryEvent[] {
  return events.map((e) => {
    if (e.detail === undefined) return e;
    const { detail: _detail, ...rest } = e;
    return rest;
  });
}

/** A request's story as the owner's page reads it: its key, the chat, and its events, oldest first. */
/**
 * The Raft agent event that says the owner answered its question (a Raft agent asked with the HACHI app's ask_owner):
 * who answered and the request id, never the question, the answer or anything of the chat, and how to go on (the agent
 * sees this line, not the payload).
 */
export function answerEventSummary(ownerName: string | null, requestId: string): string {
  if (!isAgentRequestID(requestId, ["drq", "dlg"])) throw new Error("invalid request id");
  // Task #295 (HAC-91): the request id first (Raft's inbox list shows about 80 characters).
  const s = `HACHI ${requestId}: ${ownerLabelForEvent(ownerName)} answered your question. Use the HACHI app: get_answer with this request id, then go on with the request from where you stopped.`;
  return s.slice(0, RAFT_EVENT_SUMMARY_MAX);
}

/**
 * Files the owner attaches to an ask as context for its agent (ask_agent `files`; 2026-11-15): at most this
 * many, each an upload of the owner's (uploads.ts: the bytes, the name and the size stay on the owner's computer; the
 * cloud keeps the ids with the request, sealed). Only the asked agent reads them, one at a time (the MCP tool
 * get_request_file), while its request runs and the computer still has the upload (UPLOAD_TTL_MS after it was made),
 * and only a file of at most ASK_FILE_MAX_BYTES: it goes to the agent whole, in one answer (a phone's photo fits).
 */
export const ASK_FILES_MAX = 3;
export const ASK_FILE_MAX_BYTES = 4 * 1024 * 1024;
/**
 * The plan of a request (task #202): a plain checklist Hachi's own agent shows the owner in their chat with it, as Claude
 * Code's TodoWrite and Codex's update_plan do. The agent sends the whole list each time (its tool update_plan), and the
 * new list takes the place of the old one: no history and no links between items, so the page only draws the latest.
 * `at`: when the cloud took the list. The cloud keeps it on the story, sealed with it, and leaves it as it was when the
 * run ends, so the page still shows the last state. Its items at most, and the characters of one item's text: limits.ts.
 */
export { PLAN_ITEMS_MAX, PLAN_ITEM_TEXT_MAX } from "./limits.ts";
/** An item's states: shapes.ts. */
export { PLAN_STATES } from "./shapes.ts";
export const planItem = object({ text: text({ min: 1, max: PLAN_ITEM_TEXT_MAX }), state: enumOf(PLAN_STATES) });
export type PlanItem = Infer<typeof planItem>;
export const storyPlan = object({ items: array(planItem, { min: 1, max: PLAN_ITEMS_MAX }), at: isoDateTime() });
export type StoryPlan = Infer<typeof storyPlan>;

/**
 * HAC-207 PR-9: task #272's memory asks (a change the agent Worker's remember / forget asked to make to the legacy memory,
 * allowed or refused by the owner: answer_memory_ask) are gone with that memory. A story stored with them (`memory`) still
 * reads: the cloud leaves them out of every story it sends, and no page draws them.
 */

/**
 * A reply draft a turn of the owner's chat with Hachi made in a chat of the inbox (task #276, 2026-12-01: the draft
 * shows as a card under the turn's answer, in the Hachi chat itself). The turn's `draft_reply` writes it: `requestId` is
 * the draft's own (drq_, as in list_drafts and the draft actions), `chatID` the inbox chat it is for. One entry a chat:
 * a later draft of the same turn for the same chat takes the earlier one's place. `status`: the draft as it is when the
 * story is read: still there for the owner (drafted), sent by them (sent), or let go some way (discarded: discarded,
 * replaced, out of time). Absent when the room no longer keeps the draft (it keeps one about a week). `at` (task #290,
 * 2026-12-01: the cards under an answer are in the order they were made): when the turn made it; only to a page that
 * asks (list_request_stories {times: true}), and absent on one made before the room kept it.
 */
export const STORY_DRAFTS_MAX = 8;
export const STORY_DRAFT_STATES = ["drafted", "sent", "discarded"] as const;
export type StoryDraftState = (typeof STORY_DRAFT_STATES)[number];
export const storyDraft = object({ requestId: draftRequestID, chatID, status: optional(enumOf(STORY_DRAFT_STATES)), at: optional(isoDateTime()) });
export type StoryDraft = Infer<typeof storyDraft>;

/**
 * A DocuSign draft a turn of the owner's chat with Hachi made (task #284, 2026-12-01: the draft shows as a card
 * under the turn's answer, in the Hachi chat itself). The turn's docusign_create_draft writes it, sealed with the story:
 * `draftId` (dsd_, as in docusign_get_status and /api/docusign/open), `title` (the subject Hachi gave it), `documents`
 * (how many files) and `signers` as Hachi made them (the owner may change them in DocuSign before Send: the live read,
 * get_docusign_draft, says who they are then). `status` and `statusAt`: the draft as the room keeps it when the story is
 * read (no call to DocuSign); absent once the room no longer has the draft (DocuSign disconnected, or the draft was
 * never made there). A signer's `signedAt` comes only from the live read. `at` (task #290): when the turn made it, as a
 * reply draft's (storyDraft).
 */
export const STORY_DOCUSIGN_MAX = 4;
export const storyDocusignSigner = object({ name: string({ min: 1, max: 100 }), order: integer({ min: 1, max: 100 }), signedAt: optional(isoDateTime()) });
export type StoryDocusignSigner = Infer<typeof storyDocusignSigner>;
export const storyDocusign = object({
  draftId: dsDraftID,
  title: string({ min: 1, max: 100 }),
  documents: integer({ min: 1, max: DS_MAX_DOCS }),
  signers: array(storyDocusignSigner, { min: 1, max: 20 }),
  status: optional(enumOf(DS_STATUSES)),
  statusAt: optional(isoDateTime()),
  at: optional(isoDateTime()),
});
export type StoryDocusign = Infer<typeof storyDocusign>;
/**
 * get_docusign_draft's answer (task #284): the draft read live from DocuSign. `signers` as DocuSign has them now, in
 * signing order, each with `signedAt` once they signed; absent when DocuSign was read a moment ago (the page keeps the
 * ones it has). `sentAt`: when the owner pressed Send there.
 */
export const docusignDraftView = object({
  draftId: dsDraftID,
  status: enumOf(DS_STATUSES),
  statusAt: isoDateTime(),
  sentAt: optional(isoDateTime()),
  signers: optional(array(storyDocusignSigner, { min: 1, max: 20 })),
});
export type DocusignDraftView = Infer<typeof docusignDraftView>;

/**
 * Task #307 (2026-12-02): an edit Hachi Main or a pup proposes to a skill (propose_skill_edit) needs the owner's
 * yes: the turn asks a normal question (its id SKILL_EDIT_QUESTION_PREFIX + 16
 * characters, its choices SKILL_EDIT_CHOICES, answered with answer_agent as any question; its words a plain line the
 * cloud makes, so an app from before shows a plain question card with the two choices), and its story carries
 * `skillEdits` (only to a page that asks: list_request_stories {skillEdits: true}), one entry for each proposal, newest
 * last, at most SKILL_EDITS_MAX (the oldest goes):
 * - `skill`, `name`: the skill (u-: one of the owner's own, for every agent; p-: the chat's pup's own) and its name then;
 *   `scope` says which (global, pup);
 * - `changes`: exactly what would change (custom-skills.ts skillEditChange: in `path`, `from` becomes `to`; an empty
 *   `from` makes a new file), and `why`, the agent's one line;
 * - `state`: asked (waiting; once its question is no longer open, never answered), applied (the owner said yes and the
 *   new version is the skill's now: it comes with the agent's next wake), declined (the owner said no: nothing changed),
 *   stale (the owner said yes but the skill had changed or gone since: nothing changed).
 */
export const SKILL_EDIT_QUESTION_PREFIX = "qst_ske_";
export function isSkillEditQuestion(id: string | undefined | null): boolean {
  return typeof id === "string" && id.startsWith(SKILL_EDIT_QUESTION_PREFIX) && id.length > SKILL_EDIT_QUESTION_PREFIX.length;
}
/** The question's two choices, in order: the yes, then the no (the cloud's words; a page answers with them as they are). */
export const SKILL_EDIT_CHOICES = ["Apply the change", "Not now"] as const;
export const SKILL_EDITS_MAX = 2;
/** Task #471: "pup" (an edit of a pup's own skill, which are gone) stays readable on a story from before; no new edit has it. */
export const SKILL_EDIT_SCOPES = ["global", "pup"] as const;
export type SkillEditScope = (typeof SKILL_EDIT_SCOPES)[number];
export const SKILL_EDIT_STATES = ["asked", "applied", "declined", "stale"] as const;
export type SkillEditState = (typeof SKILL_EDIT_STATES)[number];
export const storySkillEdit = object({
  questionId: questionID,
  /** The skill's id: its shape (skills.ts skillIDShape), so a story of an edit from before task #471 (a pup's own skill, p-...) still reads. */
  skill: skillIDShape,
  name: string({ min: 1, max: SKILL_NAME_MAX }),
  scope: enumOf(SKILL_EDIT_SCOPES),
  changes: array(skillEditChange, { min: 1, max: SKILL_EDIT_CHANGES_MAX }),
  why: optional(skillEditWhy),
  state: enumOf(SKILL_EDIT_STATES),
  at: isoDateTime(),
});
export type StorySkillEdit = Infer<typeof storySkillEdit>;

/**
 * Task:#8 (2026-12-19): feedback to Hachi's team that Hachi Main or a pup drafted for the owner
 * (draft_feedback, a hub turn's tool), when the owner wants to send some. The turn asks a question as the skill edit's
 * card does (its id FEEDBACK_QUESTION_PREFIX + 16 characters, its choices FEEDBACK_CHOICES, its words
 * feedbackQuestionText: an app from before shows a plain question with the two choices), and its story carries
 * `feedback` (only to a page that asks: list_request_stories {feedback: true}), one entry for each draft, newest last,
 * at most FEEDBACK_DRAFTS_MAX (the cloud makes no more in one turn):
 * - `kind`: problem or idea (the feedback form's Bug or Idea: Hands' FeedbackKind bug or feedback); `message`: the
 *   agent's draft, its first line a short title (Hands takes a ticket's title from it).
 * What came of it is its question's answer in the story's events, as for any card: open (it waits), the first choice
 * (the owner sent it from the feedback form), anything else (Not now, withdrawn, out of time).
 * Nothing is sent from the card: its button opens the page's own feedback form with the draft in it, and the owner sends
 * it there, in their own name (/api/feedback). Neither of its answers is a line in the chat or starts a turn, and the
 * agent is never told what came of it. Each draft is a card of its own (several problems, several cards).
 */
export const FEEDBACK_QUESTION_PREFIX = "qst_fb_";
export function isFeedbackQuestion(id: string | undefined | null): boolean {
  return typeof id === "string" && id.startsWith(FEEDBACK_QUESTION_PREFIX) && id.length > FEEDBACK_QUESTION_PREFIX.length;
}
/**
 * The question's two choices, in order: sent (the page answers it once the feedback form sent it), then Not now. The first
 * says it went, not "Send": an app from before shows these as the plain question's buttons, and nothing is sent from them.
 */
export const FEEDBACK_CHOICES = ["I sent it", "Not now"] as const;
export const FEEDBACK_DRAFT_KINDS = ["problem", "idea"] as const;
export type FeedbackDraftKind = (typeof FEEDBACK_DRAFT_KINDS)[number];
/** The question's words (the cloud's, in English): what an app from before shows, and the agent's <open-cards> block. */
export function feedbackQuestionText(kind: FeedbackDraftKind): string {
  return `Hachi drafted ${kind === "problem" ? "a problem report" : "an idea"} for Hachi's team. Open this chat in Hachi on the web to read it and send it.`;
}
export const storyFeedbackDraft = object({
  questionId: questionID,
  kind: enumOf(FEEDBACK_DRAFT_KINDS),
  message: text({ min: 1, max: FEEDBACK_MAX_MESSAGE_CHARS }),
  at: isoDateTime(),
});
export type StoryFeedbackDraft = Infer<typeof storyFeedbackDraft>;

/**
 *:#27 (2026-12-19): a new pup that Hachi drafted in chat (draft_pup, a hub turn's tool of Hachi's
 * own, never a pup's), for the person to review and create. The turn asks a question as the feedback card does (its id
 * PUP_DRAFT_QUESTION_PREFIX + 16 characters, its choices PUP_DRAFT_CHOICES, its words pupDraftQuestionText: an app from
 * before shows a plain question with the two choices), and its story carries `pupDrafts` (only to a page that asks:
 * list_request_stories {pupDrafts: true}), one entry for each draft, newest last:
 * - `name`, `instructions` (absent: none), `avatar` (absent: the page picks one);
 * - `pup`: the pup's id once it was created from this card (create_pup {card}), absent before.
 * Only create_pup {card} creates it (the person's own call, from the web card): answering the first choice is refused
 * and the card stays open (an app from before cannot create it); the second choice or the person's own words close it
 * with a line in the chat, as for any card, and so does the creation (`Created pup "<name>"`): Hachi is told each time.
 */
export const PUP_DRAFT_QUESTION_PREFIX = "qst_pd_";
export function isPupDraftQuestion(id: string | undefined | null): boolean {
  return typeof id === "string" && id.startsWith(PUP_DRAFT_QUESTION_PREFIX) && id.length > PUP_DRAFT_QUESTION_PREFIX.length;
}
/**
 * The question's two choices, in order: create it on the web (refused as an answer: only the web card's Create makes the
 * pup), then Not now.
 */
export const PUP_DRAFT_CHOICES = ["Create it on the web", "Not now"] as const;
/** The question's words (the cloud's, in English): what an app from before shows, and the agent's <open-cards> block. */
export function pupDraftQuestionText(name: string): string {
  return `New pup: ${name}`;
}
/** create_pup {card}'s answer to the card (the line Hachi reads): the pup's name as it was created. */
export function pupDraftCreatedAnswer(name: string): string {
  return `Created pup "${name}"`;
}
export const storyPupDraft = object({
  questionId: questionID,
  name: pupName,
  instructions: optional(text({ min: 1, max: PUP_INSTRUCTIONS_MAX })),
  avatar: optional(avatarCode),
  at: isoDateTime(),
  pup: optional(pupID),
});
export type StoryPupDraft = Infer<typeof storyPupDraft>;

/**
 * HACHI-USER-OPS #20: the steps a turn on the company's machine took, as the live hachi_step frames told them (hachi-hub.ts
 * hachiStepLiveFields, the same words), kept so a page opened later draws what a page open all along drew. `at`: when the
 * step began. At most STORY_STEPS_MAX, the newest.
 */
export const STORY_STEPS_MAX = 200;
export const storyStep = object({
  stepId: id(128),
  kind: enumOf(HUB_STEP_KINDS),
  tool: string({ min: 1, max: 64 }),
  state: enumOf(["live", "done", "failed"] as const),
  detail: optional(text({ max: HUB_STEP_DETAIL_MAX })),
  at: isoDateTime(),
});
export type StoryStep = Infer<typeof storyStep>;
/** A step told once more into the steps kept: its newest state, at its first place and time; one over stays over. The same list when nothing changed. */
export function withStep(steps: readonly StoryStep[], s: StoryStep): readonly StoryStep[] {
  const i = steps.findIndex((x) => x.stepId === s.stepId);
  if (i < 0) return [...steps, s].slice(-STORY_STEPS_MAX);
  const old = steps[i]!;
  if (old.state !== "live" || (old.state === s.state && old.detail === s.detail)) return steps;
  return steps.map((x, j) => (j === i ? { ...s, at: old.at } : x));
}

/**
 * `files`: how many files the owner attached to the request (none: absent). A story with files and no event yet is one too.
 * `answer` (task #50): the agent's answer for the owner, absent until it gives one.
 * `plan` (task #202): the agent's checklist, absent until it sends one.
 * (`memory`, task #272's memory asks: gone with the legacy memory, HAC-207 PR-9; never sent.)
 * `drafts` (task #276): the reply drafts this turn of the owner's chat with Hachi made, absent until it makes one.
 * `docusign` (task #284): the DocuSign drafts this turn of the owner's chat with Hachi made, absent until it makes one.
 * `skillEdits` (task #307): the skill edits this turn proposed, and what came of each, absent until it proposes one.
 * `feedback` (task #8): the feedback drafts this turn made (what came of each: its question's answer); only a
 * page that asks (list_request_stories {feedback: true}) gets them.
 * `pupDrafts` (:#27): the pups this turn drafted (storyPupDraft); only a page that asks
 * (list_request_stories {pupDrafts: true}) gets them.
 * `steps` (HACHI-USER-OPS #20): the steps of a turn on the company's machine; only a page that asks (list_request_stories
 * {steps: true}) gets them, and none is there for a turn from before they were kept.
 */
export const requestStory = object({ key: storyKey, chatID, events: array(storyEvent, { max: STORY_EVENTS_MAX }), files: optional(integer({ min: 1, max: ASK_FILES_MAX })), answer: optional(agentAnswer), plan: optional(storyPlan), drafts: optional(array(storyDraft, { min: 1, max: STORY_DRAFTS_MAX })), docusign: optional(array(storyDocusign, { min: 1, max: STORY_DOCUSIGN_MAX })), skillEdits: optional(array(storySkillEdit, { min: 1, max: SKILL_EDITS_MAX })), feedback: optional(array(storyFeedbackDraft, { min: 1, max: FEEDBACK_DRAFTS_MAX })), pupDrafts: optional(array(storyPupDraft, { min: 1, max: PUP_DRAFTS_MAX })), steps: optional(array(storyStep, { min: 1, max: STORY_STEPS_MAX })) });
export type RequestStory = Infer<typeof requestStory>;

/**
 * HAC-236: the line a request's card shows while its agent works, as an event: the agent's newest note saying working;
 * before it has written one, the newest line the cloud wrote of what it did (a note with no state: "Read this chat").
 * One function for the pages (web lib/agent-story.ts latestNote, which words it) and the cloud (an ask's card as
 * get_draft_request reads it back), so the agent is told the line the owner sees. Null: none yet.
 */
export function latestNoteEvent(events: readonly StoryEvent[] | null | undefined): StoryEvent | null {
  const notes = (events ?? []).filter((e) => e.kind === "note");
  return notes.filter((e) => e.state === "working").at(-1) ?? notes.filter((e) => e.state === undefined).at(-1) ?? null;
}

/** The question of a story that waits for the owner, or null. */
export function openQuestion(s: Pick<RequestStory, "events"> | null | undefined): StoryEvent | null {
  const open = (s?.events ?? []).filter((e) => e.kind === "question" && e.open === true);
  return open[open.length - 1] ?? null;
}

/**
 * Task #510 (2026-12-17): on a turn of the company's machine (a hub turn) a card ends the turn, and several cards may
 * be open at once, each found by its id: every question of a story that waits for the owner, oldest first.
 */
export function openQuestions(s: Pick<RequestStory, "events"> | null | undefined): StoryEvent[] {
  return (s?.events ?? []).filter((e) => e.kind === "question" && e.open === true);
}
/** Task #510: the question `questionId` of a story while it waits for the owner, or null. */
export function openQuestionById(s: Pick<RequestStory, "events"> | null | undefined, questionId: string | null | undefined): StoryEvent | null {
  if (!questionId) return null;
  return (s?.events ?? []).find((e) => e.kind === "question" && e.open === true && e.questionId === questionId) ?? null;
}
/**
 * Task #510: how long a hub turn's card waits for the owner (its turn ended when it was asked): 30 days, or less when what
 * it is about ends sooner (a hand-off's browser, a Calendar proposal). QUESTION_WAIT_MS stays the rule of the agent
 * Worker's turns, the draft requests and the delegations, whose request waits with its question.
 */
export const HUB_CARD_KEEP_MS = 30 * 24 * 3600_000;
/** Task #510: a hub chat's open cards at most (one more is refused: withdraw_card takes one back). */
export const HUB_OPEN_CARDS_MAX = 20;
/**
 * Task #510: a card closed with no answer of the owner's: the agent withdrew it (withdraw_card), or its time ran out. Each
 * is written as the card's ordinary `answer` event in these exact words, so a page or an app from before reads an
 * answered card and nothing new; a page that knows them draws the card "Withdrawn" or "Expired". Neither is a message in
 * the chat, and neither starts a turn.
 */
export const CARD_WITHDRAWN_ANSWER = "Withdrawn: Hachi no longer needs an answer to this.";
export const CARD_EXPIRED_ANSWER = "Expired: this card was not answered in time.";

/**
 * Task #274: a question with parts as one plain question, for a page or an app from before the parts: the line above
 * them, then each part on its own numbered line, with its choices when all of it fits in an event's text.
 */
export function plainQuestion(lead: string, parts: readonly QuestionPart[]): string {
  const lines = (withChoices: boolean) => [lead, ...parts.map((p, i) => `${i + 1}. ${p.question}${withChoices && p.choices?.length ? ` (${p.choices.join(" / ")})` : ""}`)].join("\n");
  const full = lines(true);
  return full.length <= ANSWER_MAX_LENGTH ? full : lines(false).slice(0, ANSWER_MAX_LENGTH);
}
/** The answers to a question's parts as one plain answer: numbered lines, in the parts' order. */
export function plainAnswers(answers: readonly string[]): string {
  return answers.map((a, i) => `${i + 1}. ${a}`).join("\n").slice(0, ANSWER_MAX_LENGTH);
}
/** The events as a page from before the parts reads them: a question with parts is one plain question with a reply box. */
export function plainEvents(events: readonly StoryEvent[]): StoryEvent[] {
  return events.map((e) => {
    if (!e.parts && !e.answers) return e;
    const { parts, answers: _answers, ...rest } = e;
    return parts ? { ...rest, text: plainQuestion(e.text, parts), reply: true } : rest;
  });
}

/**
 * HACHI-USER-OPS #20: the card the owner answered last, each of its questions with the owner's answer (a card in parts has
 * one row for each part), in order; none when nothing was answered. An agent is woken with all of it: told only the last
 * part's answer (12-13 to 12-15), it asked for the others again.
 */
export function lastAnsweredCard(events: readonly StoryEvent[]): { question: string; answer: string }[] {
  const a = events.filter((e) => e.kind === "answer" && e.questionId !== undefined).at(-1);
  if (!a) return [];
  return questionsFor(events.filter((e) => e.questionId === a.questionId)).flatMap((q) => (q.answer === null ? [] : [{ question: q.question, answer: q.answer }]));
}

/**
 * What get_request tells the agent of the story so far: each question and the owner's answer (null: not answered).
 * Task #274: a question with parts is one entry for each part, with that part's answer; answered in plain words (a page
 * from before the parts), it is one entry: all of it as one question, and what the owner said.
 */
export function questionsFor(events: readonly StoryEvent[]): { question: string; answer: string | null }[] {
  return events
    .filter((e) => e.kind === "question")
    .flatMap((q) => {
      const a = events.find((a) => a.kind === "answer" && a.questionId === q.questionId);
      if (!q.parts) return [{ question: q.text, answer: a?.text ?? null }];
      if (a && a.answers?.length !== q.parts.length) return [{ question: plainQuestion(q.text, q.parts), answer: a.text }];
      return q.parts.map((p, i) => ({ question: p.question, answer: a?.answers?.[i] ?? null }));
    });
}
