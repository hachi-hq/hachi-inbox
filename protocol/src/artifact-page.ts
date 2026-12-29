// HTML artifacts, "Pages" (task #305, 2026-12-02; design/html-artifacts.md): an
// artifact whose first file is index.html is shown as a page in a frame in the artifact pane. This file is the pure part
// the cloud, the web and the web's mock all share: the sandbox's address, its headers, the bridge tag and the messages.
//
// - The model (Raft's): every artifact gets its own origin, `<label>.<SANDBOX_DOMAIN>` (hachiusercontent.com), a site
//   apart from the app's, with nothing on it: no cookies, no access to the app, its own localStorage. The app frames it
//   with sandbox="allow-scripts allow-same-origin" (same-origin is the artifact's OWN origin, safe only because that
//   origin is another site), no popups, no top navigation, no forms, no downloads.
// - The label: an artifact id (art_ + 16 base64url characters, case-sensitive, may hold "_" and "-") is not a DNS label.
//   Lower-casing it could make two ids into one host, so the label is the RFC 4648 base32 (a-z2-7, no padding) of the 12
//   bytes those 16 characters stand for: always 20 characters, and reversible (artifactIdOfSandboxLabel), so the sandbox
//   checks that the host is the ticket's artifact.
// - The address: `<scheme>://<label>.<domain>[:<port>]/<prefix>/<ticket>/<file name>`. The scheme and port follow the
//   app's origin (https: none; http, local and tests: the app's port). The ticket is minted by the cloud for the
//   signed-in owner only and lives ARTIFACT_PAGE_TICKET_TTL_MS (15 minutes); the app mints a new one each time it mounts
//   the frame. A page left open longer that then reads a file gets 403: accepted for v1.
// - The CSP (artifactPageCsp): the page may load only its own files and inline code; no fetch, script, style, picture or
//   font from any other host (decided: v1 pages have no network), no frames, no workers, no forms; frame-ancestors is the
//   app alone. What a CSP cannot close, accepted as the known limits of v1 (security review of task #305): a script in a
//   page can still reach a server of its choice by WebRTC (an ICE/STUN server's DNS name and address; `webrtc 'block'`
//   is sent, but browsers do not all enforce it yet, and hiding RTCPeerConnection is undone by an about:blank frame) and,
//   in Chromium, by DNS look-ups of <link rel=dns-prefetch|preconnect> (X-DNS-Prefetch-Control: off is sent; Chromium does
//   not promise to honour it for explicit links). Both leak only what the page itself holds (the data Hachi put in it,
//   and the ticket, which names the account); nothing of the app. So "no network" means no fetch and no load, not no
//   packet at all.
// - One site for all of them: hachiusercontent.com is not (yet) on the Public Suffix List, so every artifact's origin,
//   every user's, prod's and dev's, is ONE site for the browser. A page can set a cookie on the whole domain (cookie
//   tossing, or a "cookie bomb" that makes every later sandbox request too big until the browser's cookies for it are
//   cleared; the sandbox itself never reads a cookie), and Chrome may put the pages in one renderer. Ops: submit the
//   domain to the PSL (as googleusercontent.com is) to make each label its own site.
// - The bridge: every html answer gets `<script src="/<prefix>/_bridge.js"></script>` right after <head> (withPageBridge).
//   It is the page's only way to the app (postMessage: ready, theme, open, copy, error), so a page Hachi wrote needs
//   nothing of its own to follow the theme, open a link in a new tab, copy, or report an error.
// - Why hachi-ui.css is linked RELATIVELY (href="hachi-ui.css"), not at the root as the spec first said: prod and dev share
//   one zone; Cloudflare's most specific route wins (`*.hachiusercontent.com/dev/*`, the dev Worker, beats
//   `*.hachiusercontent.com/*`, prod), so a root path always reaches PROD, also from a dev page. A relative link and the
//   prefixed bridge tag keep every request of a page inside its own environment's prefix.
/** How long a page's ticket opens its files (the sandbox answers 403 after it; the app mints a new one on each mount). */
export const ARTIFACT_PAGE_TICKET_TTL_MS = 15 * 60_000;
/** The sandbox's style sheet, served without a ticket (artifact-page-assets.ts HACHI_UI_CSS). */
export const PAGE_CSS_NAME = "hachi-ui.css";
/** The bridge, served without a ticket and injected into every html answer (artifact-page-assets.ts PAGE_BRIDGE_JS). */
export const PAGE_BRIDGE_NAME = "_bridge.js";
/** Names the sandbox keeps for itself: an artifact's file with one of these names is never served (the static file wins). */
export const PAGE_RESERVED_NAMES: readonly string[] = Object.freeze([PAGE_CSS_NAME, PAGE_BRIDGE_NAME]);
/** hachi.copy's text, at most (characters). */
export const PAGE_COPY_MAX = 20_000;
/** An address the page asks the app to open, at most (characters). */
export const PAGE_OPEN_MAX = 2048;
/** An error's message the app keeps, at most (characters; "Ask Hachi to fix" sends it whole). */
export const PAGE_ERROR_MAX = 500;
/** An error's message the pane's strip shows (characters). */
export const PAGE_ERROR_SHOWN = 80;
/** copy and open, each on its own: at most `count` in any `windowMs` (a sliding window); more are dropped. */
export const PAGE_BURST = Object.freeze({ count: 5, windowMs: 10_000 } as const);
/** A sandbox host's first label (artifactSandboxLabel). */
export const PAGE_LABEL_PATTERN = /^[a-z2-7]{20}$/;
/** SANDBOX_PATH_PREFIX: "a" on prod, "dev" on dev. */
export const PAGE_PREFIX_PATTERN = /^[a-z0-9-]{1,16}$/;

const ARTIFACT_ID_RE = /^art_[A-Za-z0-9_-]{16}$/;
const B64URL = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
const B32 = "abcdefghijklmnopqrstuvwxyz234567";

/** The 20-character host label of an artifact (D2). Throws on anything but an artifact id. */
export function artifactSandboxLabel(id: string): string {
  if (typeof id !== "string" || !ARTIFACT_ID_RE.test(id)) throw new Error("not an artifact id");
  // 16 base64url characters are exactly 96 bits (12 bytes): no padding, every such string canonical. 96 bits in base32
  // are 20 characters of 5 bits, the last 4 bits zero (RFC 4648, unpadded). Small numbers only, no BigInt.
  return regroup(Array.from(id.slice(4), (ch) => B64URL.indexOf(ch)), 6, 5).map((v) => B32[v]).join("");
}

/** Bits regrouped: each value of `from` bits, most significant first, into values of `to` bits; the last one zero-filled. */
function regroup(values: readonly number[], from: number, to: number): number[] {
  const out: number[] = [];
  let acc = 0;
  let n = 0;
  for (const v of values) {
    acc = (acc << from) | v;
    n += from;
    while (n >= to) {
      n -= to;
      out.push((acc >> n) & ((1 << to) - 1));
    }
    acc &= (1 << n) - 1;
  }
  if (n > 0) out.push((acc << (to - n)) & ((1 << to) - 1));
  return out;
}

/** The artifact id a host label stands for, or null when it is not one artifactSandboxLabel makes (so one id has one host). */
export function artifactIdOfSandboxLabel(label: string): string | null {
  if (typeof label !== "string" || !PAGE_LABEL_PATTERN.test(label)) return null;
  const values = Array.from(label, (ch) => B32.indexOf(ch));
  // The last 4 bits are padding: a label with any of them set is another spelling of the same bytes, not ours.
  if ((values[19]! & 15) !== 0) return null;
  // 20 x 5 = 100 bits: the first 96 are the 16 base64url characters; the leftover 4 (zero) make no character.
  return `art_${regroup(values, 5, 6).slice(0, 16).map((v) => B64URL[v]).join("")}`;
}

/**
 * The other pages that may frame the app (the Worker var FRAME_ANCESTORS): on dev the team's ops page, which shows the real
 * dev app beside a Pup's test panel (task #11, 2026-12-07); on production a company's own workspace,
 * which has Hachi in its left rail (task #368, 2026-12-28). Whole https origins, one space between two,
 * and nothing else (a keyword, "*", a path or ";" would add to the policy): one wrong name and none counts. Unset: never framed.
 */
const FRAME_ANCESTOR_RE = /^https:\/\/[a-z0-9-]+(?:\.[a-z0-9-]+)+(?: https:\/\/[a-z0-9-]+(?:\.[a-z0-9-]+)+)*$/;
export const isFrameAncestor = (v: unknown): v is string => typeof v === "string" && FRAME_ANCESTOR_RE.test(v);

/**
 * The page's CSP: the spec's word for word, plus `webrtc 'block'` (CSP Level 3; the security review of task #305: a
 * browser that knows it closes WebRTC, the others ignore it); frame-ancestors is the app's origin alone.
 */
export function artifactPageCsp(appOrigin: string, frameAncestor?: string): string {
  // The app itself may sit in another page (isFrameAncestor), so a Page in the app has that one as an ancestor too.
  const also = frameAncestor && isFrameAncestor(frameAncestor) ? ` ${frameAncestor}` : "";
  return (
    "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; " +
    "font-src 'self' data:; media-src 'self' data: blob:; connect-src 'self'; frame-src 'none'; child-src 'none'; " +
    `worker-src 'none'; object-src 'none'; form-action 'none'; base-uri 'self'; webrtc 'block'; frame-ancestors ${originOf(appOrigin)}${also}`
  );
}

/** Every powerful feature denied: a page asks the app for what it needs (copy), never the browser. */
export const PAGE_PERMISSIONS_POLICY =
  "accelerometer=(), autoplay=(), camera=(), clipboard-read=(), clipboard-write=(), display-capture=(), encrypted-media=(), fullscreen=(), geolocation=(), gyroscope=(), hid=(), magnetometer=(), microphone=(), midi=(), payment=(), picture-in-picture=(), publickey-credentials-get=(), screen-wake-lock=(), serial=(), usb=(), xr-spatial-tracking=()";

/**
 * The headers of every sandbox answer (also its 403s and 404s). No Set-Cookie ever. "file": a version never changes, but
 * the ticket in its path expires, so private and short; "static": the style sheet and the bridge, the same for everyone;
 * "error": every answer but a 200 (403, 404, 405, 416, 500) is never kept, so a passing failure is not shown again from
 * the browser's cache for that ticket's address (review of task #305). X-DNS-Prefetch-Control: off, which a page cannot
 * turn back on, keeps the browser from looking up the hosts of the page's links (see the top of this file for its limit).
 */
export function artifactPageHeaders(appOrigin: string, contentType: string, cache: "file" | "static" | "error", frameAncestor?: string): Record<string, string> {
  return {
    "Content-Type": contentType,
    "Content-Security-Policy": artifactPageCsp(appOrigin, frameAncestor),
    "X-Content-Type-Options": "nosniff",
    "Referrer-Policy": "no-referrer",
    "Cross-Origin-Resource-Policy": "same-site",
    "Permissions-Policy": PAGE_PERMISSIONS_POLICY,
    "X-DNS-Prefetch-Control": "off",
    // no-transform: Cloudflare then adds nothing to the answer (its Web Analytics beacon was put into every page; the CSP
    // blocked it, task #305's production run).
    "Cache-Control": cache === "static" ? "public, max-age=3600, no-transform" : cache === "error" ? "no-store, no-transform" : "private, max-age=300, no-transform",
  };
}

const CONTENT_TYPES: Readonly<Record<string, string>> = Object.freeze({
  html: "text/html; charset=utf-8",
  htm: "text/html; charset=utf-8",
  css: "text/css; charset=utf-8",
  js: "text/javascript; charset=utf-8",
  mjs: "text/javascript; charset=utf-8",
  json: "application/json; charset=utf-8",
  txt: "text/plain; charset=utf-8",
  md: "text/plain; charset=utf-8",
  csv: "text/plain; charset=utf-8",
  svg: "image/svg+xml",
  png: "image/png",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  gif: "image/gif",
  webp: "image/webp",
  avif: "image/avif",
  ico: "image/x-icon",
  woff: "font/woff",
  woff2: "font/woff2",
  ttf: "font/ttf",
  otf: "font/otf",
  mp3: "audio/mpeg",
  wav: "audio/wav",
  ogg: "audio/ogg",
  mp4: "video/mp4",
  webm: "video/webm",
});

/**
 * A sandbox file's Content-Type, from its name's extension only (D10): never the stored type (an index.html kept as
 * text/plain is still a page) and never sniffed (nosniff). Anything else is application/octet-stream.
 */
export function artifactPageContentType(name: string): string {
  const m = typeof name === "string" ? /\.([a-z0-9]{1,8})$/.exec(name.toLowerCase()) : null;
  return (m && Object.hasOwn(CONTENT_TYPES, m[1]!) ? CONTENT_TYPES[m[1]!] : undefined) ?? "application/octet-stream";
}

/**
 * The page with the bridge's tag `<script src="/<prefix>/_bridge.js"></script>` right after its first `<head ...>`
 * (any case; `<header>` is not one), so it runs before the page's own scripts. Without a head: after a leading
 * <!doctype> if there is one (a script before it would put the page in quirks mode), else at the very top. The prefix
 * (not the root) keeps the bridge on this environment's Worker (see the top of this file).
 */
export function withPageBridge(html: string, prefix: string): string {
  if (!PAGE_PREFIX_PATTERN.test(prefix)) throw new Error("bad sandbox path prefix");
  const tag = `<script src="/${prefix}/${PAGE_BRIDGE_NAME}"></script>`;
  const head = /<head(?=[\s/>])[^>]*>/i.exec(html);
  if (head) {
    const at = head.index + head[0].length;
    return html.slice(0, at) + tag + html.slice(at);
  }
  const doctype = /^﻿?\s*<!doctype[^>]*>/i.exec(html);
  if (doctype) return html.slice(0, doctype[0].length) + tag + html.slice(doctype[0].length);
  return tag + html;
}

/** The app's origin as a URL, or a throw: every sandbox address follows its scheme and port. */
function appUrl(appOrigin: string): URL {
  const u = new URL(appOrigin);
  if (u.protocol !== "https:" && u.protocol !== "http:") throw new Error("the app's origin is not http(s)");
  return u;
}

function originOf(appOrigin: string): string {
  return appUrl(appOrigin).origin;
}

/** The sandbox's scheme and port suffix: https with no port, or http with the app's port (wrangler dev, the tests). */
function sandboxSchemePort(appOrigin: string): { scheme: "https" | "http"; port: string } {
  const u = appUrl(appOrigin);
  return u.protocol === "https:" ? { scheme: "https", port: "" } : { scheme: "http", port: u.port ? `:${u.port}` : "" };
}

/** The app CSP's frame-src source for pages: "https://*.<domain>", or "http://*.<domain>:<port>" for an http app. */
export function artifactPageFrameSrc(appOrigin: string, domain: string): string {
  const { scheme, port } = sandboxSchemePort(appOrigin);
  return `${scheme}://*.${domain}${port}`;
}

/** One artifact's sandbox origin: the same scheme and port rule as artifactPageFrameSrc. */
export function artifactPageOrigin(appOrigin: string, domain: string, id: string): string {
  const { scheme, port } = sandboxSchemePort(appOrigin);
  return `${scheme}://${artifactSandboxLabel(id)}.${domain}${port}`;
}

/** A message from a page, checked (pageMessageOf). */
export type PageMessage = { type: "ready" } | { type: "open"; url: string } | { type: "copy"; text: string } | { type: "error"; message: string };

const PAGE_MESSAGE_KINDS = ["ready", "open", "copy", "error"] as const;

/**
 * What a page's message says, or null. The app checks the sender first (the ticket's origin and the frame's window); the
 * data is still the page's, which Hachi wrote from mail it read, so it is untrusted: `{hachi: 1}` and exactly one of
 * ready (1), open, copy or error (strings). Other keys are ignored. copy and error are cut to their caps (the bridge cuts
 * them too); an open address over PAGE_OPEN_MAX is refused, as a cut one would be another address.
 */
export function pageMessageOf(data: unknown): PageMessage | null {
  if (typeof data !== "object" || data === null || Array.isArray(data)) return null;
  const d = data as Record<string, unknown>;
  if (d.hachi !== 1) return null;
  const kinds = PAGE_MESSAGE_KINDS.filter((k) => Object.hasOwn(d, k));
  if (kinds.length !== 1) return null;
  const v = d[kinds[0]!];
  switch (kinds[0]) {
    case "ready":
      return v === 1 ? { type: "ready" } : null;
    case "open":
      return typeof v === "string" && v.length > 0 && v.length <= PAGE_OPEN_MAX ? { type: "open", url: v } : null;
    case "copy":
      return typeof v === "string" ? { type: "copy", text: v.slice(0, PAGE_COPY_MAX) } : null;
    case "error":
      return typeof v === "string" ? { type: "error", message: v.slice(0, PAGE_ERROR_MAX) } : null;
  }
  return null;
}

/**
 * An address the app may open for a page, in a new tab: an absolute http or https URL without a user name or password
 * (they make an address read as another site), at most PAGE_OPEN_MAX; its href, else null.
 */
export function pageOpenUrl(raw: string): string | null {
  if (typeof raw !== "string" || raw.length === 0 || raw.length > PAGE_OPEN_MAX) return null;
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    return null;
  }
  if (u.protocol !== "http:" && u.protocol !== "https:") return null;
  if (u.username !== "" || u.password !== "") return null;
  return u.href.length <= PAGE_OPEN_MAX ? u.href : null;
}

