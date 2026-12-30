// HTML email in the page itself (2026-11-11), Gmail's way: the page fetches the email's HTML as text
// (POST /api/email/html), sanitizes it with DOMPurify and draws it in a shadow root, so a reopened email is
// there at once. Since 2026-11-12 there are two locks, the page's: its sanitizer (web/src/email/inline-view.ts,
// an allowlist, trackers out) and its CSP, whose script-src stays 'self' (styles go through the CSSOM). The
// connector no longer sanitizes what is shown: it checks the size, puts the message's own cid: pictures in as
// data: URIs, and sends the HTML as Gmail has it. There is no iframe any more.
// No schema and no import here: the page's inline renderer takes this file alone.

/** The email's HTML as Gmail has it; over it the page shows the text and "Open in Gmail". */
export const MAX_EMAIL_HTML_BYTES = 2 * 1024 * 1024;
/**
 * Task #201: where an email's pictures from elsewhere are shown from, EMAIL_IMAGE_PATH/<token> (cloud email-images.ts): the
 * cloud seals each picture's address in the HTML before the page has it, and fetches the picture itself, so the page loads
 * pictures from its own origin only (img-src has no https:) and the sender never sees the owner's address.
 */
export const EMAIL_IMAGE_PATH = "/api/email/image";
/** A sealed picture's address as the page may load it: this path and a token, and the page's seat (seat.ts) when it has one; nothing else (no other query, no more path). */
export const EMAIL_IMAGE_RE = /^\/api\/email\/image\/[A-Za-z0-9_-]{40,4000}(?:\?seat=[a-z0-9.-]{1,253}~[A-Za-z0-9_-]{1,64})?$/;

/** One cid: image made into a data: URI, and all of one message's. */
export const MAX_EMAIL_CID_IMAGE_BYTES = 4 * 1024 * 1024;
export const MAX_EMAIL_CID_TOTAL_BYTES = 8 * 1024 * 1024;

/** What the page's dark mode made of an email: dark in place, the sender's own dark version, or the white paper of old. */
export type EmailLook = "dark" | "own" | "paper";

/** Emails' HTML the page keeps in memory, by message id; the least recently shown go first. */
export const EMAIL_INLINE_LRU = 30;
/** Prefetches in flight at once; the owner's own open never waits behind them. */
export const EMAIL_PREFETCH_AT_ONCE = 2;

/**
 * On a successful POST /api/email/html. Text, never a document: nosniff, and a sandbox CSP for a response
 * opened by itself, so the bytes can only ever be read by our page's fetch and drawn by its sanitizer.
 */
export const EMAIL_HTML_HEADERS = {
  "Content-Type": "text/plain; charset=utf-8",
  "Cache-Control": "no-store",
  "X-Content-Type-Options": "nosniff",
  "Content-Security-Policy": "sandbox; default-src 'none'",
  "Referrer-Policy": "no-referrer",
  "Cross-Origin-Resource-Policy": "same-origin",
} as const;

// ---- tracking pictures: one set of rules for the page that draws an email and the connector that reads its words ----
// 1x1 and hidden images and a small list of tracker domains go. That does not catch everything: a sender can still see
// that a picture of theirs was loaded, and when. Never from the owner's IP: since task #201 every picture from elsewhere
// comes through the cloud (EMAIL_IMAGE_PATH above, cloud/src/email-images.ts), which fetches it itself.

/** Known open-tracking hosts (and everything under them). Small on purpose: an image from one of these is only ever a beacon. */
export const TRACKER_DOMAINS: readonly string[] = [
  "mailtrack.io", "mailsuite.com", "list-manage.com", "sendgrid.net", "mandrillapp.com", "sparkpostmail.com", "mailgun.org", "mixmax.com", "yesware.com", "bananatag.com", "mailfoogae.appspot.com", "getnotify.com", "superhuman.com",
  "cirrusinsight.com", "hubspotemail.net", "track.hubspot.com", "customer.io", "convertkit-mail.com", "returnpath.net", "emltrk.com", "doubleclick.net", "google-analytics.com", "pixel.wp.com", "tracking.tldrnewsletter.com", "beehiiv-tracking.com",
];

export function isTrackerHost(host: string): boolean {
  const h = host.toLowerCase().replace(/\.$/, "");
  return TRACKER_DOMAINS.some((d) => h === d || h.endsWith(`.${d}`));
}

/** A length as a number, or null: short enough to look at and no more than digits. */
export function cssLength(v: string): { n: number; unit: string } | null {
  const t = v.trim();
  if (t.length > 40) return null;
  const m = /^(-?)(\d{0,12}(?:\.\d{0,12})?)(px|pt|em|rem|%)?(?: *!important)?$/.exec(t);
  if (!m || !/\d/.test(m[2]!)) return null;
  return { n: Number(m[1]! + m[2]!), unit: m[3] ?? "" };
}
export const isZeroLength = (v: string): boolean => cssLength(v)?.n === 0;
/** 1 or less, in pixels (or points, or no unit): a picture no one can see. */
export const isTinyLength = (v: string): boolean => {
  const l = cssLength(v);
  return !!l && l.n <= 1 && (l.unit === "" || l.unit === "px" || l.unit === "pt");
};
/** Far off to the top or the left: how a preheader hides. */
export const isFarOffLength = (v: string): boolean => (cssLength(v)?.n ?? 0) <= -500;

/** Declarations, as [property, value] in lower case, that hide what they are on (display, visibility, opacity, a zero size). */
export function hidesBy(d: readonly (readonly [string, string])[]): boolean {
  return d.some(([p, v]) => (p === "display" && v.startsWith("none")) || (p === "visibility" && v.startsWith("hidden")) || (p === "opacity" && isZeroLength(v)) || ((p === "max-height" || p === "max-width" || p === "height" || p === "width") && isZeroLength(v)));
}

/** Declarations as written that put what they are on off the page: placed far to the top or left, or pushed there by a margin or an indent. */
export function offPageBy(d: readonly (readonly [string, string])[]): boolean {
  const placed = d.some(([p, v]) => p === "position" && /^(absolute|fixed)/.test(v));
  return d.some(([p, v]) => (placed && (p === "left" || p === "top" || p === "right" || p === "bottom") && isFarOffLength(v)) || ((p === "margin-left" || p === "margin-top" || p === "text-indent") && isFarOffLength(v)));
}

/** A picture no one can see: 1x1 or less by its width or height attribute, or by its style's (or zero there). */
export function tinyImageBy(width: string | null, height: string | null, d: readonly (readonly [string, string])[]): boolean {
  if (isTinyLength(width ?? "") || isTinyLength(height ?? "")) return true;
  return d.some(([p, v]) => (p === "width" || p === "height") && (isTinyLength(v) || isZeroLength(v)));
}
