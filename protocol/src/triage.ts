// Dynamic delegation (triage, added 2026-11-15): when someone else writes, the cloud room asks a
// classifier (TypeSafe System One, "Jev") which of four leaves the newest inbound message is, and
// whether it tries to instruct an AI agent. A real person's work message from a known sender goes to
// the owner's agent for work on its own; everything else stays with the owner. The cloud keeps only
// the label and its numbers (the chat id sealed), never the text.
//
// Owner only: get_triage_settings / set_triage_settings, list_triage, set_triage_label (actions.ts),
// and the /live message `triage` (web.ts). get_triage_usage (today's count), start_triage_backfill / get_triage_backfill (added
// 2026-11-15): sort the chats already unread once (labels only, never handed to an agent).
//
// Teaching it (added 2026-11-16): when the owner relabels a chat (set_triage_label) they choose "Only this
// chat" (the override, learns nothing) or pin: true, which also pins the sender. A pin is the sender's
// email address for a Gmail thread (it matches only an email whose DMARC passed: a spoofed From goes to
// the classifier), or the chat itself for any other chat (a person, or a whole group). A pinned sender's
// new messages get the pinned label without the classifier's leaf question; it is still asked the inject
// question alone when an agent would be handed the message. Pins are for new messages only: other chats
// keep their labels, and the backfill does not use them. Rules are the owner's own sentences ("Recruiters
// are Work."), sent with every call inside the leaf question's instructions (never in the state, which is
// a sender's data): a rule guides (the 0.5 threshold stays), a pin forces. Pin, then rules, then the
// classifier alone. list_triage_pins / delete_triage_pin, get_triage_rules / set_triage_rules. Each label
// says where it came from (source). Pins and rules are the owner's own: kept sealed in their room.
// set_triage_label {pin: true} carries `expect`, the sender the fix sheet showed: the cloud pins no one
// else. Its answer says the label a re-pinned sender had (`replaced`), which the toast's Undo puts back
// (delete_triage_pin {restore}). /live `triage_taught` tells the owner's other pages to read them again.
//
// Urgency and the wait before drafting (added 2026-11-17): the same call also scores how urgent the new
// message is, 1 (can wait indefinitely) to 5 (needs the owner right now): triageView.urgency, absent when
// unknown. And a chat triage would hand to an agent waits draftDelayMin minutes first (0, 10 or 30; absent:
// DEFAULT_TRIAGE_DRAFT_DELAY_MIN): while it waits, triageView.draftAt says when. The owner writing in the
// chat, reading it in HACHI, relabelling it, turning triage off or removing that agent cancels the wait.
//
// Custom categories under Work (added 2026-11-19): the owner may split Work into at most
// MAX_TRIAGE_CATEGORIES categories of their own (one level, parent task_work), each with a name, a sentence
// that says what it is (what the owner reads is exactly what the classifier gets), the criteria for yes and
// no, up to three example messages each way, and its own handler (an agent, or null: the owner). The same
// call that asks the leaf question asks one yes/no question per category on (`cat_<id>`, Jev only); when the
// label is Work, the category with the highest answer from TRIAGE_CATEGORY_THRESHOLD on (the first of a tie)
// is the message's, and its handler takes the place of Work's. Below it, the message is plain Work ("Other
// work", settings.handlers.work). The view and the /live frame say `category` (the id); the owner sets it
// with set_triage_label {label: task_work, category} (an id, or "other": plain Work), and may pin a sender to
// a category. Owner only: list_triage_categories (with caughtWeek), save_triage_category, delete_triage_category,
// draft_triage_category (Hachi writes a draft from picked messages, tests it on them and shows other recent Work
// messages it would catch; nothing is kept; writer "none" when the cloud has no writer). An example's text is the
// only message text the cloud keeps: sealed in the owner's room, checked for instructions to an AI before it is
// kept, never in a log, an error or the triage table.
import { array, boolean, enumOf, integer, isoDateTime, literal, nullable, number, object, optional, refine, string, text, type Infer, type Schema } from "./schema.ts";
import { chatID, messageID } from "./model.ts";
import { raftAgentID } from "./drafts.ts";
import { raftChannel } from "./delegations.ts";

/**
 * The classifier's leaves, plus `undecided` (no leaf reached 0.5, or the classifier failed):
 * - task_work / task_personal: a real person wrote to the owner directly (a reply is owed), about work or personal life;
 * - info_signal / info_noise: automated or not addressed to the owner, worth a look or of no value.
 */
export const TRIAGE_LABELS = ["task_work", "task_personal", "info_signal", "info_noise", "undecided"] as const;
export type TriageLabel = (typeof TRIAGE_LABELS)[number];
export const triageLabel = enumOf(TRIAGE_LABELS);

/**
 * Why a chat was (or was not) handed to an agent:
 * stranger (not a known sender), suspicious (the message tries to instruct an agent), no_agent (no
 * agent for work, or it is no longer allowed), off (dynamic delegation is off), error (the
 * classifier or the delegation failed), delegated (sent to the work agent, or it already has a
 * request), too_long (more text than the classifier reads, so it could not all be checked for
 * instructions to an agent: not handed over).
 */
export const TRIAGE_REASONS = ["stranger", "suspicious", "no_agent", "off", "error", "delegated", "too_long"] as const;
export type TriageReason = (typeof TRIAGE_REASONS)[number];
export const triageReason = enumOf(TRIAGE_REASONS);

/**
 * Where a chat's label came from: ai (the classifier), rule (the classifier, with the owner's rules in
 * its question), pin (a pinned sender: the leaf question was not asked), you (the owner's set_triage_label).
 */
export const TRIAGE_SOURCES = ["ai", "rule", "pin", "you"] as const;
export type TriageSource = (typeof TRIAGE_SOURCES)[number];
export const triageSource = enumOf(TRIAGE_SOURCES);

/** Chats list_triage returns at most (the latest label per chat). */
export const MAX_TRIAGE_ITEMS = 2000;

/** Urgency levels: 1 = can wait indefinitely ... 5 = needs the owner right now. */
export const TRIAGE_URGENCY_MIN = 1;
export const TRIAGE_URGENCY_MAX = 5;
export const triageUrgency = integer({ min: TRIAGE_URGENCY_MIN, max: TRIAGE_URGENCY_MAX });

/** What set_triage_label's `category` says for plain Work ("Other work"): never a category's id. */
export const TRIAGE_CATEGORY_OTHER = "other";
const CATEGORY_ID_RE = /^[A-Za-z0-9_-]+$/;
/** A category's id (added 2026-11-19): letters, digits, _ and -, at most 40; never "other". */
export const triageCategoryID = refine(string({ min: 1, max: 40, pattern: CATEGORY_ID_RE }), (v) => (v === TRIAGE_CATEGORY_OTHER ? 'must not be "other"' : null));
/** set_triage_label's category: a category's id, or "other" (plain Work). */
export const triageCategoryChoice = string({ min: 1, max: 40, pattern: CATEGORY_ID_RE });

/** One chat's latest label as the owner's page sees it (list_triage, set_triage_label). */
export const triageView = object({
  chatID,
  label: triageLabel,
  /** The classifier said the message tries to give an AI agent instructions. */
  suspicious: boolean(),
  /** The sender is someone the owner has written to (and, for email, DMARC passed). */
  known: boolean(),
  reason: optional(triageReason),
  /** The owner changed the label by hand (set_triage_label). */
  overridden: boolean(),
  /** Where the label came from (added 2026-11-16; absent from an older room). */
  source: optional(triageSource),
  /** How urgent the message is, 1 (can wait) to 5 (needs the owner now); absent: unknown (added 2026-11-17). */
  urgency: optional(triageUrgency),
  /** When the chat goes to its agent, only while it waits (draftDelayMin; added 2026-11-17). */
  draftAt: optional(isoDateTime()),
  /** The owner's category under Work (its id; only with label task_work; absent: plain Work, or a category since deleted; added 2026-11-19). */
  category: optional(triageCategoryID),
  at: isoDateTime(),
});
export type TriageView = Infer<typeof triageView>;

/** The labels an owner may pick (undecided is the classifier's word, not the owner's), and pin a sender to. */
export const TRIAGE_OWNER_LABELS = ["task_work", "task_personal", "info_signal", "info_noise"] as const;
export const triageOwnerLabel = enumOf(TRIAGE_OWNER_LABELS);

/** Pins kept at most (the newest), rules at most, one rule's length, and all the rules on at once. */
export const MAX_TRIAGE_PINS = 500;
export const MAX_TRIAGE_RULES = 20;
export const MAX_TRIAGE_RULE_LENGTH = 300;
export const MAX_TRIAGE_RULES_TOTAL = 2000;

/** A pin's kind: a Gmail sender's address, or a whole chat. */
export const TRIAGE_PIN_KINDS = ["email", "chat"] as const;
export type TriagePinKind = (typeof TRIAGE_PIN_KINDS)[number];

/**
 * A pinned sender: an email address (kind email: a Gmail thread's sender, lowercased, matched only when
 * DMARC passed), or a chat (kind chat: the person of a one-to-one chat, or everyone in a group). `match`
 * is the address or the chat id, `name` what the owner sees (the sender's name, or the chat's title),
 * `group` set for a group chat ("New messages in this group").
 */
export const triagePin = object({
  id: string({ min: 1, max: 64, pattern: /^[A-Za-z0-9_-]+$/ }),
  kind: enumOf(TRIAGE_PIN_KINDS),
  group: optional(boolean()),
  match: string({ min: 1, max: 1024 }),
  name: string({ min: 0, max: 200 }),
  label: triageOwnerLabel,
  /** With label task_work: the category the sender is pinned to (added 2026-11-19; absent: plain Work, or another label). */
  category: optional(triageCategoryID),
  at: isoDateTime(),
});
export type TriagePin = Infer<typeof triagePin>;

/**
 * Who the fix sheet said it would pin (set_triage_label `expect`): the cloud pins only that sender, else
 * BAD_PARAMS (someone else wrote in the thread since the sheet looked).
 */
export const triagePinTarget = object({ kind: enumOf(TRIAGE_PIN_KINDS), match: triagePin.shape.match });
export type TriagePinTarget = Infer<typeof triagePinTarget>;

/** A pin's label and time before it was replaced (the same sender pinned again): what the toast's Undo puts back. */
export const triagePinBefore = object({ label: triageOwnerLabel, category: optional(triageCategoryID), at: isoDateTime() });
export type TriagePinBefore = Infer<typeof triagePinBefore>;

/** What a /live `triage_taught` says changed: the pins, the rules or (added 2026-11-19) the categories (the page reads them again). */
export const TRIAGE_TAUGHT = ["pins", "rules", "categories"] as const;

/**
 * One of the owner's rules: a sentence for the classifier, on or off. The cloud keeps it as one line
 * (trimmed, control characters and line breaks made spaces) and drops an empty one; the ones on may be
 * MAX_TRIAGE_RULES_TOTAL characters together (else BAD_PARAMS).
 */
export const triageRule = object({
  id: string({ min: 1, max: 40, pattern: /^[A-Za-z0-9_-]+$/ }),
  text: text({ max: MAX_TRIAGE_RULE_LENGTH }),
  enabled: boolean(),
});
export type TriageRule = Infer<typeof triageRule>;
export const triageRules = object({ rules: array(triageRule, { max: MAX_TRIAGE_RULES }) });
export type TriageRules = Infer<typeof triageRules>;

/** Who handles a kind of message: an allowed agent (and, for a Raft agent, the channel for its tasks). */
export const triageHandler = object({ agentID: raftAgentID, channel: optional(raftChannel) });
export type TriageHandler = Infer<typeof triageHandler>;

/** The minutes a chat may wait before triage hands it to an agent (draftDelayMin). */
export const TRIAGE_DRAFT_DELAYS = [0, 10, 30] as const;
export type TriageDraftDelay = (typeof TRIAGE_DRAFT_DELAYS)[number];
/** The wait when the setting names none. */
export const DEFAULT_TRIAGE_DRAFT_DELAY_MIN: TriageDraftDelay = 10;
export const triageDraftDelay = refine(integer({ min: 0, max: 30 }), (v) => ((TRIAGE_DRAFT_DELAYS as readonly number[]).includes(v) ? null : "must be 0, 10 or 30")) as Schema<TriageDraftDelay>;

/**
 * The owner's setting. Work and (since 2026-11-16) personal and info may have an agent; noise is always hidden
 * (null). draftDelayMin (added 2026-11-17): minutes a chat waits before it is handed over (0: at once;
 * absent: DEFAULT_TRIAGE_DRAFT_DELAY_MIN).
 */
export const triageSettings = object({
  enabled: boolean(),
  handlers: object({ work: nullable(triageHandler), personal: nullable(triageHandler), info: nullable(triageHandler) }),
  draftDelayMin: optional(triageDraftDelay),
});
export type TriageSettings = Infer<typeof triageSettings>;

/** What the cloud uses before the owner chose anything. */
export const DEFAULT_TRIAGE_SETTINGS: TriageSettings = Object.freeze({ enabled: false, handlers: Object.freeze({ work: null, personal: null, info: null }), draftDelayMin: DEFAULT_TRIAGE_DRAFT_DELAY_MIN }) as TriageSettings;

/** The /live message: a chat got a new label, or the owner changed it. */
export const triageLiveFields = {
  chatID,
  label: triageLabel,
  suspicious: boolean(),
  known: boolean(),
  reason: optional(triageReason),
  overridden: boolean(),
  source: optional(triageSource),
  urgency: optional(triageUrgency),
  draftAt: optional(isoDateTime()),
  category: optional(triageCategoryID),
  at: optional(isoDateTime()),
};

/** Unread chats one backfill sorts at most (start_triage_backfill): the newest first. */
export const MAX_TRIAGE_BACKFILL = 400;

/**
 * The sorting of the chats already unread (start_triage_backfill, get_triage_backfill): how many were
 * queued, how many still wait, and when it started (none: never). Labels only: a backfilled chat is
 * never handed to an agent.
 */
export const triageBackfill = object({
  total: integer({ min: 0, max: MAX_TRIAGE_BACKFILL }),
  remaining: integer({ min: 0, max: MAX_TRIAGE_BACKFILL }),
  startedAt: optional(isoDateTime()),
});
export type TriageBackfill = Infer<typeof triageBackfill>;

/** Classifier calls a day (the cloud's cut-off, TRIAGE_CALLS_PER_DAY in the room). */
export const MAX_TRIAGE_CALLS_PER_DAY = 2000;

/**
 * Today's use of the classifier (get_triage_usage): messages sorted so far today, the daily limit, and
 * when the count starts over (UTC midnight). The same counter the cut-off uses.
 */
export const triageUsage = object({
  used: integer({ min: 0, max: MAX_TRIAGE_CALLS_PER_DAY }),
  limit: integer({ min: 1, max: MAX_TRIAGE_CALLS_PER_DAY }),
  resetsAt: isoDateTime(),
});
export type TriageUsage = Infer<typeof triageUsage>;

// ------------------------------------------------------------------ the owner's own Jev key (task #293)

/**
 * 2026-12-01: on Free, dynamic delegation sorted only with the owner's own TypeSafe Jev API key (none: it sorted
 * nothing). Since 2026-12-03 no plan needs it (Free sorts 50 a day with Hachi's key: plans.ts PLAN_OWN_SORTING_KEY). set_triage_key keeps it sealed in the cloud, checked first with one
 * call to Jev; nothing ever sends it back. get_triage_key / set_triage_key answer whether one is set (`set`) and whether the
 * account's plan needs one to sort at all (`needed`: a plan in PLAN_OWN_SORTING_KEY; none today).
 */
export const TRIAGE_KEY_MAX = 512;
export const triageOwnKey = string({ min: 8, max: TRIAGE_KEY_MAX, pattern: /^[\x21-\x7e]+$/, format: "api-key" });
export const triageKeyState = object({ set: boolean(), needed: boolean() });
export type TriageKeyState = Infer<typeof triageKeyState>;

// ------------------------------------------------------------------ custom categories under Work (2026-11-19)

/** Categories an owner may have, all under Work (one level). */
export const MAX_TRIAGE_CATEGORIES = 6;
/** A category's name, sentence ("what is it"), and each of its criteria (yes, no), at most. */
export const MAX_TRIAGE_CATEGORY_NAME = 40;
export const MAX_TRIAGE_CATEGORY_SENTENCE = 200;
export const MAX_TRIAGE_CATEGORY_CRITERIA = 300;
/** Examples kept each way (yes, no). */
export const MAX_TRIAGE_CATEGORY_EXAMPLES = 3;
/** An example's sender and text, at most (the text as the classifier reads it: digits masked, media as placeholders). */
export const MAX_TRIAGE_EXAMPLE_FROM = 40;
export const MAX_TRIAGE_EXAMPLE_TEXT = 240;
/** Messages draft_triage_category takes each way, and the matches its preview shows, at most. */
export const MAX_TRIAGE_DRAFT_EXAMPLES = 5;
export const MAX_TRIAGE_DRAFT_PREVIEW = 5;
/**
 * draft_triage_category and save_triage_category wait this long (their ActionDef timeoutMs): a draft reads the
 * picked messages, has Hachi's writer write, tests and previews it; a save reads and checks each new example.
 */
export const TRIAGE_CATEGORY_TIMEOUT_MS = 60_000;
/** A Work message is in a category from this answer on (the highest such; the first of a tie). */
export const TRIAGE_CATEGORY_THRESHOLD = 0.7;
/** The only parent a category has (for now): Work. */
export const TRIAGE_CATEGORY_PARENTS = ["task_work"] as const;

/** One message, by id (the owner's pick: a chat and one of its messages). */
export const triageMessageRef = object({ chatID, messageID });
export type TriageMessageRef = Infer<typeof triageMessageRef>;

/**
 * An example message as the cloud keeps it (sealed): the message, its sender's name, the network, and its
 * text as the classifier reads it. The owner's own data: shown to the owner only.
 */
export const triageCategoryExample = object({
  chatID,
  messageID,
  from: string({ min: 0, max: MAX_TRIAGE_EXAMPLE_FROM }),
  network: string({ min: 0, max: 64 }),
  text: text({ max: MAX_TRIAGE_EXAMPLE_TEXT }),
});
export type TriageCategoryExample = Infer<typeof triageCategoryExample>;

const categoryName = text({ min: 1, max: MAX_TRIAGE_CATEGORY_NAME });
const categorySentence = text({ min: 1, max: MAX_TRIAGE_CATEGORY_SENTENCE });
const categoryCriteria = text({ min: 1, max: MAX_TRIAGE_CATEGORY_CRITERIA });
/**
 * Who wrote a category's sentence and criteria (added 2026-11-20): hachi (the writer's draft, kept as it was)
 * or you (the owner wrote or changed the sentence). Learning's background rewrite only changes Hachi's text; absent: you.
 */
export const TRIAGE_CATEGORY_WRITERS = ["hachi", "you"] as const;
export const triageCategoryWriter = enumOf(TRIAGE_CATEGORY_WRITERS);

/**
 * One of the owner's categories under Work. sentence: what the owner reads is what the classifier gets (in
 * its yes/no question); yes / no: the criteria for true and false. handler null: the owner ("You"). version
 * goes up by one with each save (the labels say which version they were sorted with).
 */
export const triageCategory = object({
  id: triageCategoryID,
  parent: literal("task_work"),
  name: categoryName,
  sentence: categorySentence,
  yes: categoryCriteria,
  no: categoryCriteria,
  examples: object({ yes: array(triageCategoryExample, { max: MAX_TRIAGE_CATEGORY_EXAMPLES }), no: array(triageCategoryExample, { max: MAX_TRIAGE_CATEGORY_EXAMPLES }) }),
  handler: nullable(triageHandler),
  enabled: boolean(),
  version: integer({ min: 1, max: Number.MAX_SAFE_INTEGER }),
  written: optional(triageCategoryWriter),
  createdAt: isoDateTime(),
  updatedAt: isoDateTime(),
});
export type TriageCategory = Infer<typeof triageCategory>;

/** list_triage_categories' item: the category, and how many chats it caught in the last 7 days. */
export const triageCategoryItem = object({ ...triageCategory.shape, caughtWeek: integer({ min: 0, max: 1_000_000 }) });
export type TriageCategoryItem = Infer<typeof triageCategoryItem>;

/**
 * save_triage_category: a new category (no id) or a change to one (its id). The examples are picked messages:
 * the cloud reads each one again and keeps its text only when the classifier says it does not try to
 * instruct an AI. Name, sentence, yes and no are made one line (like the rules). version (optional): the
 * version the change was made from; the category is at another one now (learning changed it meanwhile)
 * and nothing is saved (CONFLICT). A handler the category already has is kept even when its agent is no
 * longer allowed (the category can still be turned off or on).
 */
export const triageCategorySave = object({
  id: optional(triageCategoryID),
  name: categoryName,
  sentence: categorySentence,
  yes: categoryCriteria,
  no: categoryCriteria,
  examples: object({ yes: array(triageMessageRef, { min: 0, max: MAX_TRIAGE_CATEGORY_EXAMPLES }), no: array(triageMessageRef, { max: MAX_TRIAGE_CATEGORY_EXAMPLES }) }),
  handler: nullable(triageHandler),
  enabled: optional(boolean()),
  version: optional(integer({ min: 1, max: Number.MAX_SAFE_INTEGER })),
  written: optional(triageCategoryWriter),
});
export type TriageCategorySave = Infer<typeof triageCategorySave>;

/** draft_triage_category's params: the messages that are (and are not) it, and what the owner wrote themselves, if anything. */
export const triageCategoryDraftParams = object({
  /** None (added 2026-11-22, task #114): the owner's words alone (name and sentence required); the preview is the whole answer. */
  yes: array(triageMessageRef, { min: 0, max: MAX_TRIAGE_DRAFT_EXAMPLES }),
  no: optional(array(triageMessageRef, { max: MAX_TRIAGE_DRAFT_EXAMPLES })),
  name: optional(categoryName),
  sentence: optional(categorySentence),
  id: optional(triageCategoryID),
  /** false (added 2026-11-22, task #114: no AI rewrite): Hachi's writer is not asked; the owner's name and sentence as they are. */
  writer: optional(boolean()),
});
export type TriageCategoryDraftParams = Infer<typeof triageCategoryDraftParams>;

/** Who wrote a draft: Hachi (the writer), or no one (no writer: the owner writes the name and sentence). */
export const TRIAGE_DRAFT_WRITERS = ["hachi", "none"] as const;

/**
 * draft_triage_category's answer: the draft (name and sentence may be empty when no one wrote them), how the
 * draft did on the picked messages (yes caught, no wrongly caught, rewrites made), and other recent Work
 * messages it would catch (best first).
 */
export const triageCategoryDraft = object({
  draft: object({
    name: text({ max: MAX_TRIAGE_CATEGORY_NAME }),
    sentence: text({ max: MAX_TRIAGE_CATEGORY_SENTENCE }),
    yes: text({ max: MAX_TRIAGE_CATEGORY_CRITERIA }),
    no: text({ max: MAX_TRIAGE_CATEGORY_CRITERIA }),
    examples: object({ yes: array(triageMessageRef, { max: MAX_TRIAGE_DRAFT_EXAMPLES * 2 }), no: array(triageMessageRef, { max: MAX_TRIAGE_DRAFT_EXAMPLES * 2 }) }),
  }),
  test: object({
    yesCaught: integer({ min: 0, max: 100 }),
    yesTotal: integer({ min: 0, max: 100 }),
    noWrong: integer({ min: 0, max: 100 }),
    noTotal: integer({ min: 0, max: 100 }),
    rewrites: integer({ min: 0, max: 10 }),
  }),
  preview: array(object({ chatID, messageID, p: number({ min: 0, max: 1 }) }), { max: MAX_TRIAGE_DRAFT_PREVIEW }),
  writer: enumOf(TRIAGE_DRAFT_WRITERS),
});
export type TriageCategoryDraft = Infer<typeof triageCategoryDraft>;
