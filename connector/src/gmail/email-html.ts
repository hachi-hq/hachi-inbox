// An email's HTML on the Mac, since 2026-11-12: no longer made safe here. What the owner's page draws it sanitizes
// itself (web/src/email/inline-view.ts: DOMPurify and an allowlist, trackers out, and the page's CSP); this file does
// what only the connector can, in-process and linear in its input:
// - `cidReferences` and `inlineCidImages`: the message's own cid: pictures, by their bytes, put in as data: URIs (one
//   HTMLRewriter pass that touches nothing but an <img>'s src);
// - `visibleText`: the words the owner will see, in order, with each link's address after its words, for read_chat
//   to compare with the plain part (`textsDiffer`). An allowlist over Bun's HTMLRewriter (lol-html, a real HTML
//   tokenizer): what is removed with its content, hidden, off the page or only a tracking picture says nothing.
//   Lengths are capped before any pattern looks at them; too complex or nested too deep is null (no answer: the
//   plain part stands). The rules about trackers and hidden things are the page's too (protocol email-inline.ts).
import { MAX_EMAIL_CID_IMAGE_BYTES, MAX_EMAIL_CID_TOTAL_BYTES, encodeBase64, hidesBy, isTrackerHost, offPageBy, tinyImageBy } from "@j-inbox/protocol";
import { MAX_STYLE_ATTR_LENGTH, cleanDeclarations, declarationsOf, rawDeclarations } from "./email-css.ts";
import { sniffImageType } from "../media.ts";
import { decodeEntities } from "./mime.ts";

/** Elements shown as they are; everything else goes (with its content when REMOVED) or keeps only its content. */
const KEPT = new Set(
  "a abbr address article aside b bdi bdo big blockquote br caption center cite code col colgroup dd del details dfn div dl dt em figcaption figure font footer h1 h2 h3 h4 h5 h6 header hgroup hr i img ins kbd li main mark nav ol p pre q rp rt ruby s samp section small span strike strong style sub summary sup table tbody td tfoot th thead time tr tt u ul var wbr".split(" "),
);
/** Gone with everything inside: nothing of them is ever shown. */
const REMOVED = new Set(
  "script noscript title textarea xmp listing plaintext iframe frame frameset noframes noembed object embed applet svg math video audio canvas template select option optgroup datalist button input meta link base param source track map area portal slot bgsound isindex keygen command xml".split(" "),
);
/** Where a background= picture may be. */
const BACKGROUND_TAGS = new Set(["table", "tr", "td", "th", "div"]);
/** Elements whose end tag is optional: a sloppy email's open ones are no nesting. */
const OPTIONAL_END = new Set("p li td th tr tbody thead tfoot dt dd colgroup caption rp rt".split(" "));
const MAX_ELEMENTS = 60_000;
/** Nesting past this is no letter: real mail is a dozen tables deep, and each level can double a layout. */
export const MAX_NESTING = 100;
const MAX_ATTRS_PER_ELEMENT = 64;
const MAX_HREF_LENGTH = 16 * 1024;

const LINK_SCHEMES = new Set(["https:", "http:", "mailto:", "tel:", "sms:", "webcal:"]);
/** A place in this email. */
const isAnchor = (v: string) => /^#[\w.:-]{1,128}$/.test(v);

/** A link as the page keeps it: the schemes mail uses, as the URL parser reads them, no user:password@; or a place in this email. */
function cleanLink(v: string): string | null {
  const t = v.trim();
  if (t.length > MAX_HREF_LENGTH) return null;
  if (isAnchor(t)) return t;
  try {
    const u = new URL(t);
    if (u.username || u.password) return null;
    return LINK_SCHEMES.has(u.protocol) ? u.href : null;
  } catch {
    return null;
  }
}

const DATA_IMAGE = /^data:image\/(png|jpeg|jpg|gif|webp);base64,([A-Za-z0-9+/]+={0,2})$/i;

/** A picture that is shown: https (or http, made https), not a tracker's; or a data: image of a plain type. Never SVG. */
function shownImage(v: string): string | null {
  const t = v.trim();
  if (/^data:/i.test(t)) {
    if (t.length > (MAX_EMAIL_CID_IMAGE_BYTES * 4) / 3 + 64) return null;
    const m = DATA_IMAGE.exec(t.replace(/\s+/g, ""));
    if (!m) return null;
    const type = m[1]!.toLowerCase();
    return `data:image/${type === "jpg" ? "jpeg" : type};base64,${m[2]}`;
  }
  if (t.length > MAX_HREF_LENGTH) return null;
  try {
    const u = new URL(t);
    if (u.protocol === "http:") u.protocol = "https:";
    return u.protocol === "https:" && !u.username && !u.password && !isTrackerHost(u.hostname) ? u.href : null;
  } catch {
    return null;
  }
}

/** Control characters a browser's tokenizer would turn into something else: gone before anyone parses. */
const withoutControls = (html: string) => html.replace(/[\u0000-\u0008\u000b\u000e-\u001f\u007f]/g, "");

/**
 * XHTML's <title/>, <style/> and <noscript/>, which mail writers still emit. To an HTML parser the slash means nothing: all the
 * rest of the email would be that element's text. They said empty, so they are nothing here, as in the page (inline-prepare.ts).
 */
const withoutEmptyRawElements = (html: string) => html.replace(/<(?:title|style|noscript|script|textarea|xmp|iframe|noembed|noframes)(?:\s[^<>]{0,256})?\/>/gi, "");

/** A `cid:` reference's id, as the message's parts are keyed. */
function cidOf(v: string): string | null {
  const t = v.trim();
  if (t.slice(0, 4).toLowerCase() !== "cid:") return null;
  try {
    return decodeURIComponent(t.slice(4));
  } catch {
    return t.slice(4);
  }
}

/** The `cid:` ids the HTML's images name, in order (at most `max`). What the caller then has to fetch. */
export function cidReferences(html: string, max = 32): string[] {
  const out = new Set<string>();
  try {
    new HTMLRewriter()
      .on("img", {
        element(el) {
          const id = cidOf(decodeEntities(el.getAttribute("src") ?? ""));
          if (id && out.size < max) out.add(id);
        },
      })
      .transform(withoutControls(html));
  } catch {}
  return [...out];
}

/**
 * The HTML with each <img src="cid:..."> whose part was found (`images`: id -> data: URI) pointing at its data: URI. Nothing
 * else is touched: every other byte goes as it came. A cid: not found stays, and the page leaves that picture out, as one
 * past the limit on them all together (MAX_EMAIL_CID_TOTAL_BYTES; a picture shown twice counts twice). null: the
 * HTML could not be read (the caller sends it as it is: the page's sanitizer is what makes it safe either way).
 */
export function inlineCidImages(html: string, images: ReadonlyMap<string, string>): string | null {
  if (!images.size) return html;
  // One picture may be shown any number of times: what is put in has a limit too, not only the pictures themselves.
  let room = Math.ceil((MAX_EMAIL_CID_TOTAL_BYTES * 4) / 3) + 32 * 64;
  try {
    return new HTMLRewriter()
      .on("img", {
        element(el) {
          const id = cidOf(decodeEntities(el.getAttribute("src") ?? ""));
          const uri = id === null ? undefined : images.get(id);
          if (uri === undefined || uri.length > room) return;
          room -= uri.length;
          // A data: URI of base64 has no quote, no & and no <: it is written as it is.
          el.setAttribute("src", uri);
        },
      })
      .transform(html);
  } catch {
    return null;
  }
}

/** An image part's bytes as a data: URI, by what the bytes are and never what the part says. null: not a picture, or too large. */
export function imageDataUri(bytes: Uint8Array): string | null {
  if (bytes.length > MAX_EMAIL_CID_IMAGE_BYTES) return null;
  const type = sniffImageType(bytes);
  return type ? `data:${type};base64,${encodeBase64(bytes)}` : null;
}

class TooComplex extends Error {}

const BLOCKS = new Set("address article aside blockquote caption center dd details div dl dt figcaption figure footer h1 h2 h3 h4 h5 h6 header hgroup hr main nav ol p pre section table tbody td tfoot th thead tr ul".split(" "));
const MAX_VISIBLE_TEXT = 200_000;

/** The words the owner will see, as text. */
function readVisible(html: string): string | null {
  // Read past the email's end, with a tag it cannot know: if that is not seen as a tag, the email ended
  // inside something (a tag, a comment, a raw element), and what the owner sees of it cannot be told.
  const end = `jinbox-end-${crypto.randomUUID().replace(/-/g, "")}`;
  let ended = false;
  let elements = 0;
  let inStyle = false;
  let dropped = 0;
  let hidden = 0;
  let sawPicture = false;
  let depth = 0;
  let visible = "";
  let visibleLength = 0;
  const say = (t: string) => {
    if (dropped || hidden || visibleLength > MAX_VISIBLE_TEXT) return;
    visible += t;
    visibleLength += t.length;
  };
  /** What to do at this element's end. An element takes one end-tag handler (the last set wins), so they all go in one. */
  let atEnd: (() => void)[] = [];
  const visit = (el: HTMLRewriterTypes.Element) => {
    if (++elements > MAX_ELEMENTS) throw new TooComplex();
    const tag = el.tagName.toLowerCase();
    if (tag === end) {
      ended = true;
      el.remove();
      return;
    }
    if (REMOVED.has(tag)) {
      if (el.canHaveContent) {
        dropped++;
        atEnd.push(() => void dropped--);
      }
      el.remove();
      return;
    }
    if ([...el.attributes].length > MAX_ATTRS_PER_ELEMENT) throw new TooComplex();
    if (el.canHaveContent && !OPTIONAL_END.has(tag)) {
      // Back to this element's own level when it ends, whatever it left open inside.
      const here = depth++;
      if (depth > MAX_NESTING) throw new TooComplex();
      atEnd.push(() => void (depth = here));
    }
    if (tag !== "body" && !KEPT.has(tag)) {
      el.removeAndKeepContent();
      return;
    }
    const attrs = new Map<string, string>();
    for (const [name, raw] of el.attributes) if (!attrs.has(name)) attrs.set(name, raw);
    if (tag === "style") {
      inStyle = true;
      atEnd.push(() => void (inStyle = false));
      return;
    }
    const kept = tag === "body" ? "div" : tag;
    const rawStyle = attrs.get("style") ?? "";
    const fullStyle = rawStyle.length <= MAX_STYLE_ATTR_LENGTH ? decodeEntities(rawStyle) : "";
    const gone = offPageBy(rawDeclarations(fullStyle));
    const style = (cleanDeclarations(fullStyle, shownImage) + (gone ? ";display:none" : "")).replace(/^;/, "");
    const declarations = declarationsOf(style);
    if (tag === "img") {
      const raw = decodeEntities(attrs.get("src") ?? "");
      // Compared without its cid: pictures, which are not fetched for this: such a one says nothing.
      const src = cidOf(raw) !== null ? null : shownImage(raw);
      if (src === null || hidden > 0 || tinyImageBy(attrs.get("width") ?? null, attrs.get("height") ?? null, declarations) || hidesBy(declarations)) return;
      const alt = attrs.get("alt");
      say(alt ? ` ${decodeEntities(alt)} ` : "");
      if (!dropped) sawPicture = true;
    }
    const background = BACKGROUND_TAGS.has(kept) ? attrs.get("background") : undefined;
    if (background !== undefined && shownImage(decodeEntities(background)) !== null && !dropped && !hidden) sawPicture = true;
    if (/url\(/i.test(style) && !dropped && !hidden) sawPicture = true;
    const rawHref = tag === "a" ? attrs.get("href") : undefined;
    const href = rawHref === undefined ? null : cleanLink(decodeEntities(rawHref));
    if (el.canHaveContent && hidesBy(declarations)) {
      hidden++;
      atEnd.push(() => void hidden--);
    }
    if (kept === "br") say("\n");
    else if (kept === "li") say("\n• ");
    else if (BLOCKS.has(kept)) {
      say("\n");
      if (el.canHaveContent) atEnd.push(() => say("\n"));
    }
    if (href && !href.startsWith("#") && el.canHaveContent) {
      const from = visible.length;
      atEnd.push(() => {
        const label = visible.slice(from).trim();
        if (label !== href) say(label ? ` (${href})` : href);
      });
    }
  };
  new HTMLRewriter()
    .on("*", {
      element(el) {
        atEnd = [];
        visit(el);
        const ends = atEnd;
        // In the order they were set, innermost matters last: the words before the levels they sit in close.
        if (ends.length && el.canHaveContent)
          el.onEndTag(() => {
            for (let i = ends.length - 1; i >= 0; i--) ends[i]!();
          });
      },
    })
    .onDocument({
      text(t) {
        if (!inStyle && t.text.length > 0) say(decodeEntities(t.text).replace(/[ \t\r\n\f]+/g, " "));
      },
    })
    .transform(`${withoutEmptyRawElements(withoutControls(html))}<${end}>`);
  if (!ended) return null;
  const text = visible.replace(/[ \t ]+/g, " ").replace(/ *\n */g, "\n").replace(/\n{3,}/g, "\n\n").trim();
  // Nothing to see: the page shows the text, so that is what the owner sees.
  if (!hasWords(text) && !sawPicture) return null;
  return text;
}

/** Words, once entities and every kind of blank are out of the way. */
const hasWords = (t: string) => decodeEntities(t).replace(/[\s ​-‍﻿]+/g, "").length > 0;

/**
 * What the owner will see of an email's HTML, as text: the visible words, in order, with each link's address after its words.
 * null: it cannot be told (too complex, nested too deep, an end it cannot find) or there is nothing to see.
 */
export function visibleText(html: string): string | null {
  try {
    return readVisible(html);
  } catch {
    return null;
  }
}

const wordsOf = (t: string) => new Set(t.toLowerCase().replace(/https?:\/\/\S+|mailto:\S+/g, " ").match(/[\p{L}\p{N}]{2,}/gu) ?? []);

/**
 * Whether an email's plain part says clearly other than what its HTML shows. Sets of words, so order and layout do not count. Each
 * way: most of the plain part must be in the HTML (else it says things the owner never sees), and it must hold a fair part of
 * the HTML (else it is a stub, and the owner reads something else). Crying wolf costs little: an agent reads what the owner sees.
 */
export function textsDiffer(plain: string, shown: string): boolean {
  const p = wordsOf(plain);
  const h = wordsOf(shown);
  if (!h.size) return false;
  if (!p.size) return true;
  let common = 0;
  for (const w of p) if (h.has(w)) common++;
  return common / p.size < 0.85 || common / h.size < 0.25;
}

/** What the owner sees of the HTML if it clearly differs from the plain part; null if they agree, or it cannot be told. */
export function shownIfDiffers(html: string, plain: string): string | null {
  const shown = visibleText(html);
  return shown !== null && textsDiffer(plain, shown) ? shown : null;
}
