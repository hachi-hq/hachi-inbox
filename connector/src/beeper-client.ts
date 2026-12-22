// Minimal HTTP client for the local Beeper Client API. Encodes every id path segment, never
// follows redirects (the bearer token must not travel), bounds time and body size, and maps
// failures to protocol error codes without echoing anything Beeper said.
import { makeError, sanitizeLine, type ErrorBody, type ErrorCode } from "@j-inbox/protocol";

export type BeeperClientOptions = { baseURL: string; token: string; timeoutMs?: number; maxBodyBytes?: number; fetchImpl?: typeof fetch };
/**
 * `detail`: on a 4xx, Beeper's own one-line reason (its `message`), for refusals the owner should read (a file a network does not take).
 * `accountUnavailable`: hachi-bridged's 409 ACCOUNT_UNAVAILABLE or PAUSED (the chat's account is not connected, or the owner's
 * plan paused its chat app): nothing was done, and it changes once the owner links the account again or keeps the app.
 * `code`: the bridge's own code for the failure, when it is a sign-in's (FI.MAU.…, HACHI.…: BRIDGE_CODE); `detail` is its words.
 */
export type BeeperCall = { ok: true; status: number; body: any } | { ok: false; error: ErrorBody; detail?: string; code?: string; status?: number; accountUnavailable?: true };
/**
 * The request's cancel/deadline signal. Already aborted: the call is not made (TIMEOUT). `timeoutMs`:
 * this call's own limit instead of the client's (a sign-in step that waits for the phone).
 */
export type CallOptions = { signal?: AbortSignal; timeoutMs?: number };
export type BeeperClient = {
  /** `/v1/chats/{chatID}[/rest...]` with every segment encodeURIComponent'ed. */
  chatPath(chatID: string, ...rest: string[]): string;
  get(pathAndQuery: string, o?: CallOptions): Promise<BeeperCall>;
  /** A state-changing call: lost answers become UNKNOWN_OUTCOME, never a retryable code. */
  write(method: "POST" | "PATCH" | "PUT" | "DELETE", path: string, body?: unknown, o?: CallOptions): Promise<BeeperCall>;
  /**
   * A multipart/form-data POST (POST /v1/assets/upload). Not a write: a temporary upload is seen by
   * nobody, so a lost answer is CHAT_SERVICE_DOWN or TIMEOUT and the message was not sent.
   */
  upload(path: string, form: FormData, o?: CallOptions): Promise<BeeperCall>;
  /**
   * A GET whose body the caller streams (get_media). The client's timeout covers only the wait
   * for the response head; after that the caller's signal governs. Non-2xx answers are failures.
   */
  stream(pathAndQuery: string, o?: CallOptions & { headTimeoutMs?: number }): Promise<BeeperStream>;
};
export type BeeperStream = { ok: true; status: number; res: Response } | { ok: false; error: ErrorBody };

/** `network: "not_sent"`: the request's deadline passed (or it was cancelled) before the call was made. */
type Failure = { status?: number; network?: "refused" | "timeout" | "other" | "not_sent"; write: boolean };

/**
 * Protocol code for a failed Beeper call. For writes, only answers that prove Beeper did nothing
 * (connection refused, 4xx) are anything but UNKNOWN_OUTCOME: a 5xx (502 "upstream dependency
 * returned an invalid response") may come after the message already went out.
 */
export function beeperErrorCode(f: Failure): ErrorCode {
  if (f.network === "not_sent") return "TIMEOUT";
  if (f.network === "refused") return "CHAT_SERVICE_DOWN";
  if (f.network) return f.write ? "UNKNOWN_OUTCOME" : f.network === "timeout" ? "TIMEOUT" : "CHAT_SERVICE_DOWN";
  const s = f.status ?? 0;
  if (s === 400) return "BAD_PARAMS";
  if (s === 401) return "CHAT_SERVICE_UNAUTHORIZED"; // the connector's token was rejected; nothing ran
  if (s === 403) return "NOT_ALLOWED";
  if (s === 404) return "NOT_FOUND";
  if (s === 409 || s === 422) return "CONFLICT";
  if (s === 413) return "TOO_LARGE";
  if (s === 429) return "RATE_LIMITED";
  return f.write ? "UNKNOWN_OUTCOME" : "CHAT_SERVICE_DOWN";
}

const MESSAGES: Partial<Record<ErrorCode, string>> = {
  CHAT_SERVICE_DOWN: "The chat service is not reachable right now.",
  CHAT_SERVICE_UNAUTHORIZED: "The chat service rejected the connector's access token. The owner should run `j-inbox doctor` to re-authorize.",
  TOO_LARGE: "The chat service's answer is too large.",
  UNKNOWN_OUTCOME: "The chat service did not confirm the change. It may or may not have happened; check before trying again.",
  TIMEOUT: "The chat service did not answer within the request's time.",
  CONFLICT: "The chat's current state does not allow this.",
  NOT_FOUND: "Not found.",
};

function fail(f: Failure, detail?: string, said?: string): BeeperCall {
  const code = beeperErrorCode(f);
  // status: Beeper did answer (an HTTP error), as against the network failing; callers that wait on Beeper tell the two apart.
  return { ok: false, error: makeError(code, said ?? MESSAGES[code] ?? (f.status ? `The chat service answered HTTP ${f.status}.` : "The chat service request failed.")), ...(detail ? { detail } : {}), ...(f.status ? { status: f.status } : {}) };
}

/**
 * Task #121 (HAC-72): hachi-bridged's 409 PAUSED (a chat app the owner's plan paused) says why in words the owner should
 * see as they are; any other answer's message stays a detail.
 */
function pausedWords(status: number, text: string): string | undefined {
  if (status !== 409) return undefined;
  try {
    const j = JSON.parse(text);
    return j && typeof j === "object" && j.code === "PAUSED" && typeof j.message === "string" ? sanitizeLine(j.message, 200) || undefined : undefined;
  } catch {
    return undefined;
  }
}

/** hachi-bridged's 409 for a chat whose account is not usable just now (BeeperCall.accountUnavailable). */
function accountUnavailable(status: number, text: string): boolean {
  if (status !== 409) return false;
  try {
    const j = JSON.parse(text);
    return !!j && typeof j === "object" && (j.code === "ACCOUNT_UNAVAILABLE" || j.code === "PAUSED");
  } catch {
    return false;
  }
}

/** Beeper's error body is {code, message}: the message as one clean line, or undefined. */
function reasonIn(text: string): string | undefined {
  try {
    const j = JSON.parse(text);
    const m = j && typeof j === "object" ? (j.message ?? j.error) : undefined;
    return typeof m === "string" ? sanitizeLine(m, 200) || undefined : undefined;
  } catch {
    return undefined;
  }
}

/** A sign-in's own error codes: the networks' (mautrix's FI.MAU.…) and hachi-bridged's (HACHI.…). */
const BRIDGE_CODE = /^(?:FI\.MAU|HACHI)(?:\.[A-Z0-9_]+)+$/;
function bridgeCodeIn(text: string): string | undefined {
  try {
    const c = (JSON.parse(text) as { code?: unknown } | null)?.code;
    return typeof c === "string" && c.length <= 100 && BRIDGE_CODE.test(c) ? c : undefined;
  } catch {
    return undefined;
  }
}

function networkKind(e: unknown): "refused" | "timeout" | "other" {
  const err = e as { name?: string; code?: string; cause?: { code?: string } };
  if (err?.name === "TimeoutError" || err?.name === "AbortError") return "timeout";
  if (err?.code === "ConnectionRefused" || err?.code === "ECONNREFUSED" || err?.cause?.code === "ECONNREFUSED") return "refused";
  return "other";
}

/** The body as text, or null (stream cancelled) once it passes `max` bytes, with or without Content-Length. */
export async function readCapped(res: Response, max: number): Promise<string | null> {
  if (Number(res.headers.get("content-length") ?? 0) > max) {
    await res.body?.cancel().catch(() => {});
    return null;
  }
  if (!res.body) return "";
  const reader = res.body.getReader();
  const parts: Uint8Array[] = [];
  let total = 0;
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    total += value.byteLength;
    if (total > max) {
      await reader.cancel().catch(() => {});
      return null;
    }
    parts.push(value);
  }
  const all = new Uint8Array(total);
  let at = 0;
  for (const p of parts) {
    all.set(p, at);
    at += p.byteLength;
  }
  return new TextDecoder().decode(all);
}

export function createBeeperClient(o: BeeperClientOptions): BeeperClient {
  const base = new URL(o.baseURL);
  const timeoutMs = o.timeoutMs ?? 15_000;
  const maxBody = o.maxBodyBytes ?? 20 * 1024 * 1024;
  const doFetch = o.fetchImpl ?? fetch;

  async function call(method: string, path: string, body: unknown, write: boolean, signal?: AbortSignal, callTimeoutMs?: number): Promise<BeeperCall> {
    const url = new URL(path, base);
    if (url.origin !== base.origin) return fail({ network: "other", write });
    if (signal?.aborted) return fail({ network: "not_sent", write });
    const headers: Record<string, string> = { authorization: `Bearer ${o.token}`, accept: "application/json" };
    const form = body instanceof FormData;
    // FormData sets its own multipart content type with the boundary.
    if (body !== undefined && !form) headers["content-type"] = "application/json";
    let res: Response;
    try {
      res = await doFetch(url, { method, headers, body: body === undefined ? undefined : form ? body : JSON.stringify(body), redirect: "manual", signal: signal ? AbortSignal.any([signal, AbortSignal.timeout(callTimeoutMs ?? timeoutMs)]) : AbortSignal.timeout(callTimeoutMs ?? timeoutMs) });
    } catch (e) {
      return fail({ network: networkKind(e), write });
    }
    let text: string;
    try {
      const read = await readCapped(res, maxBody);
      if (read === null) return fail({ status: 413, write });
      text = read;
    } catch (e) {
      return fail({ network: networkKind(e), write });
    }
    if (res.status < 200 || res.status > 299) {
      const f = fail({ status: res.status, write }, reasonIn(text), pausedWords(res.status, text));
      const code = bridgeCodeIn(text);
      return { ...f, ...(code ? { code } : {}), ...(accountUnavailable(res.status, text) ? { accountUnavailable: true } : {}) } as BeeperCall;
    }
    if (res.status === 204 || text === "") return { ok: true, status: res.status, body: null };
    try {
      return { ok: true, status: res.status, body: JSON.parse(text) };
    } catch {
      return fail({ network: "other", write });
    }
  }

  async function stream(path: string, signal?: AbortSignal, headTimeoutMs?: number): Promise<BeeperStream> {
    const url = new URL(path, base);
    if (url.origin !== base.origin) return fail({ network: "other", write: false }) as BeeperStream;
    if (signal?.aborted) return fail({ network: "not_sent", write: false }) as BeeperStream;
    const ctl = new AbortController();
    const onAbort = () => ctl.abort(signal?.reason);
    signal?.addEventListener("abort", onAbort, { once: true });
    const timer = setTimeout(() => ctl.abort(new DOMException("head timeout", "TimeoutError")), headTimeoutMs ?? timeoutMs);
    let res: Response;
    try {
      res = await doFetch(url, { method: "GET", headers: { authorization: `Bearer ${o.token}`, accept: "*/*" }, redirect: "manual", signal: ctl.signal });
    } catch (e) {
      return fail({ network: networkKind(e), write: false }) as BeeperStream;
    } finally {
      clearTimeout(timer);
      // The caller's signal bounds the wait for the head only. From here on the body is ended by
      // cancelling its reader (get_media's own cancel and deadlines), not by the head deadline.
      signal?.removeEventListener("abort", onAbort);
    }
    if (res.status < 200 || res.status > 299) {
      await res.body?.cancel().catch(() => {});
      return fail({ status: res.status, write: false }) as BeeperStream;
    }
    return { ok: true, status: res.status, res };
  }

  return {
    stream: (p, so) => stream(p, so?.signal, so?.headTimeoutMs),
    chatPath: (chatID, ...rest) => ["/v1/chats", encodeURIComponent(chatID), ...rest.map(encodeURIComponent)].join("/"),
    get: (p, o) => call("GET", p, undefined, false, o?.signal, o?.timeoutMs),
    write: (method, p, body, o) => call(method, p, body, true, o?.signal, o?.timeoutMs),
    upload: (p, form, o) => call("POST", p, form, false, o?.signal),
  };
}
