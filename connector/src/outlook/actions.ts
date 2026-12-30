import { isDeepStrictEqual } from "node:util";
import { parseOutlookChatID, type ActionParams, type ActionResult, type MailLabelOp } from "@j-inbox/protocol";
import { fail, GraphError, type GraphClient } from "./graph.ts";
import { compareMessages, summarize, visibleMessages } from "./map.ts";
import type { MailboxStore } from "./store.ts";
import type { OutlookSync } from "./sync.ts";
import { itemKey, MESSAGE_FIELDS, threadKey, type GraphMessage, type GraphPage, type Mailbox } from "./types.ts";

type Client = Pick<GraphClient, "get" | "patch" | "post">;
type Sync = Pick<OutlookSync, "conversationID" | "kind" | "folderID" | "observe" | "resolveObservation" | "thread" | "threadKeys" | "upsert" | "remove" | "unlisted">;
type Op = MailLabelOp | "archive" | "unarchive" | "move";
type Filing = { chatID: string; outlookMoveID?: string; outlookUndoID?: string };
type Flag = NonNullable<GraphMessage["flag"]>;
type Change = { message: GraphMessage } & ({ destination: string } | { flag: Flag } | { read: boolean });
type Original = { id: string; from: string; to: string; read?: boolean; flag?: Flag; appliedFlag?: Flag };
type Receipt = { op: Op; moveID?: string; destination?: string };

const validID = (id: unknown): id is string => typeof id === "string" && !!id && id !== "." && id !== "..";
const messagePath = (id: string) => "/me/messages/" + encodeURIComponent(id);
const flagged = (m: GraphMessage) => m.flag?.flagStatus === "flagged";
const inverses: Record<Op, Op[]> = {
  archive: ["unarchive"], unarchive: ["archive"], star: ["unstar"], unstar: ["star"], move: ["move"],
  trash: ["inbox", "untrash"], untrash: ["trash"], inbox: ["trash", "spam"], spam: ["not_spam"], not_spam: ["spam"],
};

/** Finish the whole query before writing. A new message arriving during a move is outside its scope. */
export async function conversationMessages(
  graph: Pick<GraphClient, "get">, conversationId: string, signal?: AbortSignal, sync?: Pick<Sync, "observe" | "resolveObservation" | "unlisted">,
): Promise<GraphMessage[]> {
  if (!conversationId) fail("BAD_PARAMS");
  const filter = "conversationId eq '" + conversationId.replaceAll("'", "''") + "'";
  let path: string | undefined = "/me/messages?$filter=" + encodeURIComponent(filter) + "&$top=50&$select=" + MESSAGE_FIELDS;
  const seen = new Set<string>();
  const items = new Map<string, GraphMessage>();
  while (path) {
    if (signal?.aborted) fail("TIMEOUT");
    if (seen.has(path)) fail("UPSTREAM_DOWN");
    if (seen.size >= 200) fail("TOO_LARGE");
    seen.add(path);
    const page: GraphPage<GraphMessage> = await graph.get(path, signal);
    if (!Array.isArray(page?.value)) fail("UPSTREAM_DOWN");
    for (const m of page.value) {
      if (!validID(m?.id) || !validID(m.parentFolderId) || m.conversationId !== conversationId || m["@removed"]) fail("UPSTREAM_DOWN");
      items.set(m.id, m);
    }
    path = page["@odata.nextLink"];
    if (path != null && (typeof path !== "string" || !path)) fail("UPSTREAM_DOWN");
  }
  // The whole conversation as Graph has it now: what the store keeps for it beyond that is read again (OutlookSync.unlisted).
  sync?.unlisted(conversationId, new Set(items.keys()));
  const current: GraphMessage[] = [];
  for (const m of items.values()) {
    const item = sync && !sync.observe(m) ? await sync.resolveObservation(m, signal) : m;
    if (item) current.push(item);
  }
  return current.sort(compareMessages);
}

export class OutlookActions {
  constructor(
    private readonly box: Mailbox,
    private readonly graph: Client,
    private readonly db: MailboxStore,
    private readonly sync: Sync,
  ) {}

  private kind = (id: string) => this.sync.kind(id);

  private async snapshot(chatID: string, signal?: AbortSignal) {
    const parsed = parseOutlookChatID(chatID);
    if (!parsed || parsed.accountID !== this.box.accountID) fail("BAD_PARAMS");
    const id = this.sync.conversationID(chatID);
    if (!id || threadKey(this.box.accountID, id) !== parsed.thread) fail("NOT_FOUND");
    const items = await conversationMessages(this.graph, id, signal, this.sync);
    if (!items.length) fail("NOT_FOUND");
    return items;
  }

  private async reconcile(m: GraphMessage, signal?: AbortSignal) {
    try {
      const actual = await this.graph.get<GraphMessage>(messagePath(m.id) + "?$select=" + MESSAGE_FIELDS, signal);
      if (actual?.id === m.id && actual.conversationId === m.conversationId && validID(actual.parentFolderId)) this.sync.upsert(actual);
    } catch (error) {
      if (error instanceof GraphError && error.status === 404) this.sync.remove(itemKey(this.box.accountID, m.id));
      // Otherwise leave reconciliation to delta sync. Never retry a write on a lost answer.
    }
  }

  private async apply(changes: Change[], signal?: AbortSignal, record?: (original: Original) => void) {
    let changed = false;
    for (const change of changes) {
      const m = change.message, from = m.parentFolderId!;
      const etag = m["@odata.etag"];
      try {
        if (signal?.aborted) fail("TIMEOUT");
        const result = "destination" in change
          ? await this.graph.post<GraphMessage>(
            "/me/mailFolders/" + encodeURIComponent(from) + "/messages/" + encodeURIComponent(m.id) + "/move",
            { destinationId: change.destination }, signal, etag,
          )
          : await this.graph.patch<GraphMessage>(messagePath(m.id),
            "read" in change ? { isRead: change.read } : { flag: change.flag }, signal, etag);
        changed = true;
        const to = "destination" in change ? change.destination : from;
        if (result?.id !== m.id || result.conversationId !== m.conversationId || result.parentFolderId !== to ||
          ("flag" in change && result.flag?.flagStatus !== change.flag.flagStatus) || ("read" in change && result.isRead !== change.read))
          fail("UNKNOWN_OUTCOME");
        record?.({
          id: m.id, from, to, read: m.isRead,
          ...("flag" in change && { flag: m.flag ?? { flagStatus: "notFlagged" }, appliedFlag: result.flag }),
        });
        Object.assign(m, result);
        this.sync.upsert(m);
      } catch (error) {
        if (!signal?.aborted) await this.reconcile(m, signal);
        // The page rereads on UNKNOWN_OUTCOME. A normal refusal would roll back even confirmed changes.
        if (changed) fail("UNKNOWN_OUTCOME");
        throw error;
      }
    }
  }

  /** Task #634: a thread is unread by one email, not every one (as gmail/source.ts markRead): its newest in the inbox, else from someone else, else its newest. Unread already: none. */
  private toUnread(items: GraphMessage[]): GraphMessage[] {
    const kind = (m: GraphMessage) => this.kind(m.parentFolderId ?? "");
    const some = [items.filter((m) => kind(m) === "inbox"), items.filter((m) => kind(m) !== "sentitems"), items].find((x) => x.length) ?? [];
    return some.some((m) => m.isRead === false) ? [] : some.slice(-1);
  }

  async markRead(p: ActionParams<"mark_read">, signal?: AbortSignal): Promise<ActionResult<"mark_read">> {
    const { chatID, read = true, messageID } = p;
    const items = visibleMessages(await this.snapshot(chatID, signal), this.kind);
    const until = messageID === undefined ? items.length - 1 : items.findIndex((m) => itemKey(this.box.accountID, m.id) === messageID);
    if (until < 0) fail("NOT_FOUND");
    const change = read ? items.slice(0, until + 1).filter((m) => m.isRead !== true) : this.toUnread(items);
    await this.apply(change.map((message) => ({ message, read })), signal);
    return { chatID, read };
  }

  private movable(items: GraphMessage[]) {
    // Before folder discovery has resolved Sent Items, an unknown folder would look like a user folder.
    if (!this.sync.folderID("sentitems") || !this.sync.folderID("drafts")) fail("UPSTREAM_DOWN");
    return items.filter((m) => !m.isDraft && !["sentitems", "drafts", "outbox"].includes(this.kind(m.parentFolderId!)));
  }

  private plan({ op, moveID, destination: moveTo }: Receipt, items: GraphMessage[]): Change[] {
    if (op === "star" || op === "unstar") {
      const visible = visibleMessages(items, this.kind);
      const active = visible.filter(flagged);
      if (op === "unstar") return active.map((message) => ({ message, flag: { flagStatus: "notFlagged" } }));
      // A follow-up is a task in Outlook. One flag is enough for a whole conversation.
      const message = visible.at(-1);
      return message && !active.length ? [{ message, flag: { flagStatus: "flagged" } }] : [];
    }
    const movable = this.movable(op === "move" ? visibleMessages(items, this.kind) : items);
    if (!movable.length && (moveID || (op !== "archive" && op !== "unarchive"))) fail("NOT_SUPPORTED");
    const dest = op === "archive" ? "archive" : op === "trash" ? "deleteditems" : op === "spam" ? "junkemail" : "inbox";
    const destination = moveTo ?? this.sync.folderID(dest);
    if (!destination) fail("NOT_FOUND");
    const targets = movable.filter((m) => {
      const kind = this.kind(m.parentFolderId!);
      switch (op) {
        case "move": return m.parentFolderId !== destination;
        case "archive": return kind === "inbox";
        case "unarchive": return kind === "archive" || (!!moveID && kind === "custom");
        case "untrash": return kind === "deleteditems";
        case "not_spam": return kind === "junkemail";
        case "inbox": return kind === "deleteditems" || kind === "junkemail";
        case "trash":
        case "spam": return kind !== "deleteditems" && kind !== "junkemail";
      }
    });
    return targets.map((message) => ({ message, destination }));
  }

  private restore(receipt: Receipt, originals: Original[], items: GraphMessage[]): Change[] {
    const eligible = receipt.op === "star" || receipt.op === "unstar" ? visibleMessages(items, this.kind) : this.movable(items);
    const current = new Map(eligible.map((m) => [m.id, m]));
    const changes: Change[] = [];
    for (const { id, from, to, flag, appliedFlag } of originals) {
      const message = current.get(id);
      if (!message || message.parentFolderId !== to) continue;
      if (flag === undefined) changes.push({ message, destination: from });
      else if (appliedFlag && isDeepStrictEqual(message.flag, appliedFlag)) changes.push({ message, flag });
    }
    return changes;
  }

  private async file(p: Filing, op: Op, signal?: AbortSignal, destination?: string) {
    const { chatID, outlookMoveID: moveID, outlookUndoID: undoID } = p;
    if (moveID && undoID) fail("BAD_PARAMS");
    const group = op === "star" || op === "unstar" ? "flag" : op === "archive" || op === "unarchive" ? "archive" : "file";
    const key = group + ":" + chatID;
    const originals = "originals:" + key;
    const prior = this.db.get<Receipt>("filing", key);
    // Snooze and unsnooze use archive without a web operation ID. Keep a matching receipt for that path too.
    const inverse = prior && inverses[prior.op].includes(op);
    if (undoID && (!inverse || undoID !== prior?.moveID || destination !== prior.destination)) fail("CONFLICT");
    if (moveID && prior?.moveID === moveID) fail("CONFLICT");
    // Retain new arrivals observed during filing, excluding stale cached rows
    // already missing from the provider's complete snapshot.
    const missing = group === "archive" ? undefined : new Set(this.sync.threadKeys(chatID));
    const items = await this.snapshot(chatID, signal);
    if (missing) for (const m of items) missing.delete(itemKey(this.box.accountID, m.id));
    const implicit = !moveID && !prior?.moveID && inverse && ["unarchive", "untrash", "not_spam", "inbox"].includes(op);
    if (prior && (undoID || implicit)) {
      await this.apply(this.restore(prior, this.db.values<Original>(originals), items), signal);
      this.db.transaction(() => {
        this.db.clear(originals);
        // A second wake-up must not sweep unrelated Archive items into Inbox.
        if (undoID) this.db.delete("filing", key);
      });
    } else {
      const receipt: Receipt = { op, moveID, destination };
      const changes = this.plan(receipt, items);
      this.db.transaction(() => {
        // Extending a snooze keeps the originals already moved by the first snooze.
        if (moveID || prior?.moveID || prior?.op !== op || prior.destination !== destination) this.db.clear(originals);
        this.db.put("filing", key, receipt);
      });
      await this.apply(changes, signal, (original) => this.db.put(originals, original.id, original));
    }
    if (!missing) return [];
    const current = this.sync.thread(chatID, missing);
    return current.length ? summarize(this.box, current, this.kind).mailLabels ?? [] : [];
  }

  async archive(p: ActionParams<"archive">, signal?: AbortSignal): Promise<ActionResult<"archive">> {
    const archived = p.archived !== false;
    await this.file(p, archived ? "archive" : "unarchive", signal);
    return { chatID: p.chatID, archived };
  }

  async label(p: ActionParams<"email_label">, signal?: AbortSignal): Promise<ActionResult<"email_label">> {
    const mailLabels = await this.file(p, p.op, signal);
    return { chatID: p.chatID, op: p.op, mailLabels };
  }

  async move(p: ActionParams<"outlook_move">, signal?: AbortSignal): Promise<ActionResult<"outlook_move">> {
    const destination = this.sync.folderID(p.folder);
    if (!destination || !["archive", "custom"].includes(this.kind(destination))) fail("NOT_FOUND");
    const mailLabels = await this.file(p, "move", signal, destination);
    return { chatID: p.chatID, folder: p.folder, mailLabels };
  }
}
