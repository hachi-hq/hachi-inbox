// The send card: one card for everything an agent wants to go out or be done in a person's name, waiting for their yes:
// an agent's written draft (drq_) and an agent's approval request (apr_). The cloud keeps each as an "ask" (cloud
// ask-store.ts); this file is what the pages and the iPhone app read of one (AskView), the two human actions on it
// (list_asks, decide_ask in actions.ts) and the /live `ask` message (web.ts). The old views (ApprovalView, DraftView,
// /live `approval` and `draft`) stay as they are for the pages and apps from before: they are mapped from the same asks.
//
// This file must not import actions.ts or agent.ts: actions.ts imports it for the catalogue, and agent.ts builds
// ApprovalView from the parts below, so the two views can never say an approval differently.
import { array, boolean, discriminated, enumOf, isoDateTime, literal, nullable, object, optional, refine, string, text, type Infer } from "./schema.ts";
import { errorBody } from "./error-schema.ts";
import { APPROVAL_DONE_MAX, MAX_NAME_LENGTH, MAX_PENDING_APPROVALS_PER_ROOM, MAX_REACTION_KEY_LENGTH, MAX_SEND_TEXT_LENGTH, MAX_TITLE_LENGTH } from "./limits.ts";
import { chatID, emailRecipient, messageID, networkName } from "./model.ts";
import { uploadInfo } from "./uploads.ts";
import { MAX_ACTIVE_DRAFTS, askID, draftInstruction, draftMeta, type AskEventOutcome } from "./drafts.ts";
import { pupRef } from "./pup-ref.ts";
import { MAX_EMAIL_RECIPIENTS, MAX_EMAIL_SUBJECT_LENGTH } from "./mail-compose.ts";

/** The actions that send a person's words to someone. */
export const SEND_ACTIONS = ["send_message", "compose_email", "forward_email"] as const;
export type SendAction = (typeof SEND_ACTIONS)[number];
export const isSendAction = (v: unknown): v is SendAction => (SEND_ACTIONS as readonly unknown[]).includes(v);

/** What an ask is: an agent's written draft, or the approval action it asked for (agent.ts APPROVAL_ACTIONS; a test holds the two lists equal). */
export const ASK_KINDS = ["draft", "send_message", "react", "mark_read", "archive", "compose_email", "forward_email", "snooze_chat", "unsnooze_chat"] as const;
export type AskKind = (typeof ASK_KINDS)[number];
/** The kinds that send words to someone; the others (react, mark read, archive, snooze) only ask for a yes. */
export const ASK_SEND_KINDS = ["draft", ...SEND_ACTIONS] as const satisfies readonly AskKind[];

/**
 * waiting: for a person's Send or Refuse, as long as it takes. running: a person pressed Send; it goes at `runAt` unless
 * undone first (no runAt: on its way now). done: it went. failed: it did not go (or may have: mayHaveSent); its words are
 * kept and Send tries again. refused: it will not go, and why (outcome).
 */
export const ASK_STATES = ["waiting", "running", "done", "failed", "refused"] as const;
export type AskState = (typeof ASK_STATES)[number];
/** How a done ask went: sent as the agent wrote it, sent after a person changed its words, or (it sends nothing) done. */
export const ASK_DONE_OUTCOMES = ["sent", "sent_edited", "executed"] as const;
/**
 * Why a refused ask will not go: a person refused it (Undo brings it back for APPROVAL_UNDO_MS); a newer one for the same
 * thing took its place, any agent's (a reply in the chat, an archive of it, an email to the same people); its agent took it
 * back; its agent lost access; the owner answered in the chat without it; its file is no longer on the computer.
 */
export const ASK_REFUSED_OUTCOMES = ["refused", "replaced", "withdrawn", "no_access", "owner_replied", "file_gone"] as const;
export const ASK_OUTCOMES = [...ASK_DONE_OUTCOMES, ...ASK_REFUSED_OUTCOMES] as const;
export type AskOutcome = (typeof ASK_OUTCOMES)[number];

/** list_asks answers at most this many: the room's own caps on waiting approvals and active drafts, and the decided ones it keeps. */
export const MAX_ASKS_LISTED = MAX_PENDING_APPROVALS_PER_ROOM + MAX_ACTIVE_DRAFTS + APPROVAL_DONE_MAX;

const recipients = array(emailRecipient, { max: MAX_EMAIL_RECIPIENTS });
const subject = string({ min: 0, max: MAX_EMAIL_SUBJECT_LENGTH });

/** Where an ask goes. For compose_email (a new thread) chatID is the sending account's accountID. ApprovalView's `target` too. */
export const askTarget = object({ chatID, chatTitle: nullable(string({ min: 0, max: MAX_TITLE_LENGTH })), network: nullable(networkName) });

/** What a person sees of an approval before deciding: ApprovalView's `preview`. The send card takes its fields as they are. */
export const approvalPreview = object({
  /** compose_email and forward_email: who it goes to and the subject (the body is `text`). */
  email: optional(object({ from: optional(emailRecipient), to: recipients, cc: recipients, subject })),
  text: optional(text({ max: MAX_SEND_TEXT_LENGTH })),
  replyToMessageID: optional(messageID),
  messageID: optional(messageID),
  reactionKey: optional(string({ min: 1, max: MAX_REACTION_KEY_LENGTH })),
  /** react: take the owner's reaction back instead of adding it. */
  remove: optional(boolean()),
  read: optional(boolean()),
  archived: optional(boolean()),
  /** snooze_chat: when the chat would come back. */
  until: optional(isoDateTime()),
  /** compose_email with an agent's file (task #47): its name, type and size; it waits on the owner's computer (the owner previews it by uploadId). */
  attachment: optional(uploadInfo),
});

/**
 * A person's changes before Send: the words (send_message, forward_email, a draft), and compose_email's subject. The room
 * applies them to the ask and checks the result with the action's own schema (BAD_PARAMS, nothing changed, when it fails
 * or the kind has no such field). An old page's approval decision takes the same (web.ts approvalEdits).
 */
export const askEdits = object({ text: optional(text({ min: 0, max: MAX_SEND_TEXT_LENGTH })), subject: optional(subject) });

const { email: _email, attachment: _attachment, ...previewFields } = approvalPreview.shape;

/** What one list_asks answer showed of a draft (askView `review`): the cloud's to read, a page only gives it back. */
export const askReview = string({ min: 1, max: 100, pattern: /^[A-Za-z0-9_-]+$/ });

const askBase = {
  id: askID,
  kind: enumOf(ASK_KINDS),
  agent: draftMeta.shape.agent,
  target: askTarget,
  createdAt: isoDateTime(),
  /** When it last changed: of two views of one ask (list_asks, live `ask`) a page keeps the later. */
  updatedAt: isoDateTime(),
  /**
   * The words as they will go (the agent's, or as a person changed them), and a non-send kind's own fields (preview's).
   * Gone once it is done, or refused and past Undo. subject, to and cc: an email's (compose_email, forward_email).
   */
  ...previewFields,
  subject: optional(subject),
  /** Outlook's only: the mailbox it goes from, as the computer prepared it (ApprovalView preview.email.from); absent while not known. */
  from: optional(emailRecipient),
  to: optional(recipients),
  cc: optional(recipients),
  bcc: optional(recipients),
  /** The one file that goes with it (a draft's, or an approval's attachment). */
  file: optional(uploadInfo),
  /** A draft only: the pup of Hachi's that wrote it (as DraftView.pup), and the owner's instruction it answers (absent for an agent's own draft). */
  pup: optional(pupRef),
  instruction: optional(draftInstruction),
  /** Task #26: a draft of a restricted hand-off (as DraftView.newContact): only in list_asks' answer with `withNew: true`. */
  newContact: optional(literal(true)),
  /**
   * Task #606, only in list_asks' answer with `withReview: true`, and only on a draft that can be sent (waiting, failed):
   * it stands for the words (`text`) and the file (`file`, or none) of this very answer. decide_ask send gives it back,
   * and a draft that holds anything else by then answers CONFLICT with nothing sent and nothing changed. null: what the
   * draft holds is not known now (the owner's computer did not say which file it has, or has another than the draft's),
   * so there is nothing to send yet: read again. Never in a live `ask` nor in decide_ask's answer: a page that hears one
   * of a draft reads it again before Send, and never joins this value with words or a file from anywhere else.
   */
  review: optional(nullable(askReview)),
};
const decided = {
  decidedAt: isoDateTime(),
  /** Who pressed Send or Refuse, by name ("Alice is sending it"); null: nobody pressed (replaced, withdrawn, no access ...) or the name is not known. */
  decidedBy: nullable(string({ min: 0, max: MAX_NAME_LENGTH })),
};
/** A person changed its words before Send (done says it in its outcome, sent_edited). */
const edited = optional(boolean());
/**
 * Task #591, one card for each thing in a chat (cloud ask-desk.ts one): what a card says of an older one it took the place
 * of. `earlier`: that one was sent by a person and did not go (unsent), or may have gone (unknown). `overtaken`: a newer card
 * took this one's place, but the person whose id this is changed its words: their page puts those in the reply box and ends
 * it (decide_ask refuse); no page draws it. Later keys (web.ts LATER_ASK_KEYS): left out for a page that does not name them.
 */
export const ASK_EARLIER = ["unsent", "unknown"] as const;
export type AskEarlier = (typeof ASK_EARLIER)[number];
const later = { earlier: optional(enumOf(ASK_EARLIER)), overtaken: optional(string({ min: 1, max: 128 })) };

/**
 * One ask as a page shows it, by state; each state carries its own fields and no other. Never the Gmail draft it would
 * send (mailDraftId: the room looks it up at Send), never who wrote it in which turn.
 * failed with mayHaveSent: the computer did not say whether it went (UNKNOWN_OUTCOME). Send again repeats the same send,
 * which the computer does not do twice for IDEMPOTENCY_TTL_MS; from `confirmAfter` on it no longer knows, so
 * decide_ask send must carry `confirmed: true`: the person has looked at the chat first (else CONFLICT).
 */
export const askView = discriminated("state", {
  waiting: object({ ...askBase, ...later, state: literal("waiting") }),
  running: object({ ...askBase, state: literal("running"), ...decided, runAt: optional(isoDateTime()), edited }),
  done: object({ ...askBase, state: literal("done"), outcome: enumOf(ASK_DONE_OUTCOMES), ...decided }),
  failed: refine(
    object({ ...askBase, ...later, state: literal("failed"), ...decided, edited, error: errorBody, mayHaveSent: optional(literal(true)), confirmAfter: optional(isoDateTime()) }),
    (v) => ((v.mayHaveSent === true) !== (v.confirmAfter !== undefined) ? "mayHaveSent and confirmAfter go together" : null),
  ),
  refused: object({ ...askBase, state: literal("refused"), outcome: enumOf(ASK_REFUSED_OUTCOMES), ...decided }),
});
export type AskView = Infer<typeof askView>;

/**
 * list_asks: the asks the caller may see (a person's own Main's: theirs alone), in one chat or all, newest first: every
 * one waiting, running or failed, and the refused ones still in their Undo window. Done ones are not listed: the live
 * `ask` that says so is all a page shows of them. `id` (a link's): that ask alone, over or not while the cloud keeps it;
 * none when there is none the caller may see. `withReview` (task #606): each draft that can be sent says what this answer
 * shows of it (askView `review`), and with `id` its file is read too.
 */
export const listAsksParams = object({ id: optional(askID), chatID: optional(chatID), withNew: optional(literal(true)), withReview: optional(literal(true)) });
export const listAsksResult = object({ items: array(askView, { max: MAX_ASKS_LISTED }) });

/**
 * decide_ask. send: a waiting or failed ask goes after APPROVAL_UNDO_MS (running), with the edits, the reply-all choice
 * (replyAll: an email's, as send_message's; an Outlook draft's too) and `confirmed` (see askView). refuse: it ends refused. undo: a running one
 * whose runAt is still ahead goes back to waiting with its edits kept, and one refused within APPROVAL_UNDO_MS comes back.
 * The answer is the ask as it now is. The same person pressing Send again while it runs: the same answer, no second send.
 * Another person's decision first: CONFLICT, the words name them. A Guest may refuse, not send.
 * `review` (task #606, with send, a draft's only): the draft as the person saw it (askView `review`). Its words or its
 * file are others now: CONFLICT, nothing is sent and nothing kept, their edit neither. The file is looked at again when it
 * goes: another by then, and the ask fails (CONFLICT) with their words kept. Without it: as before.
 */
export const ASK_DECISIONS = ["send", "refuse", "undo"] as const;
export const decideAskParams = object({
  id: askID, decision: enumOf(ASK_DECISIONS), ...askEdits.shape, replyAll: optional(boolean()), confirmed: optional(literal(true)),
  // An Outlook agent draft only. The computer must resolve exactly this
  // email and audience after Undo, even if a newer email has arrived.
  outlookReply: optional(object({ messageID, from: emailRecipient, to: recipients, cc: recipients })),
  review: optional(askReview),
});
/** decide_ask's check across params (ActionDef.check). */
export function decideAskProblem(p: Infer<typeof decideAskParams>): string | null {
  if (p.outlookReply && (p.decision !== "send" || !p.id.startsWith("drq_") || !p.outlookReply.to.length)) return "outlookReply requires a draft send and a recipient";
  if (p.review !== undefined && (p.decision !== "send" || !p.id.startsWith("drq_"))) return "review goes with a draft's send only";
  return p.decision !== "send" && (p.text !== undefined || p.subject !== undefined || p.replyAll !== undefined || p.confirmed !== undefined) ? "text, subject, replyAll and confirmed go with send only" : null;
}
export const decideAskResult = object({ ask: askView });

/** What the draft_outcome event tells an ask's agent of its end (drafts.ts ASK_EVENT_OUTCOMES); null: nothing to tell (not ended, or its agent took it back or may no longer be told). */
export function askEventOutcome(a: Pick<AskView, "state"> & { outcome?: AskOutcome }): AskEventOutcome | null {
  if (a.state === "failed") return "failed";
  if (a.state !== "done" && a.state !== "refused") return null;
  if (a.outcome === "refused") return "discarded";
  return a.outcome === undefined || a.outcome === "withdrawn" || a.outcome === "no_access" ? null : a.outcome;
}
