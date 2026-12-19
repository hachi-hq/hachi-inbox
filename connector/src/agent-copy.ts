// Task #508 (HAC-231): an agent's unread count walks the unread list's pages one after another (the cloud's walkUnread and
// agentList, room.ts agentPager), and agents ask the same again within a minute, two or three times a question, while each
// page costs about 0.3 s here whatever its size. Those repeats are answered from a copy of the answer kept in this
// connector, where the messages already are (no message content is ever kept in Hachi's cloud). The copy:
//   - is in memory only: never on disk, never logged, never sent anywhere but as the answer it is;
//   - is for an agent's list_chats and unread_summary only (the req's caller); the owner's page is always answered fresh;
//   - is keyed by the action and all its params (canonical JSON, hashed): another cursor, limit or list mark is another key;
//   - is used at most AGENT_COPY_MS after its answer's work began, and only when nothing changed since then: one change
//     count (`changed()`) for everything that may change what a list answers (every event of the chat event socket, its
//     drops and subscriptions; Gmail's writes, history and accounts; Outlook's mailbox store and accounts; every write
//     action, before and after; every event the connector sends). A change during the work keeps it from being kept;
//   - is used only while the chat event socket is subscribed (`live`): without it nothing says a chat changed, so a copy
//     from before it went is not used after it is back either;
//   - is used only once Gmail is known current (`confirm`): Gmail tells of nothing as it happens (a poll finds it), so
//     before a copy is used every Gmail account's history is read at once, the poller's way (a change there counts as one
//     here), or was by a read begun at most GMAIL_CURRENT_MS before; not known (a read failed, an account not polled):
//     worked out afresh;
//   - keeps only whole answers: none with failedSources (a source that failed may answer next time), no errors;
//   - is bounded: AGENT_COPY_ENTRIES answers, AGENT_COPY_BYTES together (as held: two bytes a character), the newest kept;
//     expired ones go by a timer.
// Known limit: a copied page's cursor may name a cursor handle kept elsewhere (Outlook's reader, merge.ts: 32 each, oldest
// out first) that 32 or more pages worked out since have pushed out; its next page is then refused as a fresh one's would be,
// and that refusal ends every copy (asked again, the walk is fresh). Outlook pages read straight from Microsoft Graph (deeper
// than the mail kept here) are not asked about first as Gmail's are: a change made there shows within the minute at most.
// A copied answer does what a fresh one does for its caller: the media URLs it carries are allowed again for get_media
// (only those the answer itself was allowed: `assets.has` when it is kept, never a URL-like text of a message).
import { createHash } from "node:crypto";
import { MAX_URL_LENGTH } from "@j-inbox/protocol";
import type { RequestContext } from "./actions.ts";
import type { DispatchResult } from "./dispatcher.ts";

export const AGENT_COPY_MS = 60_000;
export const AGENT_COPY_ENTRIES = 32;
export const AGENT_COPY_BYTES = 8 * 1024 * 1024;
/** The longest a copy waits for `confirm` (a Gmail read that hangs): past that, worked out afresh; the check goes on, and a change it finds still counts. */
export const AGENT_CONFIRM_MS = 2_000;

/** The actions an agent's repeat is answered from the copy for. */
const COPIED: ReadonlySet<string> = new Set(["list_chats", "unread_summary"]);
/** Reads that may change what a list answers all the same: a chat app's sign-in finishing while the owner's page polls it (a new account's chats). */
const CHANGING_READS: ReadonlySet<string> = new Set(["chat_login_poll"]);

/** A request's context as the cloud link gives it: who asked (the req's caller type; none from a cloud that does not say). */
export type CallerContext = RequestContext & { caller?: "human" | "agent" };

/** The dispatcher as the cloud link uses it. */
export type Dispatch = {
  dispatch(action: string, params: unknown, ctx?: RequestContext): Promise<DispatchResult>;
  isWrite(action: string): boolean;
};

type Entry = { gen: number; at: number; json: string; bytes: number; urls: string[] };

export type AgentCopyOptions = {
  /** Whether the chat event socket is subscribed now (events.ts BeeperEventStream.connected). */
  live: () => boolean;
  /** The get_media allowlist: a copied answer's URLs are allowed again, as a fresh answer's are. */
  assets?: { has(url: string): boolean; add(url: string): void };
  /**
   * Whether what was last heard of is all there is, asked before a copy is used (service.ts: every Gmail account's history
   * read now, GmailService.current). False or failing: the answer is worked out afresh.
   */
  confirm?: () => Promise<boolean>;
  now?: () => number;
  /** Tests only: other bounds. */
  limits?: { ms?: number; entries?: number; bytes?: number; confirmMs?: number };
};

/** Canonical JSON: object keys sorted at every level, so the same params in another order are the same key. */
function canonical(v: unknown): unknown {
  if (Array.isArray(v)) return v.map(canonical);
  if (v && typeof v === "object") return Object.fromEntries(Object.keys(v).sort().map((k) => [k, canonical((v as Record<string, unknown>)[k])]));
  return v;
}

const hasCursor = (params: unknown) => !!params && typeof params === "object" && typeof (params as { cursor?: unknown }).cursor === "string";

const keyOf = (action: string, params: unknown) => createHash("sha256").update(`${action}\u0000${JSON.stringify(canonical(params ?? {}))}`).digest("hex");

/** The strings in an answer get_media serves now (the answer's own media URLs, allowed when it was made). */
function allowedURLs(data: unknown, assets: AgentCopyOptions["assets"]): string[] {
  if (!assets) return [];
  const out = new Set<string>();
  const walk = (v: unknown) => {
    if (typeof v === "string") {
      if (v.length <= MAX_URL_LENGTH && v.includes("://") && assets.has(v)) out.add(v);
    } else if (Array.isArray(v)) for (const x of v) walk(x);
    else if (v && typeof v === "object") for (const x of Object.values(v)) walk(x);
  };
  walk(data);
  return [...out];
}

export class AgentCopy {
  private gen = 0;
  private entries = new Map<string, Entry>();
  private bytes = 0;
  private timer?: ReturnType<typeof setTimeout>;
  /** A `confirm` that outlasted its wait, until it ends. */
  private slow?: Promise<unknown>;
  private readonly now: () => number;
  private readonly ms: number;
  private readonly maxEntries: number;
  private readonly maxBytes: number;

  constructor(private readonly o: AgentCopyOptions) {
    this.now = o.now ?? Date.now;
    this.ms = o.limits?.ms ?? AGENT_COPY_MS;
    this.maxEntries = o.limits?.entries ?? AGENT_COPY_ENTRIES;
    this.maxBytes = o.limits?.bytes ?? AGENT_COPY_BYTES;
  }

  /** The change count (tests). */
  get generation(): number {
    return this.gen;
  }

  /** How many answers are kept, and their size together (tests). */
  get size(): { entries: number; bytes: number } {
    return { entries: this.entries.size, bytes: this.bytes };
  }

  /** Something may have changed what a list answers: every copy goes, and none whose work began before is kept. */
  changed(): void {
    this.gen++;
    this.clear();
  }

  /** The dispatcher the cloud link uses: the copy in front of `inner`. */
  serve(inner: Dispatch): Dispatch {
    return {
      isWrite: (action) => inner.isWrite(action),
      dispatch: async (action, params, ctx = {}) => {
        if (inner.isWrite(action) || CHANGING_READS.has(action)) {
          this.changed();
          try {
            return await inner.dispatch(action, params, ctx);
          } finally {
            this.changed();
          }
        }
        if (!COPIED.has(action) || (ctx as CallerContext).caller !== "agent") return inner.dispatch(action, params, ctx);
        const key = keyOf(action, params);
        const kept = await this.take(key);
        if (kept) return kept;
        const gen = this.gen;
        const at = this.now();
        const r = await inner.dispatch(action, params, ctx);
        if (r.kind === "res" && r.ok) this.keep(key, gen, at, r.data);
        // Task #508 (review): a next page refused (its cursor's handle pushed out while a copied page still named it, the
        // known limit above): every copy goes, so the walk asked again from the start gets fresh pages and fresh handles,
        // not the same copied pages and the same refusal for the rest of the minute.
        else if (r.kind === "res" && hasCursor(params)) this.changed();
        return r;
      },
    };
  }

  private async take(key: string): Promise<DispatchResult | null> {
    // No socket, nothing says a chat changed meanwhile: no copy from before is used again, none made now is kept.
    if (!this.o.live()) {
      this.changed();
      return null;
    }
    this.sweep();
    if (!this.usable(key)) return null;
    if (this.o.confirm) {
      // Task #508 (review): a check that outlasted its wait is still out (a slow Gmail): not waited for again until it
      // ends, so a walk's pages each cost a fresh answer's time, not that and the wait too.
      if (this.slow) return null;
      // Task #508 (HAC-231, review): what nothing tells of as it happens (Gmail) is asked first; a change it finds counts.
      const gen = this.gen;
      const check = Promise.resolve()
        .then(() => this.o.confirm!())
        .catch(() => false);
      let timer: ReturnType<typeof setTimeout> | undefined;
      const ok = await Promise.race([check, new Promise<"late">((r) => (timer = setTimeout(() => r("late"), this.o.limits?.confirmMs ?? AGENT_CONFIRM_MS)))]);
      clearTimeout(timer);
      if (ok === "late") {
        const slow: Promise<unknown> = check.finally(() => {
          if (this.slow === slow) this.slow = undefined;
        });
        this.slow = slow;
        return null;
      }
      if (!ok || gen !== this.gen || !this.o.live()) return null;
    }
    const e = this.usable(key);
    if (!e) return null;
    for (const u of e.urls) this.o.assets?.add(u);
    return { kind: "res", ok: true, data: JSON.parse(e.json) };
  }

  private usable(key: string): Entry | undefined {
    const e = this.entries.get(key);
    return e && e.gen === this.gen && this.now() - e.at < this.ms ? e : undefined;
  }

  private keep(key: string, gen: number, at: number, data: unknown) {
    // Something changed while it was worked out, or nothing would say it changes: not kept.
    if (gen !== this.gen || !this.o.live()) return;
    if (data && typeof data === "object" && (data as { failedSources?: unknown }).failedSources !== undefined) return;
    const json = JSON.stringify(data);
    const urls = allowedURLs(data, this.o.assets);
    // Task #508 (review): its size in memory: a JS string's UTF-16 code units, two bytes each (UTF-8 undercounts ASCII by
    // half); the media URLs kept beside it too.
    const bytes = (json.length + urls.reduce((n, u) => n + u.length, 0)) * 2;
    if (bytes > this.maxBytes) return;
    this.drop(key);
    while (this.entries.size && (this.entries.size >= this.maxEntries || this.bytes + bytes > this.maxBytes)) this.drop(this.entries.keys().next().value!);
    this.entries.set(key, { gen, at, json, bytes, urls });
    this.bytes += bytes;
    this.arm();
  }

  private drop(key: string) {
    const e = this.entries.get(key);
    if (!e) return;
    this.entries.delete(key);
    this.bytes -= e.bytes;
  }

  private clear() {
    this.entries.clear();
    this.bytes = 0;
    clearTimeout(this.timer);
    this.timer = undefined;
  }

  /** Expired answers go (their text is not kept a moment longer than it may be used). */
  private sweep() {
    const now = this.now();
    for (const [k, e] of this.entries) if (now - e.at >= this.ms) this.drop(k);
  }

  /** A timer, not the next request: what nobody asks for again still goes when its time is up. */
  private arm() {
    if (this.timer || !this.entries.size) return;
    const first = Math.min(...[...this.entries.values()].map((e) => e.at));
    this.timer = setTimeout(() => {
      this.timer = undefined;
      this.sweep();
      this.arm();
    }, Math.max(1, first + this.ms - this.now()));
    this.timer.unref?.();
  }
}
