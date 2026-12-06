// Helpers to turn arbitrary (possibly hostile) upstream text into values the validators accept.

/** Truncate to at most `max` UTF-16 units without splitting a surrogate pair. */
export function truncateText(s: string, max: number): { text: string; truncated: boolean } {
  if (s.length <= max) return { text: s, truncated: false };
  let end = max;
  const c = s.charCodeAt(end - 1);
  if (c >= 0xd800 && c <= 0xdbff) end -= 1;
  return { text: s.slice(0, end), truncated: true };
}

const LONE_SURROGATES = /[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/g;

/** For multi-line text: drop controls other than \t \n \r, replace lone surrogates with U+FFFD. */
export function sanitizeText(s: string): string {
  return s.replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]/g, "").replace(LONE_SURROGATES, "�");
}

/** For single-line fields (titles, names): controls become spaces, whitespace runs collapse, then truncate. */
export function sanitizeLine(s: string, max: number): string {
  const line = s
    .replace(LONE_SURROGATES, "�")
    .replace(/[\u0000-\u001f\u007f-\u009f]+/g, " ")
    .replace(/ {2,}/g, " ")
    .trim();
  return truncateText(line, max).text.trimEnd();
}

// Bodies that are HTML: they start with a block or inline formatting tag and close one (or break a
// line), or they carry a bridge's line break or link anywhere. Beeper's WhatsApp and X bridges send
// multi-line messages as "text<br>more<br><a href=…>…</a>" (seen on real chats, 2026-10-28). Other
// chat text that merely contains tags ("hi <b>x</b>", a code snippet) is shown as sent.
const HTML_TAGS = "p|div|span|b|i|u|strong|em|a|ul|ol|li|blockquote|h[1-6]";
const HTML_HINT = new RegExp(
  `^\\s*<(?:${HTML_TAGS}|br)(?:\\s[^<>]*)?\\/?>[\\s\\S]*(?:<\\/(?:${HTML_TAGS})>|<br\\s*\\/?>)|<br\\s*\\/?>|<a(?:\\s[^<>]*)?>[\\s\\S]*?<\\/a>`,
  "i",
);
// The few character references bridges escape in otherwise plain text (X sends "&amp;", some SMS
// senders "Msg&amp;Data"). Decoded on their own when the body is not HTML.
const PLAIN_ENTITY = /&(?:amp|lt|gt|quot|#39|#x27);/i;
const MATRIX_LINK = /^https:\/\/matrix\.to\/#\//i;
const ENTITIES: Record<string, string> = { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'", nbsp: " ", "#39": "'" };

/**
 * Some networks (LinkedIn InMail, some email-like bridges) hand Beeper message bodies as HTML.
 * Turns those into plain text with line breaks; text without HTML block/inline tags is returned
 * unchanged. Never produces markup: the result is plain text for a text node.
 */
export function htmlToPlainText(s: string): string {
  if (!HTML_HINT.test(s)) return PLAIN_ENTITY.test(s) ? decodeEntities(s) : s;
  const text = s
    .replace(/\r\n?/g, "\n")
    // Links keep their address so the page can still link them: "text (url)", or just the url.
    .replace(/<a\s[^<>]*?href\s*=\s*"([^"]*)"[^<>]*>([\s\S]*?)<\/a>/gi, (_m, href: string, inner: string) => {
      const label = inner.replace(/<[^<>]*>/g, "").trim();
      // A mention ("@name" linking to a matrix.to user page) reads as the name only.
      if (MATRIX_LINK.test(decodeEntities(href))) return label || href;
      return !label || label === href || href.includes(label.replace(/…$/, "")) ? href : `${label} (${href})`;
    })
    .replace(/<br\s*\/?>/gi, "\n")
    .replace(/<li(?:\s[^<>]*)?>/gi, "• ")
    // A block starts on a new line: marked here, merged with a line break the previous block already ended with.
    .replace(/<(?:p|div|ul|ol|blockquote|h[1-6])(?:\s[^<>]*)?>/gi, "\u0001")
    .replace(/<\/(?:p|div|li|ul|ol|blockquote|h[1-6])>/gi, "\n")
    .replace(/\n\u0001/g, "\n")
    .replace(/\u0001/g, "\n")
    .replace(/<\/?[a-z][a-z0-9]*(?:\s[^<>]*)?\/?>/gi, "")
    .replace(/&(#x[0-9a-f]{1,6}|#[0-9]{1,7}|[a-z]+[0-9]*);/gi, decodeEntity)
    .replace(/[ \t]+\n/g, "\n")
    .replace(/\n{3,}/g, "\n\n");
  return text.trim();
}

function decodeEntity(m: string, e: string): string {
  const k = e.toLowerCase();
  if (k in ENTITIES) return ENTITIES[k]!;
  const code = k.startsWith("#x") ? parseInt(k.slice(2), 16) : k.startsWith("#") ? parseInt(k.slice(1), 10) : NaN;
  return Number.isInteger(code) && code > 0 && code <= 0x10ffff && !(code >= 0xd800 && code <= 0xdfff) ? String.fromCodePoint(code) : m;
}

function decodeEntities(s: string): string {
  return s.replace(/&(#x[0-9a-f]{1,6}|#[0-9]{1,7}|[a-z]+[0-9]*);/gi, decodeEntity);
}

const POST_NETWORKS: [RegExp, string][] = [
  [/(^|\.)instagram\.com$/i, "Instagram"],
  [/(^|\.)facebook\.com$|(^|\.)fb\.watch$/i, "Facebook"],
  [/(^|\.)tiktok\.com$/i, "TikTok"],
  [/(^|\.)(x|twitter)\.com$/i, "X"],
  [/(^|\.)threads\.(net|com)$/i, "Threads"],
  [/(^|\.)youtube\.com$|(^|\.)youtu\.be$/i, "YouTube"],
];

/**
 * A shared post in a message body, as Beeper's Instagram bridge sends it:
 * `<strong>{author} {caption…}</strong><p><a href="https://www.instagram.com/p/…">…</a></p>`, or as
 * Beeper's chat list gives the same message, in Markdown: `**{author} {caption…}**\n[…](https://www.instagram.com/p/…)`.
 * Returns null for anything else. All parts are plain text; the url is https only.
 */
export function parseSharedPost(body: string): { network: string; url: string; author?: string; caption?: string } | null {
  if (typeof body !== "string" || body.length > 20_000) return null;
  const html = /^\s*<strong>([\s\S]*?)<\/strong>\s*(?:<p>\s*)?<a\s[^<>]*?href\s*=\s*"(https:\/\/[^"\s<>]+)"[^<>]*>[\s\S]*?<\/a>\s*(?:<\/p>)?\s*$/i.exec(body);
  const md = html ? null : /^\s*\*\*([\s\S]*?)\*\*\s*\[[^\[\]]*\]\((https:\/\/[^\s()<>]+)\)\s*$/.exec(body);
  const m = html ?? md;
  if (!m) return linkAlonePost(body);
  const url = html ? m[2]!.replace(/&amp;/g, "&") : m[2]!;
  let host: string;
  try {
    host = new URL(url).hostname;
  } catch {
    return null;
  }
  const network = POST_NETWORKS.find(([re]) => re.test(host))?.[1];
  if (!network) return null;
  const head = html ? htmlToPlainText(`<p>${m[1]}</p>`).trim() : m[1]!.trim();
  const out: { network: string; url: string; author?: string; caption?: string } = { network, url };
  // Instagram puts the poster's username first.
  const first = /^([A-Za-z0-9._]{1,30})(?:\s+|$)([\s\S]*)$/.exec(head);
  if (network === "Instagram" && first) {
    out.author = first[1]!;
    if (first[2]!.trim()) out.caption = first[2]!.trim();
  } else if (head) out.caption = head;
  return out;
}

/**
 * A shared Instagram post or reel as hachi-bridged (mautrix-meta) sends it: no poster or caption line, only its link, in
 * Markdown `[…](https://www.instagram.com/reel/…)` or HTML `<p><a href="…">…</a></p>` (the poster picture is the message's
 * attachment). Only a link to a post or reel: any other link alone stays a link.
 */
function linkAlonePost(body: string): { network: string; url: string } | null {
  const html = /^\s*(?:<p>\s*)?<a\s[^<>]*?href\s*=\s*"(https:\/\/[^"\s<>]+)"[^<>]*>[^<>]*<\/a>\s*(?:<\/p>)?\s*$/i.exec(body);
  const md = html ? null : /^\s*\[[^\[\]]*\]\((https:\/\/[^\s()<>]+)\)\s*$/.exec(body);
  const raw = (html ?? md)?.[1];
  if (!raw) return null;
  const url = html ? raw.replace(/&amp;/g, "&") : raw;
  return instagramMedia(url) ? { network: "Instagram", url } : null;
}

/** A post or reel on Instagram: its kind and its shortcode. */
export type InstagramMedia = { kind: "post" | "reel"; code: string };

/** The post or reel an Instagram link is (instagram.com/p/…, /reel/…, /reels/…, /tv/…, also under a username), or null. */
export function instagramMedia(url: string | undefined): InstagramMedia | null {
  if (!url) return null;
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    return null;
  }
  if (u.protocol !== "https:" || !/^(?:www\.|m\.)?instagram\.com$/i.test(u.hostname)) return null;
  const m = /^\/(?:[A-Za-z0-9._]{1,30}\/)?(p|reels?|tv)\/([A-Za-z0-9_-]{5,40})\/?$/.exec(u.pathname);
  return m ? { kind: m[1] === "p" ? "post" : "reel", code: m[2]! } : null;
}

/** An X post's link (x.com, twitter.com, mobile., any query): its ID; null for anything else. */
export function xPostID(url: string | undefined): string | null {
  if (!url) return null;
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    return null;
  }
  if (u.protocol !== "https:" || !/^(?:www\.|mobile\.)?(?:x|twitter)\.com$/i.test(u.hostname)) return null;
  const m = /^\/(?:[A-Za-z0-9_]{1,15}|i\/web|i)\/status(?:es)?\/(\d{1,25})(?:\/(?:photo|video)\/\d)?\/?$/.exec(u.pathname);
  return m ? m[1]! : null;
}

/**
 * Task #75: the third site a page of ours may frame (appHtmlHeaders' frame-src): InstaBox's viewer of Hachi's computer's
 * screen, where the owner signs in to sites in its browser themselves. Its links are `${origin}/desktop/<machine>#token=...`.
 */
export const HACHI_SCREEN_ORIGIN = "https://dashboard.instabox.sh";
/** Task #97: where the page itself reads Hachi's computer's screen from (InstaBox's VNC stream of a machine). */
export const HACHI_SCREEN_STREAM_ORIGIN = "wss://api.instabox.sh";

/** A link to Hachi's screen as the agent Worker made it, or null for anything else (never framed then). */
export function hachiScreenURL(v: string): string | null {
  let u: URL;
  try {
    u = new URL(v);
  } catch {
    return null;
  }
  return u.origin === HACHI_SCREEN_ORIGIN && /^\/desktop\/[A-Za-z0-9_-]{1,64}$/.test(u.pathname) && !u.search && !u.username && !u.password ? u.href : null;
}

/**
 * HAC-102 item 9: where Hachi's browser is in the cloud (Browser Use), the owner signs in to a site in its live view, framed
 * in the sign-in card's dialog (appHtmlHeaders' frame-src). Its links are `${origin}/#wss=<that browser's own address>` (before: `?wss=`).
 */
export const HACHI_BROWSER_LIVE_ORIGIN = "https://live.browser-use.com";
/** A live view of Hachi's browser as the agent Worker handed it on, or null for anything else (never framed then). */
export function hachiBrowserLiveURL(v: string): string | null {
  let u: URL;
  let to: URL;
  // Task #364: Browser Use now puts the browser's address after `#` (`/#wss=…`, kept off its server); before, after `?`.
  // Exactly one of the two, holding `wss` alone.
  let params: URLSearchParams;
  try {
    u = new URL(v);
    if (u.search && u.hash) return null;
    params = u.hash ? new URLSearchParams(u.hash.slice(1)) : u.searchParams;
    to = new URL(params.get("wss") ?? "");
  } catch {
    return null;
  }
  const keys = [...params.keys()];
  if (u.origin !== HACHI_BROWSER_LIVE_ORIGIN || u.pathname !== "/" || u.username || u.password || keys.length !== 1 || keys[0] !== "wss") return null;
  return (to.protocol === "https:" || to.protocol === "wss:") && to.hostname.endsWith(".cdp.browser-use.com") && !to.username && !to.password ? u.href : null;
}
/** The sign-in card's viewer: Hachi's computer's screen, or its browser's live view. */
export const hachiSignInViewerURL = (v: string): string | null => hachiScreenURL(v) ?? hachiBrowserLiveURL(v);

/** The other site a page of ours may frame for X (appHtmlHeaders' frame-src): X's own embed of a post. */
export const X_EMBED_ORIGIN = "https://platform.twitter.com";

/** X's own embed of a post (its video plays there), dark, without X's tracking. */
export function xEmbedURL(id: string): string {
  return `${X_EMBED_ORIGIN}/embed/Tweet.html?id=${id}&theme=dark&dnt=true`;
}

/** X's page of a post (the app opens it when it is installed). */
export function xPostURL(id: string, handle?: string): string {
  return `https://x.com/${handle ?? "i"}/status/${id}`;
}

/**
 * Whether a link's card shows its picture large, across the card over its words (as Messages, WhatsApp and Slack do),
 * or small beside them: large for a picture of some size that is not a tall strip or a little icon, or one the page asks
 * to be large (twitter:card summary_large_image); without a size, only when asked.
 */
export function linkPictureLarge(width?: number, height?: number, asked?: boolean): boolean {
  if (!width || !height) return !!asked;
  return width >= 300 && height >= 150 && width / height >= 0.75;
}

/** A large picture's frame (height over width): its own shape, kept between 1.91:1 and 4:5 as cards keep it. */
export function linkPictureFrame(width?: number, height?: number): number {
  if (!width || !height) return 1 / 1.91;
  return Math.min(1.25, Math.max(1 / 1.91, height / width));
}

/** The one other site a page of ours may frame (web.ts appHtmlHeaders' frame-src): Instagram's own embed of a post or reel. */
export const INSTAGRAM_EMBED_ORIGIN = "https://www.instagram.com";

/** Instagram's own embed of it (served to any frame, measured by its messages: `MEASURE`). */
export function instagramEmbedURL(m: InstagramMedia): string {
  return `${INSTAGRAM_EMBED_ORIGIN}/${m.kind === "reel" ? "reel" : "p"}/${m.code}/embed/`;
}

/** Instagram's page of it, without the share's tracking parameters. */
export function instagramPageURL(m: InstagramMedia): string {
  return `https://www.instagram.com/${m.kind === "reel" ? "reel" : "p"}/${m.code}/`;
}

/**
 * The shape (height over width) an Instagram post's or reel's media takes, from its picture's size: a reel its video's
 * own (most are 9:16), a post its picture's within what Instagram shows (1.91:1 to 4:5). The cards keep this frame from
 * the poster to the playing media, so nothing around them moves.
 */
export function instagramFrame(kind: InstagramMedia["kind"], width?: number, height?: number): number {
  const known = typeof width === "number" && typeof height === "number" && width > 0 && height > 0;
  const r = known ? height / width : kind === "reel" ? 16 / 9 : 1;
  return Math.min(Math.max(r, 1 / 1.91), kind === "reel" ? 16 / 9 : 1.25);
}
