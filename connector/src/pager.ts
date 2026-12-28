// Connector-side paging over Beeper pages (protocol README "Filtered paging" and "Big pages").
// Beeper has no network/pinned filter and returns pages of its own size, so the connector walks
// Beeper pages (cursor + direction=before), keeps what matches, and hands out its own cursor:
// "j2." + base64url(JSON {b: Beeper cursor of the page, k: hash of the last item's key, s: hash of
// the scope (action + chat or filters)}). Resuming refetches page b and continues right after
// item k, so no item is skipped. Hashing k keeps the cursor small whatever the id length.
import { createHash } from "node:crypto";
import { LIST_SCAN_BUDGET_MS, LIST_SCAN_MAX_PAGES, MAX_CURSOR_LENGTH, MAX_REQUEST_ID_LENGTH, encodeFrame } from "@j-inbox/protocol";

export type BeeperPage<T> = { items: T[]; hasMore: boolean; oldestCursor: string | null };
/** k is keyHash(item key), never the raw key. */
export type PagerCursor = { b: string | null; k: string | null };

const PREFIX = "j2.";

/** The Beeper cursor cannot be wrapped within MAX_CURSOR_LENGTH: answer TOO_LARGE (not retryable). */
export class CursorTooLong extends Error {
  constructor() {
    super("cursor too long");
  }
}
/** The item a cursor points after is gone from the newest pages: answer BAD_PARAMS, reload from the top. */
export class CursorExpired extends Error {
  constructor() {
    super("cursor expired");
  }
}

const shortHash = (s: string, bytes: number) => createHash("sha256").update(s).digest().subarray(0, bytes).toString("base64url");
export const keyHash = (key: string): string => shortHash(key, 12);
const scopeHash = (scope: string): string => shortHash(scope, 9);

function toB64url(text: string): string {
  let bin = "";
  for (const byte of new TextEncoder().encode(text)) bin += String.fromCharCode(byte);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function fromB64url(s: string): string {
  const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/"));
  return new TextDecoder("utf-8", { fatal: true }).decode(Uint8Array.from(bin, (c) => c.charCodeAt(0)));
}

export function encodePagerCursor(c: PagerCursor, scope: string): string {
  const s = PREFIX + toB64url(JSON.stringify({ b: c.b, k: c.k, s: scopeHash(scope) }));
  if (s.length > MAX_CURSOR_LENGTH) throw new CursorTooLong();
  return s;
}

/** null for anything that is not a cursor this connector minted for this scope (answer BAD_PARAMS). */
export function decodePagerCursor(s: string, scope: string): PagerCursor | null {
  if (typeof s !== "string" || !s.startsWith(PREFIX) || s.length > MAX_CURSOR_LENGTH) return null;
  try {
    const v = JSON.parse(fromB64url(s.slice(PREFIX.length)));
    if (typeof v !== "object" || v === null || Array.isArray(v)) return null;
    const keys = Object.keys(v).sort();
    if (keys.length !== 3 || keys[0] !== "b" || keys[1] !== "k" || keys[2] !== "s") return null;
    if (v.s !== scopeHash(scope)) return null;
    const okField = (x: unknown) => x === null || (typeof x === "string" && x.length > 0);
    return okField(v.b) && okField(v.k) ? { b: v.b, k: v.k } : null;
  } catch {
    return null;
  }
}

export type CollectOptions<T> = {
  cursor: PagerCursor | null;
  limit: number;
  /** Fetch one Beeper page; items in walk order (newest first). `kept`: there are items already, which the answer has without this page too. */
  fetchPage: (beeperCursor: string | null, kept: boolean) => Promise<BeeperPage<T>>;
  keep: (item: T) => boolean;
  keyOf: (item: T) => string;
  budgetMs?: number;
  maxPages?: number;
  now?: () => number;
  /** The request's cancel/deadline signal: checked before every page. */
  signal?: AbortSignal;
  /** Epoch ms (same clock as `now`) by which the request must be answered; scanning stops before it. */
  deadline?: number;
  /** An item's time (epoch ms) in the walk order; with it, a scan cut short reports `horizon`. */
  timeOf?: (item: T) => number;
  /**
   * Task #508 (HAC-231, review): once `items` are kept, no further page past `ms` from the start: a page bigger than a
   * caller's (pageLimit) of a list that is filtered here, page by page, takes about what a caller's page would, not the whole
   * budget, and says how far it looked (hasMore, horizon), as a scan cut short for time does.
   *
   * Task #508 (review of audit inbox-1): `also`, an item `keep` left out that counts towards `items` all the same (a chat its
   * own read mark left out, list_chats skipReadChats): the scan stops at the page it would have stopped at without the marks,
   * with fewer items, and its cursor goes on after the last item it looked at.
   */
  enough?: { items: number; ms: number; also?: (item: T) => boolean };
};

/** The request was cancelled or its deadline passed: answer TIMEOUT. */
export class RequestAborted extends Error {
  constructor() {
    super("request aborted");
  }
}

export type Collected<T> = {
  items: T[];
  /** after[i]: the cursor that resumes right after items[i]. */
  after: PagerCursor[];
  /** More may exist beyond what was scanned. */
  hasMore: boolean;
  /** Where the next call should start when every collected item is returned. */
  resume: PagerCursor | null;
  /**
   * Set when the scan stopped for time or pages, or at a page that failed (with `timeOf`): the time of the last item looked
   * at. Items not scanned yet are on older pages, so (newest first) at or before it.
   */
  horizon?: number;
};

export async function collect<T>(o: CollectOptions<T>): Promise<Collected<T>> {
  const now = o.now ?? Date.now;
  const budget = o.budgetMs ?? LIST_SCAN_BUDGET_MS;
  const maxPages = o.maxPages ?? LIST_SCAN_MAX_PAGES;
  const t0 = now();
  const outOfTime = () => now() - t0 >= budget || (o.deadline !== undefined && now() >= o.deadline);
  let also = 0;
  const enough = () => o.enough !== undefined && items.length + also >= o.enough.items && now() - t0 >= o.enough.ms;
  let b = o.cursor?.b ?? null;
  let skipTo = o.cursor?.k ?? null;
  // A cursor minted on the newest page (b null) points into a page that new items keep pushing
  // down: walk older pages until the anchor shows up. On an older page (b set) the page itself is
  // stable; if the anchor vanished (deleted, moved to the top) restart that page: may repeat,
  // never skips, never jumps to newer items.
  const seekFromHead = skipTo !== null && b === null;
  const items: T[] = [];
  const after: PagerCursor[] = [];
  let lastTime: number | undefined;
  const cut = (): Collected<T> => ({ items, after, hasMore: true, resume: { b, k: null }, ...(lastTime !== undefined ? { horizon: lastTime } : {}) });
  for (let pages = 1; ; pages++) {
    if (o.signal?.aborted) throw new RequestAborted();
    let page: BeeperPage<T>;
    try {
      page = await o.fetchPage(b, items.length > 0);
    } catch (e) {
      // A later page that fails does not take back the ones before it: the cursor goes on at it. Not for a request that is over.
      if (!items.length || o.signal?.aborted) throw e;
      return cut();
    }
    const pageHasMore = page.hasMore && page.items.length > 0 && typeof page.oldestCursor === "string";
    let start = 0;
    if (skipTo !== null) {
      const idx = page.items.findIndex((x) => keyHash(o.keyOf(x)) === skipTo);
      if (idx < 0 && seekFromHead) {
        if (!pageHasMore || pages >= maxPages || outOfTime()) throw new CursorExpired();
        b = page.oldestCursor;
        continue;
      }
      start = idx + 1;
      skipTo = null;
    }
    for (let i = start; i < page.items.length; i++) {
      const item = page.items[i]!;
      if (o.timeOf) {
        const t = o.timeOf(item);
        if (Number.isFinite(t)) lastTime = t;
      }
      const here: PagerCursor = { b, k: keyHash(o.keyOf(item)) };
      if (o.keep(item)) {
        items.push(item);
        after.push(here);
      } else if (o.enough?.also?.(item)) also++;
      if (items.length >= o.limit) {
        const moreInPage = i < page.items.length - 1;
        const hasMore = moreInPage || pageHasMore;
        return { items, after, hasMore, resume: !hasMore ? null : moreInPage ? here : { b: page.oldestCursor, k: null } };
      }
    }
    // An empty page ends the walk even if it says hasMore.
    if (!pageHasMore) return { items, after, hasMore: false, resume: null };
    b = page.oldestCursor;
    if (pages >= maxPages || outOfTime() || enough()) return cut();
  }
}

/** The first `n` collected items as a protocol page, with a cursor bound to `scope`. */
export function finishPage<T>(r: Collected<T>, n: number, scope: string): { items: T[]; hasMore: boolean; nextCursor: string | null } {
  if (n < r.items.length) {
    if (n < 1) throw new Error("finishPage needs at least one item to make progress");
    return { items: r.items.slice(0, n), hasMore: true, nextCursor: encodePagerCursor(r.after[n - 1]!, scope) };
  }
  return { items: r.items, hasMore: r.hasMore, nextCursor: r.hasMore && r.resume ? encodePagerCursor(r.resume, scope) : null };
}

/** Largest n <= total whose `res` frame (with build(n) as data) fits MAX_FRAME_BYTES; 0 if none. */
export function fitToFrame(total: number, build: (n: number) => unknown): number {
  if (total <= 0) return 0;
  const id = "x".repeat(MAX_REQUEST_ID_LENGTH);
  const fits = (n: number) => encodeFrame({ type: "res", id, ok: true, data: build(n) } as never).ok;
  if (fits(total)) return total;
  if (!fits(1)) return 0;
  let lo = 1;
  let hi = total - 1;
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2);
    if (fits(mid)) lo = mid;
    else hi = mid - 1;
  }
  return lo;
}
