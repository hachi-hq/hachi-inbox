// A primary mailbox is the signed-in tenant + object, including for personal Microsoft accounts.
// Graph IDs are opaque, case-sensitive and sometimes longer than the wire allows. The connector
// keeps the mapping to the original IDs and uses mailbox-scoped SHA-256 prefixes on the wire.
import { hashToken } from "./pairing.ts";
import { GMAIL_NETWORK, isGmailID, parseGmailChatID, gmailAccountID } from "./gmail.ts";
import { MAX_OUTLOOK_ACCOUNTS } from "./limits.ts";
import { integer, object, optional, string, type Infer } from "./schema.ts";

/** Added by the Worker to page capabilities only when delegated sign-in is configured. */
export const OUTLOOK_SETUP_CAPABILITY = "outlook-setup.v1";
/** Page-only: both the Worker and the connector accept outlookDraftKey. */
export const OUTLOOK_SAVE_CAPABILITY = "outlook-save.v1";
export const OUTLOOK_NETWORK = "Outlook";
export const MICROSOFT_PATHS = {
  start: "/auth/microsoft/start", callback: "/auth/microsoft/callback", finish: "/auth/microsoft/finish",
  token: "/microsoft/token", authorizeSend: "/microsoft/authorize-send",
} as const;
export const MICROSOFT_GRAPH_SCOPES = ["User.Read", "Mail.ReadWrite", "Mail.Send"] as const;
export const MICROSOFT_SCOPE = ["openid", "profile", "offline_access", ...MICROSOFT_GRAPH_SCOPES].join(" ");
export const OUTLOOK_CONNECT_ERRORS = [
  "offline", "update", "refused", "denied", "scope", "state", "microsoft", "rate_limited", "unavailable", "temporary",
  "unconfirmed", "plan", "admin", "policy", "mailbox", "wrong_account", "limit",
  // Task:#542: the mailbox is connected in another of the person's spaces already (one space each).
  "other_space",
] as const;
export type OutlookConnectError = (typeof OUTLOOK_CONNECT_ERRORS)[number];
/** The connector's outlook_connect refusal (NOT_ALLOWED) for a mailbox past MAX_OUTLOOK_ACCOUNTS: the Worker answers "limit", not "policy". */
export const OUTLOOK_LIMIT_MESSAGE = `This inbox already has ${MAX_OUTLOOK_ACCOUNTS} Outlook mailboxes. Remove one to connect another.`;
export const MICROSOFT_GUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
export const microsoftGuid = string({ min: 36, max: 36, pattern: MICROSOFT_GUID });
export const outlookKey = string({ min: 32, max: 32, pattern: /^[0-9a-f]{32}$/ });
export const outlookAccount = string({ min: 40, max: 40, pattern: /^outlook:[0-9a-f]{32}$/ });
// The connector holds a device-bound encrypted grant. Neither the app secret nor the grant goes to a page.
export const outlookGrant = string({ min: 8, max: 24576, pattern: /^[A-Za-z0-9._-]+$/ });
export const microsoftTokenRequest = object({ accountID: outlookAccount, grant: outlookGrant });
export const microsoftTokenResponse = object({
  accessToken: string({ min: 8, max: 16384, pattern: /^[A-Za-z0-9._~+/=:-]+$/ }),
  expiresIn: integer({ min: 1, max: 86400 }), grant: optional(outlookGrant),
});
export type MicrosoftTokenResponse = Infer<typeof microsoftTokenResponse>;

export async function outlookAccountID(tenant: string, objectID: string): Promise<string> {
  if (!MICROSOFT_GUID.test(tenant) || !MICROSOFT_GUID.test(objectID)) throw new Error("Invalid Microsoft identity");
  return "outlook:" + (await hashToken("outlook:" + tenant.toLowerCase() + ":" + objectID.toLowerCase())).slice(0, 32);
}

export function parseOutlookAccountID(id: unknown): string | null {
  return typeof id === "string" && /^outlook:[0-9a-f]{32}$/.test(id) ? id : null;
}

/** Even malformed IDs in this namespace never go to a chat service. */
export const isOutlookID = (id: unknown): boolean => typeof id === "string" && /^outlook:/i.test(id);
export const isMailID = (id: unknown): boolean => isGmailID(id) || isOutlookID(id);
export const isMailNetwork = (network: unknown): boolean => network === GMAIL_NETWORK || network === OUTLOOK_NETWORK;

export function outlookChatID(accountID: string, thread: string): string {
  if (!parseOutlookAccountID(accountID) || !/^[0-9a-f]{32}$/.test(thread)) throw new Error("Invalid Outlook conversation");
  return accountID + ":" + thread;
}
export function parseOutlookChatID(id: unknown) {
  const m = typeof id === "string" && /^(outlook:[0-9a-f]{32}):([0-9a-f]{32})$/.exec(id);
  return m ? { accountID: m[1]!, thread: m[2]! } : null;
}
export function mailAccountOfChat(id: unknown): string | null {
  const gmail = parseGmailChatID(id);
  return gmail ? gmailAccountID(gmail.email) : parseOutlookChatID(id)?.accountID ?? null;
}

/** A draft version carries a mailbox-scoped message key. Only its connector can resolve it. */
export function outlookDraftMessageID(draft: unknown): string | null {
  const m = typeof draft === "string" && /^od_([a-f0-9]{32})_[a-f0-9]{32}$/.exec(draft);
  return m ? "om_" + m[1] : null;
}

export function outlookAssetURL(accountID: string, messageID: string, attachment: string): string {
  const url = "outlook://" + accountID.slice(8) + "/" + messageID + "/" + attachment;
  if (!parseOutlookAccountID(accountID) || !parseOutlookAssetURL(url)) throw new Error("Invalid Outlook attachment");
  return url;
}
export function parseOutlookAssetURL(url: unknown) {
  const m = typeof url === "string" && /^outlook:\/\/([0-9a-f]{32})\/(om_[0-9a-f]{32})\/([0-9a-f]{32})$/.exec(url);
  return m ? { accountID: "outlook:" + m[1]!, messageID: m[2]!, attachment: m[3]! } : null;
}

/** Gate even a mixed list or a malformed Outlook operation before an older connector sees it. */
export function usesOutlook(action: string, p: Record<string, unknown>): boolean {
  return action.startsWith("outlook_") || p.source === "outlook" || p.outlookMoveID !== undefined || p.outlookUndoID !== undefined || p.outlookFolder !== undefined ||
    String(p.network).toLowerCase() === "outlook" || isOutlookID(p.accountID) || isOutlookID(p.chatID) ||
    isOutlookID(p.url) || [p.accountIDs, p.chatIDs].some((ids) => Array.isArray(ids) && ids.some(isOutlookID));
}
