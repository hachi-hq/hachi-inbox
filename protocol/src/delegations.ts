// "Delegate a message to an agent as a Raft task" (decided 2026-10-29): the owner hands
// a chat (an email that needs some work done, say) to one of the Raft server's agents (the same
// allowlist as drafts, Settings > Agents). The agent creates a task in the Raft channel the owner
// named, claims it, and reports the task's number; the chat itself is done (marked read at once)
// and the owner follows the task in Raft. Delegation is not a reply: the agent sends nothing in the
// chat for it.
//
// Like drafts, the cloud room keeps only the request's metadata (its id, the chat id sealed, the
// agent's id, the channel's name, the status, the task number, times, an error code or the agent's
// short reason); the owner's instruction lives on the owner's computer (the connector's request
// store, the draft_store_* actions) and passes through the cloud only to the agent that was asked.
// The agent is told through a Raft agent event that names nothing but the request id
// (delegationEventSummary, delegationEventPayload).
//
// An agent connected over remote MCP (Grok Bot, mcp-agents.ts) has no Raft channel: it does the task
// in its own app and reports its progress instead of a task number (`work`: working, then done or
// failed, with a short note). Its request has no `channel`, and its wake-up names only the id.
import { boolean, enumOf, integer, isoDateTime, literal, nullable, object, optional, parse, string, text, type Infer } from "./schema.ts";
import { errorBody } from "./error-schema.ts";
import { AGENT_REQUEST_ID_MAX, AGENT_REQUEST_ID_MIN, MAX_DELEGATION_REASON_INPUT, MAX_NAME_LENGTH, MAX_TITLE_LENGTH } from "./limits.ts";
import { chatID, networkName } from "./model.ts";
import { sanitizeLine } from "./textutil.ts";
import { conversationLines } from "./conversation.ts";
import { DRAFT_DELIVERIES, MAX_DRAFT_INSTRUCTION_LENGTH, RAFT_EVENT_SUMMARY_MAX, draftHistory, openRequestCommand, raftAgentID, ownerLabelForEvent } from "./drafts.ts";

/**
 * Who can carry out a delegated task end to end today (Do a task lists only these; Draft a reply lists every allowed agent),
 * by where the agent lives (RaftAgent.provider; absent is one of the Raft server's):
 * - raft: creates and claims a task in the Raft channel the owner names (raft task create), reports with report_delegation;
 * - grok, hermes: woken with the request's id by their own route (a Grok Bot's routine mail or webhook, Hachi's plugin
 *   for Hermes), get_request, then report_task working and done or failed; each app's whole task flow runs in
 *   cloud/test/workers/mcp.spec.ts.
 * Not yet: mcp, another MCP client. It gets the same tools, but Hachi knows nothing of how it is woken or what it can do, and
 * no case runs a task through one. When such a client is named (its own provider, a tested task flow), add it here.
 * Not: manus (task #397). Hachi hands Manus a chat to draft a reply for, as a Manus task without the owner's connectors; a
 * task Manus would do on its own (its connectors, its browser) is nothing the owner approves first, so it is asked for a
 * draft only (ask_agent asks it as request_draft does).
 */
export const DELEGATION_PROVIDERS = ["raft", "grok", "hermes", "hachi"] as const;

/** Whether this agent can take a delegated task (DELEGATION_PROVIDERS). */
export function takesTasks(agent: { provider?: string | null }): boolean {
  return (DELEGATION_PROVIDERS as readonly string[]).includes(agent.provider ?? "raft");
}

/** An agent that was asked has this long to report the task; then the request expires. */
export const DELEGATION_DEADLINE_MS = 30 * 60_000;
/** The owner's instruction (what the task is): the same bounds as a draft's. */
export const MAX_DELEGATION_INSTRUCTION_LENGTH = MAX_DRAFT_INSTRUCTION_LENGTH;
/** Requests the owner still has to look at (pending, failed, expired) per room. */
export const MAX_ACTIVE_DELEGATIONS = 50;
/** Requests list_delegations shows at once (the open ones and the tasks created, newest first). */
export const MAX_SHOWN_DELEGATIONS = 200;
/** Channels the owner used before, kept per owner (most recent first). */
export const MAX_RECENT_CHANNELS = 20;
/** The agent's own reason when it could not create the task (cut, one clean line). */
export const MAX_DELEGATION_REASON_LENGTH = 200;
/** A Raft channel name, "#" included. */
export const MAX_CHANNEL_LENGTH = 81;
/** Per agent per minute (the cloud's caps on the agent actions). */
export const DELEGATION_GET_PER_MINUTE = 30;
export const DELEGATION_REPORT_PER_MINUTE = 10;

/**
 * pending: asked, waiting for the agent's report. created: the agent made the task (its number is
 * here). failed: the agent could not create it (its reason), or Raft would not take the request.
 * expired: no report within the deadline. cancelled: the owner stopped it while it was pending.
 * dismissed: the owner put a finished one aside (or a new request for the chat replaced it).
 */
export const DELEGATION_STATUSES = ["pending", "created", "failed", "expired", "cancelled", "dismissed"] as const;
export type DelegationStatus = (typeof DELEGATION_STATUSES)[number];
/** Shown in the conversation (and created ones as "Delegated" in the chat list) until dismissed or replaced. */
export const SHOWN_DELEGATION_STATUSES = ["pending", "created", "failed", "expired"] as const satisfies readonly DelegationStatus[];
/** Still something for the owner to act on (counted against MAX_ACTIVE_DELEGATIONS; the instruction is still on the computer). */
export const OPEN_DELEGATION_STATUSES = ["pending", "failed", "expired"] as const satisfies readonly DelegationStatus[];
export function isShownDelegationStatus(s: unknown): s is (typeof SHOWN_DELEGATION_STATUSES)[number] {
  return typeof s === "string" && (SHOWN_DELEGATION_STATUSES as readonly string[]).includes(s);
}
export function isOpenDelegationStatus(s: unknown): s is (typeof OPEN_DELEGATION_STATUSES)[number] {
  return typeof s === "string" && (OPEN_DELEGATION_STATUSES as readonly string[]).includes(s);
}

/** What an agent connected over MCP says about the task it took on (its report_task tool). */
export const DELEGATION_WORK_STATES = ["working", "done", "failed"] as const;
export type DelegationWorkState = (typeof DELEGATION_WORK_STATES)[number];
export const delegationWork = object({
  state: enumOf(DELEGATION_WORK_STATES),
  /** The agent's short note (cleaned like a reason). */
  note: optional(string({ min: 1, max: MAX_DELEGATION_REASON_LENGTH })),
  at: isoDateTime(),
});
export type DelegationWork = Infer<typeof delegationWork>;

/** A delegation request id, minted by the cloud. */
export const delegationRequestID = string({ min: AGENT_REQUEST_ID_MIN, max: AGENT_REQUEST_ID_MAX, pattern: /^dlg_[A-Za-z0-9_-]+$/, format: "delegation-request-id" });
export const delegationInstruction = text({ min: 1, max: MAX_DELEGATION_INSTRUCTION_LENGTH });

/**
 * A Raft channel as J-Inbox names it: "#" and 1-80 letters or digits (any script), "_", "-" or ".",
 * starting with a letter or digit. No spaces, no thread suffix, nothing that could be a path.
 */
export const CHANNEL_PATTERN = /^#[\p{L}\p{N}][\p{L}\p{N}_.-]{0,79}$/u;
export const raftChannel = string({ min: 2, max: MAX_CHANNEL_LENGTH, pattern: CHANNEL_PATTERN, format: "raft-channel" });

/**
 * What the owner typed ("GARAGE", "#GARAGE", " #garage ") as "#name", or null when it is not a
 * channel name. Case is kept (Raft shows the name as it was made).
 */
export function normalizeChannel(input: unknown): string | null {
  if (typeof input !== "string") return null;
  const v = input.normalize("NFC").trim().replace(/^#+/, "");
  const name = `#${v}`;
  return CHANNEL_PATTERN.test(name) && name.length <= MAX_CHANNEL_LENGTH ? name : null;
}

/** The same channel, whatever the case. */
export function sameChannel(a: string, b: string): boolean {
  return a.toLowerCase() === b.toLowerCase();
}

/** A Raft task number (as `raft task create` prints it: #N). */
export const taskNumber = integer({ min: 1, max: 100_000_000 });
export const delegationTask = object({ number: taskNumber, channel: raftChannel });
export type DelegationTask = Infer<typeof delegationTask>;

/**
 * The agent's reason when it could not create the task: one line, no controls, no bidi or
 * zero-width tricks, at most MAX_DELEGATION_REASON_LENGTH. Empty when nothing is left.
 */
export function cleanDelegationReason(s: unknown): string {
  if (typeof s !== "string") return "";
  const noTricks = s.replace(/[​-‏‪-‮⁠-⁩﻿]/g, "");
  return sanitizeLine(noTricks, MAX_DELEGATION_REASON_LENGTH);
}
/** What the agent may send as `error` (cleaned and cut to MAX_DELEGATION_REASON_LENGTH before it is kept). */
export const delegationReason = text({ min: 1, max: MAX_DELEGATION_REASON_INPUT });
/** report_delegation's `work` as an MCP agent sends it (the note is cleaned and cut before it is kept). */
export const delegationWorkReport = object({ state: enumOf(DELEGATION_WORK_STATES), note: optional(delegationReason) });

/** A delegation request as the owner's web page sees it. The cloud keeps none of `instruction`. */
export const delegationMeta = object({
  requestId: delegationRequestID,
  chatID,
  agent: object({ id: raftAgentID, name: nullable(string({ min: 0, max: MAX_NAME_LENGTH })) }),
  /** Where the owner asked for the task. Absent for an agent connected over MCP (it works in its own app). */
  channel: optional(raftChannel),
  status: enumOf(DELEGATION_STATUSES),
  createdAt: isoDateTime(),
  updatedAt: isoDateTime(),
  /** When a pending request expires. */
  deadline: isoDateTime(),
  delivery: optional(enumOf(DRAFT_DELIVERIES)),
  /** created: the task the agent reported (its channel may be written differently). */
  task: optional(delegationTask),
  /** failed by the agent: its own short reason ("not a member of #garage"). */
  reason: optional(string({ min: 1, max: MAX_DELEGATION_REASON_LENGTH })),
  /** failed because Raft would not take the request (the agent is gone, denied ...). */
  error: optional(errorBody),
  /**
   * An agent connected over MCP: its last progress report (created while working or done; failed by it). A Raft agent's
   * (HAC-126): only on the last frame of an ask's task it ended as handled (dismissed, done, its last note).
   */
  work: optional(delegationWork),
  /** When the agent first read the request (it picked it up). Absent: it never did. */
  openedAt: optional(isoDateTime()),
});
export type DelegationMeta = Infer<typeof delegationMeta>;

export const delegationView = object({
  ...delegationMeta.shape,
  /** The owner's instruction, read from the owner's computer while the request is open (absent while it is offline, and once the task exists in Raft or the agent is done with it). */
  instruction: optional(delegationInstruction),
});
export type DelegationView = Infer<typeof delegationView>;

/** The Raft agent event's payload: the request id and nothing else. */
export const DELEGATION_EVENT_TYPE = "delegation_request";
export const delegationEventPayload = object({ type: literal(DELEGATION_EVENT_TYPE), requestId: delegationRequestID });
export type DelegationEventPayload = Infer<typeof delegationEventPayload>;

/**
 * The Raft agent event's summary: who asked, the request id and the command that opens it (the agent
 * sees this line), never the chat, the channel, the instruction or any chat text. 2026-12-07 (task #382):
 * tools, not instructions: what report_delegation takes, no Raft CLI and no rule sentences.
 */
export function delegationEventSummary(ownerName: string | null, requestId: string, service?: string): string {
  if (!parse(delegationRequestID, requestId).ok) throw new Error("invalid delegation request id");
  const who = ownerLabelForEvent(ownerName);
  // Task #295 (HAC-91): the request id first (Raft's inbox list shows about 80 characters).
  const s = `HACHI ${requestId}: ${who} delegated a task to you. Open it now: \`${openRequestCommand(service, "get_delegation_request", requestId)}\`. It carries the chat and the owner's words; report_delegation takes the Raft task you opened for it, or why there is none.`;
  return s.slice(0, RAFT_EVENT_SUMMARY_MAX);
}

/**
 * What a Raft agent is told about a hand-over Hachi made on its own (dynamic delegation, triage.ts):
 * get_delegation_request's `next`. Where the task goes: the channel the request names, or, when it names
 * none, a channel the agent picks (the owner's setting has no channel and they have no earlier task to
 * take one from; as an ask's task, asks.ts askNext: its report names the channel it used); the chat's task of the
 * same agent from an earlier message, when it has one (`earlier`). And what draft_reply does. Absent from the owner's
 * own delegation. 2026-12-07 (task #382): facts about the tools only (no Raft CLI, no rules, no coaching); new
 * hand-offs Hachi makes on its own go out as asks (asks.ts askNext), this stays for requests still in flight.
 */
export function delegationNext(o: { channel?: string | null; auto: boolean; earlier?: { number: number; channel: string } | null }): string | null {
  if (!o.auto) return null;
  const where = o.channel ? `The owner named ${o.channel} for it.` : "The owner named no channel for it.";
  // 2026-11-17: a chat whose sender writes again after the owner sent the draft is handed over again (the
  // last hand-off ended with the draft); its earlier task is named, as a fact.
  const earlier = o.earlier
    ? `This chat already has your task #${o.earlier.number} in ${o.earlier.channel} from an earlier message: report_delegation {requestId, task: {number: ${o.earlier.number}, channel: "${o.earlier.channel}"}} links this request to it.`
    : null;
  // Task #45 (2026-11-18, faster hand-offs): the chat comes with the request (conversation), and Hachi shows the
  // owner that the agent picked it up.
  return [
    "Hachi handed you this chat on its own (dynamic delegation): the owner has not seen the message yet. Hachi has shown the owner that you picked it up.",
    "The chat's latest messages are in conversation (oldest first); read_chat {chatID} has older ones, or the chat when conversation is absent.",
    ...(earlier ? [earlier] : []),
    "The tools:",
    "draft_reply {chatID, text}: a reply in the owner's voice and the chat's language; the owner sees it in the chat and decides whether to send it.",
    `report_delegation {requestId, task: {number, channel}}: the Raft task you opened for it; Hachi shows it on the chat. ${where} report_delegation {requestId, error}: why there is none.`,
  ].join(" ");
}

/** get_delegation_request's answer (the agent that was asked, while pending). */
export const delegationRequestForAgent = object({
  requestId: delegationRequestID,
  chatID,
  network: nullable(networkName),
  chatTitle: nullable(string({ min: 0, max: MAX_TITLE_LENGTH })),
  instruction: delegationInstruction,
  /** Where the task goes. Absent (added 2026-11-17) from a dynamic delegation whose owner named none: `next` says to pick one. */
  channel: optional(raftChannel),
  /** A dynamic delegation only (added 2026-11-17, delegationNext): where the task goes and how a reply comes back. */
  next: optional(string({ min: 1, max: 2000 })),
  status: literal("pending"),
  deadline: isoDateTime(),
  /** The chat's latest messages, oldest first, one line each (added 2026-11-18, conversation.ts); absent when they could not be read then. */
  conversation: optional(conversationLines),
  /** Older messages than these are there (read_chat with nextCursor... or plain read_chat for more). */
  conversationMore: optional(boolean()),
  /** How this agent's earlier drafts ended (added 2026-11-22, drafts.ts draftHistory); absent while it has none. */
  history: optional(draftHistory),
});

/**
 * report_delegation's parameters as the agent CLI may send them: `task` as an object or as JSON
 * text, its number as a number or digits, the channel with or without "#". Anything else is left
 * for the schema to refuse.
 */
export function coerceReportParams(raw: unknown): Record<string, unknown> {
  if (typeof raw !== "object" || raw === null || Array.isArray(raw)) return {};
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(raw as Record<string, unknown>)) Object.defineProperty(out, k, { value: v, enumerable: true, writable: true, configurable: true });
  let task = out.task;
  if (typeof task === "string" && task.trim().startsWith("{")) {
    try {
      task = JSON.parse(task);
    } catch {}
  }
  if (task && typeof task === "object" && !Array.isArray(task)) {
    const t = { ...(task as Record<string, unknown>) };
    if (typeof t.number === "string" && /^#?\d{1,9}$/.test(t.number.trim())) t.number = Number(t.number.trim().replace(/^#/, ""));
    if (typeof t.channel === "string") t.channel = normalizeChannel(t.channel) ?? t.channel;
    task = t;
  }
  if (task !== undefined) out.task = task;
  return out;
}

/** /live `delegation`: a request was made or changed (metadata only). */
export const DELEGATION_LIVE_TYPE = "delegation";
