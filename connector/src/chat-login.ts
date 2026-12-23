// Connecting chat apps from the owner's page (Settings > Chats), through Beeper's own sign-in:
// GET /v1/bridges (which bridges, their accounts), GET .../login-flows, and a login session
// (POST .../login-sessions, GET it, POST .../steps/{stepID}, DELETE it). Only J-Inbox's chat apps
// (protocol CHAT_APPS); Beeper's own account and every other network are never offered.
//
// What the owner types and a website's cookies pass through here to Beeper and nowhere else: they
// are never written to a file, never logged, and never sent back to the page. A QR code's data goes
// to the page (it has to be shown) and nowhere else. One sign-in at a time; one that nobody asks
// about for a minute (the page went away; five while the person is in the phone app) or that runs
// too long is cancelled on Beeper, and a sign-in window on the Mac closes with it. A cancel Beeper
// did not confirm is tried again, and a session whose start answered too late is cancelled when it
// does answer: nothing half-done is left to block the next attempt.
import {
  CHAT_APP_KEYS,
  CHAT_LOGIN_AWAY_MS,
  CHAT_LOGIN_IDLE_MS,
  CHAT_LOGIN_MAX_MS,
  CHAT_APP_NAMES,
  ACCOUNT_STATUSES,
  SIGNIN_REQUEST_HOSTS,
  SIGNIN_REQUEST_MAX_BODY_BASE64,
  SIGNIN_REQUEST_MAX_HEADERS,
  SIGNIN_EXTRACT_JS_MAX,
  SIGNIN_WINDOW_EXTRACT_JS_MAX,
  SIGNIN_REQUEST_METHODS,
  SIGNIN_RESPONSE_MAX_BYTES,
  SIGNIN_STEP_IMAGE_MAX,
  chatAppOf,
  isBeeperOwnAccount,
  makeError,
  parseActionResult,
  sanitizeLine,
  sanitizeText,
  signinRequestURL,
  type ActionParams,
  type ActionResult,
  type ChatApp,
  type ChatAppAccount,
  type ChatAppKey,
  type ChatLoginField,
  type ChatLoginState,
  type ChatLoginStep,
  type ConnectableChatApp,
  type ErrorBody,
  type SigninHTTPRequest,
} from "@j-inbox/protocol";
import type { BeeperCall, BeeperClient } from "./beeper-client.ts";
import { mapAccount } from "./beeper-map.ts";
import type { Outcome, RequestContext } from "./actions.ts";

type Raw = Record<string, any>;
const isObj = (v: unknown): v is Raw => typeof v === "object" && v !== null && !Array.isArray(v);
const enc = encodeURIComponent;
/** hachi-bridged's field for something a step can do besides taking an answer (its login.ActionField). */
const ACTION_FIELD = "hachi.action";
const err = (code: ErrorBody["code"], message: string): Outcome<never> => ({ ok: false, error: makeError(code, message) });

/** What a website sign-in step asks the sign-in window to collect (Beeper's cookies step, as is). */
/** A new sign-in waits at most this long for the earlier ones to be cancelled at Beeper (the rest happens behind it). */
export const CANCEL_WAIT_MS = 3_000;
/**
 * How long a request step's answer is held for the bridge's next step: under the room's time for one action
 * (REQUEST_TIMEOUT_MS, 15 s), with room for the way there and back.
 */
export const RESPONSE_HOLD_MS = 8_000;
/** The bridge's own wait for its next step (hachi-bridged MaxWait, 120 s), and a little more. */
export const RESPONSE_TIMEOUT_MS = 130_000;
/** How often a request step's answer that got no reply from the bridge is sent again, and how long after each. */
export const RESPONSE_RESENDS = 3;
export const RESPONSE_RESEND_MS = 1_000;

export type SigninRequest = {
  /** The window's title: "J-Inbox: sign in to Instagram". */
  title: string;
  url: string;
  userAgent?: string;
  expectedFinalURLRegex?: string;
  /** optional: the bridge can do without it; a window finishes once every other field has a value. */
  fields: { id: string; name: string; type: "cookie" | "header" | "local_storage"; optional?: true }[];
  /** Beeper's helper script, opaque: run in the page as Beeper's docs say, never read here. */
  extractJS?: string;
};
/** What the window answers: the collected values (secrets: straight to Beeper), or that it was closed or failed. */
export type SigninResult = { fields: Record<string, string>; lastURL?: string } | { closed: true } | { failed: true };
export type SigninWindow = { readonly result: Promise<SigninResult>; close(): void };
/** The Mac's sign-in windows (signin-window.ts; a fake in tests). */
export type SigninWindows = { available(): boolean; open(r: SigninRequest): SigninWindow | null };

export type ChatLoginOptions = {
  client: BeeperClient;
  windows?: SigninWindows | null;
  /** The window's title for an app's name (default "J-Inbox: sign in to Instagram"; the Mac app's, task #414: "Sign in to X"). */
  windowTitle?: (name: string) => string;
  now?: () => number;
  idleMs?: number;
  /** The idle limit while the step is in the phone app (a QR code, a code shown or sent). */
  awayMs?: number;
  maxMs?: number;
  /** How long Beeper may take to start a session (its own deadline, not the request's). */
  createTimeoutMs?: number;
  /** How long chat_login_request holds for the bridge's next step before it answers "connecting" (RESPONSE_HOLD_MS). */
  responseHoldMs?: number;
  /** How long the bridge may take over a request step's answer (RESPONSE_TIMEOUT_MS). */
  responseTimeoutMs?: number;
  /** How long after a request step's answer got no reply it is sent again (RESPONSE_RESEND_MS). */
  responseResendMs?: number;
  /** Waits before a cancel Beeper did not confirm is tried again. */
  cancelRetryMs?: number[];
  /** How long a new start waits for the earlier sessions' cancels (CANCEL_WAIT_MS). */
  cancelWaitMs?: number;
  /** How long one background "wait for the phone" call may take (display steps). */
  waitTimeoutMs?: number;
  /** Ids for sessions (tests). */
  newID?: () => string;
};

type Session = {
  id: string;
  app: ConnectableChatApp;
  bridgeID: string;
  beeperID: string;
  /** Beeper's latest LoginSession body. */
  latest: Raw;
  startedAt: number;
  askedAt: number;
  macWindow: boolean;
  /** A website step goes back to the page, for the iPhone app's own sheet (chat_login_start appWindow), not to the Mac's window. */
  appWindow: boolean;
  /** The sign-in's own requests go back to the page, for the iPhone app to make from the phone's network (chat_login_start appRequests). */
  appRequests: boolean;
  /** The answer to a request step that is arriving in parts (chat_login_request `more`): what came so far. */
  parts: { stepID: string; status: number; url: string; headers: string[][]; chunks: Buffer[]; bytes: number } | null;
  /** How often `latest` was set by something other than a poll's read (a poll that began before it does not put its own, older, answer over it). */
  wrote: number;
  /** The request step whose answer is with the bridge now (its call holds until the bridge's next step): not handed out again. */
  answering: string | null;
  /** The ending, once over (Beeper said so, or this side ended it). */
  over: Pick<ChatLoginState, "status" | "problem" | "account" | "reason"> | null;
  /** When it ended (an ended session stays readable a while after this or the page's last ask). */
  overAt: number;
  /** A last look at Beeper before an idle or run-limit cancel is under way. */
  checking: boolean;
  /** Website values with Beeper now (its call can take a while): the sweep leaves the session alone until they are answered. */
  sending: number;
  /** A form step a submit just failed on: it asks again with `retry`. */
  retryStep: string | null;
  window: SigninWindow | null;
  windowStep: string | null;
  waiting: boolean;
  /** Beeper refused a "wait for the phone" call: only GET from now on. */
  noWait: boolean;
  ctl: AbortController;
};

/** Beeper's field type -> how the page shows it. Beeper's types are suggestions (text, password, email, ...); unknown ones are text. */
function fieldKind(type: unknown, id: string): ChatLoginField["kind"] {
  const t = typeof type === "string" ? type.toLowerCase() : "";
  if (t === "password" || t === "token" || t === "secret") return "password";
  if (t === "email") return "email";
  if (t === "tel" || t === "phone" || t === "phone_number") return "tel";
  if (t === "2fa_code" || t === "code" || t === "otp") return "code";
  if (t === "url") return "url";
  if (t === "select") return "select";
  if (!t && /code/i.test(id)) return "code";
  return "text";
}

function words(v: unknown, max: number): string | undefined {
  return typeof v === "string" ? sanitizeLine(v, max) || undefined : undefined;
}

function instructionsOf(v: unknown): string | undefined {
  if (typeof v !== "string") return undefined;
  const t = sanitizeText(v).trim().slice(0, 1000);
  return t || undefined;
}

/** A field's length as the app says it: a whole number 1-64, else none. */
function lengthOf(v: unknown): number | undefined {
  return typeof v === "number" && Number.isInteger(v) && v >= 1 && v <= 64 ? v : undefined;
}

function prettyID(id: string): string {
  const s = id.replace(/^.*[./]/, "").replace(/[_-]+/g, " ").trim();
  return s ? s[0]!.toUpperCase() + s.slice(1, 200) : "Value";
}

const DATA_IMAGE = /^data:(image\/(?:png|jpeg|gif|webp));base64,([A-Za-z0-9+/]+={0,2})$/;

/** The display a step shows (a QR code, a code, an emoji picture as data: URL only, or nothing). */
function displayStep(step: Raw): ChatLoginStep {
  const d = isObj(step.display) ? step.display : {};
  const base = { kind: "display" as const, stepID: String(step.stepID), ...(instructionsOf(step.instructions) ? { instructions: instructionsOf(step.instructions) } : {}) };
  if ((d.type === "qr" || d.type === "code") && typeof d.data === "string" && d.data.length > 0 && d.data.length <= 4096 && !/[\u0000-\u001f\u007f]/.test(d.data)) return { ...base, show: d.type, data: d.data };
  const m = d.type === "emoji" && typeof d.imageURL === "string" ? DATA_IMAGE.exec(d.imageURL) : null;
  if (m && m[2]!.length <= SIGNIN_STEP_IMAGE_MAX) return { ...base, show: "emoji", image: m[2]!, imageType: m[1] as "image/png" };
  return { ...base, show: "nothing" };
}

function formStep(step: Raw): ChatLoginStep | null {
  const fields: ChatLoginField[] = [];
  for (const f of Array.isArray(step.fields) ? step.fields : []) {
    if (!isObj(f) || typeof f.id !== "string" || !/^[\x21-\x7e]{1,128}$/.test(f.id)) continue;
    const label = words(f.label, 200) ?? words(f.placeholder, 200) ?? prettyID(f.id);
    fields.push({
      id: f.id,
      label,
      kind: fieldKind(f.type, f.id),
      ...(words(f.placeholder, 200) ? { placeholder: words(f.placeholder, 200) } : {}),
      ...(f.optional === true ? { optional: true } : {}),
      ...(words(f.initialValue, 500) ? { initial: words(f.initialValue, 500) } : {}),
      ...(f.type === "select" && Array.isArray(f.options) ? { options: f.options.map((o) => words(o, 100)).filter((o): o is string => !!o).slice(0, 10) } : {}),
      // The app's own lengths, when hachi-bridged passes them (X's passcode: 4 and 4).
      ...(lengthOf(f.minLength) ? { minLength: lengthOf(f.minLength) } : {}),
      ...(lengthOf(f.maxLength) ? { maxLength: lengthOf(f.maxLength) } : {}),
    });
    if (fields.length >= 10) break;
  }
  if (!fields.length) return null;
  return { kind: "form", stepID: String(step.stepID), fields, ...(instructionsOf(step.instructions) ? { instructions: instructionsOf(step.instructions) } : {}), ...formPicture(step) };
}

const PICTURE_TYPES = ["image/png", "image/jpeg", "image/gif", "image/webp"] as const;

/** The first picture a form step carries (hachi-bridged's attachments, data: URLs: a captcha to read), if the page can show it. */
function formPicture(step: Raw): { image?: string; imageType?: (typeof PICTURE_TYPES)[number] } {
  for (const a of Array.isArray(step.attachments) ? step.attachments : []) {
    if (!isObj(a) || typeof a.url !== "string") continue;
    const m = /^data:(image\/(?:png|jpeg|gif|webp));base64,([A-Za-z0-9+/]+={0,2})$/.exec(a.url);
    if (m && m[2]!.length <= SIGNIN_STEP_IMAGE_MAX) return { image: m[2], imageType: m[1] as (typeof PICTURE_TYPES)[number] };
  }
  return {};
}

/**
 * hachi-bridged's http_request step's request as the page may have it, or null: a method the protocol knows, an https
 * address of one of the app's own sign-in hosts (signinRequestURL: as that function writes it), headers as [name, value] pairs, a small body.
 */
function httpRequestOf(app: ConnectableChatApp, raw: unknown): SigninHTTPRequest | null {
  if (!isObj(raw)) return null;
  const method = typeof raw.method === "string" ? raw.method.toUpperCase() : "";
  if (!(SIGNIN_REQUEST_METHODS as readonly string[]).includes(method)) return null;
  // The address goes on as the check read it (signinRequestURL), never as the bridge wrote it.
  const url = typeof raw.url === "string" && raw.url.length <= 4096 ? signinRequestURL(app, raw.url) : null;
  if (!url) return null;
  const list = raw.headers === undefined ? [] : raw.headers;
  if (!Array.isArray(list) || list.length > SIGNIN_REQUEST_MAX_HEADERS) return null;
  const headers: string[][] = [];
  for (const h of list) {
    if (!Array.isArray(h) || h.length !== 2 || typeof h[0] !== "string" || typeof h[1] !== "string" || !h[0] || h[0].length > 256 || h[1].length > 16_384) return null;
    headers.push([h[0], h[1]]);
  }
  const body = raw.bodyBase64;
  if (body !== undefined && (typeof body !== "string" || body.length > SIGNIN_REQUEST_MAX_BODY_BASE64)) return null;
  return { method: method as SigninHTTPRequest["method"], url, headers, ...(typeof body === "string" && body ? { bodyBase64: body } : {}) };
}

/** A cookies step's URL: https, or http on this computer only (a local test page). */
function signinURL(raw: unknown): URL | null {
  if (typeof raw !== "string" || raw.length > 4096) return null;
  try {
    const u = new URL(raw);
    if (u.username || u.password) return null;
    if (u.protocol === "https:") return u;
    if (u.protocol === "http:" && (u.hostname === "127.0.0.1" || u.hostname === "localhost")) return u;
    return null;
  } catch {
    return null;
  }
}

function cookieFields(step: Raw): SigninRequest["fields"] | null {
  const out: SigninRequest["fields"] = [];
  for (const f of Array.isArray(step.fields) ? step.fields : []) {
    if (!isObj(f) || typeof f.id !== "string" || !f.id || f.id.length > 128) continue;
    const type = f.type === "header" || f.type === "local_storage" ? f.type : "cookie";
    const name = typeof f.name === "string" && f.name ? f.name.slice(0, 256) : f.id;
    out.push({ id: f.id, name, type, ...(f.optional === true ? { optional: true as const } : {}) });
    if (out.length >= 32) break;
  }
  return out.length ? out : null;
}

/**
 * The network wants the person to confirm this sign-in in its own app or email first (mautrix-meta's
 * checkpoint, challenge and consent errors on Instagram; a verification step it cannot complete). Where
 * there is no sign-in window (a cloud inbox) that is the same as a website step: it cannot go on here.
 */
const CHECKPOINT = /^FI\.MAU\.(?:META_(?:CHECKPOINT|CHALLENGE|CONSENT)_ERROR|META_UNSUPPORTED_WEB_CHECKPOINT|META_WEB_CHECKPOINT_CAPTCHA|META_UNSUPPORTED_CAA_STEP|IG_CAA_FALLBACK_DISABLED)$/;
/**
 * The session's error as the page may show it: the bridge's code and its words, cut to size. Not the
 * catch-all FI.MAU.LOGIN_FAILED, whose words are a program's error text, not the owner's.
 */
const reasonOf = (r: Raw): Pick<ChatLoginState, "reason"> => {
  const e = isObj(r.error) ? r.error : null;
  const code = typeof e?.code === "string" && e.code !== "FI.MAU.LOGIN_FAILED" ? e.code.trim().slice(0, 100) : "";
  const message = typeof e?.message === "string" ? e.message.trim().slice(0, 300) : "";
  return code && message ? { reason: { code, message } } : {};
};
const checkpointOf = (r: Raw) => isObj(r.error) && typeof r.error.code === "string" && CHECKPOINT.test(r.error.code);

/** Who the owner is on the account a session connected. */
function accountName(raw: Raw): string | undefined {
  const acc = isObj(raw.account) ? raw.account : isObj(raw.currentStep) && isObj(raw.currentStep.account) ? raw.currentStep.account : null;
  const u = acc && isObj(acc.user) ? acc.user : isObj(raw.login) && isObj(raw.login.user) ? raw.login.user : null;
  if (!u) return undefined;
  return [u.fullName, u.username, u.phoneNumber, u.email].map((v) => words(v, 200)).find((v) => v);
}

function bridgesIn(body: unknown): Raw[] {
  const items = isObj(body) && Array.isArray(body.items) ? body.items : Array.isArray(body) ? body : [];
  return items.filter((b: unknown): b is Raw => isObj(b) && typeof b.id === "string" && b.id.length > 0 && b.id.length <= 200);
}

/** The bridge a new account of an app would use: one that can take it, on this computer first. */
export function bridgeForNew(bridges: Raw[]): Raw | null {
  const can = bridges.filter((b) => b.status === "available" || (b.status === "connected" && (b.supportsMultipleAccounts === true || !(Number(b.activeAccountCount) > 0))));
  return can.find((b) => b.provider === "local") ?? can.find((b) => b.provider === "cloud") ?? can[0] ?? null;
}

const NEEDS_RECONNECT = new Set(["connection_required", "reconnect_required", "attention_required"]);

function appAccount(raw: Raw): ChatAppAccount | null {
  const a = mapAccount(raw);
  if (!a) return null;
  return {
    accountID: a.accountID,
    ...(a.name ? { name: a.name } : {}),
    status: (ACCOUNT_STATUSES as readonly string[]).includes(a.status) ? a.status : "unknown",
    ...(a.statusText ? { statusText: a.statusText } : {}),
    needsReconnect: NEEDS_RECONNECT.has(a.status),
    removable: a.removable === true,
  };
}

/** The promise's answer, or "late" once the signal fires first. */
function beforeAbort<T>(p: Promise<T>, signal: AbortSignal | undefined): Promise<T | "late"> {
  if (!signal) return p;
  if (signal.aborted) return Promise.resolve("late");
  return new Promise((resolve) => {
    const onAbort = () => resolve("late");
    signal.addEventListener("abort", onAbort, { once: true });
    p.then(
      (v) => {
        signal.removeEventListener("abort", onAbort);
        resolve(v);
      },
      () => {
        signal.removeEventListener("abort", onAbort);
        resolve("late");
      },
    );
  });
}

let seq = 0;
const randomID = () => `cl_${crypto.randomUUID().replace(/-/g, "").slice(0, 20)}${(++seq).toString(36)}`;

export function createChatLogin(o: ChatLoginOptions) {
  const client = o.client;
  const now = o.now ?? Date.now;
  const idleMs = o.idleMs ?? CHAT_LOGIN_IDLE_MS;
  const awayMs = o.awayMs ?? CHAT_LOGIN_AWAY_MS;
  const maxMs = o.maxMs ?? CHAT_LOGIN_MAX_MS;
  const waitTimeoutMs = o.waitTimeoutMs ?? 120_000;
  const createTimeoutMs = o.createTimeoutMs ?? 60_000;
  const responseHoldMs = o.responseHoldMs ?? RESPONSE_HOLD_MS;
  const responseTimeoutMs = o.responseTimeoutMs ?? RESPONSE_TIMEOUT_MS;
  const responseResendMs = o.responseResendMs ?? RESPONSE_RESEND_MS;
  const cancelWaitMs = o.cancelWaitMs ?? CANCEL_WAIT_MS;
  const cancelRetryMs = o.cancelRetryMs ?? [2_000, 10_000, 30_000, 60_000];
  const sessions = new Map<string, Session>();
  const call = (ctx: RequestContext) => ({ signal: ctx.signal });
  const pathOf = (bridgeID: string, beeperID: string) => `/v1/bridges/${enc(bridgeID)}/login-sessions/${enc(beeperID)}`;
  const sessionPath = (s: Session) => pathOf(s.bridgeID, s.beeperID);

  /** Beeper sessions whose cancel Beeper did not confirm (it was not reachable): tried again, and before every start. */
  const unconfirmed = new Map<string, { bridgeID: string; beeperID: string; tries: number; timer?: ReturnType<typeof setTimeout> }>();
  const CANCEL_AGAIN = new Set<string>(["UNKNOWN_OUTCOME", "TIMEOUT", "CHAT_SERVICE_DOWN", "RATE_LIMITED", "INTERNAL"]);

  /** Cancels a session on Beeper. Gone already (404) or refused for good: done. Not reachable: tried again later. */
  async function cancelAt(bridgeID: string, beeperID: string): Promise<void> {
    const key = `${bridgeID}\n${beeperID}`;
    const was = unconfirmed.get(key);
    if (was?.timer) clearTimeout(was.timer);
    const r = await client.write("DELETE", pathOf(bridgeID, beeperID), undefined, { timeoutMs: 10_000 }).catch(() => null);
    if (r && (r.ok || !CANCEL_AGAIN.has(r.error.code))) {
      unconfirmed.delete(key);
      return;
    }
    const u = unconfirmed.get(key) ?? { bridgeID, beeperID, tries: 0 };
    if (u.tries >= cancelRetryMs.length) {
      unconfirmed.delete(key);
      return;
    }
    const wait = cancelRetryMs[u.tries]!;
    u.tries++;
    u.timer = setTimeout(() => {
      if (unconfirmed.get(key) === u) void cancelAt(bridgeID, beeperID);
    }, wait);
    (u.timer as { unref?: () => void }).unref?.();
    unconfirmed.set(key, u);
  }

  /** Ends a session here: the window closes, Beeper cancels it (tried again if Beeper does not confirm), and polls get `ending`. */
  async function end(s: Session, ending: NonNullable<Session["over"]>, cancelAtBeeper: boolean) {
    if (!s.over) {
      s.over = ending;
      s.overAt = now();
    }
    s.window?.close();
    s.window = null;
    // An answer that was arriving in parts (its Set-Cookie headers, up to 10 MB of a page) is of no use once the
    // sign-in is over: it stayed in memory until the session was swept, minutes later.
    s.parts = null;
    s.ctl.abort();
    if (cancelAtBeeper) await cancelAt(s.bridgeID, s.beeperID);
  }

  /**
   * Whether Beeper's latest answer ended the session (connected, cancelled, failed); if so it is
   * over here too, whoever learnt it (a poll, the background wait for the phone, a website step).
   */
  function settle(s: Session): boolean {
    if (s.over) return true;
    const r = s.latest;
    const step = isObj(r.currentStep) ? r.currentStep : null;
    let ending: NonNullable<Session["over"]> | null = null;
    if (r.status === "complete" || step?.type === "complete") {
      const name = accountName(r);
      ending = { status: "done", account: name ? { name } : {} };
    } else if (r.status === "cancelled") ending = { status: "cancelled" };
    else if (r.status === "failed") ending = !s.macWindow && checkpointOf(r) ? { status: "cancelled", problem: "needs-mac", ...reasonOf(r) } : { status: "failed", ...reasonOf(r) };
    else if (!s.macWindow && checkpointOf(r)) {
      // Still open there (the same form again, with the error): it would only fail again. Cancelled there too.
      void end(s, { status: "cancelled", problem: "needs-mac", ...reasonOf(r) }, true);
      return true;
    } else if (step?.type === "cookies" && isObj(r.error)) {
      // The app refused the session the site gave (blocked, rate limited, a cookie missing): the bridge shows the same
      // website step again with the reason. The window or sheet has closed by now and is not opened twice for a step, so the
      // page would say "Waiting for you to sign in…" until the sign-in expired (connector sign-in review, 2026-11-16). It
      // ends here with the app's own reason, whichever call or poll learnt it (task #570: X's comes with a phone's answer);
      // Try again starts a new one. The step with no reason is the bridge asking for the site again
      // (rare, 2026-11-16): a new ask, which the page opens the site for again.
      void end(s, { status: "failed", ...reasonOf(r) }, true);
      return true;
    }
    if (!ending) return false;
    void end(s, ending, false);
    return true;
  }

  /** Beeper's session body -> what the page sees; opens a sign-in window for a website step. */
  function stateOf(s: Session): ChatLoginState {
    const base = { sessionID: s.id, app: s.app };
    if (settle(s)) return { ...base, ...s.over! };
    const r = s.latest;
    const step = isObj(r.currentStep) ? r.currentStep : null;
    if (step?.type === "user_input" && typeof step.stepID === "string") {
      const form = formStep(step);
      // A form with an error is one that was refused, however that was learnt: the submit's own answer, or later (task #570:
      // X's passcode, whose check runs through the phone's requests).
      if (form) return { ...base, status: "input", step: form, ...(s.retryStep === step.stepID || isObj(r.error) ? { retry: true as const, ...reasonOf(r) } : {}) };
    }
    if (step?.type === "display_and_wait" && typeof step.stepID === "string") {
      waitForPhone(s, step.stepID);
      return { ...base, status: "waiting", step: displayStep(step) };
    }
    if (step?.type === "cookies" && typeof step.stepID === "string") return websiteStep(s, step);
    // A request whose answer the bridge is still taking in is not asked of the phone again: the sign-in is connecting.
    if (step?.type === "http_request" && typeof step.stepID === "string" && step.stepID !== s.answering) return requestStep(s, step);
    return { ...base, status: "waiting" };
  }

  /**
   * hachi-bridged's http_request step: one request of the sign-in for the owner's phone to make (protocol chat-login.ts
   * signinHTTPRequest says why). Handed to the page only when it asked for them, and only to the app's own hosts over
   * https: anything else ends the sign-in here, so the phone is never asked to go where an inbox names.
   */
  function requestStep(s: Session, step: Raw): ChatLoginState {
    const base = { sessionID: s.id, app: s.app };
    const request = s.appRequests ? httpRequestOf(s.app, step.request) : null;
    if (!request) {
      void end(s, { status: "failed" }, true);
      return { ...base, ...s.over! };
    }
    return { ...base, status: "waiting", step: { kind: "request", stepID: String(step.stepID), site: new URL(request.url).hostname.slice(0, 253), request } };
  }

  function websiteStep(s: Session, step: Raw): ChatLoginState {
    const base = { sessionID: s.id, app: s.app };
    const url = signinURL(step.url);
    const fields = cookieFields(step);
    if (!url || !fields) {
      void end(s, { status: "failed" }, true);
      return { ...base, ...s.over! };
    }
    const site = url.hostname.slice(0, 253);
    if (s.appWindow) {
      // Task #489 (round 3): a helper script longer than the iPhone app's sheet takes (SIGNIN_EXTRACT_JS_MAX, protocol signinRequest) was left out of the request, so the sheet opened but could not collect what the bridge needs and the sign-in failed with no reason. It ends here instead, as hachi-bridged ends a step it cannot show (its UNSUPPORTED_STEP reason, which the page already words as "<app> asked for a step that Hachi can't show yet."): a reason, not a new problem, so a page or iPhone app older than this connector still reads the state.
      if (typeof step.extractJS === "string" && step.extractJS.length > SIGNIN_EXTRACT_JS_MAX) {
        void end(s, { status: "failed", reason: { code: "UNSUPPORTED_STEP", message: `This sign-in's website step has a helper script of ${step.extractJS.length.toLocaleString("en-US")} characters; the iPhone app takes at most ${SIGNIN_EXTRACT_JS_MAX.toLocaleString("en-US")}.` } }, true);
        return { ...base, ...s.over! };
      }
      // The iPhone app shows the site in a sheet of its own and gives back what it collected (chat_login_website).
      const request: SigninRequest = {
        title: `Sign in to ${CHAT_APP_NAMES[s.app]}`,
        url: url.href,
        fields,
        ...(typeof step.userAgent === "string" && step.userAgent && step.userAgent.length <= 1000 ? { userAgent: step.userAgent } : {}),
        ...(typeof step.expectedFinalURLRegex === "string" && step.expectedFinalURLRegex && step.expectedFinalURLRegex.length <= 2000 ? { expectedFinalURLRegex: step.expectedFinalURLRegex } : {}),
        ...(typeof step.extractJS === "string" && step.extractJS && step.extractJS.length <= SIGNIN_EXTRACT_JS_MAX ? { extractJS: step.extractJS } : {}),
      };
      return { ...base, status: "waiting", step: { kind: "website", stepID: String(step.stepID), site, request } };
    }
    if (!s.macWindow) {
      // Which website step it was, for a page that words them apart (task #570).
      void end(s, { status: "cancelled", problem: "needs-mac", reason: { code: String(step.stepID).slice(0, 100) || "WEBSITE", message: "This check needs the website." } }, true);
      return { ...base, ...s.over! };
    }
    if (s.windowStep !== step.stepID) {
      s.windowStep = String(step.stepID);
      s.window?.close();
      s.window = null;
      const windows = o.windows;
      const w = windows && windows.available()
        ? windows.open({
            title: (o.windowTitle ?? ((n: string) => `J-Inbox: sign in to ${n}`))(CHAT_APP_NAMES[s.app]),
            url: url.href,
            fields,
            ...(typeof step.userAgent === "string" && step.userAgent && step.userAgent.length <= 1000 ? { userAgent: step.userAgent } : {}),
            ...(typeof step.expectedFinalURLRegex === "string" && step.expectedFinalURLRegex.length <= 2000 ? { expectedFinalURLRegex: step.expectedFinalURLRegex } : {}),
            // Task #489 (round 3): the window's own limit for the helper script (SIGNIN_WINDOW_EXTRACT_JS_MAX, the value it always had), not a number typed here and not the iPhone app's smaller SIGNIN_EXTRACT_JS_MAX: no schema sits between this and signin-window.ts, and X's scripts (task #414) come close to the iPhone app's limit, so a smaller one would leave a working script out without a word. This window is still reached (the self-hosted Mac app's `j-inbox hosted run`, task #414: service.ts passes its windows), so it stays.
            ...(typeof step.extractJS === "string" && step.extractJS.length <= SIGNIN_WINDOW_EXTRACT_JS_MAX ? { extractJS: step.extractJS } : {}),
          })
        : null;
      if (!w) {
        void end(s, { status: "failed", problem: "no-window" }, true);
        return { ...base, ...s.over! };
      }
      s.window = w;
      const stepID = String(step.stepID);
      void w.result.then(async (r) => {
        if (s.over || s.window !== w) return;
        s.window = null;
        if ("closed" in r) return end(s, { status: "cancelled", problem: "window-closed" }, true);
        if ("failed" in r) return end(s, { status: "failed", problem: "no-window" }, true);
        await sendWebsite(s, stepID, r);
      });
    }
    return { ...base, status: "waiting", step: { kind: "browser", stepID: String(step.stepID), site, window: "open" } };
  }

  /** A website's values (the Mac's window or the iPhone app collected them), straight to Beeper: never kept, never logged. */
  async function sendWebsite(s: Session, stepID: string, r: { fields: Record<string, string>; lastURL?: string }): Promise<void> {
    // The person just signed in (the Mac's window may have been open for minutes while the phone that started it was
    // locked and did not ask): not idle. Until Beeper answers, the sweep leaves the session alone, so a slow bridge
    // (it connects the new account before it answers) is not cancelled under the person at the last moment.
    s.sending++;
    s.askedAt = now();
    let out: Awaited<ReturnType<typeof client.write>>;
    try {
      out = await client.write("POST", `${sessionPath(s)}/steps/${enc(stepID)}`, { type: "cookies", fields: r.fields, ...(r.lastURL && r.lastURL.length <= 4096 ? { lastURL: r.lastURL } : {}), source: "webview" }, { signal: s.ctl.signal, timeoutMs: 60_000 });
    } finally {
      s.sending--;
      s.askedAt = now();
    }
    if (s.over) return;
    if (out.ok && isObj(out.body)) {
      s.latest = out.body;
      s.wrote++;
      settle(s);
    } else void end(s, { status: "failed" }, true);
  }

  /**
   * The phone's answer to a request step (or that it had none), straight to hachi-bridged: never kept, never logged.
   * The bridge answers that call only when its next thing shows (the next request, the next step, the end), which can
   * take up to its own two minutes (scripts it fetches itself between two of the phone's requests). The page's call has
   * the room's 15 s: it is held for `responseHoldMs` at most, then answers "connecting" while the bridge's answer is
   * taken in behind it, and the page's polls show what came (a review of #222, 2026-11-16: a slow bridge made the
   * page say Try again, which cancelled a sign-in that was working). A call that got no answer (a timeout, the network)
   * ends nothing. The bridge may have the answer all the same, or never got it: the computer reads where the bridge
   * stands, and while it still asks this same request the same answer is sent again, a few times (the bridge takes an
   * answer it has already only as a wait). Until then the step is not handed to the page again: the page runs a step
   * once, so the sign-in sat until the bridge gave up a minute later (a review of #222, 2026-11-16). The answer
   * is held for those tries only, in memory. Only the bridge's own refusal ends the sign-in.
   */
  async function sendResponse(s: Session, stepID: string, body: Raw): Promise<void> {
    s.answering = stepID;
    const sent = (async () => {
      try {
        for (let tries = 0; ; tries++) {
          const out = await client.write("POST", `${sessionPath(s)}/steps/${enc(stepID)}`, { type: "http_response", ...body }, { signal: s.ctl.signal, timeoutMs: responseTimeoutMs });
          if (s.over) return;
          if (out.ok && isObj(out.body)) {
            s.latest = out.body;
            s.wrote++;
            settle(s);
            return;
          }
          if (out.ok || !(out.error.code === "UNKNOWN_OUTCOME" || out.error.code === "TIMEOUT" || out.error.code === "CHAT_SERVICE_DOWN")) return void end(s, { status: "failed" }, true);
          // No answer. Out of tries: left as it is for the polls, and the step may go to the page again.
          if (tries >= RESPONSE_RESENDS) return;
          await new Promise((r) => setTimeout(r, responseResendMs));
          if (s.over) return;
          const now = await client.get(sessionPath(s), { timeoutMs: 10_000 }).catch(() => null);
          if (s.over) return;
          if (now?.ok && isObj(now.body)) {
            const step = isObj(now.body.currentStep) ? now.body.currentStep : null;
            // The bridge went on (the next request, the next step, the end): it had the answer.
            if (step?.type !== "http_request" || step.stepID !== stepID) {
              s.latest = now.body;
              s.wrote++;
              settle(s);
              return;
            }
          }
        }
      } finally {
        if (s.answering === stepID) s.answering = null;
      }
    })();
    let timer: ReturnType<typeof setTimeout> | undefined;
    await Promise.race([sent, new Promise<void>((r) => (timer = setTimeout(r, responseHoldMs)))]);
    clearTimeout(timer);
  }

  /**
   * A display step (a QR code, a code for the phone): Beeper's mautrix sign-ins move on once a
   * client waits on the step (POST .../steps/{stepID} {type: display_and_wait}), which answers with
   * the next state. Run that in the background while the page asks with GET; one at a time.
   */
  function waitForPhone(s: Session, stepID: string) {
    if (s.waiting || s.noWait || s.over) return;
    s.waiting = true;
    void (async () => {
      try {
        const t0 = now();
        const out = await client.write("POST", `${sessionPath(s)}/steps/${enc(stepID)}`, { type: "display_and_wait" }, { signal: s.ctl.signal, timeoutMs: waitTimeoutMs });
        if (s.over) return;
        if (out.ok && isObj(out.body)) {
          s.latest = out.body;
          s.wrote++;
          if (settle(s)) return;
          // An answer at once with the same step: Beeper does not hold the call; do not ask in a tight loop.
          if (now() - t0 < 1000 && isObj(out.body.currentStep) && out.body.currentStep.stepID === stepID) await new Promise((r) => setTimeout(r, 3000));
        } else if (!out.ok && (out.status ?? 0) >= 500) {
          // Beeper answered that the wait failed: the sign-in is over there (Discord asked for a captcha from a server's
          // address, 2026-11-09). Say so now; asked again it would only fail again until the idle limit.
          void end(s, { status: "failed", ...(/captcha/i.test(out.detail ?? "") ? { problem: "needs-mac" as const } : {}) }, true);
          return;
        } else if (!out.ok && ["BAD_PARAMS", "CONFLICT", "NOT_FOUND", "NOT_ALLOWED"].includes(out.error.code)) {
          s.noWait = true;
        } else await new Promise((r) => setTimeout(r, 1000));
      } finally {
        s.waiting = false;
      }
      // Still on a display step: wait again (the QR code was replaced, or the call ran out of time).
      if (!s.over && sessions.get(s.id) === s && isObj(s.latest.currentStep) && s.latest.currentStep.type === "display_and_wait") waitForPhone(s, String(s.latest.currentStep.stepID));
    })();
  }

  /**
   * An action on a display step (task #570: "use a code instead" while an approval is waited for). The bridge's answer is
   * the step the action leads to, which may take it a while: held for `responseHoldMs` at most, then the polls show it. The
   * background wait for the phone goes on beside it and ends with the same step.
   */
  async function actOnDisplay(s: Session, stepID: string, fields: Record<string, string>): Promise<void> {
    const before = s.wrote;
    const sent = (async () => {
      let out: BeeperCall = await client.write("POST", `${sessionPath(s)}/steps/${enc(stepID)}`, { type: "display_and_wait", fields }, { signal: s.ctl.signal, timeoutMs: waitTimeoutMs });
      // Refused (the step moved on meanwhile): where does the sign-in stand now?
      if (!out.ok && !s.over) out = await client.get(sessionPath(s), { timeoutMs: 10_000 });
      if (s.over || s.wrote !== before || !out.ok || !isObj(out.body)) return;
      s.latest = out.body;
      s.wrote++;
      settle(s);
    })().catch(() => undefined);
    let timer: ReturnType<typeof setTimeout> | undefined;
    await Promise.race([sent, new Promise<void>((r) => (timer = setTimeout(r, responseHoldMs)))]);
    clearTimeout(timer);
  }

  function ended(s: Session) {
    return s.over !== null;
  }

  /**
   * Whether the person is likely in another app: a display step (a QR code to scan, a code to type
   * on the phone) or a form asking for a code that was sent to them, or for a password. A phone's browser does not ask
   * while it is in the background, so such a step gets the longer idle limit.
   */
  function away(s: Session): boolean {
    const step = isObj(s.latest.currentStep) ? s.latest.currentStep : null;
    // The person is on the website in the app's sheet (the page waits behind it), or in the window on the Mac (task #414:
    // the self-hosted Mac app's, opened from a phone that may lock while they sign in at the Mac).
    // Or the app is making a request for the bridge (the page waits behind that too).
    if (step?.type === "display_and_wait" || (step?.type === "cookies" && (s.appWindow || s.window !== null)) || (step?.type === "http_request" && s.appRequests)) return true;
    if (step?.type !== "user_input" || !Array.isArray(step.fields)) return false;
    // A password too: the person may be in their password manager, which takes longer than a minute for many (connector
    // sign-in review, 2026-11-16: a password form was cancelled after 60 s away, and the sign-in was lost).
    return step.fields.some((f: unknown) => isObj(f) && typeof f.id === "string" && ["code", "password"].includes(fieldKind(f.type, f.id)));
  }

  /**
   * Past a limit: unless Beeper already finished it (the phone did, while the page was in the
   * background), it is cancelled on Beeper. Beeper is asked first, so a connected account is never
   * reported as expired or cancelled.
   */
  async function limit(s: Session, ending: NonNullable<Session["over"]>, forget: boolean) {
    if (s.checking || settle(s)) return;
    s.checking = true;
    try {
      const r = await client.get(sessionPath(s), { timeoutMs: 10_000 }).catch(() => null);
      // A website's values went to Beeper while this looked: that call's answer decides (the next sweep looks again).
      if (s.over || s.sending > 0) return;
      if (r?.ok && isObj(r.body)) {
        s.latest = r.body;
        s.wrote++;
        if (settle(s)) return;
      }
      await end(s, ending, true);
      if (forget) sessions.delete(s.id);
    } finally {
      s.checking = false;
    }
  }

  /** Over sessions stay readable a while (the page's next ask, also from a phone back from the background), then go. */
  function sweep() {
    const t = now();
    for (const s of sessions.values()) {
      if (ended(s) || settle(s)) {
        if (t - Math.max(s.askedAt, s.overAt) > awayMs) sessions.delete(s.id);
        continue;
      }
      // Its website values are with Beeper (that call has its own minute): no limit cuts it off mid-way.
      if (s.sending > 0) continue;
      if (t - s.startedAt > maxMs) void limit(s, { status: "expired" }, false);
      else if (t - s.askedAt > (away(s) ? awayMs : idleMs)) void limit(s, { status: "cancelled" }, true);
    }
  }
  const timer = setInterval(sweep, 5_000);
  (timer as { unref?: () => void }).unref?.();

  async function bridges(ctx: RequestContext): Promise<Raw[] | ErrorBody> {
    const r = await client.get("/v1/bridges", call(ctx));
    return r.ok ? bridgesIn(r.body) : r.error;
  }

  async function chat_apps(_p: ActionParams<"chat_apps">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"chat_apps">>> {
    const all = await bridges(ctx);
    if (!Array.isArray(all)) return { ok: false, error: all };
    const byApp = new Map<ChatAppKey, Raw[]>();
    for (const b of all) {
      const app = chatAppOf(b);
      if (!app) continue;
      byApp.set(app, [...(byApp.get(app) ?? []), b]);
    }
    const apps = CHAT_APP_KEYS.filter((k) => byApp.has(k));
    const items: ChatApp[] = await Promise.all(
      apps.map(async (app): Promise<ChatApp> => {
        const list = byApp.get(app)!;
        const accounts: ChatAppAccount[] = [];
        const seen = new Set<string>();
        for (const b of list)
          for (const raw of Array.isArray(b.accounts) ? b.accounts : []) {
            if (!isObj(raw) || isBeeperOwnAccount(raw)) continue;
            const a = appAccount({ ...raw, bridge: isObj(raw.bridge) ? raw.bridge : { id: b.id, type: b.type, provider: b.provider } });
            if (a && !seen.has(a.accountID) && accounts.length < 20) {
              seen.add(a.accountID);
              accounts.push(a);
            }
          }
        const pick = app === "imessage" ? null : bridgeForNew(list);
        let flows: ChatApp["flows"] = [];
        if (pick) {
          const f = await client.get(`/v1/bridges/${enc(pick.id)}/login-flows`, call(ctx));
          const raw = f.ok && isObj(f.body) && Array.isArray(f.body.items) ? f.body.items : [];
          flows = raw
            .filter((x: unknown): x is Raw => isObj(x) && typeof x.id === "string" && /^[A-Za-z0-9_.:-]{1,128}$/.test(x.id))
            .slice(0, 8)
            .map((x: Raw) => ({ id: x.id, name: words(x.name, 100) ?? x.id.slice(0, 100) }));
        }
        const full = !pick && list.some((b) => b.status === "limit_reached" || b.status === "connected");
        return { app, state: pick ? "available" : full ? "full" : "unavailable", onDevice: pick ? pick.provider === "local" : list.some((b) => b.provider === "local"), flows, accounts };
      }),
    );
    const checked = parseActionResult("chat_apps", { items });
    return checked.ok ? { ok: true, data: checked.value } : err("INTERNAL", "The chat service sent chat apps J-Inbox could not read.");
  }

  async function chat_login_start(p: ActionParams<"chat_login_start">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"chat_login_start">>> {
    // One sign-in at a time: an earlier one is cancelled first (and any cancel Beeper did not confirm), so it never blocks this one.
    // Waited for at most CANCEL_WAIT_MS: Beeper may take its time to let go of a session waiting on a phone (Discord's QR code took
    // 10 s, 2026-11-09), and the start must fit in the request; the cancels go on behind it (and are tried again if need be).
    const cancels = Promise.all([
      ...[...sessions.values()].filter((s) => !ended(s)).map((s) => end(s, { status: "cancelled" }, true)),
      ...[...unconfirmed.values()].map((u) => cancelAt(u.bridgeID, u.beeperID)),
    ]);
    let waited: ReturnType<typeof setTimeout> | undefined;
    await Promise.race([cancels, new Promise<void>((r) => (waited = setTimeout(r, cancelWaitMs)))]);
    clearTimeout(waited);
    const all = await bridges(ctx);
    if (!Array.isArray(all)) return { ok: false, error: all };
    const mine = all.filter((b) => chatAppOf(b) === p.app);
    let bridge: Raw | null;
    const body: Record<string, string | boolean> = {};
    if (p.accountID) {
      bridge = mine.find((b) => Array.isArray(b.accounts) && b.accounts.some((a: unknown) => isObj(a) && a.accountID === p.accountID)) ?? null;
      const acc = bridge?.accounts.find((a: Raw) => isObj(a) && a.accountID === p.accountID);
      if (!bridge || !acc || isBeeperOwnAccount(acc)) return err("NOT_FOUND", `That ${CHAT_APP_NAMES[p.app]} account is not connected here any more.`);
      body.accountID = p.accountID;
      if (typeof acc.loginID === "string" && acc.loginID) body.loginID = acc.loginID;
    } else {
      bridge = bridgeForNew(mine);
      if (!bridge) return err("NOT_SUPPORTED", `A ${CHAT_APP_NAMES[p.app]} account cannot be added here right now.`);
    }
    if (p.flowID) body.flowID = p.flowID;
    // hachi-bridged then hands the sign-in's requests to the app's own hosts back as http_request steps (requestStep below).
    // Only for an app that has hosts for it (X): a bridge from before this refuses a field it does not know, and every
    // other app's sign-in from the iPhone app would have failed at its start (2026-11-16, review of #222).
    const appRequests = p.appRequests === true && !!SIGNIN_REQUEST_HOSTS[p.app as ChatAppKey];
    if (appRequests) body.clientHTTP = true;
    if (ctx.signal?.aborted) return err("TIMEOUT", "The sign-in did not start in time. Try again.");
    // The start runs on its own deadline, not the request's: if Beeper answers after the page was
    // answered, that session is cancelled at once, so it never blocks the next attempt.
    const bridgeID = String(bridge.id);
    const creating = client.write("POST", `/v1/bridges/${enc(bridgeID)}/login-sessions`, body, { timeoutMs: createTimeoutMs });
    const r: BeeperCall | "late" = await beforeAbort(creating, ctx.signal);
    if (r === "late") {
      void creating.then((late) => {
        if (late.ok && isObj(late.body) && typeof late.body.loginSessionID === "string" && late.body.loginSessionID) return cancelAt(bridgeID, late.body.loginSessionID);
      }, () => undefined);
      return err("CHAT_SERVICE_DOWN", "The sign-in did not start in time. Try again.");
    }
    // The app refused the start and the bridge says why (WhatsApp cannot be reached, our client is out of date): a sign-in
    // that ended, with that reason. As a failed call it read as the chat service being down, whatever had happened.
    const refused = !r.ok && r.code && r.detail && r.code !== "FI.MAU.LOGIN_FAILED" ? { status: "failed", error: { code: r.code, message: r.detail } } : null;
    if (!r.ok && !refused) {
      if (r.error.code === "CONFLICT") return err("CONFLICT", "Another sign-in is still finishing. Try again in a minute.");
      return { ok: false, error: r.error.code === "UNKNOWN_OUTCOME" ? makeError("CHAT_SERVICE_DOWN", "The sign-in did not start. Try again.") : r.error };
    }
    const began = refused ?? (r.ok ? r.body : null);
    if (!isObj(began) || (!refused && (typeof began.loginSessionID !== "string" || !began.loginSessionID))) return err("CHAT_SERVICE_DOWN", "The sign-in did not start. Try again.");
    const t = now();
    const s: Session = { id: (o.newID ?? randomID)(), app: p.app, bridgeID, beeperID: refused ? "" : began.loginSessionID, latest: began, startedAt: t, askedAt: t, macWindow: p.macWindow !== false, appWindow: p.appWindow === true, appRequests, wrote: 0, parts: null, answering: null, over: null, overAt: 0, checking: false, sending: 0, retryStep: null, window: null, windowStep: null, waiting: false, noWait: false, ctl: new AbortController() };
    sessions.set(s.id, s);
    return answer(s);
  }

  function answer(s: Session): Outcome<ChatLoginState> {
    const checked = parseActionResult("chat_login_poll", stateOf(s));
    if (checked.ok) return { ok: true, data: checked.value };
    void end(s, { status: "failed" }, true);
    return { ok: true, data: { sessionID: s.id, app: s.app, status: "failed" } };
  }

  const gone = () => err("NOT_FOUND", "This sign-in is over. Start again.");

  async function chat_login_poll(p: ActionParams<"chat_login_poll">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"chat_login_poll">>> {
    const s = sessions.get(p.sessionID);
    if (!s) return gone();
    s.askedAt = now();
    if (ended(s)) return answer(s);
    // What this read may not put back: an answer the bridge gave to something sent while the read was on its way
    // (the phone's answer to a request, a form). The read was made before it, so it shows the step before: kept, it
    // made the answer to the bridge's next step "not the current one", and the bridge gave up a minute later
    // (2026-11-16, review of #222; the window is a few milliseconds).
    const before = s.wrote;
    const r = await client.get(sessionPath(s), call(ctx));
    if (ended(s)) return answer(s);
    if (!r.ok) {
      // Beeper no longer knows it: it expired there.
      if (r.error.code === "NOT_FOUND") {
        await end(s, { status: "expired" }, false);
        return answer(s);
      }
      return { ok: false, error: r.error };
    }
    if (isObj(r.body) && s.wrote === before) s.latest = r.body;
    return answer(s);
  }

  async function chat_login_submit(p: ActionParams<"chat_login_submit">, ctx: RequestContext = {}): Promise<Outcome<ActionResult<"chat_login_submit">>> {
    const s = sessions.get(p.sessionID);
    if (!s) return gone();
    s.askedAt = now();
    if (ended(s)) return answer(s);
    const step = isObj(s.latest.currentStep) ? s.latest.currentStep : null;
    if (step?.type === "display_and_wait" && step.stepID === p.stepID && Object.keys(p.fields).join() === ACTION_FIELD) {
      await actOnDisplay(s, p.stepID, p.fields);
      return answer(s);
    }
    if (!step || step.type !== "user_input" || step.stepID !== p.stepID) return answer(s);
    // What was refused before is over once this one is on its way: polls say so, and a refusal after it is a new one (task #570).
    const refused = s.retryStep;
    s.retryStep = null;
    // The owner's values go to Beeper and nowhere else (never logged; the answer carries none of them).
    const r = await client.write("POST", `${sessionPath(s)}/steps/${enc(p.stepID)}`, { type: "user_input", fields: p.fields }, call(ctx));
    if (ended(s)) return answer(s);
    // It never got there: the form is as it was.
    if (!r.ok && r.error.code !== "UNKNOWN_OUTCOME" && r.error.code !== "TIMEOUT") s.retryStep = refused;
    if (r.ok && isObj(r.body)) {
      s.latest = r.body;
      s.wrote++;
      const next = isObj(r.body.currentStep) ? r.body.currentStep : null;
      s.retryStep = r.body.status === "waiting_for_input" && next?.stepID === p.stepID ? p.stepID : null;
      return answer(s);
    }
    if (!r.ok && (r.error.code === "BAD_PARAMS" || r.error.code === "CONFLICT" || r.error.code === "NOT_ALLOWED")) {
      // Refused (a wrong code): where does the sign-in stand now?
      const now2 = await client.get(sessionPath(s), call(ctx));
      if (now2.ok && isObj(now2.body)) {
        s.latest = now2.body;
        s.wrote++;
        const next = isObj(now2.body.currentStep) ? now2.body.currentStep : null;
        s.retryStep = next?.type === "user_input" && next.stepID === p.stepID ? p.stepID : null;
        return answer(s);
      }
      if (!now2.ok && now2.error.code === "NOT_FOUND") {
        await end(s, { status: "expired" }, false);
        return answer(s);
      }
    }
    if (!r.ok && r.error.code === "NOT_FOUND") {
      await end(s, { status: "expired" }, false);
      return answer(s);
    }
    return { ok: false, error: r.ok ? makeError("CHAT_SERVICE_DOWN", "The chat service sent an unexpected answer.") : r.error };
  }

  async function chat_login_website(p: ActionParams<"chat_login_website">, _ctx: RequestContext = {}): Promise<Outcome<ActionResult<"chat_login_website">>> {
    const s = sessions.get(p.sessionID);
    if (!s) return gone();
    s.askedAt = now();
    if (ended(s)) return answer(s);
    const step = isObj(s.latest.currentStep) ? s.latest.currentStep : null;
    if (!s.appWindow || step?.type !== "cookies" || step.stepID !== p.stepID) return answer(s);
    if (p.closed) {
      await end(s, { status: "cancelled", problem: "window-closed" }, true);
      return answer(s);
    }
    if (p.failed || !p.fields || !Object.keys(p.fields).length) {
      await end(s, { status: "failed", ...(p.failed ? { reason: { code: "HACHI.WEBSITE_NOT_OPENED", message: `${CHAT_APP_NAMES[s.app]}'s website could not be opened.` } } : {}) }, true);
      return answer(s);
    }
    // The answer waits for Beeper's (the next step, or done), as a form's submit does.
    await sendWebsite(s, p.stepID, { fields: p.fields, ...(p.lastURL ? { lastURL: p.lastURL } : {}) });
    return answer(s);
  }

  /**
   * The chat app's answer to a request step, as the iPhone app got it. A body in parts is put together here (a frame holds
   * 1 MB; hachi-bridged takes the whole answer at once): status, url and headers come with the first part, and the
   * answer goes on when a part comes without `more`. A part for a step that is no longer the current one changes nothing.
   */
  async function chat_login_request(p: ActionParams<"chat_login_request">, _ctx: RequestContext = {}): Promise<Outcome<ActionResult<"chat_login_request">>> {
    const s = sessions.get(p.sessionID);
    if (!s) return gone();
    s.askedAt = now();
    if (ended(s)) return answer(s);
    const step = isObj(s.latest.currentStep) ? s.latest.currentStep : null;
    // Parts kept for a step the bridge has left are of no use to anyone: gone with it.
    if (s.parts && (step?.type !== "http_request" || step.stepID !== s.parts.stepID)) s.parts = null;
    if (!s.appRequests || step?.type !== "http_request" || step.stepID !== p.stepID || s.answering === p.stepID) return answer(s);
    const refuse = async (message: string) => {
      s.parts = null;
      await sendResponse(s, p.stepID, { failed: true, message });
      return answer(s);
    };
    if (p.failed) return refuse(p.code ?? "The phone could not make the request.");
    let got = s.parts?.stepID === p.stepID ? s.parts : null;
    if (!got) {
      // The first part says what the answer was; a later part with none before it is no answer.
      if (p.status === undefined) return refuse("The answer came without its status.");
      const asked = isObj(step.request) && typeof step.request.url === "string" ? step.request.url : "";
      got = s.parts = { stepID: p.stepID, status: p.status, url: p.url ?? asked, headers: p.headers ?? [], chunks: [], bytes: 0 };
    }
    const bytes = Buffer.from(p.bodyBase64 ?? "", "base64");
    got.bytes += bytes.length;
    if (got.bytes > SIGNIN_RESPONSE_MAX_BYTES) return refuse("The answer was too large.");
    got.chunks.push(bytes);
    if (p.more) return answer(s);
    s.parts = null;
    // The answer waits for the bridge's (the next request, the next step, or done), as a form's submit does.
    await sendResponse(s, p.stepID, { status: got.status, url: got.url, headers: got.headers, bodyBase64: Buffer.concat(got.chunks).toString("base64") });
    return answer(s);
  }

  async function chat_login_cancel(p: ActionParams<"chat_login_cancel">, _ctx: RequestContext = {}): Promise<Outcome<ActionResult<"chat_login_cancel">>> {
    const s = sessions.get(p.sessionID);
    if (s) {
      s.askedAt = now();
      if (!ended(s)) await end(s, { status: "cancelled" }, true);
    }
    return { ok: true, data: { sessionID: p.sessionID, cancelled: true } };
  }

  return {
    chat_apps,
    chat_login_start,
    chat_login_poll,
    chat_login_submit,
    chat_login_website,
    chat_login_request,
    chat_login_cancel,
    /** Tests: run the idle and expiry check now. */
    sweep,
    /** Sessions still running (tests, shutdown). */
    active: () => [...sessions.values()].filter((s) => !ended(s)).length,
    /** The connector stops: every sign-in is cancelled on Beeper and its window closes. */
    async stop() {
      clearInterval(timer);
      for (const u of unconfirmed.values()) if (u.timer) clearTimeout(u.timer);
      await Promise.all([...sessions.values()].filter((s) => !ended(s)).map((s) => end(s, { status: "cancelled" }, true)));
    },
  };
}

export type ChatLogin = ReturnType<typeof createChatLogin>;
