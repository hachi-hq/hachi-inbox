// Task #222 (2026-11-27): Settings > Skills. The catalogue of the skills Hachi's own agent may use: how-tos we
// write (skills/<id>/SKILL.md in the repo, the open Agent Skills format), installed on the owner's computer, listed to the
// agent (name, one line, the path of its SKILL.md) in every run on its computer. The agent decides when to use one ("we
// serve it, we do not manage it"); every skill is on by default and the owner can turn one off. The owner can also name
// one for a message in their chat with Hachi (send_hachi_chat `skill`). Only first-party skills; Hachi's own agent only.
// The ids are the folders' names under skills/ and stable forever (additive only); protocol/test/skills.test.ts holds the
// English names and sentences equal to each SKILL.md's front matter (metadata.title, description).
// It imports only ./schema.ts and its words (./i18n/skills.ts). Task #200: the words people read come from the catalog
// (inWords); the literals below are the same English.
// Task #267: the owner's own skills (custom-skills.ts) sit beside the catalogue: ids "u-..." (never a catalogue id), shown
// in the same views when the client asks (get_skills `custom: true`).
import { array, boolean, enumOf, object, optional, string, type Infer } from "./schema.ts";
import { en, m } from "./i18n/skills.ts";
import { wordsFrom } from "./i18n.ts";
import { CUSTOM_SKILLS_MAX, customSkillView } from "./custom-skills.ts";
import { SKILL_QUESTION_PREFIX } from "./shapes.ts";

/** Stable forever (additive only). Order = catalogue order. At most 16 characters each ([a-z0-9-]: skill-install's rule). */
export const SKILL_IDS = ["expense-report", "meeting-notes", "fill-form", "invoice", "find-time", "hachi-help"] as const;
export type SkillID = (typeof SKILL_IDS)[number];
export type SkillEntry = {
  readonly id: SkillID;
  readonly name: string;
  /** One sentence for the owner (and the agent's one line). */
  readonly sentence: string;
};

/** `expense-report` -> `expenseReport`: a skill's key in the catalog. */
const camel = (id: string) => id.replace(/-([a-z0-9])/g, (_, c: string) => c.toUpperCase());
/** Task #200: the catalogue with its words in the page's language (protocol/src/i18n/skills.ts). */
function inWords(entries: readonly SkillEntry[]): readonly SkillEntry[] {
  const w = m as unknown as Record<string, string>;
  return entries.map((e) => ({ ...e, name: w[`${camel(e.id)}Name`]!, sentence: w[`${camel(e.id)}Sentence`]! }));
}

// Task #557: wordsFrom, so the iPhone app's names follow the language Settings chose.
export const SKILLS: readonly SkillEntry[] = /* @__PURE__ */ wordsFrom(() => inWords([
  { id: "expense-report", name: "Expense report", sentence: "Turns receipts and invoices into one expense sheet (xlsx)." },
  { id: "meeting-notes", name: "Meeting notes", sentence: "Turns a chat or a transcript into the decisions and the to-dos." },
  { id: "fill-form", name: "Fill a form", sentence: "Fills a PDF form from what Hachi knows about you." },
  { id: "invoice", name: "Invoice", sentence: "Makes one PDF invoice from a few words." },
  { id: "find-time", name: "Find a time", sentence: "Reads your calendar, offers three times and writes the reply." },
  { id: "hachi-help", name: "How Hachi works", sentence: "Explains how Hachi works when you ask how to do something in it." },
]));
export const skillEntry = (id: SkillID): SkillEntry => SKILLS.find((s) => s.id === id)!;
export const isSkillID = (v: unknown): v is SkillID => typeof v === "string" && (SKILL_IDS as readonly string[]).includes(v);

/**
 * Task #222 review: the skill whose English name this is, or null. The Worker always speaks English, so its story's
 * "Used skill: <name>" line names a skill in English; the page finds the skill to say the line in its own language.
 */
export const skillOfEnglishName = (name: string): SkillID | null => SKILL_IDS.find((id) => (en as Record<string, unknown>)[`${camel(id)}Name`] === name) ?? null;

/** A skill's id as the owner sends it (set_skill): one of the catalogue's. */
export const skillID = enumOf(SKILL_IDS);
/**
 * A skill's id as an answer carries it (get_skills' view, a message of the chat): its shape, not today's list. Answers
 * are parsed strictly, so a page or iPhone build from today must still read an answer that names a skill added later; it
 * shows the skills it knows (isSkillID) and leaves the others out.
 */
export const skillIDShape = string({ min: 1, max: 16, pattern: /^[a-z0-9-]+$/, format: "skill-id" });
/**
 * Task #267: a skill's id as the owner sends it to set_skill and delete_skill: one of the catalogue's, or one of their own
 * (custom-skills.ts CUSTOM_SKILL_ID_RE, "u-..."). Anything else ("nope") is still refused by the schema.
 */
export const anySkillID = string({ min: 1, max: 16, pattern: new RegExp(`^(?:${SKILL_IDS.join("|")}|u-[a-z0-9](?:[a-z0-9-]{0,12}[a-z0-9])?)$`), format: "skill-id" });

// ---- the owner's view (get_skills, set_skill) ----

/** on = the owner's switch (default: on). `id`: the shape only (skillIDShape: a client from before a new skill still reads it). */
export const skillView = object({ id: skillIDShape, on: boolean() });
/**
 * Task #267: `hidden` and `custom` are only in an answer to a client that asked for them (get_skills and set_skill
 * `custom: true`), and always in add_skill's, delete_skill's and restore_skill's. With them, `skills` leaves out the
 * catalogue's skills the owner deleted (`hidden`, catalogue order: restore_skill brings one back), and `custom` is the
 * owner's own skills in the order added. Without them (a page or iPhone build from before parses strictly): every skill
 * of the catalogue, a deleted one shown off, and none of the owner's own.
 */
export const skillsView = object({
  skills: array(skillView, { max: 64 }),
  hidden: optional(array(skillIDShape, { max: 64 })),
  custom: optional(array(customSkillView, { max: CUSTOM_SKILLS_MAX })),
});
export type SkillView = Infer<typeof skillView>;
export type SkillsView = Infer<typeof skillsView>;

// ---- the card question (ask_tool for an off skill) ----
// Its id says its skill (qst_sk_<skill>_<16 random>), as a tool card's says its tool (tools.ts qst_tl_). Its choices are
// a tool card's (TOOL_CHOICES.turn_on: "Turn on", "Not now"): an app from before shows the question's words and those two,
// and "Turn on" turns the skill on before Hachi is woken with the answer.

/** How its id starts. The word: shapes.ts (the agent Worker makes its self-test's question id with it). */
export { SKILL_QUESTION_PREFIX } from "./shapes.ts";
/** 16 base64url characters (12 random bytes): "qst_sk_" + 16 + "_" + 16 = 40 at most, questionID's 40. */
export const SKILL_QUESTION_RANDOM_BYTES = 12;
const SKILL_QUESTION_TAIL = /^[A-Za-z0-9_-]{16}$/;
export const skillQuestionPrefix = (id: SkillID) => `${SKILL_QUESTION_PREFIX}${id}_` as const;
/** The skill a question asks about, or null when it is not a skill question. */
export function skillOfQuestion(qid: string | null | undefined): SkillID | null {
  if (typeof qid !== "string" || !qid.startsWith(SKILL_QUESTION_PREFIX) || qid.length < SKILL_QUESTION_PREFIX.length + 18) return null;
  if (qid.at(-17) !== "_" || !SKILL_QUESTION_TAIL.test(qid.slice(-16))) return null;
  const id = qid.slice(SKILL_QUESTION_PREFIX.length, -17);
  return isSkillID(id) ? id : null;
}
export const isSkillQuestion = (qid: string | null | undefined) => skillOfQuestion(qid) !== null;
export function skillQuestionText(e: SkillEntry): string {
  return m.turnOnSkillQuestion(e.name);
}

