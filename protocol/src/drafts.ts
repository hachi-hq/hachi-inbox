// "Ask an agent to draft a reply": the owner asks one of the Raft server's agents (picked in
// Settings > Agents) to draft a reply in a chat. The cloud room keeps the request's metadata
// (its id, the chat id sealed, the target agent's id, the status and times) and, sealed under its
// own keyring, the owner's instruction and the agent's draft text until the request ends; the
// connector's draft store on the owner's computer keeps a copy (for the Gmail Drafts mirror and
// the draft's file). The agent is told through a Raft agent event that says
// nothing but the request id (draftEventSummary, draftEventPayload); it fetches the request with
// get_draft_request, reads the chat with read_chat and hands its text back with submit_draft. A
// draft is never sent by anyone but the owner, and never written into Beeper or Gmail. How an
// agent's draft ended (DRAFT_OUTCOMES) is kept by the cloud for 30 days, by the chat's HMAC and
// the agent's id, and told to that agent alone with its next request (draftHistory): never a text.
// HAC-148 (task #417): the agent is also told at once in one Raft event (draftOutcomeEventSummary): who, where, never a text.
import { array, boolean, enumOf, httpUrl, integer, isoDateTime, literal, nullable, object, optional, parse, string, text, type Infer } from "./schema.ts";
import { errorBody } from "./error-schema.ts";
import { AGENT_REQUEST_ID_MAX, AGENT_REQUEST_ID_MIN, MAX_NAME_LENGTH, MAX_SEND_TEXT_LENGTH, MAX_TITLE_LENGTH } from "./limits.ts";
import { ASK_ID_RE, DRAFT_OUTCOMES } from "./shapes.ts";
import { ASK_EVENT_OUTCOMES } from "./shapes-made.ts";
import { chatID } from "./model.ts";
import { sanitizeLine } from "./textutil.ts";
import { uploadInfo } from "./uploads.ts";
import { pupRef } from "./pup-ref.ts";
import { MAIL_MIRROR_STATES, mailDraftID } from "./mail-compose.ts";

/** An agent that was asked has this long to submit its draft; then the request expires. */
export const DRAFT_DEADLINE_MS = 30 * 60_000;
/** The owner's instruction ("Tell the agent what to write..."). */
export const MAX_DRAFT_INSTRUCTION_LENGTH = 2000;
/** Requests not yet handled (pending, drafted, expired, failed) per room. */
export const MAX_ACTIVE_DRAFTS = 50;
/** Agents the owner may allow (Settings > Agents). */
export const MAX_DRAFT_AGENTS = 100;
/** Agents kept from the Raft server's directory. */
export const MAX_RAFT_AGENTS = 200;
/** Requests read from the connector's draft store at once (keeps one answer well under a frame). */
export const MAX_DRAFT_READ = 10;
/** The connector forgets its copy of a request's instruction and draft this long after it was asked, whatever happened. */
export const DRAFT_KEEP_MS = 7 * 24 * 3600_000;
/** Per agent per minute (the cloud's caps on the agent actions). */
export const DRAFT_GET_PER_MINUTE = 30;
export const DRAFT_SUBMIT_PER_MINUTE = 10;
/** Raft's agent-event limits (POST /api/oauth/agent-events). */
export const RAFT_EVENT_SUMMARY_MAX = 500;

/**
 * pending: asked, waiting for the agent. drafted: the draft is here. sent / discarded / cancelled:
 * handled by the owner (its words are kept nowhere any more). expired: no draft within the
 * deadline. failed: the agent could not be reached (Raft refused).
 */
export const DRAFT_STATUSES = ["pending", "drafted", "sent", "discarded", "expired", "cancelled", "failed"] as const;
export type DraftStatus = (typeof DRAFT_STATUSES)[number];
/** Shown in the conversation until the owner handles them. */
export const ACTIVE_DRAFT_STATUSES = ["pending", "drafted", "expired", "failed"] as const satisfies readonly DraftStatus[];
export function isActiveDraftStatus(s: unknown): s is (typeof ACTIVE_DRAFT_STATUSES)[number] {
  return typeof s === "string" && (ACTIVE_DRAFT_STATUSES as readonly string[]).includes(s);
}

/**
 * How the request reached the agent: queued at Raft (sent), waiting for an approval in Raft before
 * J-Inbox may send events to that agent (awaiting_approval), or Raft did not answer and the room
 * tries again (retrying).
 */
export const DRAFT_DELIVERIES = ["sent", "awaiting_approval", "retrying"] as const;
export type DraftDelivery = (typeof DRAFT_DELIVERIES)[number];

/** A Raft agent id (the agent's `sub`). */
export const raftAgentID = string({ min: 1, max: 128, pattern: /^[A-Za-z0-9_.:-]+$/, format: "raft-agent-id" });
/** A draft request id, minted by the cloud. */
export const draftRequestID = string({ min: AGENT_REQUEST_ID_MIN, max: AGENT_REQUEST_ID_MAX, pattern: /^drq_[A-Za-z0-9_-]+$/, format: "draft-request-id" });
/** An ask's id as a pattern (shapes.ts); its lengths are a request's (limits.ts). */
export { ASK_ID_RE } from "./shapes.ts";
/**
 * An ask's id (send-card.ts): an agent's written draft keeps its request id (drq_), an agent's approval request its own
 * (apr_). As long as any request's id (shapes-fn.ts isAskID tests the same outside the schemas).
 */
export const askID = string({ min: AGENT_REQUEST_ID_MIN, max: AGENT_REQUEST_ID_MAX, pattern: ASK_ID_RE, format: "ask-id" });
export const draftInstruction = text({ min: 1, max: MAX_DRAFT_INSTRUCTION_LENGTH });
export const draftText = text({ min: 1, max: MAX_SEND_TEXT_LENGTH });

/**
 * Where a draft came from: the owner asked an agent (asked), or an agent called draft_reply on its
 * own (agent, since 2026-10-29: an agent's draft_reply never writes into Beeper or Gmail any more,
 * it becomes a J-Inbox draft like an asked one).
 */
export const DRAFT_ORIGINS = ["asked", "agent"] as const;
export type DraftOrigin = (typeof DRAFT_ORIGINS)[number];
/** The instruction the connector's store keeps for an agent's own draft (the store needs one; the web does not show it). */
export const AGENT_OWN_DRAFT_INSTRUCTION = "(drafted by the agent on its own)";

/**
 * How an agent's draft ended by the owner's decision (added 2026-11-22, task #115): sent as the agent wrote it (sent),
 * sent after the owner changed it (sent_edited: mark_draft_sent's `edited`), thrown away (discarded: discard_draft), or
 * cleared because the owner answered in the chat without it instead (owner_replied: "Clear them when I reply myself"; in
 * their own words, or with another agent's draft or approved message: whatever went out in the owner's name but this draft).
 * Only a draft that carried text counts; a draft replaced by a newer one, taken back by its agent, expired, cancelled or
 * failed is no verdict on the text and is not one. The list: shapes.ts.
 */
export { DRAFT_OUTCOMES } from "./shapes.ts";
/** Task #130 (plan §3.1): the most of the owner's sent text (mark_draft_sent `final`) Hachi's own agent keeps: limits.ts. */
export { MAX_DRAFT_FINAL_LENGTH } from "./limits.ts";
export type DraftOutcome = (typeof DRAFT_OUTCOMES)[number];
/** draftHistory.recent counts this many of the agent's latest outcomes, in the whole inbox. */
export const DRAFT_HISTORY_RECENT = 10;
const outcomeCount = integer({ min: 0, max: DRAFT_HISTORY_RECENT });

/**
 * What became of an agent's earlier drafts (added 2026-11-22, task #115): `history` in get_draft_request,
 * get_delegation_request and the MCP get_request, built by the cloud from its outcome rows for the asking agent only,
 * absent while it has none. States and counts only, never a text, a chat or another agent's outcome. `lastHere`: its
 * latest outcome in this request's chat (absent: none there); `recent`: its last DRAFT_HISTORY_RECENT outcomes anywhere.
 * Something to write a better draft with, nothing to act on or report.
 */
export const draftHistory = object({
  lastHere: optional(object({ outcome: enumOf(DRAFT_OUTCOMES), at: isoDateTime() })),
  recent: object({ total: integer({ min: 1, max: DRAFT_HISTORY_RECENT }), sent: outcomeCount, sentEdited: outcomeCount, discarded: outcomeCount, ownerReplied: outcomeCount }),
});
export type DraftHistory = Infer<typeof draftHistory>;

/** One agent of the owner's Raft server (Settings > Agents): Raft's directory, nothing else. */
export const raftAgent = object({
  id: raftAgentID,
  name: string({ min: 1, max: MAX_NAME_LENGTH }),
  /** The agent's handle (@name), when Raft gave one. */
  handle: nullable(string({ min: 1, max: 64, pattern: /^[A-Za-z0-9_.-]+$/ })),
  /** https only; the web shows it through GET /api/agent-avatar/<id>. */
  avatarURL: nullable(httpUrl()),
  /**
   * Raft's own pixel avatar (its directory says avatarUrl "pixel:<key>"; no picture at all is
   * Raft's default "robot"), drawn by the web from Raft's published definitions. Absent: unknown
   * (a directory read before 2026-10-29), the web shows initials.
   */
  pixelAvatar: optional(string({ min: 1, max: 140, pattern: /^(?:random:[A-Za-z0-9_.:-]{1,128}|[a-z]{1,32})$/ })),
  /**
   * Where the agent lives (since 2026-11-08): grok (Grok Bot), hermes (Hermes Agent) or mcp, an
   * agent connected over remote MCP (mcp-agents.ts MCP_PROVIDERS, id mcp:...), on the owner's list
   * like Raft's; manus (task #397), Manus handed work over its own API; dots, duet, muse (task #561), given only to a page
   * that names them (web.ts LATER_AGENT_KINDS), mcp to any other. Absent: one of the Raft server's.
   * Task #508 (2026-12-18): the two kinds taken out (mcp-agents.ts REMOVED_MCP_PROVIDERS) still parse here, and only
   * here: a list a page or the iPhone app kept from before, or one an older cloud answers during a release, must not
   * fail to read because of one row. The cloud lists no such agent, and a page drops one it kept (web lib/store.ts).
   */
  provider: optional(enumOf(["raft", "grok", "hermes", "mcp", "hachi", "manus", "chatgpt", "claude", "dots", "duet", "muse"] as const)),
});
export type RaftAgent = Infer<typeof raftAgent>;

/** list_raft_agents: the directory, which of them may draft, and whether the owner must sign in again to read it. */
export const raftAgentsResult = object({
  agents: array(raftAgent, { max: MAX_RAFT_AGENTS }),
  allowedAgentIDs: array(raftAgentID, { max: MAX_DRAFT_AGENTS }),
  /** When the directory was read from Raft (null: never). */
  fetchedAt: nullable(isoDateTime()),
  /** The owner's Raft sign-in does not allow reading the agent list (older session, or the scope was not granted): sign in again. */
  signInNeeded: boolean(),
  /** The same of the Hachi workspace's connection (task #38); absent: no. */
  workspaceSignInNeeded: optional(boolean()),
  /** When the workspace's directory was read; absent: never. */
  workspaceFetchedAt: optional(isoDateTime()),
});

/** A draft request as the owner's web page sees it. The cloud keeps none of `instruction` and `text`. */
export const draftMeta = object({
  requestId: draftRequestID,
  chatID,
  agent: object({ id: raftAgentID, name: nullable(string({ min: 0, max: MAX_NAME_LENGTH })) }),
  status: enumOf(DRAFT_STATUSES),
  createdAt: isoDateTime(),
  updatedAt: isoDateTime(),
  /** When a pending request expires. */
  deadline: isoDateTime(),
  delivery: optional(enumOf(DRAFT_DELIVERIES)),
  /** failed: why (Raft refused, the agent is gone ...). */
  error: optional(errorBody),
  /** agent: the agent drafted it on its own (draft_reply); absent: the owner asked. */
  origin: optional(enumOf(DRAFT_ORIGINS)),
  /** When the agent first read the request (it picked it up). Absent: it never did. */
  openedAt: optional(isoDateTime()),
  /**
   * Task #277: the pup of Hachi's that drafted it or is asked (its draft_reply came from a pup's turn, or ask_agent /
   * request_draft named `pup`): the card, the pill, "Also drafted by" and Ask again show its name and avatar, and Ask again
   * sends `pup: pup.id`. Absent: the agent itself (Hachi Main for Hachi), and when that pup was deleted since.
   */
  pup: optional(pupRef),
  /**
   * Task #26: an automatic hand-off for a sender the owner does not know (its helper worked with the restricted tool tier):
   * the card says "New contact". Only in list_drafts' answer to a client that asked (`withNew: true`); never in a live frame
   * or any other answer, so a page or iPhone build that parses strictly and never heard of it reads every draft as before.
   */
  newContact: optional(literal(true)),
});
export type DraftMeta = Infer<typeof draftMeta>;

export const draftView = object({
  ...draftMeta.shape,
  /** The owner's instruction, read from the owner's computer (absent while it is offline). */
  instruction: optional(draftInstruction),
  /** drafted: the agent's text. Absent also while the draft's file is not to be had (task #606): never the words without it. */
  text: optional(draftText),
  /** drafted: the file the agent attached (since "attachments.v1"), its name and size read from the owner's computer. */
  attachment: optional(uploadInfo),
  /**
   * Task #356 (gmail-drafts.v1; list_drafts with `mail` only): a Gmail thread's draft as mirrored into Gmail's Drafts there
   * by the owner's computer. Send sends that very draft (send_message mailDraftId). Absent: not mirrored (yet), or gone.
   */
  mailDraftId: optional(mailDraftID),
});
export type DraftView = Infer<typeof draftView>;

/**
 * A request id the connector's request store keeps: a draft request (drq_) or, since 2026-10-29, a
 * delegation request (dlg_, protocol delegations.ts). The store is
 * one for both: the owner's instruction (and a draft's text) by request id.
 */
export const storedRequestID = string({ min: AGENT_REQUEST_ID_MIN, max: AGENT_REQUEST_ID_MAX, pattern: /^(?:drq|dlg)_[A-Za-z0-9_-]+$/, format: "stored-request-id" });

/**
 * One request in the connector's request store (draft_store_get). `text` and `attachment` are a draft's only. Task #356
 * (draft_store_get with `mail`, a computer with gmail-drafts.v1): a Gmail thread's draft's mirror in Gmail's Drafts, its id
 * while it is there (mailDraftId) and where it stands (mailDraft, mail-compose.ts MAIL_MIRROR_STATES).
 */
export const storedDraft = object({ requestId: storedRequestID, chatID, instruction: draftInstruction, text: optional(draftText), attachment: optional(uploadInfo), mailDraftId: optional(mailDraftID), mailDraft: optional(enumOf(MAIL_MIRROR_STATES)) });
export type StoredDraft = Infer<typeof storedDraft>;

/** The Raft agent event's payload: the request id and nothing else (the agent CLI does not even show it). */
export const DRAFT_EVENT_TYPE = "draft_request";
export const draftEventPayload = object({ type: literal(DRAFT_EVENT_TYPE), requestId: draftRequestID });
export type DraftEventPayload = Infer<typeof draftEventPayload>;

/**
 * The Raft agent event's summary: who asked and the request id, never the chat, the instruction or
 * any chat text, and how to go on (the agent sees this line, not the payload).
 */
export function draftEventSummary(ownerName: string | null, requestId: string, service?: string): string {
  if (!parse(draftRequestID, requestId).ok) throw new Error("invalid draft request id");
  const who = ownerLabelForEvent(ownerName);
  // Task #295 (HAC-91): the request id first, so it survives Raft's inbox list cutting the summary at about 80 characters.
  // 2026-12-07 (task #382): what submit_draft does, not a rule ("never send": sending waits for the owner anyway).
  const s = `HACHI ${requestId}: ${who} asked you to draft a reply. Open it now: \`${openRequestCommand(service, "get_draft_request", requestId)}\`. It carries the chat's latest messages; submit_draft hands a reply to the owner, who decides whether to send it.`;
  return s.slice(0, RAFT_EVENT_SUMMARY_MAX);
}

/**
 * The command that opens a request, as a Raft agent types it, so its first turn can open it without
 * reading anything else (2026-11-18, task #45: each turn is seconds). `service` is the app's Raft
 * client id (hachi on prod); anything else than a plain id says hachi.
 */
export function openRequestCommand(service: string | undefined, action: "get_draft_request" | "get_delegation_request", requestId: string): string {
  const svc = service && /^[a-z0-9][a-z0-9-]{0,63}$/.test(service) ? service : "hachi";
  return `raft integration invoke --service ${svc} --action ${action} --param requestId=${requestId}`;
}

/**
 * HAC-212 (task #495): the call that opens a request for an agent connected over MCP (list_pending_requests' open for it):
 * its get_request tool with the id, as JSON arguments.
 */
export function mcpOpenRequestCommand(requestId: string): string {
  return `get_request ${JSON.stringify({ requestId })}`;
}

/**
 * HAC-212 (task #495): the line a request's story gets each time Hachi sends an MCP agent's wake again because nobody opened
 * the request (the cloud's wake-resend.ts; the same line again moves its time, it is never a second line). Its exact text is
 * the contract the apps read, as "Used skill:" is; an app from before shows it as it is.
 */
export const WAKE_NUDGE_LINE = "Hachi nudged it again";
/** HAC-212: a request with a nudge that is still not opened this long after it was made reads "isn't answering" in the apps. */
export const WAKE_NUDGE_NOTICE_MS = 6 * 60_000;

/**
 * Text for a Raft event's line: one plain line. HAC-148 (task #417 review): sanitizeLine leaves Unicode's line and
 * paragraph separators (U+2028/9) and invisible formatting (bidi overrides and isolates, zero-width characters, BOM:
 * \p{Cf}, as cleanAgentName drops them); a chat title the other side chose could break the line or turn it around.
 */
function eventLine(s: string, max: number): string {
  return sanitizeLine(s.replace(/[\p{Zl}\p{Zp}]/gu, " ").replace(/\p{Cf}/gu, ""), max);
}

/** The owner's name as a Raft event's summary says it: one plain line, no markup or mentions, or "The owner". */
export function ownerLabelForEvent(ownerName: string | null): string {
  return eventLine(ownerName ?? "", 60).replace(/[\[\]()<>*_`~|\\#!@:]/g, "").replace(/ {2,}/g, " ").trim() || "The owner";
}

/**
 * HAC-148, task #417 (2026-12-08): how the owner ended an agent's draft, told to the agent that wrote it in one Raft
 * agent event (draftOutcomeEventSummary). Hachi's own agent (and its pups) hears it through its log (tellHachiOutcome) and
 * gets none; an agent connected over MCP gets none (its wake-up opens a request, it says no news). The payload: the type,
 * the request id and the outcome, nothing else; externalEventId one per draft (draftOutcomeEventID), so Raft dedupes a retry.
 */
export const DRAFT_OUTCOME_EVENT_TYPE = "draft_outcome";
/**
 * How an ask (send-card.ts: an agent's written draft, drq_, or its approval request, apr_) ended, as the event tells its
 * agent: DRAFT_OUTCOMES (discarded: a person refused it), executed (a request that sends nothing, such as a reaction, was
 * done), failed (it did not go out, or it is not known whether it did; it waits to be sent again and a later event tells
 * how it ended), replaced (a newer one in the chat took its place), file_gone (its file is no longer on the owner's
 * computer). Nothing was sent but with sent, sent_edited and executed. Told once the end can no longer be undone.
 * DRAFT_OUTCOMES stays as it is: draftHistory counts those, and Hachi's own agent keeps them (its log).
 * ASK_EVENT_OUTCOMES is made in shapes-made.ts, from DRAFT_OUTCOMES and the four ends only an ask has (shapes.ts
 * ASK_EVENT_OWN_OUTCOMES).
 */
export { ASK_EVENT_OUTCOMES } from "./shapes-made.ts";
export type AskEventOutcome = (typeof ASK_EVENT_OUTCOMES)[number];
export const draftOutcomeEventPayload = object({ type: literal(DRAFT_OUTCOME_EVENT_TYPE), requestId: askID, outcome: enumOf(ASK_EVENT_OUTCOMES) });
export type DraftOutcomeEventPayload = Infer<typeof draftOutcomeEventPayload>;
/** A queued outcome event lives a day at Raft (an agent asleep that long has newer things to read). */
export const DRAFT_OUTCOME_EVENT_TTL_SECONDS = 24 * 3600;
/** One event per end, so Raft drops a retry of it; a failure has its own, since the ask waits on and ends again later. */
export function draftOutcomeEventID(requestId: string, outcome?: AskEventOutcome): string {
  return outcome === "failed" ? `${requestId}:failed` : `${requestId}:outcome`;
}

/**
 * HAC-148 (approved: "who / channel / subject, never the body"): what the owner's page knows of the chat a draft was
 * for, sent with mark_draft_sent and discard_draft (`about`, optional: an older page sends none) only to word the outcome
 * event. `who`: the chat's title or the person on the email; `channel`: the service ("WhatsApp", "Gmail"); `subject`: an
 * email thread's subject only. The cloud never keeps it in the clear (sealed with the outcome until the event went).
 */
export const DRAFT_ABOUT_CHANNEL_MAX = 40;
export const draftOutcomeAbout = object({
  who: optional(string({ min: 1, max: MAX_TITLE_LENGTH })),
  channel: optional(string({ min: 1, max: DRAFT_ABOUT_CHANNEL_MAX })),
  subject: optional(string({ min: 1, max: MAX_TITLE_LENGTH })),
});
export type DraftOutcomeAbout = Infer<typeof draftOutcomeAbout>;

/** One part of an outcome line: one plain line, no markup, mentions or quotes ("" when nothing is left). */
function eventPart(s: string | undefined, max: number): string {
  return eventLine(s ?? "", max).replace(/[\[\]()<>*_`~|\\#!@:"]/g, "").replace(/ {2,}/g, " ").trim();
}

/**
 * HAC-148, task #417: the outcome event's line. Facts only (task #382, "tools not instructions"): what the owner did, to
 * whom and where, never the draft's or the sent text, and never what the agent should do about it. The request id first
 * (task #295: Raft's inbox list cuts at about 80 characters). Any part of `about` may be missing; the line then leaves it out.
 * sent_edited points at read_chat {chatID} (the chatID the agent had from draft_reply or get_draft_request: the line and
 * the payload carry no chat id, the cloud keeps it sealed): the request's own get_draft_request answers only while it
 * waits, and the cloud keeps no text. owner_replied says "replied without your draft", not "wrote their own reply": the
 * owner may have replied with another agent's draft or message (history's ownerReplied, protocol agent.ts; task #417 review).
 * `fromGmail`: the owner sent the draft's mirror from Gmail itself (cloud sentFromGmail, task #356); it may have been changed
 * there unseen, so the line says where it was sent, not "as you wrote it". An approval request's (apr_) line says "your
 * message"; one that sends nothing is "your request" (executed). `ask` is what it asked for, when it is no message: a
 * reaction, or another request; its line then says "done", not "sent". `mayHaveSent`: a failure whose answer was lost (it may
 * have gone), so the agent never takes it as not sent; and the end of such a one (a person refused it, or a newer one took its place), which never says "Nothing was sent".
 */
export function draftOutcomeEventSummary(ownerName: string | null, requestId: string, outcome: AskEventOutcome, about?: DraftOutcomeAbout | null, opts?: { fromGmail?: boolean; mayHaveSent?: boolean; ask?: "message" | "reaction" | "request" }): string {
  if (!parse(askID, requestId).ok) throw new Error("invalid ask id");
  const owner = ownerLabelForEvent(ownerName);
  const who = eventPart(about?.who, 60);
  const channel = eventPart(about?.channel, DRAFT_ABOUT_CHANNEL_MAX);
  const subject = eventPart(about?.subject, 80);
  const where = [channel, subject ? `"${subject}"` : ""].filter(Boolean).join(" · ");
  const to = `${who ? ` to ${who}` : ""}${where ? ` (${where})` : ""}`;
  const id = `HACHI ${requestId}:`;
  const head = `${id} ${owner}`;
  // An approval request (apr_) is a message the agent asked to send (or a request that sends nothing: executed).
  const what = requestId.startsWith("apr_") ? (opts?.ask ?? "message") : "draft";
  const sends = what === "draft" || what === "message";
  const did = sends ? "sent" : "done";
  const nothing = `Nothing was ${did}.`;
  const ended = opts?.mayHaveSent ? `${sends ? "A send of it" : "A try"} before that got no answer from the computer: it may have been ${did}.` : nothing;
  const lines: Record<AskEventOutcome, string> = {
    sent: opts?.fromGmail ? `${head} sent your ${what}${to} from Gmail.` : `${head} sent your ${what}${to} as you wrote it.`,
    sent_edited: `${head} edited your ${what}, then sent it${to}. read_chat {chatID} shows what was sent.`,
    discarded: `${head} ${what === "draft" ? "discarded" : "refused"} your ${what}${to}. ${ended}`,
    owner_replied: `${head} replied${to} without your ${what}.`,
    executed: `${head} approved your ${sends ? "request" : what}${to}, and it was done.`,
    failed: opts?.mayHaveSent ? `${head}'s computer did not say whether your ${what}${to} was ${did}: it may have been. It waits for the owner.` : `${head} could not ${sends ? "send" : "carry out"} your ${what}${to}. It waits to be ${sends ? "sent" : "tried"} again.`,
    replaced: `${id} a newer one${to} took the place of your ${what}. ${ended}`,
    file_gone: `${head}'s computer no longer has the file of your ${what}${to}. ${nothing}`,
  };
  return lines[outcome].slice(0, RAFT_EVENT_SUMMARY_MAX);
}

