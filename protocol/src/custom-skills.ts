// Task #267 (2026-11-30): the owner's own skills. Beside Hachi's skills (skills.ts, the catalogue we write), each
// owner can add skills of their own: a SKILL.md (the open Agent Skills format) and its other text files, with the same
// limits and front-matter rules as Hachi's (agent/build-runner.ts buildSkills, the guard's skill-install). The cloud
// keeps them in the owner's room; at each run the agent Worker installs them on the owner's computer next to Hachi's and
// lists them to the model in the same way. Their ids are "u-" and a short form of the skill's name: a catalogue id never
// starts with "u-" (protocol/test/custom-skills.test.ts), so the two never meet, now or later.
// It imports only ./schema.ts, ./limits.ts, ./shapes.ts, ./pup-ref.ts and its words (./i18n/skills.ts); skills.ts imports it (its
// views name the owner's skills).
// Task #307 (2026-12-02): edits Hachi Main or a pup proposes to one of the owner's own skills and the owner
// approves. An edit (propose_skill_edit) is exact text replacements in the skill's files (applySkillEdit, checkSkillEdit):
// each `from` is found exactly once and replaced with `to`; an empty `from` makes a new file. The result must still be the
// same skill (checkSkillUpload's rules and the same id). The owner approves it on a card; the version it replaces is kept
// (one previous version: revert_skill), with who made each version and when (skillAuthorView).
// Task #471 (2026-12-14): a pup's own skills (p- ids, kept in the room) are gone: a pup's skills are the folders of
// its folder's skills/ on the company's machine (hachi-hub.ts hubSkillFoldersBlock), files like any other there.
// Task #472 (2026-12-14): where the company's machine runs Hachi every agent's skills are folders there
// (box-skills.ts), and a workspace's u- skills kept here are deleted when its machine says hello.
import { array, boolean, enumOf, integer, isoDateTime, object, optional, string, text, type Infer } from "./schema.ts";
import { CUSTOM_SKILLS_MAX, SKILL_FILES_MAX, SKILL_FILE_MAX, SKILL_MAX, SKILL_NAME_MAX, SKILL_PATH_MAX, SKILL_SENTENCE_MAX } from "./limits.ts";
import { CUSTOM_SKILL_ID_RE, CUSTOM_SKILL_PREFIX, NOT_TEXT_RE, SKILL_ID_SHAPE_RE, SKILL_PATH_RE } from "./shapes.ts";
import { pupRef } from "./pup-ref.ts";
import { m } from "./i18n/skills.ts";

/** Every custom skill's id starts with this; no id of the catalogue ever does. The word: shapes.ts. */
export { CUSTOM_SKILL_PREFIX } from "./shapes.ts";
/**
 * The most skills of their own one owner can have; a file's and a skill's bytes, a skill's files, a path's, a name's and
 * a sentence's characters: limits.ts. Hachi's own skills are built and installed against the same numbers
 * (agent/build-runner.ts buildSkills, the guard's skill-install).
 */
export { CUSTOM_SKILLS_MAX, SKILL_FILES_MAX, SKILL_FILE_MAX, SKILL_MAX, SKILL_NAME_MAX, SKILL_PATH_MAX, SKILL_SENTENCE_MAX } from "./limits.ts";
/** A path inside a skill: plain segments, no dot files, no "..": build-runner's and skill-install's rule. The pattern: shapes.ts. */
export { SKILL_PATH_RE } from "./shapes.ts";
/**
 * A custom skill's id: "u-" and 1 to 14 of [a-z0-9-], not ending in "-". It fits skill-install's id rule
 * (shapes.ts SKILL_ID_RE), skillIDShape, and a card question's id (qst_sk_<id>_<16>). The pattern: shapes.ts.
 */
export { CUSTOM_SKILL_ID_RE } from "./shapes.ts";

export const isCustomSkillID = (v: unknown): v is string => typeof v === "string" && CUSTOM_SKILL_ID_RE.test(v);
/** A custom skill's id in params and answers (its format is fixed for ever). */
export const customSkillID = string({ min: 3, max: 16, pattern: CUSTOM_SKILL_ID_RE, format: "custom-skill-id" });
/** A string with skillIDShape's shape: a message's stored skill, the ids a run is told (a catalogue id or a custom one). */
export const isSkillIDShape = (v: unknown): v is string => typeof v === "string" && SKILL_ID_SHAPE_RE.test(v);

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

/** The slug customSkillIDOf starts from: NFKD, marks off, lower case, each other run one "-", none at the ends. */
const slugOf = (name: string) =>
  name
    .normalize("NFKD")
    .replace(/\p{M}/gu, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");

/**
 * Task #472 (2026-12-14): the folder a skill is kept in on the company's machine (box-skills.ts put_box_skill), from
 * its front matter's name (checkSkillUpload's `key`): the same slug as customSkillIDOf's, cut to the Agent Skills format's
 * 64 characters ("-" taken off its end), so a name in that format ("meeting-notes") is its folder as it is. A name with
 * nothing left gives "skill-" and its FNV-1a in base 36. The same name always gives the same folder.
 */
export function skillFolderOf(name: string): string {
  const folder = slugOf(name).slice(0, 64).replace(/-+$/, "");
  // The files API reserves "sessions". A slug never contains two consecutive dashes.
  if (folder === "sessions") return "skill--sessions";
  return folder || `skill-${fnv1a32(name).toString(36)}`;
}

/** Task #307: whether files whose front matter gives `key` (checkSkillUpload's) are still the skill `id` (an edit never renames one). */
export function sameSkillID(id: string, key: string): boolean {
  return isCustomSkillID(id) && customSkillIDOf(key) === id;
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
export const SKILL_UPLOAD_PROBLEMS = ["no-skill-md", "no-front-matter", "no-name", "no-description", "name-too-long", "description-too-long", "bad-path", "same-path", "not-text", "file-too-large", "too-large", "too-many-files", "empty", "reserved-name", "box-path"] as const;
export type SkillUploadProblem = (typeof SKILL_UPLOAD_PROBLEMS)[number];
/** `key` (task #307): the words the id is made of (front matter name, else the shown name). */
export type SkillUploadCheck = { ok: true; id: string; key: string; name: string; sentence: string; size: number } | { ok: false; problem: SkillUploadProblem; path?: string };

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
      return m.uploadNameTooLong();
    case "description-too-long":
      return m.uploadDescriptionTooLong();
    case "bad-path":
      return m.uploadBadPath(p);
    case "same-path":
      return m.uploadSamePath(p);
    case "not-text":
      return m.uploadNotText(p);
    case "file-too-large":
      return m.uploadFileTooLarge(p);
    case "too-large":
      return m.uploadTooLarge();
    case "too-many-files":
      return m.uploadTooManyFiles();
    case "empty":
      return m.uploadEmpty;
    // Task #472 (box-skills.ts boxSkillFilesProblem): what the company's machine cannot keep.
    case "reserved-name":
      return m.uploadReservedName(p);
    case "box-path":
      return m.uploadBoxPath(p);
  }
}

/**
 * The skill's one SHA-256, as build-runner skillSha and skill-install make it, with every file mode 0644: a line per
 * file, `644 <sha256 hex of its UTF-8 text> <path>\n`, sorted by path, joined, then hashed. The function: shapes-fn.ts
 * (Hachi's agent Worker checks the files it fetched with the same one).
 */
export { skillSha256 } from "./shapes-fn.ts";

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
