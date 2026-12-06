// Task #210 (CASA / ASVS 5.2.1): which files Hachi takes, checked the same way everywhere a file comes in. One table:
// a file type's extensions, the MIME types it may be declared as, and what its first bytes look like. A file passes when
// its name ends in a listed extension, its declared type is one of that type's (or none: the extension's is taken), and,
// once its first bytes are there, they look like that type.
//
// Profiles (who uses which):
//   attachment  a file on a message, an email or Hachi's chat (POST /api/upload; an agent's upload_begin / upload_file)
//   library     a file in the Library's Files (the owner's upload, an agent's vault_push)
//   artifact    a file of an artifact: the attachment types, plus what a Page needs (HTML, CSS, JavaScript, SVG, fonts).
//               Pages are served sandboxed, so only the binary types' bytes are checked, not text.
//   feedback    a picture, a screen recording, or the feedback form's own diagnostics (JSON, plain text). Its names
//               are made by the browser ("recording", "image.png"): a name without one of its extensions goes by its
//               declared type.
//   picture     a person's own profile picture (task #365, web.ts PROFILE_PICTURE_TYPES): PNG, JPEG or WebP only, made by
//               the page (no name: its declared type picks the file type, as feedback's, and its first bytes must match).
import { m as W } from "./i18n/file-types.ts";

export type FileTypeProfile = "attachment" | "library" | "artifact" | "feedback" | "picture";
export type FileTypeRefusal = "extension" | "mime" | "content";
export type FileTypeCheck = { ok: true; mimeType: string } | { ok: false; reason: FileTypeRefusal };

/** How many first bytes a content check wants (or the whole file, when it is shorter). */
export const FILE_TYPE_HEAD_BYTES = 512;
/** The most of `head` a check reads. */
const READ_BYTES = 64 * 1024;

const at = (b: Uint8Array, i: number, ...v: number[]) => b.length >= i + v.length && v.every((x, k) => b[i + k] === x);
const ascii = (b: Uint8Array, i: number, s: string) => at(b, i, ...[...s].map((c) => c.charCodeAt(0)));

/** "%PDF-" at the start, or a little after it (some writers put bytes before it; readers look in the first 1024). */
const pdf = (b: Uint8Array) => {
  for (let i = 0; i <= Math.min(b.length - 5, 1024); i++) if (ascii(b, i, "%PDF-")) return true;
  return false;
};
const ftyp = (b: Uint8Array) => ascii(b, 4, "ftyp");
const HEIF_BRANDS = new Set(["heic", "heix", "heim", "heis", "hevc", "hevx", "mif1", "msf1"]);
const heif = (b: Uint8Array) => ftyp(b) && b.length >= 12 && HEIF_BRANDS.has(String.fromCharCode(...b.subarray(8, 12)));
/** ZIP: a local file header, or the end record alone (an empty archive). Office, iWork and plain ZIP files. */
const zip = (b: Uint8Array) => at(b, 0, 0x50, 0x4b, 0x03, 0x04) || at(b, 0, 0x50, 0x4b, 0x05, 0x06);
/** OLE2 compound file: old Office files and Outlook's .msg. */
const ole = (b: Uint8Array) => at(b, 0, 0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1);
const riff = (b: Uint8Array, form: string) => ascii(b, 0, "RIFF") && ascii(b, 8, form);
/** Old QuickTime files start with an atom other than ftyp. */
const quicktime = (b: Uint8Array) => ftyp(b) || ["moov", "mdat", "wide", "free", "skip", "pnot"].some((a) => ascii(b, 4, a));
const matroska = (b: Uint8Array) => at(b, 0, 0x1a, 0x45, 0xdf, 0xa3);
/** An ID3 tag, or an MPEG audio frame's sync (11 bits set). */
const mp3 = (b: Uint8Array) => ascii(b, 0, "ID3") || (b.length >= 2 && b[0] === 0xff && (b[1]! & 0xe0) === 0xe0);

/** A control character other than tab, newline, form feed, carriage return and escape. */
const control = (c: number) => c < 0x20 && c !== 9 && c !== 10 && c !== 12 && c !== 13 && c !== 27;

/**
 * Text: UTF-16 with its byte order mark; or no NUL byte and valid UTF-8 (a character cut at the end of `head` is fine);
 * or no NUL and no control character at all (a single-byte encoding: a CSV saved by Excel on Windows).
 */
export function looksLikeText(b: Uint8Array): boolean {
  if (at(b, 0, 0xff, 0xfe) || at(b, 0, 0xfe, 0xff)) return true;
  if (b.includes(0)) return false;
  try {
    new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(b, { stream: true });
    return true;
  } catch {
    return !b.some(control);
  }
}

type Sniff = (b: Uint8Array) => boolean;
/**
 * One file type. `mime`: the types it may be declared as and is kept as (the first when none is declared); `loose`: types
 * some systems declare it as, taken but kept as the first of `mime`; `bytes`: its signature, or "text".
 */
type FileType = { ext: string[]; mime: string[]; loose?: string[]; bytes?: Sniff | "text"; web?: true; feedback?: true; picture?: true };

const TEXT_LOOSE = ["text/plain"];
const ZIP_LOOSE = ["application/zip"];

const TYPES: readonly FileType[] = [
  { ext: ["pdf"], mime: ["application/pdf"], bytes: pdf },
  { ext: ["png"], mime: ["image/png"], bytes: (b) => at(b, 0, 0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a), feedback: true, picture: true },
  { ext: ["jpg", "jpeg"], mime: ["image/jpeg"], bytes: (b) => at(b, 0, 0xff, 0xd8, 0xff), feedback: true, picture: true },
  { ext: ["gif"], mime: ["image/gif"], bytes: (b) => ascii(b, 0, "GIF8"), feedback: true },
  { ext: ["webp"], mime: ["image/webp"], bytes: (b) => riff(b, "WEBP"), feedback: true, picture: true },
  { ext: ["heic", "heif"], mime: ["image/heic", "image/heif", "image/heic-sequence", "image/heif-sequence"], bytes: heif, feedback: true },
  { ext: ["tif", "tiff"], mime: ["image/tiff"], bytes: (b) => at(b, 0, 0x49, 0x49, 0x2a, 0x00) || at(b, 0, 0x4d, 0x4d, 0x00, 0x2a) },
  { ext: ["bmp"], mime: ["image/bmp"], bytes: (b) => ascii(b, 0, "BM") },
  { ext: ["docx"], mime: ["application/vnd.openxmlformats-officedocument.wordprocessingml.document"], loose: ZIP_LOOSE, bytes: zip },
  { ext: ["xlsx"], mime: ["application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"], loose: ZIP_LOOSE, bytes: zip },
  { ext: ["pptx"], mime: ["application/vnd.openxmlformats-officedocument.presentationml.presentation"], loose: ZIP_LOOSE, bytes: zip },
  { ext: ["pages"], mime: ["application/vnd.apple.pages", "application/x-iwork-pages-sffpages"], loose: ZIP_LOOSE, bytes: zip },
  { ext: ["numbers"], mime: ["application/vnd.apple.numbers", "application/x-iwork-numbers-sffnumbers"], loose: ZIP_LOOSE, bytes: zip },
  { ext: ["key"], mime: ["application/vnd.apple.keynote", "application/x-iwork-keynote-sffkey"], loose: ZIP_LOOSE, bytes: zip },
  { ext: ["zip"], mime: ["application/zip"], bytes: zip },
  { ext: ["doc"], mime: ["application/msword"], bytes: ole },
  { ext: ["xls"], mime: ["application/vnd.ms-excel"], bytes: ole },
  { ext: ["ppt"], mime: ["application/vnd.ms-powerpoint"], bytes: ole },
  { ext: ["msg"], mime: ["application/vnd.ms-outlook"], bytes: ole },
  { ext: ["rtf"], mime: ["application/rtf"], bytes: (b) => ascii(b, 0, "{\\rtf") },
  { ext: ["txt"], mime: ["text/plain"], bytes: "text", feedback: true },
  { ext: ["md", "markdown"], mime: ["text/markdown"], loose: TEXT_LOOSE, bytes: "text" },
  // Windows declares a .csv as Excel's.
  { ext: ["csv"], mime: ["text/csv"], loose: [...TEXT_LOOSE, "application/vnd.ms-excel"], bytes: "text" },
  { ext: ["tsv"], mime: ["text/tab-separated-values"], loose: TEXT_LOOSE, bytes: "text" },
  { ext: ["json"], mime: ["application/json"], loose: TEXT_LOOSE, bytes: "text", feedback: true },
  { ext: ["ics"], mime: ["text/calendar"], loose: TEXT_LOOSE, bytes: "text" },
  { ext: ["vcf"], mime: ["text/vcard"], loose: TEXT_LOOSE, bytes: "text" },
  { ext: ["eml"], mime: ["message/rfc822"], loose: TEXT_LOOSE, bytes: "text" },
  { ext: ["log"], mime: ["text/plain"], bytes: "text" },
  { ext: ["mp4"], mime: ["video/mp4", "audio/mp4", "application/mp4"], bytes: ftyp, feedback: true },
  { ext: ["m4a"], mime: ["audio/mp4"], bytes: ftyp },
  { ext: ["m4v"], mime: ["video/x-m4v", "video/mp4"], bytes: ftyp },
  { ext: ["mov"], mime: ["video/quicktime"], bytes: quicktime, feedback: true },
  { ext: ["webm"], mime: ["video/webm", "audio/webm"], bytes: matroska, feedback: true },
  { ext: ["mkv"], mime: ["video/x-matroska", "audio/x-matroska"], bytes: matroska },
  { ext: ["ogg", "oga", "ogv"], mime: ["audio/ogg", "video/ogg", "application/ogg"], bytes: (b) => ascii(b, 0, "OggS") },
  { ext: ["opus"], mime: ["audio/opus", "audio/ogg"], bytes: (b) => ascii(b, 0, "OggS") },
  { ext: ["mp3"], mime: ["audio/mpeg"], bytes: mp3 },
  { ext: ["wav"], mime: ["audio/wav"], bytes: (b) => riff(b, "WAVE") },
  // An artifact's Page (served in a sandbox): its own files. Text, so the bytes are not checked.
  { ext: ["html", "htm"], mime: ["text/html"], loose: TEXT_LOOSE, web: true },
  { ext: ["css"], mime: ["text/css"], loose: TEXT_LOOSE, web: true },
  { ext: ["js", "mjs", "cjs"], mime: ["text/javascript"], loose: TEXT_LOOSE, web: true },
  { ext: ["svg"], mime: ["image/svg+xml"], loose: TEXT_LOOSE, web: true },
  { ext: ["webmanifest"], mime: ["application/manifest+json"], loose: [...TEXT_LOOSE, "application/json"], web: true },
  { ext: ["map"], mime: ["application/json"], loose: TEXT_LOOSE, web: true },
  { ext: ["xml"], mime: ["application/xml", "text/xml"], loose: TEXT_LOOSE, web: true },
  { ext: ["yaml", "yml"], mime: ["application/yaml", "text/yaml"], loose: TEXT_LOOSE, web: true },
  { ext: ["ts", "tsx", "jsx", "py", "sh", "sql", "toml"], mime: ["text/plain"], web: true },
  { ext: ["woff"], mime: ["font/woff"], web: true },
  { ext: ["woff2"], mime: ["font/woff2"], web: true },
  { ext: ["ttf"], mime: ["font/ttf"], web: true },
  { ext: ["otf"], mime: ["font/otf"], web: true },
  { ext: ["ico"], mime: ["image/x-icon"], bytes: (b) => at(b, 0, 0x00, 0x00, 0x01, 0x00), web: true },
];

/** Other names systems give these types, as the table keeps them. */
const ALIASES: Readonly<Record<string, string>> = {
  "image/jpg": "image/jpeg",
  "image/pjpeg": "image/jpeg",
  "application/x-pdf": "application/pdf",
  "application/acrobat": "application/pdf",
  "image/x-ms-bmp": "image/bmp",
  "image/x-bmp": "image/bmp",
  "image/x-tiff": "image/tiff",
  "application/x-zip-compressed": "application/zip",
  "application/x-zip": "application/zip",
  "application/x-rtf": "application/rtf",
  "text/rtf": "application/rtf",
  "application/x-msg": "application/vnd.ms-outlook",
  "text/x-markdown": "text/markdown",
  "text/x-csv": "text/csv",
  "application/csv": "text/csv",
  "text/json": "application/json",
  "text/x-vcard": "text/vcard",
  "text/directory": "text/vcard",
  "text/x-log": "text/plain",
  "audio/x-m4a": "audio/mp4",
  "audio/m4a": "audio/mp4",
  "audio/mp3": "audio/mpeg",
  "audio/x-mp3": "audio/mpeg",
  "audio/x-mpeg": "audio/mpeg",
  "audio/mpeg3": "audio/mpeg",
  "audio/x-wav": "audio/wav",
  "audio/wave": "audio/wav",
  "audio/vnd.wave": "audio/wav",
  "video/matroska": "video/x-matroska",
  "audio/matroska": "audio/x-matroska",
  "application/javascript": "text/javascript",
  "application/x-javascript": "text/javascript",
  "application/font-woff": "font/woff",
  "application/x-font-ttf": "font/ttf",
  "font/sfnt": "font/ttf",
  "application/x-font-opentype": "font/otf",
  "image/vnd.microsoft.icon": "image/x-icon",
};

/** A declared type that says nothing: the extension's is taken. */
const NO_TYPE = new Set(["", "application/octet-stream", "binary/octet-stream", "application/unknown"]);

const inProfile = (t: FileType, profile: FileTypeProfile) => (profile === "feedback" ? !!t.feedback : profile === "picture" ? !!t.picture : profile === "artifact" ? true : !t.web);

const BY_EXT = new Map<string, FileType>();
for (const t of TYPES) for (const e of t.ext) BY_EXT.set(e, t);

/** A name's extension, lower case ("" when none). */
export function fileExtension(name: string): string {
  return /\.([a-z0-9]{1,16})$/i.exec(name.trim())?.[1]?.toLowerCase() ?? "";
}

function cleanDeclared(declared: string | undefined): string {
  const v = (declared ?? "").split(";")[0]!.trim().toLowerCase();
  return ALIASES[v] ?? v;
}

/**
 * Whether a file of this name and declared type may come in here (`head`: its first bytes, at least FILE_TYPE_HEAD_BYTES
 * or the whole file; without it only the name and type are checked). `mimeType`: the type to keep it as.
 */
export function checkFileType(profile: FileTypeProfile, name: string, declared: string | undefined, head?: Uint8Array): FileTypeCheck {
  const mime = cleanDeclared(declared);
  const byName = BY_EXT.get(fileExtension(name));
  let t = byName && inProfile(byName, profile) ? byName : undefined;
  // Feedback: a name the browser made up ("recording") says little; its declared type picks the file type, and the
  // first bytes must still match that type. Task #365: a profile picture has no name at all, the same way.
  if (!t && (profile === "feedback" || profile === "picture")) t = TYPES.find((x) => inProfile(x, profile) && x.mime.includes(mime));
  if (!t) return { ok: false, reason: "extension" };
  let mimeType: string;
  if (NO_TYPE.has(mime) || t.loose?.includes(mime)) mimeType = t.mime[0]!;
  else if (t.mime.includes(mime)) mimeType = mime;
  else return { ok: false, reason: "mime" };
  if (head && t.bytes) {
    const b = head.subarray(0, READ_BYTES);
    const fits = t.bytes === "text" ? profile === "artifact" || looksLikeText(b) : t.bytes(b);
    if (!fits) return { ok: false, reason: "content" };
  }
  return { ok: true, mimeType };
}

/** The extensions a profile takes, for a file picker's accept= (".pdf,.png,..."). */
export function fileTypeAccept(profile: FileTypeProfile): string {
  return TYPES.filter((t) => inProfile(t, profile))
    .flatMap((t) => t.ext.map((e) => `.${e}`))
    .join(",");
}

/** What the owner and agents are told when a file is refused (with the error code NOT_SUPPORTED; feedback: BAD_PARAMS). */
export function fileTypeRefusal(profile: FileTypeProfile, reason: FileTypeRefusal): string {
  return W[profile](W[reason]);
}
