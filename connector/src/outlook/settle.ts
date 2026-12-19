// #475 round 3: seconds after an upload session commits a file, Exchange changes the draft once more on its own. Microsoft
// does not say what changes. Hachi takes such a change as its own save's only while nothing the owner can see or send
// changed: the same words, recipients, sender and flags, the same other files, the same bytes in the uploaded file and the
// same MAPI properties Graph has no field for, within minutes of the upload by Microsoft's clock. Anything else stays a
// CONFLICT, and its one log line names the parts that differ, never their values.
import { createHash } from "node:crypto";
import { SourceFailure } from "../merge.ts";
import { itemSlack, readFile } from "./files.ts";
import { fail, GraphError, type GraphClient } from "./graph.ts";
import { digest, type GraphAttachment, type GraphMessage, type GraphRecipient } from "./types.ts";

export type FileIdentity = [id: string, name: string | null, size: number | null, contentType: string | null,
  contentId: string | null, isInline: boolean | null, lastModified: string | null];
// The draftId's digest writes a missing value as null as well (JSON arrays): the same IDs as before.
export const fileIdentity = (f: GraphAttachment): FileIdentity => [f.id, f.name ?? null, f.size ?? null, f.contentType ?? null,
  f.contentId ?? null, f.isInline ?? null, f.lastModifiedDateTime ?? null];
const FILE_PARTS = ["file id", "file name", "file size", "file type", "file content id", "file inline", "file modified time"];
export const versionOf = (m: GraphMessage) => m["@odata.etag"] || (m.changeKey ? 'W/"' + m.changeKey + '"' : fail("CONFLICT"));

/** What Hachi saved, part by part: the version as it is, every other part as a digest. */
export type Mark = { parts: Record<string, string>; files: FileIdentity[] };
const hashed = (v: unknown) => digest(JSON.stringify(v ?? null));
const list = (rs?: GraphRecipient[]) => (rs ?? []).map((r) => r.emailAddress?.address?.toLowerCase() ?? null);
// The names the email shows its recipients by: Hachi never writes or shows them, Outlook can change them.
const names = (m: GraphMessage) => [m.toRecipients, m.ccRecipients, m.bccRecipients, m.replyTo].map((rs) => (rs ?? []).map((r) => r.emailAddress?.name ?? null));
export function markOf(m: GraphMessage, files: GraphAttachment[]): Mark {
  return {
    parts: {
      version: versionOf(m), from: hashed(m.from?.emailAddress?.address), sender: hashed(m.sender?.emailAddress?.address),
      subject: hashed(m.subject), body: hashed([m.body?.contentType, m.body?.content]), to: hashed(list(m.toRecipients)),
      cc: hashed(list(m.ccRecipients)), bcc: hashed(list(m.bccRecipients)), "reply-to": hashed(list(m.replyTo)),
      "recipient names": hashed(names(m)), importance: hashed(m.importance), "read receipt": hashed(m.isReadReceiptRequested),
      "delivery receipt": hashed(m.isDeliveryReceiptRequested), categories: hashed(m.categories), flag: hashed(m.flag),
    },
    files: files.map(fileIdentity),
  };
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** The file properties that differ by name, files paired by ID and then in order; a different number is "file count". */
export function fileChanges(was: FileIdentity[], now: FileIdentity[]): string[] {
  if (was.length !== now.length) return ["file count"];
  const rest = now.filter((b) => !was.some((a) => a[0] === b[0]));
  const changed = new Set<number>();
  for (const a of was) {
    const b = now.find((f) => f[0] === a[0]) ?? rest.shift();
    a.forEach((v, i) => { if (!same(v, b?.[i])) changed.add(i); });
  }
  return FILE_PARTS.filter((_, i) => changed.has(i));
}

/** The parts of a draft that differ between two marks, by name only. */
export function changes(was: Mark, now: Mark): string[] {
  const parts = Object.keys({ ...was.parts, ...now.parts }).filter((k) => was.parts[k] !== now.parts[k]);
  return [...parts, ...fileChanges(was.files, now.files)];
}

/** MAPI properties Outlook can set on a draft that Graph has no field for (singleValueLegacyExtendedProperty). */
export const MAPI: Record<string, string> = {
  sensitivity: "Integer 0x0036", // PidTagSensitivity: classic Outlook's Private and Confidential
  "send time": "SystemTime 0x3FEF", // PidTagDeferredSendTime: Outlook on the web's Schedule send
  "delivery time": "SystemTime 0x000F", // PidTagDeferredDeliveryTime: classic Outlook's Do not deliver before
  expiry: "SystemTime 0x0015", // PidTagExpiryTime
  "message class": "String 0x001A", // PidTagMessageClass: S/MIME signing or encryption
  // Named properties in PSETID_Common ([MS-OXPROPS]), which classic Outlook sets on a draft.
  "voting buttons": "Binary {00062008-0000-0000-C000-000000000046} Id 0x8520", // PidLidVerbStream: Use Voting Buttons
  "flag for recipients": "String {00062008-0000-0000-C000-000000000046} Id 0x8530", // PidLidFlagRequest
};
/** Each MAPI property by name, as a digest of its value ("" when not set). null: Graph would not say. */
export type Props = Record<string, string> | null;
type Extended = GraphMessage & { singleValueExtendedProperties?: { id?: string; value?: string }[] };
// Graph may write "Integer 0x0036" as "Integer 0x36", and a GUID in either case.
const tag = (id = "") => id.trim().toLowerCase().replace(/\s+/g, " ").replace(/0x([0-9a-f]+)/g, (_, hex: string) => String(parseInt(hex, 16)));
// Graph leaves out the collection when no property matches the filter: then none is set.
const propsOf = (found: Extended["singleValueExtendedProperties"] = []): Props => Object.fromEntries(Object.entries(MAPI).map(([name, id]) => {
  const values = found.filter((p) => tag(p?.id) === tag(id)).map((p) => p.value ?? null);
  return [name, values.length ? hashed(values) : ""];
}));
// singleValueLegacyExtendedProperty-get documents one id a filter. Several joined with "or" is one read where Graph takes it.
const expand = (ids: string[]) => "&$expand=" + encodeURIComponent("singleValueExtendedProperties($filter=" + ids.map((id) => `id eq '${id}'`).join(" or ") + ")");
const oneByOne = new WeakSet<object>();

/**
 * The draft (`select`) with its MAPI properties, in the same read. Where Graph refuses the joined filter (400), the draft is
 * read without it and then each property on its own, kept only when every read is of the same version: read again once if
 * not. Else props is null.
 */
export async function readWithProps(graph: Pick<GraphClient, "get">, path: string, select: string, signal?: AbortSignal): Promise<{ m: GraphMessage; props: Props }> {
  const ids = Object.values(MAPI);
  if (!oneByOne.has(graph)) {
    try {
      const m = await graph.get<Extended>(path + "?$select=" + select + expand(ids), signal);
      return { m, props: propsOf(m?.singleValueExtendedProperties) };
    } catch (e) {
      if (!(e instanceof GraphError) || e.status !== 400) throw e;
      oneByOne.add(graph);
    }
  }
  let m: GraphMessage | undefined;
  read: for (let pass = 0; pass < 2; pass++) {
    m = await graph.get<GraphMessage>(path + "?$select=" + select, signal);
    const found: NonNullable<Extended["singleValueExtendedProperties"]> = [];
    for (const id of ids) {
      const one = await graph.get<Extended>(path + "?$select=id,changeKey" + expand([id]), signal).catch((e) => {
        if (e instanceof GraphError && e.status === 400) return null;
        throw e;
      });
      if (!one) break read;
      if (!one.changeKey || one.changeKey !== m?.changeKey) continue read;
      found.push(...one.singleValueExtendedProperties ?? []);
    }
    return { m, props: propsOf(found) };
  }
  return { m: m!, props: null };
}

export const sha = (bytes: Uint8Array) => createHash("sha256").update(bytes).digest("hex");
/** A file Hachi put on a draft by upload session: as Graph lists it now, its own length and hash, and when Graph stored it. */
export type Upload = { file: FileIdentity; bytes: number; sha: string; at: string };
/**
 * `props`: the MAPI properties read with the version that stored the uploads. `left`: how many more changes to take, at most
 * SETTLE_CHANGES for each upload still watched: each upload adds its own (drafts.ts checked).
 */
export type Settling = { uploads: Upload[]; props: Props; left: number };
/** How many changes Exchange may make after one upload. */
export const SETTLE_CHANGES = 3;
/** How long after an upload Exchange's own change to the uploaded file can come, by Microsoft's clock (lastModifiedDateTime). */
export const SETTLE_WINDOW_MS = 10 * 60_000;
/**
 * The same for a change that shows nothing of the upload, only a new version: the round 3 tester's came within 2 seconds
 * of the upload. A shorter window leaves less time for an edit in Outlook to something Hachi does not compare.
 */
export const SETTLE_QUIET_MS = 2 * 60_000;
// What of an uploaded file Exchange may list differently once it is done with it: never its name or whether it is inline.
const SETTLING = new Set(["version", "file id", "file size", "file type", "file content id", "file modified time"]);

async function matchesUpload(graph: Pick<GraphClient, "bytes">, id: string, u: Upload, signal?: AbortSignal) {
  // Use the original length. Graph can include item properties in the listed size.
  const bytes = await readFile(graph, id, { id: u.file[0], size: u.bytes }, signal).catch((e) => {
    if (e instanceof SourceFailure && ["UPSTREAM_DOWN", "TIMEOUT", "RATE_LIMITED", "REAUTH_REQUIRED"].includes(e.body.code)) throw e;
    return null;
  });
  return bytes && bytes.length === u.bytes && sha(bytes) === u.sha;
}

/** A small file we attached directly. Unlike a session upload, it can only change timestamp. */
export type DirectFile = Upload & { left: number };

/**
 * A small file's timestamp can move while a second file is uploading (#524). Require the original
 * file ID and all metadata except time, a recent upload and an exact read-back. A new message
 * version is never explained by this path. Only a checked attachment write owns its version change.
 */
export async function directTimes(graph: Pick<GraphClient, "bytes">, id: string, was: Mark, now: Mark,
  direct: DirectFile[] | undefined, checkedWrite: boolean, signal?: AbortSignal): Promise<DirectFile[] | undefined> {
  if (!direct?.length) return;
  const parts = changes(was, now).filter(p => !checkedWrite || p !== "version");
  if (!same(parts, ["file modified time"])) return;
  if (new Set(was.files.map(f => f[0])).size !== was.files.length || new Set(now.files.map(f => f[0])).size !== now.files.length) return;
  const next = [...direct];
  for (const file of now.files) {
    const old = was.files.find(a => a[0] === file[0]);
    if (!old || !same(old.slice(0, 6), file.slice(0, 6))) return;
    if (old[6] === file[6]) continue;
    const i = next.findIndex(u => same(u.file, old));
    const u = next[i];
    if (!u || u.left <= 0) return;
    const time = Date.parse(file[6] ?? "");
    const start = Date.parse(u.at);
    if (!(time >= start && time - start <= SETTLE_WINDOW_MS) || (old[6] && !(time > Date.parse(old[6])))) return;
    if (!await matchesUpload(graph, id, u, signal)) return;
    next[i] = { ...u, file, left: u.left - 1 };
  }
  return next;
}

/** The uploads still on the draft (`files`), as listed now and still within the window of `at`. */
export function carried(s: Settling | undefined, files: GraphAttachment[], at?: string): Settling | undefined {
  const uploads = (s?.uploads ?? []).flatMap((u) => {
    const f = files.find((f) => f.id === u.file[0]);
    return f && Date.parse(at ?? "") - Date.parse(u.at) <= SETTLE_WINDOW_MS ? [{ ...u, file: fileIdentity(f) }] : [];
  });
  return s && uploads.length ? { ...s, uploads, left: Math.min(s.left, SETTLE_CHANGES * uploads.length) } : undefined;
}

/**
 * Whether `now` differs from `was` only as Exchange finishing the uploads in `settling`: only the version and the uploaded
 * files' ID, size, type, content ID or time, each file the same name, inline or not, within its size slack and with the same
 * bytes; within the window; and the same MAPI properties when the version changed. `own`: the version is Hachi's own write.
 * `parts`: what differs, with why it was not taken. `uploads`: as `now` lists them.
 */
export async function finishing(graph: Pick<GraphClient, "bytes">, id: string, o: {
  was: Mark; now: Mark; at?: string; props?: Props; settling?: Settling; own?: boolean;
}, signal?: AbortSignal): Promise<{ taken: boolean; parts: string[]; uploads?: Upload[] }> {
  const all = changes(o.was, o.now);
  const parts = o.own ? all.filter((p) => p !== "version") : all;
  const settling = o.settling;
  const no = (...why: string[]) => ({ taken: false, parts: [...parts, ...why] });
  if (!all.length || !settling?.uploads.length || parts.some((p) => !SETTLING.has(p))) return no();
  if (settling.left <= 0) return no("too many changes");
  const gone = o.was.files.filter((a) => !o.now.files.some((b) => same(a, b)));
  const came = o.now.files.filter((b) => !o.was.files.some((a) => same(a, b)));
  const pairs = gone.flatMap((a) => came.filter((b) => b[0] === a[0]).map((b) => [a, b] as const));
  const left = [gone.filter((a) => !pairs.some(([p]) => p === a)), came.filter((b) => !pairs.some(([, p]) => p === b))];
  if (left[0]!.length > 1 || left[0]!.length !== left[1]!.length || pairs.length + left[0]!.length !== gone.length) return no();
  if (left[0]!.length) pairs.push([left[0]![0]!, left[1]![0]!]);
  const uploads = [...settling.uploads];
  for (const [a, b] of pairs) {
    const i = uploads.findIndex((u) => same(u.file, a));
    const u = uploads[i];
    if (!u || a[1] !== b[1] || a[5] !== b[5] || typeof b[2] !== "number" || b[2] < u.bytes || b[2] > u.bytes + itemSlack(u.bytes)) return no();
    uploads[i] = { ...u, file: b };
  }
  const latest = Math.max(Date.parse(o.at ?? ""), ...pairs.map(([, b]) => Date.parse(b[6] ?? "")).filter(Number.isFinite));
  const start = Math.max(...settling.uploads.map((u) => Date.parse(u.at)));
  if (!(latest - start <= (pairs.length ? SETTLE_WINDOW_MS : SETTLE_QUIET_MS))) return no("outside window");
  if (all.includes("version")) {
    if (!settling.props || !o.props) return no("extended properties unreadable");
    const props = Object.keys(MAPI).filter((k) => settling.props![k] !== o.props![k]);
    if (props.length) return no(...props);
  }
  for (const [, b] of pairs) {
    const u = uploads.find((u) => u.file === b)!;
    if (!await matchesUpload(graph, id, u, signal)) return no("file content");
  }
  return { taken: true, parts, uploads };
}

// A CONFLICT from a version check, with the parts that differ for its log line (OutlookDrafts.logged). None names a value.
const staleParts = new WeakMap<object, string[]>();
export function stale(parts: string[], message?: string): never {
  try {
    fail("CONFLICT", message);
  } catch (e) {
    staleParts.set(e as object, parts.length ? parts : ["draft id"]);
    throw e;
  }
}
/** Whether Graph refused a write's If-Match (409, 412): the draft has another version. */
export const versionRefused = (e: unknown) => e instanceof GraphError && [409, 412].includes(e.status);
/** The parts a version check found changed, if `e` is its refusal. */
export const changedParts = (e: unknown): string[] | undefined =>
  typeof e !== "object" || e === null ? undefined : staleParts.get(e) ?? (versionRefused(e) ? ["version"] : undefined);
