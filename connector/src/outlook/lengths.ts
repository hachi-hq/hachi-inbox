// Graph lists a file attachment's size as its stored item's, the file and the item's properties: a 47-byte file is 339.
// No field gives a file's own length short of downloading it. The connector keeps the length of each file Hachi put on a
// draft, encrypted by the message's immutable ID, which its sent email keeps, so both chips can say the real size.
import { itemSlack } from "./files.ts";
import type { MailboxStore } from "./store.ts";
import type { GraphAttachment } from "./types.ts";

/** A file Hachi put on a message: its attachment ID, name, type and size as Graph listed them then, and its own length. */
export type KnownLength = { id: string; name?: string; contentType?: string; listed?: number; bytes: number };

const TABLE = "lengths";
const FILE = "#microsoft.graph.fileAttachment";
// From 1 MiB a size reads to 0.1 MB, where the item's few hundred bytes do not show.
const SIZE_SHOWN_FROM = 1024 * 1024;

export function knownLengths(db: MailboxStore, message: string): KnownLength[] {
  const known = db.get<KnownLength[]>(TABLE, message);
  return Array.isArray(known) ? known : [];
}

/** Keeps what is known of the files still on the message (`files`), with the ones just added. */
export function keepLengths(db: MailboxStore, message: string, files: readonly GraphAttachment[], added: readonly KnownLength[]) {
  const ids = new Set(files.map((f) => f.id));
  const kept = [...knownLengths(db, message).filter((k) => !added.some((a) => a.id === k.id)), ...added].filter((k) => ids.has(k.id));
  if (kept.length) db.put(TABLE, message, kept);
  else db.delete(TABLE, message);
}

export function forgetLengths(db: MailboxStore, message: string) {
  db.delete(TABLE, message);
}

/**
 * The file's own length when Hachi put it there: the same attachment (its ID, name and type) listed from its length up to
 * itemSlack more, or, where Graph gave the sent copy other attachment IDs, the one length of a file of that name
 * and type listed at exactly the size Graph gave it then. Anything else is not known (undefined).
 */
export function lengthOf(known: readonly KnownLength[], a: GraphAttachment): number | undefined {
  const size = a.size;
  if (typeof size !== "number" || !Number.isSafeInteger(size)) return undefined;
  const same = known.filter((k) => k.name === a.name && k.contentType === a.contentType && Number.isSafeInteger(k.bytes) && k.bytes >= 0);
  const byID = same.find((k) => k.id === a.id);
  if (byID) return size >= byID.bytes && size <= byID.bytes + itemSlack(byID.bytes) ? byID.bytes : undefined;
  if (known.some((k) => k.id === a.id)) return undefined;
  const lengths = new Set(same.filter((k) => k.listed === size).map((k) => k.bytes));
  return lengths.size === 1 ? [...lengths][0] : undefined;
}

/**
 * The size a file's chip shows: its own length when known, else Graph's from SIZE_SHOWN_FROM, else none (undefined).
 * An attached Outlook item downloads as MIME, another length, and shows none.
 */
export function shownSize(known: readonly KnownLength[], a: GraphAttachment): number | undefined {
  if (a["@odata.type"] && a["@odata.type"] !== FILE) return undefined;
  const exact = lengthOf(known, a);
  if (exact !== undefined) return exact;
  return typeof a.size === "number" && Number.isSafeInteger(a.size) && a.size >= SIZE_SHOWN_FROM ? a.size : undefined;
}
