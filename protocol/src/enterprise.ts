// Enterprise (task #173, 2026-11-25): no fifth plan, a switch per account, off by default, with an optional end. While it
// is on and its end is still to come, the account's limits and features are Max's (cloud enterprise.ts); the plan the
// operator keeps for it is untouched. Features of Enterprise's own come later and ask the cloud's enterpriseOpen.
import { array, boolean, isoDateTime, nullable, object, optional, string, type Infer } from "./schema.ts";

/**
 * Whether the account is enterprise now, and when that ends (null: no end, or not enterprise). The owner's GET
 * API_ROUTES.enterprise (/api/enterprise), web only; /api/me says nothing of it (older iPhone apps read it strictly).
 */
export const enterpriseView = object({ enterprise: boolean(), endsAt: nullable(isoDateTime()) });
export type EnterpriseView = Infer<typeof enterpriseView>;
/** The operator's POST /fleet/admin/users/<userID>/enterprise: on (endsAt: later than now; absent or null: no end) or off (no endsAt). by: who. */
export const enterpriseSetBody = object({ enterprise: boolean(), endsAt: optional(nullable(isoDateTime())), by: optional(string({ min: 1, max: 64, pattern: /^[\p{L}\p{N} ._@-]+$/u })) });
export type EnterpriseSetBody = Infer<typeof enterpriseSetBody>;
/** Most changes the operator's GET lists. */
export const MAX_ENTERPRISE_CHANGES = 20;
/** One change of the switch: on (with its end; null: none) or off, who made it ("operator" or "operator:<name>") and when. */
export const enterpriseChange = object({ enterprise: boolean(), endsAt: nullable(isoDateTime()), by: string({ min: 1, max: 64 }), at: isoDateTime() });
export type EnterpriseChange = Infer<typeof enterpriseChange>;
/** The operator's GET: whether it counts now, the kept row (endsAt in the past: it ended; nulls: off) and its changes, newest first. */
export const enterpriseAdminView = object({
  enterprise: boolean(),
  endsAt: nullable(isoDateTime()),
  setAt: nullable(isoDateTime()),
  setBy: nullable(string({ min: 1, max: 64 })),
  changes: array(enterpriseChange, { max: MAX_ENTERPRISE_CHANGES }),
});
export type EnterpriseAdminView = Infer<typeof enterpriseAdminView>;
