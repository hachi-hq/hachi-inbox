// Error codes and the error body schema. Kept apart from errors.ts (which needs the action
// catalogue) so actions.ts can use errorBody in result shapes without an import cycle.
import { enumOf, object, string } from "./schema.ts";
import { MAX_ERROR_MESSAGE_LENGTH } from "./limits.ts";

export const ERROR_CODES = [
  "OFFLINE", // connector not connected
  "CHAT_SERVICE_DOWN", // connector up, its chat service (the chat apps engine) unreachable or failing
  "NOT_ALLOWED", // action not in the whitelist, or caller lacks permission
  "TIMEOUT",
  "BAD_PARAMS",
  "TOO_LARGE",
  "RATE_LIMITED",
  "INTERNAL",
  "NOT_FOUND", // chat/message/asset/approval does not exist (the chat service's 404)
  "UNAUTHENTICATED", // no or expired session / device credential
  "UNKNOWN_OUTCOME", // a write was dispatched but its answer was lost: it may or may not have happened
  "CONFLICT", // the target's current state forbids this (e.g. draft_reply when a draft already exists)
  "CHAT_SERVICE_UNAUTHORIZED", // the chat service rejected the connector's token (revoked or expired): the owner must re-authorize, retrying will not help
  "NOT_SUPPORTED", // the chat's network cannot do this (e.g. react on an email thread)
  "REAUTH_REQUIRED", // Google refused the account's refresh token: the owner must reconnect the Gmail account in Settings
  "UPSTREAM_DOWN", // connector up, Gmail (Google) unreachable or failing; the request never reached it, or a read failed there
] as const;
export type ErrorCode = (typeof ERROR_CODES)[number];

/**
 * Old names of codes, still read (2026-11-21): connectors on an older image send them, and the cloud has them in
 * stored rows. Reading maps them to the new name; nothing writes them. Remove once every inbox runs an image
 * that sends the new names and stored rows have aged out.
 */
export const LEGACY_ERROR_CODES = {
  BEEPER_DOWN: "CHAT_SERVICE_DOWN",
  BEEPER_UNAUTHORIZED: "CHAT_SERVICE_UNAUTHORIZED",
} as const satisfies Record<string, ErrorCode>;

export const errorCode = enumOf(ERROR_CODES, { aliases: LEGACY_ERROR_CODES });

/** The code for a stored or received string: a current code as it is, an old name as its new one, else null. */
export function normalizeErrorCode(v: unknown): ErrorCode | null {
  if (typeof v !== "string") return null;
  if ((ERROR_CODES as readonly string[]).includes(v)) return v as ErrorCode;
  return Object.prototype.hasOwnProperty.call(LEGACY_ERROR_CODES, v) ? LEGACY_ERROR_CODES[v as keyof typeof LEGACY_ERROR_CODES] : null;
}
export const errorBody = object({ code: errorCode, message: string({ min: 1, max: MAX_ERROR_MESSAGE_LENGTH }) });
