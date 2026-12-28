// Gmail as Gmail (task #356, 2026-12-06: "we're treating Gmail like an IM, but this is meant to be a Gmail
// replacement"): an email thread's Gmail category and system labels, the folders a Gmail list shows, which threads are in
// an address's Inbox (Settings > Email > Show in Inbox), the label actions (star, trash, spam and their way back), and a
// message's List-Unsubscribe. One place for every side: the connector builds its Gmail queries and its answers' fields
// from it, the page and the iPhone app decide a list's rows with the same functions (so a list drawn from the replica is
// the list the computer would answer).
//
// Decisions (a team member's approved spec, 2026-12-06):
//   - A thread's category: Primary when Gmail shows it in its Primary tab (Gmail's own `category:primary`), else its label:
//     CATEGORY_UPDATES / PROMOTIONS / SOCIAL / FORUMS (CATEGORY_PERSONAL or none: Primary). Task #395 (2026-12-08, a
//     Stripe Tax setup email in Other mail that his Gmail shows in Primary): Gmail tags much of the mail it shows in Primary
//     CATEGORY_UPDATES only, and says it is Primary nowhere but in its search, so the connector asks (gmail/source.ts
//     placePrimary) and the labels alone never make a thread Other mail.
//   - An address's Inbox: in INBOX, not in SPAM or TRASH, its category Primary or one switched on. Primary is always on;
//     every other category is off until the owner switches it on: Gmail's own Primary tab, and the tabs switched on.
//   - Other mail: in INBOX (not SPAM or TRASH) in a category switched off: what Gmail shows in one of its other tabs.
//   - All mail: every thread but those in SPAM or TRASH.
//   - Unsubscribe: RFC 8058 one-click (an https POST, when List-Unsubscribe-Post says List-Unsubscribe=One-Click), else
//     an https link the owner opens, else a mailto: the computer sends. Never http: or javascript:, never an address on
//     the owner's own network (an IP literal, localhost, .local and the like).
import { GMAIL_NETWORK } from "./gmail.ts";
import { array, enumOf, record, string, type Infer } from "./schema.ts";

/** `network` of an Outlook chat or account. Here and not in outlook.ts, whose imports lead back to agent.ts and so to voice.ts. */
export const OUTLOOK_NETWORK = "Outlook";
export const isMailNetwork = (network: unknown): boolean => network === GMAIL_NETWORK || network === OUTLOOK_NETWORK;

export const MAIL_CATEGORIES = ["primary", "updates", "promotions", "social", "forums"] as const;
export type MailCategory = (typeof MAIL_CATEGORIES)[number];
/** The categories an address's Inbox may show besides Primary (Settings > Email > Show in Inbox); all off by default. */
export const MAIL_INBOX_CATEGORIES = ["updates", "promotions", "social", "forums"] as const;
export type MailInboxCategory = (typeof MAIL_INBOX_CATEGORIES)[number];
/** Gmail's label for each category but Primary (CATEGORY_PERSONAL, or none, is Primary). */
export const GMAIL_CATEGORY_LABELS: Readonly<Record<MailInboxCategory, string>> = {
  updates: "CATEGORY_UPDATES",
  promotions: "CATEGORY_PROMOTIONS",
  social: "CATEGORY_SOCIAL",
  forums: "CATEGORY_FORUMS",
};

/** Gmail's system labels a thread carries (ChatSummary.mailLabels): on any of its messages (DRAFT: it has a draft). */
export const MAIL_LABELS = ["INBOX", "STARRED", "SENT", "DRAFT", "SPAM", "TRASH", "IMPORTANT"] as const;
export type MailLabel = (typeof MAIL_LABELS)[number];

/** The folders of a Gmail list (list_chats mailFolder): the bar over the Gmail list, and its More menu (spam, trash, all). */
export const MAIL_FOLDERS = ["inbox", "starred", "sent", "drafts", "other", "spam", "trash", "all"] as const;
export type MailFolder = (typeof MAIL_FOLDERS)[number];

/**
 * email_label's ops, each with its way back (MAIL_LABEL_UNDO): star / unstar (STARRED), trash (Gmail's Trash) / untrash (out
 * of it, where it was), spam (SPAM, out of INBOX) / not_spam (out of SPAM, into INBOX, as Gmail's "Not spam"), inbox (Move to
 * Inbox: out of Trash and Spam, into INBOX).
 */
export const MAIL_LABEL_OPS = ["star", "unstar", "trash", "untrash", "spam", "not_spam", "inbox"] as const;
export type MailLabelOp = (typeof MAIL_LABEL_OPS)[number];

/** An address's Inbox setting: the categories shown besides Primary. */
export const mailInboxShown = array(enumOf(MAIL_INBOX_CATEGORIES), { max: MAIL_INBOX_CATEGORIES.length });
export type MailInboxShown = Infer<typeof mailInboxShown>;
/** The Gmail accountID (gmail:<address>) of a setting. */
const mailAccountKey = string({ min: 7, max: 300, pattern: /^gmail:[^\s:]+$/, format: "gmail-account-id" });
/**
 * Every address's Inbox setting, by Gmail accountID (get_mail_inbox; list_chats mailInbox). An address not in it shows
 * Primary only. Kept by the cloud with the account, the same on every device.
 */
export const mailInboxSettings = record(mailAccountKey, mailInboxShown, { max: 50 });
export type MailInboxSettings = Infer<typeof mailInboxSettings>;

/** What a page reads of a thread to place it (ChatSummary's fields). */
export type MailThreadView = { outlookOther?: true; mailLabels?: readonly string[]; mailCategory?: MailCategory; hasDraft?: boolean };

/** One message's category from its labels (CATEGORY_PERSONAL, or no category label: Primary). */
export function mailCategoryOfLabels(labels: readonly string[]): MailCategory {
  for (const c of MAIL_INBOX_CATEGORIES) if (labels.includes(GMAIL_CATEGORY_LABELS[c])) return c;
  return "primary";
}

/** The categories an address's Inbox shows besides Primary (none set: none). */
export function mailShownFor(settings: MailInboxSettings | null | undefined, accountID: string): readonly MailInboxCategory[] {
  return settings?.[accountID] ?? [];
}

/** Whether the thread's place is known (a connector with "gmail-folders.v1" says its labels): else the page goes by isArchived / isLowPriority, as before. */
export const hasMailLabels = (c: MailThreadView): boolean => Array.isArray(c.mailLabels);

const has = (c: MailThreadView, l: MailLabel) => !!c.mailLabels?.includes(l);
const away = (c: MailThreadView) => has(c, "SPAM") || has(c, "TRASH");
const shows = (c: MailThreadView, shown: readonly MailInboxCategory[]) => (c.mailCategory ?? "primary") === "primary" || shown.includes(c.mailCategory as MailInboxCategory);

/** In the address's Inbox: INBOX, not Spam or Trash, its category Primary or one shown. */
export function inMailInbox(c: MailThreadView, shown: readonly MailInboxCategory[]): boolean {
  return has(c, "INBOX") && !away(c) && shows(c, shown);
}

/** Whether a thread is in a folder of its address (`shown`: that address's Inbox setting). */
export function inMailFolder(c: MailThreadView, folder: MailFolder, shown: readonly MailInboxCategory[]): boolean {
  switch (folder) {
    case "inbox":
      return inMailInbox(c, shown);
    case "other":
      return has(c, "INBOX") && !away(c) && (c.outlookOther === true || !shows(c, shown));
    case "starred":
      return has(c, "STARRED") && !away(c);
    case "sent":
      return has(c, "SENT") && !away(c);
    case "drafts":
      return (has(c, "DRAFT") || c.hasDraft === true) && !has(c, "TRASH");
    case "spam":
      return has(c, "SPAM");
    case "trash":
      return has(c, "TRASH");
    case "all":
      return !away(c);
  }
}

/**
 * The Gmail search (threads.list q) for a folder of an address whose Inbox shows `shown`, and whether it needs
 * includeSpamTrash. null: the folder can have nothing (Other mail with every category shown). The connector then keeps only
 * the threads inMailFolder says are in it (Gmail matches a search per message; the folder is the thread's).
 */
export function mailFolderQuery(folder: MailFolder, shown: readonly MailInboxCategory[]): { q: string; spamTrash?: true } | null {
  const off = MAIL_INBOX_CATEGORIES.filter((c) => !shown.includes(c));
  switch (folder) {
    case "inbox":
      // Gmail's Primary tab, or no category switched off (Gmail's search: a group of OR, one of AND).
      return { q: off.length ? `in:inbox (category:primary OR (${off.map((c) => `-category:${c}`).join(" ")}))` : "in:inbox" };
    case "other":
      return off.length ? { q: `in:inbox -category:primary {${off.map((c) => `category:${c}`).join(" ")}}` } : null;
    case "starred":
      return { q: "is:starred" };
    case "sent":
      return { q: "in:sent" };
    case "drafts":
      return { q: "in:drafts" };
    case "spam":
      return { q: "in:spam", spamTrash: true };
    case "trash":
      return { q: "in:trash", spamTrash: true };
    case "all":
      return { q: "" };
  }
}

/** The labels a thread has after an op (the page's optimistic copy; the computer's answer then says them as Gmail has them). */
export function mailLabelsAfter(labels: readonly string[], op: MailLabelOp): MailLabel[] {
  const out = new Set(labels.filter((l): l is MailLabel => (MAIL_LABELS as readonly string[]).includes(l)));
  switch (op) {
    case "star":
      out.add("STARRED");
      break;
    case "unstar":
      out.delete("STARRED");
      break;
    case "trash":
      out.add("TRASH");
      out.delete("INBOX");
      break;
    case "untrash":
      out.delete("TRASH");
      break;
    case "spam":
      out.add("SPAM");
      out.delete("INBOX");
      break;
    case "not_spam":
      out.delete("SPAM");
      out.add("INBOX");
      break;
    case "inbox":
      out.delete("SPAM");
      out.delete("TRASH");
      out.add("INBOX");
      break;
  }
  return MAIL_LABELS.filter((l) => out.has(l));
}

// ---- List-Unsubscribe (RFC 2369, RFC 8058) ----

/** A plain address J-Inbox sends to (protocol model.ts emailRecipient's pattern). */
const MAILTO_ADDRESS_RE = /^[^\s@<>",;:()\[\]\\]{1,64}@[^\s@<>",;:()\[\]\\.]+(?:\.[^\s@<>",;:()\[\]\\.]+)+$/;
/** Host names that are the owner's own network, never a list's: a POST from the owner's computer must not reach them. */
const LOCAL_HOST_RE = /(?:^|\.)(?:localhost|local|localdomain|internal|intranet|lan|home|corp|home\.arpa)$/i;
export const MAX_UNSUBSCRIBE_URL_LENGTH = 2048;

/**
 * Whether an unsubscribe link may be followed: https on the default port, a DNS name with a dot (no IP literal, no
 * localhost or local name), no credentials, no whitespace or control characters, at most MAX_UNSUBSCRIBE_URL_LENGTH. http:,
 * javascript:, data: and anything else: never.
 */
export function isSafeUnsubscribeURL(v: string): boolean {
  if (typeof v !== "string" || v.length > MAX_UNSUBSCRIBE_URL_LENGTH || /[\s\u0000-\u001f\u007f-\u009f"'<>`\\]/.test(v) || !/^https:\/\/[^/?#]/i.test(v)) return false;
  let u: URL;
  try {
    u = new URL(v);
  } catch {
    return false;
  }
  const host = u.hostname.toLowerCase();
  if (u.protocol !== "https:" || u.username || u.password || (u.port !== "" && u.port !== "443")) return false;
  if (!host.includes(".") || host.startsWith("[") || /^[\d.]+$/.test(host) || /^0x/i.test(host) || LOCAL_HOST_RE.test(host) || host.endsWith(".")) return false;
  return /^[a-z0-9.-]+$/.test(host) && !host.split(".").some((p) => !p || p.length > 63);
}

export type MailtoUnsubscribe = { address: string; subject?: string; body?: string };
export type ParsedUnsubscribe = { oneClick?: true; url?: string; mailto?: MailtoUnsubscribe };

const cleanLine = (s: string, max: number) =>
  s
    .replace(/[\u0000-\u001f\u007f-\u009f\u2028\u2029]+/g, " ")
    .trim()
    .slice(0, max);

/** A mailto: unsubscribe (RFC 6068): one plain address, and its subject and body if it says them (one line, capped). */
export function parseUnsubscribeMailto(v: string): MailtoUnsubscribe | null {
  if (typeof v !== "string" || v.length > MAX_UNSUBSCRIBE_URL_LENGTH || !/^mailto:/i.test(v)) return null;
  const rest = v.slice(7);
  const q = rest.indexOf("?");
  let address: string;
  try {
    address = decodeURIComponent(q < 0 ? rest : rest.slice(0, q));
  } catch {
    return null;
  }
  if (address.length > 254 || !MAILTO_ADDRESS_RE.test(address)) return null;
  const out: MailtoUnsubscribe = { address };
  if (q >= 0) {
    for (const part of rest.slice(q + 1).split("&")) {
      const eq = part.indexOf("=");
      if (eq < 0) continue;
      const key = part.slice(0, eq).toLowerCase();
      let value: string;
      try {
        value = decodeURIComponent(part.slice(eq + 1).replace(/\+/g, " "));
      } catch {
        continue;
      }
      if (key === "subject" && out.subject === undefined) out.subject = cleanLine(value, 200) || undefined;
      else if (key === "body" && out.body === undefined) out.body = value.replace(/\r\n?/g, "\n").replace(/[\u0000-\u0009\u000b-\u001f\u007f-\u009f]+/g, " ").trim().slice(0, 1000) || undefined;
    }
  }
  if (out.subject === undefined) delete out.subject;
  if (out.body === undefined) delete out.body;
  return out;
}

/**
 * An email's way to unsubscribe from its List-Unsubscribe and List-Unsubscribe-Post headers, or null: its first safe https
 * link (isSafeUnsubscribeURL), one-click when List-Unsubscribe-Post is exactly "List-Unsubscribe=One-Click" (RFC 8058), and
 * its first usable mailto:. Every other URI (http:, javascript:, ...) is passed over.
 */
export function parseListUnsubscribe(header: string, post: string): ParsedUnsubscribe | null {
  if (typeof header !== "string" || !header) return null;
  const out: ParsedUnsubscribe = {};
  const uris = [...header.slice(0, 8192).matchAll(/<\s*([^<>]*?)\s*>/g)].map((m) => m[1]!.replace(/\s+/g, ""));
  for (const u of uris.slice(0, 10)) {
    if (!out.url && /^https:/i.test(u) && isSafeUnsubscribeURL(u)) out.url = u;
    else if (!out.mailto && /^mailto:/i.test(u)) {
      const m = parseUnsubscribeMailto(u);
      if (m) out.mailto = m;
    }
  }
  if (out.url && typeof post === "string" && /^\s*List-Unsubscribe=One-Click\s*$/i.test(post)) out.oneClick = true;
  return out.url || out.mailto ? out : null;
}

/** How the page unsubscribes from a message's `unsubscribe` (MessageItem): the computer's one-click POST, a link it opens, or the computer's email. */
export type UnsubscribeVia = "one-click" | "link" | "mailto";
export function unsubscribeVia(u: { oneClick?: true; url?: string; mailto?: string } | null | undefined): UnsubscribeVia | null {
  if (!u) return null;
  if (u.oneClick && u.url) return "one-click";
  if (u.url) return "link";
  if (u.mailto) return "mailto";
  return null;
}
