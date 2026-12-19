// Plans (2026-11-21, task #105; prices 2026-12-04): Free, Plus $5, Pro $30 and Max $100 a month, as hachi.im/pricing
// shows them. One per account, kept by the cloud (none kept: the deployment's default, PLAN_DEFAULT: Free on production,
// Pro on dev); set by hand by the operator for now (POST /fleet/admin/users/<userID>/plan), by payments later.
// What a plan changes today: how many chats dynamic delegation sorts a day (PLAN_SORTING_PER_DAY: Free 100, with Hachi's key
// since 2026-12-03, 100 since 2026-12-04). A cloud inbox comes with
// every plan (a Free one is paused after a week without use: the hosting side, task #104). Hachi's own agent and its
// monthly usage come with Pro and Max once that is on main.
import { array, enumOf, integer, isoDateTime, nullable, object, optional, boolean, string, type Infer } from "./schema.ts";
import { m } from "./i18n/plans.ts";

export const PLANS = ["free", "plus", "pro", "max"] as const;
export type Plan = (typeof PLANS)[number];
export const plan = enumOf(PLANS);
export const isPlan = (v: unknown): v is Plan => typeof v === "string" && (PLANS as readonly string[]).includes(v);

export const PLAN_NAMES: Record<Plan, string> = { free: m.free, plus: m.plus, pro: m.pro, max: m.max };
/** Its price a month, in US dollars. */
export const PLAN_PRICE_USD: Record<Plan, number> = { free: 0, plus: 5, pro: 30, max: 100 };
/**
 * Chats dynamic delegation sorts a day; null: no limit of the plan's own (only the classifier's daily safety cap). Free: 100 a
 * day with Hachi's key (2026-12-04 a60093da; 50 from 2026-12-03; from 2026-12-01 it sorted only
 * with the owner's own key). A Free account past its 100 keeps its new chats with the owner until the next day (UTC). Plus: no limit
 * (task #431, 2026-12-09: "we will give plus unlimited sorting for now"; 1,000 a day from 2026-12-04, 500 before).
 */
export const PLAN_SORTING_PER_DAY: Record<Plan, number | null> = { free: 100, plus: null, pro: null, max: null };
/**
 * The owner's usage a month, in US dollars (cloud room-usage.ts: the usage bar, task #61). Pro $30 (2026-12-04,
 *: as much as its price; it was $20 for every plan) and Max $100 (the same thread, 27814304). Free and Plus keep
 * $20: they have no Hachi agent, so only sorting counts there, far below it.
 */
export const PLAN_USAGE_USD: Record<Plan, number> = { free: 20, plus: 20, pro: 30, max: 100 };
/**
 * Task #293: the plans whose sorting runs only with the owner's own Jev key (none set: it sorts nothing). None since
 * 2026-12-03 (decided: Free sorts with Hachi's key, 100 a day since 2026-12-04); the key stays settable, and a plan set here uses it again.
 */
export const PLAN_OWN_SORTING_KEY: Record<Plan, boolean> = { free: false, plus: false, pro: false, max: false };
/**
 * Chat apps an account may connect, email included; null: no limit. Reconnecting one is always allowed. No plan has a limit
 * since 2026-12-01 (decided: Free has none either; it was 3); a plan given one again counts it as before (room.ts chatAppLimit,
 * room-plan.ts: a plan that went down).
 */
export const PLAN_CHAT_APPS: Record<Plan, number | null> = { free: null, plus: null, pro: null, max: null };
/** Agents of the owner's own (Raft agents, Grok Bot, Hermes, any connected over MCP) allowed to read the chats; null: no limit. None since 2026-12-01 (Free's was 1). */
export const PLAN_OWN_AGENTS: Record<Plan, number | null> = { free: null, plus: null, pro: null, max: null };
/**
 * Task #123 (2026-11-23): the plans whose accounts may turn on Hachi's own agent. HAC-207 (founder 2026-12-17): none;
 * Hachi's agent is Enterprise-only, which is not a plan (enterprise.ts; the cloud's hachiAgentOpen takes it apart from the
 * plan, as effectivePlan says Max while Enterprise counts). The pages read /api/me's hachiAgent, never this alone.
 */
export const PLAN_HACHI_AGENT: Record<Plan, boolean> = { free: false, plus: false, pro: false, max: false };

/** What a refusal at a plan's limit says (an error's message: NOT_ALLOWED). */
export function planLimitWords(kind: "apps" | "agents", plan: Plan, limit: number): string {
  const name = PLAN_NAMES[plan];
  return kind === "apps" ? m.appsLimit(name, limit) : m.agentsLimit(name, limit);
}
/** A refusal's message that is a plan's limit (the pages show it as it is, with See plans). It reads the cloud's words, English for now (task #200). */
export const isPlanLimitWords = (m: unknown): boolean => typeof m === "string" && /^Your (Free|Plus|Pro|Max) plan /.test(m);

/**
 * Where the plans are explained. Task #334: they are bought in Settings > Account (billing.ts), where the deployment has
 * billing on; this page stays the explanation (emails, the limits' words).
 */
export const PRICING_PAGE = "https://hachi.im/pricing";

/** The account's profile picture, kept from its Google sign-in: an https link on Google's own picture host, nothing else. */
export const PROFILE_PICTURE_RE = /^https:\/\/lh[3-6]\.googleusercontent\.com\/[A-Za-z0-9/_=.~-]{1,600}$/;
export const profilePicture = string({ min: 10, max: 700, pattern: PROFILE_PICTURE_RE, format: "profile-picture" });
export const isProfilePicture = (v: unknown): v is string => typeof v === "string" && v.length <= 700 && PROFILE_PICTURE_RE.test(v);

/** Where a kept plan came from (2026-11-22): given to a tester, set by hand, or paid for (task #334: Stripe, billing.ts). */
export const PLAN_SOURCES = ["gift", "admin", "paid"] as const;
export type PlanSource = (typeof PLAN_SOURCES)[number];
export const planSource = enumOf(PLAN_SOURCES);

/**
 * The operator sets an account's plan: its source (absent: admin), and when it ends (absent or null: never; it must be
 * later than now). Once it ends, the deployment's default applies again (Free on production).
 */
export const planSetBody = object({ plan, source: optional(planSource), endsAt: optional(nullable(isoDateTime())), by: optional(string({ min: 1, max: 64, pattern: /^[\p{L}\p{N} ._@-]+$/u })) });
/**
 * An account's plan as the operator (and the hosting side, task #104) reads it: the plan that counts now; `stored` false when
 * none counts (none kept, or the kept one ended: the default applies); the kept one's source and end (null: none kept; an
 * end in the past: it ended); and when a person last used the web or the app (their newest session's last use; null: never).
 */
export const accountPlanView = object({
  userID: string({ min: 1, max: 200 }),
  plan,
  stored: boolean(),
  source: nullable(planSource),
  endsAt: nullable(isoDateTime()),
  lastActiveAt: nullable(isoDateTime()),
});
export type AccountPlanView = Infer<typeof accountPlanView>;

// --- Task #121 (HAC-72): a plan that went down. 2026-11-23: what is over the new plan's limits keeps working until
// the owner picks what to keep (nothing new may be added meanwhile; a banner on every page, and an email). No pick in
// PLAN_PICK_DAYS: Hachi keeps the most used (apps: chats with a message in the last 30 days; agents: their work in the last
// 30 days). The rest is paused, never deleted: a paused chat app is signed in but disconnected, its chats read-only; a
// paused agent may not read the chats or get work (hand-offs to it go to the owner). A plan that allows them again brings
// them back at once.
export const PLAN_PICK_DAYS = 7;
/** What a write to a paused chat app answers (hachi-bridged's 409 PAUSED, the connector's own for Gmail): CONFLICT with these words. */
export const APP_PAUSED_MESSAGE = "This chat app is paused: your plan's limit. Keep it, or upgrade, to use it again.";
export const PLAN_USE_DAYS = 30;
/** Most chat apps and agents a pick names (more than any account has). */
export const MAX_PLAN_KEEP = 100;

const keepID = string({ min: 1, max: 256 });
/** One chat app or agent in the pick: `used` is how much it was used in the last 30 days (null: not counted, e.g. the computer is away). */
export const planKeepItem = object({ id: keepID, name: nullable(string({ min: 0, max: 200 })), network: optional(string({ min: 0, max: 64 })), paused: boolean(), used: nullable(integer({ min: 0, max: 1_000_000_000 })) });
export type PlanKeepItem = Infer<typeof planKeepItem>;
/**
 * get_plan_limits and set_plan_keep: the plan, each kind's limit (null: none) and its items, and `over`: what is past a
 * limit now and has to be picked, with the time Hachi picks for the owner (`deadline`). `apps` null: the computer is away.
 */
export const planLimitsView = object({
  plan,
  apps: nullable(object({ limit: nullable(integer({ min: 0, max: 1000 })), items: array(planKeepItem, { max: MAX_PLAN_KEEP }) })),
  agents: object({ limit: nullable(integer({ min: 0, max: 1000 })), items: array(planKeepItem, { max: MAX_PLAN_KEEP }) }),
  over: nullable(object({ since: isoDateTime(), deadline: isoDateTime(), apps: boolean(), agents: boolean() })),
});
export type PlanLimitsView = Infer<typeof planLimitsView>;
/** /api/me's banner: the plan went down and the owner has to pick by `deadline` (absent: nothing to pick). */
export const planOverBanner = object({ deadline: isoDateTime(), apps: boolean(), agents: boolean() });
export type PlanOverBanner = Infer<typeof planOverBanner>;
export const planKeepParams = { accountIDs: array(keepID, { max: MAX_PLAN_KEEP }), agentIDs: array(keepID, { max: MAX_PLAN_KEEP }) };

// --- Task #129 (2026-11-23, way B): redeem codes. The operator makes a code that gives a plan for some days, as a
// gift; the owner types it in Settings > Account, on the web only (an iPhone app may not unlock features with a code: App
// Review 3.1.1). A thing of its own, apart from invite codes (those make an account): an account redeems after it exists.
// Rules: a code never lowers a plan (one below the account's changes nothing); the same plan's end moves later by the
// code's days; a paid plan is never replaced by a code (payments, later). Kept as a keyed hash only, as invite codes are.
export const REDEEM_CODE_LENGTH = 12;
/** A redeem code's characters: the invite codes' (no 0, O, 1, I, L, U, V), so none is mistaken for another. */
export const REDEEM_CODE_ALPHABET = "23456789ABCDEFGHJKMNPQRSTWXYZ";
/** The plans a code may give (Free is no gift). */
export const REDEEM_PLANS = ["plus", "pro", "max"] as const;
export const REDEEM_DAYS_DEFAULT = 90;
export const REDEEM_DAYS_MAX = 730;
export const REDEEM_USES_MAX = 1000;
export const REDEEM_CREATE_MAX = 50;
/** Codes tried per minute by one account; then RATE_LIMITED. */
export const REDEEM_TRIES_PER_MINUTE = 5;
/** The owner's: POST {code} -> redeemResult (API_ROUTES.redeem). */
export const REDEEM_PATH = "/api/me/redeem";
/** The operator's: POST makes codes (redeemCreateBody -> redeemCreated), GET lists them (redeemList). */
export const REDEEM_ADMIN_PATH = "/fleet/admin/redeem-codes";

type RedeemRandom = (n: number) => Uint8Array;
/** A new redeem code, crypto-random, as it is shown: "XXXX-XXXX-XXXX". */
export function generateRedeemCode(random: RedeemRandom = (n) => crypto.getRandomValues(new Uint8Array(n))): string {
  const n = REDEEM_CODE_ALPHABET.length;
  const limit = 256 - (256 % n);
  let out = "";
  while (out.length < REDEEM_CODE_LENGTH)
    for (const b of random(32)) {
      if (b >= limit) continue;
      out += REDEEM_CODE_ALPHABET[b % n];
      if (out.length === REDEEM_CODE_LENGTH) break;
    }
  return `${out.slice(0, 4)}-${out.slice(4, 8)}-${out.slice(8)}`;
}
/** The code's own characters, in any case, with spaces and dashes typed into it gone; null: it cannot be one. */
export function normalizeRedeemCode(input: unknown): string | null {
  if (typeof input !== "string" || input.length > 64) return null;
  const c = input.toUpperCase().replace(/[\s-]+/g, "");
  if (c.length !== REDEEM_CODE_LENGTH) return null;
  for (const ch of c) if (!REDEEM_CODE_ALPHABET.includes(ch)) return null;
  return c;
}

const redeemPlan = enumOf(REDEEM_PLANS);
const redeemNote = string({ min: 0, max: 200 });
/** Make `count` codes (default 1), each for `plan` and `days` (default 90), each good for `uses` accounts (default 1), until `redeemBy` (absent: no last day). */
export const redeemCreateBody = object({
  plan: redeemPlan,
  days: optional(integer({ min: 1, max: REDEEM_DAYS_MAX })),
  uses: optional(integer({ min: 1, max: REDEEM_USES_MAX })),
  count: optional(integer({ min: 1, max: REDEEM_CREATE_MAX })),
  redeemBy: optional(isoDateTime()),
  note: optional(redeemNote),
  by: optional(string({ min: 1, max: 64, pattern: /^[\p{L}\p{N} ._@-]+$/u })),
});
export type RedeemCreateBody = Infer<typeof redeemCreateBody>;
const redeemID = string({ min: 1, max: 40, pattern: /^rdm_[A-Za-z0-9_-]+$/ });
/** A code as the list shows it: its id, never its code. */
export const redeemView = object({
  id: redeemID,
  plan: redeemPlan,
  days: integer({ min: 1, max: REDEEM_DAYS_MAX }),
  uses: integer({ min: 1, max: REDEEM_USES_MAX }),
  used: integer({ min: 0, max: REDEEM_USES_MAX }),
  redeemBy: nullable(isoDateTime()),
  note: nullable(redeemNote),
  createdAt: isoDateTime(),
  createdBy: string({ min: 1, max: 64 }),
});
export type RedeemView = Infer<typeof redeemView>;
/** The codes just made, each shown this once. */
export const redeemCreated = object({ items: array(object({ id: redeemID, code: string({ min: 14, max: 14 }) }), { min: 1, max: REDEEM_CREATE_MAX }) });
export const redeemList = object({ items: array(redeemView, { max: 100_000 }) });
/** What the page sends: what was typed (the cloud takes it as normalizeRedeemCode does). */
export const redeemBody = object({ code: string({ min: 1, max: 64 }) });
/** A redeemed code: the plan the account has now and its new end; `extended`: the same plan, its end moved later. */
export const redeemResult = object({ plan, endsAt: isoDateTime(), extended: boolean() });
export type RedeemResult = Infer<typeof redeemResult>;

/** A code that is no code, used up, past its last day, or one this account used already: which of them is never said (NOT_FOUND). */
export const REDEEM_INVALID_MESSAGE = m.redeemInvalid;
/** A code for a plan below the account's (NOT_ALLOWED): nothing changes, and the code stays unused. */
export function redeemLowerWords(has: Plan, code: Plan): string {
  return m.redeemLower(PLAN_NAMES[has], PLAN_NAMES[code]);
}
/** A paid plan (payments, later) is never replaced by a code (NOT_ALLOWED). */
export const REDEEM_PAID_MESSAGE = m.redeemPaid;
/** The same plan with no end (NOT_ALLOWED): there is nothing to add. */
export const REDEEM_NO_END_MESSAGE = m.redeemNoEnd;
