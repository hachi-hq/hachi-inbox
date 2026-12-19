// The Pup library (task #471, 2026-12-14): ready-made pups on the shelf of "+ New pup". First-party only, the same
// for every Enterprise workspace (no other account sees it), and data, not code: a template is a folder of a pup's shape
// (MEMORY.md, notes/, skills/<name>/SKILL.md and that skill's files, forms/) plus template.json, its card. The publish
// tool (scripts/pup-library/publish.ts) checks a folder with this file and puts it in the Library's bucket (the Worker's VAULT
// binding): its files under pupTemplateFileKey, then the catalog (PUP_LIBRARY_CATALOG_KEY), one object naming every
// template on the shelf with its card and its files. The room reads the catalog (pupLibraryCatalog), gives the page each
// card in one language (pupLibraryView), and adding one copies its files into the new pup's folder on the machine
// (hachi-hub.ts pup_op install). The copy is the pup's own: a later version of the template never touches it.
// It imports only ./schema.ts, ./pup-ref.ts and ./hachi-hub.ts (whose path rule and limits a template's files keep).
import { array, boolean, enumOf, integer, isoDateTime, literal, object, optional, refine, string, text, type Infer } from "./schema.ts";
import { avatarCode } from "./pup-ref.ts";
import { HUB_PUP_SKILLS_DIR, HUB_PUP_SKILLS_MAX, HUB_PUP_SKILL_FILE, HUB_TEMPLATE_FILES_MAX, HUB_TEMPLATE_FILE_MAX, HUB_TEMPLATE_ID_RE, HUB_TEMPLATE_VERSION_MAX, hubFileHash, hubFilePath, hubFilesProblem } from "./hachi-hub.ts";

/** A template's id, and a category's: lower-case words joined by "-" (hachi-hub.ts HUB_TEMPLATE_ID_RE). */
export const PUP_TEMPLATE_ID_RE = HUB_TEMPLATE_ID_RE;
export const pupTemplateID = string({ min: 3, max: 48, pattern: PUP_TEMPLATE_ID_RE, format: "pup-template-id" });
/** A template's version: 1, 2, 3 ... Each published version is kept whole under its own key; the catalog names the newest. */
export const pupTemplateVersion = integer({ min: 1, max: HUB_TEMPLATE_VERSION_MAX });
/** The languages a template's words come in; the page asks for one (list_pups `lang`). */
export const PUP_TEMPLATE_LANGS = ["en", "zh"] as const;
export const pupTemplateLang = enumOf(PUP_TEMPLATE_LANGS);
export type PupTemplateLang = (typeof PUP_TEMPLATE_LANGS)[number];

/** template.json's `schema`: the one this file reads. */
export const PUP_TEMPLATE_SCHEMA = 1;
/** The card's file, at a template folder's top; never copied into a pup. */
export const PUP_TEMPLATE_CARD_FILE = "template.json";
/** The file every template has at its top: the pup's MEMORY.md (its Role first: who it is and its iron rules; then the index). */
export const PUP_TEMPLATE_MEMORY_FILE = "MEMORY.md";
export const PUP_TEMPLATE_NOTES_DIR = "notes";
export const PUP_TEMPLATE_FORMS_DIR = "forms";

/** The bucket's keys (the VAULT binding: hachi-vault-dev on dev, hachi-vault on production): everything under this prefix. */
export const PUP_LIBRARY_PREFIX = "pup-library/";
/** The catalog: one JSON object (pupLibraryCatalog), written last by each publish. */
export const PUP_LIBRARY_CATALOG_KEY = `${PUP_LIBRARY_PREFIX}catalog.json`;
/** One file of one version of a template: its bytes, as they go into a pup's folder. Never written over. */
export const pupTemplateFileKey = (id: string, version: number, path: string): string => `${PUP_LIBRARY_PREFIX}t/${id}/${version}/${path}`;
/** Templates on the shelf at most. */
export const PUP_LIBRARY_TEMPLATES_MAX = 50;
/** The catalog's bytes at most: a bigger one is not read (the shelf is empty, and the room logs it). */
export const PUP_LIBRARY_CATALOG_MAX_BYTES = 4 * 1024 * 1024;
/** How long the room keeps the catalog it read before it reads it again. */
export const PUP_LIBRARY_CACHE_MS = 5 * 60_000;
/**
 * The apps whose connection the page knows (a card's apps on New pup, the finish-setup checklist): gmail (a Gmail account
 * of the workspace connected), google-sheets (Google Sheets signed in for Hachi), docusign (DocuSign signed in: get_tools)
 * and singlekey (the website signed in: get_web_apps). Any other app id is shown by its name alone, neither connected nor
 * not, with no Connect.
 */
export const PUP_LIBRARY_CHECKED_APPS = ["gmail", "google-sheets", "docusign", "singlekey"] as const;
/** An app's id on a card: lower-case words joined by "-". */
export const pupAppID = string({ min: 2, max: 32, pattern: /^[a-z0-9]+(?:-[a-z0-9]+)*$/, format: "pup-app-id" });

/** The longest line of a card's words, by field. */
export const PUP_TEMPLATE_NAME_MAX = 60;
export const PUP_TEMPLATE_SENTENCE_MAX = 120;
export const PUP_TEMPLATE_POINT_MAX = 120;
export const PUP_TEMPLATE_POINTS_MAX = 5;
export const PUP_TEMPLATE_ASK_MAX = 200;
export const PUP_TEMPLATE_ASKS_MAX = 6;
export const PUP_TEMPLATE_APPS_MAX = 8;
export const PUP_TEMPLATE_LABEL_MAX = 40;

/** One line in both languages. */
const words = (max: number) => object({ en: string({ min: 1, max }), zh: string({ min: 1, max }) });

/**
 * template.json: a template's card. `id` and `version` name it (a new version of the same template: the same id, a
 * higher version). `category`: the shelf's group (its id, its name in both languages). `name`: what its pup is called at
 * first (create_pup's name). `avatar`: its pup's avatar. `sentence`: one line on the card. `points`: what it does (the
 * detail view). `asks`: what one can ask it ("you can ask", and the starter prompts after Add), each with the app it needs
 * when it needs one. `apps`: the apps it uses (the card's chips), each `required` or not (the detail view's "what it
 * needs"; a required one not connected is the card's "needs <app>"). Strict: no other key.
 */
export const pupTemplateCard = refine(
  object({
    schema: literal(PUP_TEMPLATE_SCHEMA),
    id: pupTemplateID,
    version: pupTemplateVersion,
    category: object({ id: pupTemplateID, en: string({ min: 1, max: PUP_TEMPLATE_LABEL_MAX }), zh: string({ min: 1, max: PUP_TEMPLATE_LABEL_MAX }) }),
    name: words(PUP_TEMPLATE_NAME_MAX),
    avatar: avatarCode,
    sentence: words(PUP_TEMPLATE_SENTENCE_MAX),
    points: object({ en: array(string({ min: 1, max: PUP_TEMPLATE_POINT_MAX }), { min: 1, max: PUP_TEMPLATE_POINTS_MAX }), zh: array(string({ min: 1, max: PUP_TEMPLATE_POINT_MAX }), { min: 1, max: PUP_TEMPLATE_POINTS_MAX }) }),
    asks: array(object({ en: string({ min: 1, max: PUP_TEMPLATE_ASK_MAX }), zh: string({ min: 1, max: PUP_TEMPLATE_ASK_MAX }), app: optional(pupAppID) }), { min: 1, max: PUP_TEMPLATE_ASKS_MAX }),
    apps: array(object({ id: pupAppID, name: words(PUP_TEMPLATE_LABEL_MAX), required: boolean() }), { max: PUP_TEMPLATE_APPS_MAX }),
  }),
  (c) => {
    const apps = new Set<string>();
    for (const a of c.apps) {
      if (apps.has(a.id)) return `app ${a.id} is named twice`;
      apps.add(a.id);
    }
    const ask = c.asks.find((a) => a.app !== undefined && !apps.has(a.app));
    return ask ? `an ask needs ${ask.app}, which is not one of its apps` : null;
  },
);
export type PupTemplateCard = Infer<typeof pupTemplateCard>;

/** One file of a template (template.json not among them): its path in the pup's folder, its size, the SHA-256 of its bytes (hex). */
export const pupTemplateFile = object({ path: hubFilePath, size: integer({ min: 0, max: HUB_TEMPLATE_FILE_MAX }), sha256: hubFileHash });
export type PupTemplateFile = Infer<typeof pupTemplateFile>;

/**
 * Whether a template's files are a pup's folder (the publish tool checks a folder with it, the room the catalog it
 * reads): hubFilesProblem's rules (each path once, none a file and a folder, HUB_TEMPLATE_FILES_MAX files and
 * HUB_TEMPLATE_BYTES_MAX bytes at most); MEMORY.md at the top; no template.json; nothing right in skills/ but folders,
 * each with its SKILL.md, at most HUB_PUP_SKILLS_MAX of them. Null when they are; else what is wrong, in words.
 */
export function pupTemplateFilesProblem(files: readonly { path: string; size: number }[]): string | null {
  const shape = hubFilesProblem(files);
  if (shape) return shape;
  const paths = new Set(files.map((f) => f.path));
  if (!paths.has(PUP_TEMPLATE_MEMORY_FILE)) return `${PUP_TEMPLATE_MEMORY_FILE} must be at the top`;
  if (paths.has(PUP_TEMPLATE_CARD_FILE)) return `${PUP_TEMPLATE_CARD_FILE} is the card: never one of the files`;
  const skills = new Set<string>();
  for (const p of paths) {
    const parts = p.split("/");
    if (parts[0] !== HUB_PUP_SKILLS_DIR) continue;
    if (parts.length < 3) return `${p}: ${HUB_PUP_SKILLS_DIR}/ holds only folders, one a skill`;
    skills.add(parts[1]!);
  }
  if (skills.size > HUB_PUP_SKILLS_MAX) return `at most ${HUB_PUP_SKILLS_MAX} skills`;
  for (const s of skills) if (!paths.has(`${HUB_PUP_SKILLS_DIR}/${s}/${HUB_PUP_SKILL_FILE}`)) return `${HUB_PUP_SKILLS_DIR}/${s}/ has no ${HUB_PUP_SKILL_FILE}`;
  return null;
}

/** One template on the shelf: its card and its files (the files of its version, under pupTemplateFileKey). */
export const pupLibraryEntry = refine(object({ card: pupTemplateCard, files: array(pupTemplateFile, { min: 1, max: HUB_TEMPLATE_FILES_MAX }) }), (e) => pupTemplateFilesProblem(e.files));
export type PupLibraryEntry = Infer<typeof pupLibraryEntry>;
/** The catalog (PUP_LIBRARY_CATALOG_KEY): every template on the shelf, in the shelf's order, each id once. */
export const pupLibraryCatalog = refine(
  object({ schema: literal(PUP_TEMPLATE_SCHEMA), publishedAt: isoDateTime(), templates: array(pupLibraryEntry, { max: PUP_LIBRARY_TEMPLATES_MAX }) }),
  (c) => (new Set(c.templates.map((t) => t.card.id)).size === c.templates.length ? null : "a template is named twice"),
);
export type PupLibraryCatalog = Infer<typeof pupLibraryCatalog>;

/**
 * What is inside a template, counted for its detail view: memory (MEMORY.md and the files of notes/), skills (the folders
 * of skills/), forms (the files of forms/), other (every other file).
 */
export function pupTemplateInside(files: readonly { path: string }[]): { memory: number; skills: number; forms: number; other: number } {
  const skills = new Set<string>();
  let memory = 0;
  let forms = 0;
  let other = 0;
  for (const { path } of files) {
    const top = path.split("/", 1)[0];
    if (path === PUP_TEMPLATE_MEMORY_FILE || (top === PUP_TEMPLATE_NOTES_DIR && path.includes("/"))) memory++;
    else if (top === HUB_PUP_SKILLS_DIR) skills.add(path.split("/")[1]!);
    else if (top === PUP_TEMPLATE_FORMS_DIR && path.includes("/")) forms++;
    else other++;
  }
  return { memory, skills: skills.size, forms, other };
}

const count = integer({ min: 0, max: HUB_TEMPLATE_FILES_MAX });
/**
 * A template as the page shows it (list_pups `library`), in the page's language: the card's words, what is inside
 * (pupTemplateInside) and its files (path and size: the detail view opens one with get_pup_template_file).
 */
export const pupLibraryCard = object({
  id: pupTemplateID,
  version: pupTemplateVersion,
  category: object({ id: pupTemplateID, name: string({ min: 1, max: PUP_TEMPLATE_LABEL_MAX }) }),
  name: string({ min: 1, max: PUP_TEMPLATE_NAME_MAX }),
  avatar: avatarCode,
  sentence: string({ min: 1, max: PUP_TEMPLATE_SENTENCE_MAX }),
  points: array(string({ min: 1, max: PUP_TEMPLATE_POINT_MAX }), { min: 1, max: PUP_TEMPLATE_POINTS_MAX }),
  asks: array(object({ text: string({ min: 1, max: PUP_TEMPLATE_ASK_MAX }), app: optional(pupAppID) }), { min: 1, max: PUP_TEMPLATE_ASKS_MAX }),
  apps: array(object({ id: pupAppID, name: string({ min: 1, max: PUP_TEMPLATE_LABEL_MAX }), required: boolean() }), { max: PUP_TEMPLATE_APPS_MAX }),
  inside: object({ memory: count, skills: count, forms: count, other: count }),
  files: array(object({ path: hubFilePath, size: integer({ min: 0, max: HUB_TEMPLATE_FILE_MAX }) }), { min: 1, max: HUB_TEMPLATE_FILES_MAX }),
});
export type PupLibraryCard = Infer<typeof pupLibraryCard>;

/** A shelf entry as the page shows it, in `lang`. */
export function pupLibraryView(e: PupLibraryEntry, lang: PupTemplateLang): PupLibraryCard {
  const c = e.card;
  return {
    id: c.id,
    version: c.version,
    category: { id: c.category.id, name: c.category[lang] },
    name: c.name[lang],
    avatar: c.avatar,
    sentence: c.sentence[lang],
    points: [...c.points[lang]],
    asks: c.asks.map((a) => ({ text: a[lang], ...(a.app !== undefined ? { app: a.app } : {}) })),
    apps: c.apps.map((a) => ({ id: a.id, name: a.name[lang], required: a.required })),
    inside: pupTemplateInside(e.files),
    files: e.files.map((f) => ({ path: f.path, size: f.size })),
  };
}

/** get_pup_template_file: a text file's text is given up to this many bytes (UTF-8); a longer or binary one has no text. */
export const PUP_TEMPLATE_TEXT_MAX = 256 * 1024;
/** get_pup_template_file's answer: the file's path and size, and its text when it is UTF-8 text within PUP_TEMPLATE_TEXT_MAX. */
export const pupTemplateFileView = object({ template: pupTemplateID, version: pupTemplateVersion, path: hubFilePath, size: integer({ min: 0, max: HUB_TEMPLATE_FILE_MAX }), text: optional(text({ max: PUP_TEMPLATE_TEXT_MAX })) });
export type PupTemplateFileView = Infer<typeof pupTemplateFileView>;

/** What a pup was made from (its record's, hachiPupView `template`): the template's id and the version that was copied. */
export const pupTemplateRef = object({ id: pupTemplateID, version: pupTemplateVersion });
export type PupTemplateRef = Infer<typeof pupTemplateRef>;
