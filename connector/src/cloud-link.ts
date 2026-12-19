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
  ChunkWindow,
  HEARTBEAT_TIMEOUT_MS,
  HELLO_CAPABILITIES_BEFORE,
  MAX_HELLO_CAPABILITIES,
  MAX_INFLIGHT_REQUESTS,
  MAX_MEDIA_STREAMS_TOTAL,
  MEDIA_TIMEOUT_MS,
  SEND_WITH_FILE_TIMEOUT_MS,
  PROTOCOL_VERSION,
  backoffDelay,
  encodeFrame,
  mediaDeadlineMs,
  isActionName,
  isOutlookID,
  isCloudAction,
  makeError,
  networkName,
  parse,
  parseCloudFrame,
  requestId,
  shouldReconnect,
  versionString,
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

/** Actions this computer never runs for an agent, whoever relays them (remove_account, chat_apps, chat_login_*, sync_pull: the replica is the owner's page's; pin_chat: where a chat sits is the owner's; task #356 email_label and email_unsubscribe: the owner's mail is the owner's to file; the owner's Gmail drafts and their correspondents are the owner's). */
export const NEVER_FOR_AGENTS: ReadonlySet<string> = new Set(["outlook_inventory", "outlook_connect", "outlook_folders", "outlook_move", "remove_account", "set_account_paused", "chat_apps", "chat_login_start", "chat_login_poll", "chat_login_submit", "chat_login_website", "chat_login_request", "chat_login_cancel", "sync_pull", "resolve_media", "reel_stream", "pin_chat", "draft_recipient_preview", "email_label", "email_unsubscribe", "email_draft_save", "email_draft_get", "email_draft_delete", "mail_recipients", "mail_signature"]);

/** Capabilities only hachi-bridged has the routes for (Beeper answers them 404): the hello says them only on it (`bridged`). */
const BRIDGED_ONLY: ReadonlySet<string> = new Set([CAPABILITIES.mediaResolve, CAPABILITIES.reelStream, CAPABILITIES.pin, CAPABILITIES.chatLoginRequest]);
/**
 * Task #508: the reason a cloud from before closes a hello it refuses for its length with (BAD_FRAME, origin/main room.ts
 * onConnectorMessage: parseConnectorFrame failed). Its other 4400s before a welcome say otherwise.
 */
export const HELLO_REFUSED = "Invalid frame.";
/** Capabilities only a connector with Outlook (outlookReady) says. */
const OUTLOOK_ONLY: ReadonlySet<string> = new Set([CAPABILITIES.outlook, CAPABILITIES.outlookInventory, CAPABILITIES.outlookDraftKey, CAPABILITIES.outlookUnreadList]);

/**
 * Task #508: what a hello that must say fewer capabilities leaves out, first to last: what the cloud does without as before
 * ("outlook-unread-list.v1": a cloud from before never reads it; "read-up-to.v3": it lists unread chats as before, all of
 * them, for it to sort).
 */
export const HELLO_LEAVE_OUT: readonly string[] = [CAPABILITIES.outlookUnreadList, CAPABILITIES.readUpTo];

/**
 * Task #508: a hello's capabilities within `most`: MAX_HELLO_CAPABILITIES for a current cloud, HELLO_CAPABILITIES_BEFORE for one
 * from before (it refuses more as an invalid frame; CloudLink says that many once it has). Past it, HELLO_LEAVE_OUT's go first,
 * in its order; past it still (no capability of today's: a test holds it), the last ones, bridged.v1 kept (the page reads it).
 */
export function helloCapabilities(caps: readonly string[], most: number): string[] {
  let out = [...caps];
  for (const c of HELLO_LEAVE_OUT) {
    if (out.length <= most) return out;
    out = out.filter((x) => x !== c);
  }
  if (out.length <= most) return out;
  const bridged = out.includes(BRIDGED_CAPABILITY);
  return [...out.filter((c) => c !== BRIDGED_CAPABILITY).slice(0, Math.max(0, most - (bridged ? 1 : 0))), ...(bridged ? [BRIDGED_CAPABILITY] : [])];
}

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
  /** The chats go through hachi-bridged, not Beeper: the hello says BRIDGED_CAPABILITY too. */
  bridged?: boolean;
  /**
   * Task #414: "chat-login-mac-window.v1" goes in the hello only while this says so (a hosted inbox with a sign-in window on its
   * Mac: the self-hosted Mac app's). Without it: never (a Mac's own connector has its window without saying it).
   */
  macWindow?: () => boolean;
  /** After every welcome (first connect and reconnects): re-sync, Beeper events are at-most-once. */
  onWelcome?: () => void;
  /** The cloud's `viewers` frame ("viewers.v1"): how many browser pages are open; 0 again when the link drops. */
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
  /**
   * Task #508: the next hellos say at most HELLO_CAPABILITIES_BEFORE: a cloud refused a longer one (cloudRefusedHello), as one
   * from before does. Until a connection welcomed with it ends, however long it lived: the next hello says everything again (a
   * cloud's deploy, a new version or a rollback, ends every connection, so a new cloud gets the whole list from its first one;
   * one from before refuses at most one hello for each welcomed connection, and a short one still counts toward the backoff).
   */
  private shortHello = false;
  /** Task #508: the current socket's hello said more than HELLO_CAPABILITIES_BEFORE (false until it is sent). */
  private longHello = false;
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
    this.longHello = false;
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
    // sync.v1 only with an inbox to answer sync_pull from (the cloud and the pages rely on it); what only hachi-bridged does, only on it.
    // None of the retired ones (To do, HAC-63): an older cloud then asks none of its actions, and an older page falls back to Unread.
    // Task #508: "read-up-to.v3" (list_chats and unread_summary take skipReadUpTo; HAC-231: list_chats takes pageLimit; cloud-1:
    // and skipReadChats) on every computer, in place of v2 and v1. Everything, up to MAX_HELLO_CAPABILITIES, to a current cloud
    // (a hosted inbox and the self-hosted Mac app alike); at most the 32 a cloud from before takes once one refused more (shortHello).
    const capabilities = helloCapabilities([...Object.values(CAPABILITIES).filter((c) => (!OUTLOOK_ONLY.has(c) || this.o.outlookReady !== false) && (c !== CAPABILITIES.sync || this.syncReady()) && (c !== CAPABILITIES.chatLoginMacWindow || this.macWindow()) && (!BRIDGED_ONLY.has(c) || !!this.o.bridged)), ...(this.o.bridged ? [BRIDGED_CAPABILITY] : [])], this.shortHello ? HELLO_CAPABILITIES_BEFORE : MAX_HELLO_CAPABILITIES);
    const sent = this.sendFrame({
      type: "hello",
      v: PROTOCOL_VERSION,
      deviceID: this.o.deviceID,
      connectorVersion: this.o.connectorVersion,
      beeperVersion,
      platform: this.o.platform ?? { os: process.platform.slice(0, 32) || "unknown", arch: process.arch.slice(0, 32) || "unknown" },
      networks,
      capabilities,
    });
    this.longHello = sent && capabilities.length > HELLO_CAPABILITIES_BEFORE;
  }

  /**
   * Task #508: whether the cloud refused this socket's hello for its length: it said more than HELLO_CAPABILITIES_BEFORE and the
   * cloud closed the socket with BAD_FRAME (4400) and HELLO_REFUSED before any welcome, as a cloud from before does (its hello
   * validator takes 32). Not after a welcome, never for a hello within 32, which no cloud refuses for its length, and not for
   * the cloud's other 4400s before a welcome ("Too many frames.": the device's frames a minute, kept across its sockets;
   * "hello does not match this device."): those are ordinary closes, the hello unchanged. A 4400 with no reason is taken as
   * refused too: every 4400 a cloud sends has one (room.ts, room-hub.ts, fleet.ts, main and dev; this side never closes with
   * 4400), so something on the way dropped it; said short once costs little (shortHello ends with the next welcomed
   * connection), never said short there would never connect.
   */
  private cloudRefusedHello(welcomed: boolean, code: number, reason: string | undefined): boolean {
    const long = this.longHello;
    this.longHello = false;
    return long && !welcomed && code === CLOSE_CODES.BAD_FRAME && (reason === HELLO_REFUSED || !reason);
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
    const lived = this.welcome ? Date.now() - this.welcomedAt : 0;
    const wasWelcomed = !!this.welcome;
    this.welcome = null;
    this.typingOk = false;
    this.abandonAll();
    this.settleAwaiting(REFUSAL_CODES.has(code) ? "refused" : "lost");
    // Nobody can be watching through a link that is gone; the next welcome brings a fresh count.
    if (wasWelcomed) this.viewers(0);
    if (this.stopping) return;
    // Task #508: a connection that was welcomed ended (however long it lived): the next hello says everything again (shortHello).
    if (wasWelcomed) this.shortHello = false;
    // Task #508: a cloud from before refused a hello with more capabilities than it takes: say at most those from now on, and
    // connect again at once (backoff's first step; no attempt counted, the next hello is one it takes). Never twice in a row:
    // a hello within HELLO_CAPABILITIES_BEFORE is never refused for its length, so another refusal is an ordinary close.
    if (this.cloudRefusedHello(wasWelcomed, code, reason)) {
      this.shortHello = true;
      const delay = (this.o.backoff ?? backoffDelay)(0);
      this.setState({ status: "disconnected", closeCode: code });
      this.log("cloud: hello refused, saying fewer capabilities (a cloud from before)", { code, retryMs: delay, capabilities: HELLO_CAPABILITIES_BEFORE });
      this.reconnectTimer = setTimeout(() => this.connect(), delay);
      return;
    }
    // A 4401 can come from a cloud that closed a slow hello with it (older clouds) or a passing
    // fault: only the same answer several times in a row means the credential is really rejected.
    if (code === CLOSE_CODES.UNAUTHENTICATED && ++this.unauthStreak <= this.o.unauthRetries) {
      const delay = (this.o.backoff ?? backoffDelay)(this.attempt++);
      this.setState({ status: "disconnected", closeCode: code });
      this.log("cloud: credential refused, checking again", { code, retryMs: delay, attempt: this.unauthStreak });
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
    this.log("cloud: disconnected", { code, retryMs: delay });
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
      (["send_message", "compose_email", "forward_email"].includes(f.action) && !f.outlookVersion));
    if ((NEVER_FOR_AGENTS.has(f.action) || unsanctioned) && f.caller?.type === "agent") {
      this.sendRes(f.id, { kind: "res", ok: false, error: makeError("NOT_ALLOWED", "Only the owner can do this, from the J-Inbox web page.") });
      this.o.onRequest?.({ action: f.action, ok: false, code: "NOT_ALLOWED", ms: 0, caller: f.caller });
      return;
    }
    // "media-lanes.v1": streamed downloads have their own limit (the room's lanes together), are not among the
    // requests in flight, and start at once beside the others instead of waiting in their queue.
    const media = ACTIONS[f.action].streamed;
    if (!media && this.pending.size - this.mediaActive >= this.o.maxPending) return this.refuse(f, "Too many requests in flight on this computer.");
    if (media && this.mediaActive >= MAX_MEDIA_STREAMS_TOTAL) return this.refuse(f, "Too many media downloads at once.");
    const e: Entry = { id: f.id, action: f.action, gen: this.gen, ctl: new AbortController(), answered: false, started: false, settled: false, media, t0: Date.now(), caller: f.caller };
    const app = chatLoginApp(f.action, f.params);
    if (app) e.app = app;
    this.pending.set(f.id, e);
    if (media) this.mediaActive++;
    // A send with a file uploads it to Beeper (or Gmail) first: the cloud gives it longer, so do we.
    // A forward (task #181) fetches the email's own files from Gmail and sends them: as long as a send with a file.
    // Task #356: so do a send of several files and a Gmail draft's save or send. The same test as the cloud's relayInner
    // (room.ts `long`): the req carries no timeout, so each side decides, and they must decide alike.
    const withFile = typeof f.params.attachmentId === "string" || Array.isArray(f.params.attachmentIds) || typeof f.params.mailDraftId === "string" || f.action === "forward_email" || f.action === "email_draft_save";
    const timeoutMs = media ? MEDIA_TIMEOUT_MS : withFile ? SEND_WITH_FILE_TIMEOUT_MS : (this.welcome?.requestTimeoutMs ?? 15_000);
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
   * Beeper status event: the owner's "Beeper is not running" banner depends on it.
   */
  sendEvent(f: EventFrame): boolean {
    if (this.state.status !== "connected" || !this.ws) return false;
    // A typing event only where the cloud said it takes them ("typing.v1"): an older cloud closes the socket on the kind.
    if (f.kind === "typing" && !this.typingOk) return false;
    if (f.kind !== "status" && (this.ws.bufferedAmount ?? 0) > this.o.maxBufferedEventBytes) return false;
    return this.sendFrame(f);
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
