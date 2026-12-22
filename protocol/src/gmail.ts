// Gmail as a second J-Inbox source (design/gmail-plan.md). The connector reads and writes Gmail
// on the owner's Mac; the cloud only runs "Sign in with Google" and refreshes access tokens with
// the web client secret, storing neither email nor tokens.
//
// Ids: accountID "gmail:<address>", chatID "gmail:<address>:<threadId>" (one thread = one chat),
// message ids are Gmail message ids. Attachments: gmail://<urlencoded address>/<messageId>/<attachmentId>.
// People's photos (task #23, phase 3): gmail://<urlencoded address>/_photo/<32 hex>, an opaque id the connector
// keeps for one photo URL from the owner's Google contacts, "Other contacts" or Workspace directory.
import { integer, object, string, type Infer } from "./schema.ts";

export const GMAIL_NETWORK = "Gmail";
const PREFIX = "gmail:";
const ASSET_PREFIX = "gmail://";

/** An account address as the connector keeps it: lower case (Google addresses are case-insensitive). */
export const GMAIL_ADDRESS_RE = /^[a-z0-9._%+-]{1,64}@[a-z0-9-]{1,63}(?:\.[a-z0-9-]{1,63}){0,8}\.[a-z]{2,63}$/;
/** Gmail thread and message ids (hex today; a little wider to be safe). */
export const GMAIL_ID_RE = /^[A-Za-z0-9]{1,64}$/;
/** Gmail attachment ids (base64url, can be long). */
export const GMAIL_ATTACHMENT_ID_RE = /^[A-Za-z0-9_-]{1,1500}$/;

/** The address in canonical form, or null when it is not a plausible Google account address. */
export function normalizeGmailAddress(raw: unknown): string | null {
  if (typeof raw !== "string" || raw.length > 254) return null;
  const v = raw.trim().toLowerCase();
  return GMAIL_ADDRESS_RE.test(v) ? v : null;
}

function must(email: string): string {
  const v = normalizeGmailAddress(email);
  if (!v) throw new Error("invalid Gmail address");
  return v;
}

export function gmailAccountID(email: string): string {
  return PREFIX + must(email);
}

/** The address of a Gmail accountID, or null. */
export function parseGmailAccountID(id: unknown): string | null {
  if (typeof id !== "string" || !id.startsWith(PREFIX)) return null;
  const email = id.slice(PREFIX.length);
  return normalizeGmailAddress(email) === email ? email : null;
}

export function gmailChatID(email: string, threadId: string): string {
  if (!GMAIL_ID_RE.test(threadId)) throw new Error("invalid Gmail thread id");
  return `${PREFIX}${must(email)}:${threadId}`;
}

/** {email, threadId} of a Gmail chatID, or null. */
export function parseGmailChatID(id: unknown): { email: string; threadId: string } | null {
  if (typeof id !== "string" || !id.startsWith(PREFIX)) return null;
  const rest = id.slice(PREFIX.length);
  const i = rest.lastIndexOf(":");
  if (i < 1) return null;
  const email = rest.slice(0, i);
  const threadId = rest.slice(i + 1);
  return normalizeGmailAddress(email) === email && GMAIL_ID_RE.test(threadId) ? { email, threadId } : null;
}

/** Any id in the Gmail namespace (well-formed or not): never sent to Beeper. */
export function isGmailID(id: unknown): boolean {
  return typeof id === "string" && id.startsWith(PREFIX);
}

export function gmailAssetURL(email: string, messageId: string, attachmentId: string): string {
  if (!GMAIL_ID_RE.test(messageId) || !GMAIL_ATTACHMENT_ID_RE.test(attachmentId)) throw new Error("invalid Gmail attachment");
  return `${ASSET_PREFIX}${encodeURIComponent(must(email))}/${messageId}/${attachmentId}`;
}

export function parseGmailAssetURL(url: unknown): { email: string; messageId: string; attachmentId: string } | null {
  if (typeof url !== "string" || !url.startsWith(ASSET_PREFIX) || url.length > 2048) return null;
  const parts = url.slice(ASSET_PREFIX.length).split("/");
  if (parts.length !== 3) return null;
  let email: string;
  try {
    email = decodeURIComponent(parts[0]!);
  } catch {
    return null;
  }
  const [, messageId, attachmentId] = parts as [string, string, string];
  if (normalizeGmailAddress(email) !== email || !GMAIL_ID_RE.test(messageId) || !GMAIL_ATTACHMENT_ID_RE.test(attachmentId)) return null;
  if (encodeURIComponent(email) !== parts[0]) return null;
  return { email, messageId, attachmentId };
}

/** The middle segment of a person's photo URL: `_` is no Gmail message id character, so it is never an attachment's. */
const PHOTO_SEGMENT = "_photo";
/** A photo's id: 128 bits of a hash of the photo's own Google URL (never of anyone's address), lower-case hex. */
export const GMAIL_PHOTO_ID_RE = /^[0-9a-f]{32}$/;

/**
 * A person's photo for the Gmail account `email` (the owner's own address, as in its accountID): an asset URL like an
 * attachment's (assetUrl takes it, a page and a cloud from before it too), served by get_media from the connector's
 * own copy of the owner's contacts. The id says nothing about whose photo it is.
 */
export function gmailPhotoURL(email: string, id: string): string {
  if (!GMAIL_PHOTO_ID_RE.test(id)) throw new Error("invalid photo id");
  return `${ASSET_PREFIX}${encodeURIComponent(must(email))}/${PHOTO_SEGMENT}/${id}`;
}

export function parseGmailPhotoURL(url: unknown): { email: string; id: string } | null {
  if (typeof url !== "string" || !url.startsWith(ASSET_PREFIX) || url.length > 512) return null;
  const parts = url.slice(ASSET_PREFIX.length).split("/");
  if (parts.length !== 3 || parts[1] !== PHOTO_SEGMENT || !GMAIL_PHOTO_ID_RE.test(parts[2]!)) return null;
  let email: string;
  try {
    email = decodeURIComponent(parts[0]!);
  } catch {
    return null;
  }
  if (normalizeGmailAddress(email) !== email || encodeURIComponent(email) !== parts[0]) return null;
  return { email, id: parts[2]! };
}

// ---- Sign in with Google (cloud) and the token proxy (connector -> cloud) ----

/**
 * Exactly this one: gmail.modify covers read, labels, drafts and send, and says the address (users/me/profile). Asked alone,
 * Google shows no box to tick. With openid and email beside it (until 2026-12-21, task #567) Gmail was a
 * box that starts unticked, and people pressed Continue without it. Do not add a sign-in scope back.
 */
export const GOOGLE_SCOPES = ["https://www.googleapis.com/auth/gmail.modify"] as const;
export const GOOGLE_SCOPE = GOOGLE_SCOPES.join(" ");
export const GMAIL_MODIFY_SCOPE = GOOGLE_SCOPES[0];

/**
 * People's photos (task #23, phase 3), asked for only while the cloud's Worker var GOOGLE_PHOTO_SCOPES is "on" (they must be on
 * the Google consent screen first): the owner's contacts, "Other contacts" (people the owner emailed) and, for a Workspace
 * account, the colleagues' directory. Read only. An account granted Gmail without them works as before.
 */
export const CONTACTS_SCOPE = "https://www.googleapis.com/auth/contacts.readonly";
export const OTHER_CONTACTS_SCOPE = "https://www.googleapis.com/auth/contacts.other.readonly";
export const DIRECTORY_SCOPE = "https://www.googleapis.com/auth/directory.readonly";
export const GOOGLE_PHOTO_SCOPES = [CONTACTS_SCOPE, OTHER_CONTACTS_SCOPE, DIRECTORY_SCOPE] as const;

/** The scope parameter of Sign in with Google: exactly GOOGLE_SCOPE with the switch off. */
export function googleScopeParam(photos: boolean): string {
  return photos ? [...GOOGLE_SCOPES, ...GOOGLE_PHOTO_SCOPES].join(" ") : GOOGLE_SCOPE;
}

/**
 * An account whose grant lacks what everyone's photos need (contacts and Other contacts; the directory is only a Workspace
 * account's, so it is not asked for again). `granted`: the scopes Google says the access token has.
 */
export function lacksPhotoScopes(granted: readonly string[]): boolean {
  return !granted.includes(CONTACTS_SCOPE) || !granted.includes(OTHER_CONTACTS_SCOPE);
}

/**
 * Response headers of POST /google/token while GOOGLE_PHOTO_SCOPES is on (headers, not body fields: a connector from before
 * them checks the body strictly). photos: "on". scope: the scopes Google granted, as its token answer says them.
 */
export const GOOGLE_TOKEN_HEADERS = { photos: "x-hachi-photo-scopes", scope: "x-hachi-google-scope" } as const;

/**
 * start: GET, signed-in owner only, 302 to Google. callback: Google's redirect (registered as
 * <APP_ORIGIN>/auth/google/callback). token: POST, `Authorization: Bearer <deviceToken>`,
 * body googleTokenRequest, answers a bare googleTokenResponse or {ok:false, error}.
 */
export const GOOGLE_PATHS = { start: "/auth/google/start", callback: "/auth/google/callback", token: "/google/token" } as const;

/** OAuth tokens: Google's alphabet ("1//0g...", "ya29...."). Never logged, never stored by the cloud. */
export const oauthToken = string({ min: 8, max: 4096, pattern: /^[A-Za-z0-9._~+/=:-]+$/, format: "oauth-token" });
export const googleTokenRequest = object({ refreshToken: oauthToken });
export const googleTokenResponse = object({ accessToken: oauthToken, expiresIn: integer({ min: 1, max: 86_400 }) });
export type GoogleTokenRequest = Infer<typeof googleTokenRequest>;
export type GoogleTokenResponse = Infer<typeof googleTokenResponse>;

/** Where the connector's Settings link sends the owner after a Gmail account was added (or not). */
export const GMAIL_ADDED_QUERY = "added=gmail";
/**
 * `?gmail_error=<code>` on /settings/email: why adding a Gmail account failed (a code, never
 * content). offline: the computer is not connected; update: its connector is too old for Gmail;
 * refused: the connector did not accept the account; denied: the owner cancelled at Google; scope:
 * Gmail access was not granted; state: the sign-in expired, was replayed or belongs to another
 * session; google: Google failed or answered something unusable; rate_limited: too many tries;
 * unavailable: Gmail is not configured on this J-Inbox; unconfirmed (2026-11-16): the connector's
 * answer was lost, so the account may have been added (the access is not withdrawn: the owner
 * looks, and adds it again if it is not there).
 */
/** `plan` (task #105): the account's plan connects no more chat apps (email included; no plan has a limit since 2026-12-01). */
/** `other_space` (task #542): the account is connected in another of the person's spaces already (one space each). */
export const GMAIL_CONNECT_ERRORS = ["offline", "update", "refused", "denied", "scope", "state", "google", "rate_limited", "unavailable", "unconfirmed", "plan", "unreachable", "other_space"] as const;
export type GmailConnectError = (typeof GMAIL_CONNECT_ERRORS)[number];

/** The connector polls Gmail history this often per account. */
export const GMAIL_POLL_INTERVAL_MS = 30_000;
/** ... and this often while the owner has a J-Inbox page open (the cloud's `viewers` frame, count > 0; added 2026-10-31). */
export const GMAIL_POLL_ACTIVE_INTERVAL_MS = 10_000;
/** /google/token refreshes per device per minute; more answer RATE_LIMITED. */
export const GOOGLE_TOKEN_REFRESHES_PER_MINUTE = 30;
