// Task #267 (2026-11-30): the owner's own skills. Beside Hachi's skills (skills.ts, the catalogue we write), each
// owner can add skills of their own: a SKILL.md (the open Agent Skills format) and its other text files, with the same
// limits and front-matter rules as Hachi's (agent/build-runner.ts buildSkills, the guard's skill-install). The cloud
// keeps them in the owner's room; at each run the agent Worker installs them on the owner's computer next to Hachi's and
// lists them to the model in the same way. Their ids are "u-" and a short form of the skill's name: a catalogue id never
// starts with "u-" (protocol/test/custom-skills.test.ts), so the two never meet, now or later.
// It imports only ./schema.ts, ./pup-ref.ts and its words (./i18n/skills.ts); skills.ts imports it (its views name the
// owner's skills).
// Task #307 (2026-12-02): skills of one pup alone, and edits a pup (or Hachi Main) proposes and the owner approves.
// - A pup's own skills (the template's, installed when the pup is made from it, and what the owner adds on the pup's
//   Skills tab): ids "p-<tag>-<slug>" (pupSkillIDOf), <tag> 4 characters the room gives each pup that has skills (one no
//   other live pup has), so two pups' skills, the owner's own (u-) and the catalogue's never share an id, on the cloud or
//   on the shared computer (the guard's skill-install id rule, 16 characters at most, holds for all of them). Only that
//   pup's runs list them; deleting the pup deletes them.
// - An edit (propose_skill_edit) is exact text replacements in the skill's files (applySkillEdit, checkSkillEdit): each
//   `from` is found exactly once and replaced with `to`; an empty `from` makes a new file. The result must still be the
//   same skill (checkSkillUpload's rules and the same id). The owner approves it on a card; the version it replaces is kept
//   (one previous version: revert_skill, revert_pup_skill), with who made each version and when (skillAuthorView).
import { array, boolean, enumOf, integer, isoDateTime, object, optional, string, text, type Infer } from "./schema.ts";
import { pupID, pupRef } from "./pup-ref.ts";
import { m } from "./i18n/skills.ts";

/** Every custom skill's id starts with this; no id of the catalogue ever does. */
export const CUSTOM_SKILL_PREFIX = "u-";
/** The most skills of their own one owner can have. */
export const CUSTOM_SKILLS_MAX = 20;
/** UTF-8 bytes per file (the same as agent/build-runner.ts SKILL_FILE_MAX). */
export const SKILL_FILE_MAX = 64 * 1024;
/** UTF-8 bytes per skill, all its files (build-runner SKILL_MAX). */
export const SKILL_MAX = 256 * 1024;
/** Files per skill (build-runner SKILL_FILES_MAX). */
export const SKILL_FILES_MAX = 64;
/** Characters of a file's path inside its skill. */
export const SKILL_PATH_MAX = 200;
/** Characters of a skill's name as shown (front matter metadata.title, else name). */
export const SKILL_NAME_MAX = 64;
/** Characters of a skill's sentence (front matter description; the Agent Skills format's own maximum). */
export const SKILL_SENTENCE_MAX = 1024;
/** A path inside a skill: plain segments, no dot files, no "..": build-runner's and skill-install's rule. */
export const SKILL_PATH_RE = /^[A-Za-z0-9_][A-Za-z0-9._-]*(?:\/[A-Za-z0-9_][A-Za-z0-9._-]*)*$/;
/**
 * A custom skill's id: "u-" and 1 to 14 of [a-z0-9-], not ending in "-". It fits skill-install's id rule
 * (^[a-z0-9]([a-z0-9-]{0,14}[a-z0-9])?$), skillIDShape, and a card question's id (qst_sk_<id>_<16>).
 */
export const CUSTOM_SKILL_ID_RE = /^u-[a-z0-9](?:[a-z0-9-]{0,12}[a-z0-9])?$/;

export const isCustomSkillID = (v: unknown): v is string => typeof v === "string" && CUSTOM_SKILL_ID_RE.test(v);
/** A custom skill's id in params and answers (its format is fixed for ever). */
export const customSkillID = string({ min: 3, max: 16, pattern: CUSTOM_SKILL_ID_RE, format: "custom-skill-id" });
/** A string with skillIDShape's shape: a message's stored skill, the ids a run is told (a catalogue id or a custom one). */
export const isSkillIDShape = (v: unknown): v is string => typeof v === "string" && /^[a-z0-9-]{1,16}$/.test(v);

// ---- Task #307: a pup's own skills' ids ----

/** Every pup's own skill's id starts with this; no catalogue id ever does (protocol/test/custom-skills.test.ts, agent/build-runner.ts). */
export const PUP_SKILL_PREFIX = "p-";
/** The most skills of its own one pup can have (the template's count among them). */
export const PUP_SKILLS_MAX = 10;
/** A pup's tag in its skills' ids: 4 of [a-z0-9]. */
export const PUP_SKILL_TAG_RE = /^[a-z0-9]{4}$/;
/**
 * A pup's own skill's id: "p-", the pup's tag, "-", and a slug of 1 to 9 of [a-z0-9-] (not starting or ending in "-"): 8
 * to 16 characters. It fits skill-install's id rule (^[a-z0-9]([a-z0-9-]{0,14}[a-z0-9])?$), skillIDShape, send_hachi_chat's
 * `skill`, and the runner's skillRead, so the computer, the chat and the steps take it as they take a u- id.
 */
export const PUP_SKILL_ID_RE = /^p-[a-z0-9]{4}-[a-z0-9](?:[a-z0-9-]{0,7}[a-z0-9])?$/;
export const isPupSkillID = (v: unknown): v is string => typeof v === "string" && PUP_SKILL_ID_RE.test(v);
/** A pup's own skill's id in params and answers (its format is fixed for ever). */
export const pupSkillID = string({ min: 8, max: 16, pattern: PUP_SKILL_ID_RE, format: "pup-skill-id" });
/** Task #307: a skill a pup or Hachi Main may propose an edit to: one of the owner's own (u-) or a pup's own (p-); never the catalogue's. */
export const EDITABLE_SKILL_ID_RE = /^(?:u-[a-z0-9](?:[a-z0-9-]{0,12}[a-z0-9])?|p-[a-z0-9]{4}-[a-z0-9](?:[a-z0-9-]{0,7}[a-z0-9])?)$/;
export const isEditableSkillID = (v: unknown): v is string => typeof v === "string" && EDITABLE_SKILL_ID_RE.test(v);
export const editableSkillID = string({ min: 3, max: 16, pattern: EDITABLE_SKILL_ID_RE, format: "editable-skill-id" });

/** FNV-1a (32 bits) over the UTF-8 bytes: a short, fixed id for a name that has no Latin letters or digits. */
function fnv1a32(s: string): number {
  let h = 0x811c9dc5;
  for (const b of new TextEncoder().encode(s)) h = Math.imul(h ^ b, 0x01000193) >>> 0;
  return h >>> 0;
}

/**
 * The id a name gives: "u-" and its slug. The slug is the name in NFKD with its marks taken off, in lower case, each run of
 * other characters made one "-", and "-" taken off both ends. A slug of at most 14 characters is the id as it is. A longer
 * one (Task #267, review) is cut to its first 9 characters ("-" taken off the end), then "-" and 4 base-36 characters of
 * the whole slug's FNV-1a: so "remax-listing-form" and "remax-listing-photos" get two ids, not one. A name with nothing
 * left (all Chinese, for example) gives "x" and the name's FNV-1a in base 36. The same name (or two names with the same
 * slug, as "RE/MAX form" and "re-max form") always gives the same id, so a new upload of the same skill replaces it.
 */
export function customSkillIDOf(name: string): string {
  const slug = slugOf(name);
  if (!slug) return `${CUSTOM_SKILL_PREFIX}x${fnv1a32(name).toString(36)}`;
  if (slug.length <= 14) return CUSTOM_SKILL_PREFIX + slug;
  const hash = (fnv1a32(slug) % 36 ** 4).toString(36).padStart(4, "0");
  return `${CUSTOM_SKILL_PREFIX}${slug.slice(0, 9).replace(/-+$/, "")}-${hash}`;
}

/** The slug customSkillIDOf and pupSkillIDOf start from: NFKD, marks off, lower case, each other run one "-", none at the ends. */
const slugOf = (name: string) =>
  name
    .normalize("NFKD")
    .replace(/\p{M}/gu, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");

/**
 * Task #307: the room's candidate tags for a pup's skills, n = 0, 1, 2 ...: 4 base-36 characters of FNV-1a over
 * "<pup>#<n>". The room takes the first one no other live pup's skills have (RoomSkills), and keeps it with that pup's
 * skills, so a tag is never shared while both pups have skills.
 */
export function pupSkillTagOf(pup: string, n: number): string {
  return (fnv1a32(`${pup}#${n}`) % 36 ** 4).toString(36).padStart(4, "0");
}

/**
 * Task #307: a pup's own skill's id: "p-<tag>-" and a slug of the name of at most 9 characters: the slug as it is when it
 * fits; else its first 4 characters ("-" taken off the end), "-" and 4 base-36 characters of the whole slug's FNV-1a; a
 * name with nothing left: "x" and its FNV-1a in base 36. The same name in the same pup always gives the same id (a new
 * upload of the same skill replaces it); the tag keeps one pup's apart from another's.
 */
export function pupSkillIDOf(tag: string, name: string): string {
  const slug = slugOf(name);
  const short = !slug ? `x${fnv1a32(name).toString(36)}` : slug.length <= 9 ? slug : `${slug.slice(0, 4).replace(/-+$/, "")}-${(fnv1a32(slug) % 36 ** 4).toString(36).padStart(4, "0")}`;
  return `${PUP_SKILL_PREFIX}${tag}-${short}`;
}
/** Task #307: a pup's own skill's tag (the 4 characters after "p-"), or null when it is not such an id. */
export const pupSkillTag = (id: string): string | null => (isPupSkillID(id) ? id.slice(2, 6) : null);

/** Task #307: whether files whose front matter gives `key` (checkSkillUpload's) are still the skill `id` (an edit never renames one). */
export function sameSkillID(id: string, key: string): boolean {
  if (isCustomSkillID(id)) return customSkillIDOf(key) === id;
  const tag = pupSkillTag(id);
  return tag !== null && pupSkillIDOf(tag, key) === id;
}

const unquote = (v: string) => {
  const q = /^(["'])([\s\S]*)\1$/.exec(v);
  if (!q) return v;
  return q[1] === "'" ? q[2]!.replace(/''/g, "'") : q[2]!;
};

/**
 * SKILL.md's front matter, read with build-runner's rules (frontMatter): `key: value` lines, one level under a key with
 * no value (metadata:, so `metadata.title`), quotes around a value taken off. It also takes a BOM, CRLF line ends, a block
 * value (`description: >` or `|` and its indented lines: folded into one line or kept as lines), and list items (`- x`,
 * as allowed-tools: may have: skipped, Hachi does not read them). null when there is no front matter or a line cannot be
 * read.
 */
export function skillFrontMatter(textIn: string): Record<string, string> | null {
  const t = textIn.replace(/^﻿/, "").replace(/\r\n?/g, "\n");
  const fm = /^---[ \t]*\n(?:([\s\S]*?)\n)?---[ \t]*(?:\n|$)/.exec(t);
  if (!fm) return null;
  const out: Record<string, string> = {};
  let parent = "";
  let block: { key: string; fold: boolean; lines: string[] } | null = null;
  const done = (b: { key: string; fold: boolean; lines: string[] }) => {
    const lines = b.lines.map((l) => l.trim());
    while (lines.length && !lines.at(-1)) lines.pop();
    const v = b.fold ? lines.filter(Boolean).join(" ") : lines.join("\n");
    if (v) out[b.key] = v;
  };
  for (const line of (fm[1] ?? "").split("\n")) {
    if (block) {
      if (!line.trim() || /^\s/.test(line)) {
        block.lines.push(line);
        continue;
      }
      done(block);
      block = null;
    }
    if (!line.trim() || line.trimStart().startsWith("#")) continue;
    if (/^\s*-(?:\s|$)/.test(line)) continue;
    const kv = /^(\s*)([A-Za-z0-9_-]+):\s*(.*)$/.exec(line);
    if (!kv) return null;
    const nested = !!kv[1];
    if (nested && !parent) continue;
    const key = nested ? `${parent}.${kv[2]}` : kv[2]!;
    const raw = kv[3]!.trim();
    if (/^[|>][+-]?$/.test(raw)) {
      block = { key, fold: raw[0] === ">", lines: [] };
      continue;
    }
    const value = unquote(raw).trim();
    if (nested) out[key] = value;
    else if (value) out[key] = value;
    else parent = key;
  }
  if (block) done(block);
  return out;
}

/** One file of a skill as the owner sends it: its path inside the skill and its text. */
export const skillUploadFile = object({ path: string({ min: 1, max: SKILL_PATH_MAX, pattern: SKILL_PATH_RE }), content: text({ max: SKILL_FILE_MAX }) });
export type SkillUploadFile = Infer<typeof skillUploadFile>;

/** What can be wrong with what the owner picked (checkSkillUpload); the words are skillUploadProblemText's. */
export const SKILL_UPLOAD_PROBLEMS = ["no-skill-md", "no-front-matter", "no-name", "no-description", "name-too-long", "description-too-long", "bad-path", "same-path", "not-text", "file-too-large", "too-large", "too-many-files", "empty"] as const;
export type SkillUploadProblem = (typeof SKILL_UPLOAD_PROBLEMS)[number];
/** `key` (task #307): the words the id is made of (front matter name, else the shown name): a pup's skill's id is pupSkillIDOf(tag, key). */
export type SkillUploadCheck = { ok: true; id: string; key: string; name: string; sentence: string; size: number } | { ok: false; problem: SkillUploadProblem; path?: string };

/** Not text: C0 controls other than \t \n \r, DEL and C1 (schema.ts text()'s rule), a lone surrogate. */
const NOT_TEXT_RE = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]|[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/;
const utf8Bytes = (s: string) => new TextEncoder().encode(s).length;
/** A front matter value as one line: every run of white space one space, trimmed. */
const oneLine = (s: string | undefined) => (s ?? "").replace(/\s+/g, " ").trim();

/**
 * The same rules as Hachi's skills (build-runner buildSkills and the guard's skill-install):
 * - 1 to SKILL_FILES_MAX files, each path once, each SKILL_PATH_RE and at most SKILL_PATH_MAX characters;
 * - no path is a folder of another ("a" and "a/b": bad-path);
 * - text only: no control character but \t \n \r, no lone surrogate (not-text);
 * - each file at most SKILL_FILE_MAX UTF-8 bytes, the whole skill at most SKILL_MAX;
 * - "SKILL.md" at the top, with front matter that has `description` and `metadata.title` or `name`.
 * name = metadata.title, else name; sentence = description (each made one line). id = customSkillIDOf(name, else
 * metadata.title): the front matter's name is the skill's folder in the format, so it names the skill for good.
 */
export function checkSkillUpload(files: readonly SkillUploadFile[]): SkillUploadCheck {
  if (!files.length) return { ok: false, problem: "empty" };
  if (files.length > SKILL_FILES_MAX) return { ok: false, problem: "too-many-files" };
  const paths = new Set<string>();
  let size = 0;
  for (const f of files) {
    const path = typeof f?.path === "string" ? f.path : "";
    if (!path || path.length > SKILL_PATH_MAX || !SKILL_PATH_RE.test(path)) return { ok: false, problem: "bad-path", path: path.slice(0, SKILL_PATH_MAX) };
    if (paths.has(path)) return { ok: false, problem: "same-path", path };
    paths.add(path);
    if (typeof f.content !== "string" || NOT_TEXT_RE.test(f.content)) return { ok: false, problem: "not-text", path };
    const bytes = utf8Bytes(f.content);
    if (bytes > SKILL_FILE_MAX) return { ok: false, problem: "file-too-large", path };
    size += bytes;
  }
  for (const path of paths) {
    const parts = path.split("/");
    for (let i = 1; i < parts.length; i++) if (paths.has(parts.slice(0, i).join("/"))) return { ok: false, problem: "bad-path", path };
  }
  if (size > SKILL_MAX) return { ok: false, problem: "too-large" };
  const md = files.find((f) => f.path === "SKILL.md");
  if (!md) return { ok: false, problem: "no-skill-md" };
  const fm = skillFrontMatter(md.content);
  if (!fm) return { ok: false, problem: "no-front-matter" };
  const name = oneLine(fm["metadata.title"]) || oneLine(fm.name);
  if (!name) return { ok: false, problem: "no-name" };
  const sentence = oneLine(fm.description);
  if (!sentence) return { ok: false, problem: "no-description" };
  if (name.length > SKILL_NAME_MAX) return { ok: false, problem: "name-too-long" };
  if (sentence.length > SKILL_SENTENCE_MAX) return { ok: false, problem: "description-too-long" };
  const key = oneLine(fm.name) || name;
  return { ok: true, id: customSkillIDOf(key), key, name, sentence, size };
}

/** A problem's words, in the page's language (protocol i18n). The cloud says them in English. */
export function skillUploadProblemText(problem: SkillUploadProblem, path?: string): string {
  const p = path || m.uploadSomeFile;
  switch (problem) {
    case "no-skill-md":
      return m.uploadNoSkillMd;
    case "no-front-matter":
      return m.uploadNoFrontMatter;
    case "no-name":
      return m.uploadNoName;
    case "no-description":
      return m.uploadNoDescription;
    case "name-too-long":
      return m.uploadNameTooLong;
    case "description-too-long":
      return m.uploadDescriptionTooLong;
    case "bad-path":
      return m.uploadBadPath(p);
    case "same-path":
      return m.uploadSamePath(p);
    case "not-text":
      return m.uploadNotText(p);
    case "file-too-large":
      return m.uploadFileTooLarge(p);
    case "too-large":
      return m.uploadTooLarge;
    case "too-many-files":
      return m.uploadTooManyFiles;
    case "empty":
      return m.uploadEmpty;
  }
}

const hex = (b: ArrayBuffer) => [...new Uint8Array(b)].map((x) => x.toString(16).padStart(2, "0")).join("");
const sha256Hex = async (s: string) => hex(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s)));

/**
 * The skill's one SHA-256, as build-runner skillSha and skill-install make it, with every file mode 0644: a line per
 * file, `644 <sha256 hex of its UTF-8 text> <path>\n`, sorted by path (code-unit order: byte order for these ASCII
 * paths), joined, then hashed. With crypto.subtle (in Workers, in browsers, in Bun).
 */
export async function skillSha256(files: readonly SkillUploadFile[]): Promise<string> {
  const sorted = [...files].sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
  const lines: string[] = [];
  for (const f of sorted) lines.push(`644 ${await sha256Hex(f.content)} ${f.path}\n`);
  return sha256Hex(lines.join(""));
}

// ---- the views (get_skills with `custom: true`, add_skill, delete_skill, restore_skill; get_skill_files) ----

/**
 * Task #307: who made a version of a skill: the owner (an upload, a revert), Hachi Main (an edit the owner approved), or
 * a pup (the same; `pup`: it as it is now, absent once it was deleted: the page says "a pup").
 */
export const SKILL_AUTHOR_KINDS = ["owner", "hachi", "pup"] as const;
export type SkillAuthorKind = (typeof SKILL_AUTHOR_KINDS)[number];
export const skillAuthorView = object({ kind: enumOf(SKILL_AUTHOR_KINDS), pup: optional(pupRef) });
export type SkillAuthorView = Infer<typeof skillAuthorView>;
/** Task #307: the one version kept before the skill's files were last replaced (revert brings it back): when it was made and by whom. */
export const skillPrevView = object({ at: isoDateTime(), by: skillAuthorView });
export type SkillPrevView = Infer<typeof skillPrevView>;

/**
 * One of the owner's own skills: its name and sentence (its front matter's), its switch, its files' count and size, when
 * added (task #307: when its files were last replaced). Task #307: `by` (who made this version; absent: the owner) and
 * `prev` (the version kept before it, when there is one) only in an answer to a client that asked (`versions: true`):
 * answers are parsed strictly, and a page from before must still read get_skills.
 */
export const customSkillView = object({
  id: customSkillID,
  name: string({ min: 1, max: SKILL_NAME_MAX }),
  sentence: string({ min: 1, max: SKILL_SENTENCE_MAX }),
  on: boolean(),
  files: integer({ min: 1, max: SKILL_FILES_MAX }),
  size: integer({ min: 0, max: SKILL_MAX }),
  at: isoDateTime(),
  by: optional(skillAuthorView),
  prev: optional(skillPrevView),
});
export type CustomSkillView = Infer<typeof customSkillView>;
/** get_skill_files: one custom skill's files, as they were added. */
export const customSkillFiles = object({ id: customSkillID, files: array(skillUploadFile, { min: 1, max: SKILL_FILES_MAX }) });
export type CustomSkillFiles = Infer<typeof customSkillFiles>;

// ---- Task #307: a pup's own skills (get_pup_skills, add_pup_skill, delete_pup_skill, revert_pup_skill, get_pup_skill_files) ----

/** One of a pup's own skills: as customSkillView, with no switch (a pup's own skill is always on for that pup). New actions only: `by` and `prev` always. */
export const pupSkillView = object({
  id: pupSkillID,
  name: string({ min: 1, max: SKILL_NAME_MAX }),
  sentence: string({ min: 1, max: SKILL_SENTENCE_MAX }),
  files: integer({ min: 1, max: SKILL_FILES_MAX }),
  size: integer({ min: 0, max: SKILL_MAX }),
  at: isoDateTime(),
  by: optional(skillAuthorView),
  prev: optional(skillPrevView),
});
export type PupSkillView = Infer<typeof pupSkillView>;
/** A pup's own skills, in the order added. */
export const pupSkillsView = object({ pup: pupID, skills: array(pupSkillView, { max: PUP_SKILLS_MAX }) });
export type PupSkillsView = Infer<typeof pupSkillsView>;
/** get_pup_skill_files: one of a pup's own skills' files. */
export const pupSkillFiles = object({ id: pupSkillID, files: array(skillUploadFile, { min: 1, max: SKILL_FILES_MAX }) });
export type PupSkillFiles = Infer<typeof pupSkillFiles>;

// ---- Task #307: an edit a pup or Hachi Main proposes (propose_skill_edit), applied only on the owner's yes ----

/** Changes in one proposal. */
export const SKILL_EDIT_CHANGES_MAX = 8;
/**
 * Characters of all of a proposal's `from` and `to` together: the whole proposal goes on the turn's story (sealed, at most
 * 256 KiB with its events) for the owner's card, so it stays small; a bigger rewrite is proposed in parts, one card each.
 */
export const SKILL_EDIT_TEXT_MAX = 6000;
/** Characters of the agent's one-line reason, shown on the card. */
export const SKILL_EDIT_WHY_MAX = 300;
/**
 * One change: in the file at `path` (inside the skill, as SKILL.md or a/b.md), the text `from`, found exactly once, is
 * replaced with `to` (`to` may be empty: the text is taken out). An empty `from` makes a new file `path` whose text is `to`.
 */
export const skillEditChange = object({ path: string({ min: 1, max: SKILL_PATH_MAX, pattern: SKILL_PATH_RE }), from: text({ max: SKILL_EDIT_TEXT_MAX }), to: text({ max: SKILL_EDIT_TEXT_MAX }) });
export type SkillEditChange = Infer<typeof skillEditChange>;
export const skillEditWhy = text({ min: 1, max: SKILL_EDIT_WHY_MAX });

/** What can be wrong with a proposed edit (beside checkSkillUpload's problems with the result); the words are skillEditProblemText's. */
export const SKILL_EDIT_PROBLEMS = ["edit-empty", "edit-too-long", "edit-no-file", "edit-not-found", "edit-not-unique", "edit-file-exists", "edit-no-change", "edit-renames"] as const;
export type SkillEditProblem = (typeof SKILL_EDIT_PROBLEMS)[number];
export type SkillEditCheck = { ok: true; files: SkillUploadFile[]; check: Extract<SkillUploadCheck, { ok: true }> } | { ok: false; problem: SkillEditProblem | SkillUploadProblem; path?: string };

/** How many times `part` (not empty) is in `whole`, not overlapping, counted up to 2 (once is all that matters). */
function occurrences(whole: string, part: string): number {
  let n = 0;
  for (let at = whole.indexOf(part); at >= 0 && n < 2; at = whole.indexOf(part, at + part.length)) n++;
  return n;
}

/**
 * Task #307: the skill's files after the changes, in order (a later change sees an earlier one's result). A change with a
 * `from` needs a file at its path with `from` in it exactly once; an empty `from` needs no file there yet and a `to`; a
 * change that changes nothing (from = to) is refused, as are none and more than SKILL_EDIT_TEXT_MAX characters in all.
 * Only the text: checkSkillEdit checks the result is still a good skill, the same one.
 */
export function applySkillEdit(files: readonly SkillUploadFile[], changes: readonly SkillEditChange[]): { ok: true; files: SkillUploadFile[] } | { ok: false; problem: SkillEditProblem; path?: string } {
  if (!changes.length || changes.length > SKILL_EDIT_CHANGES_MAX) return { ok: false, problem: "edit-empty" };
  if (changes.reduce((n, c) => n + c.from.length + c.to.length, 0) > SKILL_EDIT_TEXT_MAX) return { ok: false, problem: "edit-too-long" };
  const out = files.map((f) => ({ path: f.path, content: f.content }));
  for (const c of changes) {
    if (c.from === c.to) return { ok: false, problem: "edit-no-change", path: c.path };
    const at = out.findIndex((f) => f.path === c.path);
    if (!c.from) {
      if (at >= 0) return { ok: false, problem: "edit-file-exists", path: c.path };
      out.push({ path: c.path, content: c.to });
      continue;
    }
    if (at < 0) return { ok: false, problem: "edit-no-file", path: c.path };
    const n = occurrences(out[at]!.content, c.from);
    if (n === 0) return { ok: false, problem: "edit-not-found", path: c.path };
    if (n > 1) return { ok: false, problem: "edit-not-unique", path: c.path };
    const content = out[at]!.content;
    const i = content.indexOf(c.from);
    out[at] = { path: c.path, content: content.slice(0, i) + c.to + content.slice(i + c.from.length) };
  }
  return { ok: true, files: out };
}

/**
 * Task #307: a proposed edit of the skill `id` checked whole, as the room checks it when it is proposed and again when the
 * owner approves it: the changes apply (applySkillEdit), the result passes checkSkillUpload (limits, SKILL.md and its
 * front matter), and it is still the skill `id` (its front matter's name gives the same id: an edit never renames one).
 */
export function checkSkillEdit(id: string, files: readonly SkillUploadFile[], changes: readonly SkillEditChange[]): SkillEditCheck {
  const applied = applySkillEdit(files, changes);
  if (!applied.ok) return applied;
  const check = checkSkillUpload(applied.files);
  if (!check.ok) return check;
  if (!sameSkillID(id, check.key)) return { ok: false, problem: "edit-renames" };
  return { ok: true, files: applied.files, check };
}

/** Task #307: the approval card's plain question (what an app from before shows): `skill` is the skill's name, `files` its files that change (the cloud says it in English, as skills.ts skillQuestionText). */
export function skillEditQuestionText(skill: string, files: string): string {
  return m.editSkillQuestion(skill, files);
}

/** A proposed edit's problem in words (the agent's: the cloud says them in English). */
export function skillEditProblemText(problem: SkillEditProblem | SkillUploadProblem, path?: string): string {
  const p = path || m.uploadSomeFile;
  switch (problem) {
    case "edit-empty":
      return m.editEmpty(SKILL_EDIT_CHANGES_MAX);
    case "edit-too-long":
      return m.editTooLong(SKILL_EDIT_TEXT_MAX);
    case "edit-no-file":
      return m.editNoFile(p);
    case "edit-not-found":
      return m.editNotFound(p);
    case "edit-not-unique":
      return m.editNotUnique(p);
    case "edit-file-exists":
      return m.editFileExists(p);
    case "edit-no-change":
      return m.editNoChange(p);
    case "edit-renames":
      return m.editRenames;
    default:
      return skillUploadProblemText(problem, path);
  }
}
