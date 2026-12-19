// Task #483 (2026-12-14, the decisions of task #481): who may do what in a workspace. THE ONE PLACE.
//
// The rule is open by default: a person of a workspace does everything, unless there is a clear reason not to. There are
// three reasons, and so three needs:
//
// - "send": it speaks for the company to a person outside it (a message, an email, approving what an agent sends, a live
//   hand on a browser signed in as the Owner). A Guest has none.
// - "use": it goes through an account somebody else is signed in to (picking Google spreadsheets: the picker shows that
//   account's files; signing Hachi's browser in to a website: the Owner's other sites are open in it). A Guest has none.
// - "own": it is the Owner's alone. Five kinds (OwnWhy), one of them the App Store's:
//     outside       what lets something outside read the company's data: agents from outside, Raft, Manus, the computers
//                   and the keys
//     disconnect    ending or replacing an account everyone here uses (a chat app, Gmail, Google, DocuSign, a website). Who
//                   connected it may too (actions.ts orConnector, connected-by.ts): the room asks that, not a role
//     billing       the plan, a redeem code, a payment, starting the company's machine
//     people        who is in the workspace (inviting, removing, a Guest's end), and its name
//     irreversible  what cannot be undone and takes something from the whole company at once (Remove Hachi, Forget
//                   everything, turning Hachi off)
//     consent       whether Hachi may send the workspace's data to AI services (Apple 5.1.2(i): the Owner is asked)
//
// Connecting an account INTO the workspace (a chat app, Gmail, Google's tools, DocuSign, signing in again) needs nothing
// (2026-12-15, task #491): the other service has checked the password, and it can be disconnected.
//
// A role is a set of needs (ROLE_NEEDS), and `can` is the one question. An action says its need on its own definition
// (protocol actions.ts `needs`, `why`); a Worker route and a page ask `can` with the need and say why. Nothing else in the
// cloud or the web compares a role's name: test/permissions.test.ts and cloud/test/policy.test.ts hold that.
//
// What is NOT here, because it is no role rule: what is a person's own (their Main's chat with Hachi, their own skills,
// their own MEMORY.md; a Guest has no Main of their own on the company's machine: hasOwnMain), the plan (what a plan has),
// and what a workspace's state shows (the company's machine or not). Customers cannot change any of this: the roles are fixed.
import { ACTIONS, type ActionName } from "./actions.ts";
import type { TeamRole } from "./team.ts";

/** Why a person may be refused: it sends for the company, it uses somebody else's sign-in, or it is the Owner's alone. */
export type Need = "send" | "use" | "own";
export const NEEDS: readonly Need[] = ["send", "use", "own"];

/** Which kind of the Owner's alone an "own" is (the refusal and the page's line say it). */
export type OwnWhy = "outside" | "disconnect" | "billing" | "people" | "irreversible" | "consent";
export const OWN_WHYS: readonly OwnWhy[] = ["outside", "disconnect", "billing", "people", "irreversible", "consent"];

/** What an action's definition says (actions.ts): a need, or one worked out from the raw params (null: none for these). */
export type ActionNeeds = Need | ((params: Record<string, unknown>) => Need | null);

/** Each role's needs. A new role is one line here. */
export const ROLE_NEEDS: Readonly<Record<TeamRole, readonly Need[]>> = {
  guest: [],
  member: ["send", "use"],
  owner: ["send", "use", "own"],
};

/** THE question: may a person with `role` do what needs `need`? No need: everyone may. */
export const can = (role: TeamRole, need: Need | null | undefined): boolean => !need || ROLE_NEEDS[role].includes(need);

/** What running `action` with these raw params needs (null: nothing, every person may). */
export function actionNeed(action: ActionName, params?: unknown): Need | null {
  const needs = (ACTIONS[action] as { needs?: ActionNeeds }).needs;
  if (!needs) return null;
  if (typeof needs !== "function") return needs;
  return needs(params && typeof params === "object" ? (params as Record<string, unknown>) : {});
}

/** Which kind of the Owner's alone `action` is, when it needs "own" (its definition's `why`). */
export const actionWhy = (action: ActionName): OwnWhy | undefined => (ACTIONS[action] as { why?: OwnWhy }).why;

/** Whether who connected the account `action` ends runs it too, whatever their role (the room keeps who: connected-by.ts). */
export const connectorMay = (action: ActionName): boolean => (ACTIONS[action] as { orConnector?: true }).orConnector === true;

/** May a person with `role` run `action` with these raw params? */
export const canAct = (role: TeamRole, action: ActionName, params?: unknown): boolean => can(role, actionNeed(action, params));

/**
 * What the cloud tells a person it refuses, one sentence a reason (the pages show their own words for the same keys,
 * web i18n permissions.ts). No route and no action writes a refusal of its own.
 */
export const REFUSAL = {
  send: "A Guest cannot send. The Owner or a Member sends it.",
  use: "A Guest cannot do this. The Owner or a Member does it.",
  own: {
    outside: "Only the Owner connects agents and computers.",
    disconnect: "Only the Owner and the person who connected it can disconnect it.",
    billing: "Only the Owner manages billing.",
    people: "Only the Owner manages people.",
    irreversible: "Only the Owner can do this. It cannot be undone.",
    consent: "Only the Owner can allow this.",
  },
} as const satisfies { send: string; use: string; own: Record<OwnWhy, string> };

/** The refusal's sentence for a need (and, for "own", its kind). */
export const refusalFor = (need: Need, why?: OwnWhy): string => (need === "own" ? REFUSAL.own[why ?? "outside"] : REFUSAL[need]);

/** The key a page shows its own words by: "send", "use", or "own.<why>". */
export type RefusalKey = "send" | "use" | `own.${OwnWhy}`;
export const refusalKey = (need: Need, why?: OwnWhy): RefusalKey => (need === "own" ? `own.${why ?? "outside"}` : need);

/**
 * The rows of "What each role can do" (Settings > Team), in order: what needs nothing, what needs "send", "use",
 * "own". A page draws a row's cell with `can(role, row)`, so the table is this file and nothing else.
 */
export const ROLE_TABLE_ROWS: readonly (Need | null)[] = [null, "send", "use", "own"];
/** The table's columns, least to most. */
export const ROLE_TABLE_ROLES: readonly TeamRole[] = ["guest", "member", "owner"];

// ---- What is no permission, but was asked by a role's name: said here so no other file names a role. ----

/** Whether a person with `role` has a Main of their own where the company's machine runs Hachi (a Guest has none). */
export const hasOwnMain = (role: TeamRole): boolean => role !== "guest";
/** Whether `role` is the Owner's: their Main is the workspace's first one ("main"), and their account holds the connections. */
export const isOwnerRole = (role: TeamRole): boolean => role === "owner";
/** Whether `role` is a Guest's: access with an end time. */
export const isGuestRole = (role: TeamRole): boolean => role === "guest";
