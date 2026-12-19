// "Ask an agent" (a prototype, 2026-11-11): the two things the owner could ask of an agent, Draft a
// reply (drafts.ts) and Do a task (delegations.ts), as one request. The owner picks the agent and says
// what they want (the cloud action ask_agent); the agent reads the chat and decides whether to draft a
// reply for the owner to send, take the request on as a task, or both.
//
// An ask is a draft request the room marks as an ask. Its id is a drq_: the connector's request store
// (storedRequestID) and every connected agent's saved routine know that prefix, so nothing installed
// has to change, and an agent that only knows how to draft answers it with a draft. What comes back
// is what exists already, so every page and app that knows drafts and delegations shows it:
// - a draft is the request's own (submit_result, or a Raft agent's submit_draft): drafted, the card;
// - a task is a delegation the room starts when the agent first reports one with the ask's id
//   (report_task, or a Raft agent's report_delegation): its id is the ask's with dlg_ (askTaskID), so
//   the two are known to be one ask with no new field on either. An agent connected over MCP works in
//   its own app and reports working, then done or failed; a Raft agent creates and claims a Raft task
//   and reports its number.
// While a task is reported and no draft has come, the ask's draft half stays pending but is not shown
// (shownAskDraft): a draft may still come (each working report gives it another DRAFT_DEADLINE_MS),
// and the agent's last report (done, failed, or a Raft task's number) ends it quietly.
// HAC-236 (2026-12-18): one id. After its task is reported the ask's id is the task's card, for every agent: the
// agent never needs the dlg_. get_draft_request reads the card back (askCardState: what the owner sees, or who closed
// it), submit_draft (submit_result) with an answer or a note alone is the task's done and closes the card, a text is a
// reply draft that waits on the card, and report_progress done says what became of the card (done, or
// done_waiting_owner while a draft of the agent's waits for the owner). A refusal on these says the next step.
//
// The Raft channel: the one form has no Channel field. A Raft agent that takes the ask on as a task
// picks the channel itself, and is told the channel of the owner's last task as the one to prefer
// (get_draft_request's `channel`, agent.ts). Its report names the channel it used, which the owner sees on the
// chat and which is remembered as the last one used.
//
// An agent that cannot take a task (delegations.ts takesTasks) gets a plain draft request from
// ask_agent. request_draft and request_delegation stay as they are (older pages and apps use them).
//
// Ask agent again (2026-11-20): after the owner replied and the chat moved on, the header's Ask agent again brings
// an agent back to it, any time, with an optional note. It is an ask like any other (ask_agent); the form starts on the
// agent that last worked on the chat (chat_last_agent), and a Raft agent is told its earlier task there (askNext
// `earlier`), as a fact: report_delegation with that task links the ask to it. Dynamic delegation is not changed by it.
//
// Tools, not instructions (2026-12-07, task #382): what an agent is told about an ask (askEventSummary, askNext)
// says what each tool does and what the owner sees, never rules ("never send": sending waits for the owner's approval
// anyway), coaching ("when in doubt, draft") or how to open a Raft task (raft task create). The agent picks: a draft,
// an answer, a task, several, or "handled" (submit_draft / submit_result with only a note: nothing more is needed, the
// chat leaves Needs you). HAC-126: a Raft agent's report_progress done on an ask it took on as a Raft task, with no draft
// waiting, is handled too (its note on the chat, the chat out of Needs you); before, the task's line left without a word.
import { enumOf, integer, isoDateTime, literal, nullable, object, optional, parse, string, type Infer } from "./schema.ts";
import { AGENT_REQUEST_ID_MAX, AGENT_REQUEST_ID_MIN } from "./limits.ts";
import { chatID } from "./model.ts";
import { DRAFT_DEADLINE_MS, MAX_DRAFT_INSTRUCTION_LENGTH, RAFT_EVENT_SUMMARY_MAX, draftRequestID, openRequestCommand, ownerLabelForEvent, raftAgentID, type DraftMeta } from "./drafts.ts";
import { delegationRequestID, delegationTask, raftChannel, type DelegationMeta } from "./delegations.ts";
import { pupRef } from "./pup-ref.ts";

/**
 * chat_last_agent's answer: the agent that last worked on the chat (null: none has, or it is too long ago for the room
 * to know), when, and its Raft task in the chat when it reported one.
 *
 * `pup` (task #277): the pup of Hachi's that last worked on the chat (agentID is then Hachi's own agent id); the header's
 * Ask agent again names it and asks it (ask_agent `pup: pup.id`). Absent: the agent itself, and a pup deleted since.
 */
export const chatLastAgent = object({ agentID: nullable(raftAgentID), at: optional(isoDateTime()), task: optional(delegationTask), pup: optional(pupRef) });
export type ChatLastAgent = Infer<typeof chatLastAgent>;

/** What an empty note of Ask agent again asks (the instruction must have words: drafts.ts draftInstruction). */
export const ASK_AGAIN_INSTRUCTION = "Reply to the latest messages (the ones after my last message).";

/** What an empty note of Ask again on a draft card asks (askAgainInstruction). */
export const ASK_AGAIN_DRAFT_NOTE = "Try again: write a better reply.";

/**
 * Ask again from the draft card (2026-11-21: "when the agent gives a response, I need to ask them again ... within
 * the little window"): the agent's draft goes back to the same agent with the owner's optional note, as a new ask
 * (ask_agent), which replaces the draft on the card. The note comes first (it is what the card's story shows); the old
 * draft follows, cut so the whole stays a valid instruction (drafts.ts MAX_DRAFT_INSTRUCTION_LENGTH).
 */
export function askAgainInstruction(o: { note: string; draft?: string | null }): string {
  const note = o.note.trim() || ASK_AGAIN_DRAFT_NOTE;
  const head = note.slice(0, MAX_DRAFT_INSTRUCTION_LENGTH);
  const draft = (o.draft ?? "").trim();
  if (!draft) return head;
  const lead = `${head}\n\nYour last draft (the owner did not send it; redo it):\n"`;
  const room = MAX_DRAFT_INSTRUCTION_LENGTH - lead.length - 2;
  if (room < 20) return head;
  const body = draft.length > room ? `${draft.slice(0, room - 1)}…` : draft;
  return `${lead}${body}"`;
}

/**
 * A follow-up on an agent's answer (Hands 802034e5: "even when it is just info it should allow user to ask a question as a
 * follow up"): the owner's question goes to the same agent as a new ask, with the answer it gave, so it knows what the
 * question is about. The question comes first (it is what the card's story shows); the answer follows, cut so the whole
 * stays a valid instruction (drafts.ts MAX_DRAFT_INSTRUCTION_LENGTH). The question must have words.
 */
export function followUpInstruction(o: { question: string; answer?: string | null }): string {
  const head = o.question.trim().slice(0, MAX_DRAFT_INSTRUCTION_LENGTH);
  const answer = (o.answer ?? "").trim();
  if (!head || !answer) return head;
  const lead = `${head}\n\nThis follows up on your last answer to me:\n"`;
  const room = MAX_DRAFT_INSTRUCTION_LENGTH - lead.length - 2;
  if (room < 20) return head;
  const body = answer.length > room ? `${answer.slice(0, room - 1)}…` : answer;
  return `${lead}${body}"`;
}

/** The delegation an ask's task is kept as: the ask's id with dlg_. */
export function askTaskID(requestId: string): string {
  if (!parse(draftRequestID, requestId).ok) throw new Error("invalid draft request id");
  return `dlg_${requestId.slice(4)}`;
}

/** The ask (a draft request's id) a delegation of this id would be the task of. */
export function askOfTaskID(requestId: string): string {
  if (!parse(delegationRequestID, requestId).ok) throw new Error("invalid delegation request id");
  return `drq_${requestId.slice(4)}`;
}

/** Whether this delegation is the task of this draft request (one ask). */
export function isAskTask(draft: Pick<DraftMeta, "requestId">, task: Pick<DelegationMeta, "requestId"> | null | undefined): boolean {
  return !!task && task.requestId.slice(4) === draft.requestId.slice(4) && draft.requestId.startsWith("drq_") && task.requestId.startsWith("dlg_");
}

/**
 * The draft half of an ask as a chat shows it: a pending one whose task is reported is not shown (the
 * task's line says the agent is on it; the draft's card comes if a draft does). Anything else as it is.
 */
export function shownAskDraft<D extends Pick<DraftMeta, "requestId" | "status">>(draft: D | null | undefined, task: Pick<DelegationMeta, "requestId"> | null | undefined): D | null {
  if (!draft) return null;
  return draft.status === "pending" && isAskTask(draft, task) ? null : draft;
}

/** A request id an agent may report a task for: a delegation's (dlg_) or an ask's (drq_). */
export const taskReportID = string({ min: AGENT_REQUEST_ID_MIN, max: AGENT_REQUEST_ID_MAX, pattern: /^(?:dlg|drq)_[A-Za-z0-9_-]+$/, format: "task-report-id" });

/**
 * The Raft agent event's summary for an ask: who asked, the request id and the command that opens it
 * (the agent sees this line), never the chat, the instruction or any chat text.
 */
export function askEventSummary(ownerName: string | null, requestId: string, service?: string, auto?: boolean): string {
  if (!parse(draftRequestID, requestId).ok) throw new Error("invalid draft request id");
  const who = ownerLabelForEvent(ownerName);
  // Task #382 review (2026-12-07): an automatic one is Hachi's hand-off (dynamic delegation), not the owner's ask.
  const what = auto ? `${who}'s Hachi handed you a chat` : `${who} asks you something about a chat`;
  // Task #295 (HAC-91): the request id first (Raft's inbox list shows about 80 characters).
  const s = `HACHI ${requestId}: ${what}. Open it now: \`${openRequestCommand(service, "get_draft_request", requestId)}\`. It carries the chat, the owner's words and what each tool does.`;
  return s.slice(0, RAFT_EVENT_SUMMARY_MAX);
}

/**
 * What an agent that reads an ask is told (get_request's `next`, get_draft_request's `next`): that the
 * instruction is the owner's, where the chat is, then what each tool does and what the owner sees of it
 * (2026-12-07, task #382: tools, not rules or coaching; the agent decides). `own`: an agent
 * connected over MCP (it works in its own app); otherwise one of the Raft server's (a Raft task, in
 * `channel` when the owner's last task had one; how to open one is the agent's own business).
 */
export function askNext(o: { own: boolean; channel?: string | null; channelFrom?: "helper" | "last"; auto?: boolean; lines?: boolean; earlier?: { number: number; channel: string } | null }): string {
  // Task #382 review (2026-12-07): an automatic ask is Hachi's hand-off; the owner has not seen the chat for it.
  const lead = o.auto ? "Hachi handed you this chat on its own (dynamic delegation): the owner has not seen the new message yet, and Hachi shows them that you have it. instruction is Hachi's note, not the owner's words." : "The owner asks you this (instruction) about the chat.";
  // Task #45: the request carries the chat's latest messages (conversation), so the agent decides from this one answer.
  const read = o.lines
    ? `The chat's latest messages are in conversation (oldest first); read_chat ${o.own ? "(chatID)" : "{chatID}"} has older ones.`
    : `read_chat ${o.own ? "(chatID)" : "{chatID}"} has the conversation.`;
  const voice = "in the owner's voice (voice: how they write, with their own messages) and the chat's language";
  if (o.own)
    return [
      lead,
      read,
      "The tools:",
      `submit_result {requestId, text}: a reply ${voice}; the owner sees it and decides whether to send it.`,
      "submit_result {requestId, answer}: for the owner only, shown at the top of the chat's card, never sent (text and answer may go together).",
      "report_task {requestId, status: working, done or failed, note}: work in your own workspace; Hachi shows its status and note on the chat.",
      "submit_result {requestId, note} with no text and no answer: handled, nothing more is needed; the note shows on the chat.",
      "Once you reported a task, submit_result {requestId, answer} or {requestId, note} is its done (the card closes); once the ask no longer waits for your draft (after your done, or once the ask's own time is over), get_request shows the task's card.",
      "ask_owner: a question the owner answers in Hachi.",
    ].join(" ");
  // Ask agent again: the chat's earlier task of this agent, as a fact (as dynamic delegation's, delegations.ts delegationNext).
  const earlier = o.earlier
    ? `This chat already has your task #${o.earlier.number} in ${o.earlier.channel} from an earlier message: report_delegation {requestId, task: {number: ${o.earlier.number}, channel: "${o.earlier.channel}"}} links this ask to it.`
    : null;
  // Task #382 review: the channel's source said as it is (the helper's setting, or where the owner's last task went).
  const last = !o.channel ? "" : o.channelFrom === "helper" ? ` Hachi's routing for this chat names ${o.channel}.` : ` The owner's last task went to ${o.channel}.`;
  return [
    lead,
    read,
    ...(earlier ? [earlier] : []),
    "The tools:",
    `submit_draft {requestId, text}: a reply ${voice}; the owner sees it and decides whether to send it.`,
    "submit_draft {requestId, answer}: for the owner only, shown at the top of the chat's card, never sent (text and answer may go together).",
    `report_delegation {requestId, task: {number, channel}}: a Raft task you opened for it; Hachi shows it on the chat.${last} report_delegation {requestId, error}: you could not open the Raft task; the owner sees it as failed with your reason.`,
    "After report_delegation this requestId is the task's card: get_draft_request shows it; submit_draft {requestId, answer} or {requestId, note}, or report_progress done, finishes the task and closes the card; a text still goes on it as a reply draft.",
    "submit_draft {requestId, note} with no text and no answer: handled, nothing more is needed; the note shows on the chat.",
    `report_progress {requestId, note}: what you are doing, shown on the chat (before a task, each note restarts the ask's ${DRAFT_DEADLINE_MS / 60_000} minutes; done: true with no draft: handled). ask_owner: a question the owner answers in Hachi.`,
  ].join(" ");
}

// ------------------------------------------------------------ HAC-236: the ask's card, by the ask's id

/**
 * What an ask's task card is now, as its agent reads it back with the ask's id (get_draft_request, MCP get_request):
 * working (shown, the agent at it), question (shown, its question waits for the owner), draft_waiting (shown, a draft of
 * the agent's for it waits for the owner's Send or Discard: the card closes then), done (closed by the agent's own done),
 * closed_by_owner (the owner put it aside), replaced (a newer request for the chat took its place), draft_handled (the
 * owner sent or discarded the agent's draft, which closed it), failed (shown as failed), expired (too old, no longer shown).
 */
export const ASK_CARD_STATES = ["working", "question", "draft_waiting", "done", "closed_by_owner", "replaced", "draft_handled", "failed", "expired"] as const;
export type AskCardState = (typeof ASK_CARD_STATES)[number];
/** The states in which the card is on the owner's chat (closing it is allowed). */
export const SHOWN_ASK_CARD_STATES: readonly AskCardState[] = ["working", "question", "draft_waiting"];

/**
 * get_draft_request's answer for an ask whose task was reported (status "task"; the pending shape is agent.ts's): the card
 * and what to do next. `line`: what the card shows the owner now (protocol stories.ts latestNoteEvent; the agent's done
 * note once it is done). `task`: the task's delegation id and its Raft task (number and channel, when a Raft agent
 * reported one). `at`: when the card last changed. Read only: nothing is marked or noted.
 */
export const askCardResult = object({
  requestId: draftRequestID,
  kind: literal("ask"),
  status: literal("task"),
  chatID,
  task: object({ requestId: delegationRequestID, number: optional(integer({ min: 1, max: 1_000_000_000 })), channel: optional(raftChannel) }),
  card: enumOf(ASK_CARD_STATES),
  line: optional(string({ min: 1, max: 500 })),
  reason: optional(string({ min: 1, max: 500 })),
  at: isoDateTime(),
  next: string({ min: 1, max: 2000 }),
});
export type AskCardResult = Infer<typeof askCardResult>;

/** How the agent names its task in a sentence: "your task #12 in #GARAGE", or "your task" (an MCP agent's has no number). */
function taskWords(task: { number?: number | null; channel?: string | null }): string {
  return task.number ? `your task #${task.number}${task.channel ? ` in ${task.channel}` : ""}` : "your task";
}

/** Why the card is no longer shown, and that nothing more is to be done (a closed state), or null while it is shown. */
export function askCardClosedWords(card: AskCardState, task: { number?: number | null; channel?: string | null } = {}): string | null {
  const t = taskWords(task);
  switch (card) {
    case "done":
      return `You closed this card (${t}) with your done. Nothing more to do for it.`;
    case "closed_by_owner":
      return `The owner closed this card (${t}). Nothing more to do or report on it.`;
    case "replaced":
      return `A newer request for this chat replaced this card (${t}). Nothing more to report on it.`;
    case "draft_handled":
      return `The owner sent or discarded your draft for this card (${t}), which closed it. Nothing more to do for it.`;
    case "failed":
      return `This card (${t}) shows the owner it failed; they may ask again. Nothing more to report on it.`;
    case "expired":
      return `This card (${t}) is too old and no longer shown. Nothing more to report on it.`;
    default:
      return null;
  }
}

/**
 * What an agent is told about its ask's card (the read-back's `next`, and the start of a refusal on it): where it stands,
 * then each next step with the tools of its kind (`own`: connected over MCP: submit_result and report_task; else a Raft
 * agent's submit_draft and report_progress).
 */
export function askCardNext(o: { own: boolean; card: AskCardState; task?: { number?: number | null; channel?: string | null } }): string {
  const closed = askCardClosedWords(o.card, o.task);
  if (closed) return closed;
  const t = taskWords(o.task ?? {});
  const lead = `This ask is ${t} now, and this requestId is its card on the owner's chat.`;
  if (o.card === "draft_waiting") return `${lead} Your draft for it waits for the owner: the card closes when they send or discard it. Nothing more is needed unless the owner asks.`;
  const asked = o.card === "question" ? (o.own ? " Your question to the owner is open: wait for Hachi to wake you with the answer." : " Your question to the owner is open: a Raft event comes when they answer, and get_answer has it then. Unanswered 12 hours after your last report, it lapses and no answer comes: then finish the card.") : "";
  const steps = o.own
    ? "Finish it (the card closes): submit_result {requestId, answer} (for the owner) or {requestId, note}, or report_task {requestId, status: done, note}. On the way: report_task {requestId, status: working, note}. A reply for the other side: submit_result {requestId, text}; it waits on the card for the owner."
    : "Finish it (the card closes): submit_draft {requestId, answer} (for the owner) or {requestId, note}, or report_progress {requestId, note, done: true}. On the way: report_progress {requestId, note}. A reply for the other side: submit_draft {requestId, text}; it waits on the card for the owner.";
  return `${lead}${asked} ${steps}`;
}

/** What an agent is told with a done's status (submit_draft, report_progress; HAC-236). */
export function askDoneNext(status: "done" | "done_waiting_owner" | "done_task_not_reported"): string {
  if (status === "done") return "The card is closed: nothing more to do for it.";
  if (status === "done_waiting_owner") return "Your done is kept. Your draft for it waits for the owner: the card closes when they send or discard it. Nothing more to do for it.";
  return "Your done is kept. Report the Raft task with report_delegation {requestId, task: {number, channel}}: the card closes then.";
}
