import { MAX_UPLOAD_BYTES } from "@j-inbox/protocol";
import type { OutgoingFile } from "../gmail/mime.ts";
import { SourceFailure } from "../merge.ts";
import { cappedBytes, fail, GraphError, uploadOrigin, type GraphClient } from "./graph.ts";
import type { GraphAttachment, GraphPage } from "./types.ts";

// One POST carries the file base64 in JSON, a third more. Graph refuses a body over 4 MiB with 413: "Maximum POST byte size for
// uploading is exactly 3145611 bytes" (msgraph-sdk-java-auth#52). Microsoft's own line is 3 MB: "under 3 MB" by one POST,
// "between 3 MB and 150 MB" by upload session (outlook-large-attachments). From 3,000,000 bytes a file goes by session.
const DIRECT_LIMIT = 3_000_000;
const CHUNK = 2 * 1024 * 1024;
const FILE = "#microsoft.graph.fileAttachment";
const FIELDS = "id,name,contentType,size,isInline,lastModifiedDateTime";
const CONTENT_ID = ",microsoft.graph.fileAttachment/contentId";

function validID(id: string): boolean {
  return typeof id === "string" && !!id && id !== "." && id !== "..";
}

function attachments(id: string): string {
  if (!validID(id)) fail("BAD_PARAMS");
  return "/me/messages/" + encodeURIComponent(id) + "/attachments";
}

function metadata(file: GraphAttachment, writing = false): GraphAttachment {
  if (!validID(file?.id)) fail(writing ? "UNKNOWN_OUTCOME" : "UPSTREAM_DOWN");
  const { contentBytes, ...rest } = file;
  return rest;
}

export async function listFiles(
  graph: Pick<GraphClient, "get">, immutableId: string, signal?: AbortSignal,
): Promise<GraphAttachment[]> {
  const base = attachments(immutableId) + "?$select=" + FIELDS;
  // contentId is a property of the derived file type. Older endpoints can reject the cast.
  let path: string | undefined = base + CONTENT_ID;
  const files: GraphAttachment[] = [];
  const seen = new Set<string>();
  while (path) {
    if (seen.has(path) || seen.size >= 128) fail("UPSTREAM_DOWN");
    seen.add(path);
    let page: GraphPage<GraphAttachment>;
    try {
      page = await graph.get<GraphPage<GraphAttachment>>(path, signal);
    } catch (e) {
      if (seen.size !== 1 || !(e instanceof GraphError) || e.status !== 400) throw e;
      path = base;
      continue;
    }
    if (!Array.isArray(page?.value)) fail("UPSTREAM_DOWN");
    for (const file of page.value) files.push(metadata(file));
    path = page["@odata.nextLink"];
    if (path != null && (typeof path !== "string" || !path)) fail("UPSTREAM_DOWN");
  }
  return files;
}

/** How a message is read with its files: 0 with each file's contentId (the derived type's), 1 without it, 2 the files listed apart. */
export type FilesWay = 0 | 1 | 2;
const expanded = (way: FilesWay) => "&$expand=attachments($select=" + FIELDS + (way ? "" : CONTENT_ID) + ")";
type WithFiles = { attachments?: GraphAttachment[]; "attachments@odata.nextLink"?: string };

/**
 * Task #508: a message and its files' metadata in one Graph call ($expand), the fields listFiles selects and never a
 * file's bytes. `path`: the message with its `$select`. `from`: the first way to try (FilesWay). A 400 (the contentId cast,
 * or `$select` on expanded files, refused: "Not all resources or relationships support using $select on expanded items",
 * query-parameters) goes on to the next way, and `way` says which one answered, for the caller's next read. `files` is
 * undefined when the caller has to list them (listFiles): way 2, more files than the answer holds, an answer too large, or
 * way 1 with any file. Way 1 has no contentId, and listFiles asks for it on its own: an endpoint can refuse the cast only in
 * $expand, and one 400 puts the whole mailbox on way 1. Listed again, a file has its contentId wherever the two-call read
 * had it (a cid: picture is matched to its place, a reply's version is the same whichever way read the email). An email
 * with no file is still one call.
 */
export async function messageWithFiles<M extends object>(
  graph: Pick<GraphClient, "get">, path: string, from: FilesWay, signal?: AbortSignal,
): Promise<{ message: M; files?: GraphAttachment[]; way: FilesWay }> {
  for (let way = from; way < 2; way++) {
    let message: M & WithFiles;
    try {
      message = await graph.get<M & WithFiles>(path + expanded(way), signal);
    } catch (e) {
      if (e instanceof GraphError && e.status === 400) continue;
      // The files came with their bytes, or the message alone is too large: read as before, which says so itself. Read
      // alone, it was the files: an endpoint that sends their bytes is not asked this way again (way 2), or each email
      // with a large file would be downloaded up to the cap first.
      if (e instanceof SourceFailure && e.body.code === "TOO_LARGE") return { message: await graph.get<M>(path, signal), way: 2 };
      throw e;
    }
    const listed = message?.attachments;
    if (!Array.isArray(listed) || message["attachments@odata.nextLink"] != null) return { message, way };
    // An endpoint that sends the bytes anyway is not asked this way again.
    const bytes = listed.some((file) => file?.contentBytes !== undefined);
    const files = listed.map((file) => metadata(file));
    return { message, ...(way === 0 || !files.length ? { files } : {}), way: bytes ? 2 : way };
  }
  return { message: await graph.get<M>(path, signal), way: 2 };
}

export async function readFile(
  graph: Pick<GraphClient, "bytes">, immutableId: string, file: GraphAttachment, signal?: AbortSignal,
): Promise<Uint8Array> {
  // $value returns raw bytes for files and MIME for attached Outlook items. Cloud links have neither.
  const type = file["@odata.type"];
  if (type && type !== FILE && type !== "#microsoft.graph.itemAttachment") fail("NOT_SUPPORTED");
  if (!validID(file.id)) fail("BAD_PARAMS");
  if ((file.size ?? 0) > MAX_UPLOAD_BYTES) fail("TOO_LARGE");
  return graph.bytes(attachments(immutableId) + "/" + encodeURIComponent(file.id) + "/$value", signal);
}

type Session = { uploadUrl: string; nextExpectedRanges?: string[]; expirationDateTime?: string };

// Outlook returns one offset, sometimes with a trailing hyphen in the initial response.
function nextByte(session: Session): number {
  const ranges = session?.nextExpectedRanges;
  const first = ranges?.[0];
  if (!Array.isArray(ranges) || ranges.length !== 1 || typeof first !== "string" || !/^\d+-?$/.test(first)) return NaN;
  return parseInt(first, 10);
}

async function progress(response: Response): Promise<number> {
  try {
    const data = await cappedBytes(response, 64 * 1024);
    return nextByte(JSON.parse(new TextDecoder().decode(data)));
  } catch { return NaN; }
}

function completedId(response: Response, origin: string): string {
  // The final 201 has no body. Extract only the ID, never follow the Location URL, which names the session's own host.
  try {
    const location = new URL(response.headers.get("Location") ?? "");
    const match = /\/Attachments\('([^']+)'\)$/i.exec(decodeURIComponent(location.pathname));
    if (location.origin === origin && match && validID(match[1]!)) return match[1]!;
  } catch { /* malformed Location after a possible commit */ }
  fail("UNKNOWN_OUTCOME");
}

/** How far an attach got, for its one log line: the step and the HTTP status. Never a URL, an ID, a file name or a body. */
type Trace = { step: string; status?: number; host?: string; final?: boolean };

/** The log line for an attach that failed at `step`. */
export function attachFailure(step: string, e: unknown, detail = e instanceof GraphError ? "HTTP " + e.status : ""): string {
  const code = e instanceof SourceFailure ? e.body.code : "INTERNAL";
  return `outlook: a file did not attach at ${step} (${detail ? detail + ", " : ""}${code})`;
}

// An upload host is logged only when it is one of Microsoft's service hosts, which names no tenant.
const hostLabel = (url: string) => {
  try {
    const host = new URL(url).hostname;
    if (/^([a-z0-9-]+\.)*(office|office365|outlook|live|microsoft)\.com$/.test(host)) return host;
  } catch { /* not a URL */ }
  return "";
};

// Attaches that never reached the final chunk and were refused outright: the file is not on the draft, now or later.
const notAdded = new WeakSet<object>();
/** Whether `e` is an attach Outlook or Hachi refused before the file could be stored. A lost answer never is. */
export const fileNotAdded = (e: unknown) => typeof e === "object" && e !== null && notAdded.has(e);

// Only a completed session supplies an Outlook REST ID. Direct POST results already use ImmutableId.
const locationID = Symbol("locationID");
type SessionFile = GraphAttachment & { [locationID]: string };
/** Whether addFile put `added` on the draft by upload session. */
export const bySession = (added: GraphAttachment) => locationID in added;

// The new file as listed and as read by its Location ID moments apart differ in time or size: Exchange may still be finishing
// it (#475 round 3, settle.ts). Read again once, the same checks follow.
const settling = new WeakSet<object>();
export const fileSettling = (e: unknown) => typeof e === "object" && e !== null && settling.has(e);

/** The least more than its bytes Graph may list a session's file as: its size is the stored item's, with the item's properties. */
export const SESSION_ITEM_SLACK = 64 * 1024;

/**
 * How much more than its bytes Graph may list a session's file as. Microsoft's own example (outlook-large-attachments)
 * uploads 3,483,322 bytes and lists 3,640,066, 4.5% more: a tenth more is allowed, at least SESSION_ITEM_SLACK.
 */
export const itemSlack = (bytes: number) => Math.max(SESSION_ITEM_SLACK, Math.ceil(bytes / 10));

/**
 * Whether Graph lists the size of the file Hachi added. A direct POST's answer already holds Graph's own size.
 * A session only knows the bytes it sent, which Graph lists somewhat larger (itemSlack), never smaller.
 */
export function addedSize(added: GraphAttachment, size: number | undefined): boolean {
  if (!(locationID in added)) return size === added.size;
  const sent = added.size ?? NaN;
  return typeof size === "number" && Number.isSafeInteger(size) && size >= sent && size <= sent + itemSlack(sent);
}

/**
 * The listed ID of the file Hachi added. `listed`: the files on the draft that were not there before. A session's Location
 * gives an Outlook REST ID, which Graph resolves to the listed one. Where Graph will not read that ID (400 or 404), the one
 * new file stands for it: the caller has checked every other file and the rest of the draft, and the same checks follow.
 */
export async function verifiedUploadID(
  graph: Pick<GraphClient, "get">, immutableId: string, added: GraphAttachment, listed: GraphAttachment[], signal?: AbortSignal,
  log?: (line: string) => void,
): Promise<string> {
  if (!validID(added.id)) fail("CONFLICT");
  const exact = listed.filter((file) => file.id === added.id);
  if (exact.length === 1) return added.id;
  if (exact.length || !(locationID in added) || added[locationID] !== added.id) fail("CONFLICT");

  const path = attachments(immutableId) + "/" + encodeURIComponent(added.id) + "?$select=" + FIELDS;
  const resolved = await graph.get<GraphAttachment>(path, signal).catch((e) => {
    if (!(e instanceof GraphError) || ![400, 404].includes(e.status)) throw e;
    log?.(`outlook: the check read of an uploaded file answered HTTP ${e.status}; ${listed.length === 1 ? "the one new file stands for it" : "no single new file"}`);
    return listed.length === 1 ? listed[0]! : fail("CONFLICT");
  });
  if (!validID(resolved?.id)) fail("CONFLICT");
  const matches = listed.filter((file) => file.id === resolved.id);
  const listedFile = matches[0];
  if (!listedFile || matches.length !== 1) fail("CONFLICT");
  if (listedFile.lastModifiedDateTime !== resolved.lastModifiedDateTime || listedFile.size !== resolved.size) {
    try { fail("CONFLICT"); } catch (e) { settling.add(e as object); throw e; }
  }
  for (const file of [resolved, listedFile]) {
    if (file["@odata.type"] !== FILE || file.isInline !== false || file.name !== added.name ||
        !addedSize(added, file.size) || file.contentType !== added.contentType) fail("CONFLICT");
  }
  return resolved.id;
}

async function uploadFile(
  graph: Pick<GraphClient, "upload">, session: Session, file: OutgoingFile, trace: Trace, signal?: AbortSignal,
): Promise<SessionFile> {
  const url = session?.uploadUrl;
  if (typeof url !== "string" || !url) fail("UPSTREAM_DOWN");
  const origin = uploadOrigin(url);
  if (!origin) {
    // Nothing goes to another host, not even the cancel: the session expires by itself.
    trace.host = hostLabel(url);
    fail("NOT_SUPPORTED");
  }
  const size = file.bytes.length;
  const chunks = Math.ceil(size / CHUNK);
  let complete = false;
  try {
    if (session.nextExpectedRanges !== undefined && nextByte(session) !== 0) fail("UPSTREAM_DOWN");
    let start = 0;
    let recoveries = 0;
    // Bound the work even if the service repeatedly acknowledges a single byte.
    for (let i = 0; i < Math.ceil(size / CHUNK) + 4; i++) {
      if (signal?.aborted) fail("TIMEOUT");
      if (session.expirationDateTime && Date.parse(session.expirationDateTime) <= Date.now()) fail("UPSTREAM_DOWN");
      const end = Math.min(start + CHUNK, size);
      const headers = {
        "Content-Type": "application/octet-stream", "Content-Length": String(end - start),
        "Content-Range": `bytes ${start}-${end - 1}/${size}`,
      };
      const body = file.bytes.subarray(start, end) as Uint8Array<ArrayBuffer>;
      Object.assign(trace, { step: `chunk PUT ${Math.ceil(end / CHUNK)}/${chunks}`, status: undefined, final: trace.final || end === size });
      let response = await graph.upload(url, { method: "PUT", headers, body, signal }).catch((e) => {
        if (e instanceof SourceFailure && !["UPSTREAM_DOWN", "TIMEOUT"].includes(e.body.code)) throw e;
        return null;
      });
      trace.status = response?.status;
      if (response?.status !== 200) await response?.body?.cancel().catch(() => {});
      if (response?.status === 201) {
        complete = true;
        trace.step = "finish (Location)";
        if (end !== size) fail("UNKNOWN_OUTCOME");
        const id = completedId(response, origin);
        return { id, [locationID]: id, "@odata.type": FILE, name: file.fileName, contentType: file.mimeType, size };
      }
      // An interrupted PUT may have been accepted. Ask the same session where to resume.
      const interrupted = !response || response.status >= 500 || response.status === 408 || response.status === 416;
      const failure = end === size ? "UNKNOWN_OUTCOME" : "UPSTREAM_DOWN";
      if (interrupted) {
        if (signal?.aborted) fail(end === size ? "UNKNOWN_OUTCOME" : "TIMEOUT");
        if (++recoveries > 2) fail(failure);
        Object.assign(trace, { step: "progress GET", status: undefined });
        response = await graph.upload(url, { method: "GET", signal }).catch(() => null);
        trace.status = response?.status;
        if (response?.status !== 200) {
          await response?.body?.cancel().catch(() => {});
          fail(failure);
        }
      }
      if (!response) fail(failure);
      if (response.status !== 200) throw new GraphError(response.status, true);
      const offset = await progress(response);
      if (!Number.isSafeInteger(offset) || offset < start || (!interrupted && offset === start) || offset > end || offset >= size) {
        fail(failure);
      }
      start = offset;
    }
    return fail("UPSTREAM_DOWN");
  } finally {
    if (!complete) {
      // Cancellation also runs when the caller has already aborted. The session otherwise expires.
      await graph.upload(url, { method: "DELETE", signal: AbortSignal.timeout(3000) })
        .then((res) => res.body?.cancel()).catch(() => {});
    }
  }
}

export async function addFile(
  graph: Pick<GraphClient, "post" | "upload">, immutableId: string, file: OutgoingFile, signal?: AbortSignal, etag?: string,
  log?: (line: string) => void,
): Promise<GraphAttachment> {
  if (signal?.aborted) fail("TIMEOUT");
  const size = file.bytes.length;
  if (size > MAX_UPLOAD_BYTES) fail("TOO_LARGE");
  const path = attachments(immutableId);
  const attrs = { name: file.fileName, contentType: file.mimeType };
  const trace: Trace = { step: size < DIRECT_LIMIT ? "direct POST" : "create session" };
  try {
    if (size < DIRECT_LIMIT) {
      const saved = await graph.post<GraphAttachment>(path, {
        "@odata.type": FILE, ...attrs, contentBytes: Buffer.from(file.bytes).toString("base64"),
      }, signal, etag);
      return metadata(saved, true);
    }
    const session = await graph.post<Session>(path + "/createUploadSession", {
      AttachmentItem: { attachmentType: "file", ...attrs, size },
    }, signal, etag);
    return await uploadFile(graph, session, file, trace, signal);
  } catch (e) {
    // A plain 4xx refusal. A 409 or 412 (CONFLICT) says the draft changed in Outlook, and an unknown outcome may have been
    // taken: neither is only a refused file.
    const status = e instanceof GraphError ? e.status : trace.status;
    const local = trace.host !== undefined;
    const refusal = e instanceof GraphError && e.status >= 400 && e.status < 500 && !["UNKNOWN_OUTCOME", "CONFLICT"].includes(e.body.code);
    if (e instanceof SourceFailure && !trace.final && (local || refusal)) notAdded.add(e);
    log?.(attachFailure(trace.step, e, local ? ["upload host", trace.host, "refused"].filter(Boolean).join(" ") : status ? "HTTP " + status : ""));
    throw e;
  }
}
