import { sanitizeLine } from "@j-inbox/protocol";
import { hasVisibleText } from "./mime.ts";

// The owner's own addresses: every connected Gmail account and its "send mail as" aliases. Gmail only labels SENT in
// the account that sent, so mail from one of the owner's mailboxes arrives in another looking like anyone else's.
const known = new Map<string, ReadonlySet<string>>();
// The name each account's addresses send under ("send mail as": its display name), for the From of mail J-Inbox sends.
const names = new Map<string, ReadonlyMap<string, string>>();
// Task #507: the signature each account's addresses have in Gmail (its own HTML, settings/sendAs), for the mail J-Inbox sends.
const signatures = new Map<string, ReadonlyMap<string, string>>();

/**
 * What one connected account owns: itself and what Gmail says it can send as. `sendNames` (from sendAsNamesOf)
 * replaces the names it sends under; without it they stand until Gmail answers.
 */
export function setOwnAddresses(email: string, aliases: readonly string[], sendNames?: ReadonlyMap<string, string>, sendSignatures?: ReadonlyMap<string, string>): void {
  known.set(email, new Set([email, ...aliases.map((a) => a.trim().toLowerCase()).filter(Boolean)]));
  if (sendNames) names.set(email, sendNames);
  if (sendSignatures) signatures.set(email, sendSignatures);
}

/** Task #507: an account's signatures as Gmail has them now (read again before a send: the owner may just have changed one). */
export function setOwnSignatures(email: string, sendSignatures: ReadonlyMap<string, string>): void {
  signatures.set(email, sendSignatures);
}

export function forgetOwnAddresses(email: string): void {
  known.delete(email);
  names.delete(email);
  signatures.delete(email);
}

/** Tests: nobody yet. */
export function clearOwnAddresses(): void {
  known.clear();
  names.clear();
  signatures.clear();
}

/** The name `address` of this account sends under, as Gmail's own From would carry it; "" when Gmail has not said (a bare address, as before). */
export function ownSendName(email: string, address: string = email): string {
  return names.get(email)?.get(address.trim().toLowerCase()) ?? "";
}

/**
 * Task #507: the signature `address` of this account has in Gmail (the HTML the owner wrote in Gmail's settings), as
 * Gmail's own compose box would put it under a new email; "" when the owner set none, or Gmail has not said yet.
 */
export function ownSignature(email: string, address: string = email): string {
  return signatures.get(email)?.get(address.trim().toLowerCase()) ?? "";
}

export function isOwnAddress(address: string | null | undefined, email: string): boolean {
  if (!address) return false;
  const a = address.trim().toLowerCase();
  if (a === email) return true;
  for (const set of known.values()) if (set.has(a)) return true;
  return false;
}

/**
 * This account's own addresses: itself and its "send mail as" aliases (not the owner's other accounts), lower-case.
 * What Gmail's own reply leaves out of the recipients and counts as "the owner wrote it".
 */
export function accountAddresses(email: string): string[] {
  return [...new Set([email.trim().toLowerCase(), ...(known.get(email) ?? [])])];
}

/** Any connected account's address or alias. */
export function isAnyOwnAddress(address: string | null | undefined): boolean {
  return isOwnAddress(address, "");
}

/** Its aliases have been asked for, or it stands alone until they have. */
export function knowsOwnAddresses(email: string): boolean {
  return known.has(email);
}

/** More than the one mailbox being read: a message without SENT may still be the owner's, and only its headers tell. */
export function hasOtherOwnAddresses(email: string): boolean {
  for (const [account, set] of known) if (account !== email || set.size > 1) return true;
  return false;
}

/** `settings/sendAs`'s answer -> its addresses; anything else -> none. */
export function aliasesOf(body: unknown): string[] {
  const list = (body as { sendAs?: unknown } | null)?.sendAs;
  if (!Array.isArray(list)) return [];
  return list.flatMap((a) => (typeof (a as { sendAsEmail?: unknown })?.sendAsEmail === "string" ? [(a as { sendAsEmail: string }).sendAsEmail] : []));
}

/**
 * `settings/sendAs`'s answer -> each address's display name (lower-case address -> name; none without one). As
 * Gmail does: an alias with no name of its own goes out under the primary address's. A primary without one is
 * Gmail's default, "use the Google account's name": `accountName` (GmailSource sentName: no scope J-Inbox holds
 * gives that name, only the mail Gmail sent under it shows it).
 */
export function sendAsNamesOf(body: unknown, accountName = ""): Map<string, string> {
  const list = (body as { sendAs?: unknown } | null)?.sendAs;
  const out = new Map<string, string>();
  if (!Array.isArray(list)) return out;
  const entries = list.flatMap((a) => {
    const e = a as { sendAsEmail?: unknown; displayName?: unknown; isPrimary?: unknown } | null;
    if (typeof e?.sendAsEmail !== "string") return [];
    return [{ address: e.sendAsEmail.trim().toLowerCase(), name: typeof e.displayName === "string" ? sanitizeLine(e.displayName, 200) : "", primary: e.isPrimary === true }];
  });
  const primary = entries.find((e) => e.primary)?.name || sanitizeLine(accountName, 200);
  for (const e of entries) if (e.address && (e.name || primary)) out.set(e.address, e.name || primary);
  return out;
}

/** A signature longer than this is not Gmail's (Gmail keeps 10,000 characters): never put on an email. */
export const MAX_SIGNATURE_HTML = 40_000;

/**
 * Task #507: `settings/sendAs`'s answer -> each address's signature (lower-case address -> its HTML; none for an
 * address without one). Gmail gives the one it puts under new emails; which one the owner chose for replies, if
 * any, no API says. One that draws nothing (no words, no picture) is none.
 */
export function signaturesOf(body: unknown): Map<string, string> {
  const list = (body as { sendAs?: unknown } | null)?.sendAs;
  const out = new Map<string, string>();
  if (!Array.isArray(list)) return out;
  for (const a of list) {
    const e = a as { sendAsEmail?: unknown; signature?: unknown } | null;
    if (typeof e?.sendAsEmail !== "string" || typeof e.signature !== "string") continue;
    const html = e.signature.trim();
    if (!html || html.length > MAX_SIGNATURE_HTML) continue;
    if (!/<img\s/i.test(html) && !hasVisibleText(html)) continue;
    out.set(e.sendAsEmail.trim().toLowerCase(), html);
  }
  return out;
}
