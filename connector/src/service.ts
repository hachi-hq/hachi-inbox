// The background service (`j-inbox run`, started by launchd): Beeper client + whitelist dispatcher
// + cloud link + Beeper events + health checks + re-sync + To do, with the local audit log and a small
// metadata-only state file that `j-inbox status` reads. And the inbox kept for sync (inbox/, "sync.v1"):
// inbox.db hears of every chat and message event the connector sends (or would send, while the cloud
// link is down), reads those chats again, and its changes go to the cloud as `sync` frames.
import { watchContacts } from "./contacts.ts";
import { readFileSync, rmSync } from "node:fs";
import { SYNC_MESSAGES_PER_CHAT, type EventFrame } from "@j-inbox/protocol";
import { createActions, createWriteDedupe } from "./actions.ts";
import { AssetAllowlist } from "./assets.ts";
import { AuditLog } from "./audit.ts";
import { createBeeperClient } from "./beeper-client.ts";
import { CloudLink, type LinkState, type SocketFactory } from "./cloud-link.ts";
import { waitUntilBridgedReady } from "./bridged.ts";
import { bridgedToken, bridgedURL, gmailPollOverride, googleEndpoints, hostedEngine, loadConfig, signinHelperExecutable, writeAtomic, type Paths } from "./config.ts";
import { createChatLogin } from "./chat-login.ts";
import { createSigninWindows, signinExecutable } from "./signin-window.ts";
import { hostedSigninWindow } from "./hosted/self-hosted.ts";
import { createDispatcher } from "./dispatcher.ts";
import { BeeperEventStream, HealthMonitor, Reconciler } from "./events.ts";
import { EventBuffer } from "./event-buffer.ts";
import { FileIdempotencyJournal } from "./idempotency.ts";
import { DraftStore } from "./drafts.ts";
import { UploadStore } from "./uploads.ts";
import type { SecretStore } from "./secrets.ts";
import { cloudTokenRefresher } from "./gmail/client.ts";
import { createGmailService } from "./gmail/service.ts";
import { GmailAccounts } from "./gmail/accounts.ts";
import { ThreadMetaCache } from "./gmail/meta-cache.ts";
import { isStorableSecret } from "./secrets.ts";
import { randomBytes } from "node:crypto";
import { UPDATE_COMMAND } from "./version.ts";
import { openInbox, photosChanged, readThrough, type Inbox } from "./inbox/index.ts";

export type ServiceOptions = {
  paths: Paths;
  secrets: SecretStore;
  version: string;
  socketFactory?: SocketFactory;
  healthIntervalMs?: number;
  backoff?: (attempt: number) => number;
  log?: (line: string) => void;
  /** Environment for the Google endpoint overrides (tests only; see googleEndpoints). */
  env?: Record<string, string | undefined>;
  fetchImpl?: typeof fetch;
  gmailPollIntervalMs?: number;
  /** While a J-Inbox page is open (tests; default GMAIL_POLL_ACTIVE_INTERVAL_MS). */
  gmailActivePollIntervalMs?: number;
  /** The inbox's first build: between two reads (tests; default 100 ms). */
  inboxPaceMs?: number;
  /**
   * Hosted (a tenant's container): the image's engine (HACHI_ENGINE) at the container's URL; no Contacts helper, and no sign-in
   * window but the self-hosted Mac app's (task #414: hosted/self-hosted.ts hostedSigninWindow).
   */
  hosted?: boolean;
  /** Task #293: a self-hosted container: unlinked (revoked, replaced, unknown), `j-inbox run` says so in its own words and asks for a new code, so none of the Mac's here. */
  selfHosted?: boolean;
  /** process.platform (tests: the Mac app's sign-in window, task #414, on a machine that is not a Mac). */
  platform?: string;
};

export type ExitReason = "not_paired" | "no_beeper_token" | "config_error" | "shutdown" | "revoked" | "unauthenticated" | "replaced" | "version";
export type ServiceExit = { reason: ExitReason; exitCode: number; message?: string };

export type ServiceState = {
  v: 1;
  pid: number;
  startedAt: string;
  updatedAt: string;
  cloud: { status: LinkState["status"]; since: string; closeCode?: number; reason?: string };
  beeper: { reachable: boolean; version: string | null; tokenValid?: boolean; appState?: string };
};

export type Service = {
  link: CloudLink | null;
  done: Promise<ServiceExit>;
  stop(graceMs?: number): Promise<void>;
};

/** The cloud no longer takes this device: removed, another paired in its place, or its token unknown (a self-hosted container pairs again: task #293). */
export const UNLINKED = new Set<ExitReason>(["revoked", "replaced", "unauthenticated"]);

/** Reasons to stay down: exit 0, so launchd (KeepAlive SuccessfulExit=false) does not restart. */
const STAY_DOWN = new Set<ExitReason>(["not_paired", "no_beeper_token", "config_error", "revoked", "unauthenticated", "replaced", "version"]);

/**
 * Process exit code. 0 only for the stay-down reasons; a stop by a signal (kill, Activity Monitor's
 * Quit) is 128 + the signal number, so launchd restarts the job. `launchctl bootout` removes the
 * job itself, so uninstall still stops it for good.
 */
export function exitCodeFor(reason: ExitReason, signal: string | null): number {
  if (STAY_DOWN.has(reason)) return 0;
  if (signal === "SIGINT") return 130;
  if (signal === "SIGTERM") return 143;
  return 1;
}

const MESSAGES: Partial<Record<ExitReason, string>> = {
  not_paired: "This computer is not paired. Run `j-inbox pair`.",
  no_beeper_token: "No Beeper access token. Run `j-inbox setup`.",
  revoked: "This computer was removed in the J-Inbox web page. Run `j-inbox pair` to pair it again.",
  unauthenticated: "The cloud did not accept this computer's credential. Run `j-inbox pair`.",
  replaced: "Another computer was paired in this one's place. Run `j-inbox pair` to switch back.",
  version: `This connector is too old for the cloud. Update it: ${UPDATE_COMMAND}`,
};

export function readState(p: Paths): ServiceState | null {
  try {
    const j = JSON.parse(readFileSync(p.stateFile, "utf8"));
    return j && j.v === 1 && typeof j.pid === "number" && j.cloud && j.beeper ? (j as ServiceState) : null;
  } catch {
    return null;
  }
}

/**
 * The key that seals the Gmail metadata cache file: from the Keychain, made there (32 random bytes)
 * the first time the service runs a Gmail account. null (the cache stays in memory) when there is
 * no Gmail account or the Keychain cannot be used.
 */
async function gmailCacheKey(secrets: SecretStore, paths: Paths, create: boolean): Promise<Uint8Array | null> {
  try {
    let k = await secrets.get("gmail-cache-key");
    if (!k) {
      if (!create && !new GmailAccounts({ path: paths.gmailFile, secrets }).list().length) return null;
      k = randomBytes(32).toString("base64url");
      await secrets.set("gmail-cache-key", k);
    }
    const b = isStorableSecret(k) ? Buffer.from(k, "base64url") : null;
    return b && b.length === 32 ? b : null;
  } catch {
    return null;
  }
}

/**
 * The key that seals inbox.db (the inbox kept for sync): from the Keychain, made there (32 random
 * bytes) the first time. null when the Keychain cannot be used: inbox.db then stays in memory (a new
 * epoch every start, so pages take a snapshot), never on disk in the clear.
 */
async function inboxKey(secrets: SecretStore): Promise<Uint8Array | null> {
  try {
    let k = await secrets.get("inbox-key");
    if (!k) {
      k = randomBytes(32).toString("base64url");
      await secrets.set("inbox-key", k);
    }
    const b = isStorableSecret(k) ? Buffer.from(k, "base64url") : null;
    return b && b.length === 32 ? b : null;
  } catch {
    return null;
  }
}

export async function startService(o: ServiceOptions): Promise<Service> {
  const log = o.log ?? ((line: string) => console.error(`${new Date().toISOString()} ${line}`));
  const exitNow = (reason: ExitReason, message?: string): Service => {
    log(`j-inbox: ${message ?? MESSAGES[reason]}`);
    return { link: null, done: Promise.resolve({ reason, exitCode: exitCodeFor(reason, null), message: message ?? MESSAGES[reason] }), stop: async () => {} };
  };

  let config;
  let google: { gmailURL: string; oauthURL: string; peopleURL: string };
  let pollMs: number | undefined;
  let signinExe = "";
  // bridged: hachi-bridged in Beeper's place (bridged.ts): its own URL and bearer, no Beeper sign-in to wait for.
  let bridged = false;
  try {
    config = loadConfig(o.paths);
    // Hosted: always hachi-bridged (hostedEngine refuses an image that asks for anything else), whatever an earlier image wrote in the config.
    bridged = o.hosted ? hostedEngine(o.env ?? {}) === "bridged" : config.engine === "bridged";
    if (o.hosted) config.beeperURL = bridgedURL(o.env ?? {});
    google = googleEndpoints(o.env ?? {}, o.paths);
    pollMs = o.gmailPollIntervalMs ?? gmailPollOverride(o.env ?? {}, o.paths);
    if (!o.hosted) signinExe = signinHelperExecutable(o.env ?? {}, o.paths, signinExecutable);
    // Task #414: the Mac app's own sign-in window, on the Mac its self-hosted inbox runs on (never Hachi's cloud, Linux or Docker).
    else signinExe = hostedSigninWindow(o.env ?? {}, o.paths, o.platform) ?? "";
  } catch (e) {
    return exitNow("config_error", (e as Error).message);
  }
  const deviceToken = await o.secrets.get("device-token");
  if (!deviceToken || !config.deviceID) return exitNow("not_paired", o.hosted ? "Not provisioned yet: no device token or device ID (`j-inbox hosted provision`)." : undefined);
  const beeperToken = bridged ? bridgedToken(o.env ?? {}) : await o.secrets.get("beeper-token");
  if (!beeperToken) return exitNow("no_beeper_token", bridged ? "HACHI_BRIDGED_TOKEN (hachi-bridged's token) is not set; `j-inbox hosted run` sets it." : undefined);

  const contacts = o.hosted ? { stop() {} } : watchContacts({ file: o.paths.contactsFile, helperApp: o.paths.contactsHelperApp, run: (cmd) => Bun.spawn(cmd, { stdout: "ignore", stderr: "ignore" }) });
  const audit = new AuditLog({ path: o.paths.auditFile });
  const startedAt = new Date().toISOString();
  const client = createBeeperClient({ baseURL: config.beeperURL, token: beeperToken });
  const assets = new AssetAllowlist({ path: o.paths.assetsFile });
  const idempotency = createWriteDedupe({ journal: new FileIdempotencyJournal(o.paths.idempotencyFile) });
  const sourcesNow = () => gmail.sources().filter((s) => gmail.status(s.email) !== "reconnect_required");
  // To do is gone (HAC-63, 2026-11-19): what its store kept on this computer goes too.
  try {
    rmSync(o.paths.todoFile, { force: true });
  } catch {}
  const actions = createActions(client, { connectorVersion: o.version, assets, idempotency, bridged });
  // Gmail: tokens in the Keychain, access tokens refreshed through the cloud (the client secret
  // cannot ship in this source-available connector), Gmail itself reached directly from this Mac.
  const metaCache = new ThreadMetaCache({ path: o.paths.gmailCacheFile, key: await gmailCacheKey(o.secrets, o.paths, false) });
  const gmail = createGmailService({
    metaCache,
    secrets: o.secrets,
    path: o.paths.gmailFile,
    refresh: cloudTokenRefresher({ cloudURL: config.cloudURL, deviceToken, fetchImpl: o.fetchImpl }),
    gmailURL: google.gmailURL,
    oauthURL: google.oauthURL,
    peopleURL: google.peopleURL,
    fetchImpl: o.fetchImpl,
    pollIntervalMs: pollMs,
    // People's photos came, went or changed: inbox.db reads again the kept threads they show in (photosChanged).
    onPhotos: (email, addresses) => inbox && photosChanged(inbox, email, addresses),
    activePollIntervalMs: o.gmailActivePollIntervalMs,
    log: (m) => log(m),
    onLifecycle: (e) => {
      audit.lifecycle(e);
      // The first Gmail account: from now on its list metadata is kept on disk too (sealed).
      if (e === "gmail.connected" && !metaCache.persistent) void gmailCacheKey(o.secrets, o.paths, true).then((k) => k && metaCache.persistTo(o.paths.gmailCacheFile, k));
      if (e === "gmail.connected") inbox?.build.kick();
    },
  });
  const drafts = new DraftStore({ path: o.paths.draftsFile });
  const uploads = new UploadStore({ dir: o.paths.uploadsDir, draftAlive: (id) => drafts.has(id) });
  // Connecting chat apps from the page: Beeper's own sign-in, and for a website sign-in a window on this Mac.
  // Hosted: no screen for a website's sign-in window (those sign-ins are not offered there), but the self-hosted Mac app's
  // (task #414): its window opens on that Mac, titled as the iPhone app's sheet is, and the hello says so.
  const windows = signinExe ? createSigninWindows({ executable: signinExe }) : null;
  const hostedWindow = !!o.hosted && !!windows;
  const chatLogin = createChatLogin({ client, windows, ...(hostedWindow ? { windowTitle: (name: string) => `Sign in to ${name}` } : {}) });
  // The inbox kept for sync. inbox.db that cannot be opened: the service runs without sync (no "sync.v1" in the hello).
  let inbox: Inbox | null = null;
  const key = await inboxKey(o.secrets);
  if (!key) log("inbox: no key in the Keychain, so inbox.db is kept in memory only");
  try {
    inbox = openInbox({
      path: key ? o.paths.inboxFile : ":memory:",
      key,
      // Late-bound: the dispatcher is made with the inbox's hooks.
      read: (chatID, ctx) => readThrough((a, p, c) => dispatcher.dispatch(a, p, c), SYNC_MESSAGES_PER_CHAT)(chatID, ctx),
      beeperPage: (cursor, ctx) => actions.internals.chatsPage(cursor, ctx),
      gmail: sourcesNow,
      // hachi-bridged: its logins' first sync (GET /v1/info ready), so the first build reads whole chats.
      ...(bridged ? { beeperReady: () => waitUntilBridgedReady({ url: config.beeperURL, token: beeperToken, stopped: () => stopping !== null }) } : {}),
      send: (f) => link.sendSync(f),
      connected: () => connected(),
      allow: (u) => assets.add(u),
      busy: () => {
        const s = link?.stats();
        return !!s && s.running + s.queued > 0;
      },
      paceMs: o.inboxPaceMs,
      log: (m) => log(m),
    });
  } catch (e) {
    log(`inbox: inbox.db could not be opened, so sync is off (${(e as Error).name})`);
  }
  const dispatcher = createDispatcher({ actions, client, assets, gmail, idempotency, drafts, uploads, chatLogin, inbox });

  let link: CloudLink;
  // The owner's open pages (the cloud's `viewers`; none until it says, and again when the link drops).
  let viewers = 0;
  // Chat and message events while the cloud link is down wait here (bounded) for the next welcome.
  const pending = new EventBuffer();
  const connected = () => link?.state.status === "connected";
  // inbox.db hears of every change, whether the cloud link is up or not.
  const emit = (f: EventFrame) => (inbox?.onEvent(f), link.sendEvent(f) || (!connected() && pending.add(f)));
  const send = (f: EventFrame) => emit(f);
  // Gmail keeps its own place in history instead: true only when the event really went out.
  const sendNow = (f: EventFrame) => (inbox?.onEvent(f), link.sendEvent(f));
  let lastBeeper = "";
  const health = new HealthMonitor({
    client,
    intervalMs: o.healthIntervalMs,
    moreAccounts: () => gmail?.statusAccounts() ?? [],
    onChange: (f) => {
      send(f);
      if (f.kind !== "status") return;
      const b = f.beeper;
      const label = !b.reachable ? "beeper.down" : b.tokenValid === false ? "beeper.unauthorized" : "beeper.up";
      if (label !== lastBeeper) {
        lastBeeper = label;
        audit.lifecycle(label);
        log(`beeper: ${label.slice(7)}`);
      }
      writeState();
    },
  });
  const reconciler = new Reconciler({ client, send });
  const events = new BeeperEventStream({
    baseURL: config.beeperURL,
    token: beeperToken,
    beeperVersion: () => health.current.version,
    backoff: o.backoff,
    onFrames: (frames) => {
      for (const f of frames) {
        if (f.kind === "status") health.setAppState(f.beeper.appState);
        // Task #239: someone typing goes out as it comes, only while a page is open to show it; never kept for later,
        // never in inbox.db.
        else if (f.kind === "typing") viewers > 0 && link.sendEvent(f);
        else send(f);
      }
    },
    // Every subscription, the first too: when Beeper starts after the connector, the welcome-time
    // re-sync found it down and sent nothing. Chats already reported are skipped by the Reconciler.
    onOpen: () => {
      void reconciler.run();
      // Beeper may have been down when the first build tried.
      inbox?.build.kick();
    },
    log: (m) => log(m),
  });

  const writeState = () => {
    const s = link?.state;
    const h = health.current;
    const state: ServiceState = {
      v: 1,
      pid: process.pid,
      startedAt,
      updatedAt: new Date().toISOString(),
      cloud: { status: s?.status ?? "idle", since: new Date(s?.since ?? Date.now()).toISOString(), ...(s?.closeCode !== undefined ? { closeCode: s.closeCode } : {}), ...(s?.reason ? { reason: s.reason } : {}) },
      beeper: { reachable: h.reachable, version: h.version, ...(h.tokenValid !== undefined ? { tokenValid: h.tokenValid } : {}), ...(h.appState ? { appState: h.appState } : {}) },
    };
    try {
      writeAtomic(o.paths.stateFile, JSON.stringify(state) + "\n");
    } catch {}
  };

  link = new CloudLink({
    url: config.cloudURL,
    token: deviceToken,
    deviceID: config.deviceID,
    connectorVersion: o.version,
    dispatcher,
    syncReady: () => inbox?.ready() ?? false,
    bridged,
    // Task #414: "chat-login-mac-window.v1" while the Mac app's window is there to open.
    ...(hostedWindow ? { macWindow: () => windows!.available() } : {}),
    socketFactory: o.socketFactory,
    backoff: o.backoff,
    hello: async () => {
      const h = await health.check();
      const gmailNetworks = gmail.emails().length ? ["Gmail"] : [];
      if (!h.reachable || h.tokenValid === false) return { beeperVersion: h.version, networks: gmailNetworks };
      const st = await actions.status({});
      return { beeperVersion: h.version, networks: [...new Set([...(st.ok ? (st.data.networks ?? []) : []), ...gmailNetworks])].sort() };
    },
    onWelcome: () => {
      send(health.statusFrame());
      const flushed = pending.flush((f) => link.sendEvent(f));
      if (flushed) log(`cloud: sent ${flushed} events kept while disconnected`);
      void reconciler.run();
      void gmail.pollNow();
    },
    onViewers: (count) => {
      viewers = count;
      gmail.setViewers(count);
    },
    onRequest: (r) => audit.request(r),
    onState: (s) => {
      if (s.status === "connected") audit.lifecycle("cloud.connected");
      else if (s.status === "disconnected") audit.lifecycle("cloud.disconnected", s.closeCode !== undefined ? { closeCode: s.closeCode } : {});
      else if (s.status === "stopped") audit.lifecycle("cloud.stopped", s.closeCode !== undefined ? { closeCode: s.closeCode } : {});
      writeState();
    },
    log: (m, f) => log(f ? `${m} ${JSON.stringify(f)}` : m),
  });

  const flushTimer = setInterval(() => {
    try {
      assets.flush();
    } catch {}
    try {
      uploads.purge();
    } catch {}
  }, 60_000);

  let stopping: Promise<void> | null = null;
  const stopAll = (graceMs: number) =>
    (stopping ??= (async () => {
      contacts.stop();
      events.stop();
      health.stop();
      gmail.stopPolling();
      clearInterval(flushTimer);
      // Sign-ins in progress are cancelled on Beeper, and a sign-in window closes.
      await chatLogin.stop().catch(() => {});
      await link.stop(graceMs);
      inbox?.stop();
      try {
        assets.flush();
      } catch {}
      writeState();
      audit.lifecycle("service.stopped");
    })());

  audit.lifecycle("service.started");
  log(`j-inbox ${o.version}: starting (device ${config.deviceID})`);
  // Before the link: the hello says "sync.v1" once the first build has started.
  inbox?.build.start();
  inbox?.sweep();
  health.start();
  events.start();
  gmail.startPolling(sendNow, connected);
  link.start();
  writeState();

  const done = link.done.then(async (s): Promise<ServiceExit> => {
    await stopAll(0);
    const reason: ExitReason = s.reason ?? "shutdown";
    // Self-hosted: unlinked and too old are said by `run` in its own words (hosted/self-hosted.ts), not the Mac's.
    if (reason !== "shutdown" && !(o.selfHosted && (UNLINKED.has(reason) || reason === "version"))) log(`j-inbox: ${MESSAGES[reason]}`);
    return { reason, exitCode: exitCodeFor(reason, null), ...(MESSAGES[reason] ? { message: MESSAGES[reason] } : {}) };
  });

  return { link, done, stop: (graceMs = 5000) => stopAll(graceMs) };
}
