// The ACTION catalogue: the single list of things anyone may ask J-Inbox to do. Used by the
// connector whitelist, the Raft agent manifest and the web API. A few (`cloud: true`, the snooze
// store and the draft requests) are answered by the cloud room itself and never sent to the
// connector as such.
import {
  array,
  assetUrl,
  boolean,
  cursor,
  enumOf,
  httpUrl,
  integer,
  isoDateTime,
  literal,
  nullable,
  object,
  optional,
  parse,
  record,
  refine,
  string,
  text,
  type Infer,
  type InferShape,
  type ObjectSchema,
  type Result,
  type Schema,
} from "./schema.ts";
import {
  MAX_ACCOUNTS,
  MAX_CURSOR_LENGTH,
  MAX_FILTER_IDS,
  MAX_PAGE_LIMIT,
  MAX_QUERY_LENGTH,
  MAX_REACTION_KEY_LENGTH,
  MAX_SEARCH_LIMIT,
  MAX_TITLE_LENGTH,
  MAX_SEND_TEXT_LENGTH,
  MEDIA_TIMEOUT_MS,
  REQUEST_TIMEOUT_MS,
} from "./limits.ts";
import {
  accountID,
  accountList,
  beeperHealth,
  chatID,
  chatSummary,
  emailRecipient,
  mediaHead,
  messageID,
  messageItem,
  mimeType,
  networkName,
  versionString,
} from "./model.ts";
import { errorBody } from "./error-schema.ts";
import { planKeepParams, planLimitsView } from "./plans.ts";
import { HACHI_CHAT_AT_DOCS, HACHI_CHAT_FILES_MAX, HACHI_CHAT_WITH_WHO_DOC, HACHI_CHAT_FILE_MAX_BYTES, HACHI_CHAT_IMAGE_SIDE_MAX, HACHI_CHAT_SENDS_PER_MINUTE, HACHI_CHAT_WITH_BIG_FILES_DOC, HACHI_CHAT_WITH_DIMS_DOC, HACHI_CHAT_WITH_PEOPLE_DOC, HACHI_CHAT_WITH_FILES_DOC, HACHI_CHAT_WITH_LONG_DOC, HACHI_SESSIONS_ALL_DOC, MAX_HACHI_SESSIONS_PER_PUP, MAX_PUPS, hachiChatAt, hachiChatPerson, hachiChatRequestID, hachiChatFileDims, hachiChatTextOrNone, hachiChatView, hachiPupView, hachiSessionID, hachiSessionTitle, hachiSessionView, pupFilePath, pupFilesList, pupConfig, pupID, pupInstructions, pupName, avatarCode, avatarCodeOrNone } from "./hachi-chat.ts";
import { oauthToken } from "./gmail.ts";
import { MAIL_FOLDERS, MAIL_LABELS, MAIL_LABEL_OPS, mailInboxSettings, mailInboxShown } from "./mail.ts";
import { MAIL_RECIPIENTS_DEFAULT, MAIL_RECIPIENTS_MAX, MAX_EMAIL_FILES, MAX_MAIL_RECIPIENT_QUERY, mailDraftID, mailDraftText, mailDraftView, mailFileRef, mailRecipient, mailRecipients, mailSubject } from "./mail-compose.ts";
import { MAX_SNOOZES, snoozeItem } from "./snooze.ts";
import {
  MAX_ACTIVE_DRAFTS,
  MAX_DRAFT_AGENTS,
  MAX_DRAFT_FINAL_LENGTH,
  MAX_DRAFT_READ,
  draftInstruction,
  draftOutcomeAbout,
  draftRequestID,
  draftText,
  draftView,
  raftAgentID,
  raftAgentsResult,
  storedDraft,
  storedRequestID,
} from "./drafts.ts";
import { MAX_RECENT_CHANNELS, MAX_SHOWN_DELEGATIONS, delegationInstruction, delegationRequestID, delegationView, raftChannel } from "./delegations.ts";
import { MAX_TRIAGE_BACKFILL, MAX_TRIAGE_CATEGORIES, MAX_TRIAGE_ITEMS, MAX_TRIAGE_PINS, TRIAGE_CATEGORY_TIMEOUT_MS, triageKeyState, triageOwnKey, triageBackfill, triageCategory, triageCategoryChoice, triageCategoryDraft, triageCategoryDraftParams, triageCategoryID, triageCategoryItem, triageCategorySave, triageLabel, triagePin, triagePinBefore, triagePinTarget, triageRules, triageSettings, triageUsage, triageView, triageRouting, triageRoutingView, triageRouteView, triageOverride, triageOverrideSave, triageOverrideSaveProblem, triageOverrideSaved, triageApprove, triageApproved, triageApprovalDeleted } from "./triage.ts";
import { MAX_LIST_READ_MARKS, MAX_READ_MARKS, MAX_READ_MARKS_PER_SET, listReadMark, readMark } from "./read-marks.ts";
import { MAX_PUP_TEMPLATES, pupTemplateID, pupTemplateLang, pupTemplateView } from "./pup-templates.ts";
import { MAX_VAULT_FILE_BYTES, MAX_VAULT_IMPORT_BYTES, MAX_VAULT_IMPORT_ROWS, MAX_VAULT_INLINE_PULL_BYTES, MAX_VAULT_TEXT_PUSH_BYTES, VAULT_FILE_KIND, vaultCard, vaultDeleteResult, vaultID, vaultImportParams, vaultImportResult, vaultPullResult, vaultPushParams, vaultPushResult, vaultPutParams, vaultPutResult, vaultSearchParams, vaultSearchResult } from "./vault.ts";
import { ARTIFACT_BASE_DOCS, ARTIFACT_FORMS_GET_DOCS, ARTIFACT_FORM_DOCS, ARTIFACT_FORM_UPDATE_DOCS, ARTIFACT_PAGE_DOCS, MAX_ARTIFACT_FILE_BYTES, MAX_ARTIFACT_FORM_FIELDS, MAX_ARTIFACT_NOTE, artifactCreateParams, artifactFileIndex, artifactFilesCheck, artifactFormChange, artifactFormSaveCheck, artifactGetParams, artifactGetResult, artifactID, artifactListParams, artifactListResult, artifactRequestCheck, artifactUpdateParams, artifactVersionNumber, artifactWriteResult, deleteHachiArtifactResult, getHachiArtifactFormResult, hachiArtifactView, listHachiArtifactsResult, saveHachiArtifactFormResult } from "./artifacts.ts";
import { listHachiContextResult } from "./hachi-context.ts";
import { aiConsentSet, aiConsentView } from "./ai-consent.ts";
import { ASK_FILES_MAX, QUESTION_PARTS_MAX, SKILL_EDIT_CHOICES, answerPartText, answerText, docusignDraftView, memoryAskID, questionChoice, questionID, requestStory, handoffQuestionID, signInQuestionID, storyRequestID } from "./stories.ts";
import { chatLastAgent, taskReportID } from "./asks.ts";
import { MAX_STORED_UPLOADS, MAX_UPLOAD_BYTES, MAX_UPLOAD_CHUNKS, fileName, uploadApprovalID, uploadChunkData, uploadID, uploadInfo, uploadOwner } from "./uploads.ts";
import { syncPullParams, syncPullResult } from "./sync.ts";
import { HACHI_AGENT_LEVELS, HACHI_MODELS, HACHI_MEMORY_ENTRY_SECTIONS, HACHI_MEMORY_NOTES, hachiMemoryOwn, HACHI_SCREEN_OPS, HACHI_SCREEN_TIMEOUT_MS, HACHI_SIGN_IN_OPS, HACHI_SIGN_IN_TIMEOUT_MS, hachiScreenLink, hachiSignInValues, hachiSignInView, signInStep, MAX_HACHI_MEMORY_KEY, MAX_HACHI_MEMORY_TEXT, agentTest, hachiAgentState, hachiDreams, hachiMemory, HACHI_ROUTINE_OPS, hachiRoutineID, hachiRoutineTime, hachiRoutines, hachiUsage, timeZoneName, isMcpAgentID, mcpAgentID, mcpAgentName, mcpAgentView, mcpAgentsResult, manusApiKey, webhookKey } from "./mcp-agents.ts";
import { toolID, toolsView } from "./tools.ts";
import { HACHI_HANDOFF_OPS, hachiHandoffView, webAppConnectResult, webAppFinishResult, webAppID, webAppsView } from "./web-apps.ts";
import { dsDraftID } from "./docusign.ts";
import { anySkillID, skillID, skillsView } from "./skills.ts";
import { PUP_SKILLS_MAX, SKILL_EDIT_CHANGES_MAX, SKILL_EDIT_TEXT_MAX, SKILL_FILES_MAX, customSkillFiles, customSkillID, editableSkillID, pupSkillFiles, pupSkillID, pupSkillsView, skillEditChange, skillEditWhy, skillUploadFile } from "./custom-skills.ts";
import { CHAT_APP_KEYS, CHAT_APP_NAMES, SIGNIN_RESPONSE_MAX_HEADERS, SIGNIN_RESPONSE_PART_BASE64, chatApp, chatLoginFields, chatLoginSessionID, chatLoginState, connectableChatApp, loginFlowID, loginStepID, signinFields, signinHeader } from "./chat-login.ts";


type Shape = Record<string, Schema<any>>;

/**
 * Task #277 (a Pup can do what Hachi Main can): ask_agent and request_draft may name one of Hachi's pups (`pup`); the ask
 * then goes to a session of that pup (a new one, or the session of the draft it replaces: Ask again) as the owner's
 * message there, and the pup's draft_reply or answer comes back under its name (draftMeta.pup). Hachi's own agent is one
 * connected over MCP (mcp:...), so a pup with any other agent id is refused here; the cloud refuses the rest (not Hachi's
 * agent, pups off, no such pup).
 */
const ASK_PUP_DOC = "Optional (task #277): the pup of Hachi's to ask (its id, from list_pups); only with Hachi's own agent id. Absent: the agent itself (Hachi Main for Hachi).";
const askPupCheck = (p: { agentID: string; pup?: string | undefined; files?: string[] | undefined }): string | null =>
  p.pup !== undefined && !isMcpAgentID(p.agentID) ? "pup is for Hachi's own agent only: leave pup out for this agent" : p.pup !== undefined && p.files?.length ? "files can't go with pup: a pup's ask is a message in its conversation, which has no files from the ask" : null;

/**
 * read_chat's default page. Beeper answers 20 messages per /messages page (it has no limit
 * parameter), so 30 costs two history calls; callers that want one round trip ask for
 * BEEPER_MESSAGES_PAGE. The default stays 30: the web relies on it (2026-10-31).
 */
export const READ_CHAT_DEFAULT_LIMIT = 30;
/** Messages in one Beeper /messages page: read_chat with this limit (or less) is one history call. */
export const BEEPER_MESSAGES_PAGE = 20;

export interface ActionDef<P extends Shape, R> {
  readonly description: string;
  readonly params: ObjectSchema<P>;
  readonly paramDocs: { readonly [K in keyof P]: string };
  /** Applied by parseActionParams when a param is absent. */
  readonly defaults: Partial<InferShape<P>>;
  readonly result: Schema<R>;
  /** Changes state in Beeper or is visible to others. */
  readonly write: boolean;
  /** Agents must get the owner's approval before this runs. Humans in the web UI do not. */
  readonly needsApprovalForAgents: boolean;
  /** Only the owner in the web page may run it: never in the agent manifest, refused for agents. */
  readonly humanOnly?: boolean;
  /** Only the cloud itself sends it to the connector (never from the web API or agents). Implies humanOnly. */
  readonly cloudOnly?: boolean;
  /**
   * Answered by the cloud room itself (the snooze store, draft requests), never sent to the
   * connector in a `req` (not in CONNECTOR_ACTION_NAMES). Its effects on the owner's computer run
   * as ordinary connector actions (archive, mark_read, read_chat, draft_store_*).
   */
  readonly cloud?: boolean;
  /** Result is sent as `res` (metadata) followed by `chunk` frames. */
  readonly streamed: boolean;
  readonly timeoutMs: number;
  /** Per-agent cap enforced by the cloud, if any (the owner's own requests use only the overall human budget). */
  readonly rateLimitPerMinute?: number;
  /** The Beeper Client API endpoint(s) the connector calls. */
  readonly beeper: string;
  /** A check across params (e.g. text or a file), run by parseActionParams: an error message or null. */
  readonly check?: (p: InferShape<P>) => string | null;
  /**
   * Params that are still accepted (older pages and agents send them) and do nothing: the cloud drops them before the
   * computer is asked, and the agent manifest and the MCP tools leave them out (added 2026-11-19, HAC-63: list_chats and
   * unread_summary `todo`).
   */
  readonly retiredParams?: readonly (keyof P & string)[];
  /**
   * Task #356: params only the owner's own page sends (Bcc, recipients of a reply, several files, a Gmail draft to send):
   * the agent manifest and the MCP tools leave them out, and the cloud refuses an agent's call that carries one.
   */
  readonly ownerParams?: readonly (keyof P & string)[];
}

function define<P extends Shape, R, const C extends boolean | undefined = undefined>(def: ActionDef<P, R> & { cloud?: C }): ActionDef<P, R> & (C extends true ? { readonly cloud: true } : {}) {
  return def as ActionDef<P, R> & (C extends true ? { readonly cloud: true } : {});
}

const limit = (max: number) => integer({ min: 1, max });
const pageCursor = cursor(MAX_CURSOR_LENGTH);
const query = text({ min: 1, max: MAX_QUERY_LENGTH });
const idList = <T>(s: Schema<T>) => array(s, { min: 1, max: MAX_FILTER_IDS });
const sendText = text({ min: 1, max: MAX_SEND_TEXT_LENGTH });
const page = <T>(item: Schema<T>, max: number) => ({ items: array(item, { max }), hasMore: boolean(), nextCursor: nullable(pageCursor) });
/** Client-chosen key for a write. Reuse the same key when retrying; the connector then replays the first result instead of acting twice. */
/**
 * Task #140 (2026-11-24: "the settings synced between the mobile app and the web"): the owner's preferences kept
 * with the account, the same on every device. Every field is optional: set_prefs changes only those given.
 */
export const OWNER_PREFS_PINNED_MAX = 3;
const prefAgentID = string({ min: 1, max: 128 });
export const ownerPrefsFields = {
  /** The agents pinned for the Hand off form, in the order pinned. */
  pinnedAgents: optional(array(prefAgentID, { max: OWNER_PREFS_PINNED_MAX })),
  /** The agent asked last for a draft, and the one handed a task last. */
  draftAgent: optional(nullable(prefAgentID)),
  delegationAgent: optional(nullable(prefAgentID)),
  /** Which list the inbox opens with, and Unread's order. */
  defaultList: optional(enumOf(["all", "unread"] as const)),
  unreadSort: optional(enumOf(["urgent", "newest"] as const)),
  /** Whether All and Unread show Gmail's threads. */
  allShowsMail: optional(boolean()),
  unreadShowsMail: optional(boolean()),
  /**
   * The avatar of the owner's Hachi (task #238, avatarCode; null: none picked). In an answer only for a caller that asks
   * for it (OWNER_PREFS_ASKS) and only when one is picked: a page or an app from before parses the answer strictly and
   * would refuse the key, and with it every other preference.
   */
  hachiAvatar: optional(nullable(avatarCode)),
};
/**
 * What a page that knows the avatar says with get_prefs and set_prefs (`avatar: true`): the answer then carries hachiAvatar
 * when one is picked. A set_prefs that gives hachiAvatar asks too.
 */
export const OWNER_PREFS_ASKS = { avatar: optional(literal(true)) };
export const ownerPrefs = object({ ...ownerPrefsFields, /** When they last changed (null: never saved here yet). */ at: nullable(isoDateTime()) });
export type OwnerPrefs = Infer<typeof ownerPrefs>;

/** list_sent_by (HAC-109 step 5): at most this many messages in one ask. */
export const SENT_BY_ASK_MAX = 200;
/**
 * list_sent_by: who sent one message through Hachi. `wrote`: whose words they were: "person" (the sender's own, or an
 * agent's they changed before sending), "agent" (an agent's draft, or an agent's approved send, as written).
 */
export const sentBy = object({ messageID, by: hachiChatPerson, wrote: enumOf(["person", "agent"] as const) });
export type SentBy = Infer<typeof sentBy>;
export const idempotencyKey = string({ min: 8, max: 64, pattern: /^[A-Za-z0-9_-]+$/, format: "idempotency-key" });
/**
 * The cloud forwards scopeIdempotencyKey(caller, key) instead of the caller's own key, so two
 * callers (two agents, or an agent and the owner) that pick the same key never share a result.
 */
export async function scopeIdempotencyKey(caller: { type: "human" | "agent"; sub: string }, key: string): Promise<string> {
  if (!parse(idempotencyKey, key).ok) throw new Error("invalid idempotencyKey");
  if (!caller || (caller.type !== "human" && caller.type !== "agent") || typeof caller.sub !== "string" || caller.sub.length < 1 || caller.sub.length > 128) throw new Error("invalid caller");
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(`${caller.type}\u0000${caller.sub}\u0000${key}`)));
  let bin = "";
  for (const b of digest) bin += String.fromCharCode(b);
  return "s_" + btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}
/**
 * A source (Beeper, or one Gmail account) that failed while the others answered: list_chats,
 * unread_summary and search_messages over several sources return what they have and name the
 * failed ones here (e.g. a Gmail account that needs reconnecting), instead of failing as a whole.
 */
/** A To do source: "beeper", or a Gmail account's accountID (gmail:<address>). */
const olderUnreadSource = accountID;
const olderUnreadItem = object({ source: olderUnreadSource, count: nullable(integer({ min: 0, max: 1_000_000_000 })), adding: boolean(), counting: boolean() });

export const failedSource = object({ source: enumOf(["beeper", "gmail"] as const), accountID: optional(accountID), error: errorBody });
const failedSources = optional(array(failedSource, { max: MAX_ACCOUNTS + 1 }));
const recipients = (min: number) => array(emailRecipient, { min, max: 50 });

const DRAFT_RECIPIENT_MAX = 96;
const draftRecipientApp = enumOf([...Object.values(CHAT_APP_NAMES), "SMS", "RCS", "Gmail"]);
const DRAFT_RECIPIENT_PRIVATE = /[@＠<>]|:\/\/|[\u0000-\u001f\u007f-\u009f\u061c\u200e\u200f\u2028-\u202e\u2066-\u2069\p{Cs}]|\w##|(?:^|[\s,(&])![^\s:]+:[^\s,;&]+|\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b|\b[0-9a-f]{12,}\b/iu;
const DRAFT_RECIPIENT_VISIBLE = /[^\p{White_Space}\p{Cf}\p{M}\p{Default_Ignorable_Code_Point}\u2800]/u;
const DRAFT_RECIPIENT_NUMERIC = /^[+＋]?[\p{Nd}\s().\p{Pd}]+(?: \+\d+)?$/u;
// Detect local and international numbers as part of a label. Short numbers in names and the +N audience count are allowed.
const DRAFT_RECIPIENT_PHONE = /\p{Nd}(?:[\s()./\p{Pd}\p{Default_Ignorable_Code_Point}]*\p{Nd}){6}/u;

export function isDraftRecipientName(value: string): boolean {
  return [...value].length <= DRAFT_RECIPIENT_MAX && DRAFT_RECIPIENT_VISIBLE.test(value)
    && !DRAFT_RECIPIENT_PRIVATE.test(value) && !DRAFT_RECIPIENT_NUMERIC.test(value) && !DRAFT_RECIPIENT_PHONE.test(value);
}

export const draftRecipientPreviewResult = refine(
  object({ recipient: nullable(string({ min: 1, max: 2 * DRAFT_RECIPIENT_MAX })), app: nullable(draftRecipientApp) }),
  ({ recipient, app }) => {
    if (recipient === null && app === null) return null;
    return recipient !== null && app !== null && isDraftRecipientName(recipient) ? null : "expected a display name and app, or both null";
  },
);

/**
 * send_message and compose_email: a text, a file, or both. Task #356: files are attachmentId (one, as before) or attachmentIds
 * (several, gmail-compose.v1), not both; a Gmail draft sent (mailDraftId) may carry its words and files itself.
 */
const textOrFile = (p: { text?: string; attachmentId?: string; attachmentIds?: string[]; mailDraftId?: string; dropFiles?: string[] }) =>
  p.attachmentId !== undefined && p.attachmentIds !== undefined
    ? "give attachmentId or attachmentIds, not both"
    : p.dropFiles !== undefined && p.mailDraftId === undefined
      ? "dropFiles goes with mailDraftId (the draft's files)"
      : p.text === undefined && p.attachmentId === undefined && !p.attachmentIds?.length && p.mailDraftId === undefined
        ? "text is required (or attachmentId)"
        : null;
/** Task #356: several files on one email (gmail-compose.v1), each the uploadId of a finished upload of the owner's. */
const attachmentIdList = array(uploadID, { min: 1, max: MAX_EMAIL_FILES });
const ATTACHMENT_IDS_DOC = `Task #356 (gmail-compose.v1), owner only: several files to send with it, up to ${MAX_EMAIL_FILES} (each the uploadId of a finished upload; all files together at most ${MAX_UPLOAD_BYTES / (1024 * 1024)} MiB); not with attachmentId`;
const BCC_DOC = "Task #356 (gmail-compose.v1), owner only: Bcc addresses, up to 50";
const MAIL_DRAFT_SEND_DOC = "Task #356 (gmail-drafts.v1), owner only: send this Gmail draft (email_draft_save's draftId, or an agent draft's mailDraftId): it is brought up to what this send says first, keeping its files (but dropFiles), then Gmail sends it. Gone from Gmail: sent as a new email as before";
const DROP_FILES_DOC = "Task #356 (gmail-drafts.v1), owner only, with mailDraftId: files of the draft (their refs) that do not go";
const ATTACHMENT_DOC = `One file to send with it: the uploadId of a finished upload (at most ${MAX_UPLOAD_BYTES / (1024 * 1024)} MiB). Owner only, from the HACHI web page; agents attach files to a draft instead (draft_reply attachmentId)`;
/** compose_email: an agent may attach its own upload; the owner sees the file on the approval before it goes (task #47). */
/**
 * HAC-83: how an email's text is written (protocol email-markdown.ts has the rules: the connector makes the email's text and HTML
 * parts with them, and the owner's page shows and edits the text with them).
 */
const EMAIL_MARKDOWN_DOC =
  "In Gmail it is Markdown, sent as a formatted email: **bold**, *italic*, bullet lists (- item) and numbered lists (1. item), links [words](https://...) and bare https://, http:// or mailto: addresses; a single newline is a line break, a blank line starts a new paragraph. Nothing else is formatting: headings, code, quotes, tables, pictures and HTML are sent as the characters you typed, so leave them out";
const EMAIL_ATTACHMENT_DOC = `One file to send with it: the uploadId of a finished upload (at most ${MAX_UPLOAD_BYTES / (1024 * 1024)} MiB). Agents: your own upload (upload_file, or upload_begin / upload_chunk / upload_commit); the owner sees the file on the approval before the email goes, and it is kept on their computer while the approval waits (at most 7 days)`;

const IDEMPOTENCY_DOC = "Optional key (8-64 of A-Z a-z 0-9 _ -). Send the same key when you retry after TIMEOUT or UNKNOWN_OUTCOME so it is not done twice";
const ARRAY_DOC = " (JSON array: pass it with --data-json, raft --param is text-only)";

/** search_messages' `recent` (task #290): one of the newest Gmail threads: its chat, its subject, who the newest email is from, and when. */
export const SEARCH_RECENT_MAX = 10;
export const SEARCH_RECENT_NOTE = "Search matches the words literally. No message has these words. recent lists the newest emails.";
const searchRecentMail = object({ chatID, subject: string({ min: 0, max: MAX_TITLE_LENGTH }), from: optional(string({ min: 1, max: 200 })), date: optional(isoDateTime()) });

export const ACTIONS = {
  status: define({
    description: "Is the owner's computer online, are its chat apps healthy, and which chat networks are connected (use networks, not accounts, for the platform list).",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({
      online: boolean(),
      lastSeenAt: nullable(isoDateTime()),
      connectorVersion: nullable(versionString),
      beeper: nullable(beeperHealth),
      accounts: accountList,
      /**
       * Chat networks the owner can use, e.g. ["iMessage", "Twitter/X", "WhatsApp"]. Built from the
       * accounts plus the networks on recent chats (by accountID): GET /v1/accounts has no
       * iMessage account and names some networks differently ("X" vs "Twitter/X").
       */
      networks: optional(array(networkName, { max: 50 })),
    }),
    write: false,
    needsApprovalForAgents: false,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "GET /v1/info, GET /v1/accounts, GET /v1/chats (first page, for networks)",
  }),

  list_chats: define({
    description:
      "List chats across all networks (Gmail threads too, network Gmail), most recent first. Filter by network, unread, pinned, inbox or a search query. Page with cursor. If one source fails (e.g. a Gmail account needs reconnecting) the others still answer and failedSources names it.",
    params: object({
      network: optional(networkName),
      accountIDs: optional(idList(accountID)),
      unreadOnly: optional(boolean()),
      pinnedOnly: optional(boolean()),
      inbox: optional(enumOf(["primary", "low-priority", "archive"] as const)),
      type: optional(enumOf(["single", "group", "any"] as const)),
      query: optional(query),
      limit: optional(limit(MAX_PAGE_LIMIT)),
      cursor: optional(pageCursor),
      source: optional(enumOf(["beeper", "gmail"] as const)),
      todo: optional(boolean()),
      mailFolder: optional(enumOf(MAIL_FOLDERS)),
      mailInbox: optional(mailInboxSettings),
    }),
    paramDocs: {
      network: "Chat network name as shown on chats, e.g. WhatsApp, Instagram, LinkedIn, Twitter/X, iMessage, Gmail (case-insensitive)",
      accountIDs: "Only these account IDs (from a chat's accountID; Gmail accounts are gmail:<address>)" + ARRAY_DOC,
      unreadOnly: "Only chats with unread messages (all inboxes, including archived and low priority, unless inbox is set)",
      pinnedOnly: "Only pinned chats",
      inbox: "primary, low-priority or archive (default: all)",
      type: "single, group or any",
      query: "Words that must appear in the chat title or network (email: in the subject)",
      limit: `Chats per page, 1-${MAX_PAGE_LIMIT} (default 25)`,
      cursor: "nextCursor from the previous page",
      source:
        "Only this source's chats (beeper or gmail; default both, merged), for a quick first page while the other source is slow. First page only: no cursor with it, and its answer has none (page the merged list instead)",
      todo: "Retired (HAC-63: To do is gone): accepted and ignored",
      mailFolder:
        "Gmail only (task #356, gmail-folders.v1): this Gmail folder's threads (inbox, starred, sent, drafts, other, spam, trash or all), of every Gmail account or of accountIDs; no other network is asked. inbox and other follow mailInbox",
      mailInbox:
        "Task #356 (gmail-folders.v1): each Gmail account's Show in Inbox setting (get_mail_inbox: accountID -> the categories shown besides Primary; an account not in it shows Primary only). With it, Gmail's part of inbox primary is each account's Inbox (in INBOX, its category Primary or shown), of inbox low-priority its Other mail (in INBOX, another category), and mailFolder inbox and other follow it",
    },
    retiredParams: ["todo"],
    defaults: { limit: 25 },
    result: object({ ...page(chatSummary, MAX_PAGE_LIMIT), failedSources }),
    check: (p) =>
      p.source !== undefined && p.cursor !== undefined
        ? "source is for the first page only: page the merged list with its cursor"
        : p.mailFolder !== undefined && p.inbox !== undefined
          ? "mailFolder is a Gmail folder of its own: leave inbox out"
          : p.mailFolder !== undefined && p.network !== undefined && p.network.toLowerCase() !== "gmail"
            ? "mailFolder is for Gmail only"
            : null,
    write: false,
    needsApprovalForAgents: false,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    // Beeper has no network or pinned filter, and account network names differ from chat network
    // names. The connector walks Beeper pages and filters itself (protocol README "Filtered paging").
    // hachi-bridged has its own pinnedOnly: the pins come whole from it, not from a scan.
    beeper: "GET /v1/chats or GET /v1/chats/search (query/inbox/type/unreadOnly; pinnedOnly on hachi-bridged), then connector-side filter on network/pinnedOnly with a wrapped cursor",
  }),

  unread_summary: define({
    description: "Every chat in the main inbox with unread messages (not archived, not low priority): who, which network, how many, and the latest message.",
    params: object({ limit: optional(limit(MAX_PAGE_LIMIT)), todo: optional(boolean()) }),
    paramDocs: { limit: `Most chats to include, 1-${MAX_PAGE_LIMIT} (default 50)`, todo: "Retired (HAC-63: To do is gone): accepted and ignored" },
    retiredParams: ["todo"],
    defaults: { limit: 50 },
    result: object({
      totalUnreadChats: integer({ min: 0, max: 1_000_000_000 }),
      totalUnreadMessages: integer({ min: 0, max: 1_000_000_000 }),
      items: array(chatSummary, { max: MAX_PAGE_LIMIT }),
      truncated: boolean(),
      /** @deprecated HAC-63 (2026-11-19): To do is gone; no connector sets it. Was: with todo, more chats had been To do than the computer kept. */
      todoFull: optional(boolean()),
      failedSources,
    }),
    write: false,
    needsApprovalForAgents: false,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    // /v1/chats/search returns Chat without preview; /v1/chats returns ChatWithPreview.
    beeper: "GET /v1/chats (ChatWithPreview, cursor+direction=before), connector keeps unreadCount>0 or isMarkedUnread, and drops archived and low-priority chats (like Beeper's inbox)",
  }),

  read_chat: define({
    description: "Read one chat: its details and messages in time order (oldest first). Use nextCursor to page further back in history.",
    params: object({ chatID, cursor: optional(pageCursor), limit: optional(limit(MAX_PAGE_LIMIT)) }),
    paramDocs: {
      chatID: "Chat ID from list_chats or unread_summary",
      cursor: "nextCursor from the previous call, to load older messages",
      limit: `Messages per page, 1-${MAX_PAGE_LIMIT} (default ${READ_CHAT_DEFAULT_LIMIT}; ${BEEPER_MESSAGES_PAGE} or fewer is the quickest)`,
    },
    defaults: { limit: READ_CHAT_DEFAULT_LIMIT },
    result: object({ chat: chatSummary, ...page(messageItem, MAX_PAGE_LIMIT) }),
    write: false,
    needsApprovalForAgents: false,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "GET /v1/chats/{chatID}, GET /v1/chats/{chatID}/messages?cursor&direction=before",
  }),

  search_messages: define({
    description: "Search messages across all networks by literal words. For Gmail the query uses Gmail search syntax (from:, subject:, has:attachment ...).",
    params: object({
      query,
      chatIDs: optional(idList(chatID)),
      accountIDs: optional(idList(accountID)),
      network: optional(networkName),
      sender: optional(enumOf(["me", "others"] as const)),
      dateAfter: optional(isoDateTime()),
      dateBefore: optional(isoDateTime()),
      limit: optional(limit(MAX_SEARCH_LIMIT)),
      cursor: optional(pageCursor),
    }),
    paramDocs: {
      query: "Words to find (all must match, any order)",
      chatIDs: "Only search these chats" + ARRAY_DOC,
      accountIDs: "Only search these accounts" + ARRAY_DOC,
      network: "Only search this network",
      sender: "me or others",
      dateAfter: "Only messages after this ISO 8601 time",
      dateBefore: "Only messages before this ISO 8601 time",
      limit: `Results per page, 1-${MAX_SEARCH_LIMIT} (default 20)`,
      cursor: "nextCursor from the previous page",
    },
    defaults: { limit: MAX_SEARCH_LIMIT },
    // Task #290 (2026-12-01: a search in Chinese found none of the owner's English emails, and the agent said there
    // was no email): to an agent whose search found nothing where Gmail was searched, the cloud adds the newest emails
    // (recent) and one line that says how the search matches (note). A fact for the agent, not a rule. Never to the owner's
    // own pages, whose schema is the one before.
    result: object({ ...page(messageItem, MAX_SEARCH_LIMIT), chats: record(chatID, chatSummary, { max: MAX_SEARCH_LIMIT }), failedSources, recent: optional(array(searchRecentMail, { min: 1, max: SEARCH_RECENT_MAX })), note: optional(string({ min: 1, max: 300 })) }),
    write: false,
    needsApprovalForAgents: false,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "GET /v1/messages/search",
  }),

  draft_reply: define({
    // HAC-148 (task #417): the last sentence is a fact the agent may use (draftOutcomeEventSummary), not a rule.
    description:
      "Draft a reply without sending it. For agents it becomes a HACHI draft card in that chat (Send / Edit / Discard for the owner, the chat goes to Unread); nothing is written into the chat app or Gmail. If the owner asked you for this chat's draft, it answers that request. To attach one file, upload it first (upload_file, or upload_begin / upload_chunk / upload_commit) and pass its uploadId as attachmentId. Fails with CONFLICT while the chat has an open draft from someone else. The owner decides whether to send. When the owner sends or discards it, a Raft agent gets a HACHI event saying so.",
    params: object({ chatID, text: sendText, attachmentId: optional(uploadID) }),
    paramDocs: {
      chatID: "Chat ID",
      text: `Draft text. ${EMAIL_MARKDOWN_DOC}. Other chats: plain text or Markdown, as before`,
      attachmentId: "Optional: one file for the owner to send with the draft, the uploadId from upload_file or upload_commit (your own upload). Kept on the owner's computer with the draft",
    },
    defaults: {},
    /** requestId (task #51): an agent's draft's own request id, for submit_draft again or delete_draft. */
    result: object({ chatID, draftSet: literal(true), requestId: optional(draftRequestID) }),
    write: true,
    needsApprovalForAgents: false,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "GET /v1/chats/{chatID} (draft must be empty, else CONFLICT), PATCH /v1/chats/{chatID} {draft:{text}}; Beeper 409/422 -> CONFLICT",
  }),

  draft_recipient_preview: define({
    description: "Resolve the recipient and chat app for an owner draft notification. Only the room can request it.",
    params: object({ chatID }),
    paramDocs: { chatID: "Chat ID of the draft" },
    defaults: {},
    result: draftRecipientPreviewResult,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "GET /v1/chats/{chatID}",
  }),

  send_message: define({
    description: "Send a text message, optionally as a reply. In a Gmail chat this is a reply in the thread (its text Markdown, sent formatted: see text): to everyone on it (reply-all), or with replyAll false to the sender only. Agents need the owner's approval.",
    params: object({
      chatID,
      text: optional(sendText),
      replyToMessageID: optional(messageID),
      idempotencyKey: optional(idempotencyKey),
      attachmentId: optional(uploadID),
      replyAll: optional(boolean()),
      to: optional(mailRecipients(1)),
      cc: optional(mailRecipients()),
      bcc: optional(mailRecipients()),
      attachmentIds: optional(attachmentIdList),
      mailDraftId: optional(mailDraftID),
      dropFiles: optional(array(mailFileRef, { min: 1, max: MAX_EMAIL_FILES * 2 })),
    }),
    paramDocs: {
      chatID: "Chat ID",
      text: `Message text; may be left out when attachmentId is given. ${EMAIL_MARKDOWN_DOC}. Other chats: plain text or Markdown, as before`,
      replyToMessageID: "Message ID to reply to",
      idempotencyKey: IDEMPOTENCY_DOC,
      attachmentId: ATTACHMENT_DOC,
      replyAll: "Gmail only (task #181): false replies to the sender alone (its Reply-To if set), no Cc; default true, everyone on the thread. Other chats: ignored",
      to: "Task #356 (gmail-compose.v1), Gmail only, owner only: the reply's To as the owner set it (then cc is the whole Cc, and replyAll is not read); absent: the thread's people as replyAll says",
      cc: "Task #356 (gmail-compose.v1), Gmail only, owner only, with to: the reply's Cc",
      bcc: BCC_DOC,
      attachmentIds: ATTACHMENT_IDS_DOC,
      mailDraftId: MAIL_DRAFT_SEND_DOC,
      dropFiles: DROP_FILES_DOC,
    },
    ownerParams: ["to", "cc", "bcc", "attachmentIds", "mailDraftId", "dropFiles"],
    defaults: {},
    result: object({ chatID, pendingMessageID: messageID }),
    write: true,
    needsApprovalForAgents: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "POST /v1/chats/{chatID}/messages; with attachmentId first POST /v1/assets/upload (multipart), then the message with attachment {uploadID, fileName, mimeType}",
    check: textOrFile,
  }),

  react: define({
    description: "Add an emoji reaction to a message, or take back the owner's own with remove=true (not for Gmail: NOT_SUPPORTED). Agents need the owner's approval.",
    params: object({ chatID, messageID, reactionKey: string({ min: 1, max: MAX_REACTION_KEY_LENGTH }), remove: optional(boolean()), idempotencyKey: optional(idempotencyKey) }),
    paramDocs: { chatID: "Chat ID", messageID: "Message ID", reactionKey: "Emoji, e.g. 👍", remove: "true to remove the owner's own reaction instead (default false)", idempotencyKey: IDEMPOTENCY_DOC },
    defaults: {},
    result: object({ chatID, messageID, reactionKey: string({ min: 1, max: MAX_REACTION_KEY_LENGTH }), removed: optional(literal(true)) }),
    write: true,
    needsApprovalForAgents: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "POST /v1/chats/{chatID}/messages/{messageID}/reactions | DELETE .../reactions/{reactionKey}",
  }),

  mark_read: define({
    description: "Mark a chat read (or unread with read=false). Agents need the owner's approval.",
    params: object({ chatID, messageID: optional(messageID), read: optional(boolean()) }),
    paramDocs: { chatID: "Chat ID", messageID: "Mark read up to this message (default: all)", read: "false to mark unread instead (default true)" },
    defaults: { read: true },
    result: object({ chatID, read: boolean() }),
    write: true,
    needsApprovalForAgents: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "POST /v1/chats/{chatID}/read or /unread",
  }),

  archive: define({
    description: "Archive a chat (or unarchive with archived=false). Agents need the owner's approval.",
    params: object({ chatID, archived: optional(boolean()) }),
    paramDocs: { chatID: "Chat ID", archived: "false to unarchive (default true)" },
    defaults: { archived: true },
    result: object({ chatID, archived: boolean() }),
    write: true,
    needsApprovalForAgents: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "POST /v1/chats/{chatID}/archive",
  }),

  pin_chat: define({
    description:
      "Pin a chat to the top of the owner's lists (or unpin it with pinned=false). It lives on the owner's computer (hachi-bridged only, pin.v1): the network is not told. Not for Gmail (NOT_SUPPORTED). Owner only.",
    params: object({ chatID, pinned: boolean() }),
    paramDocs: { chatID: "Chat ID", pinned: "true to pin, false to unpin" },
    defaults: {},
    result: object({ chatID, pinned: boolean() }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "POST /v1/chats/{chatID}/pin {pinned} (hachi-bridged's own)",
  }),

  email_label: define({
    description:
      "Task #356: star or unstar a Gmail thread, move it to Gmail's Trash or out of it, report it as spam or not spam, or move it to the Inbox (out of Trash and Spam). Each has its way back (mail.ts MAIL_LABEL_UNDO). Gmail only; a computer with gmail-folders.v1. Owner only.",
    params: object({ chatID, op: enumOf(MAIL_LABEL_OPS) }),
    paramDocs: {
      chatID: "The Gmail thread (chat ID)",
      op: "star, unstar (Gmail's STARRED), trash, untrash (Gmail's Trash), spam, not_spam (Gmail's Spam; not_spam puts it in the Inbox) or inbox (Move to Inbox: out of Trash and Spam, into the Inbox)",
    },
    defaults: {},
    /** The thread's system labels after it, as Gmail has them (mail.ts MAIL_LABELS). */
    result: object({ chatID, op: enumOf(MAIL_LABEL_OPS), mailLabels: array(enumOf(MAIL_LABELS), { max: MAIL_LABELS.length }) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 120,
    beeper: "none (Gmail users.threads.modify, users.threads.trash / untrash)",
  }),

  email_unsubscribe: define({
    description:
      "Task #356: unsubscribe from the list an email came from, from the owner's computer: RFC 8058's one-click POST to its List-Unsubscribe https link (when List-Unsubscribe-Post allows it), or the unsubscribe email to its mailto: address, sent from the thread's Gmail account. The computer reads the email's headers itself; a link that needs the owner's browser is NOT_SUPPORTED (the page opens it). Gmail only; a computer with gmail-unsubscribe.v1. Owner only.",
    params: object({ chatID, messageID, via: optional(enumOf(["one-click", "mailto"] as const)) }),
    paramDocs: {
      chatID: "The Gmail thread (chat ID)",
      messageID: "The email to unsubscribe from (its List-Unsubscribe)",
      via: "one-click or mailto (default: one-click when the email allows it, else mailto)",
    },
    defaults: {},
    result: object({ chatID, messageID, via: enumOf(["one-click", "mailto"] as const) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none (Gmail users.messages.get metadata; an https POST to the list's link, or users.messages.send)",
  }),

  email_draft_save: define({
    description:
      "Task #356: save what the owner's composer holds as a real Gmail draft, a reply in a thread (chatID) or a new email (accountID): made the first time (no draftId), brought up to date after (draftId). The draft keeps its files but dropFiles, and takes the new uploads (attachmentIds: used up, the files are the draft's now). A computer with gmail-drafts.v1. Owner only.",
    params: object({
      accountID: optional(accountID),
      chatID: optional(chatID),
      draftId: optional(mailDraftID),
      replyToMessageID: optional(messageID),
      replyAll: optional(boolean()),
      to: optional(mailRecipients()),
      cc: optional(mailRecipients()),
      bcc: optional(mailRecipients()),
      subject: optional(mailSubject),
      text: optional(mailDraftText),
      attachmentIds: optional(attachmentIdList),
      dropFiles: optional(array(mailFileRef, { min: 1, max: MAX_EMAIL_FILES * 2 })),
    }),
    paramDocs: {
      accountID: "A new email: the Gmail account it is from (gmail:<address>); not with chatID",
      chatID: "A reply: the Gmail thread (chat ID); not with accountID",
      draftId: "The draft to bring up to date (absent: a new draft). Gone from Gmail: NOT_FOUND (save again without it)",
      replyToMessageID: "A reply: the email it answers (default the thread's newest)",
      replyAll: "A reply without to: false to the sender only, else everyone on the thread (as send_message)",
      to: "Recipients (a reply: absent is the thread's people as replyAll says)" + ARRAY_DOC,
      cc: "Cc" + ARRAY_DOC,
      bcc: "Bcc" + ARRAY_DOC,
      subject: "Subject (a reply: absent is Re: the thread's)",
      text: `The words so far (may be empty). ${EMAIL_MARKDOWN_DOC}`,
      attachmentIds: `New files for the draft, up to ${MAX_EMAIL_FILES} (finished uploads of the owner's)` + ARRAY_DOC,
      dropFiles: "Files of the draft (their refs) to take off" + ARRAY_DOC,
    },
    defaults: {},
    result: mailDraftView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 120,
    beeper: "none (Gmail users.drafts.create / users.drafts.update; users.drafts.get and attachments for the files it keeps)",
    check: (p) =>
      (p.accountID === undefined) === (p.chatID === undefined)
        ? "give accountID (a new email) or chatID (a reply), one of them"
        : p.accountID !== undefined && !/^gmail:[^\s:]+$/.test(p.accountID)
          ? "accountID must be a Gmail account (gmail:<address>)"
          : p.chatID !== undefined && !p.chatID.startsWith("gmail:")
            ? "chatID must be a Gmail thread"
            : p.dropFiles !== undefined && p.draftId === undefined
              ? "dropFiles goes with draftId"
              : null,
  }),

  email_draft_get: define({
    description:
      "Task #356: one Gmail draft as the composer resumes it: by its id (accountID and draftId), or a thread's newest draft (chatID). Its recipients, subject, words (the Markdown Hachi saved, unless it was changed in Gmail since) and files. NOT_FOUND: no such draft. A computer with gmail-drafts.v1. Owner only.",
    params: object({ accountID: optional(accountID), draftId: optional(mailDraftID), chatID: optional(chatID) }),
    paramDocs: { accountID: "With draftId: the draft's Gmail account (gmail:<address>)", draftId: "With accountID: the draft", chatID: "Or: a Gmail thread, for its newest draft" },
    defaults: {},
    result: mailDraftView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (Gmail users.drafts.list / users.drafts.get)",
    check: (p) => (p.chatID !== undefined ? (p.accountID !== undefined || p.draftId !== undefined ? "give chatID alone, or accountID and draftId" : null) : p.accountID === undefined || p.draftId === undefined ? "give accountID and draftId, or chatID" : null),
  }),

  email_draft_delete: define({
    description: "Task #356: delete a Gmail draft (the owner discarded it in the composer). deleted false: it was not there any more (sent or deleted elsewhere). A computer with gmail-drafts.v1. Owner only.",
    params: object({ accountID, draftId: mailDraftID }),
    paramDocs: { accountID: "The draft's Gmail account (gmail:<address>)", draftId: "The draft" },
    defaults: {},
    result: object({ accountID, draftId: mailDraftID, deleted: boolean() }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 120,
    beeper: "none (Gmail users.drafts.delete)",
  }),

  mail_recipients: define({
    description:
      "Task #356: whom the owner may mean while typing an address: people from their own mail (the threads this computer has read) and their Google contacts and Other contacts (only when the account's grant already has those scopes), whose name or address has the words typed. Best first. A computer with gmail-compose.v1. Owner only.",
    params: object({ query: string({ min: 1, max: MAX_MAIL_RECIPIENT_QUERY }), accountID: optional(accountID), limit: optional(integer({ min: 1, max: MAIL_RECIPIENTS_MAX })) }),
    paramDocs: { query: "What is typed (words of a name or an address)", accountID: "Only this Gmail account's people (default every account's)", limit: `At most this many (default ${MAIL_RECIPIENTS_DEFAULT})` },
    defaults: { limit: MAIL_RECIPIENTS_DEFAULT },
    result: object({ items: array(mailRecipient, { max: MAIL_RECIPIENTS_MAX }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the computer's own list of the owner's correspondents, from Gmail thread metadata and the People API)",
  }),

  remove_account: define({
    description: "Remove a chat account (sign out of that network; for Gmail: revoke J-Inbox's access at Google and forget the account). Owner only, from the web page.",
    params: object({ accountID }),
    paramDocs: { accountID: "accountID from status.accounts (removable ones only)" },
    defaults: {},
    result: object({ accountID, removed: literal(true), scope: enumOf(["current-device", "all-devices"] as const), affectedAccountIDs: array(accountID, { max: MAX_ACCOUNTS }) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "GET /v1/accounts/{accountID}, GET /v1/bridges/{bridgeID}/logins/{loginID}, POST /v1/bridges/{bridgeID}/logins/{loginID}/remove",
  }),

  compose_email: define({
    description: "Write a new email (a new thread) from one of the owner's Gmail accounts, its text Markdown sent formatted (see text), with at most one file (attachmentId). Agents need the owner's approval.",
    params: object({
      accountID,
      to: recipients(1),
      cc: optional(recipients(0)),
      subject: string({ min: 0, max: 500 }),
      text: optional(sendText),
      idempotencyKey: optional(idempotencyKey),
      attachmentId: optional(uploadID),
      bcc: optional(mailRecipients()),
      attachmentIds: optional(attachmentIdList),
      mailDraftId: optional(mailDraftID),
      dropFiles: optional(array(mailFileRef, { min: 1, max: MAX_EMAIL_FILES * 2 })),
    }),
    paramDocs: {
      accountID: "The Gmail account to send from: gmail:<address> (from status.accounts)",
      to: "Recipient addresses, 1-50" + ARRAY_DOC,
      cc: "Cc addresses, up to 50" + ARRAY_DOC,
      subject: "Subject line (may be empty)",
      text: `Body; may be left out when attachmentId is given. ${EMAIL_MARKDOWN_DOC}`,
      idempotencyKey: IDEMPOTENCY_DOC,
      attachmentId: EMAIL_ATTACHMENT_DOC,
      bcc: BCC_DOC,
      attachmentIds: ATTACHMENT_IDS_DOC,
      mailDraftId: MAIL_DRAFT_SEND_DOC,
      dropFiles: DROP_FILES_DOC,
    },
    ownerParams: ["bcc", "attachmentIds", "mailDraftId", "dropFiles"],
    defaults: {},
    result: object({ accountID, chatID, pendingMessageID: messageID }),
    write: true,
    needsApprovalForAgents: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none (Gmail users.messages.send; with attachmentId a multipart/mixed message)",
    check: textOrFile,
  }),

  forward_email: define({
    description:
      "Forward one email of a Gmail thread (task #181), as a new email from the same account: subject \"Fwd: <its subject>\", your text, then the forwarded message (its From, Date, Subject, To and Cc, then its text) and its attachments (all files together at most 25 MiB). Plain text. Agents need the owner's approval.",
    params: object({ chatID, messageID, to: recipients(1), cc: optional(recipients(0)), text: optional(sendText), idempotencyKey: optional(idempotencyKey), attachmentId: optional(uploadID), bcc: optional(mailRecipients()), attachmentIds: optional(attachmentIdList) }),
    paramDocs: {
      chatID: "The Gmail thread (chat ID)",
      messageID: "The message to forward (an email of that thread)",
      to: "Recipient addresses, 1-50" + ARRAY_DOC,
      cc: "Cc addresses, up to 50" + ARRAY_DOC,
      text: "Your note above the forwarded message, plain text (may be left out)",
      idempotencyKey: IDEMPOTENCY_DOC,
      attachmentId: EMAIL_ATTACHMENT_DOC,
      bcc: BCC_DOC,
      attachmentIds: ATTACHMENT_IDS_DOC,
    },
    ownerParams: ["bcc", "attachmentIds"],
    check: (p) => (p.attachmentId !== undefined && p.attachmentIds !== undefined ? "give attachmentId or attachmentIds, not both" : null),
    defaults: {},
    result: object({ accountID, chatID, pendingMessageID: messageID }),
    write: true,
    needsApprovalForAgents: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none (Gmail users.messages.get full + attachments, then users.messages.send as a new thread, multipart/mixed)",
  }),

  set_account_paused: define({
    description: "Internal (task #121, HAC-72): the cloud pauses a chat app over the owner's plan limit, or resumes it. Paused: signed in but disconnected; its chats stay, read-only. Never from the web API or agents.",
    params: object({ accountID, paused: boolean() }),
    paramDocs: { accountID: "accountID from status.accounts", paused: "true pauses, false resumes" },
    defaults: {},
    result: object({ accountID, paused: boolean() }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "GET /v1/accounts/{accountID}, POST /v1/bridges/{bridgeID}/logins/{loginID}/pause|resume (hachi-bridged's own); Gmail: the connector's account store",
  }),

  gmail_connect: define({
    description: "Internal: the cloud hands a newly added Gmail account to the owner's connector once, right after Sign in with Google. Never from the web API or agents.",
    params: object({ email: emailRecipient, refreshToken: oauthToken }),
    paramDocs: { email: "The Google account address from the id_token", refreshToken: "The refresh token (the connector keeps it in the Keychain)" },
    defaults: {},
    result: object({ accountID, connected: literal(true) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none (Gmail users.getProfile to verify, then the Keychain)",
  }),

  snooze_chat: define({
    description:
      "Snooze a chat (any network, Gmail too): it is archived now and comes back to the inbox, unarchived and marked unread, at `until` (1 minute to 7 days ahead). A new message from someone else brings it back sooner. Snoozing again moves the time. Agents need the owner's approval.",
    params: object({ chatID, until: isoDateTime() }),
    paramDocs: { chatID: "Chat ID", until: "When the chat comes back: an ISO 8601 time with timezone, 1 minute to 7 days from now" },
    defaults: {},
    result: object({ chatID, until: isoDateTime() }),
    write: true,
    needsApprovalForAgents: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none itself: the cloud keeps the snooze and runs read_chat (limit 1) and archive now, archive {archived:false} + mark_read {read:false} when it is due",
  }),

  unsnooze_chat: define({
    description: "End a chat's snooze now: it is moved back to the inbox (unarchived, its read state unchanged). Agents need the owner's approval.",
    params: object({ chatID }),
    paramDocs: { chatID: "Chat ID of a snoozed chat (from list_snoozed)" },
    defaults: {},
    result: object({ chatID }),
    write: true,
    needsApprovalForAgents: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none itself: the cloud runs archive {archived:false} and forgets the snooze",
  }),

  list_snoozed: define({
    description:
      "The owner's snoozed chats, soonest return first: when each comes back (until) and when it was snoozed, with each chat's details (title, network, account) read from the owner's computer; while the computer is offline the details are missing. details:false answers from the cloud's store only (ids and times, no reads on the computer).",
    params: object({ details: optional(boolean()) }),
    paramDocs: { details: "Read each chat's details from the computer (default true). false: chatID, until and snoozedAt only, at once" },
    defaults: { details: true },
    result: object({ items: array(snoozeItem, { max: MAX_SNOOZES }) }),
    write: false,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    // Each call reads every snoozed chat at the connector: agents get a per-action cap.
    rateLimitPerMinute: 10,
    beeper: "the cloud's snooze store (chat ids and times only), then (details, the default) list_chats {inbox: archive} and read_chat (limit 1) for chats that page missed, at most 6 at a time; nothing while the computer is offline or with details:false"
  }),

  // ---- drafts by agents (protocol drafts.ts): the owner asks, the cloud keeps the request's
  // metadata, the connector keeps its texts. Agents use get_draft_request / submit_draft (agent.ts).

  request_draft: define({
    description:
      "Ask one of the allowed Raft agents (Settings > Agents) to draft a reply in a chat. The agent gets a Raft event with the request id only and has 30 minutes. A new request for the same chat replaces the open one. Owner only.",
    params: object({ chatID, agentID: raftAgentID, instruction: draftInstruction, pup: optional(pupID) }),
    paramDocs: { chatID: "Chat ID", agentID: "The agent's id (from list_raft_agents, allowed)", instruction: `What the agent should write, 1-2000 characters (kept on the owner's computer)`, pup: ASK_PUP_DOC },
    defaults: {},
    check: askPupCheck,
    result: draftView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: the cloud runs read_chat (limit 1) and draft_store_put at the connector, then sends the Raft agent event",
  }),

  // Ask an agent (protocol asks.ts): the one request that may bring a draft, a task, or both.
  ask_agent: define({
    description:
      "Ask one of the allowed agents (Settings > Agents) something about a chat and leave the how to it: it may draft a reply (the request becomes drafted, as request_draft's), take it on as a task (a delegation appears for the chat, its id the request's with dlg_; a Raft agent picks the channel), or both. The request is a draft request (drq_): it has 30 minutes for a first answer, and a new request for the same chat replaces the open one. An agent that cannot take tasks is asked for a draft only. Owner only.",
    params: object({ chatID, agentID: raftAgentID, instruction: draftInstruction, files: optional(array(uploadID, { min: 1, max: ASK_FILES_MAX })), pup: optional(pupID) }),
    paramDocs: {
      chatID: "Chat ID",
      agentID: "The agent's id (from list_raft_agents, allowed)",
      instruction: `What the owner wants, 1-2000 characters (kept on the owner's computer)`,
      files: `Optional: up to ${ASK_FILES_MAX} files for the agent to read as context, each the uploadId of a finished upload of the owner's (an agent connected over MCP reads them with get_request_file while the request runs)`,
      pup: `${ASK_PUP_DOC} Not with files.`,
    },
    defaults: {},
    check: askPupCheck,
    result: draftView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: the cloud runs read_chat (limit 1) and draft_store_put at the connector, then wakes the agent (a Raft agent event, or an MCP agent's own wake-up)",
  }),

  cancel_draft: define({
    description: "Cancel a pending draft request (the agent can no longer submit). Owner only.",
    params: object({ requestId: draftRequestID }),
    paramDocs: { requestId: "requestId from request_draft or list_drafts" },
    defaults: {},
    result: draftView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the cloud forgets the texts on the computer (draft_store_delete)",
  }),

  discard_draft: define({
    description: "Throw a draft away (or put an expired or failed request aside). Owner only.",
    /**
     * `about` (added 2026-12-08, HAC-148, task #417): the chat's who / channel / subject as the page knows them, only to word
     * the outcome event to the draft's agent (protocol draftOutcomeEventSummary; never the text, never kept in the clear).
     * Absent (an older page or app): the event leaves them out. A cloud from before refuses it (strict): the page sends again without.
     */
    params: object({ requestId: draftRequestID, about: optional(draftOutcomeAbout) }),
    paramDocs: { requestId: "requestId from list_drafts", about: "Optional: the chat's title or person (who), its service (channel) and an email's subject, for the one line that tells the draft's agent" },
    defaults: {},
    result: draftView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: draft_store_delete at the connector",
  }),

  mark_draft_sent: define({
    description: "The owner sent the draft (with send_message, as written or edited): the request is done. Owner only.",
    /**
     * `edited` (added 2026-11-22, task #115): whether the text sent was not the agent's (whitespace aside); absent (an older
     * page or app): as written. `final` (added 2026-11-23, task #130, plan §3.1): with edited, for a draft of Hachi's own
     * agent only, the text the owner sent (at most MAX_DRAFT_FINAL_LENGTH): passed on to that agent's sealed log for its
     * nightly look back, never kept by the cloud; ignored for any other agent's draft.
     */
    // `about` (HAC-148, task #417): as discard_draft's.
    params: object({ requestId: draftRequestID, edited: optional(boolean()), final: optional(text({ min: 1, max: MAX_DRAFT_FINAL_LENGTH })), about: optional(draftOutcomeAbout) }),
    paramDocs: { requestId: "requestId of a drafted request", edited: "Optional: true when the owner changed the text before sending (only this flag, never the text, for other agents)", final: "Optional, with edited, for a draft of Hachi's own agent: the text the owner sent, for its own memory (never kept by the cloud)", about: "Optional: the chat's title or person (who), its service (channel) and an email's subject, for the one line that tells the draft's agent" },
    defaults: {},
    result: draftView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: draft_store_delete at the connector",
  }),

  list_drafts: define({
    description: "The draft requests not handled yet (pending, drafted, expired, failed), newest first, with the instruction and the draft read from the owner's computer (absent while it is offline). Owner only.",
    params: object({ chatID: optional(chatID), mail: optional(literal(true)) }),
    paramDocs: { chatID: "Only this chat's", mail: "Task #356: each Gmail draft says its mirror in Gmail's Drafts (mailDraftId), from a computer with gmail-drafts.v1" },
    defaults: {},
    result: object({ items: array(draftView, { max: MAX_ACTIVE_DRAFTS }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "the cloud's request store (metadata), then draft_store_get at the connector",
  }),

  list_raft_agents: define({
    description: "The agents of the owner's Raft server (from Raft, read at sign-in or on refresh) and which of them are allowed in J-Inbox. Owner only.",
    params: object({ refresh: optional(boolean()) }),
    paramDocs: { refresh: "Read the list from Raft again now (needs a recent sign-in that allows agent:read)" },
    defaults: {},
    result: raftAgentsResult,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (Raft's agent directory, GET /api/oauth/agents with the owner's Raft token)",
  }),

  set_draft_agents: define({
    description: "Which agents of the Raft server are allowed in J-Inbox (agent ids only). An allowed agent can read all the owner's chats and messages, draft replies, and send only with the owner's approval; any other agent gets nothing. A removed agent is refused from its next call and its waiting approvals end. Owner only.",
    params: object({ agentIDs: array(raftAgentID, { max: MAX_DRAFT_AGENTS }) }),
    paramDocs: { agentIDs: "Agent ids from list_raft_agents" + ARRAY_DOC },
    defaults: {},
    result: object({ allowedAgentIDs: array(raftAgentID, { max: MAX_DRAFT_AGENTS }) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none",
  }),

  // Ask agent again (asks.ts chatLastAgent, 2026-11-20): who last worked on a chat, for the header's one-tap ask.
  chat_last_agent: define({
    description: "The agent that last worked on this chat (asked by the owner, its own draft_reply, or a task it reported), and its Raft task there if it reported one: the header's Ask agent again asks it by default. agentID is null when no agent has. Owner only.",
    params: object({ chatID }),
    paramDocs: { chatID: "Chat ID" },
    defaults: {},
    result: chatLastAgent,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the cloud's own record",
  }),

  // ---- agents connected over remote MCP (protocol mcp-agents.ts): Grok Bot and others.
  list_mcp_agents: define({
    description: "The agents connected over remote MCP (Grok Bot and others): how each is woken, its last synthetic test and whether it is allowed. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: mcpAgentsResult,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none",
  }),
  start_agent_test: define({
    description: "Send a connected agent a synthetic test request (an invented chat, nothing of the inbox): it must wake up, fetch it and answer within 15 minutes. Replaces its earlier test. Owner only.",
    params: object({ agentID: mcpAgentID }),
    paramDocs: { agentID: "The connected agent's id (mcp:...)" },
    defaults: {},
    result: agentTest,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: the wake-up mail or webhook call names the request id only",
  }),
  remove_mcp_agent: define({
    description: "Disconnect an agent connected over MCP: its sign-in ends at once, it leaves the allowed list, and its wake-up and test are forgotten. Owner only.",
    params: object({ agentID: mcpAgentID }),
    paramDocs: { agentID: "The connected agent's id (mcp:...)" },
    defaults: {},
    result: object({ agentID: mcpAgentID, removed: literal(true) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none",
  }),
  rename_mcp_agent: define({
    description: "Give an agent connected over MCP the name the owner sees it by (two Grok Bots, say). Cleaned to one line of at most 60 characters. The agent's own name from setup no longer replaces it. Owner only.",
    params: object({ agentID: mcpAgentID, name: mcpAgentName }),
    paramDocs: { agentID: "The connected agent's id (mcp:...)", name: "Its new name" },
    defaults: {},
    result: mcpAgentView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none",
  }),
  set_agent_webhook: define({
    description: "Wake a connected agent with its own webhook instead of email (for Grok Bot: the routine's URL and key, from the Grok desktop app). Both url and key, or neither to stop using the webhook. Sends a synthetic test at once. Owner only.",
    params: object({ agentID: mcpAgentID, url: optional(httpUrl()), key: optional(webhookKey) }),
    paramDocs: { agentID: "The connected agent's id (mcp:...)", url: "The webhook URL (https)", key: "Its bearer key (stored sealed, never shown again)" },
    defaults: {},
    result: mcpAgentView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none",
    check: (p) => ((p.url === undefined) !== (p.key === undefined) ? "url and key go together" : null),
  }),

  connect_manus: define({
    description:
      "Connect Manus (manus.im) with the owner's Manus API key (task #397): Hachi checks the key with Manus, registers a webhook on the owner's Manus account for Hachi, keeps the key sealed (never shown again) and adds an agent named Manus, allowed at once. A hand-off to it becomes a Manus task; its reply comes back as a draft for the owner to approve. One Manus per account. Owner only.",
    params: object({ key: manusApiKey }),
    paramDocs: { key: "The Manus API key (Manus > Settings > Developers); stored sealed, never shown again" },
    defaults: {},
    result: mcpAgentView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 5,
    beeper: "none: the key goes to Manus's API only",
  }),

  set_hachi_agent: define({
    description:
      "Turn Hachi's own agent on or off (task #56): for an owner with no personal agent. On: an agent named Hachi joins the owner's agents (provider hachi), allowed in Settings > Agents and woken by Hachi itself; it drafts replies, answers the owner and takes on tasks like any connected agent, and nothing is sent without the owner's approval. Off: it leaves, its sign-in ends, and its memory is deleted. Model (task #283): picks its model. Owner only.",
    // Task #283: model replaces level; level stays for old clients (low = Haiku, medium/high = Sol). The answer carries model
    // and models only when the request sent model or models: true (old clients parse it with the old, strict schema).
    params: object({ enabled: optional(boolean()), model: optional(enumOf(HACHI_MODELS)), level: optional(enumOf(HACHI_AGENT_LEVELS)), models: optional(literal(true)) }),
    paramDocs: {
      enabled: "true to turn Hachi's agent on, false to turn it off (absent: unchanged)",
      model: "Which model it runs on: gpt-6.2-sol (default), claude-haiku-5-5, gemini-4-neon (Enterprise only) (absent: unchanged)",
      level: "Older form of model: low = claude-haiku-5-5, medium or high = gpt-6.2-sol",
      models: "true: the answer also says model and models",
    },
    defaults: {},
    result: hachiAgentState,
    check: (p) => (p.level !== undefined && p.model !== undefined ? "send model or level, not both" : null),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: the room and the agent store",
  }),

  get_hachi_memory: define({
    description:
      "What Hachi's own agent remembers about the owner (task #56), entry by entry: its sections (about, people, topics, style, instructions), each entry's short name, its text and when it was saved. Empty while Hachi's agent is off. Owner only. HAC-102: with own, one agent's own notes instead (section notes): Hachi Main's (main) or a pup's. HAC #363: main is the caller's own Hachi Main's notes (each person's Main is their own).",
    params: object({ own: optional(hachiMemoryOwn) }),
    paramDocs: { own: "Optional (HAC-102): main or a pup's id: that agent's own notes. Absent: the shared memory, as before." },
    defaults: {},
    result: hachiMemory,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  edit_hachi_memory: define({
    description:
      "Change what Hachi's own agent remembers about the owner (task #56): with section, key and text, save that entry (the owner's own words; it replaces an entry of the same section and key); with section and key alone, delete it; with wipe, delete everything. Answers the memory as it is now. Owner only. HAC-102: with own, the same in that agent's own notes (section notes; wipe empties those alone). HAC #363: main is the caller's own Hachi Main's notes; a wipe of the shared memory spares every other person's Main's notes.",
    params: object({ own: optional(hachiMemoryOwn), section: optional(enumOf(HACHI_MEMORY_ENTRY_SECTIONS)), key: optional(string({ min: 1, max: MAX_HACHI_MEMORY_KEY })), text: optional(string({ min: 1, max: MAX_HACHI_MEMORY_TEXT })), wipe: optional(boolean()) }),
    paramDocs: { own: "Optional (HAC-102): main or a pup's id: that agent's own notes. Absent: the shared memory, as before.", section: "about, people, topics, style or instructions; with own, notes", key: "The entry's short name", text: "Its new text (absent: delete the entry)", wipe: "true: delete everything Hachi remembers (with own: that agent's notes alone)" },
    // The notes section is an agent's own: only with own, and with own nothing else.
    check: (p) => (p.section === undefined || (p.section === HACHI_MEMORY_NOTES) === (p.own !== undefined) ? null : p.own === undefined ? "notes needs own" : "with own, the section is notes"),
    defaults: {},
    result: hachiMemory,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  get_hachi_dreams: define({
    description:
      "What Hachi's own agent changed in its memory in its nightly look back at what it did (task #130): the looks back kept (newest first: when, how many entries added, updated and removed, a one-line summary) and the latest one's changes, entry by entry (before and after). Empty while Hachi's agent is off. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: hachiDreams,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  get_hachi_routines: define({
    description: "The owner's scheduled tasks for Hachi's own agent (task #130 phase 7): each one's words, when (in the owner's zone), paused or its next time, and the morning brief. Empty while Hachi's agent is off. Owner only. HAC #363: the caller's own Hachi Main's tasks and brief, and the pups' (the team's).",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: hachiRoutines,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  edit_hachi_routine: define({
    description: "Pause, resume, delete or run now one of the owner's scheduled tasks (task #130 phase 7). Answers the routines after it. Owner only. HAC #363: one of the caller's own Hachi Main's, or a pup's.",
    params: object({ id: hachiRoutineID, op: enumOf(HACHI_ROUTINE_OPS) }),
    paramDocs: { id: "The routine's id (get_hachi_routines)", op: "pause, resume, delete, or run (a turn now, its schedule unchanged)" },
    defaults: {},
    result: hachiRoutines,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  set_hachi_brief: define({
    description: "The morning brief (task #130 phase 7): on at a time (HH:MM in the owner's zone, default 08:00) or off. A routine of its own: what is waiting on the owner, drafts ready to send, snoozes ending today, and what is due from Hachi's memory. Owner only. HAC #363: the caller's own brief (each person's Hachi Main is their own).",
    params: object({ on: boolean(), time: optional(hachiRoutineTime) }),
    paramDocs: { on: "true: on (made, or moved to `time`); false: off", time: "Optional: HH:MM, 24-hour, in the owner's zone (default 08:00)" },
    defaults: {},
    result: hachiRoutines,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  undo_hachi_dream: define({
    description:
      "Undo the latest nightly look back of Hachi's own agent (task #130): every memory entry it changed is put back as it was. Refused (undo.undone false, with why) once the memory changed since. Answers the looks back as they are then. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: hachiDreams,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: Hachi's agent",
  }),

  set_time_zone: define({
    description:
      "The owner's time zone as their device has it (task #130): an IANA name such as America/Vancouver. Kept with the account; Hachi's own agent does its nightly look back at about 3 AM there. Sent by the app when it starts and when the zone changes. Owner only.",
    params: object({ timeZone: timeZoneName }),
    paramDocs: { timeZone: "The device's IANA time zone (Intl.DateTimeFormat().resolvedOptions().timeZone)" },
    defaults: {},
    result: object({ timeZone: timeZoneName }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: the room",
  }),

  get_hachi_usage: define({
    description:
      "The owner's usage this month (task #61): the real cost of triage's classifier, Hachi's model, Hachi's computer and outside data, against the month's amount, and Hachi's computer as it last reported (its disk, whether it is working). Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: hachiUsage,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: the room and Hachi's agent",
  }),

  wake_hachi: define({
    description:
      "Wake Hachi's computer ahead of work for it (task #71): the owner opened the hand-off sheet or (task #248) the Hachi page, so the computer is woken now and the hand-off or the message finds it awake; it pauses again 15 minutes later if none came. Nothing happens when Hachi is off or its month is used up, or when it was asked a moment ago. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({}),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: Hachi's agent",
  }),

  get_hachi_chat: define({
    description:
      "The owner's own chat with Hachi's agent (task #98, hachi-chat.ts): its messages oldest first (the latest kept), the turn Hachi is working on now (its story is list_request_stories with chatID hachi:chat), whether Hachi wrote since the owner last read it, and whether Hachi's agent is on. HAC #363: without pup and session, the caller's own Hachi Main (each person's is their own: the server picks it from the session). Owner only.",
    params: object({ skills: optional(boolean()), withFiles: optional(boolean()), withDims: optional(boolean()), withLong: optional(boolean()), withBigFiles: optional(boolean()), withPeople: optional(boolean()), withWho: optional(boolean()), ...hachiChatAt }),
    paramDocs: { skills: "Optional (task #222): true, each message of the owner's that named a skill carries it (`skill`). Without it the messages are as before, so a page or iPhone build that parses strictly and never heard of `skill` still reads the chat.", withFiles: HACHI_CHAT_WITH_FILES_DOC, withDims: HACHI_CHAT_WITH_DIMS_DOC, withLong: HACHI_CHAT_WITH_LONG_DOC, withBigFiles: HACHI_CHAT_WITH_BIG_FILES_DOC, withPeople: HACHI_CHAT_WITH_PEOPLE_DOC, withWho: HACHI_CHAT_WITH_WHO_DOC, ...HACHI_CHAT_AT_DOCS },
    defaults: {},
    result: hachiChatView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: the room",
  }),

  send_hachi_chat: define({
    description:
      "Write to Hachi in the owner's own chat with it (task #98): the message is kept, and Hachi starts working on it (a turn) unless it is working already, in which case it reads this one too when that turn ends. Task #222: with `skill`, the message names one of Hachi's skills, which Hachi reads first and follows for it. Refused while Hachi's agent is off, agent access is off, or its month is used up. Answers the chat as it is now. Owner only.",
    // Task #238: words, files or both. A message with neither is refused by the room (the schema cannot say "one of two").
    params: object({ text: optional(hachiChatTextOrNone), files: optional(array(uploadID, { min: 1, max: HACHI_CHAT_FILES_MAX })), dims: optional(array(hachiChatFileDims, { min: 1, max: HACHI_CHAT_FILES_MAX })), skill: optional(string({ min: 1, max: 64, pattern: /^[a-z0-9-]+$/, format: "skill-id" })), skills: optional(boolean()), withFiles: optional(boolean()), withDims: optional(boolean()), withLong: optional(boolean()), withBigFiles: optional(boolean()), withPeople: optional(boolean()), withWho: optional(boolean()), ...hachiChatAt }),
    paramDocs: { text: "The owner's message (may be left out or empty only when files go with it)", files: `Optional (task #238; task #281: ten of 25 MiB): up to ${HACHI_CHAT_FILES_MAX} files that go with the message, each the uploadId of a finished upload of the owner's, at most ${HACHI_CHAT_FILE_MAX_BYTES / (1024 * 1024)} MiB each. Hachi reads them in the turn that answers the message; the owner's computer keeps an upload about an hour.`, dims: `Optional (task #238): the size in pixels of pictures among files, each {uploadId, width, height} (1 to ${HACHI_CHAT_IMAGE_SIDE_MAX}), as the page measured it. An uploadId that is not in files is refused; one of a file that is not a picture (image/*) is left out. Read back with withDims: true.`, skill: "Optional (task #222): the id of a skill the owner picked for this message, one of Hachi's skills or (task #267) one of the owner's own (get_skills; on only): Hachi reads and follows it in this turn. An unknown, off or deleted skill is refused.", skills: "Optional (task #222): true, each message of the owner's that named a skill carries it (`skill`). Without it the messages are as before, so a page or iPhone build that parses strictly and never heard of `skill` still reads the chat.", withFiles: HACHI_CHAT_WITH_FILES_DOC, withDims: HACHI_CHAT_WITH_DIMS_DOC, withLong: HACHI_CHAT_WITH_LONG_DOC, withBigFiles: HACHI_CHAT_WITH_BIG_FILES_DOC, withPeople: HACHI_CHAT_WITH_PEOPLE_DOC, withWho: HACHI_CHAT_WITH_WHO_DOC, ...HACHI_CHAT_AT_DOCS },
    defaults: {},
    result: hachiChatView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: HACHI_CHAT_SENDS_PER_MINUTE,
    beeper: "none: the room and Hachi's agent",
  }),

  stop_hachi_chat: define({
    description: "Stop the turn Hachi is working on in the owner's chat (task #98): it ends, and what Hachi hands back for it afterwards is not taken. Answers the chat as it is now. Owner only.",
    params: object({ skills: optional(boolean()), withFiles: optional(boolean()), withDims: optional(boolean()), withLong: optional(boolean()), withBigFiles: optional(boolean()), withPeople: optional(boolean()), withWho: optional(boolean()), ...hachiChatAt }),
    paramDocs: { skills: "Optional (task #222): true, each message of the owner's that named a skill carries it (`skill`). Without it the messages are as before, so a page or iPhone build that parses strictly and never heard of `skill` still reads the chat.", withFiles: HACHI_CHAT_WITH_FILES_DOC, withDims: HACHI_CHAT_WITH_DIMS_DOC, withLong: HACHI_CHAT_WITH_LONG_DOC, withBigFiles: HACHI_CHAT_WITH_BIG_FILES_DOC, withPeople: HACHI_CHAT_WITH_PEOPLE_DOC, withWho: HACHI_CHAT_WITH_WHO_DOC, ...HACHI_CHAT_AT_DOCS },
    defaults: {},
    result: hachiChatView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: the room",
  }),

  seen_hachi_chat: define({
    description: "The owner read their chat with Hachi up to now (task #98): it is no longer marked unread. Owner only.",
    params: object({ ...hachiChatAt }),
    paramDocs: { ...HACHI_CHAT_AT_DOCS },
    defaults: {},
    result: object({}),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: the room",
  }),

  clear_hachi_chat: define({
    description: "Delete the owner's chat with Hachi (task #98): every message and Hachi's summary of it; a turn still running is stopped. Hachi's memory stays (Settings > Hachi has it). Owner only.",
    params: object({ skills: optional(boolean()), withFiles: optional(boolean()), withDims: optional(boolean()), withLong: optional(boolean()), withBigFiles: optional(boolean()), withPeople: optional(boolean()), withWho: optional(boolean()), ...hachiChatAt }),
    paramDocs: { skills: "Optional (task #222): true, each message of the owner's that named a skill carries it (`skill`). Without it the messages are as before, so a page or iPhone build that parses strictly and never heard of `skill` still reads the chat.", withFiles: HACHI_CHAT_WITH_FILES_DOC, withDims: HACHI_CHAT_WITH_DIMS_DOC, withLong: HACHI_CHAT_WITH_LONG_DOC, withBigFiles: HACHI_CHAT_WITH_BIG_FILES_DOC, withPeople: HACHI_CHAT_WITH_PEOPLE_DOC, withWho: HACHI_CHAT_WITH_WHO_DOC, ...HACHI_CHAT_AT_DOCS },
    defaults: {},
    result: hachiChatView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: the room",
  }),

  list_pups: define({
    description: "The owner's pups (HAC-102, hachi-chat.ts): their helpers, each with chats (sessions) of its own beside Hachi Main's, oldest first, each with what the owner wrote for it (instructions) when there is some and the avatar picked for it when there is one. Owner only.",
    params: object({ sessions: optional(literal(true)), allSessions: optional(boolean()), withPeople: optional(boolean()), lang: optional(pupTemplateLang) }),
    paramDocs: { lang: "The language templates' names and words come in: en (the default) or zh.", sessions: "true: each pup comes with its sessions (as list_hachi_sessions gives them, newest first).", allSessions: `With sessions: true. ${HACHI_SESSIONS_ALL_DOC}`, withPeople: `With sessions: true. ${HACHI_CHAT_WITH_PEOPLE_DOC}` },
    defaults: {},
    result: object({ items: array(hachiPupView, { max: MAX_PUPS }), templates: optional(array(pupTemplateView, { max: MAX_PUP_TEMPLATES })) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: the room",
  }),

  create_pup: define({
    description: `Make a pup (HAC-102): the cloud makes its id from the name (a slug) and keeps the name beside it, and what the owner wrote for it to follow (instructions). At most ${MAX_PUPS} pups. Owner only.`,
    params: object({ name: pupName, instructions: optional(pupInstructions), avatar: optional(avatarCode), template: optional(pupTemplateID), lang: optional(pupTemplateLang) }),
    paramDocs: { lang: "With template: the language of its first message, en (the default) or zh.", template: "Optional (task #264, an Enterprise account only): the template it is made from (list_pups' templates). It gets the template's instructions (unless instructions are given) and a first session whose first message is the template's own: how the work goes, and what the owner may change. Nothing is written to the Library.", name: "What the owner calls it (1 to 60 characters).", instructions: "Optional: what this pup is for and how it works, in the owner's words (up to 20,000 characters). The pup reads it at the start of every session.", avatar: "Optional (task #238): its avatar, <hat>+<prop>, two words of a-z, 0-9 and -, either one empty (cap+pencil, beret+, +)." },
    defaults: {},
    result: hachiPupView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: the room",
  }),

  update_pup: define({
    description: "Change a pup (HAC-102): its name, what the owner wrote for it (instructions), its avatar, or several of them. The id stays. New instructions hold from the pup's next turn: a session with a long conversation starts it again from its last messages and summary. Owner only.",
    params: object({ pup: pupID, name: optional(pupName), instructions: optional(pupInstructions), avatar: optional(avatarCodeOrNone) }),
    paramDocs: { pup: "The pup's id (list_pups).", name: "Optional: the new name (1 to 60 characters).", instructions: "Optional: the new instructions (up to 20,000 characters); the empty text removes them. One of name, instructions and avatar at least.", avatar: "Optional (task #238): the new avatar (<hat>+<prop>, as create_pup's); the empty text removes it." },
    defaults: {},
    result: hachiPupView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: the room",
  }),

  delete_pup: define({
    description: "Delete a pup (HAC-102): every session of it (each as delete_hachi_session does), what the owner wrote for it and its folder on Hachi's computer. Hachi Main is not touched. Owner only.",
    params: object({ pup: pupID }),
    paramDocs: { pup: "The pup's id (list_pups)." },
    defaults: {},
    result: object({}),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: the room and Hachi's agent",
  }),

  list_hachi_sessions: define({
    description: "A pup's sessions (HAC-102): each a chat of its own, newest first, with whether a turn runs in it and whether Hachi wrote since the owner read it. Owner only.",
    params: object({ pup: pupID, allSessions: optional(boolean()), withPeople: optional(boolean()) }),
    paramDocs: { pup: "The pup's id (list_pups).", allSessions: HACHI_SESSIONS_ALL_DOC, withPeople: HACHI_CHAT_WITH_PEOPLE_DOC },
    defaults: {},
    result: object({ items: array(hachiSessionView, { max: MAX_HACHI_SESSIONS_PER_PUP }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: the room",
  }),

  create_hachi_session: define({
    description: `Start a new session with a pup (HAC-102): an empty chat of its own; the chat's actions take its pup and session. At most ${MAX_HACHI_SESSIONS_PER_PUP} sessions a pup. Owner only.`,
    params: object({ pup: pupID, title: optional(hachiSessionTitle) }),
    paramDocs: { pup: "The pup's id (list_pups).", title: "Optional: what the owner calls the session (1 to 80 characters). Without one, the session takes the first line of the owner's first message as its title." },
    defaults: {},
    result: hachiSessionView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: the room",
  }),

  update_hachi_session: define({
    description: "Rename a pup's session (HAC-102). Owner only.",
    params: object({ pup: pupID, session: hachiSessionID, title: hachiSessionTitle }),
    paramDocs: { pup: "The pup's id (list_pups).", session: "The session's id (list_hachi_sessions).", title: "What the owner calls the session (1 to 80 characters)." },
    defaults: {},
    result: hachiSessionView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: the room",
  }),

  delete_hachi_session: define({
    description: "Delete a pup's session (HAC-102): its messages, its summary, its Context list, the artifacts made in it, a turn still running is stopped, and its folder on Hachi's computer (the transcript and its archives). Owner only.",
    params: object({ pup: pupID, session: hachiSessionID }),
    paramDocs: { pup: "The pup's id (list_pups).", session: "The session's id (list_hachi_sessions)." },
    defaults: {},
    result: object({}),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: the room and Hachi's agent",
  }),

  list_pup_files: define({
    description: "One folder of a pup's own folder on Hachi's computer (task #262), read only: its folders, then its files (each with its size), each by name, and when each was changed. Links and Hachi's own parts are never listed. computer says whether the computer was awake (the list is read), asleep (waking: it is being woken, ask again in a moment) or not there (none). Owner only.",
    params: object({ pup: pupID, path: optional(pupFilePath) }),
    paramDocs: { pup: "The pup's id (list_pups).", path: "Optional: a folder inside the pup's folder, as a/b/c (no leading /, no . or .., no hidden name). Absent: the pup's folder itself." },
    defaults: {},
    result: pupFilesList,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: Hachi's agent",
  }),

  get_pup_config: define({
    description: "What a chat turn of one pup really gets (Pup Tests), read only, made by the same code a run uses: its whole system prompt (with its Memory as a turn starting now reads it, and the instructions the owner wrote for it), the built-in skills (each with its files, and whether it is on), Hachi's agent's own tools it is offered (name and description), and the names of Hachi's tools it sees over MCP. Nothing is run or woken. Owner only.",
    params: object({ pup: pupID }),
    paramDocs: { pup: "The pup's id (list_pups)." },
    defaults: {},
    result: pupConfig,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: Hachi's agent",
  }),

  hachi_screen: define({
    description:
      "Hachi's computer's screen (task #75), for the owner to sign in to sites in its browser themselves (Hachi then uses those sign-ins; the password never reaches us or Hachi): `open` wakes the computer, starts its desktop and answers a short-lived link to a viewer the page shows in a frame, with the owner's mouse and keyboard; `keep` says the viewer is still open, so the computer stays awake; `close` ends every link and lets the computer sleep; `signout` signs out of every site in its browser (the browser's profile is deleted: sign-ins, cookies, history; the rest of its disk stays). Opening is refused when Hachi is off or its month is used up. Owner only.",
    params: object({ op: enumOf(HACHI_SCREEN_OPS) }),
    paramDocs: { op: "open (a link to the screen), keep (the viewer is still open), close, or signout (every site in its browser)." },
    defaults: {},
    result: hachiScreenLink,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: HACHI_SCREEN_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: Hachi's agent",
  }),

  hachi_sign_in: define({
    description:
      "The sign-in card (task #80): Hachi's own agent asked the owner to sign in to a site (an open question whose id starts with qst_si_). `status` reads the card (Hachi's computer is made safe to type into first: preparing, then ready with the fields the site's page has); `fill` sends what the owner typed (values) to Hachi's computer, which types it into a fresh window of that site while Hachi is stopped there; Hachi never sees it and nothing keeps it; the site may then ask for a one-time code (state code: fill again with the code); `cancel` is Not now; `computer` answers a link to Hachi's screen on the sign-in window, to sign in there by hand; `done` says the owner finished there. When it ends, Hachi is woken with the outcome (signed in or not), never with anything typed. Owner only.",
    params: object({ requestId: storyRequestID, questionId: signInQuestionID, op: enumOf(HACHI_SIGN_IN_OPS), values: optional(hachiSignInValues), step: optional(signInStep) }),
    paramDocs: { requestId: "The request Hachi asked about (drq_..., dlg_... or hch_...)", questionId: "The sign-in question's id (qst_si_...)", op: "status, fill, cancel, computer or done", values: "fill only: what the owner typed (username, password, or a one-time code)", step: "fill only: the step the card showed (its view's step): typing meant for an older step is refused" },
    defaults: {},
    result: hachiSignInView,
    check: (p) => (p.op === "fill" ? (p.values === undefined ? "fill needs values." : !p.step ? "fill needs the step the card showed." : null) : p.values !== undefined || p.step !== undefined ? "Only fill takes values and a step." : null),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: HACHI_SIGN_IN_TIMEOUT_MS,
    rateLimitPerMinute: 90,
    beeper: "none: Hachi's agent",
  }),

  hachi_handoff: define({
    description:
      "The hand-off card (task #368): Hachi's own agent handed its live browser to the owner for one step (an open question whose id starts with qst_hb_), with one sentence saying what to do. `status` reads the card: its live view while it waits, and on a page Hachi's makers tested, whether the step is done (it then ends by itself); `done` says the owner did it (the browser stays open: Hachi reads the page and decides); `skip` ends it without it; `preview` reads it with a small picture of the browser's page as it is now, and where its picture-code field is (only while it waits; it changes nothing, and the picture is never kept). Hachi, still working, gets the outcome at once. Owner only.",
    params: object({ requestId: storyRequestID, questionId: handoffQuestionID, op: enumOf(HACHI_HANDOFF_OPS) }),
    paramDocs: { requestId: "The request Hachi works on (drq_..., dlg_... or hch_...)", questionId: "The hand-off question's id (qst_hb_...)", op: "status, done, skip or preview" },
    defaults: {},
    result: hachiHandoffView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: HACHI_SIGN_IN_TIMEOUT_MS,
    rateLimitPerMinute: 90,
    beeper: "none: Hachi's agent",
  }),

  // ---- Settings > Tools (task #174, tools.ts): the owner's switches for the tools of Hachi's own agent.

  get_tools: define({
    description: "Settings > Tools (task #174): each tool of Hachi's own agent, on or off, whether Hachi can use it now, and a sign-in tool's account (DocuSign, Google Calendar, Google Drive; task #201: the Google ones only for the accounts the cloud lists them to). Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: toolsView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  set_tool: define({
    description: "Turn one of Hachi's tools on or off (task #174). Off: Hachi's next run is without it. A sign-in tool turns on only once connected (CONFLICT before). Answers the tools after it. Owner only.",
    params: object({ tool: toolID, on: boolean() }),
    paramDocs: { tool: "The tool's id (get_tools)", on: "true: on; false: off" },
    defaults: {},
    result: toolsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  disconnect_tool: define({
    description: "Disconnect a sign-in tool's account (task #174, DocuSign; task #201, Google Calendar or Google Drive): our copy of the sign-in and its records are deleted (a Google tool while the other stays connected: only that tool), and Hachi can no longer use it. NOT_FOUND when it is not connected. Answers the tools after it. Owner only.",
    params: object({ tool: toolID }),
    paramDocs: { tool: "The tool's id (get_tools): a sign-in tool" },
    defaults: {},
    result: toolsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  // ---- Settings > Capabilities > Websites (task #364, web-apps.ts): pre-connected browser websites on Hachi's cloud browser profile.

  get_web_apps: define({
    description: "Settings > Capabilities > Websites (task #364): websites Hachi's cloud browser can stay signed in to and whether each is connected. Owner and Members can read; only the Owner can connect or disconnect.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: webAppsView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  connect_web_app: define({
    description: "Open Hachi's cloud browser on a preset website's sign-in page (task #364) and return its live view URL so the Owner can sign in. Only preset IDs are accepted; the server resolves the URL. Owner only.",
    params: object({ app: webAppID, narrow: optional(boolean()) }),
    paramDocs: { app: "Preset website ID (get_web_apps)", narrow: "Optional: true when opened from a narrow phone screen" },
    defaults: {},
    result: webAppConnectResult,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: HACHI_SIGN_IN_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: Hachi's agent",
  }),

  finish_web_app: define({
    description: "Verify whether the Owner finished signing in to a website in Hachi's cloud browser (task #364). When signed in, stops the browser and marks it connected. When not signed in: Done keeps the browser open; Close (close: true) clears that host's cookies and storage and stops the browser. Owner only.",
    params: object({ app: webAppID, close: optional(boolean()) }),
    paramDocs: { app: "Preset website ID", close: "Optional: true when closing the dialog (X); clears host data and stops the browser if not signed in" },
    defaults: {},
    result: webAppFinishResult,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: HACHI_SIGN_IN_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  set_web_app: define({
    description: "Turn a connected website on or off (task #364), as a tool's switch: off, Hachi does not use it; its sign-in stays. Owner only.",
    params: object({ app: webAppID, on: boolean() }),
    paramDocs: { app: "Preset website ID", on: "true: Hachi may use the website; false: it does not" },
    defaults: {},
    result: webAppsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  disconnect_web_app: define({
    description: "Sign Hachi's cloud browser out of one preset website (task #364): clears cookies and site storage for that host only, stops the browser cleanly to save to the profile, and returns the updated websites list. Refused while a run has the browser open. Owner only.",
    params: object({ app: webAppID }),
    paramDocs: { app: "Preset website ID" },
    defaults: {},
    result: webAppsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: HACHI_SIGN_IN_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: Hachi's agent",
  }),

  // ---- Settings > Skills (task #222, skills.ts): the owner's switches for the skills of Hachi's own agent.

  get_skills: define({
    description: "Settings > Skills (task #222): each skill of Hachi's own agent (how-tos Hachi reads and follows on its computer), on or off. Every skill is on until the owner turns it off. Task #267: with `custom`, also the owner's own skills and the ones of Hachi's they deleted. Owner only.",
    params: object({ custom: optional(boolean()), versions: optional(literal(true)) }),
    paramDocs: { custom: "Optional (task #267): true, the answer also has the owner's own skills (`custom`) and the built-in skills they deleted (`hidden`); those are left out of `skills`. Without it the answer is as before: every built-in, a deleted one shown off.", versions: "Optional (task #307): true, each of the owner's own skills in the answer also says who made its version (`by`) and the version kept before it (`prev`, what revert_skill brings back). Without it the answer is as before." },
    defaults: {},
    result: skillsView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  set_skill: define({
    description: "Turn one of Hachi's skills on or off (task #222), or (task #267) one of the owner's own. Off: Hachi's next run does not list it (and it cannot be named in the chat). A deleted one of Hachi's is refused (restore it first). Answers the skills after it. Owner only.",
    params: object({ skill: anySkillID, on: boolean(), custom: optional(boolean()), versions: optional(literal(true)) }),
    paramDocs: { skill: "The skill's id (get_skills): one of Hachi's, or one of the owner's own (u-...)", on: "true: on; false: off", custom: "Optional (task #267): true, the answer also has the owner's own skills (`custom`) and the built-in skills they deleted (`hidden`); those are left out of `skills`. Without it the answer is as before: every built-in, a deleted one shown off.", versions: "Optional (task #307): true, each of the owner's own skills in the answer also says who made its version (`by`) and the version kept before it (`prev`, what revert_skill brings back). Without it the answer is as before." },
    defaults: {},
    result: skillsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  // Task #267: the owner's own skills (custom-skills.ts), and deleting one of Hachi's (it is hidden, and can come back).

  add_skill: define({
    description: "Add one of the owner's own skills (task #267): a SKILL.md (front matter: name, description, metadata.title) and its other text files, the same limits as Hachi's skills (64 files, 64 KiB each, 256 KiB in all). Its id is u- and its name made short. A skill with that id already: refused unless `replace` is true (then its files are replaced; on or off stays as it was; task #307: the version replaced is kept, for revert_skill). Answers the skills after it (with custom and hidden). Owner only.",
    params: object({ files: array(skillUploadFile, { min: 1, max: SKILL_FILES_MAX }), replace: optional(boolean()), versions: optional(literal(true)) }),
    paramDocs: { files: "The skill's files, each {path, content}: SKILL.md at the top, and its other text files by their paths inside the skill (a/b.md)", replace: "Optional: true, a skill of the owner's with the same id has its files replaced", versions: "Optional (task #307): true, each of the owner's own skills in the answer also says who made its version (`by`) and the version kept before it (`prev`, what revert_skill brings back). Without it the answer is as before." },
    defaults: {},
    result: skillsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: Hachi's agent",
  }),

  delete_skill: define({
    description: "Delete a skill (task #267). One of the owner's own: gone from Hachi and, at its next run, from its computer. One of Hachi's: hidden (off, not in the / menu); restore_skill brings it back. Answers the skills after it (with custom and hidden). Owner only.",
    params: object({ skill: anySkillID, versions: optional(literal(true)) }),
    paramDocs: { skill: "The skill's id (get_skills): one of Hachi's, or one of the owner's own (u-...)", versions: "Optional (task #307): true, each of the owner's own skills in the answer also says who made its version (`by`) and the version kept before it (`prev`, what revert_skill brings back). Without it the answer is as before." },
    defaults: {},
    result: skillsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  restore_skill: define({
    description: "Bring back one of Hachi's skills that the owner deleted (task #267). Its switch is as it was. Answers the skills after it (with custom and hidden). Owner only.",
    params: object({ skill: skillID, versions: optional(literal(true)) }),
    paramDocs: { skill: "The id of one of Hachi's skills (get_skills `hidden`)", versions: "Optional (task #307): true, each of the owner's own skills in the answer also says who made its version (`by`) and the version kept before it (`prev`, what revert_skill brings back). Without it the answer is as before." },
    defaults: {},
    result: skillsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  get_skill_files: define({
    description: "The files of one of the owner's own skills (task #267), for its page on Settings > Skills. Read only. Owner only.",
    params: object({ skill: customSkillID }),
    paramDocs: { skill: "The id of one of the owner's own skills (u-...)" },
    defaults: {},
    result: customSkillFiles,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: Hachi's agent",
  }),

  // Task #307 (2026-12-02): the version kept before a skill's files were last replaced, back; and a pup's own skills.

  revert_skill: define({
    description: "Put back the version of one of the owner's own skills that was kept when its files were last replaced (task #307: an edit the owner approved, a new upload, an earlier revert). The version it replaces is kept in its place, so a second revert undoes the first. Hachi's computer takes it at its next run. Refused when there is no version kept. Answers the skills after it (with custom, hidden and versions). Owner only.",
    params: object({ skill: customSkillID }),
    paramDocs: { skill: "The id of one of the owner's own skills (u-...)" },
    defaults: {},
    result: skillsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  get_pup_skills: define({
    description: `A pup's own skills (task #307), in the order added: the ones its template came with and the ones the owner added on its Skills tab. Only that pup's runs list them (beside Hachi's skills and the owner's own that are on); no other pup and not Hachi Main. At most ${PUP_SKILLS_MAX} a pup. Each says who made its version and the version kept before it. Owner only.`,
    params: object({ pup: pupID }),
    paramDocs: { pup: "The pup's id (list_pups)" },
    defaults: {},
    result: pupSkillsView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: Hachi's agent",
  }),

  add_pup_skill: define({
    description: `Add a skill of a pup's own (task #307): as add_skill (the same files and limits), but only that pup's runs list it. Its id is p-, the pup's tag and its name made short. A skill of this pup's with that id already: refused unless \`replace\` is true (then its files are replaced and the version replaced is kept, for revert_pup_skill). At most ${PUP_SKILLS_MAX} a pup. Answers the pup's skills after it. Owner only.`,
    params: object({ pup: pupID, files: array(skillUploadFile, { min: 1, max: SKILL_FILES_MAX }), replace: optional(boolean()) }),
    paramDocs: { pup: "The pup's id (list_pups)", files: "The skill's files, each {path, content}: SKILL.md at the top, and its other text files by their paths inside the skill (a/b.md)", replace: "Optional: true, a skill of this pup's with the same id has its files replaced" },
    defaults: {},
    result: pupSkillsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none: Hachi's agent",
  }),

  delete_pup_skill: define({
    description: "Delete a skill of a pup's own (task #307), with the version kept before it: gone from Hachi and, at the next run, from its computer. Answers the pup's skills after it. Owner only.",
    params: object({ pup: pupID, skill: pupSkillID }),
    paramDocs: { pup: "The pup's id (list_pups)", skill: "The id of one of this pup's own skills (p-...)" },
    defaults: {},
    result: pupSkillsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  revert_pup_skill: define({
    description: "As revert_skill, for a skill of a pup's own (task #307): the version kept before its files were last replaced is back, and the one it replaces is kept. Refused when there is no version kept. Answers the pup's skills after it. Owner only.",
    params: object({ pup: pupID, skill: pupSkillID }),
    paramDocs: { pup: "The pup's id (list_pups)", skill: "The id of one of this pup's own skills (p-...)" },
    defaults: {},
    result: pupSkillsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: Hachi's agent",
  }),

  get_pup_skill_files: define({
    description: "The files of a skill of a pup's own (task #307), for its page on the pup's Skills tab. Read only. Owner only.",
    params: object({ pup: pupID, skill: pupSkillID }),
    paramDocs: { pup: "The pup's id (list_pups)", skill: "The id of one of this pup's own skills (p-...)" },
    defaults: {},
    result: pupSkillFiles,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: Hachi's agent",
  }),

  // ---- delegations (protocol delegations.ts): the owner hands a chat to an agent as a Raft task.
  // The cloud keeps the request's metadata, the connector its instruction (the draft store, by a dlg_
  // id). Agents use get_delegation_request / report_delegation (agent.ts).

  request_delegation: define({
    description:
      "Delegate a chat to one of the allowed agents (Settings > Agents) as a task: the chat is marked read. A Raft agent gets a Raft event with the request id only and has 30 minutes to create and claim the task in the channel and report its number; an agent connected over MCP (Grok Bot) is woken with the request id, does the task in its own app and reports working, then done or failed, with a short note (no channel). A new request for the same chat replaces the open one. Owner only.",
    params: object({ chatID, agentID: raftAgentID, channel: optional(raftChannel), instruction: delegationInstruction }),
    paramDocs: {
      chatID: "Chat ID",
      agentID: "The agent's id (from list_raft_agents, allowed)",
      channel: "The Raft channel for the task, as #name (Raft agents only; an MCP agent has none)",
      instruction: "What the task is, 1-2000 characters (kept on the owner's computer)",
    },
    defaults: {},
    result: delegationView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: the cloud runs read_chat (limit 1), draft_store_put and mark_read at the connector, then sends the Raft agent event",
    check: (p) => (isMcpAgentID(p.agentID) ? (p.channel !== undefined ? "an agent connected over MCP has no Raft channel: leave channel out" : null) : p.channel === undefined ? "channel is required for a Raft agent" : null),
  }),

  cancel_delegation: define({
    description: "Cancel a pending delegation (the agent can no longer report a task). Owner only.",
    params: object({ requestId: delegationRequestID }),
    paramDocs: { requestId: "requestId from request_delegation or list_delegations" },
    defaults: {},
    result: delegationView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the cloud forgets the instruction on the computer (draft_store_delete)",
  }),

  dismiss_delegation: define({
    description: "Put a delegation aside (created, failed or expired): it no longer shows on the chat. Owner only.",
    params: object({ requestId: delegationRequestID }),
    paramDocs: { requestId: "requestId from list_delegations" },
    defaults: {},
    result: delegationView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: draft_store_delete at the connector",
  }),

  list_delegations: define({
    description:
      "The delegations shown on chats (pending, created, failed, expired), newest first, with the instruction of the open ones read from the owner's computer (absent while it is offline), and the channels the owner used before (most recent first). Owner only.",
    params: object({ chatID: optional(chatID) }),
    paramDocs: { chatID: "Only this chat's" },
    defaults: {},
    result: object({ items: array(delegationView, { max: MAX_SHOWN_DELEGATIONS }), channels: array(raftChannel, { max: MAX_RECENT_CHANNELS }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "the cloud's request store (metadata), then draft_store_get at the connector",
  }),

  // A request's story (stories.ts): its progress notes, the agent's questions and the owner's answers, kept in the room.
  list_request_stories: define({
    description:
      "The stories of the requests shown on chats (stories.ts): each one's progress notes in order, the agent's questions and the owner's answers, oldest first. A request with nothing said yet has none. Owner only. HAC #363: with chatID hachi:chat, the turns of the caller's own Hachi Main alone.",
    // Task #223 (Progress, production): `plan` asks for each story's `plan`; a page that does not ask (an older one, whose
    // strict schema refuses a key it does not know) gets the stories without it. Task #272: `memory` the same way.
    // Task #276: `drafts` the same way.
    // Task #274: `parts` the same way: a question with parts and its answers; a page that does not ask reads one plain question.
    // Task #284: `docusign` the same way.
    // Task #290: `times` the same way: when each of a story's drafts and docusign was made (`at`). `library` the same way.
    // Task #307: `skillEdits` the same way.
    // Task:#11: `details` the same way: each step line's `detail`.
    params: object({ chatID: optional(chatID), details: optional(literal(true)), plan: optional(literal(true)), memory: optional(literal(true)), drafts: optional(literal(true)), parts: optional(literal(true)), docusign: optional(literal(true)), times: optional(literal(true)), library: optional(literal(true)), skillEdits: optional(literal(true)) }),
    paramDocs: { chatID: "Only this chat's", details: "true: each line of a step Hachi's own agent took carries what it was about in a few words (detail: the site, the search words, the file), when it said", plan: "true: each story carries the agent's checklist (plan), when it has one", memory: "true: each story carries what the agent asked to change in its memory (memory), when it asked", drafts: "true: each story of a turn of the owner's chat with Hachi carries the reply drafts that turn made (drafts: the draft's requestId, its chatID and its status now), when it made one", parts: "true: a question with several parts carries them (parts) and its answer carries one answer for each (answers); without it such a question reads as one plain question with a reply box", docusign: "true: each story of a turn of the owner's chat with Hachi carries the DocuSign drafts that turn made (docusign: the draft's id, title, how many documents, its signers as Hachi made them, and its status as the room keeps it now), when it made one", times: "true: each of a story's drafts and docusign also carries when the turn made it (at), so a page can show them in the order they were made; absent on one made before the room kept it", library: "true: each story carries the turn's Library card (library: what the turn asked to save in the owner's Library, whether the owner agreed, and what was written), when the turn tried a Library write", skillEdits: "true: each story carries the skill edits the turn proposed (skillEdits: the skill, exactly what would change, the agent's reason, and whether the owner applied it), when it proposed one" },
    defaults: {},
    result: object({ items: array(requestStory, { max: MAX_ACTIVE_DRAFTS + MAX_SHOWN_DELEGATIONS }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the room's own story store",
  }),

  // Task #284 (2026-12-01): the DocuSign card in the owner's chat with Hachi reads its draft live here.
  get_docusign_draft: define({
    description:
      "A DocuSign draft Hachi made, read live from DocuSign (task #284; the card under the turn that made it, list_request_stories docusign: true): its status, when the owner sent it, and its signers as DocuSign has them now, in signing order, each with signedAt once they signed. DocuSign is read at most once every 10 seconds for a draft: between reads the answer is the status the room keeps, without signers. NOT_FOUND: no such draft here (a disconnect of DocuSign removes them). REAUTH_REQUIRED: the owner must connect DocuSign again. Owner only.",
    params: object({ draftId: dsDraftID }),
    paramDocs: { draftId: "The draft's id (dsd_...), from a story's docusign" },
    defaults: {},
    result: docusignDraftView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: the room's DocuSign sign-in and DocuSign itself",
  }),

  get_draft_settings: define({
    description: "The owner's settings for agents' drafts (task #51): clearOnReply, whether the owner's own message in a chat clears agents' drafts made before it (off until turned on). Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({ clearOnReply: boolean() }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the room keeps it",
  }),

  set_draft_settings: define({
    description: "Change the owner's settings for agents' drafts (get_draft_settings). Owner only.",
    params: object({ clearOnReply: boolean() }),
    paramDocs: { clearOnReply: "Whether your own message in a chat clears agents' drafts made before it" },
    defaults: {},
    result: object({ clearOnReply: boolean() }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: the room keeps it",
  }),

  clear_agent_answer: define({
    description:
      "The owner has read an agent's answer (stories.ts `answer`, task #50): the chat no longer shows it. The request and its reply draft, if any, are not touched. Owner only.",
    params: object({ requestId: storyRequestID, answerAt: optional(isoDateTime()) }),
    paramDocs: { requestId: "The request the answer came with (drq_..., dlg_... or hch_...)", answerAt: "The time of the answer the owner saw (its `at`): only that one is cleared, never a newer one (task #80)" },
    defaults: {},
    result: requestStory,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: the room marks the answer seen",
  }),

  answer_memory_ask: define({
    description:
      "Allow or refuse one change Hachi or a pup asked to make to its memory in a turn of the owner's chat with it (task #272; stories.ts memoryAsk, read with list_request_stories memory: true). allow true: the entry is saved (or removed) as the ask says, as the agent's own entry, and the ask is marked allowed; false: nothing is written and it is marked denied. Each ask is answered once. A write the memory refuses (a full section, an entry that is now the owner's own) is said in words and the ask stays pending. Answers the story as it is then (with its plan and memory). Owner only.",
    params: object({ requestId: hachiChatRequestID, id: memoryAskID, allow: boolean() }),
    paramDocs: { requestId: "The turn the ask came in (hch_...)", id: "The ask's id (mas_...)", allow: "true: make the change; false: do not" },
    defaults: {},
    result: requestStory,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: the room's story store and Hachi's agent",
  }),

  answer_agent: define({
    description:
      "Answer the question an agent asked about a request (its open question, stories.ts): the owner's own words (text), or one of the question's choices (choice). A question with parts (task #274): one answer for each part, in their order (answers), each one of that part's choices or the owner's own words; the answer then comes back with the parts in it. The agent is woken with the request again and reads the answer with get_request. Nothing goes to any chat. Owner only.",
    params: object({ requestId: storyRequestID, questionId: questionID, text: optional(answerText), choice: optional(questionChoice), answers: optional(array(answerPartText, { min: 2, max: QUESTION_PARTS_MAX })) }),
    paramDocs: { requestId: "The request the question is about (drq_..., dlg_... or hch_...)", questionId: "The open question's id", text: "The answer in the owner's words", choice: "One of the question's choices, as it was offered", answers: "For a question with parts: one answer for each part, in the parts' order" },
    defaults: {},
    result: requestStory,
    check: (p) => ([p.text, p.choice, p.answers].filter((v) => v !== undefined).length !== 1 ? (p.answers === undefined ? "Give text or choice, one of them." : "Give text, choice or answers, one of them.") : null),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: the room keeps the answer and wakes the agent",
  }),

  // --- dynamic delegation (triage) --- (protocol triage.ts): the cloud labels new inbound messages
  // and may hand a known sender's work message to the owner's work agent. Owner only.

  get_triage_settings: define({
    description: "Dynamic delegation's setting: whether it is on and who handles each kind of message (v1: only work may go to an agent; personal and info stay with the owner, noise is hidden). v2: who gets what is get/set_triage_routing and the Overrides; handlers stays for older apps. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: triageSettings,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud room's setting)",
  }),
  set_triage_settings: define({
    description: "Turn dynamic delegation on or off and choose the agent (one of the allowed agents) that gets work messages from known senders. v2: who gets what is get/set_triage_routing and the Overrides; handlers stays for older apps. Owner only.",
    params: triageSettings,
    paramDocs: { enabled: "Dynamic delegation is on", handlers: "Who handles what: work {agentID, channel?} or null (the owner); personal and info null", draftDelayMin: "Minutes a chat waits before it is handed to its agent: 0, 10 or 30 (absent: 10)" },
    defaults: {},
    result: triageSettings,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud room's setting)",
  }),
  list_triage: define({
    description: "The latest label of each classified chat (work, personal, info, noise or undecided), whether it looked suspicious, whether the sender is known, and why it was or was not sent to an agent. Metadata only. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({ items: array(triageView, { max: MAX_TRIAGE_ITEMS }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's triage store: sealed chat ids and labels)",
  }),
  set_triage_label: define({
    description: "Change a chat's label by hand (the page's kind menu: Work / Personal / Info / Noise): kept as the owner's override and sent to the owner's other pages. With pin, the sender is pinned too (the chat is read for it, so the computer must be online): their new messages get this label without the classifier, and other chats keep theirs. With Work, category picks one of the owner's categories (or other: plain Work); when that changes the chat's category, the cloud then learns from it in the background (the chat's newest inbound message becomes an example of both categories, and their pages are told by triage_taught categories). Kept for older apps; v2 maps the label to a helper (a pin becomes an Override). Owner only.",
    params: object({ chatID, label: triageLabel, pin: optional(boolean()), expect: optional(triagePinTarget), category: optional(triageCategoryChoice) }),
    paramDocs: {
      chatID: "Chat ID",
      label: "task_work, task_personal, info_signal, info_noise or undecided (never pinned)",
      pin: "Also pin the sender to this label for new messages (default false): a Gmail thread's newest inbound sender (matched only when DMARC passed), any other chat the chat itself",
      expect: "With pin: the {kind, match} the owner was shown; another sender found now is BAD_PARAMS and nothing changes",
      category: "With label task_work only: one of the owner's categories (its id, list_triage_categories), or other (plain Work); absent: the chat's category stays. With pin, the sender is pinned to it",
    },
    defaults: {},
    check: (p) => (p.category !== undefined && p.label !== "task_work" ? "category goes with the label task_work only" : null),
    result: object({ ...triageView.shape, pin: optional(triagePin), replaced: optional(triagePinBefore) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's triage store)",
  }),
  // Dynamic delegation v2 (HAC-118, added 2026-12-03, protocol triage.ts): helper rows, Sensitivity, Overrides, Send to…,
  // Not noise. New data travels only here and in /live triage_route; every v1 result above keeps its shape.
  get_triage_routing: define({
    description: "Who sorting may send new messages to (v2): the Personal and Noise sensitivity, each category's helper as it acts on this plan (an external agent gets messages only through a category), and whether Hachi and its pups are rows. agents: legacy, always empty. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: triageRoutingView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud room's triage store)",
  }),
  set_triage_routing: define({
    description: "Set the Personal and Noise sensitivity and Let new people through. agents is legacy and ignored (an external agent gets messages only as a category's helper: save_triage_category `to`). Owner only.",
    params: triageRouting,
    paramDocs: {
      agents: "Legacy, ignored (send []): external agents are no longer rows of their own",
      personal: "low, normal or high: how readily a message stays with the owner instead of a helper (normal: the top pick)",
      noise: "low, normal or high: how readily a message is noise (high: more noise)",
      newPeople: "Let new people through (absent: false, off): a chat app's message from someone the owner never wrote to may go to its helper; Gmail still needs DMARC to pass; a message that tries to instruct an agent still stays with the owner",
    },
    defaults: {},
    result: triageRoutingView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud room's triage store)",
  }),
  list_triage_routes: define({
    description: "Each sorted chat's v2 view: the v1 view plus the helper its newest message went to (You included), whether it is noise and whether it needs a reply from the owner. Metadata only. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({ items: array(triageRouteView, { max: MAX_TRIAGE_ITEMS }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud room's triage store: sealed chat ids and verdicts)",
  }),
  list_triage_overrides: define({
    description: "The owner's Overrides, newest first: an app, a person or group chat, or an email sender, and the helper (or Noise) their new messages go to without sorting. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({ items: array(triageOverride, { max: MAX_TRIAGE_PINS }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud room's triage store: sealed Overrides)",
  }),
  save_triage_override: define({
    description: "Add or change an Override: an app (every chat of it), or the sender of a chat (a Gmail thread's newest inbound sender, else the chat: a person or a whole group), or an existing one by id. With now (Send to…), this chat is also handed to that helper after a short Undo window; nothing is ever sent without the owner's tap. Owner only.",
    params: triageOverrideSave,
    paramDocs: {
      id: "An existing Override to change (list_triage_overrides); only its helper changes",
      app: "An app key (appKeyOf of the chat's network): every chat of that app",
      name: "With app only: the app's name as the owner sees it",
      chatID: "A chat: the Override is for its sender (a Gmail thread's newest inbound sender, matched only when DMARC passed), else the chat itself",
      expect: "With chatID: the {kind, match} the owner was shown; another sender found now is BAD_PARAMS and nothing changes",
      now: "With chatID: this chat goes there now too; to a helper (hachi, pup, agent) it is also handed over after the Undo window. To you or noise only the chat's place changes: no hand-off, and the answer has no handed (default false)",
      only: "With chatID and now: this chat only, no Override kept (a Gmail thread with no sender to match); needs a helper",
      keep: "With chatID, now and to you (the Auto-delegate? ✕): the chat moves to You and the Override is kept, but its own hand-off (a request or delegation open, a hand-off waiting) is left as it is",
      to: "Where it goes: {kind: you}, {kind: hachi}, {kind: pup, pup}, {kind: agent, agentID, channel?} or {kind: noise}",
    },
    defaults: {},
    check: triageOverrideSaveProblem,
    result: triageOverrideSaved,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "read_chat (the chat's newest inbound sender) with chatID; else none (the cloud room's triage store)",
  }),
  delete_triage_override: define({
    description: "Remove an Override (the sender goes back to sorting; views already given stay). With restore, the Override goes back to what it was instead (the toast's Undo of one that replaced another). A delete within the Undo window of a Send to… also stops that hand-off and puts the chat back. Owner only.",
    params: object({ id: triagePin.shape.id, restore: optional(triageOverride) }),
    paramDocs: { id: "The Override's id (list_triage_overrides)", restore: "The Override save_triage_override's answer gave as replaced (the same id): it is kept instead of going. The cloud checks its helper as save_triage_override does" },
    defaults: {},
    // Undo puts back the same sender's Override (its id is the HMAC of kind and match), never another one.
    check: (p) => (p.restore !== undefined && p.restore.id !== p.id ? "restore is the Override with this id" : null),
    result: object({ deleted: boolean(), override: optional(triageOverride) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud room's triage store)",
  }),
  set_triage_noise: define({
    description: "Not noise (and its Undo): set whether one chat is noise, this chat only, until its next sorted message. Nothing is handed over. Owner only.",
    params: object({ chatID, noise: boolean() }),
    paramDocs: { chatID: "Chat ID", noise: "The chat is noise (false: Not noise)" },
    defaults: {},
    result: triageRouteView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud room's triage store)",
  }),
  // HAC-118 phase 2 (chalk 2026-12-03): new people. The chat header's "Auto-delegate?" ✓ is approve_triage_person (its Undo
  // delete_triage_approval); its ✕ is save_triage_override {chatID, to: {kind: you}, now: true, keep: true} (in a group the
  // Override is the whole group's).
  approve_triage_person: define({
    description:
      "Automatically delegate in the future (the ✓ on a chat whose newest route says stranger): the person who wrote it counts as known from now on (Auto-sort still picks the helper for each of their messages: not an Override), and this chat is handed to the helper its newest route went to, as Send to… does: checked first (suspicious, too long, not checked whole, the helper unusable, busy: kept with the owner, why), then after SEND_TO_DELAY_MS unless delete_triage_approval comes first; nothing is ever sent without the owner's tap. A chat already with a helper as its page shows it (a draft request or delegation card still shown, failed, expired and Raft tasks included; an agent's request waiting; a hand-off waiting) only gets the person approved: its hand-off is left as it is, nothing is handed again or replaced (handed false, no why), and a helper no longer usable does not refuse it. Who is approved: a one-to-one chat's person (the chat id), a Gmail thread's newest inbound sender (the address, counted only when a message's DMARC passes), in a group only the member who wrote the route's message (the group and their sender id; the other members stay new people; someone else having written since is BAD_PARAMS). A chat with no route is NOT_FOUND. Owner only.",
    params: triageApprove,
    paramDocs: {
      chatID: "The chat whose newest route says stranger",
      expect: "The {kind, match} the owner was shown (a chat: its id; a Gmail thread: the sender's address); another sender found now is BAD_PARAMS and nothing changes",
    },
    defaults: {},
    result: triageApproved,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "read_chat (the chat's newest inbound sender, and its check)",
  }),
  delete_triage_approval: define({
    description: "Remove an approved person (approve_triage_person's approval.id): they are a new person again. Within SEND_TO_DELAY_MS (+60 s) of the approve it is its Undo (of every chat the person was approved from in that window): the waiting hand-off ends, a hand-off already made ends, and the chat's row is put back as it was (route) while no newer message came. Owner only.",
    params: object({ id: triagePin.shape.id }),
    paramDocs: { id: "The approval's id (approve_triage_person's approval.id)" },
    defaults: {},
    result: triageApprovalDeleted,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud room's triage store)",
  }),
  get_triage_trigger: define({
    description: "The message that made a chat suspicious (task #94, 2026-11-21: shown in the mark's note by default): who sent it, its words cut short, and when. Null when it is not known (a chat marked before 2026-11-21, or no longer suspicious) or no longer among the chat's latest messages. Reads the chat, so the computer must be online. Owner only.",
    params: object({ chatID }),
    paramDocs: { chatID: "Chat ID" },
    defaults: {},
    result: object({ message: nullable(object({ id: string({ min: 1, max: 512 }), sender: text({ min: 1, max: 200 }), text: text({ min: 0, max: 400 }), at: isoDateTime() })) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "read_chat (the chat's latest messages, to find that one)",
  }),
  list_triage_pins: define({
    description: "The owner's pinned senders: each one's new messages get its label without the classifier. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({ items: array(triagePin, { max: MAX_TRIAGE_PINS }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's triage store: sealed pins)",
  }),
  delete_triage_pin: define({
    description: "Remove a pinned sender (their new messages go to the classifier again). Labels already given stay. With restore (the toast's Undo of a pin that replaced another label), the pin goes back to that label instead. Owner only.",
    params: object({ id: triagePin.shape.id, restore: optional(triagePinBefore) }),
    paramDocs: { id: "The pin's id (list_triage_pins)", restore: "The {label, at} set_triage_label's answer gave as replaced: the pin keeps them instead of going" },
    defaults: {},
    result: object({ deleted: boolean(), pin: optional(triagePin) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's triage store)",
  }),
  get_triage_rules: define({
    description: "The owner's rules: their own sentences, sent to the classifier with every message (the ones on). Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: triageRules,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's triage store: sealed rules)",
  }),
  set_triage_rules: define({
    description: "Replace the owner's rules (at most 20 sentences of 300 characters, the ones on at most 2,000 together). They guide the classifier; they never change the labels it may give. Owner only.",
    params: triageRules,
    paramDocs: { rules: "Every rule: {id, text, enabled}" },
    defaults: {},
    result: triageRules,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's triage store)",
  }),
  start_triage_backfill: define({
    description: "Sort the chats already unread in the main inbox once (the newest first, at most 400): each gets a label, behind new messages. Labels only: none of them is handed to an agent. Dynamic delegation must be on and the computer online. While one runs, its progress is returned. With again, the chats are sorted again even when their newest message was sorted already (after a change to sorting); a chat the owner sorted by hand keeps its place. Owner only.",
    params: object({ chatIDs: optional(array(chatID, { min: 1, max: MAX_TRIAGE_BACKFILL })), again: optional(literal(true)) }),
    paramDocs: {
      chatIDs: "The chats to sort, newest first (the owner's page's Unread, as it shows it); without it, the computer's unread chats in the main inbox",
      again: "Task #395: sort them again even when their newest message was sorted already (a chat the owner sorted by hand is left as it is)",
    },
    defaults: {},
    result: triageBackfill,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "list_chats {unreadOnly, inbox: primary} pages, then read_chat per chat as the room's triage reads it",
  }),
  get_triage_backfill: define({
    description: "The progress of the last start_triage_backfill: how many unread chats were queued and how many still wait. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: triageBackfill,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's triage queue)",
  }),
  get_triage_usage: define({
    description: "Today's use of dynamic delegation's classifier: messages sorted so far today, the daily limit, and when the count starts over. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: triageUsage,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's daily counter)",
  }),
  // Custom categories under Work (added 2026-11-19, protocol triage.ts).
  list_triage_categories: define({
    description: "The owner's categories under Work (at most 12), each with its examples and how many chats it caught in the last 7 days. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({ items: array(triageCategoryItem, { max: MAX_TRIAGE_CATEGORIES }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's triage store: sealed categories)",
  }),
  save_triage_category: define({
    description: "Add a category under Work (no id; at most 12) or change one (its id; its version goes up by one): its name, what it is (the sentence the classifier gets), the criteria for yes and no, the example messages (each one read again and checked for instructions to an AI before its text is kept) and who handles it (an allowed agent, or null: the owner). Owner only.",
    params: triageCategorySave,
    paramDocs: {
      id: "The category to change (absent: a new one)",
      name: "Its name (1 or 2 words, at most 40 characters)",
      sentence: "What it is, at most 200 characters: who writes and what they want",
      yes: "When a message is it (at most 300 characters)",
      no: "When a message is not it (at most 300 characters)",
      examples: "The picked messages, {yes: 1-3, no: 0-3} of {chatID, messageID}",
      handler: "Who handles it: {agentID, channel?} of an allowed agent, or null (the owner)",
      enabled: "It is on (default: true for a new one, unchanged for a change)",
      version: "The version this change was made from (optional; the category at another one now: CONFLICT, nothing saved)",
      written: "Who wrote the sentence and criteria: hachi (Hachi's draft as it came) or you (absent: the same text keeps who wrote it, a changed one is the owner's). Hachi's background rewrite only changes text Hachi wrote",
      to: "v2: who handles it: {kind: you}, {kind: hachi}, {kind: pup, pup} (both need Hachi in the plan) or {kind: agent, agentID, channel?}; handler is then set from it (absent: the helper follows handler)",
    },
    defaults: {},
    result: triageCategory,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: TRIAGE_CATEGORY_TIMEOUT_MS,
    beeper: "read_chat per example message (as agents read), then the cloud's triage store",
  }),
  delete_triage_category: define({
    description: "Delete one of the owner's categories: new Work messages are no longer sorted into it, its pins become plain Work pins, and labels it gave show plain Work. Owner only.",
    params: object({ id: triageCategoryID }),
    paramDocs: { id: "The category's id (list_triage_categories)" },
    defaults: {},
    result: object({ deleted: boolean() }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's triage store)",
  }),
  draft_triage_category: define({
    description: "Hachi drafts a category from picked messages (yes, and optionally no): a name, a sentence and the criteria, how the draft does on the picked messages, and other recent Work chats it would catch. Nothing is saved. Free for the owner (not on the usage bar), at most 20 a day (RATE_LIMITED). Owner only.",
    params: triageCategoryDraftParams,
    paramDocs: {
      yes: "The messages that are it, 0-5 of {chatID, messageID} (none: the owner's name and sentence alone, both required)",
      no: "The messages that are not it, 0-5",
      name: "The owner's own name for it (kept as written)",
      sentence: "The owner's own sentence (kept as written)",
      id: "The category being edited (kept; left out of the overlap check)",
      writer: "false: Hachi's writer is not asked (the owner's words as they are); absent: as before",
    },
    defaults: {},
    result: triageCategoryDraft,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: TRIAGE_CATEGORY_TIMEOUT_MS,
    beeper: "read_chat per picked message and per previewed chat (as agents read)",
  }),
  // The owner's own Jev key (task #293): a plan in PLAN_OWN_SORTING_KEY sorts on it alone (none since 2026-12-03; protocol triage.ts).
  get_triage_key: define({
    description: "Whether the owner's own TypeSafe Jev API key for dynamic delegation is set (never the key itself), and whether the account's plan needs one to sort at all (a plan that sorts only on the owner's key). Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: triageKeyState,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud room's setting)",
  }),
  set_triage_key: define({
    description: "Set or remove the owner's own TypeSafe Jev API key for dynamic delegation (a plan that needs one sorts only on it). Checked first with one call to Jev (a key Jev refuses is not kept); kept sealed, never shown again. null removes it. Owner only.",
    params: object({ key: nullable(triageOwnKey) }),
    paramDocs: { key: "The Jev API key (kept sealed, never shown again), or null to remove it" },
    defaults: {},
    result: triageKeyState,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none (the cloud room's setting, checked with one call to Jev)",
  }),
  // --- end dynamic delegation (triage) ---

  // --- read marks (HAC-65) --- (protocol read-marks.ts): HACHI's own read state for the owner, kept
  // in the cloud (sealed chat ids and times). The network is not told. Owner only.

  set_read_marks: define({
    description: "Mark chats read (up to a time: the chat's newest activity the owner saw) or unread, in HACHI only: the network is not told (no read receipt, Gmail keeps its unread label). Sent to the owner's other pages. Owner only.",
    // Task #289 (added 2026-12-01): `lists`, whole lists read up to a time (Mark all read on All chats or an app's list);
    // then `marks` may be empty. Only a caller that sends them gets `lists` back.
    params: object({ marks: array(readMark, { max: MAX_READ_MARKS_PER_SET }), lists: optional(array(listReadMark, { min: 1, max: MAX_LIST_READ_MARKS })) }),
    paramDocs: { marks: "The marks to set, 0-500 (1-500 without lists): {chatID, read, upTo} each (read=false: marked unread)", lists: "Whole lists read up to a time: {network, upTo} each (network null: All chats, every chat)" },
    defaults: {},
    check: (p) => (p.marks.length === 0 && !p.lists ? "marks needs at least one mark (or send lists)" : null),
    result: object({ items: array(readMark, { max: MAX_READ_MARKS_PER_SET }), lists: optional(array(listReadMark, { max: MAX_LIST_READ_MARKS })) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's read marks: sealed chat ids and times; /live readMarks)",
  }),
  list_read_marks: define({
    description: "The owner's read marks in HACHI: per chat, read up to a time or marked unread (the newest 5000). Metadata only. Owner only.",
    // Task #289 (added 2026-12-01): with `lists: true`, the list marks too (a caller from before never gets the key).
    params: object({ lists: optional(boolean()) }),
    paramDocs: { lists: "Also the whole lists read up to a time (Mark all read on All chats or an app's list)" },
    defaults: {},
    result: object({ items: array(readMark, { max: MAX_READ_MARKS }), lists: optional(array(listReadMark, { max: MAX_LIST_READ_MARKS })) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's read marks)",
  }),
  get_plan_limits: define({
    description: "Task #121 (HAC-72): the plan's limits on chat apps and agents, what is connected, what is paused and how much each was used in the last 30 days, and whether the owner has to pick what to keep (the plan went down). Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: planLimitsView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "status (the chat apps) and list_chats pages (their last 30 days), from the cloud; the agents are the room's",
  }),
  set_plan_keep: define({
    description: "Task #121 (HAC-72): the owner picks the chat apps and agents to keep within the plan's limits; the rest are paused (not deleted) until the plan allows them. Owner only.",
    params: object(planKeepParams),
    paramDocs: { accountIDs: "The chat apps to keep: accountIDs from get_plan_limits" + ARRAY_DOC, agentIDs: "The agents to keep: ids from get_plan_limits" + ARRAY_DOC },
    defaults: {},
    result: planLimitsView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "set_account_paused for each chat app that changes",
  }),
  get_read_settings: define({
    description: "The owner's read setting (task #52): syncToApps, whether the owner opening or marking a chat read in HACHI also marks it read in the app (a read receipt; Gmail drops its unread label). Off until turned on. Agents' reads never do. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({ syncToApps: boolean() }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the room keeps it",
  }),
  set_read_settings: define({
    description: "Change the owner's read setting (get_read_settings). Owner only.",
    params: object({ syncToApps: boolean() }),
    paramDocs: { syncToApps: "Whether your reads in HACHI also mark the chat read in the app" },
    defaults: {},
    result: object({ syncToApps: boolean() }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the room keeps it (with it on, the owner's read marks also send mark_read)",
  }),
  get_prefs: define({
    description: "The owner's preferences kept with the account (task #140): pinned agents, the last agents asked, the list the inbox opens with, Unread's order, whether All and Unread show email, and (only when asked with avatar) the avatar of their Hachi. at is null until saved once. Owner only.",
    params: object({ ...OWNER_PREFS_ASKS }),
    paramDocs: { avatar: "true: the answer carries hachiAvatar when the owner picked one (task #238). Without it the answer never has that key." },
    defaults: {},
    result: ownerPrefs,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the room keeps it",
  }),
  set_prefs: define({
    description: "Change some of the owner's preferences (get_prefs): only the fields given. Every other device of the owner's is told. Owner only.",
    params: object({ ...ownerPrefsFields, ...OWNER_PREFS_ASKS }),
    paramDocs: { pinnedAgents: "Agent ids, at most 3", draftAgent: "Agent id or null", delegationAgent: "Agent id or null", defaultList: "all or unread", unreadSort: "urgent or newest", allShowsMail: "Whether All shows email", unreadShowsMail: "Whether Unread shows email", hachiAvatar: "The avatar of the owner's Hachi: <hat>+<prop>, two words of a-z, 0-9 and -, either one empty (cap+pencil, beret+, +); null removes it", avatar: "true: the answer carries hachiAvatar when one is picked (giving hachiAvatar asks too). Without either the answer never has that key." },
    defaults: {},
    result: ownerPrefs,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: the room keeps it",
  }),
  get_mail_inbox: define({
    description: "Task #356: each Gmail address's Show in Inbox setting (Settings > Email): the categories its Inbox shows besides Primary, by Gmail accountID. An address not in it shows Primary only. Kept with the account, the same on every device. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({ accounts: mailInboxSettings }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the room keeps it",
  }),
  set_mail_inbox: define({
    description: "Task #356: set one Gmail address's Show in Inbox setting (the categories its Inbox shows besides Primary; empty: Primary only). Every other device of the owner's is told (prefs). Owner only.",
    params: object({ accountID, shown: mailInboxShown }),
    paramDocs: { accountID: "The Gmail account: gmail:<address>", shown: "The categories shown besides Primary: updates, promotions, social, forums (empty: Primary only)" + ARRAY_DOC },
    defaults: {},
    result: object({ accounts: mailInboxSettings }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none: the room keeps it",
    check: (p) => (/^gmail:[^\s:]+$/.test(p.accountID) ? null : "accountID must be a Gmail account (gmail:<address>)"),
  }),
  list_sent_by: define({
    description:
      "HAC-109 step 5: who of the workspace sent these messages of one chat through Hachi: for each one the room kept, the person (their id and name) and who wrote the words (person: they did; agent: an agent's draft, or an agent's send the person approved, sent as written). A message sent from the app itself, one from before HAC-109 step 5, or one the room no longer keeps is not in the answer. The room keeps no message id (a keyed hash of it) and no text. Owner only.",
    params: object({ chatID, messageIDs: array(messageID, { min: 1, max: SENT_BY_ASK_MAX }) }),
    paramDocs: { chatID: "The chat the messages are in", messageIDs: `The ids of messages the workspace sent there (isSender), at most ${SENT_BY_ASK_MAX}` },
    defaults: {},
    result: object({ items: array(sentBy, { max: SENT_BY_ASK_MAX }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the room keeps it",
  }),
  open_chat: define({
    description: "Task #136 (product analytics): the owner opened a chat in HACHI. With sync.v1 the page shows it from its own copy and nothing else reaches the cloud, so the page says so (at most once a UTC day); it counts as the owner using Hachi that day. Which chat is never said. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({}),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none: the room only counts it (analytics.ts CORE_ACTIONS)",
  }),
  // --- end read marks (HAC-65) ---

  // The connector's draft store (the instruction and the draft text stay on the owner's computer).
  // Cloud-only: only the room sends them, as the steps of the draft actions above.

  draft_store_put: define({
    description: "Internal: keep a draft or delegation request's instruction on the owner's computer.",
    params: object({ requestId: storedRequestID, chatID, instruction: draftInstruction, deadline: isoDateTime() }),
    paramDocs: { requestId: "The request id (drq_ draft, dlg_ delegation)", chatID: "Chat ID", instruction: "The owner's instruction", deadline: "When the request expires" },
    defaults: {},
    result: object({ requestId: storedRequestID, stored: literal(true) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the connector's local draft store)",
  }),

  draft_store_get: define({
    description: "Internal: read draft or delegation requests (instruction, draft) from the owner's computer. Unknown ids are left out.",
    params: object({ requestIds: array(storedRequestID, { min: 1, max: MAX_DRAFT_READ }), mail: optional(literal(true)) }),
    paramDocs: { requestIds: "Request ids", mail: "Task #356 (gmail-drafts.v1): each Gmail draft's mirror in Gmail's Drafts too (mailDraftId, mailDraft)" },
    defaults: {},
    result: object({ items: array(storedDraft, { max: MAX_DRAFT_READ }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the connector's local draft store)",
  }),

  draft_store_set_text: define({
    description: "Internal: keep the agent's draft for a request on the owner's computer (NOT_FOUND if the request is not there). With attachmentId the upload goes with the draft (NOT_FOUND unless it is finished and owner's).",
    params: object({ requestId: draftRequestID, text: draftText, attachmentId: optional(uploadID), owner: optional(uploadOwner) }),
    paramDocs: { requestId: "The request id", text: "The draft", attachmentId: "A finished upload to keep with the draft", owner: "uploadOwnerTag of the agent: the upload must be its own" },
    defaults: {},
    result: object({ requestId: draftRequestID, stored: literal(true) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the connector's local draft store)",
    check: (p) => ((p.attachmentId === undefined) !== (p.owner === undefined) ? "attachmentId and owner go together" : null),
  }),

  draft_store_delete: define({
    description: "Internal: forget draft or delegation requests (instruction and draft) on the owner's computer.",
    params: object({ requestIds: array(storedRequestID, { min: 1, max: MAX_ACTIVE_DRAFTS }) }),
    paramDocs: { requestIds: "Request ids" },
    defaults: {},
    result: object({ deleted: integer({ min: 0, max: MAX_ACTIVE_DRAFTS }) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the connector's local draft store)",
  }),

  // The connector's upload store (uploads.ts): files the owner or an agent is sending, on the owner's
  // computer only. Cloud-only: the room sends the chunks it relays, one req per chunk.

  upload_store_begin: define({
    description: "Internal: start keeping a file on the owner's computer (its name, type and size; the bytes follow in upload_store_chunk).",
    params: object({ uploadId: uploadID, owner: uploadOwner, fileName, mimeType, size: integer({ min: 0, max: MAX_UPLOAD_BYTES }) }),
    paramDocs: { uploadId: "The upload id (upl_)", owner: "uploadOwnerTag of the caller", fileName: "The file's name", mimeType: "Its type", size: "Its size in bytes" },
    defaults: {},
    result: object({ uploadId: uploadID, stored: literal(true) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the connector's local upload store)",
  }),

  upload_store_chunk: define({
    description: "Internal: the next piece of an upload's bytes (index 0, 1, 2 ... in order, at most 256 KiB each).",
    params: object({ uploadId: uploadID, owner: uploadOwner, index: integer({ min: 0, max: MAX_UPLOAD_CHUNKS - 1 }), data: uploadChunkData }),
    paramDocs: { uploadId: "The upload id", owner: "uploadOwnerTag of the caller", index: "This chunk's number, from 0", data: "The bytes, base64" },
    defaults: {},
    result: object({ uploadId: uploadID, index: integer({ min: 0, max: MAX_UPLOAD_CHUNKS - 1 }), received: integer({ min: 0, max: MAX_UPLOAD_BYTES }) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the connector's local upload store)",
  }),

  upload_store_commit: define({
    description: "Internal: every byte of an upload is there (BAD_PARAMS if not): it may now be sent or attached to a draft.",
    params: object({ uploadId: uploadID, owner: uploadOwner }),
    paramDocs: { uploadId: "The upload id", owner: "uploadOwnerTag of the caller" },
    defaults: {},
    result: uploadInfo,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the connector's local upload store)",
  }),

  upload_store_delete: define({
    description: "Internal: forget uploads (their files) on the owner's computer.",
    params: object({ uploadIds: array(uploadID, { min: 1, max: MAX_STORED_UPLOADS }) }),
    paramDocs: { uploadIds: "Upload ids" },
    defaults: {},
    result: object({ deleted: integer({ min: 0, max: MAX_STORED_UPLOADS }) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the connector's local upload store)",
  }),

  upload_store_hold: define({
    description: "Internal: keep an agent's finished upload with its approval (an email the owner has not approved yet): only that agent's own upload, not one on a draft or on another approval (NOT_FOUND otherwise). It then lives at most DRAFT_KEEP_MS (7 days), the owner may preview it, and it goes once sent or released (upload_store_delete).",
    params: object({ uploadId: uploadID, owner: uploadOwner, approvalId: uploadApprovalID }),
    paramDocs: { uploadId: "The upload id", owner: "uploadOwnerTag of the agent: the upload must be its own", approvalId: "The approval it goes with (apr_)" },
    defaults: {},
    result: uploadInfo,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the connector's local upload store)",
  }),

  upload_store_read: define({
    description: "Internal: stream a finished upload's bytes for the owner's preview (chunks under flow control, like get_media). Only the owner's own upload or one on a draft; NOT_FOUND otherwise. Reads nothing else and changes nothing.",
    params: object({ uploadId: uploadID, owner: uploadOwner }),
    paramDocs: { uploadId: "The upload id", owner: "uploadOwnerTag of the caller (always the owner: it is cloud-only)" },
    defaults: {},
    result: mediaHead,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: true,
    timeoutMs: MEDIA_TIMEOUT_MS,
    beeper: "none (the connector's local upload store)",
  }),

  get_email_html: define({
    description: "Internal: one email's HTML for the owner's page, which sanitizes it (cid: pictures inlined; chunks under flow control, like get_media). Agents read `text`.",
    params: object({ chatID, messageID }),
    paramDocs: { chatID: "The Gmail thread", messageID: "A message in it" },
    defaults: {},
    result: mediaHead,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloudOnly: true,
    streamed: true,
    timeoutMs: MEDIA_TIMEOUT_MS,
    beeper: "none (Gmail messages.get, format=full; messages.attachments.get for its cid: images)",
  }),

  resolve_media: define({
    description: "Internal: a shared Instagram reel's or post's own media, fetched through the owner's Instagram session in place of the preview picture the bridge kept (hachi-bridged only, media-resolve.v1); Instagram's public embed will not play many reels. The message then comes again as usual, with the video. Owner only.",
    params: object({ chatID, messageID }),
    paramDocs: { chatID: "Chat ID", messageID: "The message with the shared post" },
    defaults: {},
    result: object({ chatID, messageID, video: boolean() }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: MEDIA_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "POST /v1/chats/{chatID}/messages/{messageID}/resolve-media (hachi-bridged's own; mautrix's resolve media)",
  }),

  reel_stream: define({
    description: "Internal: a shared Instagram reel's playable video link on Instagram's CDN, looked up by the computer with the owner's Instagram session, nothing downloaded (hachi-bridged only, reel-stream.v1), for the owner's page or app to stream straight from Instagram: it starts in about a second. NOT_FOUND when the message shares no video. Owner only.",
    params: object({ chatID, messageID }),
    paramDocs: { chatID: "Chat ID", messageID: "The message with the shared reel" },
    defaults: {},
    result: object({
      chatID,
      messageID,
      url: string({ min: 12, max: 4096, pattern: /^https:\/\/[A-Za-z0-9.-]+\.(?:cdninstagram\.com|fbcdn\.net)\/[^\s<>"'`]*$/ }),
      mimeType: optional(string({ min: 1, max: 100, pattern: /^video\/[a-z0-9.+-]+$/ })),
      width: optional(integer({ min: 1, max: 100_000 })),
      height: optional(integer({ min: 1, max: 100_000 })),
      expiresAt: optional(isoDateTime()),
    }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "POST /v1/chats/{chatID}/messages/{messageID}/reel-stream (hachi-bridged's own)",
  }),

  discard_upload: define({
    description: "Forget a file the owner attached in the web page and then removed (one on an agent's draft stays with the draft). Owner only.",
    params: object({ uploadId: uploadID }),
    paramDocs: { uploadId: "uploadId from POST /api/upload" },
    defaults: {},
    result: object({ uploadId: uploadID, deleted: boolean() }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the connector's local upload store)",
  }),

  /** @deprecated HAC-63 (2026-11-19): To do is gone. No connector says "todo.v1" any more, so the cloud refuses it (NOT_SUPPORTED) without asking one. */
  set_todo: define({
    description: "Retired (HAC-63: To do is gone; refused). Was: the owner's To do state of a chat: true puts it back, false is Done. Idempotent. It lives on the owner's computer, apart from the network's read state: nothing is sent, marked read or archived in the chat app or Gmail. The answer is the flag as it now stands: Done with upTo stays To do (true) if the computer knows a newer message from someone else. Owner only.",
    params: object({ chatID, todo: boolean(), upTo: optional(isoDateTime()) }),
    paramDocs: { chatID: "Chat ID", todo: "true: To do; false: handled", upTo: "For Done: the time of the newest message on the owner's screen" },
    defaults: {},
    result: object({ chatID, todo: boolean() }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none (the connector's To do store)",
  }),

  sync_pull: define({
    description:
      "The owner's page's replica of the inbox (sync.ts): the changes after its cursor, or (no replica, another epoch, a cursor older than the computer kept) a snapshot of the window, a page at a time. Owner only; agents read with list_chats and read_chat.",
    params: syncPullParams,
    paramDocs: { epoch: "The replica's epoch (null: none)", cursor: "The last seq the replica applied", page: "A snapshot's next page (next of the page before)" },
    defaults: {},
    result: syncPullResult,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 120,
    beeper: "none (the connector's inbox.db)",
  }),

  /** @deprecated HAC-63 (2026-11-19): To do is gone. No connector says "older-unread.v1" any more, so the cloud refuses it (NOT_SUPPORTED). */
  get_older_unread: define({
    description: "Retired (HAC-63: To do is gone; refused). Was: what To do's first run left out, per source: count is about how many older unread chats, as the first run counted them and less what has come in since (null: not known), adding: they are on their way in, counting: the source's first run is not finished, so the number is not known yet. A source with nothing to say is not listed. Nothing is changed, and neither the chat apps nor Gmail are asked. Owner only.",
    params: object({ source: enumOf(["beeper", "gmail"] as const) }),
    paramDocs: { source: "Which sources: beeper, or every Gmail account" },
    defaults: {},
    result: object({ items: array(olderUnreadItem, { max: MAX_ACCOUNTS }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none (the connector's To do store: the first run counted it)",
  }),

  /** @deprecated HAC-63 (2026-11-19): To do is gone. No connector says "older-unread.v1" any more, so the cloud refuses it (NOT_SUPPORTED). */
  add_older_unread: define({
    description: "Retired (HAC-63: To do is gone; refused). Was: bring what To do's first run left out of a source into To do, in the background, unless the owner already handled it. Idempotent. It lives on the owner's computer: nothing is sent, marked read or archived in the chat app or Gmail. adding: false: there is nothing (more) to bring in. Owner only.",
    params: object({ source: olderUnreadSource }),
    paramDocs: { source: "beeper, or gmail:<address>" },
    defaults: {},
    result: object({ source: olderUnreadSource, adding: boolean() }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "GET /v1/chats in the background (no write); Gmail threads.list, ids only, a page a second",
  }),

  chat_apps: define({
    description: "The chat apps the owner can connect on the page (Settings > Chats), as the owner's computer has them: each app's accounts, whether one can be added, and its ways to sign in. Only J-Inbox's chat apps. Owner only.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: object({ items: array(chatApp, { max: CHAT_APP_KEYS.length }) }),
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "GET /v1/bridges, GET /v1/bridges/{bridgeID}/login-flows",
  }),

  chat_login_start: define({
    description: "Start connecting a chat app on the owner's computer, or reconnecting one of its accounts (accountID), through the chat app's own sign-in. One at a time: an earlier one is cancelled. Answers the first step. macWindow false: never open a sign-in window on the Mac (the page is on a phone). appWindow true: a website sign-in comes back to the page as a website step, for the iPhone app to show (chat-login-website.v1). appRequests true: the sign-in's own requests to the chat app come back to the page as request steps, for the iPhone app to make from the phone's network (chat-login-request.v1). Owner only.",
    params: object({ app: connectableChatApp, flowID: optional(loginFlowID), accountID: optional(accountID), macWindow: optional(boolean()), appWindow: optional(boolean()), appRequests: optional(boolean()) }),
    paramDocs: { app: "The chat app", flowID: "One of the app's flows (left out: the app's usual sign-in)", accountID: "Reconnect this account instead of adding one", macWindow: "Open a sign-in window on the Mac for a website sign-in (default true)", appWindow: "Hand a website sign-in to the page (the iPhone app shows it) instead of the Mac's window (default false)", appRequests: "Hand the sign-in's requests to the page (the iPhone app makes them) instead of making them from the computer (default false)" },
    defaults: {},
    result: chatLoginState,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "GET /v1/bridges, POST /v1/bridges/{bridgeID}/login-sessions (and DELETE an earlier one)",
  }),

  chat_login_poll: define({
    description: "Where a sign-in stands now: the next step, done, or over. The page asks every second or two; a sign-in nobody asks about for a minute (five while the step is in the phone app) is cancelled. Owner only.",
    params: object({ sessionID: chatLoginSessionID }),
    paramDocs: { sessionID: "sessionID from chat_login_start" },
    defaults: {},
    result: chatLoginState,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 120,
    beeper: "GET /v1/bridges/{bridgeID}/login-sessions/{loginSessionID}; POST .../steps/{stepID} {type: display_and_wait} in the background while a code is shown",
  }),

  chat_login_submit: define({
    description: "Send what the owner typed for a sign-in's form step (a phone number, a code, a password) to the chat app. Kept nowhere, never logged. Owner only.",
    params: object({ sessionID: chatLoginSessionID, stepID: loginStepID, fields: chatLoginFields }),
    paramDocs: { sessionID: "sessionID from chat_login_start", stepID: "The form step's stepID", fields: "Values by field id" },
    defaults: {},
    result: chatLoginState,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "POST /v1/bridges/{bridgeID}/login-sessions/{loginSessionID}/steps/{stepID} {type: user_input, fields}",
  }),

  chat_login_website: define({
    description: "What the iPhone app collected for a sign-in's website step (cookies, request headers), or that its sheet was closed or failed: to the bridge, kept nowhere, never logged. Owner only (chat-login-website.v1).",
    params: object({ sessionID: chatLoginSessionID, stepID: loginStepID, fields: optional(signinFields), lastURL: optional(string({ min: 1, max: 4096 })), closed: optional(literal(true)), failed: optional(literal(true)) }),
    paramDocs: { sessionID: "sessionID from chat_login_start", stepID: "The website step's stepID", fields: "Values by field id", lastURL: "The site's address when they were collected", closed: "The owner closed the sheet", failed: "The sheet could not do it" },
    defaults: {},
    result: chatLoginState,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "POST /v1/bridges/{bridgeID}/login-sessions/{loginSessionID}/steps/{stepID} {type: cookies, fields}",
  }),

  chat_login_request: define({
    description: "The chat app's answer to a sign-in's request step, as the iPhone app got it from the phone's network (status, final address, headers as pairs, body), or that the request failed: to the bridge, kept nowhere, never logged. A body too large for one call goes in parts, each with more true but the last; status, url and headers go with the first. Owner only (chat-login-request.v1).",
    params: object({
      sessionID: chatLoginSessionID,
      stepID: loginStepID,
      status: optional(integer({ min: 100, max: 599 })),
      url: optional(string({ min: 1, max: 4096 })),
      headers: optional(array(signinHeader, { max: SIGNIN_RESPONSE_MAX_HEADERS })),
      bodyBase64: optional(string({ min: 0, max: SIGNIN_RESPONSE_PART_BASE64, pattern: /^[A-Za-z0-9+/]*={0,2}$/ })),
      more: optional(literal(true)),
      failed: optional(literal(true)),
      code: optional(string({ min: 1, max: 100 })),
    }),
    paramDocs: { sessionID: "sessionID from chat_login_start", stepID: "The request step's stepID", status: "The answer's HTTP status (first part)", url: "The address that answered (first part)", headers: "The answer's headers as [name, value] pairs, every Set-Cookie its own (first part)", bodyBase64: "The body, or this part of it, base64", more: "More parts of the body follow", failed: "The phone could not make the request", code: "Why it failed, as the app names it" },
    defaults: {},
    result: chatLoginState,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 120,
    beeper: "POST /v1/bridges/{bridgeID}/login-sessions/{loginSessionID}/steps/{stepID} {type: http_response, status, url, headers, bodyBase64} (hachi-bridged only)",
  }),

  chat_login_cancel: define({
    description: "Stop a sign-in: it is cancelled and a sign-in window on the Mac closes; nothing half-done is left behind. Idempotent. Owner only.",
    params: object({ sessionID: chatLoginSessionID }),
    paramDocs: { sessionID: "sessionID from chat_login_start" },
    defaults: {},
    result: object({ sessionID: chatLoginSessionID, cancelled: literal(true) }),
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "DELETE /v1/bridges/{bridgeID}/login-sessions/{loginSessionID}",
  }),

  // --- Vault (task #173, protocol vault.ts) --- the owner's archive of cards in the cloud's room: answered by the room,
  // never sent to the computer. The owner's page and Hachi's own agent only (HACHI_ONLY_ACTIONS: an agent the owner
  // connected never gets them). Deleting is the owner's alone.

  vault_search: define({
    description:
      "Find cards in the owner's Library (their archive: landlords, properties, leases, files and whatever kinds they keep). With no parameters: the map of the Library, {kinds: [{kind, count, fields, types}]}: which kinds of card there are and, where a definition says so, their fields and each field's type (types, in the order of fields); call it first so you never guess a kind, a field name or what a field takes. With query, kind or linkedTo: {results: [{id, kind, title, missing}], more} (more: true when there are more: ask again with offset). query: words that must all be in the card (any field, any case; not a meaning search: try other words if nothing matches). missing: how many of the kind's defined fields the card lacks. A kind's definition card (to change its fields) is found with kind: \"definition\"; no other search lists them. Files are two separate things: a card's attachments (files with links, found with kind: \"file\" and linkedTo, or in the card's linkedFrom) and Files, the owner's library of files kept on their own, at its top level or in a folder, one level deep. Folders are cards of kind folder, listed only with kind: \"folder\" (the answer also has filesIn: [{folder, count}], folder \"\" being the top level); kind: \"file\" with folder lists one folder's files.",
    params: object(vaultSearchParams),
    paramDocs: { query: "Words that must all be in the card, in any field (at most 8 words count)", kind: "Only cards of this kind (e.g. property)", linkedTo: "Only cards that link to this card id", limit: "How many results, 1-50 (default 10)", offset: "Skip this many results first (the next page, when more was true)", withFields: "true: the answer has rows instead of results: each also with its fields, links ({id, kind, title}), linkedFrom (the cards that link to it, the same way; files left out) and updatedAt", withWho: "true, with withFields (HAC-109 step 5): each row says who changed its card last (changedBy: the person's id and name; agent: Hachi's agent wrote it for them), where that was kept", folder: "With kind: \"file\" only: the files of Files in this folder (a folder card's id), or \"\" for those at the top level; a card's attachments are left out" },
    defaults: {},
    result: vaultSearchResult,
    write: false,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's Library)",
    check: (p) => (p.folder !== undefined && p.kind !== VAULT_FILE_KIND ? 'folder goes with kind: "file" (the files in that folder of Files). To list the folders themselves: kind: "folder".' : null),
  }),
  vault_get: define({
    description:
      "Read one Library card with everything needed to work from it, in one call: {id, kind, fields, missing, links, linkedFrom}. links: the cards it links to, each in full (a property's landlord comes with the property). linkedFrom: the cards that link to it, as {id, kind, title}. missing: the kind's defined fields this card lacks: leave them blank for the owner rather than guess.",
    params: object({ id: vaultID }),
    paramDocs: { id: "The card's id (vr_...), from vault_search" },
    defaults: {},
    result: vaultCard,
    write: false,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's Library)",
  }),
  vault_put: define({
    description:
      "Create or change one Library card. New card: {kind, fields, links}. Every card also takes the field notes: free text (Markdown) about it, whatever its kind's fields are. Change: {id, fields} writes only the fields given (null removes one); links, when given, replaces the card's links. Field names are lower-case words joined by underscores; a value is text, a number, true or false, or a list of texts. A kind with a definition takes only its defined fields (the error lists them). Where the kind has types, send each field as its type: checkbox true or false; number and money a plain number (2400, no currency sign); date text YYYY-MM-DD; email, url (http:// or https://), phone and text as text. The answer: {id, created, saved, replaced, missing}; replaced: the fields that had another value, what it was and who had written it (the card keeps it, so the owner can put it back). To make a new kind, or to say which fields a kind has, put a card of kind definition with fields {kind, fields: [names], types: [a type for each name: text, number, money, date, checkbox, phone, email or url], label, icon}: the first name is the kind's title, types may be left out (then any value goes), required may list the fields a card is missing without (left out: all of them), labels may give each field's name as people read it (in the order of fields; cards still use the field names), label is the name people see, icon is one of the Library's icon names. Files are kept with vault_push, never made here: a card of kind file takes only note, and either links (it is with those cards) or folder (it is in that folder of Files: a folder card's id, null for the top level), never both: take the one off before giving the other. A folder of Files is a card of kind folder with the one field name ({kind: \"folder\", fields: {name}} makes one, {id, fields: {name}} renames it); it has no links and is in no folder. More than about 10 cards at once (a table, a spreadsheet, a list): use vault_import, not one vault_put a card.",
    params: object(vaultPutParams),
    paramDocs: { id: "The card to change (leave out to create one)", kind: "The new card's kind (required to create; a card's kind never changes)", fields: "The fields to write: {name: value}; null as a value removes that field", links: "Ids of the cards this card links to, at most 50 (replaces the card's links)" },
    defaults: {},
    result: vaultPutResult,
    write: true,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's Library)",
    check: (p) => (p.id === undefined && p.kind === undefined ? "Give id (to change a card) or kind (to create one)." : p.id !== undefined && p.kind !== undefined ? "A card's kind never changes: give id without kind." : p.id === undefined && !p.fields ? "A new card needs fields." : p.fields === null ? "fields must be an object." : null),
  }),
  // Task #173 part B: files. A file is a card of kind file (fields name, mime_type, size, note, folder), with the cards
  // it belongs to (links) or in Files (at its top level, or in the folder its field folder names); its bytes are kept by
  // the cloud and never change.
  vault_push: define({
    description: `Keep a file in the owner's Library: with the cards it belongs to (links: a lease's PDF to the lease and the property; it is seen in those cards) or in Files, the owner's library of files kept on their own (folder: a folder card's id; neither links nor folder: Files' top level). Never both. Folders are cards of kind folder: find them with vault_search {kind: "folder"}, make one with vault_put {kind: "folder", fields: {name}}. In what follows, give folder in place of links for a file of Files. A text file (Markdown, notes, CSV) up to ${MAX_VAULT_TEXT_PUSH_BYTES / 1024} KiB: {fileName, text, links} stores it at once and answers {id, name, size}. Any other file, up to ${MAX_VAULT_FILE_BYTES / (1024 * 1024)} MiB: {fileName, mimeType, size, links} (size: its exact bytes, e.g. from stat -c %s) answers {uploadUrl, expiresAt, method: "PUT", next}: then run curl -sS --fail-with-body -T "<the file's path>" "<uploadUrl>" in your shell; its answer {id, name, size} says the file is kept. The address works once, for this one file, for a few minutes. A file never changes: a new version is a new file (link it the same way; the owner deletes the old one if they want).`,
    params: object(vaultPushParams),
    paramDocs: { fileName: "The file's name as the owner sees it (e.g. lease-2026.pdf)", text: "The file's whole text (a text file only; leave out for any other file)", mimeType: "Its type (e.g. application/pdf); a text file's defaults to text/markdown for .md, else text/plain", size: "Its exact size in bytes (any file but a text one given as text)", links: "Ids of the cards it belongs to, at most 50 (not with folder)", folder: "The id of the folder of Files it goes into (a card of kind folder; not with links)" },
    defaults: {},
    result: vaultPushResult,
    write: true,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none (the cloud's Library)",
    check: (p) => (p.text !== undefined && p.size !== undefined ? "Give text (a text file) or size (any other file), not both." : p.text === undefined && p.size === undefined ? "Give text (a text file's whole text) or mimeType and size (any other file, sent with curl to the address the answer gives)." : p.size !== undefined && p.mimeType === undefined ? "Give the file's mimeType with its size." : p.links?.length && p.folder !== undefined ? "A file goes with cards (links) or into a folder of Files (folder), not both." : null),
  }),
  vault_pull: define({
    description: `Get a file kept in the owner's Library (a card of kind file, found with vault_search or in a card's linkedFrom). Up to ${MAX_VAULT_INLINE_PULL_BYTES / (1024 * 1024)} MiB it comes in the answer: on Hachi's computer it is saved in your workspace's inbox-files folder and the answer gives its savedPath (and name, mimeType, size). A bigger file: {downloadUrl, expiresAt, next}: run curl -sS --fail -o "<path>" "<downloadUrl>" in your shell (it works once, for a few minutes).`,
    params: object({ id: vaultID }),
    paramDocs: { id: "The file's card id (vr_...)" },
    defaults: {},
    result: vaultPullResult,
    write: false,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none (the cloud's Library)",
  }),
  vault_import_pack: define({
    description:
      "Put a template's pack of files into the owner's Library (task #264): the forms and reference files your instructions name, copied at once into a folder of Files with the pack's name. The Library asks the owner itself before anything is copied (a card in this chat that lists the files; task #290). Safe to call again: a file of the pack that is already in that folder is left as it is. Answers {folder, files: [{id, name, size}], added}: read a file with vault_pull.",
    params: object({ pack: pupTemplateID }),
    paramDocs: { pack: "The pack's id, as your instructions give it" },
    defaults: {},
    result: object({ folder: vaultID, files: array(object({ id: vaultID, name: string({ min: 1, max: 255 }), size: integer({ min: 0, max: MAX_VAULT_FILE_BYTES }) }), { max: 100 }), added: integer({ min: 0, max: 100 }) }),
    write: true,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none (the cloud's Library)",
  }),
  // #402: many cards in one step. The rows move as a file through a one-time address (as vault_push's), never through
  // the model's output; the cloud checks every line as vault_put would and writes them all after the owner's yes.
  vault_import: define({
    description: `Save many Library cards at once: more than about 10 (a table, a spreadsheet, a list of rows) go through vault_import, never a loop of vault_put. Three steps. 1) In your shell, write a script that makes a JSON Lines file: one line a card, each line exactly vault_put's parameters: {"kind": "property", "fields": {...}, "links": [...]} creates a card, {"id": "vr_...", "fields": {...}} changes one (blank lines are skipped). A line of kind definition may come first, so the cards after it have their kind's fields; lines apply in order. Check the kinds and field names with vault_search first. 2) Call vault_import {size} (size: the file's exact bytes, e.g. from stat -c %s): the answer is {uploadUrl, expiresAt, method: "PUT", next}. 3) Run curl -sS --fail-with-body -T "<the file's path>" "<uploadUrl>": the cloud checks every line as vault_put would. All lines are saved or none: a bad line is named in the answer ("Line 12: ..."), nothing is kept, and you fix the script and start again at step 2. All good: the owner sees a card that lists them; stop there, the Library writes them itself after their yes and Hachi wakes you with the result (never send the file again). At most ${MAX_VAULT_IMPORT_ROWS} lines and ${MAX_VAULT_IMPORT_BYTES / (1024 * 1024)} MiB a file. Importing a table again: find the cards there already (vault_search) and write their lines with id, so they are changed, not made twice.`,
    params: object(vaultImportParams),
    paramDocs: { size: "The JSON Lines file's exact size in bytes" },
    defaults: {},
    result: vaultImportResult,
    write: true,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none (the cloud's Library)",
  }),
  vault_delete: define({
    description: "Delete one Library card for good; cards that linked to it no longer do. A file's card goes with its bytes. A folder goes only once it is empty. Owner only: an agent never deletes from the Library.",
    params: object({ id: vaultID }),
    paramDocs: { id: "The card to delete" },
    defaults: {},
    result: vaultDeleteResult,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none (the cloud's Library)",
  }),

  // --- Artifacts (task #202, protocol artifacts.ts) --- what Hachi's own agent makes for the owner in their own chat
  // with it, kept in the cloud's room: answered by the room, never sent to the computer. The owner's three (list, open,
  // delete) and Hachi's own agent's four (HACHI_ARTIFACT_ACTIONS: an agent the owner connected never gets them). Only
  // where the cloud's switch is on (dev); elsewhere every one answers as an action that does not exist.

  list_hachi_artifacts: define({
    description: "The artifacts made in one of the owner's chats with Hachi, newest changed first, and which turn of that chat made which version (turns). Without pup and session: the caller's own Hachi Main's chat (HAC #363: each person's is their own). Owner only.",
    // Task #223: `generation` asks for each item's `current`; a page that does not ask (an older one) gets the step-1 shape.
    // Task #305: `page` the same way: only a list asked with it may say viewer "html" (a Page), and only while the cloud's
    // HTML_ARTIFACTS_ON is on; an older page, which does not know "html", gets "other" as before.
    // HAC-109 step 5: `who` the same way: each item says who asked for it (for), where the room kept that.
    params: object({ generation: optional(literal(true)), page: optional(literal(true)), who: optional(literal(true)), ...hachiChatAt }),
    paramDocs: { generation: "true: each item says whether the chat's current generation made it (current)", page: "true: an item whose latest version is a Page (an index.html page) says viewer html", who: "true (HAC-109 step 5): each item says the person who asked for it (for: their id and name), where that was kept", ...HACHI_CHAT_AT_DOCS },
    defaults: {},
    result: listHachiArtifactsResult,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none (the cloud's artifacts)",
  }),
  get_hachi_artifact: define({
    description: "One artifact with all its versions, newest first. Owner only.",
    params: object({ id: artifactID }),
    paramDocs: { id: "The artifact's id (art_...)" },
    defaults: {},
    result: hachiArtifactView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none (the cloud's artifacts)",
  }),
  delete_hachi_artifact: define({
    description: "Delete an artifact and all its versions for good. Owner only.",
    params: object({ id: artifactID }),
    paramDocs: { id: "The artifact's id (art_...)" },
    defaults: {},
    result: deleteHachiArtifactResult,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none (the cloud's artifacts)",
  }),
  // Task #202, step 2a: the owner checks a PDF form Hachi filled and corrects it in place. Two NEW actions, so no
  // step-1 result gains a field (an older page parses them strictly). Not Hachi's (not in HACHI_ARTIFACT_ACTIONS).
  get_hachi_artifact_form: define({
    description: "One file of one version of an artifact and its form report (form: null when it has none, or the file is not a PDF). Owner only.",
    params: object({ id: artifactID, version: artifactVersionNumber, file: artifactFileIndex }),
    paramDocs: { id: "The artifact's id (art_...)", version: "Which version (a ready one)", file: "The file's index in that version's files" },
    defaults: {},
    result: getHachiArtifactFormResult,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 120,
    beeper: "none (the cloud's artifacts)",
  }),
  save_hachi_artifact_form: define({
    description:
      "Save the owner's corrections of a PDF form as a new version (by the owner) built on base, the latest version: the answer's uploadPath takes the corrected PDF's exact bytes (PUT, once, by expiresAt), and the version is ready when they arrive. changed: each field whose value the owner changed, with its new value. Owner only.",
    params: object({
      id: artifactID,
      base: artifactVersionNumber,
      file: artifactFileIndex,
      size: integer({ min: 1, max: MAX_ARTIFACT_FILE_BYTES }),
      changed: array(artifactFormChange, { min: 1, max: MAX_ARTIFACT_FORM_FIELDS }),
      note: optional(text({ max: MAX_ARTIFACT_NOTE })),
    }),
    paramDocs: {
      id: "The artifact's id (art_...)",
      base: "The version the owner edited (it must still be the latest)",
      file: "The edited file's index in that version's files (a PDF with a form report)",
      size: "The corrected PDF's exact bytes",
      changed: "The fields the owner changed: [{name, value}] (value \"\" when they emptied it)",
      note: "What the owner changed, in a line (optional)",
    },
    defaults: {},
    result: saveHachiArtifactFormResult,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none (the cloud's artifacts)",
    check: (p) => artifactFormSaveCheck(p.changed),
  }),
  artifact_list: define({
    description: "The artifacts you made in the owner's chat with you since it was last cleared (an hch_ request only), the most recently changed first: {items: [{id, title, latest, files, updatedAt}], more}. Use it to find the one the owner means before artifact_update.",
    params: object(artifactListParams),
    paramDocs: { requestId: "The hch_ request you are working on" },
    defaults: {},
    result: artifactListResult,
    write: false,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none (the cloud's artifacts)",
    check: (p) => artifactRequestCheck(p.requestId),
  }),
  artifact_get: define({
    description:
      "Read an artifact you made in this chat (an hch_ request only): {id, title, latest, version, versions}. version: the one you asked for (else the latest) with its files [{name, mimeType, size}]; versions: every version, newest first. With file (the name of one of its files): that file itself, up to 4 MiB; on your computer it is saved in your workspace's inbox-files folder and the answer gives its savedPath. " + ARTIFACT_FORMS_GET_DOCS,
    params: object(artifactGetParams),
    paramDocs: { requestId: "The hch_ request you are working on", id: "The artifact's id (art_...)", version: "Which version (default: the latest)", file: "The name of one of its files, to get that file itself" },
    defaults: {},
    result: artifactGetResult,
    write: false,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none (the cloud's artifacts)",
    check: (p) => artifactRequestCheck(p.requestId),
  }),
  artifact_create: define({
    description:
      'Make an artifact for the owner in their own chat with you (an hch_ request only): a file, or a few files that belong together, that they open beside the chat, keep and download (a Markdown document, a CSV table, a PDF, a picture, any file). Make one when the result is self-contained and they will keep or reuse it, or it is longer than a short answer; a short answer stays in submit_result\'s answer, and a reply for someone else is a draft, never an artifact. A text file (Markdown, CSV, plain text) up to 64 KiB goes in the call: {name, text}. Any other file, or a bigger text, up to 25 MiB: write it on your computer and give {name, mimeType, size} (size: its exact bytes, e.g. from stat -c %s); the answer gives each such file an uploadUrl: run curl -sS --fail-with-body -T "<the file\'s path>" "<uploadUrl>" for each one, now (each address works once and must be started within 5 minutes). The answer: {id, version, status, files, next}; status ready: the owner sees it now; uploading: they see it once every file has arrived. Keep the id: a change the owner asks for is artifact_update on it, never a new artifact. Give it a short title in the owner\'s language, and say in your answer, in a line, what you made. ' + ARTIFACT_PAGE_DOCS + ' ' + ARTIFACT_FORM_DOCS,
    params: object(artifactCreateParams),
    paramDocs: {
      requestId: "The hch_ request you are working on",
      title: "A short title, in the owner's language",
      files: "The files: each {name, text} (a text file up to 64 KiB) or {name, mimeType, size} (any other file, sent to the address the answer gives). A PDF form you filled also gets form: {fields:[{name, label?, value, status, source}]}",
      note: "What this version is or changed, in a line (optional)",
    },
    defaults: {},
    result: artifactWriteResult,
    write: true,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none (the cloud's artifacts)",
    check: (p) => artifactRequestCheck(p.requestId) ?? artifactFilesCheck(p.files),
  }),
  artifact_update: define({
    description:
      "Make a new version of an artifact (an hch_ request only) when the owner asks for a change to it: the same artifact, never a new one (artifact_list finds its id). files: the files that are new or changed, given as in artifact_create (text in the call up to 64 KiB, else mimeType and size, then curl to its uploadUrl). A file with the name of one already in it replaces that one; the files you leave out stay as they are. remove: names of files to take out. title: a new title, if it should change. The earlier versions stay, and the owner can go back to any of them. The answer: {id, version, status, files, next}, as artifact_create's. " + ARTIFACT_PAGE_DOCS + " " + ARTIFACT_FORM_UPDATE_DOCS + " " + ARTIFACT_FORM_DOCS,
    params: object(artifactUpdateParams),
    paramDocs: {
      requestId: "The hch_ request you are working on",
      id: "The artifact's id (art_...)",
      files: "The files: each {name, text} (a text file up to 64 KiB) or {name, mimeType, size} (any other file, sent to the address the answer gives)",
      remove: "Names of files to take out of the new version",
      title: "A short title, in the owner's language",
      note: "What this version is or changed, in a line (optional)",
      base: ARTIFACT_BASE_DOCS,
    },
    defaults: {},
    result: artifactWriteResult,
    write: true,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 30,
    beeper: "none (the cloud's artifacts)",
    check: (p) =>
      artifactRequestCheck(p.requestId) ?? (!p.files?.length && !p.remove?.length ? "Give files (new or changed ones) or remove (names to take out)." : artifactFilesCheck(p.files ?? [])),
  }),
  // --- Skills (task #307, protocol custom-skills.ts, stories.ts storySkillEdit) --- Hachi's own agent proposes an edit
  // of a skill it can see; nothing changes until the owner approves it on a card in the chat.
  propose_skill_edit: define({
    description:
      `Propose a change to a skill (in a turn of the owner's chat only). Editable: the owner's own skills (ids u-...) and, in a pup's chat, that pup's own skills (ids p-...). Hachi's built-in skills (the others: expense-report, meeting-notes, fill-form, invoice, find-time, ...) cannot be edited. Read the skill's files first (/data/hachi-skills/<id>/...). Each change is an exact text replacement in one file: \`from\` must appear in that file exactly once and becomes \`to\` (to may be empty); an empty \`from\` makes a new file \`path\` with \`to\` as its text. At most ${SKILL_EDIT_CHANGES_MAX} changes and ${SKILL_EDIT_TEXT_MAX} characters of from and to in all: propose a bigger change in parts. The result must still be a valid skill with the same name in SKILL.md's front matter (64 KiB a file, 256 KiB in all). Nothing changes now: the owner sees the change on a card ("${SKILL_EDIT_CHOICES[0]}" / "${SKILL_EDIT_CHOICES[1]}"), and you are woken with this request and their answer, so stop after this call. An applied change takes effect from your next wake (a new turn), not in this run. The answer: {questionId, state: "asked", next}.`,
    params: object({ skill: editableSkillID, changes: array(skillEditChange, { min: 1, max: SKILL_EDIT_CHANGES_MAX }), why: optional(skillEditWhy) }),
    paramDocs: {
      skill: "The skill's id, as your skill list names it (u-... or p-...)",
      changes: "The changes, in order: each {path, from, to}. path: the file inside the skill (SKILL.md, or a/b.md); from: the exact text there now (empty: a new file); to: what it becomes",
      why: "One line for the owner: why this change (optional)",
    },
    defaults: {},
    result: object({ questionId: questionID, state: literal("asked"), next: string({ min: 1, max: 1000 }) }),
    write: true,
    needsApprovalForAgents: false,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 10,
    beeper: "none (the cloud's skills and the turn's story)",
    check: (p) => (p.changes.reduce((n, c) => n + c.from.length + c.to.length, 0) > SKILL_EDIT_TEXT_MAX ? `At most ${SKILL_EDIT_TEXT_MAX} characters of from and to in all: propose a bigger change in parts.` : null),
  }),
  // --- Context (task #223, protocol hachi-context.ts) --- what Hachi's own agent read in the owner's chat with it.
  list_hachi_context: define({
    description: "What Hachi's own agent read in one of the owner's chats with it (task #223): the Library cards and files it opened and the chats it read, newest first, at most 500, each with the turn (requestId) that read it last. A card comes as it is now (card: null when it is no longer in the Library; none without the Library); a chat comes as its id alone. Without pup and session: the caller's own Hachi Main's chat (HAC #363: each person's is their own). Owner only.",
    params: object({ ...hachiChatAt }),
    paramDocs: { ...HACHI_CHAT_AT_DOCS },
    defaults: {},
    result: listHachiContextResult,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 60,
    beeper: "none (the cloud's Context list)",
  }),
  // Task #344 (Apple 5.1.2(i)): the workspace Owner's answer to "Allow Hachi to use AI?" (ai-consent.ts).
  get_ai_consent: define({
    description: "Whether Hachi may send this workspace's data to AI services (task #344): the Owner's answer (consent: allowed, version, at, by; null: not asked yet), the version asked about now, and whether the caller is the Owner (only the Owner is asked). Until it is allowed, sorting, Hachi's own agent, the titles Hachi writes and voice typing are refused. Owner and Members.",
    params: object({}),
    paramDocs: {},
    defaults: {},
    result: aiConsentView,
    write: false,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    beeper: "none: the room keeps it",
  }),
  set_ai_consent: define({
    description: "The Owner allows Hachi to use AI services, or not (task #344). Not allowed: sorting and Hachi's own agent are turned off (nothing is deleted); allowed again, they stay off until turned on. Owner only.",
    params: aiConsentSet,
    paramDocs: { allowed: "true: Hachi may send this workspace's data to the AI services named; false: it may not" },
    defaults: {},
    result: aiConsentView,
    write: true,
    needsApprovalForAgents: false,
    humanOnly: true,
    cloud: true,
    streamed: false,
    timeoutMs: REQUEST_TIMEOUT_MS,
    rateLimitPerMinute: 20,
    beeper: "none: the room keeps it (not allowed: set_triage_settings and set_hachi_agent off)",
  }),
  get_media: define({
    description: "Download an image or file from a message (attachment url or chat avatarURL; email attachments too).",
    params: object({ url: assetUrl() }),
    paramDocs: { url: "An attachment url or avatarURL returned by another action" },
    defaults: {},
    result: mediaHead,
    write: false,
    needsApprovalForAgents: false,
    streamed: true,
    timeoutMs: MEDIA_TIMEOUT_MS,
    beeper: "GET /v1/assets/serve?url=",
  }),
} as const;

export type Actions = typeof ACTIONS;
export type ActionName = keyof Actions;
export type ActionParams<A extends ActionName> = Infer<Actions[A]["params"]>;
export type ActionResult<A extends ActionName> = Infer<Actions[A]["result"]>;

export const ACTION_NAMES = Object.freeze(Object.keys(ACTIONS) as ActionName[]);

/** The params an agent is never shown or let send (retiredParams, and task #356's ownerParams): the manifest and MCP tools leave them out. */
export function agentOmitted(def: { retiredParams?: readonly string[]; ownerParams?: readonly string[] }): string[] {
  return [...(def.retiredParams ?? []), ...(def.ownerParams ?? [])];
}

/** Task #356: the owner-only params (ownerParams) a call carries; the cloud refuses an agent's call with any. */
export function ownerParamsIn(action: ActionName, params: Record<string, unknown>): string[] {
  return ((ACTIONS[action] as { ownerParams?: readonly string[] }).ownerParams ?? []).filter((k) => params[k] !== undefined);
}

/** Actions the cloud answers itself (`cloud: true`): never in a `req` frame. */
export type CloudActionName = { [K in ActionName]: Actions[K] extends { cloud: true } ? K : never }[ActionName];
/** Actions the connector runs: everything a `req` frame may name. */
export type ConnectorActionName = Exclude<ActionName, CloudActionName>;
export const CLOUD_ACTION_NAMES = Object.freeze(ACTION_NAMES.filter((n) => (ACTIONS[n] as { cloud?: boolean }).cloud === true) as CloudActionName[]);
export const CONNECTOR_ACTION_NAMES = Object.freeze(ACTION_NAMES.filter((n) => (ACTIONS[n] as { cloud?: boolean }).cloud !== true) as ConnectorActionName[]);

export function isCloudAction(v: unknown): v is CloudActionName {
  return isActionName(v) && (ACTIONS[v] as { cloud?: boolean }).cloud === true;
}

export function isActionName(v: unknown): v is ActionName {
  return typeof v === "string" && Object.prototype.hasOwnProperty.call(ACTIONS, v);
}

/** Validate params for an action (strict) and fill defaults. */
export function parseActionParams<A extends ActionName>(name: A, raw: unknown): Result<ActionParams<A>> {
  if (!isActionName(name)) return { ok: false, issues: [{ path: [], message: "unknown action" }] };
  const def = ACTIONS[name] as unknown as ActionDef<Shape, unknown>;
  const r = parse(def.params, raw);
  if (!r.ok) return r;
  // Validate again after merging so a bad default can never reach the connector.
  const merged = parse(def.params, { ...def.defaults, ...r.value });
  if (!merged.ok) return merged;
  const problem = def.check?.(merged.value as never);
  if (problem) return { ok: false, issues: [{ path: [], message: problem }] };
  return { ok: true, value: merged.value as ActionParams<A> };
}

export function parseActionResult<A extends ActionName>(name: A, raw: unknown): Result<ActionResult<A>> {
  if (!isActionName(name)) return { ok: false, issues: [{ path: [], message: "unknown action" }] };
  return parse(ACTIONS[name].result as Schema<ActionResult<A>>, raw);
}

const INT_RE = /^-?(0|[1-9]\d{0,15})$/;

/**
 * `raft integration invoke --param k=v` sends every value as a string. Convert strings
 * to the declared boolean/integer/array type; anything unconvertible is left as-is so
 * strict validation rejects it afterwards.
 */
export function coerceAgentParams(name: ActionName, raw: unknown): Record<string, unknown> {
  return coerceParams(isActionName(name) ? (ACTIONS[name].params.shape as Record<string, Schema<unknown>>) : {}, raw);
}

/** coerceAgentParams for any params shape (the agent meta actions' too). */
export function coerceParams(shape: Record<string, Schema<unknown>>, raw: unknown): Record<string, unknown> {
  if (typeof raw !== "object" || raw === null || Array.isArray(raw)) return {};
  const out: Record<string, unknown> = {};
  for (const key of Object.keys(raw)) {
    const v = (raw as Record<string, unknown>)[key];
    const meta = Object.prototype.hasOwnProperty.call(shape, key) ? shape[key]!.meta : undefined;
    let next = v;
    if (typeof v === "string" && meta) {
      if (meta.type === "boolean") next = v === "true" ? true : v === "false" ? false : v;
      else if (meta.type === "integer") next = INT_RE.test(v) ? Number(v) : v;
      else if (meta.type === "array" && v.startsWith("[")) {
        try {
          next = JSON.parse(v);
        } catch {
          next = v;
        }
      }
    }
    Object.defineProperty(out, key, { value: next, enumerable: true, writable: true, configurable: true });
  }
  return out;
}
