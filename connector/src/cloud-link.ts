// The connector's link to its cloud room: wss://<app>/connect with the device token as a Bearer
// header. hello -> welcome, then answer req frames through the whitelist dispatcher under one
// deadline per request, with bounded concurrency and a bounded queue; stream get_media under
// ChunkWindow flow control; heartbeat; a connect timeout from socket creation to welcome;
// reconnect with backoffDelay (reset only after a stable connection), and after a long delay on
// 4410 SUPERSEDED; stop for good on 4403/4409/4426, and on 4401 only after it repeats (a token
// the cloud really rejects); a hello refused for its length (4400 "Invalid frame.", or no reason, before a welcome: a cloud from before takes 32 capabilities)
// is said again within 32 at once (task #508); graceful shutdown. "sync.v1": a req's opId goes on its context (the
// changes the action causes in inbox.db carry it), `sync` frames go out with sendSync (dropped, never
// kept, while the link is down: pages catch up by cursor), and the hello says "sync.v1" only while
// syncReady() (inbox.db open and its first build started).
import {
  ACTIONS,
  BRIDGED_CAPABILITY,
  CHAT_APP_KEYS,
  CAPABILITIES,
  CLOSE_CODES,
  CONNECTOR_ACTION_NAMES,
  ChunkWindow,
  HEARTBEAT_TIMEOUT_MS,
  MAX_INFLIGHT_REQUESTS,
  MAX_MEDIA_STREAMS_TOTAL,
  MEDIA_TIMEOUT_MS,
  SEND_WITH_FILE_TIMEOUT_MS,
  sendsFiles,
  PROTOCOL_VERSION,
  backoffDelay,
  encodeFrame,
  mediaDeadlineMs,
  isActionName,
  isOutlookID,
  isCloudAction,
  isSendAction,
  makeError,
  networkName,
  parse,
  parseCloudFrame,
  requestId,
  shouldReconnect,
  versionString,
  type ConnectorActionName,
  type ConnectorFrame,
  type ErrorBody,
  type ErrorCode,
  type EventFrame,
  type ReqFrame,
  type SyncFrame,
  type WelcomeFrame,
} from "@j-inbox/protocol";
import { requestContext } from "./actions.ts";
import type { DispatchResult } from "./dispatcher.ts";
import { pumpChunks } from "./media.ts";

export type LinkStatus = "idle" | "connecting" | "connected" | "disconnected" | "stopped";
export type StopReason = "shutdown" | "revoked" | "unauthenticated" | "replaced" | "version";
export type LinkState = { status: LinkStatus; since: number; closeCode?: number; reason?: StopReason };

/**
 * The owner's own actions (humanOnly) not refused here when the caller is an agent. The cloud asks for them itself: an
 * agent's draft and files, an email's page, an approved Outlook send, Gmail's sign-in. The last three are gone (HAC-63) and answer so to anyone.
 */
const NOT_REFUSED_FOR_AGENTS: ReadonlySet<ConnectorActionName> = new Set<ConnectorActionName>([
  "draft_store_put", "draft_store_get", "draft_store_set_text", "draft_store_delete",
  "upload_store_begin", "upload_store_chunk", "upload_store_commit", "upload_store_delete", "upload_store_hold", "upload_store_read", "discard_upload",
  "get_email_html", "outlook_prepare", "gmail_connect", "set_todo", "get_older_unread", "add_older_unread",
]);
/** Actions this computer never runs for an agent, whoever relays them: a new humanOnly action is on it unless listed above. */
export const NEVER_FOR_AGENTS: ReadonlySet<string> = new Set(CONNECTOR_ACTION_NAMES.filter((n) => ACTIONS[n].humanOnly && !NOT_REFUSED_FOR_AGENTS.has(n)));

/** Capabilities only a connector with Outlook (outlookReady) says. */
const OUTLOOK_ONLY: ReadonlySet<string> = new Set([CAPABILITIES.outlook, CAPABILITIES.outlookInventory, CAPABILITIES.outlookDraftKey, CAPABILITIES.outlookUnreadList]);

export type RequestLog = { action: string; ok: boolean; code?: ErrorCode; ms: number; caller?: { type: "human" | "agent"; name?: string }; app?: string };

/** The chat app a chat_login_* request is about (task #158: the log says which app a sign-in was for). */
function chatLoginApp(action: string, ...from: unknown[]): string | undefined {
  if (!action.startsWith("chat_login_")) return undefined;
  for (const v of from) {
    const app = v && typeof v === "object" ? (v as { app?: unknown }).app : undefined;
    if (typeof app === "string" && (CHAT_APP_KEYS as readonly string[]).includes(app)) return app;
  }
  return undefined;
}

/** The subset of WebSocket the link uses, so tests or other runtimes can supply one. */
export type SocketLike = {
  readyState: number;
  bufferedAmount?: number;
  send(data: string): unknown;
  close(code?: number, reason?: string): void;
  terminate?: () => void;
  onopen: ((ev: any) => void) | null;
  onmessage: ((ev: { data: unknown }) => void) | null;
  onclose: ((ev: { code: number; reason?: string }) => void) | null;
  onerror: ((ev: any) => void) | null;
};
export type SocketFactory = (url: string, headers: Record<string, string>) => SocketLike;

export type CloudLinkOptions = {
  /** App origin, e.g. https://app.hachi.im (http:// only for loopback dev servers). */
  url: string;
  /** The device token; a function: read at each connection (a new provision may replace it while this process runs). */
  token: string | (() => string);
  deviceID: string;
  connectorVersion: string;
  /** Called before every hello. Failures and invalid values fall back to null / []. */
  hello: () => Promise<{ beeperVersion: string | null; networks: string[] }>;
  dispatcher: { dispatch(action: string, params: unknown, ctx?: import("./actions.ts").RequestContext): Promise<DispatchResult>; isWrite(action: string): boolean };
  /** "sync.v1" goes in the hello only while this says so (inbox.db open, its first build started). Without it: never. */
  outlookReady?: boolean;
  syncReady?: () => boolean;
  /**
   * Task #414: "chat-login-mac-window.v1" goes in the hello only while this says so (a hosted inbox with a sign-in window on its
   * Mac: the self-hosted Mac app's). Without it: never (a Mac's own connector has its window without saying it).
   */
  macWindow?: () => boolean;
  /** After every welcome (first connect and reconnects): re-sync, Beeper events are at-most-once. */
  onWelcome?: () => void;
  /** The cloud's `viewers` frame: how many browser pages are open; 0 again when the link drops. */
  onViewers?: (count: number) => void;
  onState?: (s: LinkState) => void;
  onRequest?: (r: RequestLog) => void;
  log?: (msg: string, fields?: Record<string, string | number | boolean | null>) => void;
  backoff?: (attempt: number) => number;
  maxConcurrent?: number;
  maxPending?: number;
  welcomeTimeoutMs?: number;
  /** From socket creation to welcome (a stalled upgrade never fires onclose). Default 20 s. */
  connectTimeoutMs?: number;
  /** 4401s in a row (no welcome in between) before the link stops for good. Default 3. */
  unauthRetries?: number;
  /** Wait before reconnecting after 4410 SUPERSEDED (another socket of this device took over). Default 60 s. */
  supersededDelayMs?: number;
  /** A connection that lived this long resets the backoff. */
  stableMs?: number;
  heartbeatTimeoutMs?: number;
  /** Stop this long before the cloud's request timeout. */
  marginMs?: number;
  /** Events are dropped (never res frames) while this many bytes wait to be sent. */
  maxBufferedEventBytes?: number;
  socketFactory?: SocketFactory;
  platform?: { os: string; arch: string };
  /** Whole-stream limit for get_media (default protocol mediaDeadlineMs): a stuck stream frees its slot. */
  mediaDeadlineMs?: (size: number | null) => number;
};

type Entry = {
  id: string;
  action: string;
  gen: number;
  ctl: AbortController;
  answered: boolean;
  started: boolean;
  settled: boolean;
  media: boolean;
  window?: ChunkWindow;
  t0: number;
  caller?: RequestLog["caller"];
  /** A chat_login_* request's chat app, from its params (chat_login_start) or its answer. */
  app?: string;
  timer?: ReturnType<typeof setTimeout>;
  /** Until dispatched: the params and the request's deadline context. */
  args?: { p: unknown; ctx: RunContext; minStartMs: number };
};

/** A request's context: its deadline and cancel signal, and the page's opId when it sent one ("sync.v1"); who asked (task #508 (HAC-231): agent-copy.ts answers an agent's repeats only). */
type RunContext = ReturnType<typeof requestContext> & import("./agent-copy.ts").CallerContext;

const OPEN = 1;
const SHUTDOWN_CODE = 1001;
const LOOPBACK = new Set(["127.0.0.1", "localhost", "[::1]", "::1"]);

export function connectURL(appURL: string): string {
  const u = new URL(appURL);
  if (u.protocol === "https:") u.protocol = "wss:";
  else if (u.protocol === "http:" && LOOPBACK.has(u.hostname)) u.protocol = "ws:";
  else throw new Error("The cloud URL must be https:// (http:// only for a loopback dev server).");
  if (u.username || u.password) throw new Error("The cloud URL must not carry credentials.");
  u.pathname = "/connect";
  u.search = "";
  u.hash = "";
  return u.toString();
}

const defaultFactory: SocketFactory = (url, headers) => new WebSocket(url, { headers } as any) as unknown as SocketLike;

const STOP_REASONS: Record<number, StopReason> = {
  [CLOSE_CODES.REVOKED]: "revoked",
  [CLOSE_CODES.UNAUTHENTICATED]: "unauthenticated",
  [CLOSE_CODES.REPLACED]: "replaced",
  [CLOSE_CODES.VERSION_UNSUPPORTED]: "version",
};
const SUPERSEDED_DELAY_MS = 60_000;
/**
 * Task #625: the most chat and message events sent in a minute, across reconnects. The cloud passes on 1,200 a minute and
 * drops the rest (then it tells the pages once to fetch again), and past 6,000 frames of any kind it closes the link and
 * refuses the next ones until the minute is over (cloud/src/ratelimit.ts). So more than it passes on, for it to notice, and
 * few enough that a restart, which counts from 0 again, stays under the 6,000 too.
 */
export const EVENTS_PER_MINUTE = 2_000;

/**
 * Task #499 (afterSent): what became of the frames sent on a socket so far. "heard": the cloud answered a ping sent after
 * them, on that socket (frames on one socket are read in order). "refused": the cloud itself closed that socket, refusing
 * something it read (BAD_FRAME, among them its "Too many frames.", or TOO_LARGE): the same frames again would be refused
 * alike. "lost": the socket ended any other way first (this side's heartbeat or connect timeout, a reset, a shutdown).
 */
export type DeliveryOutcome = "heard" | "refused" | "lost";
const REFUSAL_CODES: ReadonlySet<number> = new Set([CLOSE_CODES.BAD_FRAME, CLOSE_CODES.TOO_LARGE]);

export class CloudLink {
  private ws: SocketLike | null = null;
  private gen = 0;
  private attempt = 0;
  private welcome: WelcomeFrame | null = null;
  private welcomedAt = 0;
  private lastRx = 0;
  /** Task #499: the `t` of the last ping sent (strictly increasing, so a pong names one ping); afterSent's callers waiting for an answer. */
  private lastPingT = 0;
  private awaiting: Array<{ gen: number; after: number; done: (o: DeliveryOutcome) => void }> = [];
  /** When the chat and message events of the last minute went (EVENTS_PER_MINUTE), and when one over was last logged. */
  private eventTimes: number[] = [];
  private eventsOverAt = -Infinity;
  private reconnectTimer?: ReturnType<typeof setTimeout>;
  private heartbeatTimer?: ReturnType<typeof setInterval>;
  private welcomeTimer?: ReturnType<typeof setTimeout>;
  private connectTimer?: ReturnType<typeof setTimeout>;
  private unauthStreak = 0;
  private pending = new Map<string, Entry>();
  private queue: Entry[] = [];
  private running = 0;
  private mediaActive = 0;
  private stopping = false;
  private resolveDone!: (s: LinkState) => void;
  private readonly url: string;
  private readonly o: Required<Pick<CloudLinkOptions, "maxConcurrent" | "maxPending" | "welcomeTimeoutMs" | "connectTimeoutMs" | "unauthRetries" | "supersededDelayMs" | "stableMs" | "heartbeatTimeoutMs" | "maxBufferedEventBytes">> & CloudLinkOptions;
  /** Task #239: the cloud said `typing_ok` on the current socket (reset with each new one). */
  private typingOk = false;
  /** Answers produced after their request was already answered (by the watchdog); for tests. */
  answeredLate = 0;
  state: LinkState = { status: "idle", since: Date.now() };
  readonly done: Promise<LinkState>;

  constructor(opts: CloudLinkOptions) {
    this.url = connectURL(opts.url);
    this.o = { maxConcurrent: 8, maxPending: MAX_INFLIGHT_REQUESTS, welcomeTimeoutMs: 10_000, connectTimeoutMs: 20_000, unauthRetries: 3, supersededDelayMs: SUPERSEDED_DELAY_MS, stableMs: 30_000, heartbeatTimeoutMs: HEARTBEAT_TIMEOUT_MS, maxBufferedEventBytes: 4 * 1024 * 1024, ...opts };
    this.done = new Promise((r) => (this.resolveDone = r));
  }

  get pendingCount(): number {
    return this.pending.size;
  }

  /** Internal counters, for tests and `status`: all four return to 0 when nothing is in flight. */
  stats(): { pending: number; queued: number; running: number; media: number } {
    return { pending: this.pending.size, queued: this.queue.length, running: this.running, media: this.mediaActive };
  }

  start(): void {
    if (this.state.status !== "idle") return;
    this.connect();
  }

  private setState(s: Omit<LinkState, "since">) {
    this.state = { ...s, since: Date.now() };
    this.o.onState?.(this.state);
    if (s.status === "stopped") this.resolveDone(this.state);
  }

  private log(msg: string, fields?: Record<string, string | number | boolean | null>) {
    this.o.log?.(msg, fields);
  }

  private connect() {
    if (this.stopping) return;
    const gen = ++this.gen;
    this.setState({ status: "connecting" });
    let ws: SocketLike;
    try {
      const token = typeof this.o.token === "function" ? this.o.token() : this.o.token;
      ws = (this.o.socketFactory ?? defaultFactory)(this.url, { authorization: `Bearer ${token}` });
    } catch {
      this.onClosed(gen, 1006);
      return;
    }
    this.ws = ws;
    this.welcome = null;
    this.typingOk = false;
    // Covers the upgrade and the welcome: a request lost after sleep or a Wi-Fi change may never
    // produce onopen or onclose.
    clearTimeout(this.connectTimer);
    this.connectTimer = setTimeout(() => {
      if (gen === this.gen && !this.welcome) {
        this.log("cloud: connect timed out");
        this.drop(gen, CLOSE_CODES.HEARTBEAT_TIMEOUT);
      }
    }, this.o.connectTimeoutMs);
    ws.onopen = () => {
      if (gen !== this.gen) return;
      this.lastRx = Date.now();
      void this.sendHello(gen);
      this.welcomeTimer = setTimeout(() => {
        if (gen === this.gen && !this.welcome) {
          this.log("cloud: no welcome");
          this.drop(gen, 4408);
        }
      }, this.o.welcomeTimeoutMs);
    };
    ws.onmessage = (ev) => {
      if (gen !== this.gen) return;
      this.lastRx = Date.now();
      this.onFrame(ev.data);
    };
    ws.onclose = (ev) => this.onClosed(gen, ev?.code ?? 1006, ev?.reason);
    ws.onerror = () => {
      // onclose follows
    };
  }

  private async sendHello(gen: number) {
    let info: { beeperVersion: string | null; networks: string[] } = { beeperVersion: null, networks: [] };
    try {
      info = await Promise.race([this.o.hello(), new Promise<never>((_, rej) => setTimeout(() => rej(new Error("hello timeout")), 5000))]);
    } catch {
      // Beeper down: still connect, the status events will say so
    }
    if (gen !== this.gen) return;
    const beeperVersion = typeof info?.beeperVersion === "string" && parse(versionString, info.beeperVersion).ok ? info.beeperVersion : null;
    const networks = (Array.isArray(info?.networks) ? info.networks : []).filter((n) => parse(networkName, n).ok).slice(0, 50);
    // sync.v1 only with an inbox to answer sync_pull from (the cloud and the pages rely on it).
    // None of the retired ones (To do, HAC-63): an older cloud then asks none of its actions, and an older page falls back to Unread.
    // Task #508: "read-up-to.v3" (list_chats and unread_summary take skipReadUpTo; HAC-231: list_chats takes pageLimit; cloud-1:
    // and skipReadChats) on every computer, in place of v2 and v1.
    const capabilities = [...Object.values(CAPABILITIES).filter((c) => (!OUTLOOK_ONLY.has(c) || this.o.outlookReady !== false) && (c !== CAPABILITIES.sync || this.syncReady()) && (c !== CAPABILITIES.chatLoginMacWindow || this.macWindow())), BRIDGED_CAPABILITY];
    this.sendFrame({
      type: "hello",
      v: PROTOCOL_VERSION,
      deviceID: this.o.deviceID,
      connectorVersion: this.o.connectorVersion,
      beeperVersion,
      platform: this.o.platform ?? { os: process.platform.slice(0, 32) || "unknown", arch: process.arch.slice(0, 32) || "unknown" },
      networks,
      capabilities,
    });
  }

  private onFrame(data: unknown) {
    const input = typeof data === "string" ? data : data instanceof ArrayBuffer || ArrayBuffer.isView(data) ? (data as ArrayBuffer) : String(data);
    const r = parseCloudFrame(input as string);
    if (!r.ok) return this.onBadFrame(input, r.error);
    const f = r.value;
    switch (f.type) {
      case "welcome":
        return this.onWelcome(f);
      case "ping":
        return void this.sendFrame({ type: "pong", t: f.t });
      case "pong":
        return this.onPong(f.t);
      case "req":
        return this.onReq(f);
      case "cancel":
        return this.onCancel(f.id);
      case "ack":
        return this.pending.get(f.id)?.window?.ack(f.seq);
      case "viewers":
        return this.viewers(f.count);
      case "typing_ok":
        // Task #239: this cloud takes typing events, on this socket.
        this.typingOk = !!this.welcome;
        return;
    }
  }

  private syncReady(): boolean {
    try {
      return this.o.syncReady?.() === true;
    } catch {
      return false;
    }
  }

  /** Task #414: a sign-in window on the inbox's Mac (macWindow); one that throws counts as none. */
  private macWindow(): boolean {
    try {
      return this.o.macWindow?.() === true;
    } catch {
      return false;
    }
  }

  private viewers(count: number) {
    try {
      this.o.onViewers?.(count);
    } catch {}
  }

  /** Answer what can be addressed (a req with a valid id), drop the rest. */
  private onBadFrame(input: unknown, error: string) {
    if (error === "TOO_LARGE" || typeof input !== "string") return;
    let j: any;
    try {
      j = JSON.parse(input);
    } catch {
      return;
    }
    if (!j || typeof j !== "object" || j.type !== "req" || !parse(requestId, j.id).ok || this.pending.has(j.id)) return;
    // The cloud's own actions (the snooze store) are never the connector's to run.
    const known = isActionName(j.action) && !isCloudAction(j.action);
    this.sendRes(j.id, { kind: "res", ok: false, error: makeError(known ? "BAD_PARAMS" : "NOT_ALLOWED", known ? "Invalid request." : "This action is not allowed.") });
    this.o.onRequest?.({ action: known ? j.action : "unknown", ok: false, code: known ? "BAD_PARAMS" : "NOT_ALLOWED", ms: 0 });
  }

  private onWelcome(f: WelcomeFrame) {
    if (this.welcome) return;
    this.welcome = f;
    this.welcomedAt = Date.now();
    this.unauthStreak = 0;
    clearTimeout(this.welcomeTimer);
    clearTimeout(this.connectTimer);
    this.setState({ status: "connected" });
    this.log("cloud: connected");
    const gen = this.gen;
    clearInterval(this.heartbeatTimer);
    this.heartbeatTimer = setInterval(() => {
      if (gen !== this.gen) return;
      if (Date.now() - this.lastRx > this.o.heartbeatTimeoutMs) {
        this.log("cloud: heartbeat timeout");
        return this.drop(gen, CLOSE_CODES.HEARTBEAT_TIMEOUT);
      }
      this.ping();
    }, Math.min(f.heartbeatMs, Math.max(50, Math.floor(this.o.heartbeatTimeoutMs / 2))));
    try {
      this.o.onWelcome?.();
    } catch {
      // reconcile errors must not break the link
    }
  }

  /** Close this socket and handle it as closed right away (a dead TCP peer may never send a close). */
  private drop(gen: number, code: number) {
    const ws = this.ws;
    try {
      if (ws?.terminate) ws.terminate();
      else ws?.close(code);
    } catch {}
    this.onClosed(gen, code);
  }

  private onClosed(gen: number, code: number, reason?: string) {
    if (gen !== this.gen) return;
    this.gen++; // late events from this socket are ignored from now on
    this.ws = null;
    clearTimeout(this.welcomeTimer);
    clearTimeout(this.connectTimer);
    clearInterval(this.heartbeatTimer);
    // Task #625: a close code the link comes back from (4400) does not say what the cloud refused. One that ends it does.
    const said = reason?.replace(/[^\x20-\x7e]/g, "").slice(0, 123);
    const why: Record<string, string> = said ? { reason: said } : {};
    const lived = this.welcome ? Date.now() - this.welcomedAt : 0;
    const wasWelcomed = !!this.welcome;
    this.welcome = null;
    this.typingOk = false;
    this.abandonAll();
    this.settleAwaiting(REFUSAL_CODES.has(code) ? "refused" : "lost");
    // Nobody can be watching through a link that is gone; the next welcome brings a fresh count.
    if (wasWelcomed) this.viewers(0);
    if (this.stopping) return;
    // A 4401 can come from a cloud that closed a slow hello with it (older clouds) or a passing
    // fault: only the same answer several times in a row means the credential is really rejected.
    if (code === CLOSE_CODES.UNAUTHENTICATED && ++this.unauthStreak <= this.o.unauthRetries) {
      const delay = (this.o.backoff ?? backoffDelay)(this.attempt++);
      this.setState({ status: "disconnected", closeCode: code });
      this.log("cloud: credential refused, checking again", { code, ...why, retryMs: delay, attempt: this.unauthStreak });
      this.reconnectTimer = setTimeout(() => this.connect(), delay);
      return;
    }
    const stopReason = STOP_REASONS[code];
    if (!shouldReconnect(code) || stopReason) {
      this.log("cloud: closed for good", { code });
      this.setState({ status: "stopped", closeCode: code, reason: stopReason ?? "unauthenticated" });
      return;
    }
    if (wasWelcomed && lived >= this.o.stableMs) this.attempt = 0;
    // Another socket of this device (a second process) took over: do not fight it every second.
    const delay = code === CLOSE_CODES.SUPERSEDED ? Math.max(this.o.supersededDelayMs, (this.o.backoff ?? backoffDelay)(this.attempt++)) : (this.o.backoff ?? backoffDelay)(this.attempt++);
    if (code === CLOSE_CODES.SUPERSEDED) this.log("cloud: another connection of this computer took over; retrying later", { retryMs: delay });
    this.setState({ status: "disconnected", closeCode: code });
    this.log("cloud: disconnected", { code, ...why, retryMs: delay });
    this.reconnectTimer = setTimeout(() => this.connect(), delay);
  }

  /** The socket is gone: nobody can receive these answers. Reads stop now; writes run to their deadline (aborting a POST mid-flight helps no one) and their results are dropped. */
  private abandonAll() {
    for (const e of this.pending.values()) {
      e.answered = true;
      clearTimeout(e.timer);
      e.window?.close();
      if (!this.o.dispatcher.isWrite(e.action) || !e.started) e.ctl.abort();
      if (e.settled || !e.started) this.finish(e);
    }
    this.queue = [];
  }

  private onCancel(id: string) {
    const e = this.pending.get(id);
    if (!e) return;
    e.answered = true;
    clearTimeout(e.timer);
    e.ctl.abort();
    e.window?.close();
    if (!e.started) {
      this.queue = this.queue.filter((q) => q !== e);
      this.finish(e);
    }
  }

  private onReq(f: ReqFrame) {
    if (this.pending.has(f.id)) return;
    if (this.stopping) return this.sendRes(f.id, { kind: "res", ok: false, error: makeError("OFFLINE", "The connector is shutting down. Try again shortly.") });
    // Removing or connecting accounts is the owner's alone: the cloud never sends one for an agent; refused here too. (Not every
    // owner-only action: the cloud's own calls to this computer's stores, cloudOnly, run for an agent's draft or upload.)
    const outlook = isOutlookID(f.params.chatID ?? f.params.accountID);
    // Agent draft cards stay in Hachi. The only agent mail sent through Graph
    // comes with the audience proof resolved before a human approved it.
    const unsanctioned = outlook && (f.action === "draft_reply" ||
      (isSendAction(f.action) && !f.outlookVersion));
    if ((NEVER_FOR_AGENTS.has(f.action) || unsanctioned) && f.caller?.type === "agent") {
      this.sendRes(f.id, { kind: "res", ok: false, error: makeError("NOT_ALLOWED", "Only the owner can do this, from the J-Inbox web page.") });
      this.o.onRequest?.({ action: f.action, ok: false, code: "NOT_ALLOWED", ms: 0, caller: f.caller });
      return;
    }
    // Streamed downloads have their own limit (the room's lanes together), are not among the
    // requests in flight, and start at once beside the others instead of waiting in their queue.
    const media = ACTIONS[f.action].streamed;
    if (!media && this.pending.size - this.mediaActive >= this.o.maxPending) return this.refuse(f, "Too many requests in flight on this computer.");
    if (media && this.mediaActive >= MAX_MEDIA_STREAMS_TOTAL) return this.refuse(f, "Too many media downloads at once.");
    const e: Entry = { id: f.id, action: f.action, gen: this.gen, ctl: new AbortController(), answered: false, started: false, settled: false, media, t0: Date.now(), caller: f.caller };
    const app = chatLoginApp(f.action, f.params);
    if (app) e.app = app;
    this.pending.set(f.id, e);
    if (media) this.mediaActive++;
    const timeoutMs = media ? MEDIA_TIMEOUT_MS : sendsFiles(f.action, f.params) ? SEND_WITH_FILE_TIMEOUT_MS : (this.welcome?.requestTimeoutMs ?? 15_000);
    const margin = this.o.marginMs ?? Math.min(1000, Math.floor(timeoutMs / 10));
    const ctx: RunContext = { requestID: f.id, ...(f.outlookVersion ? { outlookVersion: f.outlookVersion } : {}), ...requestContext({ timeoutMs, marginMs: margin, cancel: e.ctl.signal }), ...(f.opId ? { opId: f.opId } : {}), ...(f.caller ? { caller: f.caller.type } : {}) };
    // Watchdog: answer before the cloud gives up, whatever the action is doing.
    e.timer = setTimeout(() => {
      if (e.answered) return;
      const code: ErrorCode = e.started && this.o.dispatcher.isWrite(e.action) ? "UNKNOWN_OUTCOME" : "TIMEOUT";
      this.answer(e, { kind: "res", ok: false, error: makeError(code, code === "TIMEOUT" ? "The request ran out of time on this computer." : "The change was sent to the chat service but did not finish in time. Check before trying again.") });
      e.ctl.abort();
      if (!e.started) this.finish(e);
    }, Math.max(1, timeoutMs - Math.floor(margin / 2)));
    e.args = { p: f.params, ctx, minStartMs: Math.min(250, Math.floor(timeoutMs / 10)) };
    if (media) return this.begin(e);
    this.queue.push(e);
    this.pump();
  }

  private refuse(f: ReqFrame, message: string) {
    this.sendRes(f.id, { kind: "res", ok: false, error: makeError("RATE_LIMITED", message) });
    this.o.onRequest?.({ action: f.action, ok: false, code: "RATE_LIMITED", ms: 0, ...(f.caller ? { caller: f.caller } : {}) });
  }

  private pump() {
    while (this.running < this.o.maxConcurrent && this.queue.length) this.begin(this.queue.shift()!);
  }

  /** Dispatch one request: an ordinary one takes one of maxConcurrent, a stream does not (it has its own limit). */
  private begin(e: Entry) {
    const args = e.args;
    e.args = undefined;
    if (e.answered || !args) return this.finish(e);
    if (args.ctx.signal.aborted || args.ctx.deadline - Date.now() < args.minStartMs) {
      // Its deadline passed (or nearly) while it waited in the queue: never dispatch it.
      this.answer(e, { kind: "res", ok: false, error: makeError("TIMEOUT", "The request waited too long on this computer.") });
      return this.finish(e);
    }
    const slot = !e.media;
    if (slot) this.running++;
    e.started = true;
    void this.run(e, args.p, args.ctx).finally(() => {
      if (slot) this.running--;
      this.finish(e);
      this.pump();
    });
  }

  private finish(e: Entry) {
    e.settled = true;
    clearTimeout(e.timer);
    if (this.pending.get(e.id) === e) {
      this.pending.delete(e.id);
      if (e.media) this.mediaActive--;
    }
  }

  private async run(e: Entry, params: unknown, ctx: RunContext) {
    let r: DispatchResult;
    try {
      r = await this.o.dispatcher.dispatch(e.action, params, ctx);
    } catch {
      r = { kind: "res", ok: false, error: makeError("INTERNAL", "The connector failed while handling this request.") };
    }
    if (r.kind !== "media") {
      if (e.answered) this.answeredLate++;
      else this.answer(e, r);
      return;
    }
    if (e.answered) {
      r.cancel();
      return;
    }
    clearTimeout(e.timer);
    e.window = new ChunkWindow();
    if (!this.answer(e, { kind: "res", ok: true, data: r.head })) {
      r.cancel();
      return;
    }
    const limit = setTimeout(() => e.ctl.abort(), (this.o.mediaDeadlineMs ?? mediaDeadlineMs)(r.head.size));
    try {
      const out = await pumpChunks({
        id: e.id,
        body: r.body,
        size: r.head.size,
        window: e.window,
        signal: e.ctl.signal,
        send: (frame) => e.gen === this.gen && this.sendFrame(frame),
      });
      if (!out.ok) r.cancel();
    } finally {
      clearTimeout(limit);
    }
  }

  /** Send the answer for an entry once, on the socket it arrived on. */
  private answer(e: Entry, r: Extract<DispatchResult, { kind: "res" }>): boolean {
    if (e.answered) return false;
    e.answered = true;
    const app = chatLoginApp(e.action, r.ok ? r.data : undefined) ?? e.app;
    if (app) e.app = app;
    this.o.onRequest?.({ action: e.action, ok: r.ok, ...(r.ok ? {} : { code: r.error.code }), ms: Date.now() - e.t0, ...(e.caller ? { caller: e.caller } : {}), ...(app ? { app } : {}) });
    if (e.gen !== this.gen) return false;
    return this.sendRes(e.id, r);
  }

  private sendRes(id: string, r: Extract<DispatchResult, { kind: "res" }>): boolean {
    const frame: ConnectorFrame = r.ok ? { type: "res", id, ok: true, data: r.data as any } : { type: "res", id, ok: false, error: r.error };
    const enc = encodeFrame(frame);
    if (enc.ok) return this.sendText(enc.value);
    const error: ErrorBody = enc.error === "TOO_LARGE" ? makeError("TOO_LARGE", "The answer is too large to send.") : makeError("INTERNAL", "The connector produced an invalid answer.");
    const fallback = encodeFrame({ type: "res", id, ok: false, error });
    return fallback.ok && this.sendText(fallback.value);
  }

  private sendFrame(frame: ConnectorFrame): boolean {
    const enc = encodeFrame(frame);
    if (!enc.ok) return false;
    return this.sendText(enc.value);
  }

  private sendText(text: string): boolean {
    const ws = this.ws;
    if (!ws || ws.readyState !== OPEN) return false;
    try {
      ws.send(text);
      return true;
    } catch {
      return false;
    }
  }

  /**
   * Metadata-only event to the cloud. Dropped (false) unless connected; Beeper events are
   * at-most-once anyway. Under backpressure chat/message events are dropped, never a (rare, small)
   * Beeper status event: the owner's "Beeper is not running" banner depends on it. True for one over
   * EVENTS_PER_MINUTE, which is not sent: the cloud would drop it, so sending it again later helps no one.
   */
  sendEvent(f: EventFrame): boolean {
    if (this.state.status !== "connected" || !this.ws) return false;
    // A typing event only where the cloud said it takes them: an older cloud closes the socket on the kind.
    if (f.kind === "typing" && !this.typingOk) return false;
    if (f.kind !== "status" && (this.ws.bufferedAmount ?? 0) > this.o.maxBufferedEventBytes) return false;
    if ((f.kind === "chat" || f.kind === "message") && this.tooManyEvents()) return true;
    return this.sendFrame(f);
  }

  /** Counts one more chat or message event of the last minute; true (not counted) when it is over EVENTS_PER_MINUTE. */
  private tooManyEvents(): boolean {
    const now = performance.now();
    while (this.eventTimes.length && now - this.eventTimes[0]! >= 60_000) this.eventTimes.shift();
    if (this.eventTimes.length < EVENTS_PER_MINUTE) {
      this.eventTimes.push(now);
      return false;
    }
    if (now - this.eventsOverAt >= 60_000) {
      this.eventsOverAt = now;
      this.log("cloud: too many events in a minute; the ones over are not sent", { limit: EVENTS_PER_MINUTE });
    }
    return true;
  }

  /**
   * Task #499: `done` is called once, when it is known what became of every frame sent so far (DeliveryOutcome). A socket
   * takes frames for a while after the path to the cloud died without a FIN or RST reaching this computer (until the
   * heartbeat notices, up to about 85 s), so a send that did not fail does not prove the cloud got it. Any frame from the
   * cloud does not either (it pings, and sends viewers and requests, unprompted): only its pong to a ping sent after them
   * does. One such ping goes out now, so the answer comes within a round trip. Not connected: "lost" at once.
   */
  afterSent(done: (o: DeliveryOutcome) => void): void {
    if (this.state.status !== "connected" || !this.ws) return this.callDone(done, "lost");
    this.awaiting.push({ gen: this.gen, after: this.lastPingT, done });
    // Not sent (the socket is closing): its close settles it.
    this.ping();
  }

  private ping(): boolean {
    this.lastPingT = Math.max(Date.now(), this.lastPingT + 1);
    return this.sendFrame({ type: "ping", t: this.lastPingT });
  }

  /** A pong on the current socket (onFrame sees no other): every wait whose frames went before the ping it answers is over. */
  private onPong(t: number) {
    const heard = this.awaiting.filter((w) => w.gen === this.gen && t > w.after);
    if (!heard.length) return;
    this.awaiting = this.awaiting.filter((w) => !heard.includes(w));
    for (const w of heard) this.callDone(w.done, "heard");
  }

  /** The socket closed (or the link stopped): every wait still open ends with `o`. */
  private settleAwaiting(o: DeliveryOutcome) {
    const all = this.awaiting;
    this.awaiting = [];
    for (const w of all) this.callDone(w.done, o);
  }

  private callDone(done: (o: DeliveryOutcome) => void, o: DeliveryOutcome) {
    try {
      done(o);
    } catch {
      // a caller's error must not break the link
    }
  }

  /**
   * inbox.db's changes ("sync.v1"): the cloud relays the frame to every open page. Dropped (false)
   * unless connected, and under the same backpressure as chat events: a page that misses one sees a
   * seq gap and pulls. Never kept for later.
   */
  sendSync(f: SyncFrame): boolean {
    if (this.state.status !== "connected" || !this.ws) return false;
    if ((this.ws.bufferedAmount ?? 0) > this.o.maxBufferedEventBytes) return false;
    return this.sendFrame(f);
  }

  /** Stop taking requests, let running ones finish for up to graceMs, then close with 1001. */
  async stop(graceMs = 5000): Promise<void> {
    if (this.state.status === "stopped") return; // already closed for good (revoked, replaced, ...)
    if (this.stopping) return void (await this.done.catch(() => {}));
    this.stopping = true;
    clearTimeout(this.reconnectTimer);
    for (const e of this.queue) {
      if (!e.answered) this.answer(e, { kind: "res", ok: false, error: makeError("OFFLINE", "The connector is shutting down. Try again shortly.") });
    }
    for (const e of [...this.queue]) this.finish(e);
    this.queue = [];
    const t0 = Date.now();
    while ([...this.pending.values()].some((e) => e.started && !e.settled && !e.media) && Date.now() - t0 < graceMs) await Bun.sleep(10);
    for (const e of this.pending.values()) {
      e.ctl.abort();
      e.window?.close();
    }
    const ws = this.ws;
    this.gen++;
    try {
      ws?.close(SHUTDOWN_CODE, "connector shutting down");
    } catch {}
    this.ws = null;
    this.settleAwaiting("lost");
    clearTimeout(this.welcomeTimer);
    clearTimeout(this.connectTimer);
    clearInterval(this.heartbeatTimer);
    const t1 = Date.now();
    while (this.pending.size && Date.now() - t1 < 500) await Bun.sleep(5);
    for (const e of [...this.pending.values()]) this.finish(e);
    this.setState({ status: "stopped", reason: "shutdown" });
  }
}
