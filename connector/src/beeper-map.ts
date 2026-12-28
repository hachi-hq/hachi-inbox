// hachi-bridged's JSON (the shape of Beeper's Client API) -> J-Inbox protocol shapes: a thin copy. What a message is (its
// type, its content) is said there and passed on; nothing is guessed here from its words. All of it is untrusted text:
// single-line fields are sanitizeLine'd, message bodies sanitizeText'd and truncated. Records missing an id the protocol
// needs are dropped (null), never invented (protocol README "Mapping Beeper data").
import {
  ACCOUNT_STATUSES,
  CHAT_APP_NAMES,
  chatAppOf,
  isDraftRecipientName,
  instagramMedia,
  messageLinkPreview as messageLinkPreviewSchema,
  ATTACHMENT_TYPES,
  CHAT_KINDS,
  MAX_ATTACHMENTS_PER_MESSAGE,
  MAX_MEMBER_AVATARS,
  MAX_NAME_LENGTH,
  MAX_REACTIONS_PER_MESSAGE,
  MAX_REACTION_KEY_LENGTH,
  MAX_MESSAGE_TEXT_LENGTH,
  MAX_SEEN_BY,
  MAX_TITLE_LENGTH,
  MESSAGE_TYPES,
  SEND_STATUSES,
  assetUrl,
  chatID as chatIDSchema,
  chatSummaryFacts,
  isoDateTime,
  messageContent,
  mimeType as mimeTypeSchema,
  parse,
  sanitizeLine,
  sanitizeText,
  string,
  truncateText,
  userID as idSchema,
  type Account,
  type ActionResult,
  type Attachment,
  type ChatSummary,
  type MessageContent,
  type MessageItem,
  type Reaction,
} from "@j-inbox/protocol";

type Raw = Record<string, any>;
export type MapOptions = {
  /** Keep a message Beeper hides (a chat's preview may be one: iMessage's tapback). History drops them. */
  keepHidden?: boolean;
  /** Called with every asset URL put into a result; get_media serves only these. */
  onAsset?: (url: string) => void;
  /** The owner's own user IDs: reactions from them get isSelf, messages from them isSender. */
  selfIDs?: ReadonlySet<string>;
  /** The chat's people by user ID (chatPeople): names for senders left unnamed, pictures. */
  people?: ReadonlyMap<string, Person>;
  /** A group chat (chatPeople): someone else's message there carries the sender's picture. */
  group?: boolean;
  /** A one-to-one chat's other person, or a channel (the chat's title): the name of their messages Beeper leaves unnamed. */
  otherName?: string;
  /** A channel's picture (chatPeople), beside its posts, which have no person of their own. */
  otherAvatar?: string;
  /** Names seen for user IDs in other chats and earlier messages (namesIn): a big group's people Beeper leaves out of its list. */
  names?: ReadonlyMap<string, string>;
  /** Pictures (asset URLs) seen for user IDs in other chats (avatarsIn): a big group's people Beeper leaves out of its list. */
  avatars?: ReadonlyMap<string, string>;
  /** The owner's own picture in this chat (chatPeople: its isSelf participant's), on the owner's messages, in any chat. */
  selfAvatar?: string;
  /** The owner's own picture by account ID, seen in other chats (selfAvatarIn): a chat whose list leaves the owner out. */
  selfAvatars?: ReadonlyMap<string, string>;
};

const isObj = (v: unknown): v is Raw => typeof v === "object" && v !== null && !Array.isArray(v);
const ok = <T>(schema: Parameters<typeof parse<T>>[0], v: unknown): T | undefined => {
  const r = parse(schema, v);
  return r.ok ? r.value : undefined;
};
const iso = isoDateTime();
const sortKeySchema = string({ min: 1, max: 128 });
const asset = assetUrl();
const int = (v: unknown, max: number): number | undefined => (typeof v === "number" && Number.isFinite(v) ? Math.min(max, Math.max(0, Math.floor(v))) : undefined);
const num = (v: unknown, max: number): number | undefined => (typeof v === "number" && Number.isFinite(v) && v >= 0 && v <= max ? v : undefined);
const bool = (v: unknown): boolean | undefined => (typeof v === "boolean" ? v : undefined);
const line = (v: unknown, max: number): string | undefined => (typeof v === "string" ? sanitizeLine(v, max) : undefined);

/** An image field as a get_media URL, or undefined. */
const assetOf = (v: unknown): string | undefined => ok(asset, v);

function assetFrom(v: unknown, opts: MapOptions): string | undefined {
  const url = assetOf(v);
  if (url) opts.onAsset?.(url);
  return url;
}

const messageTypeOf = (v: unknown): MessageItem["type"] => ((MESSAGE_TYPES as readonly unknown[]).includes(v) ? (v as MessageItem["type"]) : "UNKNOWN");

function mapAttachment(a: unknown, opts: MapOptions): Attachment | null {
  if (!isObj(a)) return null;
  const out: Attachment = { type: (ATTACHMENT_TYPES as readonly string[]).includes(a.type) ? a.type : "unknown" };
  const url = assetFrom(a.srcURL, opts);
  if (url) out.url = url;
  const mime = ok(mimeTypeSchema, a.mimeType);
  if (mime) out.mimeType = mime;
  const fileName = line(a.fileName, 255);
  if (fileName) out.fileName = fileName;
  const fileSize = num(a.fileSize, Number.MAX_SAFE_INTEGER);
  if (fileSize !== undefined) out.fileSize = fileSize;
  const width = num(a.size?.width, 1_000_000);
  const height = num(a.size?.height, 1_000_000);
  if (width !== undefined) out.width = width;
  if (height !== undefined) out.height = height;
  const duration = num(a.duration, 1_000_000_000);
  if (duration !== undefined) out.duration = duration;
  for (const k of ["isGif", "isSticker", "isVoiceNote"] as const) if (typeof a[k] === "boolean") out[k] = a[k];
  return out;
}

function mapReaction(r: unknown, selfIDs?: ReadonlySet<string>): Reaction | null {
  if (!isObj(r)) return null;
  const reactionKey = line(r.reactionKey, MAX_REACTION_KEY_LENGTH);
  const participantID = ok(idSchema, r.participantID);
  if (!reactionKey || !participantID) return null;
  const out: Reaction = { reactionKey, participantID };
  if (typeof r.emoji === "boolean") out.emoji = r.emoji;
  if (selfIDs?.has(participantID)) out.isSelf = true;
  return out;
}

/** The owner's own user IDs a raw chat or message shows: participants marked isSelf, the sender of the owner's messages. */
export function selfIDsIn(raw: unknown): string[] {
  if (!isObj(raw)) return [];
  const out: string[] = [];
  if (Array.isArray(raw.participants?.items)) for (const u of raw.participants.items) if (isObj(u) && u.isSelf === true && ok(idSchema, u.id)) out.push(u.id);
  if (raw.isSender === true && ok(idSchema, raw.senderID)) out.push(raw.senderID);
  return out;
}

/** What a chat's participant list says about one person: `avatar`, their picture as an asset URL (group chats only). */
export type Person = { name?: string; avatar?: string };

/** A number or an email address, without the invisible direction marks Contacts and iOS put around numbers. */
function isAddress(s: string): boolean {
  const t = s.replace(/[\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, "").trim();
  return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(t) || (/^\+?[\d\s().-]{7,24}$/.test(t) && t.replace(/\D/g, "").length >= 7);
}

/** A person's name: the network's, else their number or email. */
function personName(u: Raw): string | undefined {
  const name = typeof u.fullName === "string" && u.fullName.trim() ? u.fullName : [u.phoneNumber, u.email].find((v): v is string => typeof v === "string" && isAddress(v));
  return name ? sanitizeLine(name, MAX_NAME_LENGTH) || undefined : undefined;
}

/**
 * A raw chat's people by user ID (Beeper may list only some of a big group's), its other person if one-to-one, and the
 * owner's own picture (its isSelf participant's), for the owner's messages, in any chat.
 */
export function chatPeople(raw: unknown): Pick<MapOptions, "people" | "otherName" | "otherAvatar" | "group" | "selfAvatar"> {
  if (!isObj(raw)) return {};
  const group = raw.type === "group";
  const people = new Map<string, Person>();
  if (Array.isArray(raw.participants?.items))
    for (const u of raw.participants.items) {
      if (!isObj(u) || typeof u.id !== "string" || people.has(u.id)) continue;
      const name = personName(u);
      const avatar = group ? assetOf(u.imgURL) : undefined;
      people.set(u.id, { ...(name ? { name } : {}), ...(avatar ? { avatar } : {}) });
    }
  const channel = raw.kind === "channel";
  const other = group && !channel ? "" : line(raw.title, MAX_NAME_LENGTH);
  const otherAvatar = channel ? assetOf(raw.imgURL) : undefined;
  const selfAvatar = selfImageOf(raw);
  return { people, ...(other ? { otherName: other } : {}), ...(otherAvatar ? { otherAvatar } : {}), ...(group ? { group } : {}), ...(selfAvatar ? { selfAvatar } : {}) };
}

/** The owner's own picture a raw chat lists (its first isSelf participant's that is an asset URL). */
function selfImageOf(raw: Raw): string | undefined {
  if (Array.isArray(raw.participants?.items))
    for (const u of raw.participants.items) {
      const url = isObj(u) && u.isSelf === true ? assetOf(u.imgURL) : undefined;
      if (url) return url;
    }
  return undefined;
}

/** The owner's own picture a raw chat or account shows (a chat's isSelf participant's, an account's user's), with its account: [accountID, asset URL]. */
export function selfAvatarIn(raw: unknown): [string, string] | undefined {
  const accountID = isObj(raw) ? ok(idSchema, raw.accountID) : undefined;
  // A chat: its isSelf participant's. An account (GET /v1/accounts): its user's, the owner on that network (Beeper leaves
  // the owner's picture off most chats' participants, seen 2026-11-11 on X, LinkedIn, WhatsApp and Instagram).
  const url = accountID ? (selfImageOf(raw as Raw) ?? (isObj((raw as Raw).user) && !Array.isArray((raw as Raw).participants?.items) ? assetOf((raw as Raw).user.imgURL) : undefined)) : undefined;
  return accountID && url ? [accountID, url] : undefined;
}

/** Pictures (asset URLs) for user IDs a raw chat shows: its people but the owner, in any chat (a group's sender may be in a one-to-one chat too). */
export function avatarsIn(raw: unknown): [string, string][] {
  if (!isObj(raw) || !Array.isArray(raw.participants?.items)) return [];
  const out: [string, string][] = [];
  for (const u of raw.participants.items) {
    const url = isObj(u) && u.isSelf !== true && ok(idSchema, u.id) ? assetOf(u.imgURL) : undefined;
    if (url) out.push([u.id, url]);
  }
  return out;
}

/**
 * Names for user IDs a raw chat or message shows: its participants (their name, else number or email), the named
 * sender of a message someone else wrote, a chat's preview. Beeper lists only 20 of a chat's people with the chat
 * list, so a big group's preview may come from someone named only in another chat or in a message read before.
 */
export function namesIn(raw: unknown): [string, string][] {
  if (!isObj(raw)) return [];
  const out: [string, string][] = [];
  if (Array.isArray(raw.participants?.items))
    for (const u of raw.participants.items) {
      const name = isObj(u) && u.isSelf !== true && ok(idSchema, u.id) ? personName(u) : undefined;
      if (name) out.push([u.id, name]);
    }
  const id = ok(idSchema, raw.senderID);
  if (id && raw.isSender !== true && typeof raw.senderName === "string" && raw.senderName.trim()) {
    const name = sanitizeLine(raw.senderName, MAX_NAME_LENGTH);
    if (name) out.push([id, name]);
  }
  if (isObj(raw.preview)) out.push(...namesIn(raw.preview));
  return out;
}

/** The get_media URLs in a message's content: the file as it was sent, the small pictures, a video's still, the emoji. */
export function contentURLs(c: MessageContent | undefined): string[] {
  return [c?.original?.url, c?.about?.picture?.url, c?.poster?.url, ...(c?.pictures ?? []).map((p) => p.url), ...(c?.marks ?? []).map((m) => m.src)].filter((u) => u !== undefined);
}

export function mapMessage(raw: unknown, opts: MapOptions = {}): MessageItem | null {
  if (!isObj(raw)) return null;
  // A tapback as a message of its own is hidden: the reaction is on the message it was for.
  if (raw.isHidden === true && !opts.keepHidden) return null;
  const id = ok(idSchema, raw.id);
  const chatID = ok(chatIDSchema, raw.chatID);
  const accountID = ok(idSchema, raw.accountID);
  const senderID = ok(idSchema, raw.senderID);
  const timestamp = ok(iso, raw.timestamp);
  const sortKey = ok(sortKeySchema, raw.sortKey);
  if (!id || !chatID || !accountID || !senderID || !timestamp || !sortKey) return null;
  // The owner's own: the chat service says so, or the sender is one of the owner's IDs.
  const own = raw.isSender === true || !!opts.selfIDs?.has(senderID);
  const out: MessageItem = { id, chatID, accountID, senderID, timestamp, sortKey, type: messageTypeOf(raw.type), isSender: own };
  // No name with the message: the chat's participants, else a one-to-one chat's other person, else the name seen for the
  // ID elsewhere, name them (the owner's own messages need none).
  const given = typeof raw.senderName === "string" ? sanitizeLine(raw.senderName, MAX_NAME_LENGTH) : "";
  const name = given || (own ? undefined : opts.people?.get(senderID)?.name || opts.otherName || opts.names?.get(senderID));
  if (name) out.senderName = name;
  // Someone else's picture beside their messages in a group: the chat's people, else the picture seen for the ID elsewhere.
  // The owner's own, in any chat: the chat's isSelf participant's, else the owner's picture seen in another chat of the account.
  const avatar = own
    ? assetFrom(opts.selfAvatar ?? opts.selfAvatars?.get(accountID), opts)
    : opts.group
      ? assetFrom(opts.people?.get(senderID)?.avatar ?? opts.avatars?.get(senderID) ?? opts.otherAvatar, opts)
      : undefined;
  if (avatar) out.senderAvatarURL = avatar;
  if (typeof raw.text === "string") {
    const t = truncateText(sanitizeText(raw.text), MAX_MESSAGE_TEXT_LENGTH);
    out.text = t.text;
    if (t.truncated) out.textTruncated = true;
  }
  // What it is beyond its words, as the chat service says it. Its marks count in the text as sent: gone if that text was changed here.
  const content = ok(messageContent, raw.content);
  if (content && out.text !== raw.text) delete content.marks;
  if (content) {
    for (const url of contentURLs(content)) assetFrom(url, opts);
    if (Object.keys(content).length) out.content = content;
  }
  // The network's preview of its link (Beeper's Message.links: the sender's own, so the page asks no site): the first
  // one that is a link, not on a deleted message.
  const link = raw.isDeleted !== true && Array.isArray(raw.links) ? raw.links.find((l: unknown) => isObj(l) && typeof l.url === "string" && /^https?:\/\//.test(l.url)) : undefined;
  if (link) {
    const pic = assetFrom(link.img, opts);
    const width = num(link.imgSize?.width, 100_000);
    const height = num(link.imgSize?.height, 100_000);
    const title = line(link.title, 200);
    const description = line(link.summary, 300);
    const lp = ok(messageLinkPreviewSchema, {
      url: link.url,
      ...(title ? { title } : {}),
      ...(description && description !== title ? { description } : {}),
      ...(pic ? { image: { url: pic, ...(width && height ? { width: Math.max(1, Math.round(width)), height: Math.max(1, Math.round(height)) } : {}) } } : {}),
    });
    if (lp) out.linkPreview = lp;
  }
  const isUnread = bool(raw.isUnread);
  if (isUnread !== undefined) out.isUnread = isUnread;
  const isDeleted = bool(raw.isDeleted);
  if (isDeleted !== undefined) out.isDeleted = isDeleted;
  const editedAt = ok(iso, raw.editedTimestamp);
  if (editedAt) out.editedAt = editedAt;
  const reply = ok(idSchema, raw.linkedMessageID);
  if (reply) out.replyToMessageID = reply;
  if (Array.isArray(raw.attachments)) {
    const list = raw.attachments.slice(0, MAX_ATTACHMENTS_PER_MESSAGE).map((a: unknown) => mapAttachment(a, opts)).filter((a): a is Attachment => a !== null);
    // A shared Instagram reel's own video (hachi-bridged fetched it: resolve-media): the preview it came with
    // (posterImg) stays first, as a picture, so the card is drawn as before and the viewer finds the video after it.
    const video = list.length < MAX_ATTACHMENTS_PER_MESSAGE && (instagramMedia(out.linkPreview?.url) || instagramMedia(out.text?.trim())) ? raw.attachments.find((a: unknown) => isObj(a) && a.type === "video") : undefined;
    const poster = video ? assetFrom(video.posterImg, opts) : undefined;
    const v = poster ? list.find((a) => a.type === "video") : undefined;
    if (poster && v) list.unshift({ type: "img", url: poster, ...(v.width !== undefined && v.height !== undefined ? { width: v.width, height: v.height } : {}) });
    if (list.length) out.attachments = list;
  }
  if (Array.isArray(raw.reactions)) {
    const list = raw.reactions.map((r: unknown) => mapReaction(r, opts.selfIDs)).filter((r): r is Reaction => r !== null).slice(0, MAX_REACTIONS_PER_MESSAGE);
    if (list.length) out.reactions = list;
  }
  const status = raw.sendStatus?.status;
  if ((SEND_STATUSES as readonly string[]).includes(status)) out.sendStatus = status;
  // Who read the owner's message (Beeper's Message.seen): a time or true in a one-to-one chat, readers by ID in a group.
  if (own) {
    const seen = seenBy(raw.seen, opts);
    if (seen) out.seenBy = seen;
  }
  return out;
}

/** Beeper's Message.seen -> MessageItem.seenBy, the readers' names as senderName finds them; null when nobody read it. */
function seenBy(raw: unknown, opts: MapOptions): MessageItem["seenBy"] | null {
  const at = (v: unknown) => (typeof v === "string" ? ok(iso, v) : undefined);
  if (raw === true || typeof raw === "string") {
    const name = opts.otherName ? sanitizeLine(opts.otherName, MAX_NAME_LENGTH) : undefined;
    const when = at(raw);
    return [{ ...(name ? { name } : {}), ...(when ? { at: when } : {}) }];
  }
  if (!isObj(raw)) return null;
  const out: NonNullable<MessageItem["seenBy"]> = [];
  for (const [id, v] of Object.entries(raw)) {
    if (v !== true && typeof v !== "string") continue;
    const who = ok(idSchema, id);
    if (!who) continue;
    const named = opts.people?.get(who)?.name || opts.names?.get(who);
    const when = at(v);
    out.push({ id: who, ...(named ? { name: sanitizeLine(named, MAX_NAME_LENGTH) } : {}), ...(when ? { at: when } : {}) });
    if (out.length >= MAX_SEEN_BY) break;
  }
  return out.length ? out : null;
}

/**
 * A group with no picture of its own is drawn with some of its people's (as iMessage does): the first
 * MAX_MEMBER_AVATARS of its other people who have one, in Beeper's order, which does not move with each message.
 */
function memberAvatars(raw: Raw): string[] {
  const out: string[] = [];
  for (const [, url] of avatarsIn(raw)) if (out.length < MAX_MEMBER_AVATARS && !out.includes(url)) out.push(url);
  return out;
}

const DRAFT_CHAT_APPS = new Map<string, string>([
  ...Object.values(CHAT_APP_NAMES).map((name): [string, string] => [name.toLowerCase(), name]),
  ["twitter", CHAT_APP_NAMES.x],
  ["twitter/x", CHAT_APP_NAMES.x],
  ["x (twitter)", CHAT_APP_NAMES.x],
  ["facebook", CHAT_APP_NAMES.messenger],
  ["facebook messenger", CHAT_APP_NAMES.messenger],
  ["facebook/messenger", CHAT_APP_NAMES.messenger],
  ["sms", "SMS"],
  ["rcs", "RCS"],
]);

export function mapDraftChatRecipient(raw: unknown, chatID: string): ActionResult<"draft_recipient_preview"> {
  const unavailable = { recipient: null, app: null };
  if (!isObj(raw) || raw.id !== chatID || raw.isReadOnly === true || typeof raw.network !== "string") return unavailable;
  let app = DRAFT_CHAT_APPS.get(raw.network.trim().toLowerCase());
  if (!app) return unavailable;
  const participants: Raw[] = Array.isArray(raw.participants?.items) ? raw.participants.items.filter(isObj) : [];
  if (app === CHAT_APP_NAMES.imessage) {
    // Beeper groups every Apple Messages transport under iMessage. Only address fields in a
    // one-to-one chat can establish that it is a short-code SMS or business RCS thread.
    const others = participants.filter((p) => p.isSelf !== true);
    const other = others[0];
    if (raw.type !== "single" || !other || others.length !== 1) return unavailable;
    const sms = textSenderApp(other.phoneNumber) === "SMS";
    const rcs = textSenderApp(other.email) === "RCS";
    if (sms === rcs) return unavailable;
    app = sms ? "SMS" : "RCS";
  }
  const recipient = line(raw.title, MAX_TITLE_LENGTH) ?? "";
  if (!isDraftRecipientName(recipient)) return unavailable;
  const identifiers = new Set([raw.id, raw.localChatID, raw.accountID, ...participants.map((p) => p.id)]);
  if (identifiers.has(recipient) || recipient.split(/, | & /).some((part) => isAddress(part) || identifiers.has(part))) return unavailable;
  return { recipient, app };
}

/**
 * Beeper calls every Apple Messages thread iMessage, text messages too, and does not say which service a thread uses.
 * A one-to-one thread with a short code (3 to 6 digits), a Chinese service number (106…, China Mobile's 10086… and
 * 1252…) or a Google business sender (RCS, "…@rbm.goog") can only be a text message thread. Other text threads
 * still look like iMessage.
 */
function textSenderApp(v: unknown): "SMS" | "RCS" | null {
  if (typeof v !== "string") return null;
  const t = v.replace(/[\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, "").trim();
  if (/^[^\s@]+@rbm\.goog$/i.test(t)) return "RCS";
  if (/^\d{3,6}$/.test(t) || /^(?:\+?86)?(?:106\d{5,17}|10086\d{1,15}|1252\d{4,16})$/.test(t.replace(/[\s-]/g, ""))) return "SMS";
  return null;
}

function textThreadApp(raw: Raw, chatID: string, network: string): "SMS" | "RCS" | "ambiguous" | null {
  if (raw.type === "group" || !(network.toLowerCase() === "imessage" || chatID.startsWith("imsg##"))) return null;
  const others: Raw[] = Array.isArray(raw.participants?.items) ? raw.participants.items.filter((u: unknown): u is Raw => isObj(u) && u.isSelf !== true) : [];
  const preview = isObj(raw.preview) && raw.preview.isSender !== true ? raw.preview.senderName : undefined;
  let app: "SMS" | "RCS" | null = null;
  for (const sender of [raw.title, preview, ...others.flatMap((u) => [u.phoneNumber, u.email, u.fullName])]) {
    const found = textSenderApp(sender);
    if (app && found && app !== found) return "ambiguous";
    app ??= found;
  }
  return app;
}

export function mapChat(raw: unknown, opts: MapOptions = {}): ChatSummary | null {
  if (!isObj(raw)) return null;
  const id = ok(chatIDSchema, raw.id);
  const accountID = ok(idSchema, raw.accountID);
  if (!id || !accountID) return null;
  const out: ChatSummary = {
    id,
    accountID,
    network: line(raw.network, 64) || "Unknown",
    title: line(raw.title, MAX_TITLE_LENGTH) ?? "",
    type: raw.type === "group" ? "group" : "single",
    unreadCount: int(raw.unreadCount, 1_000_000_000) ?? 0,
    isPinned: raw.isPinned === true,
    isMuted: raw.isMuted === true,
    isArchived: raw.isArchived === true,
    lastActivity: ok(iso, raw.lastActivity) ?? null,
  };
  const mentions = int(raw.unreadMentionsCount, 1_000_000_000);
  if (mentions !== undefined) out.unreadMentionsCount = mentions;
  const lowPriority = bool(raw.isLowPriority);
  if (lowPriority !== undefined) out.isLowPriority = lowPriority;
  const readOnly = bool(raw.isReadOnly);
  if (readOnly !== undefined) out.isReadOnly = readOnly;
  const markedUnread = bool(raw.isMarkedUnread);
  if (markedUnread !== undefined) out.isMarkedUnread = markedUnread;
  // Task #371: hachi-bridged says it of an X chat that is still a message request (Beeper never does). Only when true.
  if (raw.isMessageRequest === true) out.isMessageRequest = true;
  const kind = CHAT_KINDS.find((k) => k === raw.kind);
  if (kind) out.kind = kind;
  const facts = ok(chatSummaryFacts, raw.facts);
  if (facts && Object.keys(facts).length) out.facts = facts;
  // A channel whose count the network does not say has none (0): not "0 people".
  const total = int(raw.participants?.total, 1_000_000_000);
  if (total || (total === 0 && kind !== "channel")) out.participantCount = total;
  const avatar = assetFrom(raw.imgURL, opts);
  if (avatar) out.avatarURL = avatar;
  else if (out.type === "group") {
    const members = memberAvatars(raw);
    if (members.length >= 2) out.memberAvatarURLs = members.map((u) => assetFrom(u, opts)!);
  }
  if (textThreadApp(raw, id, out.network)) out.textMessage = true;
  // A row's latest line draws no sender's picture: none is put in it.
  if ("preview" in raw) out.preview = raw.preview ? mapMessage(raw.preview, { ...chatPeople(raw), ...opts, keepHidden: true, group: false, selfAvatar: undefined, selfAvatars: undefined }) : null;
  return out;
}

const bridgeAppName = (bridge: unknown): string | undefined => {
  const app = isObj(bridge) ? chatAppOf(bridge) : null;
  return app ? CHAT_APP_NAMES[app] : undefined;
};

export function mapAccount(raw: unknown): Account | null {
  if (!isObj(raw)) return null;
  const accountID = ok(idSchema, raw.accountID);
  if (!accountID) return null;
  const out: Account = {
    accountID,
    // Beeper names no network for some bridges (a Discord login has only its bridge): the app's own name then, as Settings > Chats shows it.
    network: line(raw.network, 64) || bridgeAppName(raw.bridge) || "Unknown",
    status: (ACCOUNT_STATUSES as readonly string[]).includes(raw.status) ? raw.status : "unknown",
  };
  const u = isObj(raw.user) ? raw.user : {};
  const name = [u.displayText, u.fullName, u.username, u.phoneNumber, u.email].map((v) => line(v, MAX_NAME_LENGTH)).find((v) => v);
  if (name) out.name = name;
  const statusText = line(raw.statusText, 200);
  if (statusText) out.statusText = statusText;
  out.removable = typeof raw.loginID === "string" && raw.loginID.length > 0;
  return out;
}
