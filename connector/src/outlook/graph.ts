// The only Graph transport. Do not include provider errors, opaque URLs or request bodies in exceptions.
import { MAX_UPLOAD_BYTES, makeError, type ErrorCode } from "@j-inbox/protocol";
import { SourceFailure } from "../merge.ts";

const GRAPH = "https://graph.microsoft.com";
const messages: Partial<Record<ErrorCode, string>> = {
  UNKNOWN_OUTCOME: "Outlook may have accepted this change. Check Outlook before trying again.",
  CONFLICT: "This email changed in Outlook. Open the latest version and review it before sending.",
  NOT_FOUND: "This Outlook item is no longer available.",
  REAUTH_REQUIRED: "Reconnect this Outlook mailbox in Settings to continue.",
  NOT_ALLOWED: "Outlook access was refused. Check your permissions or ask your IT administrator.",
  NOT_SUPPORTED: "This Outlook operation is unavailable.",
  TOO_LARGE: "This email or file is too large for Hachi.",
  RATE_LIMITED: "Outlook is busy. Try again later.",
  TIMEOUT: "The Outlook request was cancelled or timed out.",
  BAD_PARAMS: "Check the mailbox, message and recipients.",
};
export function fail(code: ErrorCode, message = messages[code]): never {
  throw new SourceFailure(makeError(code, message ?? "Outlook is temporarily unavailable."));
}
function codeOf(status: number, write: boolean): ErrorCode {
  switch (status) {
    case 400: return "BAD_PARAMS";
    case 401: return "REAUTH_REQUIRED";
    case 403: return "NOT_ALLOWED";
    case 404: return "NOT_FOUND";
    case 409: case 412: return "CONFLICT";
    case 413: return "TOO_LARGE";
    case 429: return "RATE_LIMITED";
    default: return write ? "UNKNOWN_OUTCOME" : "UPSTREAM_DOWN";
  }
}
export class GraphError extends SourceFailure {
  constructor(readonly status: number, write = false) {
    const code = codeOf(status, write);
    super(makeError(code, messages[code] ?? "Outlook is temporarily unavailable."));
  }
}

// Microsoft documents upload sessions on outlook.office.com (outlook-large-attachments), for work accounts only. Its other
// Outlook hosts are taken too, as the one a personal account gets is not documented. Never another host.
const UPLOAD_HOSTS = new Set(["outlook.office.com", "outlook.office365.com", "outlook.live.com"]);

/** An upload session URL's origin: HTTPS on the default port of an Outlook host, with no credentials or fragment. Else undefined. */
export function uploadOrigin(url: string): string | undefined {
  try {
    const u = new URL(url);
    if (u.protocol === "https:" && !u.port && UPLOAD_HOSTS.has(u.hostname) && !u.username && !u.password && !u.hash) return u.origin;
  } catch { /* not a URL */ }
  return undefined;
}

export type FetchGraph = (input: string | URL | Request, init?: RequestInit) => Promise<Response>;
type Options = {
  /** `write`: the request changes the mailbox (any method but GET), so a paused mailbox refuses it. */
  token: (force: boolean, write: boolean) => Promise<string>;
  fetchImpl?: FetchGraph;
  signal?: AbortSignal;
  now?: () => number;
  reauth?: () => void;
};

function endpoint(path: string) {
  if (typeof path !== "string" || path.length > 32768 || /[\s\\#]/.test(path)) fail("BAD_PARAMS");
  let url: URL;
  try {
    url = new URL(path.startsWith("/") ? GRAPH + "/v1.0" + path : path);
  } catch { fail("BAD_PARAMS"); }
  if (url.origin !== GRAPH || url.username || url.password || !/^\/v1\.0\/me(?:\/|$)/.test(url.pathname)) fail("BAD_PARAMS");
  return url.href;
}

export async function cappedBytes(r: Response, limit: number): Promise<Uint8Array> {
  const reader = r.body?.getReader();
  if (!reader) return new Uint8Array();
  let size = 0;
  const parts: Uint8Array[] = [];
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.byteLength;
    if (size > limit) {
      await reader.cancel().catch(() => {});
      fail("TOO_LARGE");
    }
    parts.push(value);
  }
  return Buffer.concat(parts, size);
}

export class GraphClient {
  private readonly now: () => number;
  private running = 0;
  private waiters = new Set<() => void>();
  private failures = 0;
  private blockedUntil = 0;

  constructor(private o: Options) {
    this.now = o.now ?? Date.now;
  }

  private async slot<T>(signal: AbortSignal, fn: () => Promise<T>): Promise<T> {
    if (signal.aborted) fail("TIMEOUT");
    if (this.running >= 4) {
      await new Promise<void>((resolve, reject) => {
        const wake = () => {
          this.waiters.delete(wake);
          signal.removeEventListener("abort", cancel);
          resolve();
        };
        const cancel = () => {
          this.waiters.delete(wake);
          reject(new SourceFailure(makeError("TIMEOUT", messages.TIMEOUT!)));
        };
        signal.addEventListener("abort", cancel, { once: true });
        this.waiters.add(wake);
      });
    } else this.running++;
    try {
      if (signal.aborted) fail("TIMEOUT");
      if (this.now() < this.blockedUntil) throw new GraphError(429);
      return await fn();
    } finally {
      const next = this.waiters.values().next().value;
      if (next) next();
      else this.running--;
    }
  }

  private backoff(response?: Response) {
    const retry = response?.headers.get("retry-after") ?? "";
    const now = this.now();
    const ms = /^\d+$/.test(retry) ? Number(retry) * 1000 : Date.parse(retry) - now;
    const fallback = Math.min(300_000, 1000 * (2 ** Math.min(9, this.failures++))) * (1 + Math.random() / 4);
    this.blockedUntil = Math.max(this.blockedUntil, now + (Number.isFinite(ms) && ms > 0 ? ms : fallback));
  }

  private async request<T>(method: string, path: string, signal?: AbortSignal, body?: unknown, etag?: string, binary = false, beforeSubmit?: (stop: AbortSignal) => Promise<void>): Promise<T> {
    const url = endpoint(path);
    const stop = AbortSignal.any([AbortSignal.timeout(binary ? 60_000 : 30_000), ...[signal, this.o.signal].filter((s): s is AbortSignal => !!s)]);
    const write = method !== "GET";
    return this.slot(stop, async () => {
      for (let pass = 0; ; pass++) {
        const token = await this.o.token(pass > 0, write);
        if (stop.aborted) fail("TIMEOUT");
        const headers: Record<string, string> = { authorization: "Bearer " + token, prefer: 'IdType="ImmutableId"' };
        if (body !== undefined) headers["content-type"] = "application/json";
        if (etag) headers["if-match"] = etag;
        // Nothing may queue or refresh the token between the final authorization and the POST.
        if (beforeSubmit) await beforeSubmit(stop);
        if (stop.aborted) fail("TIMEOUT");
        let res: Response;
        try {
          res = await (this.o.fetchImpl ?? fetch)(url, { method, headers, ...(body !== undefined ? { body: JSON.stringify(body) } : {}), redirect: "manual", signal: stop });
        } catch {
          if (!stop.aborted) this.backoff();
          fail(write ? "UNKNOWN_OUTCOME" : stop.aborted ? "TIMEOUT" : "UPSTREAM_DOWN");
        }
        if (!res.ok) {
          if (!write && [400, 404].includes(res.status) && new URL(url).pathname.endsWith("/delta")) {
            // Graph can expire a cursor with a 4xx syncStateNotFound as well as HTTP 410.
            // Keep only this distinction. Never surface the response body or redirect location.
            let expired = false;
            try {
              const body = JSON.parse(new TextDecoder().decode(await cappedBytes(res, 16_384)));
              expired = String(body?.error?.code).toLowerCase() === "syncstatenotfound";
            } catch { /* the status still applies */ }
            if (expired) throw new GraphError(410);
          } else await res.body?.cancel().catch(() => {});
          if (res.status === 401 && !pass && !write) continue;
          if (res.status === 401 || (res.status === 403 && res.headers.has("www-authenticate"))) this.o.reauth?.();
          if ([429, 503, 504].includes(res.status)) this.backoff(res);
          throw new GraphError(res.status, write);
        }
        this.failures = 0;
        try {
          const data = await cappedBytes(res, binary ? MAX_UPLOAD_BYTES : 8 * 1024 * 1024);
          if (stop.aborted) fail(write ? "UNKNOWN_OUTCOME" : "TIMEOUT");
          if (binary) return data as T;
          if (!data.length && (res.status === 202 || res.status === 204)) return undefined as T;
          return JSON.parse(new TextDecoder().decode(data)) as T;
        } catch (e) {
          if (e instanceof SourceFailure && !write) throw e;
          fail(write ? "UNKNOWN_OUTCOME" : "UPSTREAM_DOWN");
        }
      }
    });
  }

  get<T>(path: string, signal?: AbortSignal): Promise<T> { return this.request("GET", path, signal); }
  bytes(path: string, signal?: AbortSignal): Promise<Uint8Array> { return this.request("GET", path, signal, undefined, undefined, true); }
  post<T>(path: string, body?: unknown, signal?: AbortSignal, etag?: string): Promise<T> { return this.request("POST", path, signal, body, etag); }
  createDraft<T>(path: string, body: unknown, signal: AbortSignal | undefined, reserve: () => void): Promise<T> {
    return this.request("POST", path, signal, body, undefined, false, async () => reserve());
  }
  submit(path: string, signal: AbortSignal | undefined, etag: string, authorize: (stop: AbortSignal) => Promise<void>) {
    return this.request<void>("POST", path + "/send", signal, undefined, etag, false, authorize);
  }
  patch<T>(path: string, body: unknown, signal?: AbortSignal, etag?: string): Promise<T> { return this.request("PATCH", path, signal, body, etag); }
  delete(path: string, signal?: AbortSignal, etag?: string): Promise<void> { return this.request("DELETE", path, signal, undefined, etag); }

  /** Upload sessions are pre-authorized. Never forward the Graph bearer or follow a redirect. */
  async upload(url: string, init: RequestInit): Promise<Response> {
    // Not the owner's mistake: never "check the recipients".
    if (!uploadOrigin(url) || new Headers(init.headers).has("authorization")) fail("NOT_SUPPORTED");
    const signal = AbortSignal.any([AbortSignal.timeout(60_000), ...[init.signal, this.o.signal].filter((s): s is AbortSignal => !!s)]);
    return this.slot(signal, async () => {
      try {
        const r = await (this.o.fetchImpl ?? fetch)(url, { ...init, signal, redirect: "manual" });
        if (r.status === 429 || r.status === 503) this.backoff(r);
        return r;
      } catch { fail(signal.aborted ? "TIMEOUT" : "UPSTREAM_DOWN"); }
    });
  }
}
