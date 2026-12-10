// People's photos for one Gmail account (task #23, phase 3): the owner's own Google contacts, "Other contacts" (people
// the owner emailed, with their Google profile photo) and, for a Workspace account, the domain directory, read with the
// account's access token through the People API when the cloud asked Google for those scopes (GOOGLE_PHOTO_SCOPES on; the
// grant comes with each token refresh, client.ts). An email from someone in them carries `senderAvatarURL`, and a thread's
// row its `avatarURL` (map.ts): gmail://<account>/_photo/<id>, served by get_media from here.
//
//   - Read on start, then every PEOPLE_REFRESH_MS (a day), and when a sender not met before is missing, at most every
//     PEOPLE_MISS_REFRESH_MS (an hour). Each source paged, PEOPLE_PAGE_SIZE a page, at most PEOPLE_MAX_PER_SOURCE people.
//   - In that order of trust: a contact's photo over an Other contact's over the directory's. Google's letter placeholders
//     (`default: true`) are no photo. Only https URLs on *.googleusercontent.com are kept, asked for at PHOTO_SIZE px.
//   - A source Google refuses (no scope, no People API, no directory: 400, 403, 404) is none; one that fails for a while
//     (5xx, 429, the network) keeps what it said last time.
//   - The map (address -> photo URL) and the photos' bytes are in this process's memory only, never on disk, never sent
//     anywhere but to the owner's own pages as get_media answers. A photo's id is a hash of its Google URL, not of anyone's
//     address, so an asset URL in a result (which an agent may read) says nothing about whose photo it is.
//   - The bytes: from the photo URL itself (no token, no cookie), every redirect hop on *.googleusercontent.com (at most 3),
//     PHOTO_MAX_BYTES at most, sniffed (PNG, JPEG, GIF or WebP only), kept PHOTO_CACHE_BYTES in all, least recently used out.
import { createHash } from "node:crypto";
import { CONTACTS_SCOPE, DIRECTORY_SCOPE, OTHER_CONTACTS_SCOPE, gmailPhotoURL, makeError, type ErrorBody } from "@j-inbox/protocol";
import { sniffImageType } from "../media.ts";
import type { GCall, GCallOptions, GoogleGrant } from "./client.ts";

export const PEOPLE_PAGE_SIZE = 1000;
export const PEOPLE_MAX_PER_SOURCE = 5000;
export const PEOPLE_REFRESH_MS = 24 * 60 * 60_000;
export const PEOPLE_MISS_REFRESH_MS = 60 * 60_000;
/** The most addresses kept per account (a person may have several). */
export const PEOPLE_MAX_ADDRESSES = 20_000;
export const PHOTO_SIZE = 128;
export const PHOTO_MAX_BYTES = 256 * 1024;
export const PHOTO_CACHE_BYTES = 8 * 1024 * 1024;
const PHOTO_TIMEOUT_MS = 10_000;
const MAX_REDIRECTS = 3;
const MAX_EMAILS_PER_PERSON = 20;
/** Google's consumer domains: no Workspace directory to read. */
const CONSUMER_DOMAINS = new Set(["gmail.com", "googlemail.com"]);
const FULL_CONTACTS_SCOPE = "https://www.googleapis.com/auth/contacts";

export type PeopleSourceName = "contacts" | "other" | "directory";
/** The client calls this needs (GmailClient's). */
export type PeopleClient = { people(path: string, ctx?: GCallOptions): Promise<GCall>; grant(ctx?: GCallOptions): Promise<GoogleGrant | null | undefined>; knownGrant(): GoogleGrant | null };

const isObj = (v: unknown): v is Record<string, any> => typeof v === "object" && v !== null && !Array.isArray(v);

/** A photo URL Google gave, as one this connector fetches: https on a googleusercontent.com host, asked for at PHOTO_SIZE px. null: not one. */
export function photoURL(raw: unknown): string | null {
  if (typeof raw !== "string" || raw.length > 2048) return null;
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    return null;
  }
  if (!isPhotoHost(u)) return null;
  // Google's sizing: "=s100" (or "=s100-c") at the end of the path, else ?sz= (developers.google.com/people/api/rest/v1/people#Person.Photo).
  if (/=s\d{1,4}(?:-c)?$/.test(u.pathname)) u.pathname = u.pathname.replace(/=s\d{1,4}(?:-c)?$/, `=s${PHOTO_SIZE}`);
  else u.searchParams.set("sz", String(PHOTO_SIZE));
  return u.toString();
}

/** https, port 443, no credentials, a host under googleusercontent.com (lh3.googleusercontent.com and the like). */
export function isPhotoHost(u: URL): boolean {
  return u.protocol === "https:" && u.port === "" && !u.username && !u.password && /^[a-z0-9-]{1,63}\.googleusercontent\.com$/.test(u.hostname);
}

/** A photo's id in its asset URL: 128 bits of SHA-256 of its URL. Not of an address: the id says nothing about whose it is. */
export function photoID(url: string): string {
  return createHash("sha256").update(`hachi-photo\u0000${url}`).digest("hex").slice(0, 32);
}

/** A person's photo: the primary one that is no placeholder, else any that is none. null: only Google's letter, or none. */
export function photoOf(person: unknown): string | null {
  if (!isObj(person) || !Array.isArray(person.photos)) return null;
  const real = person.photos.filter((p: unknown) => isObj(p) && p.default !== true && typeof p.url === "string");
  const best = real.find((p: Record<string, any>) => p.metadata?.primary === true) ?? real[0];
  return best ? photoURL(best.url) : null;
}

/** A person's addresses, lower case. */
export function addressesOf(person: unknown): string[] {
  if (!isObj(person) || !Array.isArray(person.emailAddresses)) return [];
  const out: string[] = [];
  for (const e of person.emailAddresses.slice(0, MAX_EMAILS_PER_PERSON)) {
    const v = isObj(e) && typeof e.value === "string" ? e.value.trim().toLowerCase() : "";
    if (v.length >= 3 && v.length <= 254 && /^[^\s@]+@[^\s@]+$/.test(v) && !out.includes(v)) out.push(v);
  }
  return out;
}

const SOURCES: Record<PeopleSourceName, { path: (pageToken: string | null, profile: boolean) => string; key: string }> = {
  contacts: {
    path: (t) => `/v1/people/me/connections?${new URLSearchParams({ personFields: "names,emailAddresses,photos", pageSize: String(PEOPLE_PAGE_SIZE), ...(t ? { pageToken: t } : {}) })}`,
    key: "connections",
  },
  // READ_SOURCE_TYPE_PROFILE: the person's own Google profile photo, as Gmail shows it (a 400 for it: CONTACT alone).
  other: {
    path: (t, profile) => {
      const q = new URLSearchParams({ readMask: "names,emailAddresses,photos", pageSize: String(PEOPLE_PAGE_SIZE), ...(t ? { pageToken: t } : {}) });
      q.append("sources", "READ_SOURCE_TYPE_CONTACT");
      if (profile) q.append("sources", "READ_SOURCE_TYPE_PROFILE");
      return `/v1/otherContacts?${q}`;
    },
    key: "otherContacts",
  },
  directory: {
    path: (t) => `/v1/people:listDirectoryPeople?${new URLSearchParams({ readMask: "names,emailAddresses,photos", sources: "DIRECTORY_SOURCE_TYPE_DOMAIN_PROFILE", pageSize: String(PEOPLE_PAGE_SIZE), ...(t ? { pageToken: t } : {}) })}`,
    key: "people",
  },
};

/**
 * One source's address -> photo URL, and (task #356, recipient suggestions) address -> the person's name ("" for none).
 * refused: Google said no (none); failed: try again later (what it said before stands).
 */
export type SourceRead = { ok: true; photos: Map<string, string>; names: Map<string, string>; people: number } | { ok: false; refused: boolean };

/** A person's display name (one line, at most 200 characters), or "". */
export function nameOf(person: unknown): string {
  if (!isObj(person) || !Array.isArray(person.names)) return "";
  const n = person.names.find((x: unknown) => isObj(x) && typeof x.displayName === "string" && x.displayName.trim());
  return n ? String(n.displayName).replace(/[\u0000-\u001f\u007f-\u009f\u2028\u2029]+/g, " ").trim().slice(0, 200) : "";
}

/** Every page of one source, up to `max` people. */
export async function readSource(client: PeopleClient, name: PeopleSourceName, ctx: GCallOptions = {}, max = PEOPLE_MAX_PER_SOURCE): Promise<SourceRead> {
  const src = SOURCES[name];
  const photos = new Map<string, string>();
  const names = new Map<string, string>();
  let people = 0;
  let token: string | null = null;
  let profile = name === "other";
  for (let page = 0; page < Math.ceil(max / PEOPLE_PAGE_SIZE) + 1 && people < max; page++) {
    let r = await client.people(src.path(token, profile), ctx);
    if (!r.ok && r.error.code === "BAD_PARAMS" && profile && token === null) {
      profile = false;
      r = await client.people(src.path(token, profile), ctx);
    }
    if (!r.ok) return { ok: false, refused: r.error.code === "NOT_ALLOWED" || r.error.code === "BAD_PARAMS" || r.error.code === "NOT_FOUND" };
    const list: unknown[] = isObj(r.body) && Array.isArray(r.body[src.key]) ? r.body[src.key] : [];
    for (const person of list) {
      if (people >= max) break;
      people++;
      const name = nameOf(person);
      for (const a of addressesOf(person)) if (!names.has(a) || (!names.get(a) && name)) names.set(a, name);
      const url = photoOf(person);
      if (!url) continue;
      for (const a of addressesOf(person)) if (!photos.has(a)) photos.set(a, url);
    }
    const next = isObj(r.body) && typeof r.body.nextPageToken === "string" && r.body.nextPageToken ? r.body.nextPageToken : null;
    if (!next || next === token) break;
    token = next;
  }
  return { ok: true, photos, names, people };
}

/** Which sources this grant can read for `email`: a scope for each; the directory only for a Workspace account. */
export function sourcesFor(email: string, grant: GoogleGrant | null): PeopleSourceName[] {
  if (!grant?.photos) return [];
  const g = new Set(grant.scopes);
  const out: PeopleSourceName[] = [];
  if (g.has(CONTACTS_SCOPE) || g.has(FULL_CONTACTS_SCOPE)) out.push("contacts");
  if (g.has(OTHER_CONTACTS_SCOPE)) out.push("other");
  if (g.has(DIRECTORY_SCOPE) && !CONSUMER_DOMAINS.has(email.slice(email.lastIndexOf("@") + 1))) out.push("directory");
  return out;
}

export type PhotoBytes = { ok: true; mimeType: string; bytes: Uint8Array } | { ok: false; error: ErrorBody };
const nope = (code: ErrorBody["code"], message: string): PhotoBytes => ({ ok: false, error: makeError(code, message) });

async function readBytesCapped(res: Response, max: number): Promise<Uint8Array | null> {
  const declared = Number(res.headers.get("content-length"));
  if (Number.isFinite(declared) && declared > max) {
    await res.body?.cancel().catch(() => {});
    return null;
  }
  if (!res.body) return new Uint8Array(0);
  const reader = res.body.getReader();
  const parts: Uint8Array[] = [];
  let n = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    n += value.length;
    if (n > max) {
      await reader.cancel().catch(() => {});
      return null;
    }
    parts.push(value);
  }
  const out = new Uint8Array(n);
  let at = 0;
  for (const p of parts) out.set(p, at), (at += p.length);
  return out;
}

/** A photo's bytes from its Google URL: no token, no cookie, each redirect hop checked, PHOTO_MAX_BYTES, images only. */
export async function fetchPhoto(url: string, doFetch: typeof fetch = fetch, signal?: AbortSignal): Promise<PhotoBytes> {
  let at: URL;
  try {
    at = new URL(url);
  } catch {
    return nope("NOT_FOUND", "No such photo.");
  }
  for (let hop = 0; ; hop++) {
    if (!isPhotoHost(at)) return nope("NOT_FOUND", "This photo is not on Google's photo hosts.");
    let res: Response;
    try {
      const timer = AbortSignal.timeout(PHOTO_TIMEOUT_MS);
      res = await doFetch(at.toString(), { method: "GET", headers: { accept: "image/webp,image/png,image/jpeg,image/gif" }, redirect: "manual", credentials: "omit", signal: signal ? AbortSignal.any([signal, timer]) : timer });
    } catch {
      return nope(signal?.aborted ? "TIMEOUT" : "UPSTREAM_DOWN", "Google's photo host is not reachable.");
    }
    if (res.status >= 300 && res.status < 400) {
      await res.body?.cancel().catch(() => {});
      const loc = res.headers.get("location");
      if (!loc || hop >= MAX_REDIRECTS) return nope("UPSTREAM_DOWN", "Google's photo host sent the photo elsewhere too often.");
      try {
        at = new URL(loc, at);
      } catch {
        return nope("UPSTREAM_DOWN", "Google's photo host sent an unreadable redirect.");
      }
      continue;
    }
    if (!res.ok) {
      await res.body?.cancel().catch(() => {});
      return nope(res.status === 404 || res.status === 410 ? "NOT_FOUND" : "UPSTREAM_DOWN", "Google's photo host did not give the photo.");
    }
    let bytes: Uint8Array | null;
    try {
      bytes = await readBytesCapped(res, PHOTO_MAX_BYTES);
    } catch {
      return nope("UPSTREAM_DOWN", "Google's photo host did not give the whole photo.");
    }
    if (!bytes) return nope("TOO_LARGE", "This photo is larger than a person's photo may be.");
    const type = sniffImageType(bytes);
    if (!type) return nope("NOT_FOUND", "Google's photo host did not give a picture.");
    return { ok: true, mimeType: type, bytes };
  }
}

export type PeoplePhotosOptions = {
  email: string;
  client: PeopleClient;
  /** For the photos' bytes (default fetch). */
  fetchImpl?: typeof fetch;
  now?: () => number;
  /** Addresses whose photo came, went or changed with a read (to read their threads again). */
  onChange?: (addresses: Set<string>) => void;
  log?: (msg: string) => void;
  maxPerSource?: number;
};

/** One Gmail account's people's photos (see the top of this file). */
export class PeoplePhotos {
  private byAddress = new Map<string, string>();
  /** Photo id -> URL: ids a result carried stay served while bounded, even after a newer read moved on from them. */
  private byID = new Map<string, string>();
  private last = new Map<PeopleSourceName, Map<string, string>>();
  /** Task #356: every address the sources gave and the person's name ("" for none), for recipient suggestions. Memory only. */
  private lastNames = new Map<PeopleSourceName, Map<string, string>>();
  private names = new Map<string, string>();
  private bytes = new Map<string, { mimeType: string; bytes: Uint8Array }>();
  private bytesTotal = 0;
  private reading: Promise<void> | null = null;
  private lastRead = -Infinity;
  private readOnce = false;
  private met = new Set<string>();
  private missed = false;
  private readonly now: () => number;

  constructor(private readonly o: PeoplePhotosOptions) {
    this.now = o.now ?? Date.now;
  }

  /** Task #356: the people the sources gave (address -> name, "" for none), for recipient suggestions. */
  contacts(): ReadonlyMap<string, string> {
    return this.names;
  }

  /** How many addresses have a photo. */
  get size(): number {
    return this.byAddress.size;
  }

  /** The asset URL of `address`'s photo, or undefined. A sender not met before with none asks for a read (at most hourly). */
  photoFor(address: string | undefined): string | undefined {
    if (!address) return undefined;
    const a = address.trim().toLowerCase();
    const url = this.byAddress.get(a);
    if (url) return gmailPhotoURL(this.o.email, photoID(url));
    if (this.readOnce && !this.met.has(a)) {
      if (this.met.size >= PEOPLE_MAX_ADDRESSES) this.met.clear();
      this.met.add(a);
      this.missed = true;
    }
    if (this.missed && !this.reading && this.now() - this.lastRead >= PEOPLE_MISS_REFRESH_MS) {
      this.missed = false;
      void this.refresh();
    }
    return undefined;
  }

  /** The grant says the cloud asks for photos and this account's access has none of them: Settings offers a reconnect. */
  needsReconnect(lacks: (scopes: readonly string[]) => boolean): boolean {
    const g = this.o.client.knownGrant();
    return !!g?.photos && lacks(g.scopes);
  }

  /** Read every source the grant allows again (one read at a time; a second call joins the first). */
  refresh(ctx: GCallOptions = {}): Promise<void> {
    this.reading ??= this.read(ctx).finally(() => {
      this.reading = null;
    });
    return this.reading;
  }

  private async read(ctx: GCallOptions): Promise<void> {
    this.lastRead = this.now();
    const grant = await this.o.client.grant(ctx).catch(() => undefined);
    // No access token just now (Google or the cloud not answering): what was there stands, until a read that knows.
    if (grant === undefined) return;
    const wanted = sourcesFor(this.o.email, grant);
    const next = new Map<PeopleSourceName, Map<string, string>>();
    const nextNames = new Map<PeopleSourceName, Map<string, string>>();
    for (const name of wanted) {
      const r = await readSource(this.o.client, name, ctx, this.o.maxPerSource).catch((): SourceRead => ({ ok: false, refused: false }));
      if (r.ok) next.set(name, r.photos), nextNames.set(name, r.names);
      else if (!r.refused && this.last.has(name)) next.set(name, this.last.get(name)!), nextNames.set(name, this.lastNames.get(name) ?? new Map());
    }
    this.last = next;
    this.lastNames = nextNames;
    const names = new Map<string, string>();
    for (const name of ["contacts", "other", "directory"] as const) {
      for (const [a, n] of nextNames.get(name) ?? []) {
        if (names.size >= PEOPLE_MAX_ADDRESSES) break;
        if (!names.has(a) || (!names.get(a) && n)) names.set(a, n);
      }
    }
    this.names = names;
    const map = new Map<string, string>();
    for (const name of ["contacts", "other", "directory"] as const) {
      for (const [a, url] of next.get(name) ?? []) {
        if (map.size >= PEOPLE_MAX_ADDRESSES) break;
        if (!map.has(a)) map.set(a, url);
      }
    }
    const changed = new Set<string>();
    for (const [a, url] of map) if (this.byAddress.get(a) !== url) changed.add(a);
    for (const a of this.byAddress.keys()) if (!map.has(a)) changed.add(a);
    this.byAddress = map;
    for (const url of new Set(map.values())) {
      const id = photoID(url);
      this.byID.delete(id);
      this.byID.set(id, url);
    }
    while (this.byID.size > 2 * PEOPLE_MAX_ADDRESSES) this.byID.delete(this.byID.keys().next().value!);
    this.readOnce = true;
    if (wanted.length) this.o.log?.(`gmail: people's photos read (${map.size} addresses)`);
    if (changed.size) this.o.onChange?.(changed);
  }

  /** get_media of gmail://<account>/_photo/<id>: the bytes (kept a while), fetched from Google's photo host. */
  async photo(id: string, signal?: AbortSignal): Promise<PhotoBytes> {
    // After a restart a page may ask for a photo of a result from before it: the first read is waited for.
    if (!this.byID.has(id) && this.reading) await Promise.race([this.reading, new Promise((r) => signal?.addEventListener("abort", r, { once: true }))]);
    const url = this.byID.get(id);
    if (!url) return nope("NOT_FOUND", "This person's photo is not known here any more.");
    const kept = this.bytes.get(id);
    if (kept) {
      this.bytes.delete(id);
      this.bytes.set(id, kept);
      return { ok: true, ...kept };
    }
    const r = await fetchPhoto(url, this.o.fetchImpl, signal);
    if (r.ok) {
      this.bytes.set(id, { mimeType: r.mimeType, bytes: r.bytes });
      this.bytesTotal += r.bytes.length;
      for (const [k, v] of this.bytes) {
        if (this.bytesTotal <= PHOTO_CACHE_BYTES) break;
        this.bytes.delete(k);
        this.bytesTotal -= v.bytes.length;
      }
    }
    return r;
  }
}
