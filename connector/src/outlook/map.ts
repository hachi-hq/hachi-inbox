import {
  MAIL_LABELS, MAX_ATTACHMENTS_PER_MESSAGE, MAX_EMAIL_CID_IMAGE_BYTES, MAX_EMAIL_CID_TOTAL_BYTES,
  MAX_EMAIL_HTML_BYTES, MAX_EMAIL_PEOPLE, MAX_EMAIL_TEXT_LENGTH, MAX_NAME_LENGTH, MAX_TITLE_LENGTH, OUTLOOK_NETWORK,
  emailRecipient, is, isoDateTime, mimeType, outlookAssetURL, outlookChatID, parseListUnsubscribe,
  sanitizeLine, sanitizeText, truncateText, userID,
  type Attachment, type ChatSummary, type EmailPerson, type MailLabel, type MessageItem,
} from "@j-inbox/protocol";
import { cleanDeclarations, MAX_STYLE_ATTR_LENGTH } from "../gmail/email-css.ts";
import { cidReferences, imageDataUri, visibleText } from "../gmail/email-html.ts";
import { NO_SUBJECT } from "../gmail/map.ts";
import { decodeEntities, emailHtmlToText, reflowPlain, splitQuoted } from "../gmail/mime.ts";
import { shownSize, type KnownLength } from "./lengths.ts";
import {
  attachmentKey, itemKey, threadKey,
  type FolderKind, type GraphAttachment, type GraphBody, type GraphMessage, type GraphRecipient, type Mailbox,
} from "./types.ts";

const string = (v: unknown) => typeof v === "string" ? v : "";
const list = <T>(v: T[] | undefined): T[] => Array.isArray(v) ? v : [];
const conversation = (m: GraphMessage) => string(m.conversationId) || m.id;
const dateTime = isoDateTime();

function timestamp(m: GraphMessage): number {
  if (m.isDraft && is(dateTime, m.lastModifiedDateTime)) return Date.parse(m.lastModifiedDateTime);
  for (const d of [m.receivedDateTime, m.sentDateTime, m.createdDateTime, m.lastModifiedDateTime]) {
    if (is(dateTime, d)) return Date.parse(d);
  }
  return 0;
}

export function compareMessages(a: GraphMessage, b: GraphMessage): number {
  return timestamp(a) - timestamp(b) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0);
}

const ownAddresses = (box: Mailbox) => new Set([box.email, ...box.aliases].map((a) => a.toLowerCase()));

function person(r?: GraphRecipient): EmailPerson | undefined {
  const address = string(r?.emailAddress?.address).toLowerCase();
  if (!is(emailRecipient, address) || !is(userID, address)) return;
  const name = sanitizeLine(string(r?.emailAddress?.name), MAX_NAME_LENGTH);
  return name ? { address, name } : { address };
}

const from = (m: GraphMessage) => person(m.from) ?? person(m.sender);
const people = (rs?: GraphRecipient[], limit = MAX_EMAIL_PEOPLE) => list(rs).slice(0, limit).flatMap((r) => person(r) ?? []);

/** Reply to the author's Reply-To, or to the original audience when continuing our own sent mail. */
export function replyRecipients(box: Mailbox, m: GraphMessage, all: boolean): { to: string[]; cc: string[] } {
  const seen = ownAddresses(box);
  const author = from(m);
  const mine = !!author && seen.has(author.address);
  // The preview has a display cap. Compute the full audience so the sender can reject an oversized request.
  const add = (recipients: EmailPerson[]) => recipients.flatMap(({ address }) => {
    if (seen.has(address)) return [];
    seen.add(address);
    return [address];
  });
  const to: string[] = [];
  if (!mine) {
    const reply = list(m.replyTo).length ? people(m.replyTo, Infinity) : author ? [author] : [];
    to.push(...add(reply));
    if (!to.length) return { to, cc: [] };
  }
  const originalTo = people(m.toRecipients, Infinity);
  const originalCc = people(m.ccRecipients, Infinity);
  // Match the reader: count valid addresses before excluding our own from a group reply.
  if (mine && originalTo.length === 1 && !originalCc.length && seen.has(originalTo[0]!.address)) {
    return { to: [originalTo[0]!.address], cc: [] };
  }
  if (all || mine) to.push(...add(originalTo));
  const cc = all ? add(originalCc) : [];
  if (!to.length && cc.length) return { to: cc, cc: [] };
  if (!to.length && mine && originalTo.length) to.push(box.email.toLowerCase());
  return { to, cc };
}

const file = (a: GraphAttachment) => !a["@odata.type"] || a["@odata.type"] === "#microsoft.graph.fileAttachment";

function attachment(box: Mailbox, m: GraphMessage, a: GraphAttachment, known: readonly KnownLength[]): Attachment {
  const mime = string(a.contentType).toLowerCase();
  const name = sanitizeLine(string(a.name), 255);
  const out: Attachment = { type: "unknown" };
  if (name) out.fileName = name;
  // Graph exposes /$value for files and Outlook items. Never turn a reference attachment into an external request.
  if (!file(a) && a["@odata.type"] !== "#microsoft.graph.itemAttachment") return out;
  const key = attachmentKey(box.accountID, m.id, a.id);
  out.url = outlookAssetURL(box.accountID, itemKey(box.accountID, m.id), key);
  // Graph's `size` is the stored attachment item's, its properties as well as the file: a 47-byte file is listed as 339.
  const size = shownSize(known, a);
  if (size !== undefined) out.fileSize = size;
  if (is(mimeType, mime)) {
    out.mimeType = mime;
    if (mime.startsWith("image/")) out.type = "img";
    else if (mime.startsWith("audio/")) out.type = "audio";
    else if (mime.startsWith("video/")) out.type = "video";
  }
  return out;
}

const html = (body?: GraphBody) => string(body?.contentType).toLowerCase() === "html";
function bodyText(body?: GraphBody): string {
  const content = string(body?.content).slice(0, MAX_EMAIL_HTML_BYTES);
  if (html(body)) return sanitizeText(visibleText(content) ?? emailHtmlToText(content));
  return reflowPlain(sanitizeText(content).replace(/\r\n?/g, "\n"));
}

function parts(m: GraphMessage) {
  const unique = bodyText(m.uniqueBody).trim();
  const text = bodyText(m.body).trim() || unique;
  if (!text) return { main: sanitizeText(string(m.bodyPreview)), quoted: "" };
  // uniqueBody is a hint. Inline replies can interleave new and quoted text.
  if (unique && text.startsWith(unique) && /^\s/.test(text.slice(unique.length, unique.length + 1))) {
    return { main: unique, quoted: text.slice(unique.length).trim() };
  }
  return splitQuoted(text);
}

/** `known`: the lengths of the files Hachi put on this message (lengths.ts). */
export function mapMessage(box: Mailbox, m: GraphMessage, folder: FolderKind, known: readonly KnownLength[] = []): MessageItem {
  const author = from(m) ?? { address: "unknown@unknown.invalid" };
  const date = timestamp(m);
  const item: MessageItem = {
    id: itemKey(box.accountID, m.id),
    chatID: outlookChatID(box.accountID, threadKey(box.accountID, conversation(m))),
    accountID: box.accountID,
    senderID: author.address,
    senderName: sanitizeLine(author.name ?? author.address, MAX_NAME_LENGTH),
    timestamp: new Date(date).toISOString(),
    sortKey: String(date),
    type: "TEXT",
    isSender: folder === "sentitems" || ownAddresses(box).has(author.address),
    isUnread: m.isRead === false,
    email: {
      subject: sanitizeLine(string(m.subject), MAX_TITLE_LENGTH),
      from: author,
      to: people(m.toRecipients),
      cc: people(m.ccRecipients),
    },
  };
  if (m.isDraft || folder === "drafts") return item;
  const reply = people(m.replyTo);
  const own = ownAddresses(box);
  const aliases = [author, ...item.email!.to, ...item.email!.cc, ...reply].map((p) => p.address)
    .filter((a) => a !== box.email && own.has(a) && is(emailRecipient, a));
  if (aliases.length) item.mailSelf = [...new Set(aliases)].slice(0, MAX_EMAIL_PEOPLE);
  if (reply.length && (reply.length > 1 || reply[0]!.address !== author.address)) item.mailReplyTo = reply;
  const { main, quoted } = parts(m);
  const clipped = truncateText(main.trimEnd(), MAX_EMAIL_TEXT_LENGTH);
  if (clipped.text) item.text = clipped.text;
  if (clipped.truncated) item.textTruncated = true;
  if (quoted) item.quotedText = truncateText(quoted, MAX_EMAIL_TEXT_LENGTH).text;
  if (html(m.body) && string(m.body?.content)) item.hasHtml = true;
  const attachments = list(m.attachments).filter((a) => string(a?.id) && !a.isInline)
    .slice(0, MAX_ATTACHMENTS_PER_MESSAGE).map((a) => attachment(box, m, a, known));
  if (attachments.length) {
    item.attachments = attachments;
    if (!item.text) item.type = attachments[0]!.type === "img" ? "IMAGE" : "FILE";
  }
  if (!item.isSender) {
    const header = list(m.internetMessageHeaders).find((h) => string(h?.name).toLowerCase() === "list-unsubscribe");
    const url = parseListUnsubscribe(string(header?.value), "")?.url;
    if (url) item.unsubscribe = { url };
  }
  return item;
}

type FolderOf = (folderID: string) => FolderKind;

/** Sent copies stay in Sent Items when the rest of a conversation moves to Junk or Deleted Items. */
function classify(items: GraphMessage[], kind: FolderOf) {
  const folders = new Map<string, FolderKind>();
  const folder = (m: GraphMessage) => {
    const id = m.parentFolderId ?? "";
    if (!folders.has(id)) folders.set(id, kind(id));
    return folders.get(id)!;
  };
  const away = (m: GraphMessage) => folder(m) === "junkemail" || folder(m) === "deleteditems";
  const messages = items.filter((m) => !m.isDraft && folder(m) !== "drafts");
  const live = messages.filter((m) => !away(m));
  const shown = live.some((m) => folder(m) !== "sentitems") ? live : messages;
  // A discarded draft can stay isDraft in Deleted Items (or Junk): the editor opens only a
  // live draft, so that copy would list the thread in Drafts with nothing to open (#475).
  const hasDraft = items.some((m) => (m.isDraft || folder(m) === "drafts") && !away(m));
  return { folder, shown, hasDraft };
}

export function visibleMessages(items: GraphMessage[], kind: FolderOf): GraphMessage[] {
  return classify(items, kind).shown;
}

/** The caller groups by mailbox and conversation. A later draft or discarded email cannot replace a live preview. */
export function summarize(box: Mailbox, items: GraphMessage[], kind: FolderOf): ChatSummary {
  const ordered = [...items].sort(compareMessages);
  const { folder, shown, hasDraft } = classify(ordered, kind);
  const first = shown[0] ?? ordered[0]!;
  const last = shown.at(-1);
  const own = ownAddresses(box);
  const others = new Set<string>();
  const labels = new Set<MailLabel>();
  if (hasDraft) labels.add("DRAFT");
  let other = false;
  for (const m of shown) {
    for (const p of [from(m), ...people(m.toRecipients), ...people(m.ccRecipients)]) {
      if (p && !own.has(p.address)) others.add(p.address);
    }
    switch (folder(m)) {
      case "inbox":
        labels.add("INBOX");
        if (m.inferenceClassification === "other") other = true;
        break;
      case "sentitems": labels.add("SENT"); break;
      case "junkemail": labels.add("SPAM"); break;
      case "deleteditems": labels.add("TRASH"); break;
    }
    if (m.flag?.flagStatus === "flagged") labels.add("STARRED");
    if (m.importance === "high") labels.add("IMPORTANT");
  }
  return {
    id: outlookChatID(box.accountID, threadKey(box.accountID, conversation(first))),
    accountID: box.accountID,
    network: OUTLOOK_NETWORK,
    title: sanitizeLine(string(first.subject), MAX_TITLE_LENGTH) || NO_SUBJECT,
    type: others.size > 1 ? "group" : "single",
    participantCount: others.size + 1,
    unreadCount: shown.filter((m) => m.isRead === false).length,
    isPinned: labels.has("STARRED"),
    isMuted: false,
    isArchived: !labels.has("INBOX"),
    isLowPriority: false,
    ...(other ? { outlookOther: true as const } : {}),
    outlookCanMove: shown.some((m) => !m.isDraft && folder(m) !== "drafts" && folder(m) !== "sentitems"),
    hasDraft,
    mailLabels: MAIL_LABELS.filter((l) => labels.has(l)),
    lastActivity: new Date(timestamp(last ?? ordered.at(-1)!)).toISOString(),
    preview: last ? mapMessage(box, last, folder(last)) : null,
  };
}

/** Graph excludes inline images from hasAttachments. Only read matching files on this very message. */
async function cidImages(m: GraphMessage, content: string, load: (a: GraphAttachment) => Promise<Uint8Array>) {
  const byID = new Map<string, GraphAttachment>();
  for (const a of list(m.attachments)) {
    if (!string(a?.id) || !file(a)) continue;
    const id = string(a.contentId).trim().replace(/^<|>$/g, "");
    if (id && !byID.has(id)) byID.set(id, a);
  }
  const images = new Map<string, string>();
  let room = MAX_EMAIL_CID_TOTAL_BYTES;
  for (const id of cidReferences(content)) {
    const a = byID.get(id);
    if (!a || (a.size ?? 0) > Math.min(room, MAX_EMAIL_CID_IMAGE_BYTES)) continue;
    const bytes = await load(a);
    if (bytes.byteLength > room) continue;
    room -= bytes.byteLength;
    const uri = imageDataUri(bytes);
    if (uri) images.set(id, uri);
  }
  return images;
}

/** A prefilter for remote loads. As for Gmail, the web reader must still sanitize the result with DOMPurify. */
export async function htmlBody(m: GraphMessage, load: (a: GraphAttachment) => Promise<Uint8Array>): Promise<string | null> {
  if (m.isDraft || !html(m.body)) return null;
  const content = string(m.body?.content);
  if (!content || Buffer.byteLength(content) > MAX_EMAIL_HTML_BYTES) return null;
  const images = await cidImages(m, content, load);
  // A single large attachment may be referenced many times. Bound the expanded HTML too.
  let room = Math.ceil(MAX_EMAIL_CID_TOTAL_BYTES * 4 / 3) + 32 * 64;
  try {
    return new HTMLRewriter().on("*", {
      element(el) {
        const tag = el.tagName.toLowerCase();
        if (/^(style|script|iframe|link|meta|base|object|embed|svg|math|video|audio|source|track|template|noscript)$/.test(tag)) {
          el.remove();
          return;
        }
        const attrs = [...el.attributes];
        if (attrs.length > 64) {
          el.remove();
          return;
        }
        const src = tag === "img" ? decodeEntities(el.getAttribute("src") ?? "").trim() : "";
        for (const [key, value] of attrs) {
          if (/^(?:on|src|background$|poster$|ping$|data-jinbox-style$)/i.test(key)) el.removeAttribute(key);
          if (key === "href" && (tag !== "a" || !/^(?:https?:|mailto:|tel:|#)/i.test(decodeEntities(value).trim()))) el.removeAttribute(key);
          if (key === "style") {
            const css = value.length <= MAX_STYLE_ATTR_LENGTH ? cleanDeclarations(decodeEntities(value)) : "";
            if (css) el.setAttribute(key, css.replaceAll('"', "&quot;"));
            else el.removeAttribute(key);
          }
        }
        if (!/^cid:/i.test(src)) return;
        let id = src.slice(4);
        try { id = decodeURIComponent(id); } catch {}
        const uri = images.get(id);
        if (uri && uri.length <= room) {
          room -= uri.length;
          el.setAttribute("src", uri);
        }
      },
    }).transform(sanitizeText(content));
  } catch {
    return null;
  }
}
