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

/** A link to a video page: an Instagram reel, a Facebook reel or video. Its card has a play mark over its picture. */
export const isVideoLink = (url: string): boolean =>
  instagramMedia(url)?.kind === "reel" || /^https:\/\/(?:(?:[\w-]+\.)?facebook\.com\/(?:reel\/|watch\b|[^/?#]+\/videos\/|share\/[rv]\/)|fb\.watch\/)/i.test(url);

/** A card's line without its site's name at the end (Facebook's previews say it there): the card says the site under it. */
export function withoutSite(line: string, host: string): string {
  const at = line.lastIndexOf(" ") + 1;
  return line.slice(at).toLowerCase().replace(/^www\./, "") === host ? line.slice(0, at).trim() : line;
}

/** A post or reel on Instagram: its kind, its shortcode, and which of a post's pictures the link opens (not said: the first). */
export type InstagramMedia = { kind: "post" | "reel"; code: string; at?: number };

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
  const at = /^[1-9]\d?$/.exec(u.searchParams.get("img_index") ?? "");
  return m ? { kind: m[1] === "p" ? "post" : "reel", code: m[2]!, ...(at ? { at: Number(at[0]) } : {}) } : null;
}

/** A place someone sent, as its card's link (bridged localmatrix readPlace): a point on a map. */
export const isPlaceLink = (url: string): boolean => /^https:\/\/maps\.google\.com\/\?q=-?\d/.test(url);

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
  return `https://www.instagram.com/${m.kind === "reel" ? "reel" : "p"}/${m.code}/${m.at ? `?img_index=${m.at}` : ""}`;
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
