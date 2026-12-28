// Data shapes returned by actions. These are J-Inbox's own normalized view of the
// Beeper Client API (camelCase like Beeper). The connector maps Beeper JSON into them,
// sanitizing and truncating text (see textutil.ts).
import {
  array,
  assetUrl,
  boolean,
  enumOf,
  facts,
  id,
  integer,
  isoDateTime,
  known,
  literal,
  nullable,
  number,
  object,
  optional,
  string,
  text,
  type Infer,
} from "./schema.ts";
import {
  CHAT_FILE_TYPES_MAX,
  CHAT_REACTIONS_MAX,
  MAX_ACCOUNTS,
  MAX_ATTACHMENTS_PER_MESSAGE,
  MAX_ID_LENGTH,
  MAX_MEDIA_BYTES,
  MAX_NAME_LENGTH,
  MAX_REACTIONS_PER_MESSAGE,
  MAX_SEEN_BY,
  MAX_REACTION_KEY_LENGTH,
  MAX_EMAIL_TEXT_LENGTH,
  MAX_MESSAGE_TEXT_LENGTH,
  MAX_TITLE_LENGTH,
} from "./limits.ts";
import { messageContent } from "./message-content.ts";
import { MIME_RE } from "./shapes.ts";
import { MAIL_CATEGORIES, MAIL_LABELS, MAX_UNSUBSCRIBE_URL_LENGTH } from "./mail.ts";

/** IDs J-Inbox mints itself (devices, approvals, requests) use this safe alphabet. */
export const ownId = string({ min: 1, max: 64, pattern: /^[A-Za-z0-9_-]+$/, format: "own-id" });
export const chatID = id(MAX_ID_LENGTH);
export const messageID = id(MAX_ID_LENGTH);
export const accountID = id(MAX_ID_LENGTH);
export const userID = id(MAX_ID_LENGTH);
/** Display network name from Beeper, e.g. "WhatsApp", "Twitter/X", "iMessage". */
export const networkName = string({ min: 1, max: 64 });
export { MIME_RE };
export const mimeType = string({ min: 3, max: 255, pattern: MIME_RE, format: "mime" });
export const versionString = string({ min: 1, max: 64 });

/** "x.y.z" (anything after the third number is ignored: "0.4.4+abc1234", "0.2.2-dev") at least `min`. Unreadable: false. */
export function versionAtLeast(v: string, min: string): boolean {
  const nums = (s: string) => /^(\d{1,6})\.(\d{1,6})\.(\d{1,6})/.exec(s)?.slice(1).map(Number) ?? null;
  const a = nums(v);
  const b = nums(min);
  if (!a || !b) return false;
  for (let i = 0; i < 3; i++) if (a[i] !== b[i]) return a[i]! > b[i]!;
  return true;
}

/** Beeper Account.status plus "unknown" for values this protocol version does not know. */
export const ACCOUNT_STATUSES = [
  "connected",
  "connecting",
  "backfilling",
  "connection_required",
  "reconnect_required",
  "attention_required",
  "disconnected",
  "disabled",
  /** Task #121 (HAC-72): over the owner's plan: its chats stay, read-only; nothing new comes in or goes out. */
  "paused",
  "unknown",
] as const;

/** A recipient J-Inbox sends to: a plain address (no display name, no list syntax). */
export const emailRecipient = string({ min: 3, max: 254, pattern: /^[^\s@<>",;:()\[\]\\]{1,64}@[^\s@<>",;:()\[\]\\.]+(?:\.[^\s@<>",;:()\[\]\\.]+)+$/, format: "email" });

export const account = object({
  accountID,
  network: networkName,
  status: enumOf(ACCOUNT_STATUSES),
  /** Who the owner is on that network (Beeper's user displayText, full name or username). */
  name: optional(string({ min: 1, max: MAX_NAME_LENGTH })),
  /** Beeper's human-readable status, e.g. why a reconnect is needed. */
  statusText: optional(string({ min: 1, max: 200 })),
  /** The owner can remove it from the web page (a bridge login; not the Beeper account itself). */
  removable: optional(boolean()),
  /**
   * A Gmail account whose Google access has no people's photos in it while the cloud asks for them (GOOGLE_PHOTO_SCOPES):
   * Settings offers a reconnect, never forced (task #23, phase 3). Only `true`; the cloud must know it before a connector sends it.
   */
  photosReconnect: optional(literal(true)),
  /**
   * The address Microsoft sends an Outlook mailbox's replies and forwards from, when it is not `name` (a Microsoft account
   * made with another provider's address). The cloud must know it before a connector sends it. A later key
   * (LATER_ACCOUNT_KEYS): a page or app that does not name it gets its accounts without it.
   */
  replyFrom: optional(emailRecipient),
});
export type Account = Infer<typeof account>;
export type AccountStatus = (typeof ACCOUNT_STATUSES)[number];

export const ATTACHMENT_TYPES = ["unknown", "img", "video", "audio"] as const;
export const attachment = object({
  type: enumOf(ATTACHMENT_TYPES),
  /** Pass to get_media to fetch the bytes. */
  url: optional(assetUrl()),
  mimeType: optional(mimeType),
  fileName: optional(string({ min: 1, max: 255 })),
  fileSize: optional(number({ min: 0, max: Number.MAX_SAFE_INTEGER })),
  width: optional(number({ min: 0, max: 1_000_000 })),
  height: optional(number({ min: 0, max: 1_000_000 })),
  duration: optional(number({ min: 0, max: 1_000_000_000 })),
  isGif: optional(boolean()),
  isSticker: optional(boolean()),
  isVoiceNote: optional(boolean()),
});
export type Attachment = Infer<typeof attachment>;

export const reaction = object({
  reactionKey: string({ min: 1, max: MAX_REACTION_KEY_LENGTH }),
  participantID: userID,
  emoji: optional(boolean()),
  /** The owner's own reaction (the one react with remove=true can take back). */
  isSelf: optional(literal(true)),
});
export type Reaction = Infer<typeof reaction>;

/** Beeper Message.type plus "UNKNOWN". */
export const MESSAGE_TYPES = ["TEXT", "NOTICE", "IMAGE", "VIDEO", "VOICE", "AUDIO", "FILE", "STICKER", "LOCATION", "REACTION", "UNKNOWN"] as const;
export const SEND_STATUSES = ["SUCCESS", "PENDING", "FAIL_RETRIABLE", "FAIL_PERMANENT"] as const;

/**
 * A post someone shared into the chat (Instagram shares and similar): who posted it, its text and
 * its link. The image stays in the message's attachments; `text` keeps the plain-text version.
 */
export const sharedPost = object({
  network: networkName,
  url: string({ min: 9, max: 2048, pattern: /^https:\/\/[^\s<>"'`]+$/, format: "https-url" }),
  author: optional(string({ min: 1, max: 64 })),
  caption: optional(text({ max: 4000 })),
});
export type SharedPost = Infer<typeof sharedPost>;

/** A person on an email (header address, lenient: whatever the sender put there, single line). */
export const emailPerson = object({
  name: optional(string({ min: 1, max: MAX_NAME_LENGTH })),
  address: string({ min: 1, max: 320, pattern: /^[^\s<>]+$/, format: "email-address" }),
});
export type EmailPerson = Infer<typeof emailPerson>;
export const MAX_EMAIL_PEOPLE = 100;
/** Headers of an email (Gmail messages only). */
export const emailHeaders = object({
  subject: string({ min: 0, max: MAX_TITLE_LENGTH }),
  from: emailPerson,
  to: array(emailPerson, { max: MAX_EMAIL_PEOPLE }),
  cc: array(emailPerson, { max: MAX_EMAIL_PEOPLE }),
  /**
   * Gmail's own Authentication-Results says the From address's domain passed DMARC (aligned): that domain's BIMI logo may
   * stand for this sender (POST /api/sender-picture). Absent: not known to have (an older connector never says).
   */
  dmarcPass: optional(literal(true)),
});
export type EmailHeaders = Infer<typeof emailHeaders>;

/**
 * The preview a network sent with a message for the link in it (Beeper's Message.links: WhatsApp, Instagram, Messenger, X
 * and LinkedIn give the one the sender's app made), so the page needs no site of its own: plain text, its picture an
 * asset as an attachment's is (get_media). The first link's only.
 */
export const messageLinkPreview = object({
  url: string({ min: 9, max: 2048, pattern: /^https?:\/\/[^\s<>"'`]+$/ }),
  title: optional(string({ min: 1, max: 200 })),
  description: optional(string({ min: 1, max: 300 })),
  image: optional(object({ url: assetUrl(), width: optional(integer({ min: 1, max: 100_000 })), height: optional(integer({ min: 1, max: 100_000 })) })),
});
export type MessageLinkPreview = Infer<typeof messageLinkPreview>;

export const messageItem = object({
  id: messageID,
  chatID,
  accountID,
  senderID: userID,
  senderName: optional(nullable(string({ min: 0, max: MAX_NAME_LENGTH }))),
  /**
   * The sender's picture as a get_media URL, like a chat's avatarURL: someone else's message in a group chat, when Beeper has one;
   * the owner's own message in any chat (the owner's participant picture); never on a chat list's preview; an email's sender's photo from the owner's Google contacts (gmailPhotoURL), when the connector has one.
   */
  senderAvatarURL: optional(assetUrl()),
  timestamp: isoDateTime(),
  /** Beeper sortKey: order messages by it (numeric-string compare), not by timestamp. */
  sortKey: string({ min: 1, max: 128 }),
  type: enumOf(MESSAGE_TYPES),
  /** The network's own words, plain. Truncated to MAX_MESSAGE_TEXT_LENGTH; textTruncated is then true. */
  text: optional(text({ max: MAX_MESSAGE_TEXT_LENGTH })),
  textTruncated: optional(literal(true)),
  isSender: boolean(),
  isUnread: optional(boolean()),
  isDeleted: optional(boolean()),
  editedAt: optional(isoDateTime()),
  /** Beeper linkedMessageID: the message this one replies to. */
  replyToMessageID: optional(messageID),
  attachments: optional(array(attachment, { max: MAX_ATTACHMENTS_PER_MESSAGE })),
  reactions: optional(array(reaction, { max: MAX_REACTIONS_PER_MESSAGE })),
  /**
   * The owner's own message sent from Hachi only (never one typed in the network's app). From a computer with
   * "send-outcome.v1": PENDING: waiting or on its way; SUCCESS: the network took it; FAIL_PERMANENT: the network refused it;
   * FAIL_RETRIABLE: nobody knows whether it arrived, and only the owner sends it again (send_message retryMessageID).
   */
  sendStatus: optional(enumOf(SEND_STATUSES)),
  /**
   * The owner's own message only: who has read it (the network's read receipts, Beeper's Message.seen). One entry in a
   * one-to-one chat (the other person; no id there), one per reader in a group. `at`: when, if the network said.
   * Absent: nobody is known to have read it.
   */
  seenBy: optional(array(object({ id: optional(userID), name: optional(string({ min: 1, max: MAX_NAME_LENGTH })), at: optional(isoDateTime()) }), { min: 1, max: MAX_SEEN_BY })),
  sharedPost: optional(sharedPost),
  /** The network's preview of the link in it (messageLinkPreview; added 2026-11-12: an older page or app refuses the key). */
  linkPreview: optional(messageLinkPreview),
  /** What it is beyond its words (message-content.ts; a later key, LATER_MESSAGE_KEYS). A chat message only. */
  content: optional(messageContent),
  /** Email headers (Gmail chats only). `text` is the plain-text body. */
  email: optional(emailHeaders),
  /** Outlook reply audience, when different from From. */
  mailSelf: optional(array(emailRecipient, { max: MAX_EMAIL_PEOPLE })),
  mailReplyTo: optional(array(emailPerson, { max: MAX_EMAIL_PEOPLE })),
  /** Email only: the quoted history of a reply (attribution line and ">" lines), apart from `text`. Truncated. */
  quotedText: optional(text({ max: MAX_EMAIL_TEXT_LENGTH })),
  /** Email only: it has an HTML part, which the owner's page can show (get_email_html). Never the HTML itself; `text` stays the plain text. */
  hasHtml: optional(literal(true)),
  /** Email only, the owner's only (the cloud strips it for agents): the plain part, when it clearly differs from what the HTML shows and so `text` is what the HTML shows. */
  plainText: optional(text({ max: MAX_EMAIL_TEXT_LENGTH })),
  /**
   * Email only (task #356, "gmail-unsubscribe.v1"; a later key, LATER_MESSAGE_KEYS): the message's List-Unsubscribe, as
   * mail.ts parseListUnsubscribe reads it: `url` its safe https link, `oneClick` when List-Unsubscribe-Post allows RFC 8058's
   * POST to it, `mailto` its unsubscribe address. How to use it: mail.ts unsubscribeVia. Absent: none (or an older connector).
   */
  unsubscribe: optional(
    object({
      oneClick: optional(literal(true)),
      url: optional(string({ min: 9, max: MAX_UNSUBSCRIBE_URL_LENGTH, pattern: /^https:\/\/[^\s<>"'`]+$/, format: "https-url" })),
      mailto: optional(emailRecipient),
    }),
  ),
});
export type MessageItem = Infer<typeof messageItem>;

export const CHAT_TYPES = ["single", "group"] as const;
export const CHAT_KINDS = ["channel", "self"] as const;
const count = integer({ min: 0, max: 1_000_000_000 });

/**
 * Legacy (Noise was taken out 2026-11-08, task #10): a connector from before then may still send why it put a chat in
 * Low priority as noise. Accepted so its frames still parse, and read by nothing; drop once no such connector is left.
 */
export const chatNoise = object({
  reason: string({ min: 1, max: 300 }),
  confidence: number({ min: 0, max: 1 }),
  source: enumOf(["jev", "owner", "sender"] as const),
});
export type ChatNoise = Infer<typeof chatNoise>;

/** The most people's pictures a group with none of its own carries (memberAvatarURLs). */
export const MAX_MEMBER_AVATARS = 3;

/** Files of one kind that a chat takes: their MIME types (`image/*` and `*\/*` too) and the most bytes of one. */
const chatFiles = object({
  types: array(string({ min: 3, max: 255, pattern: /^(?:\*|[a-z0-9][a-z0-9!#$&^_.+-]*)\/(?:\*|[a-z0-9][a-z0-9!#$&^_.+-]*)$/i, format: "mime-range" }), { max: CHAT_FILE_TYPES_MAX }),
  max: optional(integer({ min: 1, max: Number.MAX_SAFE_INTEGER })),
});

/**
 * What a network says of a chat and what it takes there (ChatSummary.facts). Lenient; an absent fact: not known, so the page
 * goes by its own tables.
 */
export const chatSummaryFacts = facts({
  /** The chat's own page on its network. */
  appURL: optional(string({ min: 9, max: 2048, pattern: /^https:\/\/[^\s<>"'`]+$/, format: "https-url" })),
  /** Why nobody can write (with isReadOnly): the other person's account is gone, or only admins write. */
  readOnlyWhy: optional(known(["deleted", "admins"], undefined)),
  /** The community a group belongs to. */
  community: optional(facts({ id: string({ min: 1, max: MAX_ID_LENGTH }), name: string({ min: 1, max: MAX_TITLE_LENGTH }) })),
  // The three below: only when one chat is read (read_chat), never in a list.
  /** The longest text its network takes in one message, in characters. */
  textMax: optional(integer({ min: 1, max: 1_000_000 })),
  /** The only reactions it takes; none: []. */
  reactions: optional(array(string({ min: 1, max: MAX_REACTION_KEY_LENGTH }), { max: CHAT_REACTIONS_MAX })),
  /** The files it takes: a kind that is not here is refused. So this one is strict: a part that does not read leaves out the whole. */
  files: optional(object({ picture: optional(chatFiles), video: optional(chatFiles), audio: optional(chatFiles), file: optional(chatFiles) })),
});
export type ChatSummaryFacts = Infer<typeof chatSummaryFacts>;

export const chatSummary = object({
  id: chatID,
  accountID,
  network: networkName,
  /** Single line, at most MAX_TITLE_LENGTH. */
  title: string({ min: 0, max: MAX_TITLE_LENGTH }),
  type: enumOf(CHAT_TYPES),
  /** A later key (LATER_CHAT_KEYS): "channel": one speaks, many read (participantCount: its subscribers, when the network says); "self": the owner's chat with themselves. */
  kind: optional(known(CHAT_KINDS, undefined)),
  /** A later key (LATER_CHAT_KEYS). */
  facts: optional(chatSummaryFacts),
  unreadCount: count,
  unreadMentionsCount: optional(count),
  isPinned: boolean(),
  isMuted: boolean(),
  isArchived: boolean(),
  /** Beeper's low-priority inbox (Gmail: not the Primary tab). Not in the main inbox, so not in unread_summary. */
  isLowPriority: optional(boolean()),
  isReadOnly: optional(boolean()),
  isMarkedUnread: optional(boolean()),
  lastActivity: nullable(isoDateTime()),
  participantCount: optional(count),
  /**
   * Avatar as a get_media URL (Beeper gives a local path; the connector converts it to file:///). A Gmail thread: the photo
   * (gmailPhotoURL) of the person its row is about, the newest email's sender or, when that is the owner, whom it went to.
   */
  avatarURL: optional(assetUrl()),
  /** A group with no picture of its own: up to MAX_MEMBER_AVATARS of its people's pictures (get_media URLs), drawn together in its place. */
  memberAvatarURLs: optional(array(assetUrl(), { min: 2, max: MAX_MEMBER_AVATARS })),
  /** The owner has unsent text in the composer. The text itself never leaves the Mac. */
  hasDraft: optional(boolean()),
  /**
   * A text message thread (SMS or RCS) that Beeper lists as iMessage: the connector's reading of the other side's
   * address (a short code, a 106 service number, a Google business sender). Absent: iMessage, or not known.
   */
  textMessage: optional(literal(true)),
  preview: optional(nullable(messageItem)),
  /**
   * A Gmail thread only (task #356, "gmail-folders.v1"; later keys, LATER_CHAT_KEYS): its Gmail category, from its newest
   * email's labels (CATEGORY_PERSONAL or none: primary), and Gmail's system labels on any of its emails (mail.ts MAIL_LABELS;
   * DRAFT: it has a draft). Which folders and which Inbox it is in: mail.ts inMailFolder. Absent: an older connector (the
   * page then goes by isArchived and isLowPriority, as before).
   */
  /** Outlook Other is a filter within Inbox, never a lower-priority inbox. */
  outlookOther: optional(literal(true)),
  /** Sent copies and drafts stay in place. */
  outlookCanMove: optional(boolean()),
  mailCategory: optional(enumOf(MAIL_CATEGORIES)),
  mailLabels: optional(array(enumOf(MAIL_LABELS), { max: MAIL_LABELS.length })),
  /**
   * Task #371 (a later chat key, LATER_CHAT_KEYS): true while the chat is a message request on its network (someone else
   * started it and the owner has not accepted it there); a reply accepts it. X only for now (hachi-bridged's
   * isMessageRequest). Absent: not a request, or a connector or network that does not say.
   */
  isMessageRequest: optional(boolean()),
  /** Legacy, read by nothing (chatNoise). */
  noise: optional(chatNoise),
  /**
   * @deprecated HAC-63 (2026-11-19): To do is gone; no connector sets it. Was:
   * To do ("todo.v1"): the owner has not handled this chat in J-Inbox. Kept on the owner's computer, apart from
   * the network's read state: a new message from someone else sets it, only the owner's own hand in J-Inbox
   * clears it (set_todo, snooze, delegate, archive). False while the chat is out of the main inbox
   * (archived, low priority). Absent: a connector without "todo.v1".
   */
  todo: optional(boolean()),
});
export type ChatSummary = Infer<typeof chatSummary>;

/** Beeper app.state.updated states plus "unknown". */
export const BEEPER_APP_STATES = [
  "needs-login",
  "initializing",
  "needs-cross-signing-setup",
  "needs-verification",
  "needs-secrets",
  "needs-first-sync",
  "ready",
  "unknown",
] as const;

export const beeperHealth = object({
  reachable: boolean(),
  version: nullable(versionString),
  appState: optional(enumOf(BEEPER_APP_STATES)),
  /** false when Beeper rejected the connector's token (401): re-authorize with `j-inbox doctor`, Beeper itself may be running fine. */
  tokenValid: optional(boolean()),
});
export type BeeperHealth = Infer<typeof beeperHealth>;

export const accountList = array(account, { max: MAX_ACCOUNTS });

/**
 * Task #145 (2026-11-24, connector health): one chat account's state as the connector last saw it, sent on every
 * status event so the cloud can keep each app's uptime and alert when one breaks. No name, no status text: the id, the
 * network and the status only.
 */
export const accountHealth = object({ accountID, network: networkName, status: enumOf(ACCOUNT_STATUSES) });
export type AccountHealth = Infer<typeof accountHealth>;
/** Statuses that mean the app is not delivering: an alert when it lasts (connected, backfilling, disabled and paused are not). */
export const BROKEN_ACCOUNT_STATUSES: readonly AccountStatus[] = ["connecting", "connection_required", "reconnect_required", "attention_required", "disconnected", "unknown"];

export const mediaHead = object({
  mimeType,
  /** null when Beeper sent no Content-Length; the stream is then capped at MAX_MEDIA_BYTES as it runs. */
  size: nullable(integer({ min: 0, max: MAX_MEDIA_BYTES })),
  fileName: optional(nullable(string({ min: 1, max: 255 }))),
});
export type MediaHead = Infer<typeof mediaHead>;
