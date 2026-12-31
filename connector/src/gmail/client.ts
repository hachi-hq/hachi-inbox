// Gmail REST client for one account. Access tokens come from the cloud's token proxy (the web
// client secret cannot ship in this source-available connector): POST <cloud>/google/token with the
// device token, body {refreshToken}. Tokens live in memory only. A 401 from Gmail refreshes once
// and retries once (a 401 proves nothing ran). Bodies are read with a byte cap; ids are encoded;
// redirects are refused (the bearer token must not travel); failures map to protocol codes
// without echoing anything Google said.
// The same access token reads the People API (people.ts) when the cloud asked Google for people's photos: what it was granted
// comes with each refresh (the cloud's GOOGLE_TOKEN_HEADERS), and a People call Google refuses never marks the account
// for reconnecting (Gmail still works without those scopes).
import { GOOGLE_PATHS, GOOGLE_TOKEN_HEADERS, SEND_WITH_FILE_TIMEOUT_MS, googleTokenResponse, isErrorCode, makeError, parse, type ErrorBody, type ErrorCode } from "@j-inbox/protocol";
import { readCapped } from "../beeper-client.ts";
import { GMAIL_BATCH_PATH, GMAIL_BATCH_SIZE, batchBoundary, buildBatch, parseBatchResponse } from "./batch.ts";

export const DEFAULT_GMAIL_API_URL = "https://gmail.googleapis.com";
export const DEFAULT_GOOGLE_OAUTH_URL = "https://oauth2.googleapis.com";
export const DEFAULT_PEOPLE_API_URL = "https://people.googleapis.com";
/** How long a refused refresh token is not tried again (the account shows reconnect_required meanwhile). */
export const REAUTH_BACKOFF_MS = 5 * 60_000;
/** One Gmail call's own time limit, unless the client says otherwise (a write or a download with a request's signal: see callOnce). */
export const GMAIL_CALL_TIMEOUT_MS = 15_000;

/**
 * What the cloud said with a refresh while it asks Google for people's photos (GOOGLE_PHOTO_SCOPES on): the scopes Google
 * granted. None at all (undefined): the switch is off, or a cloud from before it; then no People call is made.
 */
export type GoogleGrant = { photos: true; scopes: string[] };
export type TokenResult = { ok: true; accessToken: string; expiresIn: number; grant?: GoogleGrant } | { ok: false; error: ErrorBody };
export type RefreshFn = (refreshToken: string, signal?: AbortSignal) => Promise<TokenResult>;
export type GCall = { ok: true; status: number; body: any } | { ok: false; error: ErrorBody };
/**
 * `download`: the call fetches a file's bytes (an attachment): with a signal of its own it runs to that signal's deadline, as a
 * write does (see callOnce), not to the flat timeout (review R1-3: a draft's save or send, and a forward, read their files).
 */
export type GCallOptions = { signal?: AbortSignal; maxBodyBytes?: number; download?: boolean };

const err = (code: ErrorCode, message: string): { ok: false; error: ErrorBody } => ({ ok: false, error: makeError(code, message) });

const MESSAGES: Partial<Record<ErrorCode, string>> = {
  UPSTREAM_DOWN: "Gmail is not reachable right now.",
  REAUTH_REQUIRED: "Google no longer accepts J-Inbox's access to this Gmail account. Reconnect it in Settings > Email.",
  UNKNOWN_OUTCOME: "Gmail did not confirm the change. It may or may not have happened; check before trying again.",
  TIMEOUT: "Gmail did not answer within the request's time.",
  NOT_FOUND: "Not found in Gmail.",
  RATE_LIMITED: "Gmail asked J-Inbox to slow down. Try again in a moment.",
  NOT_ALLOWED: "Gmail refused this.",
  BAD_PARAMS: "Gmail refused the request as invalid.",
  CONFLICT: "The thread's current state does not allow this.",
  TOO_LARGE: "Gmail's answer is too large.",
};
const fail = (code: ErrorCode) => err(code, MESSAGES[code] ?? "Gmail request failed.");

function networkKind(e: unknown): "refused" | "timeout" | "other" {
  const x = e as { name?: string; code?: string; cause?: { code?: string } };
  if (x?.name === "TimeoutError" || x?.name === "AbortError") return "timeout";
  if (x?.code === "ConnectionRefused" || x?.code === "ECONNREFUSED" || x?.cause?.code === "ECONNREFUSED") return "refused";
  return "other";
}

/**
 * Protocol code for a failed Gmail call. Like Beeper's: for writes only answers that prove nothing
 * happened (refused connection, 4xx) are anything but UNKNOWN_OUTCOME.
 */
export function gmailErrorCode(f: { status?: number; network?: "refused" | "timeout" | "other" | "not_sent"; write: boolean; reason?: string }): ErrorCode {
  if (f.network === "not_sent") return "TIMEOUT";
  if (f.network === "refused") return "UPSTREAM_DOWN";
  if (f.network) return f.write ? "UNKNOWN_OUTCOME" : f.network === "timeout" ? "TIMEOUT" : "UPSTREAM_DOWN";
  const s = f.status ?? 0;
  if (s === 400) return "BAD_PARAMS";
  if (s === 401) return "REAUTH_REQUIRED";
  if (s === 403) return /rateLimit|RateLimit|quota/i.test(f.reason ?? "") ? "RATE_LIMITED" : f.reason === "insufficientPermissions" ? "REAUTH_REQUIRED" : "NOT_ALLOWED";
  if (s === 404) return "NOT_FOUND";
  if (s === 409) return "CONFLICT";
  if (s === 413) return "TOO_LARGE";
  if (s === 429) return "RATE_LIMITED";
  return f.write ? "UNKNOWN_OUTCOME" : "UPSTREAM_DOWN";
}

/** The connector's way to a fresh access token: the cloud's stateless proxy. */
export function cloudTokenRefresher(o: { cloudURL: string; deviceToken: string; fetchImpl?: typeof fetch; timeoutMs?: number }): RefreshFn {
  const doFetch = o.fetchImpl ?? fetch;
  const url = new URL(GOOGLE_PATHS.token, new URL(o.cloudURL).origin);
  return async (refreshToken, signal) => {
    let res: Response;
    try {
      const timer = AbortSignal.timeout(o.timeoutMs ?? 15_000);
      res = await doFetch(url, {
        method: "POST",
        headers: { authorization: `Bearer ${o.deviceToken}`, "content-type": "application/json", accept: "application/json" },
        body: JSON.stringify({ refreshToken }),
        redirect: "error",
        signal: signal ? AbortSignal.any([signal, timer]) : timer,
      });
    } catch {
      return err("UPSTREAM_DOWN", "J-Inbox could not refresh Gmail access (the J-Inbox cloud is not reachable).");
    }
    const text = await readCapped(res, 64 * 1024).catch(() => null);
    let body: any = null;
    try {
      body = text ? JSON.parse(text) : null;
    } catch {}
    if (res.ok) {
      const data = body && body.ok === true && "data" in body ? body.data : body;
      const r = parse(googleTokenResponse, data);
      if (!r.ok) return err("UPSTREAM_DOWN", "The J-Inbox cloud sent an unreadable token answer.");
      const scope = res.headers.get(GOOGLE_TOKEN_HEADERS.scope) ?? "";
      const grant: GoogleGrant | undefined = res.headers.get(GOOGLE_TOKEN_HEADERS.photos) === "on" ? { photos: true, scopes: scope.split(" ").filter((x) => x && x.length <= 200).slice(0, 50) } : undefined;
      return { ok: true, accessToken: r.value.accessToken, expiresIn: r.value.expiresIn, ...(grant ? { grant } : {}) };
    }
    const code = body?.error?.code;
    if (isErrorCode(code)) return err(code, code === "REAUTH_REQUIRED" ? MESSAGES.REAUTH_REQUIRED! : code === "RATE_LIMITED" ? MESSAGES.RATE_LIMITED! : "J-Inbox could not refresh Gmail access.");
    return err("UPSTREAM_DOWN", "J-Inbox could not refresh Gmail access.");
  };
}

/**
 * What Gmail allows an account, all its calls together, in a minute, and what a call costs (Google's page of 1 May 2026,
 * https://developers.google.com/workspace/gmail/api/reference/quota). One refused costs too. So 50 whole threads a minute are
 * the most: a first copy of an account, or its kept threads read again, goes on for many minutes, and took everything the
 * owner's own reads needed (task #651: a third of them were refused meanwhile). BACKGROUND_UNITS is what reads nobody waits
 * for may bring the last minute's use to (roomIn); the rest is the owner's.
 */
export const UNITS_PER_MINUTE = 6_000;
export const BACKGROUND_UNITS = 4_500;
/** After Gmail refused a call (another Hachi, or another program of the same project, reads the account too), reads nobody waits for wait this long. */
export const REFUSED_WAIT_MS = 30_000;

export function unitsOf(method: string, path: string): number {
  const url = new URL(path, "https://x");
  const [what, id, sub] = url.pathname.replace(/^(\/upload)?\/gmail\/v1\/users\/[^/]+\//, "").split("/");
  const whole = !["metadata", "minimal"].includes(url.searchParams.get("format") ?? "full");
  if (id === "send") return 100;
  if (method !== "GET") return id === "batchModify" || id === "batchDelete" ? 50 : what === "drafts" ? 15 : sub === "trash" || (what === "threads" && method === "DELETE") ? 20 : 10;
  if (what === "threads") return !id ? 10 : whole ? 120 : 40;
  if (what === "messages" || what === "drafts") return !id ? 5 : sub ? 20 : whole ? 60 : 20;
  return what === "history" ? 2 : 1;
}

export type GmailClientOptions = {
  email: string;
  refreshToken: () => Promise<string | null>;
  refresh: RefreshFn;
  baseURL?: string;
  /** The People API's origin (people.ts; default DEFAULT_PEOPLE_API_URL). */
  peopleURL?: string;
  fetchImpl?: typeof fetch;
  timeoutMs?: number;
  maxBodyBytes?: number;
  /** Google refused the refresh token (invalid_grant): the account needs reconnecting. */
  onReauth?: () => void;
  /** A refresh worked again after onReauth. */
  onHealthy?: () => void;
  now?: () => number;
  /** How many calls start in a second at most (default 12): no bursts. What a minute may cost is UNITS_PER_MINUTE. */
  maxRequestsPerSecond?: number;
  /** What reads nobody waits for may bring a minute's use to (roomIn; default BACKGROUND_UNITS). */
  backgroundUnits?: number;
  /** Waits for GET retries after Gmail says "slow down" (default 1 s, then 3 s). Tests pass shorter ones. */
  retryDelaysMs?: number[];
  sleep?: (ms: number, signal?: AbortSignal) => Promise<void>;
};

export type GmailClient = ReturnType<typeof createGmailClient>;

const defaultSleep = (ms: number, signal?: AbortSignal) =>
  new Promise<void>((resolve) => {
    const t = setTimeout(resolve, ms);
    signal?.addEventListener("abort", () => (clearTimeout(t), resolve()), { once: true });
  });

export function createGmailClient(o: GmailClientOptions) {
  const base = new URL(o.baseURL ?? DEFAULT_GMAIL_API_URL);
  const peopleBase = new URL(o.peopleURL ?? DEFAULT_PEOPLE_API_URL);
  const doFetch = o.fetchImpl ?? fetch;
  const now = o.now ?? Date.now;
  const timeoutMs = o.timeoutMs ?? GMAIL_CALL_TIMEOUT_MS;
  const maxBody = o.maxBodyBytes ?? 48 * 1024 * 1024;
  let access: { token: string; expiresAt: number } | null = null;
  // What the last refresh said was granted (GoogleGrant), null: nothing said (no photos asked for, or not refreshed yet).
  let grant: GoogleGrant | null = null;
  // After Google refused the refresh token, answer REAUTH_REQUIRED at once for a while instead of
  // asking the cloud (and Google) again on every list and poll.
  let reauthUntil = 0;
  // Task #508: how many times Google refused this account's access (or the account was reset): a Gmail listing kept from
  // before one is not read again (source.ts listing).
  let refusals = 0;
  const refused = () => {
    refusals++;
    o.onReauth?.();
  };
  let refreshing: Promise<{ ok: true; token: string } | { ok: false; error: ErrorBody }> | null = null;

  async function token(signal?: AbortSignal, force = false): Promise<{ ok: true; token: string } | { ok: false; error: ErrorBody }> {
    if (!force && access && access.expiresAt - now() > 60_000) return { ok: true, token: access.token };
    if (now() < reauthUntil) return err("REAUTH_REQUIRED", MESSAGES.REAUTH_REQUIRED!);
    if (force) access = null;
    refreshing ??= (async () => {
      const rt = await o.refreshToken().catch(() => null);
      if (!rt) return (refusals++, err("REAUTH_REQUIRED", MESSAGES.REAUTH_REQUIRED!));
      // With no caller's signal (bug hunt, 2026-11-16): the refresh is every waiting call's, and it used to run with the
      // first caller's, so a read the owner cancelled (a chat closed) aborted it and a send waiting for the same token
      // failed with UPSTREAM_DOWN. It ends by the refresher's own timeout.
      const r = await o.refresh(rt);
      if (!r.ok) {
        if (r.error.code === "REAUTH_REQUIRED") {
          reauthUntil = now() + REAUTH_BACKOFF_MS;
          refused();
        }
        return r;
      }
      access = { token: r.accessToken, expiresAt: now() + r.expiresIn * 1000 };
      grant = r.grant ?? null;
      o.onHealthy?.();
      return { ok: true as const, token: r.accessToken };
    })().finally(() => {
      refreshing = null;
    });
    const shared = refreshing;
    if (!signal) return shared;
    // Whoever gave up stops waiting now; the refresh goes on for the others, and for the next call.
    return new Promise((resolve, reject) => {
      if (signal.aborted) return resolve(fail("TIMEOUT"));
      const gaveUp = () => resolve(fail("TIMEOUT"));
      signal.addEventListener("abort", gaveUp, { once: true });
      const done = () => signal.removeEventListener("abort", gaveUp);
      shared.then(
        (r) => (done(), resolve(r)),
        (e) => (done(), reject(e)),
      );
    });
  }

  // Requests start at most `perSecond` a second (a sliding one-second window), so a list that fetches
  // many threads at once does not trip Gmail's per-user rate limit.
  const perSecond = Math.max(1, o.maxRequestsPerSecond ?? 12);
  const sleep = o.sleep ?? defaultSleep;
  const starts: number[] = [];
  // First come, first served (a big batch is not starved by a stream of small calls). A batch
  // counts as all of its calls (Gmail charges each), at most a whole window.
  let queue: Promise<void> = Promise.resolve();
  function pace(signal?: AbortSignal, weight = 1): Promise<void> {
    const w = Math.max(1, Math.min(weight, perSecond));
    const turn = queue.then(async () => {
      for (;;) {
        if (signal?.aborted) return;
        const t = now();
        while (starts.length && t - starts[0]! >= 1000) starts.shift();
        if (starts.length + w <= perSecond) {
          for (let i = 0; i < w; i++) starts.push(t);
          return;
        }
        // Until enough of the oldest starts leave the window.
        await sleep(1000 - (t - starts[starts.length + w - perSecond - 1]!) + 1, signal);
      }
    });
    queue = turn.catch(() => {});
    if (!signal) return turn;
    // Whoever gave up while waiting stops waiting now, not at its turn (which then takes no place: it sees the abort first).
    return new Promise<void>((resolve) => {
      if (signal.aborted) return resolve();
      const done = () => (signal.removeEventListener("abort", done), resolve());
      signal.addEventListener("abort", done, { once: true });
      turn.then(done, done);
    });
  }
  const retryDelays = o.retryDelaysMs ?? [1000, 3000];

  // What the calls of the last minute cost, oldest first, and when Gmail last refused one for having no more to give.
  const spent: { at: number; units: number }[] = [];
  let slowedAt = -Infinity;
  /** Those over a minute old go (and all of them, if the clock was put back). */
  const forget = (t: number) => {
    while (spent.length && (t - spent[0]!.at >= 60_000 || spent[0]!.at > t)) spent.shift();
    if (slowedAt > t) slowedAt = -Infinity;
  };
  const spend = (method: string, path: string) => {
    const t = now();
    forget(t);
    spent.push({ at: t, units: unitsOf(method, path) });
  };
  /** In how many ms a read nobody waits for, of `units`, may start; 0: now. */
  function roomIn(units: number): number {
    const t = now();
    forget(t);
    let wait = Math.max(0, slowedAt + REFUSED_WAIT_MS - t);
    let over = spent.reduce((n, x) => n + x.units, units) - (o.backgroundUnits ?? BACKGROUND_UNITS);
    for (const x of spent) {
      if (over <= 0) break;
      over -= x.units;
      wait = Math.max(wait, x.at + 60_000 - t);
    }
    return wait;
  }

  /** Which Google API a call is for: Gmail's (the default), or the People API's, whose refusals never ask for a reconnect. */
  type Api = { base: URL; people: boolean };
  const GMAIL: Api = { base, people: false };
  const PEOPLE: Api = { base: peopleBase, people: true };

  async function call(method: string, path: string, body: unknown, write: boolean, ctx: GCallOptions, retried = false, api: Api = GMAIL): Promise<GCall> {
    // Reads that Gmail answered with "slow down" are tried again after a short wait; writes never
    // are (a write may have happened).
    for (let attempt = 0; ; attempt++) {
      const r = await callOnce(method, path, body, write, ctx, retried, api);
      if (write || r.ok || r.error.code !== "RATE_LIMITED" || attempt >= retryDelays.length || ctx.signal?.aborted) return r;
      await sleep(retryDelays[attempt]!, ctx.signal);
    }
  }

  async function callOnce(method: string, path: string, body: unknown, write: boolean, ctx: GCallOptions, retried = false, api: Api = GMAIL): Promise<GCall> {
    const url = new URL(path, api.base);
    if (url.origin !== api.base.origin) return fail("BAD_PARAMS");
    if (ctx.signal?.aborted) return fail("TIMEOUT");
    const t = await token(ctx.signal);
    if (!t.ok) return t;
    if (ctx.signal?.aborted) return fail("TIMEOUT");
    await pace(ctx.signal);
    if (ctx.signal?.aborted) return fail("TIMEOUT");
    if (!api.people) spend(method, path);
    // A write with the request's own signal runs to that request's deadline (a send with files has 120 s, and its upload
    // may take longer than the flat timeout on a slow uplink): the flat timer is then only a backstop. So does a file's
    // download (`download`): a draft's save or send, and a forward, read their files within the same 120 s. Other reads,
    // and calls with no signal of their own, keep the flat timeout.
    const limitMs = (write || ctx.download) && ctx.signal ? Math.max(timeoutMs, SEND_WITH_FILE_TIMEOUT_MS) : timeoutMs;
    let res: Response;
    try {
      res = await doFetch(url, {
        method,
        headers: { authorization: `Bearer ${t.token}`, accept: "application/json", ...(body !== undefined ? { "content-type": "application/json" } : {}) },
        body: body === undefined ? undefined : JSON.stringify(body),
        redirect: "manual",
        signal: ctx.signal ? AbortSignal.any([ctx.signal, AbortSignal.timeout(limitMs)]) : AbortSignal.timeout(limitMs),
      });
    } catch (e) {
      return fail(gmailErrorCode({ network: networkKind(e), write }));
    }
    let text: string | null;
    try {
      text = await readCapped(res, Math.min(ctx.maxBodyBytes ?? maxBody, maxBody));
    } catch (e) {
      return fail(gmailErrorCode({ network: networkKind(e), write }));
    }
    if (text === null) return fail("TOO_LARGE");
    let json: any = null;
    try {
      json = text ? JSON.parse(text) : null;
    } catch {
      if (res.ok) return fail(write ? "UNKNOWN_OUTCOME" : "UPSTREAM_DOWN");
    }
    if (res.status === 401 && !retried) {
      // The access token expired or was revoked early: one fresh token, one more try (nothing ran).
      const again = await token(ctx.signal, true);
      if (!again.ok) return again;
      return callOnce(method, path, body, write, ctx, true, api);
    }
    if (res.status < 200 || res.status > 299) {
      const reason = typeof json?.error?.errors?.[0]?.reason === "string" ? json.error.errors[0].reason : undefined;
      // The People API without its scope (or not enabled, or no directory): no photos, and Gmail is as it was.
      if (api.people) return fail(res.status === 429 || res.status >= 500 ? gmailErrorCode({ status: res.status, write: false }) : res.status === 404 ? "NOT_FOUND" : res.status === 400 ? "BAD_PARAMS" : "NOT_ALLOWED");
      const code = gmailErrorCode({ status: res.status, write, reason });
      if (code === "RATE_LIMITED") slowedAt = now();
      if (code === "REAUTH_REQUIRED") refused();
      return fail(code);
    }
    return { ok: true, status: res.status, body: json };
  }

  /**
   * GETs of `paths` (each from path()) in one POST /batch/gmail/v1, one answer per path in order.
   * Calls Gmail asked to slow down, calls whose access token it refused, and parts it did not
   * answer readably are tried again one by one (get(), with its retries); a batch Gmail refused
   * as a whole fails every call with that error.
   */
  async function batchGet(paths: string[], ctx: GCallOptions, retried = false): Promise<GCall[]> {
    if (paths.length <= 1) return Promise.all(paths.map((p) => call("GET", p, undefined, false, ctx)));
    if (paths.length > GMAIL_BATCH_SIZE) {
      const out: GCall[] = [];
      for (let i = 0; i < paths.length; i += GMAIL_BATCH_SIZE) out.push(...(await batchGet(paths.slice(i, i + GMAIL_BATCH_SIZE), ctx)));
      return out;
    }
    const all = (r: GCall) => paths.map(() => r);
    if (ctx.signal?.aborted) return all(fail("TIMEOUT"));
    const t = await token(ctx.signal);
    if (!t.ok) return all(t);
    if (ctx.signal?.aborted) return all(fail("TIMEOUT"));
    await pace(ctx.signal, paths.length);
    if (ctx.signal?.aborted) return all(fail("TIMEOUT"));
    for (const p of paths) spend("GET", p);
    const boundary = batchBoundary();
    let res: Response;
    try {
      res = await doFetch(new URL(GMAIL_BATCH_PATH, base), {
        method: "POST",
        headers: { authorization: `Bearer ${t.token}`, "content-type": `multipart/mixed; boundary=${boundary}` },
        body: buildBatch(paths, boundary),
        redirect: "manual",
        signal: ctx.signal ? AbortSignal.any([ctx.signal, AbortSignal.timeout(timeoutMs)]) : AbortSignal.timeout(timeoutMs),
      });
    } catch (e) {
      return all(fail(gmailErrorCode({ network: networkKind(e), write: false })));
    }
    let text: string | null;
    try {
      text = await readCapped(res, maxBody);
    } catch (e) {
      return all(fail(gmailErrorCode({ network: networkKind(e), write: false })));
    }
    if (text === null) return all(fail("TOO_LARGE"));
    if (res.status === 401 && !retried) {
      const again = await token(ctx.signal, true);
      if (!again.ok) return all(again);
      return batchGet(paths, ctx, true);
    }
    if (res.status < 200 || res.status > 299) {
      let reason: string | undefined;
      try {
        const j = JSON.parse(text);
        if (typeof j?.error?.errors?.[0]?.reason === "string") reason = j.error.errors[0].reason;
      } catch {}
      const code = gmailErrorCode({ status: res.status, write: false, reason });
      if (code === "RATE_LIMITED") slowedAt = now();
      if (code === "REAUTH_REQUIRED") refused();
      return all(fail(code));
    }
    const parts = parseBatchResponse(res.headers.get("content-type"), text, paths.length);
    const out: GCall[] = [];
    let refusedHere = false;
    for (let i = 0; i < paths.length; i++) {
      const p = parts?.[i] ?? null;
      const reason = typeof (p?.body as any)?.error?.errors?.[0]?.reason === "string" ? (p!.body as any).error.errors[0].reason : undefined;
      if (p && p.status >= 200 && p.status <= 299) out.push({ ok: true, status: p.status, body: p.body });
      else if (!p || p.status === 401 || p.status === 429 || p.status >= 500 || (p.status === 403 && /rateLimit|RateLimit|quota/i.test(reason ?? ""))) {
        // One by one: get() refreshes the token on a 401 and waits on "slow down"; or a part we could not read.
        out.push(await call("GET", paths[i]!, undefined, false, ctx));
      } else {
        const code = gmailErrorCode({ status: p.status, write: false, reason });
        if (code === "REAUTH_REQUIRED") refusedHere = true;
        out.push(fail(code));
      }
    }
    // hachi's review (task #508): a part Google refused access for (403 insufficientPermissions) is a refusal as the same
    // read alone is (call): once a batch.
    if (refusedHere) refused();
    return out;
  }

  const enc = encodeURIComponent;
  return {
    email: o.email,
    /** `/gmail/v1/users/me/<segments...>` with every segment encoded, plus a query. */
    path(segments: string[], query?: Record<string, string | string[] | undefined>): string {
      const q = new URLSearchParams();
      for (const [k, v] of Object.entries(query ?? {})) for (const x of Array.isArray(v) ? v : v === undefined ? [] : [v]) q.append(k, x);
      const s = q.toString();
      return `/gmail/v1/users/me/${segments.map(enc).join("/")}${s ? `?${s}` : ""}`;
    },
    get: (path: string, ctx: GCallOptions = {}) => call("GET", path, undefined, false, ctx),
    /** Many GETs in Gmail batch requests (GMAIL_BATCH_SIZE per request); answers in the order of `paths`. */
    batchGet: (paths: string[], ctx: GCallOptions = {}) => batchGet(paths, ctx),
    write: (path: string, body: unknown, ctx: GCallOptions = {}) => call("POST", path, body, true, ctx),
    /** Task #356: users.drafts.update (PUT) and users.drafts.delete (DELETE): writes, never tried again. */
    put: (path: string, body: unknown, ctx: GCallOptions = {}) => call("PUT", path, body, true, ctx),
    del: (path: string, ctx: GCallOptions = {}) => call("DELETE", path, undefined, true, ctx),
    /** A GET on the People API (`/v1/...`) with this account's access token. A refusal is NOT_ALLOWED / BAD_PARAMS, never a reconnect. */
    people: (path: string, ctx: GCallOptions = {}) => call("GET", path, undefined, false, ctx, false, PEOPLE),
    /**
     * What Google granted, as the cloud said it with the last refresh (refreshing first when there is no access token).
     * null: no word (no photos asked for); undefined: no access token just now, so nothing is known.
     */
    async grant(ctx: GCallOptions = {}): Promise<GoogleGrant | null | undefined> {
      const t = await token(ctx.signal);
      return t.ok ? grant : undefined;
    },
    /** The last refresh's word, asking no one (status). */
    knownGrant: (): GoogleGrant | null => grant,
    /** Forget the cached access token and any refusal (e.g. after the account was reconnected). */
    reset() {
      access = null;
      reauthUntil = 0;
      refusals++;
    },
    /** Task #508: a count that moves each time Google refuses this account's access, and on reset (source.ts listing). */
    refusals: (): number => refusals,
    roomIn,
  };
}

/** Revoke a refresh token at Google (needs no client secret). True when Google confirmed or already did not know it. */
export async function revokeAtGoogle(o: { token: string; oauthURL?: string; fetchImpl?: typeof fetch; timeoutMs?: number }): Promise<boolean> {
  const url = new URL("/revoke", o.oauthURL ?? DEFAULT_GOOGLE_OAUTH_URL);
  try {
    const res = await (o.fetchImpl ?? fetch)(url, {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({ token: o.token }).toString(),
      redirect: "error",
      signal: AbortSignal.timeout(o.timeoutMs ?? 10_000),
    });
    await res.body?.cancel().catch(() => {});
    // 400 invalid_token: already revoked or expired, which is the state we want.
    return res.ok || res.status === 400;
  } catch {
    return false;
  }
}
