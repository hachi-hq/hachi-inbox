// Vault (task #173): the owner's archive in the cloud. One generic table of cards in the owner's room
// (cloud room-vault.ts): every card has an id, a kind, links to other cards and its fields. A kind's
// fields are not columns: they are named in the card itself, so a new kind of card needs no schema
// change. A card of kind "definition" says which fields a kind has; with one, a card of that kind takes
// only those fields and its answers list the ones still missing.
//
// Who: the owner (the web page) and Hachi's own agent, nobody else: an agent the owner connected never
// sees these tools (HACHI_ONLY_ACTIONS). 2026-11-25: the agent has the same control as the owner,
// except deleting: it reads, creates and changes cards, kinds and their definitions. A changed field keeps
// its previous value (who wrote it, when), so a wrong change is put back from the page; a deletion could
// not be, which is why it is the owner's alone.
//
// Only an Enterprise account has a Vault (the cloud's Enterprise switch, set by the operator: enterpriseNow() in the
// room, enterpriseOpen() in the Worker). For any other account the page shows nothing of it and every action answers
// NOT_FOUND, as for an action that does not exist.
//
// Unlike the rest of the cloud's stores this one keeps content the owner put there, readable (
// 2026-11-25: no sealing of our own, so no key of ours can lose the archive; the platform encrypts at rest).
//
// Files (part B): a file is a card of the reserved kind "file" in the same table, its fields set by the cloud (name,
// mime_type, size; a note anyone may write). Two things, fully apart (2026-11-26: the same file in two places
// confused): a card's attachment is a file with links (the cards it belongs to), seen in those cards alone; a file of
// Files (the library) has no links and stands at Files' top level or in one folder (its field `folder`: the id of a card
// of the reserved kind "folder", one level deep). A file is one or the other, never both.
// Its bytes are one object in the Vault's bucket (cloud room-vault-files.ts), never changed: a new version is a new file.
// Hachi's own agent pushes one (vault_push: text in the call, or a one-time upload address for curl) and pulls one
// (vault_pull: in the answer up to MAX_VAULT_INLINE_PULL_BYTES, else a one-time download address); the owner's page
// uploads and downloads through VAULT_FILES_PATH. Only the owner deletes one (vault_delete), and its bytes go with it.
import { array, base64, boolean, enumOf, id, integer, isoDateTime, jsonObject, jsonValue, literal, nullable, object, optional, string, text, type Infer } from "./schema.ts";
import { fileName } from "./uploads.ts";

/** A card's id: made by the cloud. */
export const VAULT_ID_PATTERN = /^vr_[A-Za-z0-9_-]{6,40}$/;
/** A kind and a field name: lower-case words joined by underscores, so a template's map can name them. */
export const VAULT_NAME_PATTERN = /^[a-z][a-z0-9_]{0,59}$/;
/**
 * The kind of the cards that say what another kind is: fields {kind, fields: [...names], types: [...VAULT_FIELD_TYPES],
 * label, icon, required: [...names]}. The first field is the kind's title; `types` (may be left out) goes with `fields`,
 * one for each. `required` (2026-11-26) names the fields a card is missing while it lacks them: left out, every field is
 * (as before it); the owner's page writes it, so that a table full of columns is not a table full of "Missing".
 * `labels` (2026-11-26) goes with `fields` as `types` does: each field's name as people read it ("" or left out: made
 * from the field's own name). Renaming a column changes its label alone: the field's name, which every card and every
 * template's map uses, stays.
 */
export const VAULT_DEFINITION_KIND = "definition";
/**
 * What a defined field holds (2026-11-26: every field was free text, so a rent could be "about 2400" and a yes or no
 * anything). A definition's `types` names one for each of its `fields`, in the same order; one left out is text. A kind
 * whose definition has no `types` takes any value in any field, as before.
 */
export const VAULT_FIELD_TYPES = ["text", "number", "money", "date", "checkbox", "phone", "email", "url"] as const;
export type VaultFieldType = (typeof VAULT_FIELD_TYPES)[number];
export const isVaultFieldType = (v: unknown): v is VaultFieldType => typeof v === "string" && (VAULT_FIELD_TYPES as readonly string[]).includes(v);
/** The kind of a file's card (part B): made only by the cloud, with these fields (the first three the cloud's alone; note anyone's). */
export const VAULT_FILE_KIND = "file";
/**
 * A card's notes (2026-11-26): free text (Markdown) that every card takes, whatever its kind's definition says, and
 * that is never missing. The page shows it under the card's fields, as a page's body, and not in its table.
 */
export const VAULT_NOTES_FIELD = "notes";
export const VAULT_FILE_FIELDS = ["name", "mime_type", "size", "note", "folder"] as const;
/**
 * The kind of a folder of Files (2026-11-26): a card with one field, `name` (text, 1 to MAX_VAULT_FOLDER_NAME characters
 * once trimmed, no two folders the same in any case), made and renamed with vault_put, deleted (the owner's alone, and
 * only once empty) with vault_delete. One level deep: a folder is in no folder. It has no links, no notes and no
 * definition, nothing links to it, and it is no table: the map of kinds leaves it out, and a search finds folders only
 * when asked for by their kind. A file is in one by its own field `folder` (the folder's id).
 */
export const VAULT_FOLDER_KIND = "folder";
export const MAX_VAULT_FOLDER_NAME = 60;
/** vault_search's `folder` for Files' top level: the files in no folder (and with no card). */
export const VAULT_NO_FOLDER = "";
/** The icons a kind may show (Lucide's names): the page draws these and no others; a kind without one gets the first. */
export const VAULT_ICONS = ["archive", "user", "users", "home", "building", "file-text", "paperclip", "briefcase", "calendar", "key", "heart", "credit-card", "star", "car", "phone", "mail", "map-pin", "wrench", "shield", "tag", "receipt", "landmark", "stethoscope", "graduation-cap", "plane", "package", "book", "camera", "leaf", "dog"] as const;
export type VaultIcon = (typeof VAULT_ICONS)[number];
export const isVaultIcon = (v: unknown): v is VaultIcon => typeof v === "string" && (VAULT_ICONS as readonly string[]).includes(v);
export const MAX_VAULT_LABEL = 60;
/** Who wrote a field last. */
export const VAULT_WRITERS = ["owner", "agent"] as const;
export type VaultWriter = (typeof VAULT_WRITERS)[number];

export const MAX_VAULT_FIELDS = 100;
export const MAX_VAULT_TEXT = 4000;
export const MAX_VAULT_LIST = 100;
export const MAX_VAULT_LINKS = 50;
/** A card's fields as JSON, at most. */
export const MAX_VAULT_CARD_BYTES = 64 * 1024;
export const MAX_VAULT_CARDS = 50_000;
export const VAULT_SEARCH_DEFAULT_LIMIT = 10;
export const VAULT_SEARCH_MAX_LIMIT = 50;
export const MAX_VAULT_QUERY = 200;
/** The words of a query that count (each must be in the card). */
export const MAX_VAULT_QUERY_WORDS = 8;
/** Cards that link to a card, listed with it. */
export const MAX_VAULT_LINKED_FROM = 50;

/** The biggest file the Vault keeps. */
export const MAX_VAULT_FILE_BYTES = 25 * 1024 * 1024;
/** vault_push's text in the call itself, at most (UTF-8 bytes): more goes through the upload address. */
export const MAX_VAULT_TEXT_PUSH_BYTES = 256 * 1024;
/** vault_pull hands a file this big or smaller in its answer; a bigger one gets a download address. */
export const MAX_VAULT_INLINE_PULL_BYTES = 4 * 1024 * 1024;
/** How long a one-time upload or download address lasts. */
export const VAULT_TRANSFER_TTL_MS = 5 * 60_000;
/** One-time addresses an account may have open at once (made and not used yet). */
export const MAX_VAULT_OPEN_TRANSFERS = 20;
/**
 * vault_import (#402): many cards in one file of JSON Lines, one vault_put's parameters a line, sent to a one-time upload
 * address. A user's table of 378 rows took one model step a card; the rows now move as a file and the model writes only
 * the script that maps them. At most this many bytes and lines in one file.
 */
export const MAX_VAULT_IMPORT_BYTES = 8 * 1024 * 1024;
export const MAX_VAULT_IMPORT_ROWS = 5000;
/** The bad lines an import's refusal lists, at most (then "and N more"). */
export const MAX_VAULT_IMPORT_PROBLEMS = 10;
/**
 * The one-time addresses: `${VAULT_TRANSFER_PATH}/<account id>/<token>`, PUT (upload) or GET (download), each for one
 * declared file and once. The token is the only credential; the cloud keeps its hash alone.
 */
export const VAULT_TRANSFER_PATH = "/vault/transfer";
export const VAULT_TRANSFER_TOKEN_PATTERN = /^[A-Za-z0-9_-]{43}$/;
/**
 * The owner's page (session, Enterprise): POST VAULT_FILES_PATH uploads one file (its bytes the body, Content-Length
 * and Content-Type set, its name in VAULT_FILE_NAME_HEADER (URI-encoded), the cards it links to in `?links=id,id` or
 * the folder of Files it goes into in `?folder=id`, never both; neither: Files' top level),
 * GET VAULT_FILES_PATH/<id> downloads one (`?download=1`: as an attachment, whatever its type).
 */
export const VAULT_FILES_PATH = "/api/vault/files";
export const VAULT_FILE_NAME_HEADER = "x-vault-file-name";

export const vaultID = string({ min: 9, max: 43, pattern: VAULT_ID_PATTERN });
export const vaultName = string({ min: 1, max: 60, pattern: VAULT_NAME_PATTERN });

/** A field's value: text, a number, yes or no, or a short list of texts. */
export type VaultValue = string | number | boolean | string[];
export type VaultFields = Record<string, VaultValue>;

/**
 * What a caller's fields are, checked beyond JSON: each name a vaultName, each value a VaultValue (null in a write
 * removes the field). An error message, or null.
 */
export function vaultFieldsProblem(fields: Record<string, unknown>, o: { allowNull: boolean }): string | null {
  const names = Object.keys(fields);
  if (names.length > MAX_VAULT_FIELDS) return `At most ${MAX_VAULT_FIELDS} fields.`;
  for (const name of names) {
    if (!VAULT_NAME_PATTERN.test(name)) return `Field names are lower-case words joined by underscores (like monthly_rent): "${name.slice(0, 60)}" is not.`;
    const v = fields[name];
    if (v === null) {
      if (!o.allowNull) return `Field ${name} is null.`;
      continue;
    }
    if (typeof v === "string") {
      if (v.length > MAX_VAULT_TEXT) return `Field ${name} is longer than ${MAX_VAULT_TEXT} characters.`;
    } else if (typeof v === "number") {
      if (!Number.isFinite(v)) return `Field ${name} is not a finite number.`;
    } else if (Array.isArray(v)) {
      if (v.length > MAX_VAULT_LIST) return `Field ${name} has more than ${MAX_VAULT_LIST} items.`;
      for (const item of v) if (typeof item !== "string" || item.length > MAX_VAULT_TEXT) return `Field ${name} is a list: its items must be texts of at most ${MAX_VAULT_TEXT} characters.`;
    } else if (typeof v !== "boolean") return `Field ${name} must be text, a number, true or false, or a list of texts.`;
  }
  return null;
}

/** Whether a text is a day as a date field keeps it: YYYY-MM-DD, and a day the calendar has. */
export function isVaultDate(v: string): boolean {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(v);
  if (!m) return false;
  const [y, mo, d] = [Number(m[1]), Number(m[2]), Number(m[3])];
  const leap = y % 4 === 0 && (y % 100 !== 0 || y % 400 === 0);
  return mo >= 1 && mo <= 12 && d >= 1 && d <= [31, leap ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][mo - 1]!;
}

/**
 * What is wrong with a value for a field of this type, or null: the message says what to send instead (an agent reads
 * it). null (taking the field out) is never wrong here. Money is a plain number: the Vault keeps no currency.
 */
export function vaultTypedValueProblem(name: string, type: VaultFieldType, value: unknown): string | null {
  if (value === null) return null;
  const text = typeof value === "string";
  if (type === "checkbox") return typeof value === "boolean" ? null : `Field ${name} is a checkbox: send true or false.`;
  if (type === "number") return typeof value === "number" && Number.isFinite(value) ? null : `Field ${name} is a number: send a number (like 3 or 2.5), not text.`;
  if (type === "money") return typeof value === "number" && Number.isFinite(value) ? null : `Field ${name} is money: send a plain number (like 2400 or 2400.5), with no currency sign and not as text.`;
  if (type === "date") return text && isVaultDate(value) ? null : `Field ${name} is a date: send text like 2026-11-30 (YYYY-MM-DD, a real day).`;
  if (type === "email") return text && /^[^\s@]+@[^\s@]+$/.test(value) ? null : `Field ${name} is an email address: send text like name@example.com.`;
  if (type === "url") return text && /^https?:\/\/\S+$/.test(value) ? null : `Field ${name} is a link: send text starting with http:// or https://.`;
  if (type === "phone") return text ? null : `Field ${name} is a phone number: send it as text (like "604-555-0100").`;
  return text ? null : `Field ${name} is text: send text.`;
}

const fields = jsonObject({ maxDepth: 2, maxKeys: MAX_VAULT_FIELDS * (MAX_VAULT_LIST + 1) });
const names = array(vaultName, { max: MAX_VAULT_FIELDS });
const title = text({ min: 1, max: 200 });

/** A card another links to, as a list shows it: enough to name it and open it. */
const linkedTitle = object({ id: vaultID, kind: vaultName, title });
/** One line of a search: enough to choose a card. */
export const vaultHit = object({ id: vaultID, kind: vaultName, title, missing: integer({ min: 0, max: MAX_VAULT_FIELDS }) });
/**
 * One row of a kind's table (vault_search with `withFields`, added 2026-11-25 for the owner's page, part C): a search's
 * line with the card's fields, the cards it links to (each named; one deleted since is left out) and when it was last
 * written, so a page of rows is one call, not one vault_get per row. `linkedFrom` (2026-11-26, for the table's "Linked
 * to" column, which shows both directions): the cards that link to this one, newest written first, files left out (a
 * card's files are shown in the card, not in that column). Optional: an older cloud's rows have none.
 */
export const vaultChangedBy = object({ id: id(64), name: nullable(string({ max: 200 })), agent: optional(boolean()) });
export type VaultChangedBy = Infer<typeof vaultChangedBy>;
export const vaultRow = object({
  id: vaultID,
  kind: vaultName,
  title,
  missing: integer({ min: 0, max: MAX_VAULT_FIELDS }),
  fields,
  links: array(linkedTitle, { max: MAX_VAULT_LINKS }),
  linkedFrom: optional(array(linkedTitle, { max: MAX_VAULT_LINKED_FROM })),
  updatedAt: isoDateTime(),
  /**
   * HAC-109 step 5: the person who changed the card last (`agent`: Hachi's agent wrote it, in a request of theirs). Only
   * in rows asked with `withWho` (an older page parses a row strictly and never asks), and only on a card written since
   * HAC-109 step 5 by someone the room could name.
   */
  changedBy: optional(vaultChangedBy),
});
export type VaultHit = Infer<typeof vaultHit>;
export type VaultRow = Infer<typeof vaultRow>;

/** A kind of card in this vault: how many there are, and its fields when a definition says them (with `types`, each field's type: one for each of `fields`). */
export const vaultKind = object({ kind: vaultName, count: integer({ min: 0, max: MAX_VAULT_CARDS }), fields: optional(names), types: optional(array(enumOf(VAULT_FIELD_TYPES), { max: MAX_VAULT_FIELDS })), required: optional(names), labels: optional(array(text({ max: MAX_VAULT_LABEL }), { max: MAX_VAULT_FIELDS })), label: optional(text({ min: 1, max: MAX_VAULT_LABEL })), icon: optional(enumOf(VAULT_ICONS)) });
export type VaultKind = Infer<typeof vaultKind>;

/** A card as read: its fields, the defined fields it lacks, and (for the card asked for) the cards it links to, in full. */
const linkedCard = object({ id: vaultID, kind: vaultName, fields, missing: names });
export const vaultCard = object({
  id: vaultID,
  kind: vaultName,
  fields,
  missing: names,
  links: array(linkedCard, { max: MAX_VAULT_LINKS }),
  linkedFrom: array(linkedTitle, { max: MAX_VAULT_LINKED_FROM }),
  updatedAt: isoDateTime(),
  /** For the owner's page only: who wrote each field last, and each changed field's value before that. */
  by: optional(jsonObject({ maxDepth: 1, maxKeys: MAX_VAULT_FIELDS })),
  previous: optional(jsonObject({ maxDepth: 3, maxKeys: MAX_VAULT_FIELDS * (MAX_VAULT_LIST + 4) })),
});
export type VaultCard = Infer<typeof vaultCard>;

/** vault_search's `folder`: a folder card's id, or VAULT_NO_FOLDER ("") for Files' top level. */
export const vaultFolderRef = string({ min: 0, max: 43, pattern: /^(?:vr_[A-Za-z0-9_-]{6,40})?$/ });

export const vaultSearchResult = object({
  /** With no query and no filter: the map of this vault. */
  kinds: optional(array(vaultKind, { max: 1000 })),
  results: optional(array(vaultHit, { max: VAULT_SEARCH_MAX_LIMIT })),
  /** With `withFields`: the results as rows (vaultRow), in place of `results`. */
  rows: optional(array(vaultRow, { max: VAULT_SEARCH_MAX_LIMIT })),
  more: optional(boolean()),
  /**
   * With kind "folder" (2026-11-26): how many files of Files each folder listed here has, and (folder "") how many stand
   * at the top level. A card's attachments (files with links) are in none of them.
   */
  filesIn: optional(array(object({ folder: vaultFolderRef, count: integer({ min: 0, max: MAX_VAULT_CARDS }) }), { max: VAULT_SEARCH_MAX_LIMIT + 1 })),
});

const was = jsonValue({ maxDepth: 2, maxKeys: MAX_VAULT_LIST + 2 });
export const vaultPutResult = object({
  id: vaultID,
  created: boolean(),
  /** The fields this call wrote or removed. */
  saved: names,
  /** The fields that had another value: what it was and who had written it (kept with the card: the owner can put it back). */
  replaced: array(object({ field: vaultName, was, by: enumOf(VAULT_WRITERS) }), { max: MAX_VAULT_FIELDS }),
  missing: names,
});
export type VaultPutResult = Infer<typeof vaultPutResult>;

export const vaultDeleteResult = object({ id: vaultID, deleted: boolean(), unlinked: integer({ min: 0, max: MAX_VAULT_CARDS }) });

export const vaultSearchParams = {
  query: optional(text({ min: 1, max: MAX_VAULT_QUERY })),
  kind: optional(vaultName),
  linkedTo: optional(vaultID),
  limit: optional(integer({ min: 1, max: VAULT_SEARCH_MAX_LIMIT })),
  /** Part C (2026-11-25): skip this many results first (the next page: `more` said there are more). */
  offset: optional(integer({ min: 0, max: MAX_VAULT_CARDS })),
  /** Part C (2026-11-25): the results as `rows` (vaultRow: with their fields, links and updatedAt) instead of `results`. */
  withFields: optional(boolean()),
  /** HAC-109 step 5, with withFields: each row says who changed its card last (`changedBy`), where the room kept that. */
  withWho: optional(boolean()),
  /**
   * With kind "file" (2026-11-26): the files of Files in this folder (a folder card's id), or at the top level (""), a
   * card's attachments left out, so a folder's pages hold its files alone.
   */
  folder: optional(vaultFolderRef),
};
export const vaultPutParams = {
  id: optional(vaultID),
  kind: optional(vaultName),
  fields: optional(nullable(fields)),
  links: optional(array(vaultID, { max: MAX_VAULT_LINKS })),
};

/**
 * vault_push: a text file in the call (text), or a file of any type through a one-time upload address (mimeType, size).
 * It goes with cards (links) or into a folder of Files (folder: a folder card's id), not both; neither: Files' top level.
 */
export const vaultPushParams = {
  fileName: string({ min: 1, max: 1024 }),
  text: optional(text({ max: MAX_VAULT_TEXT_PUSH_BYTES })),
  mimeType: optional(string({ min: 1, max: 255 })),
  size: optional(integer({ min: 1, max: MAX_VAULT_FILE_BYTES })),
  links: optional(array(vaultID, { max: MAX_VAULT_LINKS })),
  folder: optional(vaultID),
};
/** vault_push's answer: the file's card ({id, name, size}, text), or where to send its bytes (uploadUrl ...). */
export const vaultPushResult = object({
  id: optional(vaultID),
  name: optional(fileName),
  size: optional(integer({ min: 1, max: MAX_VAULT_FILE_BYTES })),
  uploadUrl: optional(string({ min: 1, max: 2048 })),
  expiresAt: optional(isoDateTime()),
  method: optional(literal("PUT")),
  next: optional(text({ max: 1000 })),
});
/** vault_import (#402): the file's exact size; the answer is where to send it (vault_push's address answer). */
export const vaultImportParams = { size: integer({ min: 1, max: MAX_VAULT_IMPORT_BYTES }) };
export const vaultImportResult = object({ uploadUrl: string({ min: 1, max: 2048 }), expiresAt: isoDateTime(), method: literal("PUT"), next: text({ max: 1000 }) });
/**
 * What an import's upload answers once every line passed the check: `checked` (the owner now sees the turn's Library
 * card; the cards are written after their yes) or, in a turn they said yes to already, `saved` with how many were
 * created and changed. `kinds`: the lines by kind.
 */
export const vaultImportStored = object({
  checked: optional(integer({ min: 0, max: MAX_VAULT_IMPORT_ROWS })),
  saved: optional(integer({ min: 0, max: MAX_VAULT_IMPORT_ROWS })),
  created: optional(integer({ min: 0, max: MAX_VAULT_IMPORT_ROWS })),
  changed: optional(integer({ min: 0, max: MAX_VAULT_IMPORT_ROWS })),
  kinds: jsonObject({ maxDepth: 1, maxKeys: MAX_VAULT_IMPORT_ROWS }),
  next: optional(text({ max: 1000 })),
});
export type VaultImportStored = Infer<typeof vaultImportStored>;
/** What a one-time upload answers once the file's card is written. */
export const vaultFileStored = object({ id: vaultID, name: fileName, size: integer({ min: 1, max: MAX_VAULT_FILE_BYTES }) });
export type VaultFileStored = Infer<typeof vaultFileStored>;
/** vault_pull's answer: the file in it (data, base64) up to MAX_VAULT_INLINE_PULL_BYTES, else a one-time downloadUrl. */
export const vaultPullResult = object({
  id: vaultID,
  name: fileName,
  mimeType: string({ min: 1, max: 255 }),
  size: integer({ min: 1, max: MAX_VAULT_FILE_BYTES }),
  data: optional(base64({ max: Math.ceil(MAX_VAULT_INLINE_PULL_BYTES / 3) * 4 })),
  downloadUrl: optional(string({ min: 1, max: 2048 })),
  expiresAt: optional(isoDateTime()),
  next: optional(text({ max: 1000 })),
});
