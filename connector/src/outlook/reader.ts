import { randomBytes } from "node:crypto";
import {
  MAIL_LABELS, MAX_PAGE_LIMIT, READ_CHAT_DEFAULT_LIMIT, cleanMimeType, emailRecipient, inMailFolder, is, outlookChatID, recipientMatches,
  sanitizeFileName, sanitizeLine, type ActionParams, type ActionResult, type ChatSummary, type ListReadMark, type MailRecipient, type MessageItem,
} from "@j-inbox/protocol";
import type { RequestContext } from "../actions.ts";
import { skipRead, skipScope } from "../skip-read.ts";
import { activityMs } from "../gmail/map.ts";
import type { MergeItem, SourcePage } from "../merge.ts";
import { fitToFrame } from "../pager.ts";
import type { OutlookAccount } from "./accounts.ts";
import { conversationMessages } from "./actions.ts";
import { listFiles, messageWithFiles, readFile, type FilesWay } from "./files.ts";
import { fail, GraphError } from "./graph.ts";
import { knownLengths } from "./lengths.ts";
import { compareMessages, htmlBody, mapMessage, summarize, visibleMessages } from "./map.ts";
import { OutlookSync } from "./sync.ts";
import { MESSAGE_FIELDS, attachmentKey, digest, itemKey, threadKey, type GraphAttachment, type GraphMessage, type GraphPage } from "./types.ts";

const path = (id: string) => "/me/messages/" + encodeURIComponent(id);
const fullFields = MESSAGE_FIELDS + ",body,uniqueBody,internetMessageHeaders";
const folderNames = { inbox: "inbox", other: "inbox", sent: "sentitems", drafts: "drafts", spam: "junkemail", trash: "deleteditems" } as const;
const away = (kind: string) => kind === "junkemail" || kind === "deleteditems";
// Task #508: a read's messages in flight at once. Outlook allows an app "Four concurrent requests" on a mailbox
// (throttling-limits, Outlook service limits). GraphClient's slots hold every request of the mailbox to those four, this
// read's, the poll's and any other, each in the order asked: a read reserves none and adds none.
const READ_AT_ONCE = 4;
// Task #508: what a read listed of a message's files (FilesKept), as Gmail's fullKept: two minutes, the newest reads,
// and no message whose list is longer than FILES_KEPT_CHARS as JSON (hundreds of files, or names of no real length).
const FILES_KEPT_MS = 2 * 60_000;
const FILES_KEPT_MESSAGES = 60;
const FILES_KEPT_CHARS = 32_000;
// How long a mailbox that refused a way to read a message with its files (FilesWay) is not asked that way again.
const FILES_WAY_MS = 10 * 60_000;
type List = Partial<ActionParams<"list_chats">>;
type Search = ActionParams<"search_messages">;
type Chats = Map<string, { chat: ChatSummary; urls: string[] }>;
type Position = { scope: string; until: number; ids: string[]; pos: number; next?: string; seen: Set<string> };

// Page tokens and Graph continuation URLs must not travel in browser history, analytics or cursors.
// Store only item keys and a bounded number of short-lived continuations on the connector.
class Positions {
  private entries = new Map<string, Position>();
  get(token: string, scope: string) {
    const p = this.entries.get(token);
    if (!p || p.until < Date.now() || p.scope !== scope) fail("BAD_PARAMS");
    return { ...p, ids: p.ids.slice(p.pos), pos: 0, seen: new Set(p.seen) };
  }
  keep(p: Position) {
    const token = randomBytes(12).toString("base64url");
    while (this.entries.size >= 32) this.entries.delete(this.entries.keys().next().value!);
    this.entries.set(token, p);
    return token;
  }
}

/** Task #508: what unread_summary counts of a conversation's 30-day summary: unread mail in the Inbox, not Junk or Deleted Items. */
const unreadHere = (c: ChatSummary) => c.unreadCount > 0 && inMailFolder(c, "inbox", []);

const scopeOf = (kind: string, p: List | Search) => {
  const { cursor, limit, ...rest } = p;
  return digest(kind, JSON.stringify(rest));
};
/**
 * Task #508: the files of the messages just read that show some: each file's ID, name, type, size, contentId and whether it is inline.
 * Never a file's bytes, an email's body or an attached item's. In this process's memory only, for FILES_KEPT_MS, the
 * FILES_KEPT_MESSAGES messages read last, and gone with the reader (a mailbox paused or removed has a new one or none).
 * A message not kept here has its files listed when one is opened, as before.
 */
class FilesKept {
  private entries = new Map<string, { files: GraphAttachment[]; until: number }>();
  keep(messageID: string, files: readonly GraphAttachment[]) {
    this.entries.delete(messageID);
    // What is past its two minutes goes now, not only when it is next asked for.
    const now = Date.now();
    for (const [key, kept] of this.entries) if (kept.until <= now) this.entries.delete(key);
    const kept = files.map((f): GraphAttachment => ({
      id: f.id, "@odata.type": f["@odata.type"], name: f.name, contentType: f.contentType, contentId: f.contentId,
      isInline: f.isInline, size: f.size, lastModifiedDateTime: f.lastModifiedDateTime,
    }));
    if (JSON.stringify(kept).length > FILES_KEPT_CHARS) return;
    this.entries.set(messageID, { files: kept, until: Date.now() + FILES_KEPT_MS });
    for (const key of this.entries.keys()) {
      if (this.entries.size <= FILES_KEPT_MESSAGES) break;
      this.entries.delete(key);
    }
  }
  get(messageID: string): GraphAttachment[] | undefined {
    const kept = this.entries.get(messageID);
    if (!kept || kept.until > Date.now()) return kept?.files;
    this.entries.delete(messageID);
    return undefined;
  }
  forget(messageID: string) { this.entries.delete(messageID); }
}

function position(scope: string, ids: string[], next?: string): Position {
  return { scope, ids, next, seen: new Set(ids), pos: 0, until: Date.now() + 15 * 60_000 };
}

export class OutlookReader {
  readonly sync: OutlookSync;
  private positions = new Positions();
  private filesKept = new FilesKept();
  private filesWay: { way: FilesWay; until: number } = { way: 0, until: 0 };
  private syncing?: Promise<void>;
  constructor(readonly account: OutlookAccount, onChange: (chatID: string, removed: boolean) => void,
    stageChange?: (chatID: string, liveDelta: boolean) => void) {
    this.sync = new OutlookSync(account.box, account.graph, account.db, onChange, stageChange);
  }
  get box() { return this.account.box; }
  get graph() { return this.account.graph; }
  kind = (id: string) => this.sync.kind(id);
  chatID = (m: GraphMessage) => outlookChatID(this.box.accountID, threadKey(this.box.accountID, m.conversationId || m.id));

  poll(active: boolean) {
    if (!this.syncing) this.syncing = this.sync.poll(active, this.account.signal)
      .finally(() => { this.syncing = undefined; });
    return this.syncing;
  }

  async ready(ctx: RequestContext) {
    this.account.check(ctx.signal);
    if (!this.sync.classified() && this.syncing) await this.syncing;
    if (!this.sync.classified()) await this.poll(true);
    if (!this.sync.classified()) fail("UPSTREAM_DOWN");
    this.account.check(ctx.signal);
  }

  summary(chatID: string) {
    const thread = this.sync.summaryThread(chatID);
    return thread.length ? summarize(this.box, thread, this.kind) : null;
  }

  // A list places a conversation (its folders, star and drafts) by every message held for it,
  // older ones a history page hydrated too: a recent conversation is still in Sent, or the
  // Inbox, through an older message there. They only add a place, never take one away: a recent
  // reply deleted in Outlook stays in Trash, as its preview is. Older mail in Junk or Deleted
  // Items places nothing, as Trash and Spam take a conversation out of Sent and All chats.
  // Counts, preview and activity stay the 30-day summary's.
  private placed(c: ChatSummary): ChatSummary {
    const thread = this.sync.thread(c.id).filter((m) => this.sync.inWindow(m) || !away(this.kind(m.parentFolderId ?? "")));
    const older = thread.filter((m) => !this.sync.inWindow(m)).length;
    // Nothing older that places, or nothing recent: the summary already covers every message.
    if (!older || older === thread.length) return c;
    const all = summarize(this.box, thread, this.kind);
    const labels = new Set([...(c.mailLabels ?? []), ...(all.mailLabels ?? [])]);
    return {
      ...c, ...(c.outlookOther || all.outlookOther ? { outlookOther: true as const } : {}),
      mailLabels: MAIL_LABELS.filter((l) => labels.has(l)), isArchived: !labels.has("INBOX"),
      isPinned: c.isPinned || all.isPinned, hasDraft: c.hasDraft || all.hasDraft, outlookCanMove: c.outlookCanMove || all.outlookCanMove,
    };
  }

  recent() {
    const grouped = new Map<string, GraphMessage[]>();
    for (const m of this.sync.messages()) {
      const id = this.chatID(m);
      const items = grouped.get(id) ?? [];
      items.push(m);
      grouped.set(id, items);
    }
    return [...grouped.values()].map((ms) => summarize(this.box, ms, this.kind))
      .sort((a, b) => activityMs(b) - activityMs(a) || a.id.localeCompare(b.id));
  }

  // `rank` orders the keys still to return by activity: a conversation a Graph page shows for
  // the first time may be newer than every local one.
  private async page<T>(pos: Position, limit: number, ctx: RequestContext, key: (m: GraphMessage) => string | null, item: (k: string) => MergeItem<T> | null, order: "receivedDateTime" | "sentDateTime" = "receivedDateTime", rank?: (k: string) => number): Promise<SourcePage<T>> {
    let items: MergeItem<T>[] = [], offsets: number[] = [0], skipped: string[] = [];
    let i = 0, pages = 0, horizon: number | undefined;
    // Task #508 (HAC-231): a page bigger than a caller's (the cloud's walk, list_chats pageLimit) asks Graph for more only while a
    // caller's page would (fewer than MAX_PAGE_LIMIT rows): the cloud waits only a few seconds for it. It still has every
    // conversation already here, up to its limit.
    const enough = Math.min(limit, MAX_PAGE_LIMIT);
    for (const id of pos.ids) pos.seen.add(id);
    for (;;) {
      // Build every row again after a Graph page: observing it can change a conversation already built.
      items = [], offsets = [0], skipped = [], i = 0;
      while (i < pos.ids.length && items.length < limit) {
        const id = pos.ids[i++]!;
        const got = item(id);
        if (got) { items.push(got); offsets.push(i); }
        else skipped.push(id);
      }
      if (items.length >= enough || !pos.next || pages++ >= 3) break;
      const result = await this.graph.get<GraphPage<GraphMessage>>(pos.next, ctx.signal);
      if (!Array.isArray(result?.value) || result["@odata.nextLink"] === pos.next) fail("UPSTREAM_DOWN");
      pos.next = result["@odata.nextLink"];
      for (const m of result.value) {
        if (!m?.id || !m.parentFolderId || m["@removed"]) continue;
        if (!this.sync.observe(m)) continue;
        const id = key(m);
        if (id && !pos.seen.has(id)) {
          pos.seen.add(id);
          pos.ids.push(id);
        }
        const stamp = Date.parse(m[order] ?? "");
        if (Number.isFinite(stamp)) horizon = stamp;
      }
      if (rank) {
        const at = new Map(pos.ids.map((id) => [id, rank(id)]));
        pos.ids.sort((a, b) => at.get(b)! - at.get(a)! || a.localeCompare(b));
      }
    }
    // A later Graph page may contain the first message that qualifies this conversation.
    for (const id of skipped) pos.seen.delete(id);
    this.account.check(ctx.signal);
    const hasMore = i < pos.ids.length || !!pos.next;
    const cursors = new Map<number, string>();
    return { items, hasMore, horizon, cursorAfter: (n) => {
      if (n >= items.length && !hasMore) return null;
      const offset = n >= items.length ? i : offsets[n]!;
      if (!cursors.has(offset)) cursors.set(offset, this.positions.keep({ ...pos, pos: offset }));
      return cursors.get(offset)!;
    } };
  }

  /** `walk`: the cloud's own page (list_chats pageLimit, sources.ts), never an owner's, triage's or agent's. */
  async list(p: List, cursor: string | null, limit: number, ctx: RequestContext, walk = false): Promise<SourcePage<ChatSummary>> {
    await this.ready(ctx);
    const folder = p.mailFolder && p.mailFolder in folderNames ? folderNames[p.mailFolder as keyof typeof folderNames] : undefined;
    if (p.outlookFolder || folder) this.sync.prioritize(p.outlookFolder ?? folder!);
    const custom = p.outlookFolder ? this.sync.folderID(p.outlookFolder) : undefined;
    if (p.outlookFolder && !custom) fail("NOT_FOUND");
    // Task #508: what the owner's list marks already read (skipReadUpTo) is left out here, and the marks are part of the scope
    // (as the merged list's: the same marks in any order are the same list).
    const skip = skipRead(p.skipReadUpTo);
    const keep = (c: ChatSummary) => {
      if (skip?.skips(c)) return false;
      if (p.inbox === "low-priority" || (p.inbox === "primary" && c.isArchived) || (p.inbox === "archive" && !c.isArchived)) return false;
      if (p.type && p.type !== "any" && c.type !== p.type) return false;
      if ((p.unreadOnly && !c.unreadCount) || (p.pinnedOnly && !c.isPinned)) return false;
      if (p.query && !p.query.toLowerCase().split(/\s+/).every((w) => c.title.toLowerCase().includes(w))) return false;
      if (custom) return this.sync.thread(c.id).some((m) => m.parentFolderId === custom);
      if (p.mailFolder) return inMailFolder(c, p.mailFolder, []);
      return !c.mailLabels?.some((l) => l === "TRASH" || l === "SPAM") && !!c.preview;
    };
    // Task #508 ("outlook-unread-list.v1"): the unread list (the primary inbox, unread only, no folder) in the cloud's walk
    // (`walk`: its pages, pageLimit) is the chats unread_summary counts (unreadHere), read from what is synced: no Graph page,
    // so it ends (hasMore false) where they do. Everyone else's unread list (the owner's Unread, triage, an agent's own
    // list_chats) goes on through the Inbox's history in Graph, as before. A cursor of one is never taken for the other (scope).
    const finite = walk && p.inbox === "primary" && p.unreadOnly === true && !p.outlookFolder && !p.mailFolder;
    const listed = (s: ChatSummary) => {
      const c = this.placed(s);
      return (!finite || unreadHere(s)) && keep(c) ? c : null;
    };
    const scope = scopeOf("list", { ...p, skipReadUpTo: undefined }) + (finite ? "\u0000synced" : "") + skipScope(skip);
    const dest = custom ?? folder ?? (p.inbox === "primary" ? "inbox" : undefined);
    const base = dest ? "/me/mailFolders/" + encodeURIComponent(dest) : "/me";
    const link = base + "/messages?$top=100&$orderby=receivedDateTime%20desc&$select=" + MESSAGE_FIELDS;
    const pos = cursor ? this.positions.get(cursor, scope) : position(scope, this.recent().filter((c) => listed(c)).map((c) => c.id), finite ? undefined : link);
    return this.page(pos, limit, ctx, this.chatID, (key) => {
      const s = this.summary(key);
      const c = s && listed(s);
      return c ? { key, time: activityMs(c), value: c } : null;
    }, "receivedDateTime", (key) => {
      const c = this.summary(key);
      return c ? activityMs(c) : -1;
    });
  }

  /** Task #508: without the chats the owner's list marks (`skipReadUpTo`) already read; the mailbox is read here, not asked. */
  async unread(limit: number, ctx: RequestContext, skipReadUpTo?: readonly ListReadMark[]) {
    await this.ready(ctx);
    const skip = skipRead(skipReadUpTo);
    const rows = this.recent().filter((c) => unreadHere(c) && !skip?.skips(c));
    return { items: rows.slice(0, limit).map((value) => ({ value, time: activityMs(value), key: value.id, urls: [] as string[] })), truncated: rows.length > limit };
  }

  async search(p: Search, cursor: string | null, limit: number, ctx: RequestContext, chats: Chats): Promise<SourcePage<MessageItem>> {
    await this.ready(ctx);
    const scope = scopeOf("search", p);
    const words = p.query.replace(/["\\\r\n]/g, " ").trim();
    if (!words) fail("BAD_PARAMS");
    const start = "/me/messages?$top=50&$select=" + MESSAGE_FIELDS + "&$search=" + encodeURIComponent('"' + words + '"');
    const pos = cursor ? this.positions.get(cursor, scope) : position(scope, [], start);
    return this.page(pos, limit, ctx, (m) => itemKey(this.box.accountID, m.id), (key) => {
      const m = this.sync.item(key);
      if (!m || m.isDraft) return null;
      const folder = this.kind(m.parentFolderId!);
      if (folder === "deleteditems" || folder === "junkemail" || folder === "drafts") return null;
      const value = mapMessage(this.box, m, folder);
      const time = Date.parse(value.timestamp);
      if ((p.chatIDs && !p.chatIDs.includes(value.chatID)) || (p.sender && (p.sender === "me") !== value.isSender) ||
          (p.dateAfter && time < Date.parse(p.dateAfter)) || (p.dateBefore && time >= Date.parse(p.dateBefore))) return null;
      const chat = this.summary(value.chatID);
      if (!chat) return null;
      chats.set(chat.id, { chat, urls: [] });
      return { value, time, key };
    }, "sentDateTime");
  }

  async conversation(chatID: string, signal?: AbortSignal) {
    const id = this.sync.conversationID(chatID);
    if (!id || outlookChatID(this.box.accountID, threadKey(this.box.accountID, id)) !== chatID) fail("NOT_FOUND");
    const messages = await conversationMessages(this.graph, id, signal, this.sync);
    if (!messages.length) fail("NOT_FOUND");
    return messages;
  }

  async message(chatID: string, messageID: string, signal?: AbortSignal) {
    const m = this.sync.item(messageID);
    if (!m || this.chatID(m) !== chatID || itemKey(this.box.accountID, m.id) !== messageID) fail("NOT_FOUND");
    // A message that changes while its body is in flight is read once more.
    for (let retry = false; ; retry = true) {
      // Task #508: the message and its files' metadata in one Graph call, where the mailbox's endpoint takes it.
      const remembered = () => Date.now() < this.filesWay.until ? this.filesWay.way : 0;
      const from = remembered();
      const { message: full, files, way } = await messageWithFiles<GraphMessage>(this.graph, path(m.id) + "?$select=" + fullFields, from, signal);
      // Only raised: an email asked before another one's read gave up a later way does not take the mailbox back to it.
      if (way > remembered()) this.filesWay = { way, until: Date.now() + FILES_WAY_MS };
      if (!full || full.id !== m.id || this.chatID(full) !== chatID || full.isDraft) fail("NOT_FOUND");
      // As before: a message shows files only when it says it has some, or its body names one (cid:).
      const shown = full.hasAttachments || /cid:/i.test(full.body?.content ?? "");
      const listed = files ?? (shown ? await listFiles(this.graph, m.id, signal) : undefined);
      if (shown) full.attachments = listed;
      else delete full.attachments;
      // Kept only where a file can be opened from: an email that shows files and has some.
      if (shown && listed?.length) this.filesKept.keep(messageID, listed);
      else this.filesKept.forget(messageID);
      if (this.sync.observe(full)) return full;
      const current = await this.sync.resolveObservation(full, signal);
      if (!current) fail("NOT_FOUND");
      if (full.changeKey && current.changeKey === full.changeKey && current.parentFolderId === full.parentFolderId && !current.isDraft)
        return full;
      if (retry || current.isDraft || this.chatID(current) !== chatID) fail("CONFLICT");
    }
  }

  async read(p: ActionParams<"read_chat">, ctx: RequestContext): Promise<ActionResult<"read_chat">> {
    await this.ready(ctx);
    const all = await this.conversation(p.chatID, ctx.signal);
    const chat = summarize(this.box, all, this.kind);
    const visible = visibleMessages(all, this.kind).sort(compareMessages);
    const boundary = (m: GraphMessage) => digest(p.chatID, m.id);
    const end = p.cursor ? visible.findIndex((m) => boundary(m) === p.cursor) : visible.length;
    if (end < 0) fail("BAD_PARAMS");
    // Read full bodies on demand. Bound simultaneous file/HTML work even for a long conversation: READ_AT_ONCE messages
    // in flight, the next one starting as one ends. Nothing more starts once one has failed.
    const slice = visible.slice(Math.max(0, end - Math.min(20, p.limit ?? READ_CHAT_DEFAULT_LIMIT)), end);
    const items = new Array<MessageItem>(slice.length);
    let next = 0, failed = false;
    const worker = async () => {
      while (!failed && next < slice.length) {
        const i = next++, m = slice[i]!;
        try {
          const key = itemKey(this.box.accountID, m.id);
          const full = await this.message(p.chatID, key, ctx.signal);
          // A file Hachi sent shows its own length. Graph lists the stored item's, a few hundred bytes more.
          const known = full.attachments?.length ? knownLengths(this.account.db, key) : [];
          items[i] = mapMessage(this.box, full, this.kind(full.parentFolderId!), known);
        } catch (e) {
          failed = true;
          throw e;
        }
      }
    };
    await Promise.all(Array.from({ length: Math.min(READ_AT_ONCE, slice.length) }, worker));
    const build = (n: number) => ({
      chat, items: items.slice(items.length - n), hasMore: end > n, nextCursor: end > n && n ? boundary(visible[end - n]!) : null,
    });
    const n = fitToFrame(items.length, build);
    if (!n && items.length) fail("TOO_LARGE");
    this.account.check(ctx.signal);
    return build(n);
  }

  async html(chatID: string, messageID: string, ctx: RequestContext) {
    const m = await this.message(chatID, messageID, ctx.signal);
    const html = await htmlBody(m, (a) => readFile(this.graph, m.id, a, ctx.signal));
    return html ?? fail("NOT_FOUND");
  }

  async attachment(messageID: string, attachment: string, ctx: RequestContext) {
    const m = this.sync.item(messageID);
    if (!m || m.isDraft || itemKey(this.box.accountID, m.id) !== messageID) fail("NOT_FOUND");
    const asked = (a: GraphAttachment) => attachmentKey(this.box.accountID, m.id, a.id) === attachment;
    const file = async (f: GraphAttachment) =>
      ({ bytes: await readFile(this.graph, m.id, f, ctx.signal), fileName: sanitizeFileName(f.name), mimeType: cleanMimeType(f.contentType) });
    // Task #508: a read listed this message's files a moment ago (FilesKept): straight to the bytes. Where Graph no
    // longer has the file by that ID (404), and when nothing is kept, the files are listed first, as before.
    const kept = this.filesKept.get(messageID)?.find(asked);
    if (kept) {
      try {
        return await file(kept);
      } catch (e) {
        if (!(e instanceof GraphError) || e.status !== 404) throw e;
        this.filesKept.forget(messageID);
      }
    }
    const f = (await listFiles(this.graph, m.id, ctx.signal)).find(asked);
    if (!f) fail("NOT_FOUND");
    return file(f);
  }

  recipients(query: string, limit: number) {
    const people = new Map<string, MailRecipient & { score: number }>();
    const self = new Set([this.box.email, ...this.box.aliases]);
    for (const m of this.sync.messages()) {
      if (m.isDraft || ["junkemail", "deleteditems"].includes(this.kind(m.parentFolderId!))) continue;
      for (const person of [m.from, ...(m.toRecipients ?? []), ...(m.ccRecipients ?? [])]) {
        const address = person?.emailAddress?.address?.toLowerCase();
        const name = sanitizeLine(person?.emailAddress?.name ?? "", 200);
        if (!is(emailRecipient, address) || self.has(address) || !recipientMatches({ name, address }, query)) continue;
        const score = (people.get(address)?.score ?? 0) + 1;
        people.set(address, { address, ...(name ? { name } : {}), score, source: "mail" });
      }
    }
    return [...people.values()].sort((a, b) => b.score - a.score).slice(0, limit);
  }
}
