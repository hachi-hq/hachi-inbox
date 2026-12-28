import { type Infer } from "./schema.ts";
import { MAX_ERROR_MESSAGE_LENGTH } from "./limits.ts";
import { sanitizeLine, truncateText } from "./textutil.ts";
import { ACTIONS, isActionName } from "./actions.ts";
import { ERROR_CODES, LEGACY_ERROR_CODES, errorBody, errorCode, normalizeErrorCode, type ErrorCode } from "./error-schema.ts";

export { ERROR_CODES, LEGACY_ERROR_CODES, errorBody, errorCode, normalizeErrorCode, type ErrorCode };

const STATUS: Record<ErrorCode, number> = {
  OFFLINE: 503,
  CHAT_SERVICE_DOWN: 502,
  NOT_ALLOWED: 403,
  TIMEOUT: 504,
  BAD_PARAMS: 400,
  TOO_LARGE: 413,
  RATE_LIMITED: 429,
  INTERNAL: 500,
  NOT_FOUND: 404,
  UNAUTHENTICATED: 401,
  UNKNOWN_OUTCOME: 502,
  CONFLICT: 409,
  CHAT_SERVICE_UNAUTHORIZED: 502,
  NOT_SUPPORTED: 422,
  // Not a fault of ours or of the upstream: the owner has to sign in there again (task #311: as a 502 one Gmail
  // account that needed reconnecting read as an outage).
  REAUTH_REQUIRED: 424,
  UPSTREAM_DOWN: 502,
};

// OFFLINE means the request was never dispatched; CHAT_SERVICE_DOWN / UPSTREAM_DOWN mean it never reached
// the chat service / Gmail (or a read failed there).
const ALWAYS_RETRYABLE = new Set<ErrorCode>(["OFFLINE", "CHAT_SERVICE_DOWN", "UPSTREAM_DOWN", "RATE_LIMITED"]);
// Safe to retry only for reads: for a write the effect may already have happened.
const RETRYABLE_FOR_READS = new Set<ErrorCode>(["TIMEOUT", "INTERNAL"]);
const LOST_ANSWER = new Set<ErrorCode>(["TIMEOUT", "OFFLINE", "INTERNAL"]);

export type ErrorBody = Infer<typeof errorBody>;

export function isErrorCode(v: unknown): v is ErrorCode {
  return typeof v === "string" && Object.prototype.hasOwnProperty.call(STATUS, v);
}

export function httpStatusForError(code: ErrorCode): number {
  return STATUS[code];
}

/**
 * May the caller retry the same request? For write actions TIMEOUT / INTERNAL / UNKNOWN_OUTCOME
 * are never retryable (the message may already be sent). Without a known read action, TIMEOUT
 * and INTERNAL are treated as unsafe.
 */
export function isRetryable(code: ErrorCode, action?: string): boolean {
  if (ALWAYS_RETRYABLE.has(code)) return true;
  if (!RETRYABLE_FOR_READS.has(code)) return false;
  return action !== undefined && isActionName(action) && !ACTIONS[action].write;
}

/**
 * The cloud calls this when a request was already sent to the connector (a `req` frame went out)
 * and no answer arrived: for writes the outcome is unknown, never "offline" or "timeout".
 */
export function errorAfterDispatch(action: string, code: ErrorCode): ErrorCode {
  const write = !isActionName(action) || ACTIONS[action].write;
  return write && LOST_ANSWER.has(code) ? "UNKNOWN_OUTCOME" : code;
}

/**
 * Task #561: the codes whose message the cloud writes as a sentence for the person who asked, on what the owner asks of an
 * agent (asking for a draft, a task, its test, its webhook, ...): the pages show it as it is. A refusal with nothing to say
 * to a person has its code as its message, and the pages say it in general words. Of every other code (INTERNAL above all)
 * the message is never shown.
 */
const OWNER_SENTENCE_CODES = new Set<string>(["NOT_ALLOWED", "NOT_FOUND", "CONFLICT", "RATE_LIMITED", "NOT_SUPPORTED", "OFFLINE", "UPSTREAM_DOWN"]);
export function ownerSentence(code: string, message: string): string | null {
  return OWNER_SENTENCE_CODES.has(code) && message.trim() && message !== code ? message : null;
}

/** A write the chat's own network refused: the message starts so, then the network's words as they are. The page says it in its own language (web status.ts whyNot). */
export const APP_REFUSED_PREFIX = "The chat app refused it: ";
/** A write to a chat app that is signed out or not connected: the page has its own words for it. */
export const APP_DISCONNECTED_MESSAGE = "This chat app is not connected.";

/** Builds a valid error body, clamping the message to the protocol limit. */
export function makeError(code: ErrorCode, message: string): ErrorBody {
  const clean = sanitizeLine(message, MAX_ERROR_MESSAGE_LENGTH * 2) || code;
  if (clean.length <= MAX_ERROR_MESSAGE_LENGTH) return { code, message: clean };
  return { code, message: truncateText(clean, MAX_ERROR_MESSAGE_LENGTH - 1).text + "…" };
}
