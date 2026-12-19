// Vault (task #173), the Library people see: the workspace's files, kept in the cloud. One table in the workspace's room
// (cloud room-vault.ts), one row for each file and each folder. 2026-12-11: the Library keeps files and folders
// only. The structured records it kept before (cards of kinds people defined, their links, their bulk import) and the
// owner's yes on a card before an agent's write are gone: an agent's write runs at once, as a person's does.
//
// Who: the workspace's people (the web page) and Hachi's own agent, nobody else: an agent the owner connected never
// sees these tools (HACHI_ONLY_ACTIONS). The agent does what a person does, except deleting (vault_delete is humanOnly).
//
// Only an Enterprise account has a Vault (the cloud's Enterprise switch, set by the operator: enterpriseNow() in the
// room, enterpriseOpen() in the Worker). For any other account the page shows nothing of it and every action answers
// NOT_FOUND, as for an action that does not exist.
//
// Unlike the rest of the cloud's stores this one keeps content the owner put there, readable (
// 2026-11-25: no sealing of our own, so no key of ours can lose the archive; the platform encrypts at rest).
//
// A file: its name, type and size set by the cloud when its bytes are kept, a note anyone may write, and where it is:
// Files' top level, or one folder (one level deep: a folder is in no folder). Its bytes are one object in the Vault's
// bucket (cloud room-vault-files.ts), never changed: a new version is a new file. Hachi's own agent pushes one
// (vault_push: text in the call, or a one-time upload address for curl) and pulls one (vault_pull: in the answer up to
// MAX_VAULT_INLINE_PULL_BYTES, else a one-time download address); the page uploads and downloads through
// VAULT_FILES_PATH. Only a person deletes one (vault_delete), and its bytes go with it.
import { array, base64, boolean, discriminated, enumOf, id, integer, isoDateTime, literal, nullable, object, optional, string, text, type Infer } from "./schema.ts";
import { fileName } from "./uploads.ts";

/** A file's or a folder's id: made by the cloud. */
export const VAULT_ID_PATTERN = /^vr_[A-Za-z0-9_-]{6,40}$/;
export const VAULT_FILE_KIND = "file";
export const VAULT_FOLDER_KIND = "folder";
/** What the Library keeps: files, and the folders they are in. */
export const VAULT_KINDS = [VAULT_FILE_KIND, VAULT_FOLDER_KIND] as const;
export type VaultKind = (typeof VAULT_KINDS)[number];
export const isVaultKind = (v: unknown): v is VaultKind => typeof v === "string" && (VAULT_KINDS as readonly string[]).includes(v);
/** What vault_search and vault_put answer (NOT_ALLOWED) for any other kind, a record's kind of before included. */
export const VAULT_FILES_ONLY_MESSAGE = "The Library keeps files and folders only.";
/**
 * The fields of a file's row, as the cloud keeps them (name, mime_type and size the cloud's alone; note and folder
 * anyone's). A folder's row has one field, name.
 */
export const VAULT_FILE_FIELDS = ["name", "mime_type", "size", "note", "folder"] as const;
/** A folder's name: 1 to this many characters once trimmed, no two folders the same in any case. */
export const MAX_VAULT_FOLDER_NAME = 60;
/** vault_search's `folder` for Files' top level: the files in no folder. */
export const VAULT_NO_FOLDER = "";
/** Who wrote a file or a folder last: a person (the page) or Hachi's own agent. */
export const VAULT_WRITERS = ["owner", "agent"] as const;
export type VaultWriter = (typeof VAULT_WRITERS)[number];

/** A file's note, at most. */
export const MAX_VAULT_NOTE = 4000;
/** Files and folders a workspace's Library holds at most. */
export const MAX_VAULT_ITEMS = 50_000;
export const VAULT_SEARCH_DEFAULT_LIMIT = 10;
export const VAULT_SEARCH_MAX_LIMIT = 50;
export const MAX_VAULT_QUERY = 200;
/** The words of a query that count (each must be in the file or folder). */
export const MAX_VAULT_QUERY_WORDS = 8;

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
 * The one-time addresses: `${VAULT_TRANSFER_PATH}/<account id>/<token>`, PUT (upload) or GET (download), each for one
 * declared file and once. The token is the only credential; the cloud keeps its hash alone.
 */
export const VAULT_TRANSFER_PATH = "/vault/transfer";
export const VAULT_TRANSFER_TOKEN_PATTERN = /^[A-Za-z0-9_-]{43}$/;
/**
 * The page (session, Enterprise): POST VAULT_FILES_PATH uploads one file (its bytes the body, Content-Length and
 * Content-Type set, its name in VAULT_FILE_NAME_HEADER (URI-encoded), the folder it goes into in `?folder=id`; none:
 * Files' top level), GET VAULT_FILES_PATH/<id> downloads one (`?download=1`: as an attachment, whatever its type).
 */
export const VAULT_FILES_PATH = "/api/vault/files";
export const VAULT_FILE_NAME_HEADER = "x-vault-file-name";

export const vaultID = string({ min: 9, max: 43, pattern: VAULT_ID_PATTERN });
/** vault_search's `folder`: a folder's id, or VAULT_NO_FOLDER ("") for Files' top level. */
export const vaultFolderRef = string({ min: 0, max: 43, pattern: /^(?:vr_[A-Za-z0-9_-]{6,40})?$/ });
const folderName = string({ min: 1, max: MAX_VAULT_FOLDER_NAME });
const note = text({ max: MAX_VAULT_NOTE });

/**
 * HAC-109 step 5: the person who changed a file or a folder last (`agent`: Hachi's agent wrote it, in a request of
 * theirs). Only on one written since HAC-109 step 5 by someone the room could name.
 */
export const vaultChangedBy = object({ id: id(64), name: nullable(string({ max: 200 })), agent: optional(boolean()) });
export type VaultChangedBy = Infer<typeof vaultChangedBy>;

/** A file as the Library lists it. `folder`: the folder it is in (none: Files' top level). */
export const vaultFileItem = object({
  kind: literal(VAULT_FILE_KIND),
  id: vaultID,
  name: fileName,
  mimeType: string({ min: 1, max: 255 }),
  size: integer({ min: 1, max: MAX_VAULT_FILE_BYTES }),
  note: optional(note),
  folder: optional(vaultID),
  updatedAt: isoDateTime(),
  changedBy: optional(vaultChangedBy),
});
/** A folder as the Library lists it, with how many files are in it. */
export const vaultFolderItem = object({
  kind: literal(VAULT_FOLDER_KIND),
  id: vaultID,
  name: folderName,
  files: integer({ min: 0, max: MAX_VAULT_ITEMS }),
  updatedAt: isoDateTime(),
  changedBy: optional(vaultChangedBy),
});
export const vaultItem = discriminated("kind", { file: vaultFileItem, folder: vaultFolderItem });
export type VaultFileItem = Infer<typeof vaultFileItem>;
export type VaultFolderItem = Infer<typeof vaultFolderItem>;
export type VaultItem = Infer<typeof vaultItem>;

export const vaultSearchParams = {
  query: optional(text({ min: 1, max: MAX_VAULT_QUERY })),
  kind: optional(enumOf(VAULT_KINDS)),
  /** The files in this folder, or ("") at Files' top level. */
  folder: optional(vaultFolderRef),
  limit: optional(integer({ min: 1, max: VAULT_SEARCH_MAX_LIMIT })),
  /** Skip this many results first (the next page: `more` said there are more). */
  offset: optional(integer({ min: 0, max: MAX_VAULT_ITEMS })),
};
/** Newest written first. `topLevelFiles` (with kind "folder"): how many files are in no folder. */
export const vaultSearchResult = object({
  results: array(vaultItem, { max: VAULT_SEARCH_MAX_LIMIT }),
  more: boolean(),
  topLevelFiles: optional(integer({ min: 0, max: MAX_VAULT_ITEMS })),
});

/**
 * vault_put: a new folder ({kind: "folder", name}), a folder renamed ({id, name}), a file's note written ({id, note}:
 * null or "" takes it out) or the file moved ({id, folder}: null for Files' top level).
 */
export const vaultPutParams = {
  id: optional(vaultID),
  kind: optional(literal(VAULT_FOLDER_KIND)),
  name: optional(folderName),
  note: optional(nullable(note)),
  folder: optional(nullable(vaultID)),
};
/** The file or folder as it is after the call. */
export const vaultPutResult = object({ created: boolean(), item: vaultItem });
export type VaultPutResult = Infer<typeof vaultPutResult>;

export const vaultDeleteResult = object({ id: vaultID, deleted: boolean() });

/** vault_push: a text file in the call (text), or a file of any type through a one-time upload address (mimeType, size). */
export const vaultPushParams = {
  fileName: string({ min: 1, max: 1024 }),
  text: optional(text({ max: MAX_VAULT_TEXT_PUSH_BYTES })),
  mimeType: optional(string({ min: 1, max: 255 })),
  size: optional(integer({ min: 1, max: MAX_VAULT_FILE_BYTES })),
  /** The folder it goes into; none: Files' top level. */
  folder: optional(vaultID),
};
/** vault_push's answer: the file ({id, name, size}, text), or where to send its bytes (uploadUrl ...). */
export const vaultPushResult = object({
  id: optional(vaultID),
  name: optional(fileName),
  size: optional(integer({ min: 1, max: MAX_VAULT_FILE_BYTES })),
  uploadUrl: optional(string({ min: 1, max: 2048 })),
  expiresAt: optional(isoDateTime()),
  method: optional(literal("PUT")),
  next: optional(text({ max: 1000 })),
});
/** What a one-time upload answers once the file is kept. */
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
