import { randomBytes } from "node:crypto";
import {
  APP_PAUSED_MESSAGE, MAX_NAME_LENGTH, MAX_OUTLOOK_ACCOUNTS, MICROSOFT_PATHS, OUTLOOK_LIMIT_MESSAGE, OUTLOOK_NETWORK, emailRecipient, is, microsoftTokenResponse,
  outlookAccountID, parse, type Account, type ActionParams, type MicrosoftTokenResponse,
} from "@j-inbox/protocol";
import { SourceFailure } from "../merge.ts";
import { type FetchGraph, GraphClient, cappedBytes, fail } from "./graph.ts";
import type { MailboxStore, OutlookDB } from "./store.ts";
import type { GraphPage, GraphMessage, Mailbox } from "./types.ts";

export type Authorize = (id: string, signal?: AbortSignal, checkOnly?: boolean) => Promise<void>;
export type Refresh = (accountID: string, grant: string, signal: AbortSignal) => Promise<MicrosoftTokenResponse>;
type Identity = Pick<Connect, "tenant" | "object">;
// replyFrom is the address Microsoft put on a reply Hachi itself created. /me does not name it.
// learned are the owner's other addresses /me does not name either (learnOwn).
type Stored = { box: Mailbox; identity: Identity; grant: string; revision: string; replyFrom?: string; learned?: string[]; paused?: boolean; reauth?: boolean };
type Connect = ActionParams<"outlook_connect">;
// Microsoft's own mail domains for personal accounts: outlook.com, hotmail.co.uk, live.nl, outlook.com.br, msn.com.
const CONSUMER = /@(msn\.com|(outlook|hotmail|live)\.(com|[a-z]{2}|com?\.[a-z]{2}))$/;
type Options = {
  device: string;
  db: OutlookDB;
  refresh: Refresh;
  now?: () => number;
  fetchImpl?: FetchGraph;
  changed?: (event: "outlook.connected" | "outlook.removed" | "outlook.reauth") => void;
};

/** This channel only carries a sealed grant or a pending request ID. No mail or address. */
export function outlookRelay(o: { cloudURL: string; deviceToken: string; fetchImpl?: FetchGraph }) {
  async function call(path: string, data: object, signal?: AbortSignal) {
    const stop = AbortSignal.any(signal ? [signal, AbortSignal.timeout(15_000)] : [AbortSignal.timeout(15_000)]);
    try {
      const r = await (o.fetchImpl ?? fetch)(new URL(path, o.cloudURL).href, {
        method: "POST", headers: { authorization: "Bearer " + o.deviceToken, "content-type": "application/json" },
        signal: stop, redirect: "manual", body: JSON.stringify(data),
      });
      const out = JSON.parse(new TextDecoder().decode(await cappedBytes(r, 64 * 1024)));
      if (!r.ok) {
        if (out?.error?.code === "REAUTH_REQUIRED") fail("REAUTH_REQUIRED");
        if (r.status === 429) fail("RATE_LIMITED");
        // Older Workers used NOT_ALLOWED on the token endpoint for absent operator settings.
        if (path === MICROSOFT_PATHS.token && r.status === 403 && out?.error?.code === "NOT_ALLOWED") fail("UPSTREAM_DOWN");
        if (r.status === 401 || r.status === 403) fail("NOT_ALLOWED");
        fail("UPSTREAM_DOWN");
      }
      return out;
    } catch (e) {
      if (e instanceof SourceFailure) throw e;
      fail(stop.aborted ? "TIMEOUT" : "UPSTREAM_DOWN");
    }
  }
  return {
    refresh: async (accountID: string, grant: string, signal: AbortSignal) => {
      const result = parse(microsoftTokenResponse, await call(MICROSOFT_PATHS.token, { accountID, grant }, signal));
      return result.ok ? result.value : fail("UPSTREAM_DOWN");
    },
    authorize: async (id: string, signal?: AbortSignal, checkOnly = false) => {
      if (!id || (await call(MICROSOFT_PATHS.authorizeSend, { id, checkOnly }, signal))?.allowed !== true) fail("NOT_ALLOWED");
    },
  };
}

// On consumer mailboxes Graph can return the 64-bit CID instead of its zero-padded GUID.
function matchesIdentity(graphID: string, p: Identity): boolean {
  const oid = p.object.toLowerCase();
  if (graphID.toLowerCase() === oid) return true;
  return p.tenant.toLowerCase() === "9188040d-6c67-4c5b-b112-36a304b66dad" && /^[0-9a-f]{16}$/i.test(graphID) &&
    oid.replaceAll("-", "") === "0000000000000000" + graphID.toLowerCase();
}

async function profile(graph: GraphClient, accountID: string, p: Identity, signal?: AbortSignal): Promise<Mailbox> {
  const me = await graph.get<{ id: string; mail?: string; userPrincipalName?: string; proxyAddresses?: string[] }>(
    "/me?$select=id,mail,userPrincipalName,proxyAddresses", signal);
  if (typeof me?.id !== "string" || !matchesIdentity(me.id, p)) fail("CONFLICT");
  const smtp = (me.proxyAddresses ?? []).filter((a) => typeof a === "string" && /^smtp:/i.test(a));
  const email = (me.mail || smtp.find((a) => a.startsWith("SMTP:"))?.slice(5) || me.userPrincipalName)?.toLowerCase();
  if (!is(emailRecipient, email) || email.length > MAX_NAME_LENGTH || email.includes("#ext#")) fail("NOT_FOUND");
  const aliases = [...new Set(smtp.map((s) => s.slice(5).toLowerCase()).filter((a) => is(emailRecipient, a) && a !== email))];
  return { accountID, email, aliases };
}

export class OutlookAccount {
  readonly graph: GraphClient;
  readonly db: MailboxStore;
  private ctl = new AbortController();
  private renewal?: Promise<string>;
  private token?: { value: string; until: number };
  private readonly now: () => number;
  private retry?: { at: number; delay: number };
  private writes = Promise.resolve();

  constructor(private o: Options, private data: Stored, private save: (next: Stored) => void, first?: MicrosoftTokenResponse) {
    this.now = o.now ?? Date.now;
    this.db = o.db.mailbox(data.box.accountID);
    this.graph = new GraphClient({ signal: this.signal, token: (force, write) => this.refresh(force, write), fetchImpl: o.fetchImpl, reauth: () => this.reauth() });
    if (first) this.remember(first);
  }

  get box(): Mailbox {
    const { box, replyFrom, learned = [] } = this.data;
    const more = [...(replyFrom ? [replyFrom] : []), ...learned].filter((a) => a !== box.email && !box.aliases.includes(a));
    return more.length ? { ...box, aliases: [...new Set([...box.aliases, ...more])] } : box;
  }
  get replyFrom() { return this.data.replyFrom ?? this.data.box.email; }
  get revision() { return this.data.revision; }
  get signal() { return this.ctl.signal; }
  get status(): Account {
    return { accountID: this.box.accountID, network: OUTLOOK_NETWORK, name: this.box.email, removable: true,
      ...(this.data.replyFrom ? { replyFrom: this.data.replyFrom } : {}),
      status: this.data.paused ? "paused" : this.data.reauth ? "reconnect_required" : this.retry ? "disconnected" : "connected" };
  }
  get canPoll() {
    return !this.signal.aborted && !this.data.paused && !this.data.reauth && (!this.retry || this.now() >= this.retry.at);
  }
  /** `write`: about to change the mailbox. A paused mailbox's chats stay readable; a write answers Gmail's paused words. */
  check(signal?: AbortSignal, write = false) {
    if (this.signal.aborted) fail("NOT_FOUND");
    if (signal?.aborted) fail("TIMEOUT");
    if (this.data.paused && write) fail("CONFLICT", APP_PAUSED_MESSAGE);
    if (this.data.reauth) fail("REAUTH_REQUIRED");
    if (this.retry && this.now() < this.retry.at) fail("UPSTREAM_DOWN");
  }
  close() { this.ctl.abort(); this.token = undefined; }
  /** Only for the sender of a draft this account has just created and nobody has changed since. */
  learnReplyFrom(address: string) {
    if (address === this.replyFrom) return;
    const { replyFrom, ...rest } = this.data;
    this.update(address === rest.box.email ? rest : { ...rest, replyFrom: address });
  }
  /**
   * A personal account's /me does not list its aliases. Microsoft knows them: its own reply-all leaves them out. Only its
   * consumer domains count, so an address it dropped for another reason is not taken for the owner's. Connecting again
   * forgets them, the way out of a wrong one; the next reply-all teaches them again.
   */
  learnOwn(dropped: string[]) {
    const known = new Set([this.data.box.email, ...this.box.aliases]);
    const found = [...new Set(dropped)].filter((a) => !known.has(a) && CONSUMER.test(a));
    if (found.length) this.update({ ...this.data, learned: [...(this.data.learned ?? []), ...found].slice(-20) });
  }
  private reauth() {
    if (!this.signal.aborted && !this.data.reauth) {
      this.update({ ...this.data, reauth: true });
      this.o.changed?.("outlook.reauth");
    }
  }
  private update(next: Stored) {
    this.save(next);
    this.data = next;
  }
  private remember(t: MicrosoftTokenResponse) {
    this.retry = undefined;
    this.token = { value: t.accessToken, until: this.now() + t.expiresIn * 1000 - 60_000 };
    return t.accessToken;
  }
  // Never tie a shared refresh to one caller's lifetime. Invalidate on removal or reconnect.
  async refresh(force = false, write = false): Promise<string> {
    this.check(undefined, write);
    if (this.renewal) return this.renewal;
    if (!force && this.token && this.token.until > this.now()) return this.token.value;
    // A rejected token must not be reused if a later profile check fails temporarily.
    this.token = undefined;
    const renewal = this.o.refresh(this.box.accountID, this.data.grant, this.signal).then(async (next) => {
      this.check();
      if (next.grant) this.update({ ...this.data, grant: next.grant });
      // Use the new token only for /me until it proves this is still the same primary mailbox.
      // The short-lived client avoids recursing into this renewal from the shared Graph client.
      const graph = new GraphClient({ signal: this.signal, token: async () => next.accessToken, fetchImpl: this.o.fetchImpl });
      const current = await profile(graph, this.box.accountID, this.data.identity, this.signal).catch((e) => {
        if (e instanceof SourceFailure && ["NOT_FOUND", "CONFLICT", "NOT_ALLOWED"].includes(e.body.code)) fail("REAUTH_REQUIRED");
        throw e;
      });
      this.check();
      if (current.email !== this.data.box.email) fail("REAUTH_REQUIRED");
      if (JSON.stringify(current.aliases) !== JSON.stringify(this.data.box.aliases)) this.update({ ...this.data, box: current });
      return this.remember(next);
    }).catch((e) => {
      if (e instanceof SourceFailure && e.body.code === "REAUTH_REQUIRED") this.reauth();
      else if (!this.signal.aborted && e instanceof SourceFailure && ["UPSTREAM_DOWN", "TIMEOUT", "RATE_LIMITED"].includes(e.body.code)) {
        const delay = this.retry ? Math.min(this.retry.delay * 2, 300_000) : 30_000;
        this.retry = { at: this.now() + delay, delay };
      }
      throw e;
    }).finally(() => { this.renewal = undefined; });
    return this.renewal = renewal;
  }
  write<T>(work: () => Promise<T>, signal?: AbortSignal): Promise<T> {
    const result = this.writes.then(async () => {
      this.check(signal, true);
      return work();
    });
    this.writes = result.then(() => {}, () => {});
    return result;
  }
  /**
   * The writes queued so far have run out, whatever became of them. A read waits here to see what they wrote, without
   * joining the queue: no later write waits for it. It stops waiting when its own signal ends or the account closes.
   */
  settled(signal?: AbortSignal): Promise<void> {
    const stop = signal ? AbortSignal.any([this.signal, signal]) : this.signal;
    if (stop.aborted) return Promise.resolve();
    return new Promise((resolve) => {
      const done = () => {
        stop.removeEventListener("abort", done);
        resolve();
      };
      stop.addEventListener("abort", done, { once: true });
      void this.writes.then(done);
    });
  }
}

export class OutlookAccounts {
  private directory: MailboxStore;
  private live = new Map<string, OutlookAccount>();
  private attempts = new Map<string, number>();
  private sequence = 0;
  private stopped = false;

  constructor(private o: Options) {
    this.directory = o.db.mailbox("directory");
    const device = this.directory.get<string>("meta", "device");
    if (device && device !== o.device) {
      this.directory.transaction(() => {
        for (const r of this.directory.values<Stored>("mailboxes")) this.beginPurge(r.box.accountID);
        this.directory.clear("mailboxes");
      });
    }
    this.directory.put("meta", "device", o.device);
    for (const r of this.directory.values<Stored>("mailboxes")) this.install(r);
  }
  private install(r: Stored, first?: MicrosoftTokenResponse) {
    const id = r.box.accountID;
    this.live.get(id)?.close();
    this.o.db.invalidate(id);
    const account = new OutlookAccount(this.o, r, (next) => {
      if (this.live.get(id) !== account) fail("NOT_FOUND");
      this.directory.put("mailboxes", id, next);
    }, first);
    this.live.set(id, account);
  }
  get(id: string) { return this.live.get(id); }
  list() { return [...this.live.values()]; }

  async connect(p: Connect, signal?: AbortSignal, retryPurge?: (id: string) => void): Promise<string> {
    const turn = ++this.sequence;
    const id = await outlookAccountID(p.tenant, p.object);
    const current = this.live.get(id);
    if (this.stopped || (this.attempts.get(id) ?? 0) > turn || (p.reconnect && id !== p.reconnect)) fail("CONFLICT");
    if (this.directory.get("purges", id)) {
      retryPurge?.(id);
      if (this.directory.get("purges", id)) fail("UPSTREAM_DOWN");
    }
    if (p.reconnect && !current) fail("CONFLICT");
    // Before Microsoft's token exchange, in words the Worker tells from an IT policy refusal.
    if (!current && this.live.size >= MAX_OUTLOOK_ACCOUNTS) fail("NOT_ALLOWED", OUTLOOK_LIMIT_MESSAGE);
    this.attempts.set(id, turn);
    const t = await this.o.refresh(id, p.grant, signal ?? AbortSignal.timeout(15_000));
    const graph = new GraphClient({ fetchImpl: this.o.fetchImpl, token: async () => t.accessToken });
    const box = await profile(graph, id, p, signal);
    const inbox = await graph.get<GraphPage<GraphMessage>>("/me/mailFolders/inbox/messages?$top=1&$select=id", signal);
    if (!Array.isArray(inbox?.value)) fail("NOT_FOUND");
    if (signal?.aborted) fail("TIMEOUT");
    if (this.stopped || this.attempts.get(id) !== turn || this.live.get(id) !== current) fail("CONFLICT");
    if (!current && this.live.size >= MAX_OUTLOOK_ACCOUNTS) fail("NOT_ALLOWED", OUTLOOK_LIMIT_MESSAGE);
    const record: Stored = { box, identity: { tenant: p.tenant, object: p.object }, grant: t.grant ?? p.grant, revision: randomBytes(16).toString("hex"), paused: current?.status.status === "paused",
      ...(current && current.replyFrom !== box.email && current.box.email === box.email ? { replyFrom: current.replyFrom } : {}) };
    this.directory.put("mailboxes", id, record);
    this.install(record, t);
    this.o.changed?.("outlook.connected");
    return id;
  }

  pause(id: string, paused: boolean) {
    const r = this.directory.get<Stored>("mailboxes", id);
    if (!r) fail("NOT_FOUND");
    const next = { ...r, paused };
    this.directory.put("mailboxes", id, next);
    this.install(next);
  }

  // Commit this intent with grant removal. Other local stores may need to finish on the next boot.
  private beginPurge(id: string) {
    this.directory.put("purges", id, id);
    this.o.db.purge(id);
  }
  pendingPurges(): string[] { return this.directory.values<string>("purges"); }
  finishPurge(id: string) { this.directory.delete("purges", id); }

  remove(id: string) {
    this.attempts.set(id, ++this.sequence);
    if (!this.live.has(id)) fail("NOT_FOUND");
    this.directory.transaction(() => {
      this.directory.delete("mailboxes", id);
      this.beginPurge(id);
    });
    this.live.get(id)?.close();
    this.live.delete(id);
    this.o.changed?.("outlook.removed");
  }
  stop() {
    this.stopped = true;
    for (const a of this.live.values()) a.close();
    this.live.clear();
  }
}
