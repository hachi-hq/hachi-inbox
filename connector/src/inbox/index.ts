// The inbox kept for sync ("sync.v1", sync.ts, task #57): inbox.db (db.ts), what keeps it true
// (ingest.ts), its first build (build.ts), sync_pull's answers (pull.ts) and the `sync` frames
// (push.ts), put together for the service and the dispatcher. The owner's computer is the only
// truth about the inbox: the pages keep a replica of this.
//   - ready(): inbox.db is open and its first build has started. Only then does the hello say
//     "sync.v1" (the cloud sends sync_pull only then, and the pages use the replica only then).
//   - Every hour the chats time took out of the window (archived, and older than SYNC_WINDOW_DAYS)
//     are removed; once a day (and at the start) every get_media URL inbox.db holds is allowed again.
//   - The owner's actions (dispatcher.ts): `begin` holds a chat's reads while an action on it runs,
//     then reads it with the request's opId; `caused` covers what is not one chat's (a new email's
//     thread, a removed account's chats).
import { gmailChatID, isGmailID, isMailID, makeError, type ActionResult, type ConnectorActionName, type EventFrame, type SyncChange, type SyncFrame, type SyncPullParams } from "@j-inbox/protocol";
import type { RequestContext } from "../actions.ts";
import { InboxDB } from "./db.ts";
import { FirstBuild, type FirstBuildOptions, type GmailWalk } from "./build.ts";
import { InboxIngest, type ReadChat } from "./ingest.ts";
import { invalidateSnapshots, syncPull, urlsOf, type PullOutcome } from "./pull.ts";
import { SyncPusher } from "./push.ts";
import { WINDOW_MS } from "./window.ts";

export { InboxDB, type SyncIntent } from "./db.ts";
export { InboxIngest } from "./ingest.ts";
export { FirstBuild } from "./build.ts";
export { syncPull } from "./pull.ts";
export { SyncPusher, syncFrames } from "./push.ts";

/** What the dispatcher asks of the inbox (dispatcher.ts). */
export type SyncHooks = {
  forgetOutlook?(accountID: string, opId?: string): boolean;
  pull(p: SyncPullParams): PullOutcome;
  begin(chatID: string, opId?: string): (ok: boolean) => Promise<void>;
  caused(action: ConnectorActionName, params: Record<string, unknown>, data: unknown, opId?: string): Promise<void>;
};

export type InboxOptions = {
  /** paths.inboxFile, or ":memory:" (no key, tests). */
  path: string;
  /** Seals inbox.db's JSON (the Keychain's `inbox-key`). */
  key?: Uint8Array | null;
  /** read_chat as the dispatcher answers it, late-bound (the dispatcher is made with these hooks). */
  read: ReadChat;
  beeperPage?: FirstBuildOptions["beeperPage"];
  gmail?: FirstBuildOptions["gmail"];
  beeperReady?: FirstBuildOptions["beeperReady"];
  /** Send a `sync` frame on the cloud link (CloudLink.sendSync). */
  send: (f: SyncFrame) => boolean;
  connected: () => boolean;
  /** Asset URLs a sync_pull answer carries, and those inbox.db holds (allowKept) (AssetAllowlist.add). */
  allow?: (url: string) => void;
  /** The connector is answering requests (the build waits). */
  busy?: () => boolean;
  now?: () => number;
  keep?: number;
  paceMs?: number;
  coalesceMs?: number;
  buildCoalesceMs?: number;
  sweepMs?: number;
  /** How long after opening the kept chats are read once more (CONTENT_MARK; tests make it 0). */
  rereadAfterMs?: number;
  log?: (msg: string) => void;
};

export type Inbox = SyncHooks & {
  db: InboxDB;
  ingest: InboxIngest;
  build: FirstBuild;
  pusher: SyncPusher;
  ready(): boolean;
  onEvent(f: EventFrame): void;
  /**
   * Gmail could no longer say what changed in this account (its history position expired: a week off, a long
   * reconnect), or so much changed at once that no event names it (task #625: poller.ts BULK_THREADS). It (mail archived,
   * read or deleted elsewhere, more new mail than the poller's resync names) would stay wrong here for good: every thread
   * kept for the account is read again in the background, and its window is walked again for the threads not kept. Marked in
   * inbox.db until each was read, or failed to read (it is tried a few times more: ingest.ts retry): a restart goes on.
   */
  rereadGmail(email: string): void;
  /** A draft was put in these Gmail threads (gmail/poller.ts): those kept without its mark are read again (markDrafts). */
  draftsAdded(chatIDs: string[]): void;
  /** Take out the chats time took out of the window. */
  sweep(): number;
  stop(): void;
};

/** Open inbox.db (in memory when its file cannot be: InboxDB.open) and put the parts together. */
export function openInbox(o: InboxOptions): Inbox {
  const blocked = new Set<string>();
  let pusher: SyncPusher | null = null;
  const db = InboxDB.open({ path: o.path, key: o.key, now: o.now, keep: o.keep, log: o.log, onChanges: (c: SyncChange[], background: boolean) => pusher?.push(c, background) });
  if (db.created) o.log?.("inbox: a new inbox.db (a new epoch)");
  pusher = new SyncPusher({ epoch: db.epoch, send: o.send, connected: () => !blocked.size && o.connected(), coalesceMs: o.coalesceMs, buildCoalesceMs: o.buildCoalesceMs });
  const ingest = new InboxIngest({
    db, read: o.read, now: o.now, log: o.log,
    roomIn: (chatID) => (isGmailID(chatID) ? (o.gmail?.().find((g) => chatID.startsWith(`gmail:${g.email}:`))?.threadRoomIn?.() ?? 0) : 0),
  });
  const forgetOutlook = (id: string, opId?: string) => {
    try {
      invalidateSnapshots(db);
      pusher?.forgetMailbox(id);
      db.forgetMailbox(id);
      ingest.removeAccounts([id], opId);
      blocked.delete(id);
      return true;
    } catch {
      // Old cursors or queued frames may still contain a removed mailbox.
      const first = !blocked.has(id);
      blocked.add(id);
      pusher?.stop();
      if (first) o.log?.("inbox: sync disabled until Outlook cleanup succeeds");
      return false;
    }
  };
  const build = new FirstBuild({ db, ingest, beeperPage: o.beeperPage, gmail: o.gmail, beeperReady: o.beeperReady, paceMs: o.paceMs, busy: o.busy, now: o.now, log: o.log });
  let allowedAt = Number.NEGATIVE_INFINITY;
  // Review (task #499): the sweep runs in startService before the link starts, then from its timer, and the rereads below
  // once from theirs: a read of inbox.db that throws there (a corrupt chats page, a row whose seal does not open) ended the
  // start, or the process from the timer, at every start. Each is logged (once until it works again) and the connector goes on.
  const failed = new Set<string>();
  const guard = <T>(what: string, fn: () => T, none: T): T => {
    try {
      const r = fn();
      failed.delete(what);
      return r;
    } catch (e) {
      if (!failed.has(what)) o.log?.(`inbox: ${what} could not read inbox.db (${String((e as { code?: unknown })?.code ?? (e as Error)?.name ?? "error")}); the connector goes on`);
      failed.add(what);
      return none;
    }
  };
  const sweep = () => {
    if (!db.isOpen) return 0;
    const out = guard("the sweep of chats out of the window", () => db.outOfWindow(), [] as string[]);
    for (const id of out) ingest.removeChat(id);
    const now = (o.now ?? Date.now)();
    if (o.allow && now - allowedAt >= ALLOW_KEPT_EVERY_MS) {
      allowedAt = now;
      allowKept(db, o.allow, o.log);
    }
    return out.length;
  };
  const sweeper = setInterval(sweep, o.sweepMs ?? 3600_000);
  // Gmail accounts whose kept threads are being read again (rereadGmail): `recheck:gmail:<address>` -> which ask.
  let asks = 0;
  const rereadKept = (email: string, mark: string) => {
    // Task #499 review: a read of inbox.db that throws here (a corrupt page) is logged; it never reaches Gmail's poller or a timer.
    const ids = guard("the reread of an account's email threads", () => db.chatIDsOfAccounts([`gmail:${email}`]), null as string[] | null);
    if (!ids) return;
    // A thread read for the first time right now is not kept yet, and may come as it was before.
    ids.push(...ingest.reading.filter((id) => id.startsWith(`gmail:${email}:`) && !ids.includes(id)));
    o.log?.(`inbox: reading ${ids.length} kept email threads again (too much changed at once, or Gmail no longer had the changes)`);
    void Promise.all(ids.map((id) => ingest.refresh(id, { background: true })))
      .then(() => {
        // Only this ask's: one made since reads them all again.
        if (db.isOpen && !ingest.isStopped && db.meta(RECHECK_PREFIX + email) === mark) db.setMeta(RECHECK_PREFIX + email, null);
      })
      .catch(() => o.log?.("inbox: the reread of an account's email threads could not read inbox.db at its end; it is tried again at the next start"));
  };
  const rereadGmail = (email: string) => {
    if (!db.isOpen) return;
    const mark = `${(o.now ?? Date.now)()}.${++asks}`;
    db.setMeta(RECHECK_PREFIX + email, mark);
    build.rewalkAccount(email);
    rereadKept(email, mark);
  };
  const reread = setTimeout(() => {
    guard("the reread of the kept chats", () => readForContent({ db, ingest }, o.log), 0);
    guard("the reread for Gmail labels", () => readForMailLabels({ db, ingest }, o.log), 0);
    guard("the reread for Gmail's Primary tab", () => void readForGmailPrimary({ db, ingest }, o.gmail?.() ?? [], o.log, o.now), undefined);
    guard("the reread of the email threads with a draft", () => readForDrafts({ db, ingest }, o.log), 0);
    void readForNewDrafts({ db, ingest }, o.gmail?.() ?? [], o.log);
    // A re-read a restart cut short goes on.
    guard(
      "the list of Gmail rereads a restart cut short",
      () => {
        if (db.isOpen) for (const key of db.metaKeys(RECHECK_PREFIX)) rereadKept(key.slice(RECHECK_PREFIX.length), db.meta(key) ?? "");
      },
      undefined,
    );
  }, o.rereadAfterMs ?? REREAD_AFTER_MS);
  return {
    db,
    ingest,
    build,
    pusher,
    ready: () => !blocked.size && db.isOpen && build.started,
    onEvent: (f) => ingest.onEvent(f),
    rereadGmail,
    draftsAdded: (chatIDs) => void guard("the email threads with a new draft", () => markDrafts({ db, ingest }, chatIDs, true), 0),
    sweep,
    pull: (p) => blocked.size ? { ok: false, error: makeError("NOT_SUPPORTED", "Inbox sync is unavailable.") } : syncPull(db, p, { allow: o.allow }),
    forgetOutlook,
    begin: (chatID, opId) => ingest.begin(chatID, opId),
    async caused(action, params, data, opId) {
      const d = data as Record<string, any>;
      // Task #356: a Gmail draft saved (a new email's is its own thread) is that thread's change.
      if ((action === "compose_email" || action === "forward_email" || action === "email_draft_save") && typeof d?.chatID === "string") return ingest.refresh(d.chatID, opId ? { opId } : {});
      if (action === "remove_account") {
        const ids = Array.isArray(d?.affectedAccountIDs) && d.affectedAccountIDs.length ? d.affectedAccountIDs : [params.accountID];
        for (const id of ids) if (typeof id === "string" && id.startsWith("outlook:")) forgetOutlook(id, opId);
        ingest.removeAccounts(ids.filter((x: unknown): x is string => typeof x === "string" && !x.startsWith("outlook:")), opId);
        for (const id of ids) if (typeof id === "string" && id.startsWith("gmail:")) build.forgetAccount(id.slice(6));
        return;
      }
      if (action === "gmail_connect") build.kick();
      // Archive and unarchive (a snooze's too): Beeper may say so only a moment after answering, with no event.
      if (action === "archive" && typeof d?.chatID === "string" && typeof d?.archived === "boolean") {
        const archived = d.archived as boolean;
        // Gone (an archived chat out of the window) shows an archive as well as a stored "archived" does.
        await ingest.settle(d.chatID, (c) => (c ? c.isArchived === archived : archived), opId);
      }
    },
    stop() {
      clearInterval(sweeper);
      clearTimeout(reread);
      build.stop();
      ingest.stop();
      pusher?.stop();
      db.close();
    },
  };
}

/** How often what inbox.db holds is allowed again (allowKept): well inside the 7 days a URL is allowed for. */
export const ALLOW_KEPT_EVERY_MS = 24 * 3600_000;

/**
 * The media of a chat left alone (bug hunt, 2026-11-16): get_media serves a URL for 7 days after the connector last put it
 * in an answer (assets.ts), but inbox.db keeps a chat for SYNC_WINDOW_DAYS days or longer, and a page shows a kept chat from
 * its replica without asking for it again. So a chat nobody wrote in for 8 days had its pictures, files and avatars refused
 * (NOT_ALLOWED, which a page does not ask again). Every URL inbox.db holds now is allowed again once a day, and when the
 * connector starts: only what a sync_pull snapshot would hand out, never a URL someone else names. A chat that left
 * inbox.db is not allowed again, so its URLs still end after the 7 days. Returns how many.
 */
export function allowKept(db: InboxDB, allow: (url: string) => void, log?: (msg: string) => void): number {
  if (!db.isOpen) return 0;
  // One person's picture is on many messages: each URL once.
  const urls = new Set<string>();
  // It runs at the connector's start and from the hourly sweep's timer: a row that does not read (a bad seal, bad JSON,
  // a disk error) skips its chat, and never stops the start or throws out of the timer.
  let failed = 0;
  let ids: string[] = [];
  try {
    ids = db.chatIDsWhere(() => true);
  } catch (e) {
    log?.(`inbox: allowing kept media failed: ${(e as Error).message}`);
    return 0;
  }
  for (const id of ids) {
    try {
      const c = db.chat(id);
      if (!c) continue;
      for (const u of urlsOf(c)) urls.add(u);
      for (const m of db.messages(id)) for (const u of urlsOf(m)) urls.add(u);
    } catch {
      failed++;
    }
  }
  if (failed) log?.(`inbox: allowing kept media skipped ${failed} chats that did not read`);
  for (const u of urls) allow(u);
  return urls.size;
}

/**
 * What kept chats and messages say, as this connector maps them: a message kept by one before has what that one put on it
 * until its chat next changes. Once per inbox.db and value of the mark, every kept chat of a chat app is read again in the
 * background (behind everything else, ingest's own pace), a while after the connector starts (the chat service may still be
 * coming up); only what differs goes to the pages. Give the mark a new value when the mapping changes for old messages. It
 * is set when the reads are over: a restart in between begins them again. A new inbox.db is marked at once.
 */
export const CONTENT_MARK = "content.v2";
/** inbox.db meta: a Gmail account's kept threads are being read again (Inbox.rereadGmail), `recheck:gmail:<address>`. */
export const RECHECK_PREFIX = "recheck:gmail:";
export const REREAD_AFTER_MS = 60_000;

export function readForContent(inbox: Pick<Inbox, "db" | "ingest">, log?: (msg: string) => void): number {
  const { db, ingest } = inbox;
  if (!db.isOpen || db.meta(CONTENT_MARK) === "1") return 0;
  const ids = db.created ? [] : db.chatIDsWhere((c) => !isMailID(c.id));
  const done = () => {
    if (db.isOpen && !ingest.isStopped) db.setMeta(CONTENT_MARK, "1");
  };
  if (!ids.length) return done(), 0;
  void Promise.all(ids.map((id) => ingest.refresh(id, { background: true })))
    .then(done)
    .catch(() => log?.("inbox: the reread of the kept chats could not be marked done; it is done again at the next start"));
  log?.(`inbox: reading ${ids.length} kept chats again`);
  return ids.length;
}

/**
 * Task #356 (Gmail parity): kept Gmail threads read before the connector said their Gmail category and labels (mailCategory,
 * mailLabels) have none until they next change, so the page cannot tell their folder or whether they are in the Inbox. Once
 * per inbox.db, those threads are read again in the background, as readForContent does. A new inbox.db is built with them.
 * Task #356 (2026-12-06: Gmail > Inbox had nothing newer than Nov 25 minutes after the dev inboxes moved to this
 * connector, while this went on): the newest first (InboxDB.chatIDsWhere), so the mail on top of every list has its place
 * first; until then the page places a thread by what it said before (web lib/sync/queries.ts inMailList). And it is done
 * (MAIL_LABELS_MARK) only once every kept thread has its labels: a connector stopped before (a restart, an update, a read
 * that failed) reads the ones left at its next start, instead of leaving them without labels until they next change.
 */
export const MAIL_LABELS_MARK = "mail-labels.v1";

export function readForMailLabels(inbox: Pick<Inbox, "db" | "ingest">, log?: (msg: string) => void): number {
  const { db, ingest } = inbox;
  if (!db.isOpen || db.meta(MAIL_LABELS_MARK) === "1") return 0;
  const unlabeled = () => (db.created ? [] : db.chatIDsWhere((c) => c.accountID.startsWith("gmail:") && !Array.isArray(c.mailLabels)));
  const done = () => {
    if (db.isOpen && !unlabeled().length) db.setMeta(MAIL_LABELS_MARK, "1");
  };
  const ids = unlabeled();
  if (!ids.length) return done(), 0;
  // done() reads inbox.db again: one that throws then (a corrupt page) is not an unhandled rejection; it is tried at the next start.
  void Promise.all(ids.map((id) => ingest.refresh(id, { background: true })))
    .then(done)
    .catch(() => log?.("inbox: the reread for Gmail labels could not read inbox.db at its end; it is tried again at the next start"));
  log?.(`inbox: reading ${ids.length} kept email threads again for their Gmail labels`);
  return ids.length;
}

/**
 * Task #395 (2026-12-08: a Stripe Tax setup email in Other mail that his Gmail shows in Primary): kept Gmail threads in
 * the Inbox said to be in a category other than Primary that Gmail's Primary tab does show are read again, once per inbox.db.
 * Task #651: once more (v2), for emails asked about together with others were all said not to be in Primary, and a thread read
 * again after that (a new email, read, unread) was kept so, out of the Inbox. Only those Gmail lists are read, and the list
 * alone costs a call per 100 threads: reading every thread in another category again (950 in one inbox) used up what Gmail
 * allows an account a minute (6,000 units, 130 for each) for a quarter of an hour, and the owner's own lists were refused.
 * Done (MAIL_PRIMARY_MARK) once every such thread's account was listed to its end and the reads came back, the connector not
 * stopped meanwhile; else the next start asks again. A new inbox.db is built with the answers. Not async itself: a read of
 * inbox.db that throws is its caller's to log. Returns how many.
 */
export const MAIL_PRIMARY_MARK = "mail-primary.v2";

export function readForGmailPrimary(inbox: Pick<Inbox, "db" | "ingest">, accounts: GmailWalk[], log?: (msg: string) => void, now: () => number = Date.now): Promise<number> {
  const { db, ingest } = inbox;
  if (!db.isOpen || db.meta(MAIL_PRIMARY_MARK) === "1") return Promise.resolve(0);
  const kept = new Set(
    db.created
      ? []
      : db.chatIDsWhere((c) => c.accountID.startsWith("gmail:") && !!c.mailCategory && c.mailCategory !== "primary" && !!c.mailLabels?.includes("INBOX") && !c.mailLabels.includes("SPAM") && !c.mailLabels.includes("TRASH")),
  );
  const q = `in:inbox category:primary after:${Math.floor((now() - WINDOW_MS) / 1000)}`;
  const listed = async (): Promise<number> => {
    const wrong: string[] = [];
    let missed = false;
    for (const g of accounts) {
      const its = [...kept].filter((id) => id.startsWith(`gmail:${g.email}:`));
      if (!its.length) continue;
      try {
        let page: string | null = null;
        do {
          const got: Awaited<ReturnType<GmailWalk["threadIDs"]>> = await g.threadIDs(q, page, { signal: AbortSignal.timeout(LIST_PAGE_TIMEOUT_MS) });
          wrong.push(...got.ids.map((id) => gmailChatID(g.email, id)).filter((id) => kept.delete(id)));
          page = got.next;
        } while (page && !ingest.isStopped);
        for (const id of its) kept.delete(id);
      } catch {
        missed = true;
      }
    }
    if (missed) log?.("inbox: an account's Primary tab could not be looked through; it is at the next start");
    if (wrong.length) log?.(`inbox: reading ${wrong.length} kept email threads again for Gmail's Primary tab`);
    await Promise.all(wrong.map((id) => ingest.refresh(id, { background: true })));
    // Left in `kept`: those of an account not listed (its list failed, or it needs reconnecting).
    if (!kept.size && db.isOpen && !ingest.isStopped) db.setMeta(MAIL_PRIMARY_MARK, "1");
    return wrong.length;
  };
  return listed().catch(() => (log?.("inbox: the reread for Gmail's Primary tab could not use inbox.db at its end; it is tried again at the next start"), 0));
}

/**
 * Task #638 (36 rows with the pencil in one inbox, 10 of them with a draft): a kept Gmail thread is read again when Gmail says
 * it changed, and that its draft went was not said before 98a19a504 (gmail/poller.ts wentFrom); since, a read that failed for
 * good (ingest.ts retry) leaves the mark too. Nothing corrects it after: the thread may never change again, and a page's copy
 * is what inbox.db says. So the kept threads said to have a draft, few, are read again in the background at every start (no
 * mark of done, unlike the ones above). A draft that is there changes nothing; a thread gone with its draft goes. Not
 * Outlook's: its rows are made from its own copy of the mailbox (outlook/sync.ts). Returns how many.
 */
export function readForDrafts(inbox: Pick<Inbox, "db" | "ingest">, log?: (msg: string) => void): number {
  const { db, ingest } = inbox;
  if (!db.isOpen) return 0;
  const ids = db.chatIDsWhere((c) => c.accountID.startsWith("gmail:") && c.hasDraft === true);
  for (const id of ids) void ingest.refresh(id, { background: true });
  if (ids.length) log?.(`inbox: reading ${ids.length} kept email threads with a draft again`);
  return ids.length;
}

/**
 * Task #645: these Gmail threads have a draft now. The kept ones whose row does not say so are read again (background), so the
 * row gets its pencil. One that says so already is left alone: Gmail puts a new draft in the old one's place at every pause in
 * typing. One not kept stays so: a new email's draft is a thread of its own, and no row of a list. `justNow`, the draft was
 * put in a moment ago: one being read right now is read once more, whatever its row says, for that read may answer what was
 * there before (its first read; or the draft before this one gone, and its row about to lose the pencil). Returns how many.
 */
export function markDrafts(inbox: Pick<Inbox, "db" | "ingest">, chatIDs: readonly string[], justNow = false): number {
  const { db, ingest } = inbox;
  if (!db.isOpen || ingest.isStopped) return 0;
  const reading = new Set(justNow ? ingest.reading : []);
  const ids = chatIDs.filter((id) => {
    if (reading.has(id)) return true;
    const c = db.chat(id);
    return !!c && c.hasDraft !== true;
  });
  for (const id of ids) void ingest.refresh(id, { background: true });
  return ids.length;
}

/** One page of the lists a start looks through (Gmail's Primary tab, Drafts). */
const LIST_PAGE_TIMEOUT_MS = 30_000;
/** The most pages (100 threads each) of an account's Drafts one start looks through. */
const DRAFT_PAGES = 10;

/**
 * Task #645 (one inbox, 2026-12-28: 7 of its 9 kept threads with a draft had no pencil): a draft put in a thread was told to
 * nobody before draftsAdded, and one put there since is missed when its read failed for good or a restart cut it short. So at
 * every start each Gmail account's Drafts are listed (the list alone, a call per 100 threads), and the kept threads in it
 * that do not say so are read again (markDrafts). A list that fails changes nothing; the next start asks again. The other way
 * round, a mark whose draft is gone, is readForDrafts. Returns how many.
 */
export async function readForNewDrafts(inbox: Pick<Inbox, "db" | "ingest">, accounts: GmailWalk[], log?: (msg: string) => void): Promise<number> {
  let n = 0;
  for (const g of accounts) {
    try {
      let page: string | null = null;
      for (let i = 0; i < DRAFT_PAGES && !inbox.ingest.isStopped; i++) {
        const got: Awaited<ReturnType<GmailWalk["threadIDs"]>> = await g.threadIDs("in:drafts", page, { signal: AbortSignal.timeout(LIST_PAGE_TIMEOUT_MS) });
        n += markDrafts(inbox, got.ids.map((id) => gmailChatID(g.email, id)));
        page = got.next;
        if (!page) break;
      }
    } catch {
      log?.("inbox: an account's Drafts could not be looked through; they are at the next start");
    }
  }
  if (n) log?.(`inbox: reading ${n} kept email threads again for their new draft`);
  return n;
}

/** The most kept threads one change of people's photos reads again (in the background, behind everything else). */
export const PHOTO_REREADS_AT_MOST = 500;

/**
 * A Gmail account's people's photos changed for `addresses` (gmail/people.ts): the kept threads where one of them is the
 * row's person or wrote a kept email are read again (background), so their avatarURL and senderAvatarURL follow. Returns
 * how many.
 */
export function photosChanged(inbox: Pick<Inbox, "db" | "ingest">, email: string, addresses: ReadonlySet<string>): number {
  if (!inbox.db.isOpen || !addresses.size) return 0;
  let n = 0;
  for (const chatID of inbox.db.chatIDsOfAccounts([`gmail:${email}`])) {
    if (n >= PHOTO_REREADS_AT_MOST) break;
    const c = inbox.db.chat(chatID);
    const p = c?.preview;
    const row = p?.email ? (p.isSender ? p.email.to.find((x) => x.address !== email)?.address : p.email.from.address) : undefined;
    const hit = (a: string | undefined) => !!a && addresses.has(a.toLowerCase());
    if (hit(row) || inbox.db.messages(chatID).some((m) => !m.isSender && hit(m.email?.from.address))) {
      n++;
      void inbox.ingest.refresh(chatID, { background: true });
    }
  }
  return n;
}

/** read_chat for the inbox: the dispatcher's own answer (decorated, checked), with the newest SYNC_MESSAGES_PER_CHAT messages. */
export type DispatchRead = (action: "read_chat", params: { chatID: string; limit: number }, ctx: RequestContext) => Promise<{ kind: string; ok?: boolean; data?: unknown; error?: unknown }>;
export function readThrough(dispatch: DispatchRead, limit: number): ReadChat {
  return async (chatID, ctx) => {
    const r = await dispatch("read_chat", { chatID, limit }, ctx);
    if (r.kind !== "res") return { ok: false, error: { code: "INTERNAL", message: "unexpected answer" } };
    return r.ok ? { ok: true, data: r.data as ActionResult<"read_chat"> } : { ok: false, error: r.error as never };
  };
}
