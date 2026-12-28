// What a message is beyond its words: MessageItem.content. bridged's converters write it (bridged/msgpart, the key
// im.hachi.content), its reader completes it, and the connector and the cloud pass it on as it is. The two shapes are held
// together by one fixture, bridged/msgpart/testdata/content.json, which both packages' tests read.
import { aboutWords, kindWords, snapWords } from "./i18n/message-content.ts";
import {
  MAX_MESSAGE_TEXT_LENGTH,
  MAX_NAME_LENGTH,
  MAX_REACTION_KEY_LENGTH,
  MAX_URL_LENGTH,
  MESSAGE_ABOUT_TEXT_MAX,
  MESSAGE_GROUP_MAX,
  MESSAGE_HREFS_MAX,
  MESSAGE_MARKS_MAX,
  MESSAGE_PICTURES_MAX,
  MESSAGE_POST_REACTIONS_MAX,
} from "./limits.ts";
import { array, assetUrl, facts, integer, isoDateTime, known, literal, optional, refine, string, text, type Infer } from "./schema.ts";
import { MIME_RE } from "./shapes.ts";

export type MessageKind = keyof typeof kindWords;
/**
 * What a message is, when its words alone do not say it: each has its words. To add one: there, in bridged/msgpart and in
 * the fixture; an older reader reads it as "unknown".
 */
export const MESSAGE_KINDS = Object.keys(kindWords) as MessageKind[];

/**
 * The last four are what a person can press or see in place of words. button: `href` opens; with a "code" mark inside, that
 * is copied; with neither, the chat opens in its own app. reply: sends exactly its words as an answer to this message.
 * command: sends exactly its words. emoji: `src` is drawn in place of its words, a plain emoji.
 */
export const TEXT_MARKS = ["bold", "italic", "strike", "underline", "code", "pre", "quote", "hidden", "link", "mention", "button", "reply", "command", "emoji"] as const;
/** `at` and `len` count UTF-16 units of the message's `text`. A kind this version does not know is "plain": drawn as text. */
export const textMark = facts({
  at: integer({ min: 0, max: MAX_MESSAGE_TEXT_LENGTH }),
  len: integer({ min: 1, max: MAX_MESSAGE_TEXT_LENGTH }),
  kind: known(TEXT_MARKS, "plain"),
  /** "link" and "button" only. */
  href: optional(string({ min: 8, max: MAX_URL_LENGTH, pattern: /^https?:\/\/[\x21-\x7e]+$/, format: "http-url" })),
  /** "emoji" only: its picture (get_media). */
  src: optional(assetUrl()),
});
export type TextMark = Infer<typeof textMark>;

/** A small picture beside a message (get_media). */
export const messagePicture = facts({ url: assetUrl(), width: optional(integer({ min: 1, max: 100_000 })), height: optional(integer({ min: 1, max: 100_000 })) });
export type MessagePicture = Infer<typeof messagePicture>;

/** What the message answers or passes on, in the network's own words: a message Hachi may not have, a note, a story; or a forward. */
export const messageAbout = facts({
  of: known(["message", "note", "story", "forward"], "message"),
  /** Who wrote it (a forward: whom it is from). */
  name: optional(string({ min: 1, max: MAX_NAME_LENGTH })),
  text: optional(text({ min: 1, max: MESSAGE_ABOUT_TEXT_MAX })),
  picture: optional(messagePicture),
  /** A forward: passed on many times already, or somebody's story. A story: "mine", the account's own. */
  how: optional(known(["many", "story", "mine"], undefined)),
});
export type MessageAbout = Infer<typeof messageAbout>;

export const messageContent = facts({
  /** The order they are drawn in: by `at`, the outer first. They may nest. */
  marks: optional(
    refine(array(textMark, { max: MESSAGE_MARKS_MAX }), (m) => (m.reduce((n, x) => n + (x.href?.length ?? 0) + (x.src?.length ?? 0), 0) > MESSAGE_HREFS_MAX ? "too many addresses" : null)),
  ),
  about: optional(messageAbout),
  kind: optional(known(MESSAGE_KINDS, "unknown")),
  /** When an "event" or a "call_scheduled" takes place, or a "giveaway", an "admin_invite" or a "live_location" ends. */
  at: optional(isoDateTime()),
  /** When an "event" ends; `at` is its start. */
  end: optional(isoDateTime()),
  /** Of a "call_scheduled", when the network says which. */
  call: optional(known(["voice", "video"], undefined)),
  /** Of a "giveaway" or a "giveaway_result": how long the membership is. */
  months: optional(integer({ min: 1, max: 120 })),
  /** Its picture or video is covered until a tap. */
  hidden: optional(literal(true)),
  /** The file as it was sent, when its attachment is a version a browser can draw (a HEIC photo as a JPEG): what Download gives. */
  original: optional(facts({
    url: assetUrl(),
    name: optional(string({ min: 1, max: 255 })),
    mimeType: optional(string({ min: 3, max: 255, pattern: MIME_RE, format: "mime" })),
    size: optional(integer({ min: 0, max: Number.MAX_SAFE_INTEGER })),
  })),
  /** A "song": its cover. Another card: the small pictures under it. */
  pictures: optional(array(messagePicture, { max: MESSAGE_PICTURES_MAX })),
  /** The small still that came with its video. */
  poster: optional(messagePicture),
  /** The same on each part of what was one message on the network (an album, a row of cards): drawn as one. */
  group: optional(string({ min: 1, max: MESSAGE_GROUP_MAX })),
  /** It disappears after a time. */
  timed: optional(literal(true)),
  /** The owner's own: not sent yet, because the app is not connected. It goes by itself. */
  waiting: optional(literal(true)),
  /** A channel's post, as its network last counted it: an absent number is not known. */
  post: optional(facts({
    /** Who signed it. */
    by: optional(string({ min: 1, max: MAX_NAME_LENGTH })),
    views: optional(integer({ min: 0, max: Number.MAX_SAFE_INTEGER })),
    forwards: optional(integer({ min: 0, max: Number.MAX_SAFE_INTEGER })),
    reactions: optional(array(facts({ key: string({ min: 1, max: MAX_REACTION_KEY_LENGTH }), count: integer({ min: 1, max: Number.MAX_SAFE_INTEGER }) }), { max: MESSAGE_POST_REACTIONS_MAX })),
  })),
});
export type MessageContent = Infer<typeof messageContent>;

/** Instagram and Messenger have a word of their own for a story (in Chinese). `network`: as on the chat. */
const ofSnaps = (network?: string) => network === "Instagram" || network === "Messenger";

/** What a message of this kind is, in the page's language ("Missed call"). */
export const messageKindWord = (kind: MessageKind, network?: string): string => (ofSnaps(network) && kind in snapWords ? snapWords[kind as keyof typeof snapWords] : kindWords[kind]);

/** The small line above what a message answers or passes on ("Forwarded from Ana"). */
export function messageAboutWord(a: MessageAbout, network?: string): string {
  if (a.of === "forward") return a.how === "many" ? aboutWords.forwardMany : a.how === "story" ? aboutWords.forwardStory : a.name ? aboutWords.forwardFrom(a.name) : aboutWords.forward;
  if (a.of !== "story") return aboutWords[a.of];
  const words = ofSnaps(network) ? snapWords : aboutWords;
  return a.how === "mine" ? words.aboutMyStory : words.aboutStory;
}
