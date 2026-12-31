// The connector's Gmail side: the accounts (gmail.json + Keychain), one client and source per
// account, connecting a new account (gmail_connect), removing one (revoke at Google, forget),
// and the history poller; each account's people's photos (people.ts), read on start and daily.
import { aliasesOf, forgetOwnAddresses, knowsOwnAddresses, sendAsNamesOf, setOwnAddresses, signaturesOf } from "./own.ts";
import { GMAIL_NETWORK, gmailAccountID, lacksPhotoScopes, makeError, normalizeGmailAddress, type Account, type ErrorBody, type EventFrame } from "@j-inbox/protocol";
import type { RequestContext } from "../actions.ts";
import type { SecretStore } from "../secrets.ts";
import { GmailAccounts } from "./accounts.ts";
import { createGmailClient, revokeAtGoogle, type RefreshFn } from "./client.ts";
import { GmailPoller, type PollerOptions } from "./poller.ts";
import { createGmailSource, type GmailSource } from "./source.ts";
import { DraftCopies } from "./draft-copies.ts";
import { DraftFiles } from "./draft-files.ts";
import { ThreadMetaCache } from "./meta-cache.ts";
import { PEOPLE_REFRESH_MS, PeoplePhotos, type PhotoBytes } from "./people.ts";

export type GmailServiceOptions = {
  secrets: SecretStore;
  /** gmail.json (omit in tests for memory only). */
  path?: string;
  refresh: RefreshFn;
  gmailURL?: string;
  oauthURL?: string;
  /** The People API's origin (default https://people.googleapis.com). */
  peopleURL?: string;
  fetchImpl?: typeof fetch;
  /** The people's photos' own bytes, from Google's photo host (default fetchImpl, else fetch). */
  photoFetch?: typeof fetch;
  /** People's photos read again this often (default PEOPLE_REFRESH_MS, a day). */
  photosRefreshMs?: number;
  /** A read of an account's people's photos changed these addresses' (the inbox reads their threads again). */
  onPhotos?: (email: string, addresses: Set<string>) => void;
  scan?: { maxPages?: number; budgetMs?: number };
  pollIntervalMs?: number;
  /** While a J-Inbox page is open (default GMAIL_POLL_ACTIVE_INTERVAL_MS). */
  activePollIntervalMs?: number;
  now?: () => number;
  /** Each account's request pacing (GmailClientOptions): tests that do not test the pacing go faster than Gmail allows. */
  pacing?: { maxRequestsPerSecond?: number; retryDelaysMs?: number[]; backgroundUnits?: number };
  log?: (msg: string, fields?: Record<string, string | number | boolean | null>) => void;
  /** Thread metadata for the lists, shared by every account (the service's is kept on disk, sealed). Default: memory only. */
  metaCache?: ThreadMetaCache;
  /** Task #612: what is known of each draft saved and sent from here, every account's (the service's is kept on disk). Default: memory only. */
  draftCopies?: DraftCopies;
  /** Task #633: which file is which on those drafts, every account's (the service's is kept on disk). Default: memory only. */
  draftFiles?: DraftFiles;
  /** Lifecycle notes for the local audit log (metadata only). */
  onLifecycle?: (event: "gmail.connected" | "gmail.removed" | "gmail.reauth") => void;
  /** connect brought an account this computer did not have (not a reconnect, which keeps all that is known about it). */
  onNewAccount?: (email: string) => void;
  /** Task #356: RFC 8058's unsubscribe POST to a list's server (tests: a fake one). Default fetch. */
  unsubscribeFetch?: typeof fetch;
  /** Task #356: a list's host's addresses (tests: a fake). Default DNS. */
  resolveHost?: (host: string) => Promise<string[]>;
  /**
   * Task #508 (HAC-231): something that may change what a chat list answers (agent-copy.ts): each source's changes (its
   * writes, the poller's history), an account connected, removed, paused or needing reconnecting (or connected again), its
   * people's photos or its own addresses read again.
   */
  listsChanged?: () => void;
};

const err = (code: ErrorBody["code"], message: string) => ({ ok: false as const, error: makeError(code, message) });

export type GmailService = ReturnType<typeof createGmailService>;

/** Aliases change rarely. */
const OWN_ADDRESSES_REFRESH_MS = 6 * 60 * 60_000;

export function createGmailService(o: GmailServiceOptions) {
  const accounts = new GmailAccounts({ path: o.path, secrets: o.secrets, now: o.now });
  const sources = new Map<string, GmailSource>();
  const photos = new Map<string, PeoplePhotos>();
  const metaCache = o.metaCache ?? new ThreadMetaCache();
  const draftCopies = o.draftCopies ?? new DraftCopies();
  const draftFiles = o.draftFiles ?? new DraftFiles();
  let poller: GmailPoller | null = null;
  // Each account's name as its own sent mail shows it (sendAsNamesOf), last that Gmail said: it stands while Gmail does not answer.
  const sentNames = new Map<string, string>();

  function sourceFor(email: string): GmailSource {
    let s = sources.get(email);
    if (s) return s;
    const client = createGmailClient({
      email,
      refreshToken: () => accounts.refreshToken(email),
      refresh: o.refresh,
      baseURL: o.gmailURL,
      peopleURL: o.peopleURL,
      fetchImpl: o.fetchImpl,
      now: o.now,
      ...o.pacing,
      onReauth: () => {
        if (accounts.get(email)?.status !== "reconnect_required") {
          accounts.setStatus(email, "reconnect_required");
          o.listsChanged?.();
          o.onLifecycle?.("gmail.reauth");
          o.log?.("gmail: an account needs reconnecting");
        }
      },
      onHealthy: () => {
        const was = accounts.get(email)?.status;
        accounts.setStatus(email, "connected");
        if (was !== undefined && was !== "connected") o.listsChanged?.();
      },
    });
    const people = new PeoplePhotos({ email, client, fetchImpl: o.photoFetch ?? o.fetchImpl, now: o.now, log: o.log, onChange: (a) => (o.listsChanged?.(), o.onPhotos?.(email, a)) });
    photos.set(email, people);
    s = createGmailSource({ email, client, scan: o.scan, now: o.now, metaCache, photo: (a) => people.photoFor(a), contacts: () => people.contacts(), unsubscribeFetch: o.unsubscribeFetch, resolveHost: o.resolveHost, listsChanged: o.listsChanged, draftCopies, draftFiles });
    sources.set(email, s);
    return s;
  }
  const photosOf = (email: string): PeoplePhotos | null => (accounts.get(email) ? (sourceFor(email), photos.get(email)!) : null);
  /** Every connected account's people's photos, read again (one account after another). */
  async function refreshPhotos(): Promise<void> {
    for (const { email, status } of accounts.list()) if (status !== "reconnect_required") await photosOf(email)?.refresh().catch(() => {});
  }

  /** Each connected account, its aliases and the names they send under (own.ts). An alias Gmail will not list costs nothing: the address itself still counts. */
  async function refreshOwnAddresses(): Promise<void> {
    for (const { email } of accounts.list()) {
      // Removed while Google answered (here, or for an account before it): what was forgotten must not come back.
      const gone = () => !accounts.get(email);
      if (gone()) continue;
      // What was known stands until there is an answer: a moment without an account's aliases would make them someone else's.
      if (!knowsOwnAddresses(email)) setOwnAddresses(email, []);
      const s = sourceFor(email);
      const r = await s.sendAs().catch(() => null);
      if (!r?.ok || gone()) continue;
      const aliases = aliasesOf(r.data);
      let names = sendAsNamesOf(r.data);
      if (!names.has(email)) {
        // Gmail's default: no "send mail as" name, so the Google account's, which only the mail it sent shows.
        const nameless = new Set([email, ...aliases.map((a) => a.trim().toLowerCase())].filter((a) => !names.has(a)));
        const found = await s.sentName(nameless).catch(() => null);
        if (gone()) continue;
        if (found?.ok) sentNames.set(email, found.name);
        names = sendAsNamesOf(r.data, sentNames.get(email));
      }
      setOwnAddresses(email, aliases, names, signaturesOf(r.data));
      o.listsChanged?.();
    }
  }

  return {
    accounts,
    refreshOwnAddresses,
    refreshPhotos,
    /** An account's people's photos (people.ts), or null. */
    photos: photosOf,
    /** get_media of gmail://<account>/_photo/<id>. */
    async photo(email: string, id: string, signal?: AbortSignal): Promise<PhotoBytes> {
      const p = photosOf(email);
      return p ? p.photo(id, signal) : { ok: false, error: makeError("NOT_FOUND", "This photo's account is not on this computer any more.") };
    },
    emails(): string[] {
      return accounts.list().map((a) => a.email);
    },
    has(email: string): boolean {
      return accounts.get(email) !== null;
    },
    status(email: string) {
      return accounts.get(email)?.status ?? null;
    },
    source(email: string): GmailSource | null {
      return accounts.get(email) ? sourceFor(email) : null;
    },
    sources(): GmailSource[] {
      return accounts.list().map((a) => sourceFor(a.email));
    },
    /** status.accounts entries. */
    statusAccounts(): Account[] {
      // photosReconnect: only while the cloud asks for people's photos and this account's access has none (people.ts).
      return accounts.list().map((a) => ({ accountID: gmailAccountID(a.email), network: GMAIL_NETWORK, status: a.paused ? ("paused" as const) : a.status, name: a.email, removable: true, ...(a.status === "connected" && photos.get(a.email)?.needsReconnect(lacksPhotoScopes) ? { photosReconnect: true as const } : {}) }));
    },

    /**
     * gmail_connect: check the refresh token works and belongs to `email` (one users.getProfile),
     * then keep it. The token is not stored when the check fails.
     */
    async connect(rawEmail: string, refreshToken: string, ctx: RequestContext): Promise<{ ok: true; data: { accountID: string; connected: true } } | { ok: false; error: ErrorBody }> {
      const email = normalizeGmailAddress(rawEmail);
      if (!email) return err("BAD_PARAMS", "Not a Google account address.");
      const probe = createGmailSource({
        email,
        client: createGmailClient({ email, refreshToken: async () => refreshToken, refresh: o.refresh, baseURL: o.gmailURL, fetchImpl: o.fetchImpl, now: o.now }),
        now: o.now,
      });
      const p = await probe.profile(ctx);
      if (!p.ok) return p.error.code === "REAUTH_REQUIRED" ? err("NOT_ALLOWED", "Google did not accept this account's access. Try adding it again.") : p;
      if (normalizeGmailAddress(p.data.emailAddress) !== email) return err("NOT_ALLOWED", "This Gmail access belongs to a different account than the one that signed in.");
      const isNew = !accounts.get(email);
      try {
        await accounts.add(email, refreshToken);
      } catch {
        return err("INTERNAL", "The connector could not store the account in the Keychain.");
      }
      if (isNew) o.onNewAccount?.(email);
      o.listsChanged?.();
      // A fresh client (a reconnect replaces the token, maybe with people's photos now). The history position stays
      // (2026-11-16): it is the same mailbox, and what happened in it while it could not be read is announced, not skipped.
      sources.delete(email);
      photos.delete(email);
      void refreshOwnAddresses();
      void photosOf(email)?.refresh().catch(() => {});
      o.onLifecycle?.("gmail.connected");
      void poller?.pollAll();
      return { ok: true, data: { accountID: gmailAccountID(email), connected: true } };
    },

    /** remove_account for Gmail: revoke J-Inbox's access at Google, then forget the account here. */
    /** Task #121 (HAC-72): whether the owner's plan paused this account (not read, nothing sent). */
    paused(email: string): boolean {
      return accounts.get(email)?.paused === true;
    },
    /** Task #121: pause or resume an account; a resume reads on at once. False: no such account. */
    setPaused(email: string, on: boolean): boolean {
      const ok = accounts.setPaused(email, on);
      if (ok) o.listsChanged?.();
      if (ok && !on) void poller?.pollAll();
      return ok;
    },
    async remove(email: string): Promise<{ ok: true; revoked: boolean } | { ok: false; error: ErrorBody }> {
      if (!accounts.get(email)) return err("NOT_FOUND", "No such Gmail account on this computer.");
      const token = await accounts.refreshToken(email).catch(() => null);
      const revoked = token ? await revokeAtGoogle({ token, oauthURL: o.oauthURL, fetchImpl: o.fetchImpl }) : true;
      try {
        await accounts.remove(email);
      } catch {
        return err("INTERNAL", "The connector could not delete the account from the Keychain.");
      }
      sources.delete(email);
      photos.delete(email);
      poller?.forget(email);
      metaCache.forget(email);
      draftCopies.end(...draftFiles.forget(email));
      forgetOwnAddresses(email);
      sentNames.delete(email);
      o.listsChanged?.();
      o.onLifecycle?.("gmail.removed");
      return { ok: true, revoked };
    },

    /** `send` true = handed to a connected cloud link; `canSend` false while the link is down; `delivery`: whether the cloud got it; `rereadAccount`, `draftsAdded` (see GmailPoller). */
    startPolling(send: (f: EventFrame) => boolean, canSend?: () => boolean, more: Pick<PollerOptions, "delivery" | "rereadAccount" | "draftsAdded"> = {}) {
      for (const { email } of accounts.list()) if (!knowsOwnAddresses(email)) setOwnAddresses(email, []);
      void refreshOwnAddresses();
      setInterval(() => void refreshOwnAddresses(), OWN_ADDRESSES_REFRESH_MS).unref?.();
      void refreshPhotos();
      setInterval(() => void refreshPhotos(), o.photosRefreshMs ?? PEOPLE_REFRESH_MS).unref?.();
      poller ??= new GmailPoller({ sources: () => this.sources(), send, canSend, now: o.now, intervalMs: o.pollIntervalMs, activeIntervalMs: o.activePollIntervalMs, log: o.log, skip: (e) => accounts.get(e)?.status === "reconnect_required" || accounts.get(e)?.paused === true, stored: (e) => accounts.historyId(e), keep: (e, id) => accounts.setHistoryId(e, id), ...more });
      poller.start();
    },
    /** The cloud's viewers count: poll faster while the owner has a page open. */
    setViewers(count: number) {
      poller?.setActive(count > 0);
    },
    pollIntervalMs(): number | null {
      return poller?.intervalMs ?? null;
    },
    pollNow(): Promise<void> {
      return poller?.pollAll() ?? Promise.resolve();
    },
    /**
     * Task #508 (HAC-231): whether every account's mail is as last heard of, asked now (GmailPoller.current: each account's
     * history read at once, or within the last GMAIL_CURRENT_MS). True with no account; false while nothing polls.
     */
    async current(): Promise<boolean> {
      const all = accounts.list();
      // Task #508 (review): a paused account is never polled, so it is never known current: said at once, no other
      // account's history read for an answer worked out afresh anyway.
      if (all.some((a) => a.paused === true)) return false;
      // An account needing reconnecting is not listed (service.ts sourcesNow) or fails its listing (failedSources: no
      // copy); its coming back counts as a change (onHealthy, connect). It does not keep the others' copies from use.
      const emails = all.filter((a) => a.status !== "reconnect_required").map((a) => a.email);
      if (!emails.length) return true;
      const p = poller;
      if (!p) return false;
      return (await Promise.all(emails.map((e) => p.current(e)))).every(Boolean);
    },
    stopPolling() {
      poller?.stop();
      metaCache.flush();
    },
  };
}
