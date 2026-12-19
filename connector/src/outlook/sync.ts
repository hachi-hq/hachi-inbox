// Graph's mailFolders delta is mailbox-wide. Message cursors are independent per
// folder. Never reconstruct a link or treat a folder tombstone as a hard delete.
import { outlookChatID, sanitizeLine, SYNC_WINDOW_DAYS, type ActionResult } from "@j-inbox/protocol";
import { fail, type GraphClient } from "./graph.ts";
import type { MailboxStore } from "./store.ts";
import {
  folderKey, itemKey, MESSAGE_FIELDS, threadKey,
  type FolderKind, type GraphFolder, type GraphMessage, type GraphPage, type Mailbox,
} from "./types.ts";

const WELL_KNOWN = ["inbox", "sentitems", "drafts", "archive", "deleteditems", "junkemail", "outbox"] as const;
/** outlook_folders' `under`: the well-known folders that are no move destination themselves, as mail folders. */
const UNDER: Partial<Record<FolderKind, "inbox" | "sent" | "drafts" | "spam" | "trash">> = {
  inbox: "inbox", sentitems: "sent", drafts: "drafts", junkemail: "spam", deleteditems: "trash",
};
const FOLDER_FIELDS = "id,displayName,parentFolderId,childFolderCount,isHidden";
const HEADS = [
  ["inbox", "receivedDateTime"], ["sentitems", "sentDateTime"], ["drafts", "lastModifiedDateTime"],
] as const;
const fields = MESSAGE_FIELDS.split(",") as (keyof GraphMessage)[];
const DAY = 86_400_000;
const HYDRATION_MS = 15 * 60_000;
const PAGE = 100;
type Cursor = { url: string; baseline?: string };
type Directory = Cursor & { done: boolean };
type Folder = GraphFolder & { seen?: string; lastPoll?: number };
type Alias = { id?: string; retry?: number };
type Members = { folder: string; table: string };
type Version = Pick<GraphMessage, "parentFolderId" | "lastModifiedDateTime" | "changeKey" | "@odata.etag">;
type Lookup = { key: string; id: string; token?: string; tried?: number; restore?: Version };
type Gone = true | Version;
function version(m: GraphMessage): Version {
  const { parentFolderId, lastModifiedDateTime, changeKey } = m;
  return { parentFolderId, lastModifiedDateTime, changeKey, "@odata.etag": m["@odata.etag"] };
}
function sameVersion(a: Version, b: Version) {
  return a.changeKey && b.changeKey ? a.changeKey === b.changeKey : !!a["@odata.etag"] && a["@odata.etag"] === b["@odata.etag"];
}

const status = (e: unknown) => (e as { status?: number } | null)?.status;
const folderPath = (id: string) => "/me/mailFolders/" + encodeURIComponent(id);
const stamp = (m: Version) => Date.parse(m.lastModifiedDateTime ?? "");
const activity = (m: GraphMessage) => Date.parse((m.isDraft && m.lastModifiedDateTime) || m.receivedDateTime || m.sentDateTime || m.createdDateTime || "");
const recent = (m: GraphMessage) => !(activity(m) < Date.now() - DAY * SYNC_WINDOW_DAYS);
function metadata(m: GraphMessage): GraphMessage {
  const data = Object.fromEntries(fields.filter((k) => m[k] !== undefined).map((k) => [k, m[k]])) as GraphMessage;
  if (data.isDraft) delete data.bodyPreview;
  return data;
}
function indexEntry(m: GraphMessage): GraphMessage {
  const { id, conversationId, parentFolderId, changeKey, lastModifiedDateTime, receivedDateTime } = m;
  return { id, conversationId, parentFolderId, changeKey, lastModifiedDateTime, receivedDateTime };
}
function requireID(id: unknown): asserts id is string {
  if (!id || typeof id !== "string" || id === "." || id === "..") throw new Error("Invalid Graph ID");
}
function checkPage<T extends { id: string }>(page: GraphPage<T>, delta: boolean) {
  const next = page["@odata.nextLink"], end = page["@odata.deltaLink"];
  if (!Array.isArray(page.value) || (delta ? (next != null) === (end != null) : end != null))
    throw new Error("Invalid Graph page");
  if (next != null || delta) requireID(next ?? end);
  for (const entry of page.value) requireID(entry.id);
}

export class OutlookSync {
  private preferred?: string;

  constructor(
    private readonly box: Mailbox,
    private readonly graph: Pick<GraphClient, "get">,
    private readonly db: MailboxStore,
    private readonly onChange: (chatID: string, removed: boolean) => void,
    private readonly stageChange?: (chatID: string, liveDelta: boolean) => void,
  ) {}

  kind(folderID: string): FolderKind {
    return this.db.get<FolderKind>("kinds", folderID) ?? "custom";
  }

  classified(): boolean {
    return WELL_KNOWN.every((kind) => {
      const alias = this.db.get<Alias>("aliases", kind);
      return alias?.id ? this.kind(alias.id) === kind : (kind === "archive" || kind === "outbox") && !!alias?.retry;
    });
  }

  folderID(kindOrKey: string): string | undefined {
    if (!/^[a-f0-9]{32}$/.test(kindOrKey)) return this.db.get<Alias>("aliases", kindOrKey)?.id;
    if (!this.classified()) return;
    const folder = this.db.get<Folder>("folders", kindOrKey);
    return folder && ["custom", "archive"].includes(this.kind(folder.id)) ? folder.id : undefined;
  }

  prioritize(wireFolderKeyOrKind: string): void {
    this.preferred = wireFolderKeyOrKind;
  }

  folders(): ActionResult<"outlook_folders"> {
    if (!this.classified()) return { items: [] };
    const visible = this.db.values<Folder>("folders").filter((f) =>
      f.displayName && ["archive", "custom"].includes(this.kind(f.id))).slice(0, 2000);
    const keys = new Map(visible.map((f) => [f.id, folderKey(this.box.accountID, f.id)]));
    return { items: visible.map((f) => {
      const parent = keys.get(f.parentFolderId ?? "");
      // A folder in Inbox, Deleted Items and the like says which, or it reads as a top-level folder of its name.
      const under = parent ? undefined : UNDER[this.db.get<FolderKind>("kinds", f.parentFolderId ?? "") ?? "custom"];
      return { id: keys.get(f.id)!, name: f.displayName!, parent, ...(under ? { under } : {}) };
    }) };
  }

  messages(): GraphMessage[] {
    return this.db.values<GraphMessage>("recent").filter(recent);
  }

  /** In the SYNC_WINDOW_DAYS that summaries cover and new mail is announced from. */
  inWindow(m: GraphMessage): boolean {
    return recent(m);
  }

  private chat(m: GraphMessage) {
    return outlookChatID(this.box.accountID, threadKey(this.box.accountID, m.conversationId || m.id));
  }

  threadKeys(chatID: string) {
    return this.db.values<string>("thread:" + chatID);
  }

  thread(chatID: string, exclude?: Set<string>): GraphMessage[] {
    const keys = this.threadKeys(chatID);
    return (exclude ? keys.filter((key) => !exclude.has(key)) : keys).map((key) => this.item(key)!).filter(Boolean);
  }

  // Summaries cover SYNC_WINDOW_DAYS, as messages() does. A history read hydrates older
  // messages for a few minutes: they summarize only a conversation with nothing recent.
  summaryThread(chatID: string): GraphMessage[] {
    const thread = this.thread(chatID);
    const current = thread.filter(recent);
    return current.length ? current : thread;
  }

  conversationID(chatID: string): string | undefined {
    return this.db.values<string>("conversation:" + chatID, 1)[0];
  }

  item(messageID: string): GraphMessage | undefined {
    return this.db.get<GraphMessage>("recent", messageID) ?? this.db.get<GraphMessage>("older", messageID) ?? undefined;
  }

  // `live`: current mail, as opposed to a baseline or a local write. The stage decides what is new.
  private commit<T>(write: (changed: Set<string>) => T, live = false): T {
    const changed = new Set<string>();
    const result = this.db.transaction(() => {
      const value = write(changed);
      if (this.stageChange) for (const id of changed) this.stageChange(id, live);
      return value;
    });
    for (const id of changed) this.onChange(id, !this.db.values("thread:" + id, 1).length);
    return result;
  }

  // List, search and conversation responses may predate a local mutation. One may also be the
  // first to see new mail, and the delta that follows then finds nothing new: it announces it.
  observe(m: GraphMessage): boolean {
    requireID(m.id);
    return this.commit((changed) => this.apply(m, undefined, changed), true);
  }

  // A user opening or filing a conversation need not wait for the poller's
  // two-lookup budget. Only an outstanding lookup permits replacing a snapshot.
  async resolveObservation(m: GraphMessage, signal?: AbortSignal) {
    const key = itemKey(this.box.accountID, m.id);
    const old = this.item(key);
    // A poll or another action stored a newer copy while this snapshot was in flight: read it again.
    if (old && stamp(m) < stamp(old) && !this.db.get("lookup", key)) this.queueLookup(key, m.id);
    const lookup = this.db.get<Lookup>("lookup", key);
    if (!lookup || lookup.id !== m.id) fail("CONFLICT");
    const current = await this.reconcile(lookup, signal, m);
    if (current === undefined) fail("CONFLICT");
    return current;
  }

  upsert(m: GraphMessage) {
    requireID(m.id);
    this.commit((changed) => this.save(m, changed, "direct"));
  }

  /** `deleted`: Hachi deleted the message itself. A read that began before that, or a replica behind it, cannot put it back. */
  remove(messageID: string, deleted?: GraphMessage) {
    this.commit((changed) => this.drop(messageID, changed, deleted));
  }

  // A conversation's complete listing (conversationMessages) leaves out what Graph no longer has. A message still kept for
  // it that no delta reported gone (deleted before a poll saw it, or put back by a stale read) is read again on the next poll.
  unlisted(conversationId: string, listed: ReadonlySet<string>) {
    const chat = outlookChatID(this.box.accountID, threadKey(this.box.accountID, conversationId));
    this.db.transaction(() => {
      for (const key of this.threadKeys(chat)) {
        const m = this.item(key);
        if (m && !listed.has(m.id) && !this.db.get("lookup", key)) this.queueLookup(key, m.id);
      }
    });
  }

  private drop(key: string, changed: Set<string>, deleted?: GraphMessage) {
    const old = this.item(key);
    this.db.delete("lookup", key);
    this.db.delete("draft", key);
    this.db.delete("hydrated", key);
    // A poll can confirm deletion before the DELETE response, or another 404 can arrive after it.
    if (deleted) {
      this.db.put("gone", key, version(deleted));
    } else if (!this.db.get("gone", key)) this.db.put("gone", key, true);
    if (!old) return;
    this.db.delete("recent", key);
    this.db.delete("older", key);
    this.db.delete("thread:" + this.chat(old), key);
    this.db.delete("conversation:" + this.chat(old), key);
    if (old.parentFolderId) this.db.delete(this.members(old.parentFolderId), key);
    changed.add(this.chat(old));
  }

  private save(m: GraphMessage, changed: Set<string>, source: "direct" | "lookup" | "folder" | "observation") {
    const hydrate = source !== "folder";
    const key = itemKey(this.box.accountID, m.id);
    const old = this.item(key);
    if (old && stamp(m) < stamp(old)) return;
    if (source === "direct" || source === "lookup") {
      if (this.submittedDraft(m, key) || this.deletedVersion(m, key)) return;
      if (source === "direct") {
        const gone = this.db.get<Gone>("gone", key);
        const lookup = this.db.get<Lookup>("lookup", key);
        if (lookup?.restore) return;
        // A direct read may have started before discard. Different opaque keys cannot tell us which came first.
        if (gone && gone !== true && !(stamp(m) > stamp(gone))) {
          if (!lookup) this.queueLookup(key, m.id);
          return;
        }
      }
      this.db.delete("gone", key);
      this.db.delete("lookup", key);
    }
    if (m.isDraft === false || (old?.parentFolderId && old.parentFolderId !== m.parentFolderId &&
        this.kind(old.parentFolderId) === "drafts")) this.db.delete("draft", key);
    if (m.parentFolderId) this.db.put(this.members(m.parentFolderId), key, key);
    const inWindow = recent(m);
    const id = this.chat(m);
    if (!inWindow && hydrate) {
      const until = Math.ceil((Date.now() + HYDRATION_MS) / 60_000);
      this.db.put("hydrated", key, until);
      this.db.put("minutes", String(until), until);
      this.db.put("minute:" + until, key, key);
    }
    const hydrated = inWindow || hydrate || this.db.get("hydrated", key) !== null;
    const data = hydrated ? metadata(m) : indexEntry(m);
    if (old && JSON.stringify(old) === JSON.stringify(data) && (!hydrate || this.db.get("thread:" + id, key))) return;
    if (old && this.chat(old) !== id) {
      this.db.delete("thread:" + this.chat(old), key);
      this.db.delete("conversation:" + this.chat(old), key);
      changed.add(this.chat(old));
    }
    if (old?.parentFolderId && old.parentFolderId !== m.parentFolderId)
      this.db.delete(this.members(old.parentFolderId), key);
    this.db.put("conversation:" + id, key, m.conversationId || m.id);
    if (hydrated) this.db.put("thread:" + id, key, key);
    else if (old) this.db.delete("thread:" + id, key);
    this.db.delete(inWindow ? "older" : "recent", key);
    this.db.put(inWindow ? "recent" : "older", key, data);
    if (hydrated) changed.add(id);
    if (inWindow && Number.isFinite(activity(m))) {
      const day = String(Math.floor(activity(m) / DAY));
      this.db.put("days", day, day);
      this.db.put("day:" + day, key, key);
    }
  }

  // Age the recent view in small batches, retaining enough to resolve an older thread.
  // A conversation losing a message is a change: its summary, or its very presence, moves.
  private expire(changed: Set<string>) {
    const oldest = this.db.values<number>("minutes").sort((a, b) => a - b)[0];
    if (oldest !== undefined && oldest <= Date.now() / 60_000) {
      const batch = this.db.values<string>("minute:" + oldest, PAGE);
      for (const key of batch) {
        if (this.db.get<number>("hydrated", key) === oldest) {
          this.db.delete("hydrated", key);
          const m = this.db.get<GraphMessage>("older", key);
          if (m) {
            this.db.put("older", key, indexEntry(m));
            this.db.delete("thread:" + this.chat(m), key);
            changed.add(this.chat(m));
          }
        }
        this.db.delete("minute:" + oldest, key);
      }
      if (batch.length < PAGE) this.db.delete("minutes", String(oldest));
    }
    const day = this.db.values<string>("days").sort((a, b) => Number(a) - Number(b))[0];
    if (day == null || Number(day) + 1 > Date.now() / DAY - SYNC_WINDOW_DAYS) return;
    const keys = this.db.values<string>("day:" + day, PAGE);
    for (const key of keys) {
      const m = this.db.get<GraphMessage>("recent", key);
      if (m && !recent(m)) {
        this.db.put("older", key, indexEntry(m));
        this.db.delete("recent", key);
        this.db.delete("thread:" + this.chat(m), key);
        changed.add(this.chat(m));
      }
      this.db.delete("day:" + day, key);
    }
    if (keys.length < PAGE) this.db.delete("days", day);
  }

  // A reset swaps the membership index, leaving the visible data alone. Sweep
  // missing IDs only once the replacement baseline has reached its deltaLink.
  private members(folder: string) {
    return this.db.get<string>("members", folder) ?? "members:" + folderKey(this.box.accountID, folder);
  }

  private reset(folder: string) {
    const table = this.members(folder);
    this.db.put("sweeps", table, { table, folder });
    this.db.put("members", folder, "members:" + crypto.randomUUID());
    this.db.delete("cursors", folder);
  }

  private sweep() {
    for (const { table, folder } of this.db.values<Members>("sweeps")) {
      const cursor = this.db.get<Cursor>("cursors", folder);
      if ((!cursor || cursor.baseline) && this.db.get("folders", folderKey(this.box.accountID, folder))) continue;
      const keys = this.db.values<string>(table, PAGE);
      for (const key of keys) {
        const m = this.item(key);
        if (m?.parentFolderId === folder && !this.db.get(this.members(folder), key))
          this.queueLookup(key, m.id);
        this.db.delete(table, key);
      }
      if (keys.length < PAGE) this.db.delete("sweeps", table);
      break;
    }
  }

  private async get<T>(url: string, signal?: AbortSignal) {
    signal?.throwIfAborted();
    const answer = await this.graph.get<T>(url, signal);
    signal?.throwIfAborted();
    return answer;
  }

  private queueLookup(key: string, id: string, restore?: Version) {
    this.db.put("lookup", key, { key, id, token: crypto.randomUUID(), restore });
  }

  private submittedDraft(m: GraphMessage, key: string) {
    return !!this.db.get("submitting", key) && (m.isDraft !== false || this.kind(m.parentFolderId!) === "drafts");
  }

  // The version Hachi deleted (remove's `deleted`), where it was: a copy read before the delete, or from a replica behind it.
  // A message restored or changed since is somewhere else, or newer.
  private deletedVersion(m: GraphMessage, key: string) {
    const gone = this.db.get<Gone>("gone", key);
    if (!gone || gone === true || m.parentFolderId !== gone.parentFolderId) return false;
    return stamp(m) < stamp(gone) || sameVersion(m, gone);
  }

  private async reconcile({ id, key, token }: Lookup, signal?: AbortSignal, snapshot?: GraphMessage) {
    let current: GraphMessage | undefined;
    try {
      current = await this.get<GraphMessage>("/me/messages/" + encodeURIComponent(id) + "?$select=" + MESSAGE_FIELDS, signal);
      if (current?.id !== id || current["@removed"] || (snapshot && current.conversationId !== snapshot.conversationId))
        fail("UPSTREAM_DOWN");
      requireID(current.parentFolderId);
    } catch (e) {
      signal?.throwIfAborted();
      if (status(e) !== 404) throw e;
    }
    // A later deletion can queue another lookup for the very same immutable ID.
    const pending = this.db.get<Lookup>("lookup", key);
    if (!pending) {
      // A poll may already have committed the same immutable-ID answer.
      if (snapshot && current && JSON.stringify(this.item(key)) === JSON.stringify(metadata(current))) return current;
      return;
    }
    if (pending.token !== token) return;
    // A folder delta already saw a restoration. A stale replica (even a 404) cannot invalidate it.
    // The restoring folder's own later removal cancels this requirement in apply().
    const restore = pending.restore;
    if (restore && (!current || !(stamp(current) > stamp(restore)) &&
        (current.parentFolderId !== restore.parentFolderId || !sameVersion(current, restore)))) {
      this.db.put("lookup", key, { ...pending, tried: Date.now() });
      return null;
    }
    if (!current) {
      this.remove(key);
      return null;
    }
    // Graph may acknowledge send before the draft has become a Sent copy, or show a draft Hachi deleted a moment ago.
    if (this.submittedDraft(current, key) || this.deletedVersion(current, key)) {
      this.db.delete("lookup", key);
      return null;
    }
    const old = this.item(key);
    if ((old && stamp(current) < stamp(old)) || (snapshot && stamp(current) < stamp(snapshot))) return;
    const confirmed = current;
    this.commit((changed) => this.save(confirmed, changed, "lookup"));
    return current;
  }

  private apply(m: GraphMessage, folder: string | undefined, changed: Set<string>): boolean {
    const key = itemKey(this.box.accountID, m.id);
    const old = this.item(key);
    if (m["@removed"]) {
      if (!old) {
        // Keep the version Hachi's own delete recorded: the delta reports that delete too.
        if (!this.db.get("gone", key)) this.db.put("gone", key, true);
        const pending = this.db.get<Lookup>("lookup", key);
        if (pending && (!pending.restore || pending.restore.parentFolderId === folder)) this.queueLookup(key, m.id);
      } else if (!folder || old.parentFolderId === folder) this.queueLookup(key, m.id);
      return false;
    }
    if (old && stamp(m) < stamp(old)) return false;
    // A newer copy from the delta of the folder the message is now in answers a pending
    // immutable-ID read as well as that read would: a bulk move resolves in one page.
    const pending = this.db.get<Lookup>("lookup", key);
    if (pending && !(folder && m.parentFolderId === folder && (!old || stamp(m) > stamp(old)))) return false;
    // changeKey is opaque. Equal timestamps, partial deltas and reappearance
    // after a confirmed deletion need a fresh immutable-ID read.
    const conflict = old && !(stamp(m) > stamp(old)) && (m.changeKey !== old.changeKey ||
      old.parentFolderId !== m.parentFolderId || old.conversationId !== m.conversationId ||
      (this.db.get("thread:" + this.chat(old), key) && JSON.stringify(old) !== JSON.stringify(metadata(m))));
    const gone = this.db.get<Gone>("gone", key);
    if (gone || !m.parentFolderId || (folder && m.parentFolderId !== folder) || conflict || this.submittedDraft(m, key)) {
      if (folder && m.parentFolderId === folder && (m.changeKey || m["@odata.etag"]) &&
          gone && gone !== true && !this.deletedVersion(m, key) &&
          (!pending?.restore || !(stamp(m) < stamp(pending.restore)))) this.queueLookup(key, m.id, version(m));
      else if (!pending) this.queueLookup(key, m.id);
      return false;
    }
    this.db.delete("lookup", key);
    this.save(m, changed, folder ? "folder" : "observation");
    return true;
  }

  private async syncFolder(f: Folder, tick: number, signal?: AbortSignal) {
    const cursor = this.db.get<Cursor>("cursors", f.id);
    const url = cursor?.url ?? folderPath(f.id) + "/messages/delta?$select=" + MESSAGE_FIELDS + "&$orderby=receivedDateTime%20desc&$top=" + PAGE;
    let page: GraphPage<GraphMessage>;
    try {
      page = await this.get<GraphPage<GraphMessage>>(url, signal);
    } catch (e) {
      signal?.throwIfAborted();
      if (cursor && status(e) === 410) return this.db.transaction(() => this.reset(f.id));
      if (status(e) === 404) return this.db.transaction(() => {
        if (cursor) this.reset(f.id);
        else this.forgetFolder(f.id);
        this.db.clear("children");
        this.db.delete("directory", "root");
      });
      throw e;
    }
    checkPage(page, true);
    this.commit((changed) => {
      for (const m of page.value) this.apply(m, f.id, changed);
      this.db.put("folders", folderKey(this.box.accountID, f.id), { ...f, lastPoll: tick });
      this.db.put("cursors", f.id, {
        url: page["@odata.nextLink"] ?? page["@odata.deltaLink"],
        baseline: page["@odata.nextLink"] && (cursor ? cursor.baseline : "initial"),
      });
    }, !!cursor && !cursor.baseline);
  }

  // A long initial delta describes one snapshot. Sample the newest page
  // separately, never replacing the continuation or inferring a deletion.
  private async refreshHead(id: string, order: string, signal?: AbortSignal) {
    const url = folderPath(id) + "/messages?$top=25&$orderby=" + order + "%20desc&$select=" + MESSAGE_FIELDS;
    let page: GraphPage<GraphMessage>;
    try {
      page = await this.get<GraphPage<GraphMessage>>(url, signal);
    } catch (e) {
      signal?.throwIfAborted();
      if (status(e) === 404) return; // Let the ordinary delta drive folder rediscovery.
      throw e;
    }
    checkPage(page, false);
    this.commit((changed) => {
      for (const m of page.value) this.apply(m, id, changed);
    }, true);
  }

  private forgetFolder(id: string) {
    const kind = this.kind(id);
    if (kind !== "custom") this.db.delete("aliases", kind);
    this.db.delete("kinds", id);
    this.db.delete("folders", folderKey(this.box.accountID, id));
    this.db.delete("children", id);
    this.reset(id);
  }

  private putFolder(f: GraphFolder, seen?: string, discoverChildren = true) {
    const key = folderKey(this.box.accountID, f.id);
    const prev = this.db.get<Folder>("folders", key);
    if (f["@removed"] || f.isHidden || (f as { "@odata.type"?: string })["@odata.type"] === "#microsoft.graph.mailSearchFolder") {
      if (prev) this.forgetFolder(f.id);
      return;
    }
    const { id, parentFolderId, childFolderCount } = f;
    const displayName = typeof f.displayName === "string" ? sanitizeLine(f.displayName, 256) : undefined;
    if (!displayName && !prev?.displayName) throw new Error("Missing Graph folder name");
    const folder: Folder = { ...prev, id, displayName: displayName || prev?.displayName,
      parentFolderId: parentFolderId ?? prev?.parentFolderId,
      childFolderCount: childFolderCount ?? prev?.childFolderCount, seen: seen ?? prev?.seen };
    this.db.put("folders", key, folder);
    if (discoverChildren && childFolderCount && ((seen && prev?.seen !== seen) || prev?.childFolderCount !== childFolderCount))
      this.db.put("children", id, { id, url: folderPath(id) + "/childFolders?$select=" + FOLDER_FIELDS });
  }

  private async resolve(kind: FolderKind, signal?: AbortSignal) {
    try {
      const folder = await this.get<GraphFolder>(folderPath(kind) + "?$select=" + FOLDER_FIELDS, signal);
      requireID(folder.id);
      this.db.transaction(() => {
        this.db.put("aliases", kind, { id: folder.id });
        this.db.put("kinds", folder.id, kind);
        this.putFolder(folder, undefined, false);
      });
    } catch (e) {
      signal?.throwIfAborted();
      if (status(e) !== 404) throw e;
      this.db.put("aliases", kind, { retry: Date.now() + 3600_000 });
    }
  }

  private async directory(signal?: AbortSignal) {
    const cursor = this.db.get<Directory>("directory", "root");
    const child = cursor?.done ? this.db.values<{ id: string; url: string }>("children", 1)[0] : undefined;
    const url = child?.url ?? cursor?.url ?? "/me/mailFolders/delta?$select=" + FOLDER_FIELDS;
    let page: GraphPage<GraphFolder>;
    try {
      page = await this.get<GraphPage<GraphFolder>>(url, signal);
    } catch (e) {
      signal?.throwIfAborted();
      if (status(e) === 410 && cursor) {
        return this.db.transaction(() => {
          this.db.clear("children");
          this.db.delete("directory", "root");
        });
      }
      if (!child || status(e) !== 404) throw e;
      page = { value: [] };
    }
    checkPage(page, !child);
    this.db.transaction(() => {
      const seen = cursor ? cursor.baseline : crypto.randomUUID();
      const next = page["@odata.nextLink"];
      for (const f of page.value) this.putFolder(f, seen);
      if (child) {
        if (next) this.db.put("children", child.id, { id: child.id, url: next });
        else this.db.delete("children", child.id);
      }
      const root: Directory = child ? cursor! : { url: next ?? page["@odata.deltaLink"]!, done: !next, baseline: seen };
      // A parent can be rediscovered several pages before its deepest descendant.
      if (seen && root.done && !this.db.values("children", 1).length) {
        for (const f of this.db.values<Folder>("folders")) {
          if (f.seen !== seen && this.kind(f.id) === "custom") this.forgetFolder(f.id);
        }
        delete root.baseline;
      }
      this.db.put("directory", "root", root);
    });
  }

  async poll(active: boolean, signal?: AbortSignal): Promise<void> {
    signal?.throwIfAborted();
    const tick = (this.db.get<number>("directory", "tick") ?? 0) + 1;
    this.commit((changed) => {
      this.db.put("directory", "tick", tick);
      this.expire(changed);
    });
    let budget = active ? 12 : 6;
    // A folder or message that keeps failing must not stall the rest of the mailbox: it goes
    // last next time, and the poll still fails. Authorization, throttling, storage and
    // malformed answers stop the poll at once.
    const failures: unknown[] = [];
    const step = async (work: () => Promise<unknown>, failed?: () => void) => {
      try {
        await work();
      } catch (e) {
        signal?.throwIfAborted();
        const code = status(e);
        if (code === undefined || [401, 429, 503, 504].includes(code)) throw e;
        failures.push(e);
        failed?.();
      }
    };
    const heads = HEADS.flatMap(([kind, order]) => {
      const id = this.folderID(kind);
      return id && this.db.get<Cursor>("cursors", id)?.baseline ? [{ id, order }] : [];
    });
    const resolve = async (kind: FolderKind) => {
      const alias = this.db.get<Alias>("aliases", kind);
      if (alias?.id || (alias?.retry ?? 0) > Date.now()) return;
      budget--;
      await step(() => this.resolve(kind, signal));
    };
    for (const kind of WELL_KNOWN.slice(0, 2)) {
      await resolve(kind);
      const id = this.folderID(kind);
      const f = id && this.db.get<Folder>("folders", folderKey(this.box.accountID, id));
      if (f) {
        budget--;
        await step(() => this.syncFolder(f, tick, signal));
      }
    }
    budget--;
    await step(() => this.directory(signal));
    for (const kind of WELL_KNOWN.slice(2)) {
      if (!budget) break;
      await resolve(kind);
    }
    // Idle refresh rotates, leaving a slot for a pending move and one for
    // background folders even if all three important folders are backfilling.
    if (heads.length) {
      const recent = active ? heads : [heads[tick % heads.length]!];
      for (const { id, order } of recent) {
        if (budget <= 1 || !this.db.get<Cursor>("cursors", id)?.baseline) continue;
        budget--;
        await step(() => this.refreshHead(id, order, signal));
      }
    }
    this.db.transaction(() => this.sweep());
    const lookups = this.db.values<Lookup>("lookup", PAGE).sort((a, b) => (a.tried ?? 0) - (b.tried ?? 0));
    // A message found in another folder is usually one of many moved together: that folder's
    // delta goes next and answers the rest of the lookups.
    const moved = new Set<string>();
    for (const job of lookups.slice(0, Math.max(0, Math.min(2, budget - 1)))) {
      budget--;
      const from = this.item(job.key)?.parentFolderId;
      await step(() => this.reconcile(job, signal), () => {
        const pending = this.db.get<Lookup>("lookup", job.key);
        if (pending?.token === job.token) this.db.put("lookup", job.key, { ...pending, tried: Date.now() });
      });
      const to = this.item(job.key)?.parentFolderId;
      if (to && to !== from) moved.add(to);
    }
    if (this.classified()) {
      // A rotating oldest-first tail prevents a large archive or frequent Inbox
      // writes from starving folders populated by rules.
      const ids = WELL_KNOWN.map((kind) => this.folderID(kind));
      const preferred = active && this.preferred ? this.folderID(this.preferred) : undefined;
      const others = this.db.values<Folder>("folders").filter((f) => f.id !== ids[0] && f.id !== ids[1] && this.kind(f.id) !== "outbox");
      const rank = (f: Folder) => ids.includes(f.id) ? ids.indexOf(f.id) : ids.length;
      others.sort((a, b) => Number(b.id === preferred) - Number(a.id === preferred) ||
        Number(moved.has(b.id)) - Number(moved.has(a.id)) ||
        (a.lastPoll ?? 0) - (b.lastPoll ?? 0) || rank(a) - rank(b));
      for (const f of others.slice(0, budget)) {
        await step(() => this.syncFolder(f, tick, signal), () => {
          const key = folderKey(this.box.accountID, f.id);
          const current = this.db.get<Folder>("folders", key);
          if (current) this.db.put("folders", key, { ...current, lastPoll: tick });
        });
        if (f.id === preferred && this.preferred && this.folderID(this.preferred) === f.id) this.preferred = undefined;
      }
    }
    if (failures.length) throw failures[0];
  }
}
