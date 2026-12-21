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
// unknown. And a chat triage would hand to an agent waits draftDelayMin minutes first (0, 5 or 10; absent:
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
//
// Dynamic delegation v2 (HAC-118, added 2026-12-03): the four kinds stop deciding who gets a message. One Jev call per new
// message picks the helper row that gets it (triageHelper: You, Hachi, each pup, each external agent with a "what it does"
// line, each category's helper) and answers noise yes/no, needs-a-reply yes/no, urgency and inject in the same call. The top
// pick wins (no bar since:#28, 2026-12-20); Sensitivity (triageRouting.noise) moves the noise bar
// (triageRouting.personal is kept so older apps still parse, and does nothing). Overrides (an app, a
// person or group chat, an email sender -> a helper or Noise) win over sorting; the old pins are Overrides with the same ids.
// New owner-only actions: get/set_triage_routing, list_triage_routes (triageRouteView = the v1 view + to/noise/reply),
// list_triage_overrides, save_triage_override (Send to… with `now`), delete_triage_override, set_triage_noise (Not noise);
// /live `triage_route` (sent before the v1 `triage` frame for the same change) and triage_taught "routing". Every v1 result
// and frame keeps its exact shape (older pages and the shipped iPhone app parse strictly): new data travels only in the new
// actions and the new frame; save_triage_category gains the optional param `to`. isRoutableAgent is the one rule for which
// external agents can be helpers (cloud, web and iPhone).
//
// Categories are the only way to an agent (HAC-118 rework, chalk 2026-12-03): an external agent gets messages from Auto-sort
// only as the helper of a category (save_triage_category `to`); external agents are no longer rows of their own. The cloud
// carries every stored agent row over to a category handled by that agent once (no Jev call; routing.agents is then [], a
// legacy field the cloud always answers empty and set_triage_routing ignores). MAX_TRIAGE_CATEGORIES is 12 (was 6), and
// TRIAGE_CATEGORY_PRESETS are the quick-fill examples of a new category (English: what the classifier reads).
//
// New people (HAC-118 phase 2, chalk 2026-12-03; task #26, 2026-12-16): no gate for Hachi and pups any more. A message
// from someone the owner never wrote to goes to Hachi or a pup like any other, as a restricted hand-off (restricted-tier.ts);
// suspicious still wins. An external agent (a Raft or MCP agent: kind agent) cannot be tiered, so a stranger's message whose
// helper is one is never handed over automatically (reason "stranger", it stays with the owner; Send to… still hands it over).
// triageRouting.newPeople ("Let new people through") is gone: still accepted from an older app, ignored, never answered.
// A chat whose newest route says "stranger" (a stranger's message for an external agent, or Outlook mail on dev; never handed
// over automatically) got an older app's "Auto-delegate?"
// ✓ / ✕: approve_triage_person (the person counts as known from now on, not an Override, and this chat goes to the helper
// Auto-sort picked through Send to…'s path: sendToCheck, SEND_TO_DELAY_MS, delete_triage_approval its Undo) or
// save_triage_override {chatID, to: you, now: true, keep: true} (Keep with me: the chat's own hand-off, if any, is left alone;
// in a group the Override is the whole group's, as every chat Override is: the ✕ says so there).
import { array, boolean, discriminated, enumOf, integer, isoDateTime, literal, nullable, number, object, optional, refine, string, text, type Infer, type Schema } from "./schema.ts";
import { chatID, messageID } from "./model.ts";
import { raftAgentID } from "./drafts.ts";
import { raftChannel } from "./delegations.ts";
import { pupID } from "./pup-ref.ts";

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
 * stranger (not a known sender, and its helper an external agent: Hachi and pups get a stranger's message as a restricted
 * hand-off, task #26; or Outlook mail on dev), suspicious (the message tries to instruct an agent), no_agent (no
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

/** What a /live `triage_taught` says changed: the pins (and v2 Overrides), the rules, (added 2026-11-19) the categories or (v2, HAC-118) the routing (the page reads them again). */
export const TRIAGE_TAUGHT = ["pins", "rules", "categories", "routing"] as const;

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

// ------------------------------------------------------------------ v2 (HAC-118): helpers (Block A: before triageCategorySave uses triageHelper)
const youHelper = object({ kind: literal("you") });
/** Hachi's own agent (Hachi Main), resolved at hand-off. */
const hachiHelper = object({ kind: literal("hachi") });
const pupHelper = object({ kind: literal("pup"), pup: pupID });
/** A Raft or MCP agent of the owner's; never Hachi's own id (Hachi has its own row). */
const agentHelper = object({ kind: literal("agent"), agentID: raftAgentID, channel: optional(raftChannel) });
const noiseTarget = object({ kind: literal("noise") });
/** Who a message goes to (v2): the owner, Hachi, one of its pups, or an external agent. */
export const triageHelper = discriminated("kind", { you: youHelper, hachi: hachiHelper, pup: pupHelper, agent: agentHelper });
export type TriageHelper = Infer<typeof triageHelper>;
/** Where an Override sends a sender: a helper, or Noise (kept for the old Noise pins). */
export const triageOverrideTo = discriminated("kind", { you: youHelper, hachi: hachiHelper, pup: pupHelper, agent: agentHelper, noise: noiseTarget });
export type TriageOverrideTo = Infer<typeof triageOverrideTo>;
/**
 * The agent providers that can be a sort row (one rule for cloud, web and iPhone): the external agents supported today
 * (Raft, Grok Bot, Hermes Agent). Never Hachi's own agent (Hachi has its own row); no other MCP provider.
 */
export const ROUTABLE_PROVIDERS = ["raft", "grok", "hermes"] as const;
/** An agent of the owner's that can be a sort row: a Raft agent (no provider) or a ROUTABLE_PROVIDERS one. */
export const isRoutableAgent = (a: { provider?: string | null }): boolean => !a.provider || (ROUTABLE_PROVIDERS as readonly string[]).includes(a.provider);

/** The minutes a chat may wait before triage hands it to an agent (draftDelayMin). */
export const TRIAGE_DRAFT_DELAYS = [0, 5, 10] as const;
export type TriageDraftDelay = (typeof TRIAGE_DRAFT_DELAYS)[number];
/** The wait when the setting names none. */
export const DEFAULT_TRIAGE_DRAFT_DELAY_MIN: TriageDraftDelay = 5;
/** A choice until 2026-12-16 (task #502): a setting kept from then and a page open since then still carry it. Read as 10 (draftDelayOf). */
const OLD_TRIAGE_DRAFT_DELAY = 30;
export const triageDraftDelay = refine(integer({ min: 0, max: 30 }), (v) => ((TRIAGE_DRAFT_DELAYS as readonly number[]).includes(v) || v === OLD_TRIAGE_DRAFT_DELAY ? null : "must be 0, 5 or 10")) as Schema<TriageDraftDelay | typeof OLD_TRIAGE_DRAFT_DELAY>;
/** The wait a setting means: the default when it names none, and 10 for the old 30. */
export const draftDelayOf = (s: { draftDelayMin?: TriageDraftDelay | typeof OLD_TRIAGE_DRAFT_DELAY }): TriageDraftDelay => (s.draftDelayMin === OLD_TRIAGE_DRAFT_DELAY ? 10 : (s.draftDelayMin ?? DEFAULT_TRIAGE_DRAFT_DELAY_MIN));

/**
 * The owner's setting. Work and (since 2026-11-16) personal and info may have an agent; noise is always hidden
 * (null). draftDelayMin (added 2026-11-17): minutes a chat waits before it is handed over (0: at once;
 * absent: DEFAULT_TRIAGE_DRAFT_DELAY_MIN; read it with draftDelayOf). The cloud leaves it out when it is 5: apps from before
 * 2026-12-16 (iPhone 1.0.3) know 0, 10 and 30 alone and drop the whole setting for any other number.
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
 * nothing). Since 2026-12-03 no plan needs it (Free sorts 100 a day with Hachi's key: plans.ts PLAN_OWN_SORTING_KEY). set_triage_key keeps it sealed in the cloud, checked first with one
 * call to Jev; nothing ever sends it back. get_triage_key / set_triage_key answer whether one is set (`set`) and whether the
 * account's plan needs one to sort at all (`needed`: a plan in PLAN_OWN_SORTING_KEY; none today).
 */
export const TRIAGE_KEY_MAX = 512;
export const triageOwnKey = string({ min: 8, max: TRIAGE_KEY_MAX, pattern: /^[\x21-\x7e]+$/, format: "api-key" });
export const triageKeyState = object({ set: boolean(), needed: boolean() });
export type TriageKeyState = Infer<typeof triageKeyState>;

// ------------------------------------------------------------------ custom categories under Work (2026-11-19)

/** Categories an owner may have, all under Work (one level). 12 since 2026-12-03 (HAC-118 rework: agents come only through categories). */
export const MAX_TRIAGE_CATEGORIES = 12;
/** A category's name, sentence ("what is it"), and each of its criteria (yes, no), at most. */
export const MAX_TRIAGE_CATEGORY_NAME = 40;
export const MAX_TRIAGE_CATEGORY_SENTENCE = 200;
/**:#29: how many external agents may have a "what it handles" line. */
export const MAX_TRIAGE_AGENTS_ABOUT = 20;
/**
 * An external agent's "what it handles" line, at most (:#29; the categories it took over, joined, are cut to it).
 * Also the legacy agent row's line (HAC-118), the same 500.
 */
export const MAX_TRIAGE_AGENT_ABOUT = 500;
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
 * The page waits this long (and a little more) for draft_triage_category and save_triage_category: a draft reads the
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
  /**
   * v2 (HAC-118): the category's helper (You, Hachi, a pup or an external agent). Kept by the cloud beside the category (the
   * category itself is unchanged); `handler` is then set from it for older apps. Absent (an older app): the helper follows `handler`.
   */
  to: optional(triageHelper),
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
  /**
   *:#29: preview an external agent's "what it handles" line instead of a category: `about` is the line (it stands
   * for name and sentence), and the test asks the route question with that agent's row carrying it. No writer is asked.
   */
  agentID: optional(raftAgentID),
  about: optional(text({ min: 1, max: MAX_TRIAGE_AGENT_ABOUT })),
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

// ------------------------------------------------------------------ v2 (HAC-118): routing, routes, Overrides (Block B)

/** The Sensitivity settings (Personal and Noise): Normal is the bench's setting. */
export const TRIAGE_SENSITIVITIES = ["low", "normal", "high"] as const;
export type TriageSensitivity = (typeof TRIAGE_SENSITIVITIES)[number];
export const triageSensitivity = enumOf(TRIAGE_SENSITIVITIES);
/** Noise when Jev's noise answer >= the bar (higher sensitivity = lower bar = more noise). Normal = 0.5, the default. */
export const TRIAGE_NOISE_BAR: Record<TriageSensitivity, number> = { low: 0.8, normal: 0.5, high: 0.3 };
/**
 * Task #395 (chalk 2026-12-09: "if it shows as like ads in google it should be noise", other newsletters Info): a Gmail
 * message's noise bar follows the tab Gmail put it in (its thread's mailCategory). Promotions, Gmail's ads tab: always Noise
 * (0 at every setting; chalk 2026-12-09, card cddc3040: "Always Noise", welcomes and product updates from the owner's tools
 * too), unless the sender is someone the owner knows (the gate) or an Override says otherwise. Any other tab: higher, so only
 * a clear ad or sale is Noise there, and a newsletter or announcement stays in Info. No tab (a chat app, a connector from
 * before gmail-folders.v1): TRIAGE_NOISE_BAR. The owner's 773 chats (sort-bench-395, Normal, with the v13 noise text): junk
 * caught 186 of 198 (was 191; out: newsletters outside Promotions), messages wrongly in Noise 19 of 520 (was 22; 7 of them
 * Promotions welcomes and product news, Noise by the owner's choice).
 */
export const TRIAGE_NOISE_BAR_PROMOTIONS: Record<TriageSensitivity, number> = { low: 0, normal: 0, high: 0 };
/** Task #395: the noise bar of a Gmail message in any tab but Promotions (TRIAGE_NOISE_BAR_PROMOTIONS). */
export const TRIAGE_NOISE_BAR_OTHER_TABS: Record<TriageSensitivity, number> = { low: 0.85, normal: 0.7, high: 0.5 };
/**
 * The noise bar for a message: by its Gmail tab when it has one (a Gmail thread's mailCategory: "promotions" or any other
 * tab), else TRIAGE_NOISE_BAR (task #395). A plain string, so main (no mail.ts yet) and dev share it.
 */
export function triageNoiseBar(sensitivity: TriageSensitivity, mailCategory?: string | null): number {
  if (!mailCategory) return TRIAGE_NOISE_BAR[sensitivity];
  return (mailCategory === "promotions" ? TRIAGE_NOISE_BAR_PROMOTIONS : TRIAGE_NOISE_BAR_OTHER_TABS)[sensitivity];
}
/** Needs a reply when Jev's reply answer >= this (no setting). */
export const TRIAGE_REPLY_BAR = 0.5;

/**
 * Legacy (HAC-118 rework, 2026-12-03): external agent rows at most, and the most a row's "what it does" line may be. Agents are
 * no longer rows: the cloud answers `agents: []` and ignores the rows a page sends (kept so older pages still parse and send).
 */
export const MAX_TRIAGE_AGENT_ROWS = 8;
/** Legacy: an external agent's row as an earlier v2 build kept it (the cloud carries each over to a category, then keeps none). */
export const triageAgentRow = object({ agentID: raftAgentID, channel: optional(raftChannel), about: text({ min: 1, max: MAX_TRIAGE_AGENT_ABOUT }) });
export type TriageAgentRow = Infer<typeof triageAgentRow>;
/**
 * get/set_triage_routing (triageSettings keeps enabled and draftDelayMin). agents: legacy, always [] from the cloud; rows sent are
 * ignored (never refused): an agent gets messages through a category it handles.
 */
export const triageRouting = object({
  agents: array(triageAgentRow, { max: MAX_TRIAGE_AGENT_ROWS }),
  /** Legacy (:#28, 2026-12-20): does nothing; the top pick always wins. Kept so older apps still parse. */
  personal: triageSensitivity,
  noise: triageSensitivity,
  /**
   * Gone (task #26, 2026-12-16): was "Let new people through". Kept optional only so an older app's set_triage_routing that
   * sends it still parses; the cloud ignores it and never answers it (a stranger's message goes to Hachi or a pup restricted,
   * and never to an external agent).
   */
  newPeople: optional(boolean()),
});
export type TriageRouting = Infer<typeof triageRouting>;
/** newPeople never set (gone: task #26). */
export const DEFAULT_TRIAGE_ROUTING: TriageRouting = Object.freeze({ agents: [], personal: "normal", noise: "normal" }) as TriageRouting;
export const triageRoutingView = object({
  ...triageRouting.shape,
  /**
   * Each category's helper as it acts on this plan (read only here; save_triage_category `to` sets it). A stored hachi/pup
   * reads as you while `hachi` is false; the stored value comes back on upgrade.
   */
  categories: array(object({ id: triageCategoryID, to: triageHelper }), { max: MAX_TRIAGE_CATEGORIES }),
  /** The plan has Hachi's agent (Pro and up), it is on and allowed: the Hachi row exists. */
  hachi: boolean(),
  /** Pups are on and `hachi`: each pup is a row. */
  pups: boolean(),
  /**
   *:#29: each external agent's "what it handles" line (set_triage_agent_about); one with a line is a row of the
   * route question (its messages go to it, in `channel` for a Raft agent). Absent from an older cloud.
   */
  agentAbouts: optional(array(object({ agentID: raftAgentID, about: text({ min: 1, max: MAX_TRIAGE_AGENT_ABOUT }), channel: optional(raftChannel) }), { max: MAX_TRIAGE_AGENTS_ABOUT })),
});
export type TriageRoutingView = Infer<typeof triageRoutingView>;

/** set_triage_agent_about: an external agent's line (empty: none, so it is no row); channel: where a Raft agent gets them. */
export const triageAgentAboutSave = object({ agentID: raftAgentID, about: text({ max: MAX_TRIAGE_AGENT_ABOUT }), channel: optional(raftChannel) });
export type TriageAgentAboutSave = Infer<typeof triageAgentAboutSave>;

/**
 * A new category's quick-fill examples (HAC-118 rework, 2026-12-03; one list for the cloud and the clients): tapping one fills
 * Name and "What it filters for". `line` is what the classifier reads, English whatever the page's language; `name` the
 * English name the cloud gives a category it carries over from an agent row that said exactly `line` (the external agent
 * rows' presets had these lines).
 */
export const TRIAGE_CATEGORY_PRESETS = [
  { id: "replies", name: "Work replies", line: "Replies to work messages: clients, colleagues and partners who expect an answer." },
  { id: "scheduling", name: "Scheduling", line: "Scheduling: meeting requests, rescheduling and calendar questions." },
  { id: "support", name: "Customer support", line: "Customer support: questions and problems from customers about the product or an order." },
  { id: "sales", name: "Sales and leads", line: "Sales and leads: new prospects, pricing questions and follow-ups on offers." },
  { id: "money", name: "Invoices and payments", line: "Invoices and payments: bills, receipts, payment reminders and questions about money owed." },
] as const;
export type TriageCategoryPreset = (typeof TRIAGE_CATEGORY_PRESETS)[number];

/** A chat's v2 view (list_triage_routes, set_triage_noise): the v1 view plus where it went, noise, and whether it needs a reply. */
export const triageRouteView = object({
  ...triageView.shape,
  /** The helper the newest message went to (You included). Absent: no verdict and no Override (Jev failed). */
  to: optional(triageHelper),
  noise: boolean(),
  /** Needs a reply from the owner (For You) or only a look (Info). Absent: unknown (treated as For You). */
  reply: optional(boolean()),
});
export type TriageRouteView = Infer<typeof triageRouteView>;
/** The /live `triage_route` frame's fields (web.ts). */
export const triageRouteLiveFields = { ...triageLiveFields, to: optional(triageHelper), noise: boolean(), reply: optional(boolean()) };

/** An app's key for app Overrides (appKeyOf). */
export const triageAppKey = string({ min: 1, max: 40, pattern: /^[a-z0-9]+$/ });
const APP_ALIASES: Record<string, string> = { twitter: "x", xtwitter: "x", twitterx: "x", facebookmessenger: "messenger", fbmessenger: "messenger", googlemessage: "googlemessages" };
/** A chat's network as an app key (one function for cloud and clients); a Gmail chat's key is "gmail". */
export function appKeyOf(network: string): string {
  const k = network.toLowerCase().replace(/[^a-z0-9]+/g, "").slice(0, 40);
  return APP_ALIASES[k] ?? (k || "app");
}

/** What an Override matches: an app (every chat of it), a chat (a person's 1:1 chat or a whole group), an email sender (DMARC passed). */
export const TRIAGE_OVERRIDE_KINDS = ["app", "chat", "email"] as const;
export type TriageOverrideKind = (typeof TRIAGE_OVERRIDE_KINDS)[number];
/** An Override (v2: the old pins are Overrides with the same ids): who it matches and where it sends them. */
export const triageOverride = object({
  /** The pin id scheme: HMAC(kind, match). */
  id: triagePin.shape.id,
  kind: enumOf(TRIAGE_OVERRIDE_KINDS),
  group: optional(boolean()),
  /** An app key, a chat id, or a lower-cased email address. */
  match: string({ min: 1, max: 1024 }),
  name: string({ min: 0, max: 200 }),
  to: triageOverrideTo,
  at: isoDateTime(),
});
export type TriageOverride = Infer<typeof triageOverride>;
/**
 * save_triage_override: exactly one of id (change `to`), app, chatID (the cloud reads who: a Gmail thread's newest inbound
 * sender, else the chat).
 */
export const triageOverrideSave = object({
  id: optional(triagePin.shape.id),
  app: optional(triageAppKey),
  /** With app only: the app's name as the owner sees it. */
  name: optional(text({ min: 1, max: 200 })),
  chatID: optional(chatID),
  /** With chatID only: the sender the page showed (as set_triage_label's expect). */
  expect: optional(triagePinTarget),
  /** With chatID: also hand this chat to `to` (Send to…) after SEND_TO_DELAY_MS. Default false. */
  now: optional(boolean()),
  /** With chatID: this chat only, no Override kept (a Gmail thread with no sender to match). Needs now. */
  only: optional(boolean()),
  /**
   * Phase 2 (D2, the Auto-delegate? ✕): with chatID, now and to you: the chat moves to You and the Override is kept, but its
   * own hand-off (a request or delegation open, a hand-off waiting) is left as it is. Default false (Send to… You cancels the
   * chat's automatic requests and waits).
   */
  keep: optional(boolean()),
  to: triageOverrideTo,
});
export type TriageOverrideSave = Infer<typeof triageOverrideSave>;
/** save_triage_override's cross-field rule (its ActionDef check): null when the params are well formed. */
export function triageOverrideSaveProblem(p: TriageOverrideSave): string | null {
  const n = (p.id !== undefined ? 1 : 0) + (p.app !== undefined ? 1 : 0) + (p.chatID !== undefined ? 1 : 0);
  if (n !== 1) return "exactly one of id, app or chatID";
  if (p.name !== undefined && p.app === undefined) return "name goes only with app";
  if (p.chatID === undefined && (p.expect !== undefined || p.now !== undefined || p.only !== undefined || p.keep !== undefined)) return "expect, now, only and keep go only with chatID";
  if (p.only && (p.now !== true || p.to.kind === "you" || p.to.kind === "noise")) return "only needs now: true and a helper";
  if (p.keep && (p.now !== true || p.to.kind !== "you")) return "keep needs now: true and to you";
  return null;
}
/** Why Send to… did not schedule a hand-off (the chat's row says it). */
export const TRIAGE_SEND_TO_WHY = ["suspicious", "too_long", "unchecked", "no_agent", "busy"] as const;
export type TriageSendToWhy = (typeof TRIAGE_SEND_TO_WHY)[number];
export const triageOverrideSaved = object({
  /** Absent only with `only`, and with Send to… Hachi (no Override kept: triageSendOnceID). */
  override: optional(triageOverride),
  /** The Override this one replaced (the same sender): what Send to…'s Undo puts back. */
  replaced: optional(triageOverride),
  /** With now and a helper `to` (hachi, pup, agent): a hand-off is scheduled. Absent with to you or noise: nothing is handed over, the chat only moves. */
  handed: optional(boolean()),
  /** With now and handed false: why not. */
  why: optional(enumOf(TRIAGE_SEND_TO_WHY)),
});
export type TriageOverrideSaved = Infer<typeof triageOverrideSaved>;
/** Send to…'s Undo window (cloud): the Undo line's 5 s where the chat is (Store noticeMs) plus room for two round trips and the room's queue. */
export const SEND_TO_DELAY_MS = 10_000;
/**
 * Send to… Hachi hands this chat's message to Hachi but keeps no Override (Hachi is never where Auto-sort sends a sender, so
 * a kept one would only act as You). Its Undo is delete_triage_override with this id: one the page and the cloud both work
 * out from the chat (SHA-256 of it, base64url, after a prefix no Override id has: those are 43 characters with none).
 */
export async function triageSendOnceID(chatID: string): Promise<string> {
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(`send-once\u0000${chatID}`)));
  let bin = "";
  for (const b of digest) bin += String.fromCharCode(b);
  return `once_${btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "")}`;
}

// ------------------------------------------------------------------ v2 phase 2 (HAC-118, chalk 2026-12-03): new people

/** Approved people the cloud keeps at most (the newest; sealed in the owner's room). */
export const MAX_TRIAGE_APPROVALS = 1000;
/**
 * A person the owner approved with the chat header's ✓ ("Automatically delegate in the future", approve_triage_person): the
 * gate counts them as known from then on (Auto-sort still picks the helper for each message: not an Override). Keyed as an
 * Override's person: kind chat, match the chat id (a one-to-one chat); kind email, match the lower-cased address (a Gmail
 * sender, matched only when the message's DMARC passed); in a group (kind chat, group true, match the group's chat id) only
 * that member is approved: `sender` is their sender id within the group (the other members stay new people). id: the pin id
 * scheme, HMAC(kind, match[, sender]).
 */
export const triageApproval = object({
  id: triagePin.shape.id,
  kind: enumOf(TRIAGE_PIN_KINDS),
  group: optional(boolean()),
  match: string({ min: 1, max: 1024 }),
  /** With group only: the approved member's sender id in that group. */
  sender: optional(string({ min: 1, max: 1024 })),
  /** What the owner sees: the person's name (a group member's), or the address. */
  name: string({ min: 0, max: 200 }),
  at: isoDateTime(),
});
export type TriageApproval = Infer<typeof triageApproval>;
/** approve_triage_person's params: the chat whose newest route said "stranger", and who the page showed (as save_triage_override's expect). */
export const triageApprove = object({ chatID, expect: optional(triagePinTarget) });
export type TriageApprove = Infer<typeof triageApprove>;
/**
 * approve_triage_person's answer. approval: who is known now. route: the chat's view after it (known true, reason no longer
 * "stranger": absent while the hand-off waits; with why: "suspicious", "too_long" or "no_agent" as that reason, "unchecked"
 * and "busy" as "error"), so the mark goes at once. handed / why: as Send to…'s (triageOverrideSaved): handed true, the chat
 * goes to route.to after SEND_TO_DELAY_MS unless delete_triage_approval (the Undo) comes first; false, why not. false with no
 * why: the chat already had a request or delegation open, which is left as it is (only the person is approved).
 */
export const triageApproved = object({
  approval: triageApproval,
  route: triageRouteView,
  handed: boolean(),
  why: optional(enumOf(TRIAGE_SEND_TO_WHY)),
});
export type TriageApproved = Infer<typeof triageApproved>;
/** delete_triage_approval's answer: whether one was removed, and the chat's view when the Undo of an approve put it back. */
export const triageApprovalDeleted = object({ deleted: boolean(), route: optional(triageRouteView) });
export type TriageApprovalDeleted = Infer<typeof triageApprovalDeleted>;
