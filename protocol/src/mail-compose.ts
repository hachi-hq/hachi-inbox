// Gmail as Gmail, part 2 (task #356, 2026-12-06: "we're treating Gmail like an IM, but this is meant to be a Gmail
// replacement"): writing email as Gmail does. Real Gmail drafts (the owner's replies and new emails are saved in Gmail's
// Drafts as they are written, resumed from there, sent as that draft), agents' email drafts mirrored into Gmail's Drafts
// in their thread, Bcc, several files on one email, recipient suggestions, and the Undo send delay.
//
// Decisions (a team member's approved spec, 2026-12-06):
//   - A draft lives in Gmail (users.drafts.*), saved by the owner's computer, which holds the Gmail token: the page sends
//     what the composer holds (email_draft_save), Gmail keeps it. A file put on a draft goes into Gmail with it: the upload
//     on the computer is used up by that save, and from then on the file is the draft's (mailDraftFile, by a ref that stays
//     the same across saves: its name, type and size). A save keeps the draft's files but those named in dropFiles.
//   - Sending a draft sends that very draft (send_message / compose_email mailDraftId: the draft is brought up to what is
//     sent first, then users.drafts.send), so Gmail's Drafts never keeps a copy of what went. One that is gone is not sent
//     as a new email. Its saves and its send go one at a time (task #612, frames.ts "gmail-draft-send.v1").
//   - An agent's draft reply in a Gmail thread is mirrored into Gmail's Drafts there by the computer that keeps its text
//     (draft_store_set_text); its Gmail draft goes when the request ends (draft_store_delete), Send in Hachi sends it
//     (mailDraftId), and one the owner sent from Gmail itself ends the request as sent (draft_store_get mail: "sent").
//   - Recipient suggestions come from the owner's own mail (the addresses on the threads the computer has read) and their
//     Google contacts and Other contacts when the account's grant already has those scopes (protocol gmail.ts
//     GOOGLE_PHOTO_SCOPES): no new scope is ever asked for.
//   - Undo send: the page holds an email MAIL_SEND_DELAY_MS before it asks the computer to send it; nothing reaches Gmail
//     before that (a draft already saved stays in Drafts meanwhile, as in Gmail).
//   - Each of these is announced by the computer (frames.ts CAPABILITIES gmailDrafts "gmail-drafts.v1", gmailCompose
//     "gmail-compose.v1"); the page offers none of it to a computer that does not say it.
import { array, enumOf, integer, isoDateTime, literal, object, optional, string, text, type Infer } from "./schema.ts";
import { MAX_NAME_LENGTH, MAX_SEND_TEXT_LENGTH } from "./limits.ts";
import { accountID, chatID, emailRecipient, messageID, mimeType } from "./model.ts";
import { fileName } from "./uploads.ts";

/** Undo send: how long the page holds an email before it is sent (2026-12-06: "5 s delay with Undo"). */
export const MAIL_SEND_DELAY_MS = 5_000;
/** How long the page waits after the last keystroke before it saves the draft in Gmail. */
export const MAIL_DRAFT_SAVE_DELAY_MS = 1_500;
/** Files on one email (sends: attachmentIds; a draft's own files and new ones together). */
export const MAX_EMAIL_FILES = 10;
/** Recipients in each of To, Cc and Bcc. */
export const MAX_EMAIL_RECIPIENTS = 50;
/** An email's subject. */
export const MAX_EMAIL_SUBJECT_LENGTH = 500;
/** mail_recipients: the most suggestions in one answer, and the longest query. */
export const MAIL_RECIPIENTS_MAX = 20;
/** Task #507 (mail_signature): the most of a signature's text the page is given to show (Gmail keeps 10,000 characters of HTML). */
export const MAX_MAIL_SIGNATURE_TEXT = 4000;
export const MAIL_RECIPIENTS_DEFAULT = 8;
export const MAX_MAIL_RECIPIENT_QUERY = 100;

/** An opaque provider ID or an od_<message>_<version> Outlook draft. */
export const mailDraftID = string({ min: 1, max: 128, pattern: /^[A-Za-z0-9_-]+$/, format: "mail-draft-id" });
/** A file on a Gmail draft, by a ref the computer makes from its name, type and size (the same across saves). */
export const mailFileRef = string({ min: 4, max: 40, pattern: /^mf_[A-Za-z0-9_-]{1,36}$/, format: "mail-file-ref" });
export const mailDraftFile = object({
  ref: mailFileRef, fileName, mimeType, size: integer({ min: 0, max: 1_000_000_000 }),
  /**
   * Outlook: `size` is not the file's own length but the attachment item's Graph lists, the file and the item's properties,
   * a few hundred bytes more. It still counts toward the limits; the page shows no size for the file. The connector says it
   * for a file it did not put on the draft itself, under 1 MiB (where the difference would show), and for an attached
   * Outlook item or cloud link.
   */
  approximateSize: optional(literal(true)),
});
export type MailDraftFile = Infer<typeof mailDraftFile>;

export const mailRecipients = (min = 0) => array(emailRecipient, { min, max: MAX_EMAIL_RECIPIENTS });
export const mailSubject = string({ min: 0, max: MAX_EMAIL_SUBJECT_LENGTH });
/** A draft's words: may be empty (a draft is saved as it is written). Markdown, as an email's text (email-markdown.ts). */
export const mailDraftText = text({ min: 0, max: MAX_SEND_TEXT_LENGTH });

/**
 * A Gmail draft as the composer resumes it (email_draft_get, email_draft_save): its thread, the email it answers (a reply),
 * its recipients, subject and words, and its files. `text` is the Markdown Hachi saved when the draft was last saved from
 * here and not changed in Gmail since; otherwise the draft's plain text as Gmail has it.
 */
export const mailDraftView = object({
  accountID,
  draftId: mailDraftID,
  chatID,
  /** A reply: the email of the thread it answers (absent: a new email, the thread is the draft's own). */
  replyToMessageID: optional(messageID),
  forwardMessageID: optional(messageID),
  forwardChatID: optional(chatID),
  /** Outlook: the address it goes from, when that is not the account's own (Account.replyFrom). */
  from: optional(emailRecipient),
  to: mailRecipients(),
  cc: mailRecipients(),
  bcc: mailRecipients(),
  subject: mailSubject,
  text: mailDraftText,
  files: array(mailDraftFile, { max: MAX_EMAIL_FILES * 2 }),
  updatedAt: isoDateTime(),
});
export type MailDraftView = Infer<typeof mailDraftView>;

/**
 * Task #356 review: what a send of a draft that is no longer in Gmail is refused with (NOT_FOUND). Task #615: the page knows
 * that case by this very sentence, as NOT_FOUND is also what a file no longer on the computer gets, or an email that is not in
 * the thread any more. Computers of before say it word for word, so it is never reworded.
 */
export const DRAFT_GONE_MESSAGE = "This draft is no longer in Gmail (it was sent or deleted there), so nothing was sent. Look in Sent before sending it again.";

/**
 * Why a Send of a Gmail draft stopped with nothing sent (CONFLICT), as the computer says it (connector/src/gmail/mirror-copy.ts,
 *:#610). The page knows each by its very sentence and says it in its own language (web/src/lib/status.ts
 * draftStopWords), and computers of before say them word for word, so none is ever reworded.
 */
export const COPY_FILE_UNKNOWN_MESSAGE = "The draft in Gmail has an extra file, so nothing was sent. Remove it in Gmail, or send the email from there.";
export const COPY_CHANGING_MESSAGE = "The draft just changed in Gmail, so nothing was sent. Try again.";
export const COPY_NOT_NOTED_MESSAGE = "Something went wrong on this computer, so nothing was sent. Try again.";
export const COPY_EDITED_MESSAGE = "This draft was edited in Gmail, so nothing was sent. Send it from Gmail to keep the edit.";
/** The same, where a save Gmail never answered may have changed the draft (:#612): the computer says it, and the cloud. */
export const DRAFT_UNSURE_MESSAGE = "Hachi couldn’t confirm your last save. Nothing was sent. Check the draft before trying again.";
/** ...and of a save, which waits for that one. */
export const DRAFT_UNSAVED_MESSAGE = "Hachi couldn’t confirm your last save, so this change isn’t saved in Gmail yet.";

/**
 * Where an agent's mirrored draft stands in Gmail (draft_store_get with mail): still in Drafts (kept), gone with an email
 * the owner sent in that thread after it was made (sent: the owner sent it from Gmail), or gone without one (gone: the
 * owner deleted it in Gmail; the request stays in Hachi).
 */
export const MAIL_MIRROR_STATES = ["kept", "sent", "gone"] as const;
export type MailMirrorState = (typeof MAIL_MIRROR_STATES)[number];

/** One recipient suggestion: an address, the name it goes by, and where it came from (contact: Google contacts; mail: the owner's mail). */
export const MAIL_RECIPIENT_SOURCES = ["contact", "mail"] as const;
export const mailRecipient = object({ address: emailRecipient, name: optional(string({ min: 1, max: MAX_NAME_LENGTH })), source: enumOf(MAIL_RECIPIENT_SOURCES) });
export type MailRecipient = Infer<typeof mailRecipient>;

/** Whether a suggestion matches what is typed: each word of it starts a word of the name or the address (its local part's pieces, its domain). */
export function recipientMatches(r: { address: string; name?: string }, query: string): boolean {
  const words = query.toLowerCase().split(/[\s,;<>"]+/).filter(Boolean);
  if (!words.length) return false;
  const hay = `${r.name ?? ""} ${r.address}`.toLowerCase();
  const parts = hay.split(/[\s.@_+\-]+/).filter(Boolean);
  return words.every((w) => hay.startsWith(w) || r.address.toLowerCase().startsWith(w) || parts.some((p) => p.startsWith(w)));
}

/** A file's ref on a draft (mailDraftFile.ref): from its name, type and size, and which one of the same it is. */
export async function mailFileRefOf(f: { fileName: string; mimeType: string; size: number }, nth = 0): Promise<string> {
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(`${f.fileName}\u0000${f.mimeType}\u0000${f.size}\u0000${nth}`)));
  let bin = "";
  for (const b of digest.subarray(0, 15)) bin += String.fromCharCode(b);
  return "mf_" + btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}
