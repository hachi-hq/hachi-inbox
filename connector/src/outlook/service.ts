import {
  OUTLOOK_NETWORK, isDraftRecipientName, parseOutlookAccountID, parseOutlookChatID,
  type ActionParams, type ActionResult, type EventFrame, type MessageEvent,
} from "@j-inbox/protocol";
import type { RequestContext, UploadSource } from "../actions.ts";
import type { InboxIngest } from "../inbox/index.ts";
import { OutlookAccounts, type Authorize, type OutlookAccount } from "./accounts.ts";
import { OutlookActions } from "./actions.ts";
import { OutlookDrafts } from "./drafts.ts";
import { fail } from "./graph.ts";
import { compareMessages, replyRecipients, visibleMessages } from "./map.ts";
import { OutlookReader } from "./reader.ts";

type Options = ConstructorParameters<typeof OutlookAccounts>[0] & {
  authorize: Authorize;
  uploads?: UploadSource;
  ingest?: () => InboxIngest | undefined;
  sendEvent?: (event: EventFrame) => boolean;
  /** One line per failed step, for the connector's log. Never an address, ID, file name, URL or body. */
  log?: (line: string) => void;
};

export class OutlookSource extends OutlookReader {
  readonly drafts: OutlookDrafts;
  readonly actions: OutlookActions;
  private readonly since: number;
  constructor(account: OutlookAccount, private o: Options) {
    super(account, (id, removed) => {
      if (account.signal.aborted) return;
      const ingest = o.ingest?.();
      if (ingest) ingest.outlookSummary(id, removed ? null : this.summary(id));
      const event = account.db.get<MessageEvent>("pendingEvents", id);
      if (event) this.deliver(event);
      else if (!ingest && o.ingest) o.sendEvent?.({ type: "event", kind: "chat", chatID: id, op: removed ? "deleted" : "upserted", ts: new Date().toISOString() });
    }, (id, liveDelta) => this.stage(id, liveDelta));
    const since = account.db.get<number>("meta", "eventsSince");
    this.since = since ?? Date.now();
    if (since === null) account.db.put("meta", "eventsSince", this.since);
    this.drafts = new OutlookDrafts(this, o.authorize, o.uploads, o.log);
    this.actions = new OutlookActions(this.box, this.graph, account.db, this.sync);
  }

  // Runs in the cursor transaction. A refused notification must survive both a
  // restart and a later read/flag change that does not advance the preview.
  private stage(chatID: string, liveDelta: boolean) {
    if (!this.o.sendEvent) return;
    const db = this.account.db;
    const m = this.summary(chatID)?.preview;
    if (!m) {
      db.delete("pendingEvents", chatID);
      return;
    }
    const item = this.sync.item(m.id);
    const folder = this.kind(item?.parentFolderId ?? "");
    // New mail is within SYNC_WINDOW_DAYS, as a live delta holds no older mail to announce: an older head a history
    // read holds (newer than eventsSince after a long time off, or moved back to the Inbox) is history.
    const eligible = !!item && this.sync.inWindow(item) && folder === (m.isSender ? "sentitems" : "inbox") &&
      Date.parse(m.timestamp) >= this.since;
    const previous = db.get<{ id: string; timestamp: string }>("eventHeads", chatID);
    if (previous && (!eligible || previous.id !== m.id)) db.delete("pendingEvents", chatID);
    if (previous && (previous.id === m.id || previous.timestamp > m.timestamp)) return;
    db.put("eventHeads", chatID, { id: m.id, timestamp: m.timestamp });
    // A paused mailbox is not polled, and a read of its chats (they stay readable) announces nothing, as Gmail's.
    if (!liveDelta || !eligible || this.account.status.status === "paused") return;
    const event: MessageEvent = {
      type: "event", kind: "message", op: "upserted", chatID, messageIDs: [m.id],
      ts: new Date().toISOString(), othersAt: m.isSender ? null : m.timestamp,
    };
    db.put("pendingEvents", chatID, event);
  }

  private deliver(event: MessageEvent) {
    if (!this.o.sendEvent?.(event)) return false;
    this.account.db.delete("pendingEvents", event.chatID);
    return true;
  }

  flushEvents() {
    for (const event of this.account.db.values<MessageEvent>("pendingEvents", 100)) {
      if (!this.deliver(event)) break;
    }
  }

  async preview(chatID: string, ctx: RequestContext): Promise<ActionResult<"draft_recipient_preview">> {
    const messages = visibleMessages(await this.conversation(chatID, ctx.signal), this.kind);
    const last = messages.sort(compareMessages).at(-1);
    if (last) {
      const { to, cc } = replyRecipients(this.box, last, true);
      const who = [last.from, ...(last.replyTo ?? []), ...(last.toRecipients ?? []), ...(last.ccRecipients ?? [])]
        .find((p) => p?.emailAddress?.address?.toLowerCase() === to[0])?.emailAddress;
      const count = to.length + cc.length;
      const recipient = who?.name && (count > 1 ? who.name + " +" + (count - 1) : who.name);
      if (recipient && isDraftRecipientName(recipient)) return { recipient, app: OUTLOOK_NETWORK };
    }
    return { recipient: null, app: null };
  }
}

export class OutlookService {
  private accounts: OutlookAccounts;
  private cleanup?: (accountID: string, opId?: string) => boolean;
  private pendingCleanup = new Set<string>();
  private sourcesByID = new Map<string, OutlookSource>();
  private timer?: ReturnType<typeof setTimeout>;
  private active = false;
  private running = false;
  /** Whose store could not be read or written (each logged once, until it works again). */
  private failing = new Set<string>();

  constructor(private o: Options) {
    this.accounts = new OutlookAccounts(o);
    for (const a of this.accounts.list()) this.install(a);
  }

  private install(a: OutlookAccount) {
    const reader = new OutlookSource(a, this.o);
    this.sourcesByID.set(a.box.accountID, reader);
    return reader;
  }

  sources() { return [...this.sourcesByID.values()].filter((s) => s.account.status.status !== "paused"); }
  statusAccounts() { return this.accounts.list().map((a) => a.status); }
  has(id: string) { return this.sourcesByID.has(id); }

  source(id: string): OutlookSource {
    const accountID = parseOutlookAccountID(id) ?? parseOutlookChatID(id)?.accountID;
    const reader = accountID && this.sourcesByID.get(accountID);
    return reader || fail("NOT_FOUND");
  }

  async connect(p: ActionParams<"outlook_connect">, ctx: RequestContext) {
    const id = await this.accounts.connect(p, ctx.signal, (id) => this.clean(id));
    const s = this.install(this.accounts.get(id)!);
    if (this.running && s.account.canPoll) void s.poll(true).catch(() => {});
    return { accountID: id, connected: true as const };
  }

  bindCleanup(cleanup: (accountID: string, opId?: string) => boolean) {
    this.cleanup = cleanup;
    for (const id of this.accounts.pendingPurges()) this.clean(id);
  }

  private clean(id: string, opId?: string) {
    try {
      if (this.cleanup?.(id, opId)) {
        this.accounts.finishPurge(id);
        this.pendingCleanup.delete(id);
        return;
      }
    } catch {
      // Keep the durable intent until every dependent store has finished.
    }
    this.pendingCleanup.add(id);
  }

  remove(id: string, opId?: string) {
    this.accounts.remove(id);
    this.sourcesByID.delete(id);
    this.clean(id, opId);
    return { accountID: id, removed: true as const, scope: "all-devices" as const, affectedAccountIDs: [id] };
  }

  pause(id: string, paused: boolean) {
    this.accounts.pause(id, paused);
    this.install(this.accounts.get(id)!);
    return { accountID: id, paused };
  }

  start() {
    this.running = true;
    for (const [id, reader] of this.sourcesByID) {
      this.guard(id, () => { for (const c of reader.recent()) this.o.ingest?.()?.outlookSummary(c.id, c); });
    }
    this.poll();
  }

  /** What fails on the disk (full, damaged) for one mailbox stops neither the others nor the next round: a throw from the timer would end the connector. */
  private guard(id: string, fn: () => void) {
    try {
      fn();
      this.failing.delete(id);
    } catch (e) {
      if (!this.failing.has(id)) this.o.log?.(`outlook: a mailbox's store failed (${String((e as { code?: unknown })?.code ?? (e as Error)?.name ?? "error")}); it is tried again`);
      this.failing.add(id);
    }
  }

  setViewers(count: number) {
    const wasActive = this.active;
    this.active = count > 0;
    if (!wasActive && this.active) this.poll();
  }

  poll() {
    if (!this.running) return;
    clearTimeout(this.timer);
    for (const id of this.pendingCleanup) this.clean(id);
    for (const reader of this.sources()) {
      if (reader.account.canPoll) {
        if (reader.account.status.status === "connected") this.guard(reader.account.box.accountID, () => reader.flushEvents());
        void reader.poll(this.active).catch(() => {});
      }
    }
    this.timer = setTimeout(() => this.poll(), (this.active ? 10_000 : 45_000) + Math.floor(Math.random() * 2000));
  }

  stop() {
    this.running = false;
    clearTimeout(this.timer);
    this.accounts.stop();
    this.sourcesByID.clear();
    this.o.db.close();
  }
}
