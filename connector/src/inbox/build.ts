// inbox.db's first build: every chat in the window, of every source, read once in the background.
// Beeper: GET /v1/chats page by page (every inbox, newest first, to the end: a chat that is not
// archived is in the window whatever its age); Gmail, per account: the ids of the threads active
// in the window (`after:<window start> -in:drafts`, a list call per 100 threads, no metadata). Each chat in the window is read through the ingest (InboxIngest, as a
// background job: whatever else wants a read goes first), one at a time, `paceMs` apart, and not
// while the connector answers requests (`busy`), so it never starves the owner. A chat the build
// meets outside the window that inbox.db keeps is removed.
// Progress is in inbox.db's meta table, per source (`build:beeper`, `build:gmail:<address>`): the
// next page's cursor, and done. A restart goes on from the page it was on; a chat already kept with
// the same activity is not read again (events keep it true). A source that fails (Beeper down, an
// account to reconnect) is tried again after a minute, doubling up to half an hour; the others go
// on. A Gmail account connected later gets its own build (kick); a removed one's progress is forgotten.
// The build is said to have started (meta `build.started`) when it is first created: from then on
// the connector says "sync.v1" in its hello, and pages see the window fill as the build goes.
// Once Beeper's is done, its list is walked again at every subscription to Beeper's events (recheck): what changed while
// nobody listened (a chat deleted or archived on the phone) does not stay in inbox.db, and the chats active lately are read
// again (a message unsent meanwhile leaves them). A message deleted in a chat quiet for longer waits for its next change.
import { gmailChatID, isMailID, type ChatSummary } from "@j-inbox/protocol";
import type { RequestContext } from "../actions.ts";
import type { InboxDB } from "./db.ts";
import type { InboxIngest } from "./ingest.ts";
import { WINDOW_MS, activityOf, inWindow } from "./window.ts";

export type GmailWalk = {
  email: string;
  threadIDs(q: string, pageToken: string | null, ctx: RequestContext): Promise<{ ids: string[]; next: string | null }>;
  /** In how many ms a thread nobody waits for may be read without taking what the owner's own reads need; 0: now. */
  threadRoomIn?(): number;
};

export type FirstBuildOptions = {
  db: InboxDB;
  ingest: Pick<InboxIngest, "refresh" | "removeChat" | "busy">;
  /** One page of Beeper's chat list as it is (actions.internals.chatsPage). */
  beeperPage?: (cursor: string | null, ctx: RequestContext) => Promise<{ items: ChatSummary[]; next: string | null }>;
  /** The Gmail accounts to build (not those that need reconnecting). */
  gmail?: () => GmailWalk[];
  /**
   * Resolves when Beeper can be read in full (hosted: its setup state is `ready`). Before it, Beeper's
   * chat list is a fraction (encryption not unlocked): a walk then would end "done" with most chats missing.
   */
  beeperReady?: () => Promise<void>;
  /** Between two reads. Default 100 ms. */
  paceMs?: number;
  /** The connector is answering requests: wait. */
  busy?: () => boolean;
  retryMs?: number;
  maxRetryMs?: number;
  now?: () => number;
  log?: (msg: string) => void;
};

type Progress = { cursor: string | null; done: boolean; q?: string };
type Source = { key: string; walk: (p: Progress) => Promise<unknown> };

const PAGE_TIMEOUT_MS = 30_000;
/** recheck: kept chats Beeper's list may miss, at least, before it is taken for a list still coming in (half of them, if more). */
const RECHECK_MAX_MISSING = 20;
/**
 * recheck: kept chats active this lately are read again even when the list shows them as inbox.db keeps them, at most
 * RECHECK_RECENT_MAX, newest first. A message deleted (unsent) while nobody listened leaves the chat's activity as it was,
 * and most networks let a message be unsent only for a while after it was sent (WhatsApp about 60 hours).
 */
export const RECHECK_RECENT_MS = 3 * 24 * 3600_000;
export const RECHECK_RECENT_MAX = 100;

export class FirstBuild {
  private rechecking = false;
  private recheckAgain = false;
  private stopped = false;
  /** Per source that failed: how often in a row, and its next try. */
  private readonly retries = new Map<string, { failures: number; timer: ReturnType<typeof setTimeout> }>();
  /** Sources to walk again from the start (rewalkAccount): a walk of one under way stops. */
  private readonly rewalk = new Set<string>();
  /** Sources being walked now; true: asked for again meanwhile. */
  private readonly walking = new Map<string, boolean>();
  /** Per progress key, bumped when it is forgotten (forgetAccount): a walk started before stops and saves nothing more. */
  private readonly forgotten = new Map<string, number>();
  private readonly now: () => number;

  constructor(private readonly o: FirstBuildOptions) {
    this.now = o.now ?? Date.now;
  }

  /** Mark the build started (once, ever, for this inbox.db) and run what is left of it. */
  start() {
    if (!this.o.db.meta("build.started")) this.o.db.setMeta("build.started", new Date(this.now()).toISOString());
    this.kick();
  }

  /** The build has started (it may not be done): enough for "sync.v1". */
  get started(): boolean {
    return this.o.db.isOpen && !!this.o.db.meta("build.started");
  }

  /** Every source there is now is built. */
  get done(): boolean {
    return this.sources().every((s) => this.progress(s.key).done);
  }

  /**
   * Walk what is left of every source: at the start, for a new Gmail account, for one that failed. Each on its own, side by
   * side: Beeper's may wait for its first sync, as long as that takes.
   */
  kick() {
    if (this.stopped) return;
    for (const s of this.sources()) void this.build(s.key);
    this.finish();
  }

  /**
   * Beeper's chats as they are now, against inbox.db, once Beeper's first build is done: at every subscription to Beeper's
   * events (the connector's start, Beeper's restart), what changed while nobody listened is put right (a chat deleted or
   * archived on the phone: no event says so later, and the Reconciler looks at the 50 newest chats only). The whole list is
   * walked as the build walks it (a chat out of the window goes, a changed one is read), then each kept chat of Beeper's
   * that the list did not have is read: NOT_FOUND removes it. A list without most of the kept chats (Beeper still coming
   * up) reads none of them. One at a time; asked for meanwhile, once more after.
   * Review (task #499): a message deleted while nobody listened leaves its chat's activity as it was, so the walk does not
   * read it: the listed chats active in the last RECHECK_RECENT_MS (at most RECHECK_RECENT_MAX, newest first) are read
   * again too, and a read drops the kept messages it no longer has (ingest.ts). A message deleted in a chat quiet for
   * longer stays until that chat changes; hachi-bridged's lossless replay (`since`) would cover it and is not used yet.
   */
  recheck() {
    if (this.stopped || !this.o.beeperPage) return;
    if (this.rechecking) {
      this.recheckAgain = true;
      return;
    }
    // Not built yet: the build walks it (kick).
    if (!this.o.db.isOpen || !this.progress("build:beeper").done) return;
    void this.recheckLoop();
  }

  private async recheckLoop() {
    this.rechecking = true;
    try {
      do {
        this.recheckAgain = false;
        try {
          await this.recheckOnce();
        } catch {
          this.o.log?.("inbox: re-checking Beeper's chats failed; it is tried again when Beeper's events start again");
        }
      } while (this.recheckAgain && !this.stopped);
    } finally {
      this.rechecking = false;
    }
  }

  private async recheckOnce() {
    const beeperPage = this.o.beeperPage!;
    await this.o.beeperReady?.();
    if (this.stopped || !this.o.db.isOpen) return;
    const listed = new Set<string>();
    const read = new Set<string>();
    const walked = await this.walk(
      null,
      { cursor: null, done: false },
      async (cursor, ctx) => {
        const page = await beeperPage(cursor, ctx);
        for (const c of page.items) listed.add(c.id);
        return { items: page.items.map((c) => ({ chatID: c.id, chat: c })), next: page.next };
      },
      read,
    );
    if (!walked || this.stopped || !this.o.db.isOpen) return;
    // The chat apps' only: Beeper lists no email, and Outlook's conversations counted as missing stopped this for whoever keeps many.
    const kept = this.o.db.chatIDsWhere((c) => !isMailID(c.id));
    const missing = kept.filter((id) => !listed.has(id));
    if (missing.length > Math.max(RECHECK_MAX_MISSING, kept.length / 2)) {
      this.o.log?.(`inbox: Beeper listed only ${kept.length - missing.length} of ${kept.length} kept chats; not reading the others now`);
      return;
    }
    for (const id of missing) {
      await this.pace();
      if (this.stopped || !this.o.db.isOpen) return;
      await this.o.ingest.refresh(id, { background: true });
    }
    // Messages deleted while nobody listened, in the chats active lately (newest first, as chatIDsWhere answers).
    const since = this.now() - RECHECK_RECENT_MS;
    const recent = this.o.db
      .chatIDsWhere((c) => !isMailID(c.id) && activityOf(c) >= since)
      .filter((id) => listed.has(id) && !read.has(id))
      .slice(0, RECHECK_RECENT_MAX);
    for (const id of recent) {
      await this.pace();
      if (this.stopped || !this.o.db.isOpen) return;
      await this.o.ingest.refresh(id, { background: true });
    }
  }

  /**
   * A removed Gmail account: its progress goes (connected again, it is built again from its first page). Its walk, if one
   * is on a page, stops there: saved after the removal, its cursor (or "done") would skip the newest threads, or all of them.
   */
  forgetAccount(email: string) {
    const key = `build:gmail:${email}`;
    this.forgotten.set(key, (this.forgotten.get(key) ?? 0) + 1);
    this.noRetry(key);
    if (this.o.db.isOpen) this.o.db.setMeta(key, null);
    // It may have been the last one not built.
    this.finish();
  }

  /**
   * The account's changes were not told one by one (Inbox.rereadGmail): its window is walked again
   * from the start, and the threads not kept (new mail) are read. A walk of it under way stops without saving where it
   * was (its pages were listed before), and starts again at once.
   */
  rewalkAccount(email: string) {
    const key = `build:gmail:${email}`;
    this.rewalk.add(key);
    if (this.o.db.isOpen) this.o.db.setMeta(key, null);
    this.kick();
  }

  stop() {
    this.stopped = true;
    for (const r of this.retries.values()) clearTimeout(r.timer);
  }

  private progress(key: string): Progress {
    try {
      const v = JSON.parse(this.o.db.meta(key) ?? "null");
      if (v && typeof v === "object" && typeof v.done === "boolean" && (v.cursor === null || typeof v.cursor === "string")) return v;
    } catch {}
    return { cursor: null, done: false };
  }

  private save(key: string, p: Progress) {
    if (this.o.db.isOpen) this.o.db.setMeta(key, JSON.stringify(p));
  }

  private sources(): Source[] {
    const out: Source[] = [];
    const beeperPage = this.o.beeperPage;
    if (beeperPage)
      out.push({
        key: "build:beeper",
        walk: async (p) => {
          await this.o.beeperReady?.();
          if (this.stopped) return;
          await this.walk("build:beeper", p, async (cursor, ctx) => {
            const page = await beeperPage(cursor, ctx);
            return { items: page.items.map((c) => ({ chatID: c.id, chat: c })), next: page.next };
          });
        },
      });
    for (const g of this.o.gmail?.() ?? []) {
      const key = `build:gmail:${g.email}`;
      out.push({
        key,
        walk: (p) => {
          // The query is fixed when the walk starts: Gmail's page tokens belong to it.
          // A walk started with the older query (the whole inbox, any age) starts again with this one.
          const q = p.q?.startsWith("after:") ? p.q : `after:${Math.floor((this.now() - WINDOW_MS) / 1000)} -in:drafts`;
          if (q !== p.q) p = { cursor: null, done: false };
          return this.walk(key, { ...p, q }, async (cursor, ctx) => {
            const page = await g.threadIDs(q, cursor, ctx);
            return { items: page.ids.map((id) => ({ chatID: gmailChatID(g.email, id) })), next: page.next };
          });
        },
      });
    }
    return out;
  }

  /** One source's walk, and at once again when it was asked for meanwhile (to walk it again, or removed and connected again). */
  private async build(key: string) {
    if (this.walking.has(key)) return void this.walking.set(key, true);
    do {
      this.walking.set(key, false);
      this.rewalk.delete(key);
      // As it is now: a removed account is not walked, one connected again is walked with its new link.
      const s = this.sources().find((x) => x.key === key);
      const p = this.progress(key);
      if (!s || p.done || this.stopped || !this.o.db.isOpen) break;
      try {
        await s.walk(p);
        this.noRetry(key);
      } catch {
        this.o.log?.(`inbox: the first build of a source failed; trying again later`);
        this.retryLater(key);
      }
    } while (this.walking.get(key));
    this.walking.delete(key);
    this.finish();
  }

  private finish() {
    if (this.stopped || !this.o.db.isOpen || !this.done || this.o.db.meta("build.done")) return;
    this.o.db.setMeta("build.done", new Date(this.now()).toISOString());
    this.o.log?.(`inbox: first build done (${this.o.db.chatCount()} chats)`);
  }

  private retryLater(key: string) {
    if (this.stopped) return;
    const { failures, timer } = this.retries.get(key) ?? { failures: 0 };
    clearTimeout(timer);
    const wait = Math.min(this.o.maxRetryMs ?? 30 * 60_000, (this.o.retryMs ?? 60_000) * 2 ** failures);
    this.retries.set(key, { failures: failures + 1, timer: setTimeout(() => void this.build(key), wait) });
  }

  private noRetry(key: string) {
    clearTimeout(this.retries.get(key)?.timer);
    this.retries.delete(key);
  }

  private async pace() {
    await Bun.sleep(this.o.paceMs ?? 100);
    while (!this.stopped && (this.o.busy?.() || this.o.ingest.busy)) await Bun.sleep(50);
  }

  /**
   * Pages from `start` to the end; progress saved under `key` (null: not saved, recheck). True when it got to the end.
   * `read`: the chats it read are added to it.
   */
  private async walk(key: string | null, start: Progress, page: (cursor: string | null, ctx: RequestContext) => Promise<{ items: { chatID: string; chat?: ChatSummary }[]; next: string | null }>, read?: Set<string>): Promise<boolean> {
    let p = start;
    const gen = key ? this.forgotten.get(key) : undefined;
    // Stopped, forgotten (forgetAccount) or to be walked again from the start (rewalkAccount): this walk saves nothing more.
    const gone = () => this.stopped || (key !== null && (this.forgotten.get(key) !== gen || this.rewalk.has(key)));
    while (!p.done && !gone()) {
      await this.pace();
      const got = await page(p.cursor, { signal: AbortSignal.timeout(PAGE_TIMEOUT_MS), deadline: this.now() + PAGE_TIMEOUT_MS });
      for (const it of got.items) {
        if (gone() || !this.o.db.isOpen) return false;
        // As inbox.db keeps it now: the earlier items' reads waited, and events may have read this chat since the page came.
        const had = this.o.db.chat(it.chatID);
        if (it.chat) {
          if (!inWindow(it.chat, this.now())) {
            // Review (task #499): out of the window as listed, but inbox.db heard of newer activity since (a new message,
            // which may have unarchived it): the listing is older than inbox.db, so the chat is read, not removed.
            if (had && activityOf(had) > activityOf(it.chat)) {
              await this.pace();
              read?.add(it.chatID);
              await this.o.ingest.refresh(it.chatID, { background: true });
            } else if (had) this.o.ingest.removeChat(it.chatID);
            continue;
          }
          // Archived or unarchived with no new message (on the phone, while nobody listened) is a change too.
          if (had && had.lastActivity === it.chat.lastActivity && had.isArchived === it.chat.isArchived) continue;
        } else if (had) continue;
        await this.pace();
        read?.add(it.chatID);
        await this.o.ingest.refresh(it.chatID, { background: true });
      }
      if (gone()) return false;
      p = { ...p, cursor: got.next, done: got.next === null };
      if (key) this.save(key, p);
    }
    return p.done;
  }
}
