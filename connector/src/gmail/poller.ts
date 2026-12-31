// Live updates for Gmail: every GMAIL_POLL_INTERVAL_MS per account (GMAIL_POLL_ACTIVE_INTERVAL_MS
// while the owner has a J-Inbox page open), users.history.list from the last historyId, turned
// into the same metadata-only events the Beeper source sends (`message` upserted/deleted, `chat`
// upserted). The first poll of an account with no position kept (`stored`) only records where history
// starts; one with a position kept (a restart, a reconnect) reads on from it. A 404 (history too old) re-syncs:
// a fresh start point and a `chat` event for the newest threads, so open pages refetch, and inbox.db reads the
// account's threads again (rereadAccount: what changed meanwhile is in no history any more). So it does after a poll that
// finds more than BULK_THREADS threads changed with no new mail in them (task #625), with no event for each. An account
// that needs reconnecting is skipped until it is reconnected. The position moves on only when
// every event of the poll was handed to the cloud (send true); while the link is down (canSend
// false) nothing is polled, and the poll after the next welcome reads from the last position that
// was handed over, so a change is announced late rather than never. Task #499: handed over is not yet heard (a socket
// takes frames for a while after the path to the cloud died, until the heartbeat notices). With `delivery`, the position
// is kept on disk only once the cloud answered a ping sent right after the poll's events (a round trip later); if their
// socket ended unheard first, the next poll reads again from the last position known delivered, once: lost again, or
// refused by the cloud itself (it closes a connector that sends too many frames a minute, and the same burst would be
// refused alike), it moves on as before. An event announced twice is mostly harmless (pages read the thread again), but
// its new othersAt can end a snooze the owner set in between (the room's earlyReturn): hence kept at once when heard.
// A poll reads at most MAX_HISTORY_PAGES pages: with more history than that, the position moves to the last record read
// and the next poll reads on.
import { hasOtherOwnAddresses } from "./own.ts";
import { GMAIL_POLL_ACTIVE_INTERVAL_MS, GMAIL_POLL_INTERVAL_MS, MAX_EVENT_IDS, eventFrame, gmailChatID, parse, type EventFrame } from "@j-inbox/protocol";
import type { DeliveryOutcome } from "../cloud-link.ts";
import type { GmailSource } from "./source.ts";

export type PollerOptions = {
  sources: () => GmailSource[];
  /** Hand an event over: false when there is no connected link to send it on (CloudLink sendEvent: true for one over its limit a minute). */
  send: (f: EventFrame) => boolean;
  /** False while the cloud link is down: accounts are not polled (only a first start point is taken); pollAll after the welcome catches up. */
  canSend?: () => boolean;
  intervalMs?: number;
  /** While someone watches (setActive(true)). Default GMAIL_POLL_ACTIVE_INTERVAL_MS, never slower than intervalMs. */
  activeIntervalMs?: number;
  /** Threads announced after a history reset. */
  resyncThreads?: number;
  log?: (msg: string, fields?: Record<string, string | number | boolean | null>) => void;
  /** Accounts not to poll (reconnect required). */
  skip?: (email: string) => boolean;
  /** An account's position as kept on disk (gmail.json), read when this process has none; `keep` writes it whenever it moves. Without them: memory only. */
  stored?: (email: string) => string | undefined;
  keep?: (email: string, historyId: string) => void;
  /**
   * Task #499: what became of what `send` handed over (CloudLink afterSent): called right after a poll's events, `done`
   * once it is known (DeliveryOutcome). Without it: handed over counts as delivered.
   */
  delivery?: { afterSent: (done: (o: DeliveryOutcome) => void) => void };
  /**
   * inbox.db reads the account's threads again (Inbox.rereadGmail), for changes no event names: the account's history
   * expired (the resync's events name only the newest inbox threads, for open pages), or a poll found more than
   * BULK_THREADS changed. Called before the position moves past them, so a restart in between only finds them again.
   */
  rereadAccount?: (email: string) => void;
  /**
   * Task #645: the threads (chat ids) a draft was put in and is still in, and nothing else changed in: inbox.db reads those
   * it keeps without a draft's mark again (Inbox.draftsAdded). Never an event: a draft is no new mail, and a save, a new draft
   * in the old one's place, is told here too. Called before the position moves past them, as rereadAccount is.
   */
  draftsAdded?: (chatIDs: string[]) => void;
  /** The clock of `current` (tests). */
  now?: () => number;
};

const MAX_HISTORY_PAGES = 10;
/**
 * Task #625 (a hosted inbox, 2026-12-26: its link closed with 4400 for eight minutes): with more threads than this changed in
 * one poll and no new mail in them (someone marked years of mail read, archived or deleted it), no event names each: up to
 * 5,000 a poll went to the cloud, which closes a link with more than 6,000 frames a minute, and inbox.db read each of them
 * (about 12 a second), before the next new message of any app, though it keeps only the last 30 days. It reads what it
 * keeps of the account again instead (rereadAccount), behind everything else.
 */
export const BULK_THREADS = 500;
/** Task #508 (HAC-231): a read of an account's history that started at most this long before counts as now (`current`). */
export const GMAIL_CURRENT_MS = 2_000;

type Batch = { from: string; to: string };
/** A poll's outcome: `n` events sent; `read`: its whole history was read, as of `from` (when the poll started). */
type Read = { n: number; read: boolean; from: number };

const SENDER_RANK = { self: 0, unknown: 1, others: 2 } as const;

export class GmailPoller {
  private historyIds = new Map<string, string>();
  /**
   * Task #499: accounts whose position moved past events not known delivered yet: the last position known delivered (`from`)
   * and where the last poll that sent events left it (`to`). One per account: the latest poll's, waiting for its outcome.
   */
  private unconfirmed = new Map<string, Batch>();
  /** Task #499: the `from` an account's lost events were already read again from: lost again, it moves on. */
  private replayed = new Map<string, string>();
  private timer?: ReturnType<typeof setInterval>;
  private running: Promise<void> | null = null;
  private active = false;
  /** Task #508: an account's poll in progress (the timer's round and `current` share it), and when the last one that read its whole history started. */
  private reads = new Map<string, Promise<Read>>();
  private readAt = new Map<string, number>();
  /** Task #645: the drafts an account's last poll with changes found added and not deleted since, per thread, and where in its history that poll ended. */
  private draftsAt = new Map<string, { at: string; kept: Map<string, Set<string>> }>();

  constructor(private readonly o: PollerOptions) {}

  /** The interval in use now. */
  get intervalMs(): number {
    const idle = this.o.intervalMs ?? GMAIL_POLL_INTERVAL_MS;
    return this.active ? Math.min(idle, this.o.activeIntervalMs ?? GMAIL_POLL_ACTIVE_INTERVAL_MS) : idle;
  }

  start() {
    if (this.timer) return;
    void this.pollAll();
    this.schedule();
  }

  private schedule() {
    clearInterval(this.timer);
    this.timer = setInterval(() => void this.pollAll(), this.intervalMs);
  }

  stop() {
    clearInterval(this.timer);
    this.timer = undefined;
  }

  /** Someone has a J-Inbox page open (the cloud's viewers count > 0): poll faster, and at once when that starts. */
  setActive(active: boolean) {
    if (active === this.active) return;
    this.active = active;
    if (!this.timer) return;
    this.schedule();
    if (active) void this.pollAll();
  }

  /** Forget an account's position (removed: what was kept on disk went with the account). */
  forget(email: string) {
    this.readAt.delete(email);
    this.historyIds.delete(email);
    this.unconfirmed.delete(email);
    this.replayed.delete(email);
    this.draftsAt.delete(email);
  }

  /**
   * How far an account's history was read: this process's, else the one kept on disk. Bug hunt, 2026-11-16: the position
   * was in memory only, so after a restart (an update, a reboot, a hosted image move) or a reconnect it started again at
   * "now", and a reply on a kept thread, or a read or an archive done elsewhere meanwhile, never reached inbox.db: the
   * replica kept the old preview and unread count. A kept position Gmail finds too old is a 404, which re-syncs as before.
   */
  private positionOf(email: string): string | undefined {
    let id = this.historyIds.get(email);
    if (id === undefined && (id = this.o.stored?.(email)) !== undefined) this.historyIds.set(email, id);
    return id;
  }

  /** `sent`: events went out for the changes up to historyId (with `delivery`, not kept on disk until they are known delivered). */
  private moveTo(email: string, historyId: string, sent = false) {
    const before = this.historyIds.get(email);
    this.historyIds.set(email, historyId);
    const d = this.o.delivery;
    if (!d) return void this.o.keep?.(email, historyId);
    const u = this.unconfirmed.get(email);
    if (sent && before !== undefined) {
      const batch: Batch = { from: u?.from ?? before, to: historyId };
      this.unconfirmed.set(email, batch);
      d.afterSent((o) => this.settle(email, batch, o));
    } else if (!u) this.o.keep?.(email, historyId);
    // else: nothing to announce up to here, kept with the events still waiting.
  }

  /**
   * Task #499: what became of a poll's events. Heard: the position is kept on disk now. Lost (their socket ended unheard):
   * read again from the last position known delivered, once. Lost again, or refused (the cloud closed the socket refusing
   * what it read, e.g. too many frames a minute: the same events again would only be refused again): kept, and on from there.
   * A poll in progress meanwhile (started from the position this moves back) does not move on (poll's own check).
   */
  private settle(email: string, batch: Batch, o: DeliveryOutcome) {
    const u = this.unconfirmed.get(email);
    if (u !== batch) {
      // An earlier poll's events, a later poll's still waiting on the same socket (pings are answered in order): heard, they
      // are delivered; otherwise the later poll's outcome follows at once and says it all. Forgotten (u undefined): nothing.
      if (u && o === "heard") {
        u.from = batch.to;
        this.replayed.delete(email);
        this.o.keep?.(email, batch.to);
      }
      return;
    }
    this.unconfirmed.delete(email);
    if (o === "heard") {
      this.replayed.delete(email);
      return void this.o.keep?.(email, this.historyIds.get(email)!);
    }
    if (o === "lost" && this.replayed.get(email) !== batch.from) {
      this.replayed.set(email, batch.from);
      this.historyIds.set(email, batch.from);
      return void this.o.log?.("gmail: changes sent on a link that then dropped unheard; reading them again");
    }
    this.o.log?.(o === "refused" ? "gmail: the cloud refused the link after these changes; moving on without sending them again" : "gmail: changes read again were lost again; moving on");
    this.o.keep?.(email, this.historyIds.get(email)!);
  }

  /** One round over every account (concurrent callers share it). */
  pollAll(): Promise<void> {
    this.running ??= (async () => {
      for (const s of this.o.sources()) {
        // Link down: only find where history starts (nothing to send for that); the rest waits for the welcome.
        if (this.o.canSend && !this.o.canSend() && this.positionOf(s.email) !== undefined) continue;
        if (this.o.skip?.(s.email)) continue;
        try {
          await this.poll(s);
        } catch {
          // a failed round is retried at the next tick
        }
      }
    })().finally(() => {
      this.running = null;
    });
    return this.running;
  }

  /** True when the event went out (an invalid one is skipped: it can never go out). */
  private emit(f: EventFrame): boolean {
    if (!parse(eventFrame, f).ok) return true;
    return this.o.send(f);
  }

  private async resync(s: GmailSource) {
    // Task #508: history lost: anything may have changed.
    s.historyChanged?.();
    const p = await s.profile({});
    if (!p.ok) return;
    const r = await s.client.get(s.client.path(["threads"], { q: "in:inbox", maxResults: String(this.o.resyncThreads ?? 20) }));
    // Gmail leaves `threads` out when the inbox is empty: that is an answer too (or no change would be heard of again).
    if (!r.ok || !r.body || !(r.body.threads === undefined || Array.isArray(r.body.threads))) return;
    const ts = new Date().toISOString();
    let all = true;
    for (const t of r.body.threads ?? []) if (typeof t?.id === "string" && /^[A-Za-z0-9]{1,64}$/.test(t.id)) all = this.emit({ type: "event", kind: "chat", op: "upserted", chatID: gmailChatID(s.email, t.id), ts }) && all;
    // Only once the cloud has heard: else the next poll finds the old position too old and re-syncs again.
    if (!all) return;
    // Archived, read or deleted elsewhere meanwhile, and new mail past those threads: never in history now.
    this.reread(s.email);
    this.moveTo(s.email, p.data.historyId, true);
  }

  /** Task #499 review: trouble with inbox.db there must not stop this account's polling: the position moves on regardless. */
  private reread(email: string) {
    try {
      this.o.rereadAccount?.(email);
    } catch {
      this.o.log?.("gmail: could not start reading an account's threads again");
    }
  }

  /** Task #645: as reread: trouble with inbox.db never stops the polling. */
  private drafted(chatIDs: string[]) {
    if (!chatIDs.length) return;
    try {
      this.o.draftsAdded?.(chatIDs);
    } catch {
      this.o.log?.("gmail: could not have the threads with a new draft read again");
    }
  }

  /**
   * Task #508 (HAC-231): whether nothing changed in an account's mail that was not heard of yet, asked now (agent-copy.ts,
   * before an agent's repeat is answered from a copy: Gmail tells of nothing as it happens, a poll finds it). Its history is
   * read at once, the poll's own way, so a change does what a poll's does (historyChanged, the events). The timer's poll and
   * these share one read an account at a time; a read that started at most GMAIL_CURRENT_MS before the question counts
   * (one in progress, or done). False when it cannot be known: an account not polled (reconnect required, paused: still
   * listed, never polled), none read yet, the link down, or the read failed.
   */
  async current(email: string): Promise<boolean> {
    const s = this.o.sources().find((x) => x.email === email);
    if (!s || this.o.skip?.(email) || (this.o.canSend && !this.o.canSend()) || this.positionOf(email) === undefined) return false;
    const asked = this.now();
    const at = this.readAt.get(email);
    if (at !== undefined && asked - at <= GMAIL_CURRENT_MS) return true;
    try {
      const r = await this.read(s);
      return r.read && asked - r.from <= GMAIL_CURRENT_MS;
    } catch {
      return false;
    }
  }

  private now(): number {
    return (this.o.now ?? Date.now)();
  }

  async poll(s: GmailSource): Promise<number> {
    return (await this.read(s)).n;
  }

  /** One poll of an account at a time: whoever asks meanwhile shares it. */
  private read(s: GmailSource): Promise<Read> {
    const have = this.reads.get(s.email);
    if (have) return have;
    const p = this.pollOnce(s).finally(() => this.reads.delete(s.email));
    this.reads.set(s.email, p);
    return p;
  }

  private async pollOnce(s: GmailSource): Promise<Read> {
    const from = this.now();
    const start = this.positionOf(s.email);
    if (start === undefined) {
      const p = await s.profile({});
      if (p.ok) this.moveTo(s.email, p.data.historyId);
      return { n: 0, read: false, from };
    }
    const added = new Map<string, Set<string>>();
    // Per thread with added mail: someone else wrote (no SENT label), only the owner did, or unknown (no labels).
    const senders = new Map<string, "others" | "self" | "unknown">();
    const deleted = new Map<string, Set<string>>();
    const touched = new Set<string>();
    // Drafts by message id, per thread: added and not deleted since (`kept`), those deleted, and the threads a draft went from.
    const drafts = { kept: new Map<string, Set<string>>(), deleted: new Set<string>(), wentFrom: new Set<string>() };
    // Those the poll that ended right where this one starts found added (not after a resync or a replay: other history).
    const at = this.draftsAt.get(s.email);
    const before = at?.at === start ? at.kept : null;
    let pageToken: string | undefined;
    let latest = start;
    // The last history record read: as far as this poll really got.
    let last: string | undefined;
    for (let page = 0; page < MAX_HISTORY_PAGES; page++) {
      const r = await s.client.get(s.client.path(["history"], { startHistoryId: start, maxResults: "500", pageToken }));
      if (!r.ok) {
        if (r.error.code === "NOT_FOUND") {
          this.o.log?.("gmail: history expired, re-syncing");
          await this.resync(s);
        }
        return { n: 0, read: false, from };
      }
      const body = r.body ?? {};
      if (typeof body.historyId === "string" && /^\d{1,20}$/.test(body.historyId)) latest = body.historyId;
      for (const rec of Array.isArray(body.history) ? body.history : []) {
        if (typeof rec?.id === "string" && /^\d{1,20}$/.test(rec.id)) last = rec.id;
        const note = (list: unknown, into: Map<string, Set<string>> | null) => {
          if (!Array.isArray(list)) return;
          for (const x of list) {
            const m = x?.message;
            if (typeof m?.id !== "string" || typeof m?.threadId !== "string" || !/^[A-Za-z0-9]{1,64}$/.test(m.id) || !/^[A-Za-z0-9]{1,64}$/.test(m.threadId)) continue;
            // Drafts are the owner's unsent text: never announced (inbox.db alone hears of one: draftsAdded).
            if (Array.isArray(m.labelIds) && m.labelIds.includes("DRAFT")) {
              if (into === added) drafts.kept.set(m.threadId, (drafts.kept.get(m.threadId) ?? new Set<string>()).add(m.id));
              if (into === deleted) {
                drafts.kept.get(m.threadId)?.delete(m.id);
                drafts.deleted.add(m.id);
                drafts.wentFrom.add(m.threadId);
              }
              continue;
            }
            touched.add(m.threadId);
            if (into) {
              const set = into.get(m.threadId) ?? new Set<string>();
              set.add(m.id);
              into.set(m.threadId, set);
            }
            if (into === added) {
              // No SENT label may still be the owner's, from another of their mailboxes: then only a read can tell.
              const who = !Array.isArray(m.labelIds) ? "unknown" : m.labelIds.includes("SENT") ? "self" : hasOtherOwnAddresses(s.email) ? "unknown" : "others";
              const was = senders.get(m.threadId);
              if (was === undefined || SENDER_RANK[who] > SENDER_RANK[was]) senders.set(m.threadId, who);
            }
          }
        };
        note(rec?.messagesAdded, added);
        note(rec?.messagesDeleted, deleted);
        note(rec?.labelsAdded, null);
        note(rec?.labelsRemoved, null);
      }
      pageToken = typeof body.nextPageToken === "string" && body.nextPageToken ? body.nextPageToken : undefined;
      if (!pageToken) break;
    }
    // A draft sent or discarded: its thread is read again, for a new email's draft was all of it (Gmail gives the sent one a
    // thread of its own) and its row stayed in All mail, opening nothing. Not for a save, which puts a new draft in its place:
    // in this poll, or in the one before when a poll came between the two (task #645: that announced a plain save, and gave a
    // new email's draft a row).
    const stays = (threadId: string) => !!drafts.kept.get(threadId)?.size || [...(before?.get(threadId) ?? [])].some((id) => !drafts.deleted.has(id));
    for (const threadId of drafts.wentFrom) if (!stays(threadId)) touched.add(threadId);
    // More history than a poll reads (bug hunt, 2026-11-16): the position used to jump to the mailbox's current id all the
    // same, so with more than MAX_HISTORY_PAGES pages between two polls (about 5,000 records: a long sleep, a big import)
    // the rest was never announced. Only as far as was read; the next poll reads on from there. Records always carry
    // their id; were one page ever without, the old jump stands rather than the same pages read again for ever.
    if (pageToken && last !== undefined) latest = last;
    // Task #508 (hachi's review): the mail changed (here or anywhere): the Gmail listings kept for lists' next pages go.
    if (latest !== start || touched.size) s.historyChanged?.();
    // Task #508 (HAC-231): read to the end (no page left for the next poll): the mail as of `from` (current).
    const whole = !pageToken;
    if (whole && from > (this.readAt.get(s.email) ?? -Infinity)) this.readAt.set(s.email, from);
    const ts = new Date().toISOString();
    let n = 0;
    let all = true;
    const bulk = !!this.o.rereadAccount && [...touched].filter((id) => !added.has(id)).length > BULK_THREADS;
    for (const [op, map] of [["upserted", added], ["deleted", bulk ? new Map<string, Set<string>>() : deleted]] as const)
      for (const [threadId, set] of map) {
        const ids = [...set];
        for (let i = 0; i < ids.length; i += MAX_EVENT_IDS) {
          // othersAt (snooze's early return): Gmail history has no times, and added mail is new: the poll's time.
          const who = op === "upserted" ? senders.get(threadId) : undefined;
          const othersAt = who === "others" ? ts : who === "self" ? null : undefined;
          if (this.emit({ type: "event", kind: "message", op, chatID: gmailChatID(s.email, threadId), messageIDs: ids.slice(i, i + MAX_EVENT_IDS), ts, ...(othersAt !== undefined ? { othersAt } : {}) })) n++;
          else all = false;
        }
      }
    for (const threadId of bulk ? added.keys() : touched) {
      if (this.emit({ type: "event", kind: "chat", op: "upserted", chatID: gmailChatID(s.email, threadId), ts })) n++;
      else all = false;
    }
    // Handed over: next time from here. Not (the link dropped meanwhile): the same changes again next time.
    if (all && this.historyIds.get(s.email) === start) {
      if (bulk) this.reread(s.email);
      this.drafted([...drafts.kept].filter(([threadId, ids]) => ids.size && !touched.has(threadId)).map(([threadId]) => gmailChatID(s.email, threadId)));
      if (latest !== start) this.draftsAt.set(s.email, { at: latest, kept: drafts.kept });
      this.moveTo(s.email, latest, n > 0);
    }
    return { n, read: whole, from };
  }
}
