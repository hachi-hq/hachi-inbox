// The connector's whitelist. A request names a catalogue action; params are validated (and
// defaulted) with parseActionParams; the action calls only its own Beeper endpoints; the result is
// checked with parseActionResult before it may leave the Mac. Anything else (the cloud's own
// actions included: the snooze store and the draft requests live in the cloud) is NOT_ALLOWED.
// The draft_store_* actions never reach Beeper: they keep draft texts in this computer's draft store;
// the upload_store_* actions and discard_upload keep files being sent in its upload store (and
// upload_store_read streams one back for the owner's preview). set_todo, get_older_unread and add_older_unread (To do, gone
// since HAC-63) are refused: the hello no longer says "todo.v1" or "older-unread.v1", so the cloud asks none of them.
// chat_apps and chat_login_* connect the owner's chat apps through Beeper's own sign-in (chat-login.ts): owner only, and what
// the owner types passes through to Beeper without being kept or logged.
// sync_pull answers from inbox.db ("sync.v1", inbox/): a delta or a snapshot of the window. The owner's actions on a chat hold
// that chat's reads in inbox.db while they run, then read it with the request's opId (ctx.opId, from reqFrame.opId), so the
// changes they caused carry it. With an opId (a page that syncs) the answer goes once those changes are in inbox.db (or after
// SYNC_WAIT_MS, and never past the request's deadline), so the page's optimistic copy never outlives the answer by much; without one
// nothing waits.
import {
  ACTIONS,
  DRAFT_KEEP_MS,
  isActionName,
  isCloudAction,
  makeError,
  parseActionParams,
  parseActionResult,
  isOutlookID, parseOutlookAssetURL, parseOutlookChatID,
  parseGmailAssetURL,
  parseGmailPhotoURL,
  parseGmailChatID,
  type ActionParams,
  type ActionResult,
  type ConnectorActionName,
  type ErrorBody,
  type MediaHead,
} from "@j-inbox/protocol";
import type { BeeperClient } from "./beeper-client.ts";
import type { AssetAllowlist } from "./assets.ts";
import type { BeeperActions, Outcome, RequestContext } from "./actions.ts";
import type { IdempotencyCache } from "./idempotency.ts";
import { openMedia } from "./media.ts";
import { createRouter } from "./sources.ts";
import type { OutlookService } from "./outlook/service.ts";
import { SourceFailure } from "./merge.ts";
import type { GmailService } from "./gmail/service.ts";
import { DraftStore } from "./drafts.ts";
import { UploadError, UploadStore } from "./uploads.ts";
import { createChatLogin, type ChatLogin } from "./chat-login.ts";
import type { SyncHooks } from "./inbox/index.ts";
import { DraftMirror } from "./gmail/mirror.ts";

export type DispatchResult =
  | { kind: "res"; ok: true; data: unknown; error?: undefined }
  | { kind: "res"; ok: false; error: ErrorBody; data?: undefined }
  | { kind: "media"; head: MediaHead; body: ReadableStream<Uint8Array>; cancel(): void };

type Handler = (p: any, ctx: RequestContext) => Promise<DispatchResult>;

const fail = (code: ErrorBody["code"], message: string): DispatchResult => ({ kind: "res", ok: false, error: makeError(code, message) });
/** set_todo, get_older_unread and add_older_unread since HAC-63 (2026-11-19): To do is gone. */
const retired = fail("NOT_SUPPORTED", "To do is gone from Hachi: there is nothing to mark done.");

/**
 * The owner's actions that change one chat at the source (its row, its messages): inbox.db reads it again after, with the opId.
 * Others that change chats do it through their own events, with no opId (README "Which owner's actions put their opId"):
 * gmail_connect. A page ends its copy of those on the answer.
 */
const CHAT_ACTIONS: ReadonlySet<string> = new Set(["send_message", "react", "mark_read", "archive", "pin_chat", "draft_reply", "email_label", "email_draft_save", "outlook_move"]);
/** The longest an answer waits for inbox.db to take in what its action changed. */
export const SYNC_WAIT_MS = 3_000;
/**
 * And never closer than this to the request's deadline (ctx.deadline): the cloud link's watchdog
 * answers a started write UNKNOWN_OUTCOME ("Check before trying again") soon after it, and a write
 * that did what it was asked must not be told so because inbox.db was slow to read it back (a slow
 * Beeper, or the read queued behind the Reconciler's). The page's copy then ends with the answer.
 */
export const SYNC_WAIT_MARGIN_MS = 100;
const atMost = (p: Promise<unknown>, ms: number) => {
  let t: ReturnType<typeof setTimeout> | undefined;
  return Promise.race([p.catch(() => {}), new Promise((r) => (t = setTimeout(r, ms)))]).finally(() => clearTimeout(t));
};

/** The upload store's refusals (UploadError) as answers. */
function upload(fn: () => DispatchResult): DispatchResult {
  try {
    return fn();
  } catch (e) {
    if (e instanceof UploadError) return { kind: "res", ok: false, error: e.body };
    throw e;
  }
}

const whole = (bytes: Uint8Array, head: MediaHead): DispatchResult => {
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      if (bytes.length) c.enqueue(bytes);
      c.close();
    },
  });
  return { kind: "media", head, body, cancel: () => void body.cancel().catch(() => {}) };
};

/** An email attachment's bytes, or a person's photo from the owner's contacts (people.ts), as a get_media stream (both come whole). */
async function openGmailMedia(gmail: GmailService | null, assets: AssetAllowlist, url: string, ctx: RequestContext): Promise<DispatchResult> {
  if (!assets.has(url)) return fail("NOT_ALLOWED", "This media URL was not returned by this connector. Reload the chat and use a URL from its result.");
  const photo = parseGmailPhotoURL(url);
  if (photo) {
    if (!gmail?.has(photo.email)) return fail("NOT_FOUND", "This photo's account is not on this computer any more.");
    const r = await gmail.photo(photo.email, photo.id, ctx.signal);
    return r.ok ? whole(r.bytes, { mimeType: r.mimeType, size: r.bytes.length }) : { kind: "res", ok: false, error: r.error };
  }
  const g = parseGmailAssetURL(url);
  const s = g && gmail ? gmail.source(g.email) : null;
  if (!g || !s) return fail("NOT_FOUND", "This email attachment's account is not on this computer any more.");
  const r = await s.attachment(g.messageId, g.attachmentId, ctx);
  if (!r.ok) return { kind: "res", ok: false, error: r.error };
  return whole(r.data.bytes, { mimeType: r.data.mimeType, size: r.data.bytes.length, fileName: r.data.fileName });
}

/** An email's sanitized HTML as a stream, for the owner's page. Not for anything else: the action is cloud-only and owner-only. */
async function openEmailHtml(gmail: GmailService | null, p: { chatID: string; messageID: string }, ctx: RequestContext): Promise<DispatchResult> {
  const g = parseGmailChatID(p.chatID);
  if (!g) return fail("NOT_SUPPORTED", "Only email has HTML to show.");
  const s = gmail ? gmail.source(g.email) : null;
  if (!s) return fail("NOT_FOUND", "This email's account is not on this computer any more.");
  const r = await s.emailHtml(g.threadId, p.messageID, ctx);
  if (!r.ok) return { kind: "res", ok: false, error: r.error };
  const bytes = r.data;
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      if (bytes.length) c.enqueue(bytes);
      c.close();
    },
  });
  return { kind: "media", head: { mimeType: "text/html", size: bytes.length }, body, cancel: () => void body.cancel().catch(() => {}) };
}

export function createDispatcher(o: {
  actions: BeeperActions;
  client: BeeperClient;
  assets: AssetAllowlist;
  outlook?: OutlookService | null;
  gmail?: GmailService | null;
  idempotency?: IdempotencyCache<Outcome<unknown>>;
  drafts?: DraftStore;
  uploads?: UploadStore;
  /** Connecting chat apps (chat-login.ts). Without one (tests): over this dispatcher's client, with no sign-in window on the Mac. */
  chatLogin?: ChatLogin;
  /** The inbox kept for sync (inbox/). Without one: sync_pull is NOT_SUPPORTED (and the hello does not say "sync.v1"). */
  inbox?: SyncHooks | null;
}) {
  // Without a file (tests): in memory.
  const drafts = o.drafts ?? new DraftStore();
  const uploads = o.uploads ?? new UploadStore({ draftAlive: (id) => drafts.has(id) });
  const available = (id: string) => !isOutlookID(id) || !!o.outlook?.has(parseOutlookChatID(id)?.accountID ?? "");
  const unavailable = (chat: string) => !available(chat);
  uploads.block(drafts.attachmentsOf(drafts.requestsWhere(unavailable)));
  // Bind before serving any request. The same synchronous path runs on removal
  // and after an interrupted removal, even for a mailbox with no current rows.
  o.outlook?.bindCleanup((id, opId) => {
    const requests = drafts.requestsWhere((chat) => chat.startsWith(id + ":"));
    const files = drafts.attachmentsOf(requests);
    uploads.block(files);
    const complete = o.inbox?.forgetOutlook?.(id, opId) ?? false;
    // Keep the durable list of files on the drafts until deletion succeeds.
    if (files.length) uploads.delete(files);
    if (requests.length) drafts.delete(requests, unavailable);
    return complete;
  });
  const chatLogin = o.chatLogin ?? createChatLogin({ client: o.client, windows: null });
  /** The chat_apps and chat_login_* actions: owner only (the cloud and the connector's link refuse agents), what is typed passes through to Beeper. */
  const login =
    <N extends "chat_apps" | "chat_login_start" | "chat_login_poll" | "chat_login_submit" | "chat_login_website" | "chat_login_request" | "chat_login_cancel">(name: N): Handler =>
    async (p, ctx) => {
      const r = await (chatLogin[name] as (p: unknown, ctx: RequestContext) => Promise<Outcome<unknown>>)(p, ctx);
      return r.ok ? checked(name, r.data) : { kind: "res", ok: false, error: r.error };
    };
  // Task #356 (gmail-drafts.v1): agents' drafts for Gmail threads mirrored into Gmail's Drafts there (gmail/mirror.ts).
  const mirror = new DraftMirror({ gmail: () => o.gmail ?? null, drafts, uploads });
  // Task #356 review: the router knows them (never the owner's draft to resume; their sends after their saves).
  const router = createRouter({ beeper: o.actions, outlook: o.outlook, gmail: o.gmail ?? null, assets: o.assets, idempotency: o.idempotency, uploads, mirrors: { isMirror: (id) => drafts.requestOfMirror(id) !== null, sending: (id, work) => mirror.sendAs(id, work) } });
  const checked = (name: ConnectorActionName, data: unknown): DispatchResult => {
    const r = parseActionResult(name, data);
    return r.ok ? { kind: "res", ok: true, data: r.value } : fail("INTERNAL", "The connector produced an invalid result.");
  };
  const via =
    (name: Exclude<ConnectorActionName, "outlook_inventory" | "get_media" | "get_email_html" | "discard_upload" | `draft_store_${string}` | `upload_store_${string}` | "set_todo" | "sync_pull" | "get_older_unread" | "add_older_unread" | "chat_apps" | `chat_login_${string}`>): Handler =>
    async (p, ctx) => {
      const r = await (router[name] as (p: unknown, ctx: RequestContext) => Promise<{ ok: boolean; data?: unknown; error?: ErrorBody }>)(p, ctx);
      if (!r.ok) return { kind: "res", ok: false, error: r.error! };
      return checked(name, r.data);
    };

  const handlers = {
    status: via("status"),
    list_chats: via("list_chats"),
    unread_summary: via("unread_summary"),
    read_chat: via("read_chat"),
    search_messages: via("search_messages"),
    draft_reply: via("draft_reply"),
    draft_recipient_preview: via("draft_recipient_preview"),
    send_message: via("send_message"),
    react: via("react"),
    resolve_media: via("resolve_media"),
    reel_stream: via("reel_stream"),
    mark_read: via("mark_read"),
    archive: via("archive"),
    pin_chat: via("pin_chat"),
    email_label: via("email_label"),
    email_unsubscribe: via("email_unsubscribe"),
    email_draft_save: via("email_draft_save"),
    email_draft_get: via("email_draft_get"),
    email_draft_delete: via("email_draft_delete"),
    mail_recipients: via("mail_recipients"),
    mail_signature: via("mail_signature"),
    remove_account: via("remove_account"),
    set_account_paused: via("set_account_paused"),
    compose_email: via("compose_email"),
    forward_email: via("forward_email"),
    outlook_connect: via("outlook_connect"),
    outlook_prepare: via("outlook_prepare"),
    // Never infer absence from a filtered status, truncated health frame or unavailable database.
    outlook_inventory: async () => o.outlook
      ? checked("outlook_inventory", { complete: true, accountIDs: o.outlook.statusAccounts().map((a) => a.accountID) })
      : fail("NOT_SUPPORTED", "Outlook storage is unavailable."),
    outlook_folders: via("outlook_folders"),
    outlook_move: via("outlook_move"),
    gmail_connect: via("gmail_connect"),
    draft_store_put: async (p: { requestId: string; chatID: string; instruction: string; deadline: string }) => {
      if (!available(p.chatID)) return fail("NOT_FOUND", "This mailbox has been removed.");
      drafts.put(p);
      return checked("draft_store_put", { requestId: p.requestId, stored: true });
    },
    draft_store_get: async (p: { requestIds: string[]; mail?: true }) => {
      const items = drafts.get(p.requestIds).filter((d) => available(d.chatID)).map((d) => {
        const a = drafts.attachmentOf(d.requestId);
        const info = a ? uploads.info(a) : null;
        return info ? { ...d, attachment: info } : d;
      });
      // Task #356: with `mail` (a cloud that reads them), each Gmail draft's mirror and where it stands.
      return checked("draft_store_get", { items: p.mail ? await mirror.withMail(items) : items });
    },
    draft_store_set_text: async (p: { requestId: string; text: string; attachmentId?: string; owner?: string }) => {
      const gone = `This draft request is not on this computer (it was handled or is older than ${DRAFT_KEEP_MS / 86_400_000} days).`;
      const draft = drafts.get([p.requestId])[0];
      if (!draft || !available(draft.chatID) || !p.requestId.startsWith("drq_")) return fail("NOT_FOUND", gone);
      // Only the agent's own finished upload, and not one on another draft.
      if (p.attachmentId && !uploads.claim(p.attachmentId, p.owner!, p.requestId, drafts.createdAt(p.requestId) ?? Date.now())) return fail("NOT_FOUND", "That upload is not on this computer, not finished, or not yours. Upload the file again.");
      const before = drafts.attachmentOf(p.requestId);
      if (!drafts.setText(p.requestId, p.text, p.attachmentId)) return fail("NOT_FOUND", gone);
      if (before && before !== p.attachmentId) uploads.delete([before]);
      // Task #356: a Gmail thread's draft goes into Gmail's Drafts too, in the background (the agent does not wait for Gmail).
      if (p.requestId.startsWith("drq_")) void mirror.update(p.requestId);
      return checked("draft_store_set_text", { requestId: p.requestId, stored: true });
    },
    draft_store_delete: async (p: { requestIds: string[] }) => {
      // A draft's file goes with it.
      const files = drafts.attachmentsOf(p.requestIds);
      // Cloud cleanup may race a failed mailbox purge. Keep its file references until the retry succeeds.
      const pending = files.filter((file) => uploads.isBlocked(file));
      if (pending.length) uploads.delete(pending);
      // Task #356: their mirrors in Gmail's Drafts go with them.
      mirror.forget(drafts.mirrorsOf(p.requestIds));
      const deleted = drafts.delete(p.requestIds, unavailable);
      if (files.length > pending.length) uploads.delete(files.filter((file) => !pending.includes(file)));
      return checked("draft_store_delete", { deleted });
    },
    upload_store_begin: async (p: { uploadId: string; owner: string; fileName: string; mimeType: string; size: number }) => upload(() => (uploads.begin(p), checked("upload_store_begin", { uploadId: p.uploadId, stored: true }))),
    upload_store_chunk: async (p: { uploadId: string; owner: string; index: number; data: string }) => upload(() => checked("upload_store_chunk", { uploadId: p.uploadId, index: p.index, received: uploads.chunk(p).received })),
    upload_store_commit: async (p: { uploadId: string; owner: string }) => upload(() => checked("upload_store_commit", uploads.commit(p))),
    upload_store_delete: async (p: ActionParams<"upload_store_delete">) => {
      if (p.approvalId !== undefined) {
        const deleted = uploads.releaseApproval(p.uploadIds[0]!, p.approvalId);
        return checked("upload_store_delete", { deleted });
      }
      uploads.block(p.uploadIds);
      return checked("upload_store_delete", { deleted: uploads.delete(p.uploadIds) });
    },
    // An agent's file on its compose_email approval (task #47): only its own finished upload, not one on a draft or another approval.
    upload_store_hold: async (p: { uploadId: string; owner: string; approvalId: string }) => {
      if (!uploads.claim(p.uploadId, p.owner, p.approvalId, Date.now())) return fail("NOT_FOUND", "That upload is not on this computer, not finished, or not yours. Upload the file again.");
      const info = uploads.info(p.uploadId);
      return info ? checked("upload_store_hold", info) : fail("NOT_FOUND", "That upload is not on this computer, not finished, or not yours. Upload the file again.");
    },
    upload_store_read: async (p: { uploadId: string; owner: string }): Promise<DispatchResult> => {
      try {
        const f = uploads.open(p.uploadId, p.owner);
        return { kind: "media", head: { mimeType: f.info.mimeType, size: f.info.size, fileName: f.info.fileName }, body: f.body, cancel: f.cancel };
      } catch (e) {
        if (e instanceof UploadError) return { kind: "res", ok: false, error: e.body };
        throw e;
      }
    },
    get_email_html: async (p: { chatID: string; messageID: string }, ctx) => {
      if (!isOutlookID(p.chatID)) return openEmailHtml(o.gmail ?? null, p, ctx);
      if (!o.outlook) return fail("NOT_SUPPORTED", "Outlook is unavailable.");
      const value = await o.outlook.source(p.chatID).html(p.chatID, p.messageID, ctx);
      const bytes = new TextEncoder().encode(value);
      return whole(bytes, { mimeType: "text/html", size: bytes.length });
    },
    discard_upload: async (p: { uploadId: string }) => checked("discard_upload", { uploadId: p.uploadId, deleted: uploads.discard(p.uploadId) }),
    // sync.v1 (task #57): inbox.db answers it. Without an inbox (it could not be opened) the hello does not say sync.v1, so the cloud does not ask.
    sync_pull: async (p: { epoch?: string | null; cursor?: number | null; page?: string }) => {
      if (!o.inbox) return fail("NOT_SUPPORTED", "This computer does not keep the inbox for sync.");
      const r = o.inbox.pull(p);
      return r.ok ? checked("sync_pull", r.data) : { kind: "res", ok: false, error: r.error };
    },
    // To do is gone (HAC-63): an older cloud that still asks is told so, and nothing changes.
    set_todo: async () => retired,
    get_older_unread: async () => retired,
    add_older_unread: async () => retired,
    chat_apps: login("chat_apps"),
    chat_login_start: login("chat_login_start"),
    chat_login_poll: login("chat_login_poll"),
    chat_login_submit: login("chat_login_submit"),
    chat_login_website: login("chat_login_website"),
    chat_login_request: login("chat_login_request"),
    chat_login_cancel: login("chat_login_cancel"),
    get_media: async (p: { url: string }, ctx) => {
      if (isOutlookID(p.url)) {
        const asset = parseOutlookAssetURL(p.url);
        if (!asset || !o.assets.has(p.url)) return fail("NOT_ALLOWED", "Reload this email before fetching its attachment.");
        if (!o.outlook) return fail("NOT_SUPPORTED", "Outlook is unavailable.");
        const f = await o.outlook.source(asset.accountID).attachment(asset.messageID, asset.attachment, ctx);
        return whole(f.bytes, { size: f.bytes.length, fileName: f.fileName, mimeType: f.mimeType });
      }
      if (p.url.startsWith("gmail://")) return openGmailMedia(o.gmail ?? null, o.assets, p.url, ctx);
      const r = await openMedia(o.client, o.assets, p.url, ctx.signal);
      return r.ok ? { kind: "media", head: r.head, body: r.body, cancel: r.cancel } : { kind: "res", ok: false, error: r.error };
    },
  } satisfies Record<ConnectorActionName, Handler>;

  return {
    /** Task #356: agents' drafts mirrored into Gmail's Drafts (tests wait for it: mirror.settled()). */
    mirror,
    /** read_chat as Beeper and Gmail have it (no To do flags): what To do reads. */
    readChat: (p: { chatID: string; limit: number; cursor?: string }, ctx: RequestContext): Promise<Outcome<ActionResult<"read_chat">>> => router.read_chat(p, ctx),
    isWrite: (action: string): boolean => !isActionName(action) || ACTIONS[action].write,
    async dispatch(action: string, raw: unknown, ctx: RequestContext = {}): Promise<DispatchResult> {
      if (!isActionName(action) || isCloudAction(action)) return fail("NOT_ALLOWED", "This action is not allowed.");
      const p = parseActionParams(action, raw);
      if (!p.ok) {
        const where = [...new Set(p.issues.map((i) => i.path.join(".") || "params"))].slice(0, 5).join(", ");
        return fail("BAD_PARAMS", `Invalid params for ${action} (${where}).`);
      }
      const target = p.value as { accountID?: string; chatID?: string; outlookMoveID?: string; outlookUndoID?: string };
      if (action === "chat_login_start" && isOutlookID(target.accountID)) return fail("NOT_ALLOWED", "Use the Microsoft mailbox connection.");
      if ((target.outlookMoveID || target.outlookUndoID) && !parseOutlookChatID(target.chatID)) return fail("BAD_PARAMS", "Choose an Outlook conversation.");
      // The owner's action on a chat: inbox.db holds that chat's reads until it is done, then reads it with the opId.
      const chatID = o.inbox && CHAT_ACTIONS.has(action) ? (p.value as { chatID?: string }).chatID : undefined;
      const end = chatID ? o.inbox!.begin(chatID, ctx.opId) : null;
      let r: DispatchResult;
      try {
        r = await (handlers[action] as Handler)(p.value, ctx);
      } catch (e) {
        r = e instanceof SourceFailure ? { kind: "res", ok: false, error: e.body } : fail("INTERNAL", "The connector failed while handling this request.");
      }
      const ok = r.kind === "res" && r.ok;
      const after: Promise<unknown>[] = [];
      if (end) after.push(end(ok));
      const removedOutlook = action === "remove_account" && isOutlookID((p.value as { accountID: string }).accountID);
      if (!removedOutlook && o.inbox && r.kind === "res" && r.ok && ACTIONS[action].write) after.push(o.inbox.caused(action, p.value as Record<string, unknown>, r.data, ctx.opId));
      const wait = ctx.deadline !== undefined ? Math.min(SYNC_WAIT_MS, ctx.deadline - Date.now() - SYNC_WAIT_MARGIN_MS) : SYNC_WAIT_MS;
      if (ctx.opId && after.length && wait > 0) await atMost(Promise.all(after), wait);
      else for (const x of after) x.catch(() => {});
      return r;
    },
  };
}

export type Dispatcher = ReturnType<typeof createDispatcher>;
