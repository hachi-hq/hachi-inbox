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
// `earlier`) so that it goes on in that task rather than create a new one. Dynamic delegation is not changed by it.
import { isoDateTime, nullable, object, optional, parse, string, type Infer } from "./schema.ts";
import { MAX_DRAFT_INSTRUCTION_LENGTH, RAFT_EVENT_SUMMARY_MAX, draftRequestID, openRequestCommand, ownerLabelForEvent, raftAgentID, type DraftMeta } from "./drafts.ts";
import { delegationRequestID, delegationTask, type DelegationMeta } from "./delegations.ts";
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
export const taskReportID = string({ min: 8, max: 64, pattern: /^(?:dlg|drq)_[A-Za-z0-9_-]+$/, format: "task-report-id" });

/**
 * The Raft agent event's summary for an ask: who asked, the request id and how to go on (the agent
 * sees this line), never the chat, the instruction or any chat text.
 */
export function askEventSummary(ownerName: string | null, requestId: string, service?: string): string {
  if (!parse(draftRequestID, requestId).ok) throw new Error("invalid draft request id");
  const who = ownerLabelForEvent(ownerName);
  // Task #295 (HAC-91): the request id first (Raft's inbox list shows about 80 characters).
  const s = `HACHI ${requestId}: ${who} asks you something about a chat. Open it now: \`${openRequestCommand(service, "get_draft_request", requestId)}\`. It carries the chat and says what to do: submit_draft a reply, or take it on as a Raft task and report_delegation, or both. Never send.`;
  return s.slice(0, RAFT_EVENT_SUMMARY_MAX);
}

/**
 * What an agent that reads an ask is told (get_request's `next`, get_draft_request's `next`): what the
 * owner left to it, what a draft is for, what a task is for, and how to hand each back. `own`: an
 * agent connected over MCP (it works in its own app); otherwise one of the Raft server's (a Raft
 * task, in `channel` when the owner's last task had one).
 */
export function askNext(o: { own: boolean; channel?: string | null; lines?: boolean; earlier?: { number: number; channel: string } | null }): string {
  const lead = "The owner asks you this about the chat and leaves the how to you.";
  // Task #45: the request carries the chat's latest messages (conversation), so the agent decides from this one answer.
  const read = o.lines
    ? `The chat's latest messages are in conversation (oldest first; read_chat ${o.own ? "(chatID)" : "{chatID}"} only for older ones; open a picture only when the answer depends on it). Decide from them.`
    : null;
  const doubt = "When in doubt, draft.";
  if (o.own)
    return [
      lead,
      read ?? "Read the conversation with read_chat (chatID), then decide.",
      "If a message the owner could send answers it (a reply, an answer, a follow-up, a rewording), draft it: call submit_result with this requestId and the text, the way voice says (how the owner writes, with their own messages), in the chat's language.",
      "When the owner asked you something (a question, a check), give your answer for them in submit_result's answer: it shows at the top of the chat's card, for them only, never sent. Add text only when a message should go to the other side.",
      "If it needs work outside the chat (research, a booking, a document, a fix: anything that takes time or other tools), take it on as a task in your own workspace: call report_task with this requestId and status working now (a short note on your plan), then done with a short note on the outcome, or failed and why.",
      "Do both when both help, the draft before your last report_task: a reply that holds the other side while you work, or the reply that carries what you found.",
      doubt,
      "Never send anything yourself: the owner sees your draft and your task's status in Hachi and decides.",
    ].join(" ");
  const where = o.channel ? `in ${o.channel} (where the owner's last task went) unless another channel of yours fits better` : "in a channel of yours that fits";
  // Ask agent again: the chat's earlier task of this agent goes on, as dynamic delegation's does (delegations.ts delegationNext).
  const earlier = o.earlier
    ? `This chat already has your task #${o.earlier.number} in ${o.earlier.channel}. If this carries on with it, do not create a new task: report_delegation {requestId, task: {number: ${o.earlier.number}, channel: "${o.earlier.channel}"}} and go on in that task.`
    : null;
  return [
    lead,
    read ?? "Read the conversation with read_chat {chatID}, then decide.",
    ...(earlier ? [earlier] : []),
    "If a message the owner could send answers it (a reply, an answer, a follow-up, a rewording), draft it: submit_draft {requestId, text}, the way voice says (how the owner writes, with their own messages), in the chat's language.",
    "When the owner asked you something (a question, a check), give your answer for them in submit_draft's answer: it shows at the top of the chat's card, for them only, never sent. Add text only when a message should go to the other side.",
    `If it needs work outside the chat, take it on as a Raft task: create and claim it ${where} (raft task create --target "#channel" --title "..." --description "..." --assignee @you), then report_delegation {requestId: this request's id, task: {number, channel}}; if you cannot create it, report_delegation {requestId, error} with a short reason.`,
    "Do both when both help, the draft first.",
    doubt,
    "Never send anything in the chat yourself.",
  ].join(" ");
}
