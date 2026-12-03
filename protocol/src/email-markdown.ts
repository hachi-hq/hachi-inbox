// HAC-83: the Markdown a Gmail email is written in, by an agent or by the owner, and the one set of rules for it. An
// email's text stays Markdown text everywhere it is kept and checked (the approval's `text`, a draft's text, the
// composer's text); it is made into the email's two parts only when it is sent (connector gmail/mime.ts buildMessage:
// text/plain from emailMarkdownToText, text/html from emailMarkdownToHtml), and the page's email editor (web
// notes/editor.ts) reads the same text with the same Marked instance (createEmailMarked). So what the owner sees in the
// editor is what the recipient gets: both come from one reading of the text, this file's.
//
// What is read as formatting, and nothing else:
//   paragraphs (a blank line between), a line break for every single newline, **bold** and __bold__, *italic* and
//   _italic_, bullet lists ("- " or "* ") and numbered lists ("1. "), links [words](address) and bare addresses
//   (https://..., www...., name@example.com).
// A link goes to https:, http: or mailto: only; a link to anything else (javascript:, data:, a relative address, ftp:)
// is not a link: its characters stay as they were written. Everything else Markdown knows is text, as typed: raw HTML
// (both of marked's HTML tokenizers find nothing), pictures (![words](address) stays those characters), headings,
// code (spans, blocks, fences), quotes, tables, rules, strikethrough, task boxes, reference links and their definitions.
// The HTML made here is built by this file alone from the tokens (marked's own HTML writer is never used): every
// character of text is escaped, and the only elements are <p>, <br>, <strong>, <em>, <ul>, <ol>, <li> and
// <a href rel="noopener noreferrer" target="_blank">. Safe by construction, for the email and for the page alike.
//
// This file is a subpath of the protocol package (@j-inbox/protocol/email-markdown), not in its index: it is the one
// file of the package with a dependency (marked, the version the page's editor uses), and the cloud and the iPhone app,
// which take the index, do not need it.
import { Lexer, Marked, Tokenizer, type Token, type Tokens } from "marked";

/** Where an email's link may go: the web (https, http) and an address to write to (mailto). Nothing else. */
const LINK_TARGET = /^(?:https?:\/\/|mailto:)/i;

/** Whether `href` is a link an email may carry (https:, http: or mailto:). The page's editor takes no other link either. */
export function isEmailLinkTarget(href: string): boolean {
  return LINK_TARGET.test(href);
}

/**
 * A paragraph: its lines up to a blank line or a list that starts (a bullet, or "1."). Nothing else ends it: marked's own
 * paragraph also ends at what would start a heading, a quote, a rule, a fence or HTML, which are all text here, so
 * "a\n# b" would be two paragraphs where the owner wrote one with a line break.
 */
const PARAGRAPH = /^[^\n]+(?:\n(?![ \t]*(?:\n|$))(?! {0,3}(?:[*+-]|1[.)])[ \t])[^\n]+)*/;

/**
 * What marked would have read as a link or a picture, kept as its own characters: one text token. marked's types say a
 * link tokenizer gives a link or a picture; at run time any token goes in the list, and a text token is read as words.
 */
const literal = (raw: string): Tokens.Link => ({ type: "text", raw, text: raw }) as Tokens.Text as unknown as Tokens.Link;

/** Off: the tokenizer finds nothing there, and what it would have taken is read as text. */
const off = () => undefined;

/** Windows-1252's characters for the C1 codes, as the page's editor (Tiptap) reads "&#128;" and the like. */
const C1: Record<number, number> = {
  128: 0x20ac, 130: 0x201a, 131: 0x0192, 132: 0x201e, 133: 0x2026, 134: 0x2020, 135: 0x2021, 136: 0x02c6, 137: 0x2030, 138: 0x0160, 139: 0x2039, 140: 0x0152, 142: 0x017d,
  145: 0x2018, 146: 0x2019, 147: 0x201c, 148: 0x201d, 149: 0x2022, 150: 0x2013, 151: 0x2014, 152: 0x02dc, 153: 0x2122, 154: 0x0161, 155: 0x203a, 156: 0x0153, 158: 0x017e, 159: 0x0178,
};

/**
 * What an entity may not stand for: a character no one sees, or one that turns the text's direction. The page's
 * hidden-character warning (web lib/text.ts HIDDEN: soft hyphen, zero widths, the direction marks and overrides, the
 * word joiners, the byte order mark, the tag characters) looks at the Markdown, where "&#8238;" is eight harmless
 * characters; read as U+202E it would turn "Pay invoice&#8238;fdp.exe" around in the email with no warning. So it is
 * not read: those, the control codes (all of C0 but a tab, DEL, and the C1 codes Windows-1252 has no character for)
 * and the line and paragraph separators stay the entity's own characters, in the editor and in the email alike. ("&#0;"
 * is U+FFFD, a character all can see, as it always was.)
 */
function unseen(code: number): boolean {
  return (
    (code > 0 && code < 0x20 && code !== 9) ||
    (code >= 0x7f && code <= 0x9f && C1[code] === undefined) ||
    code === 0xad ||
    code === 0x61c ||
    code === 0x180e ||
    code === 0x200b ||
    code === 0x200e ||
    code === 0x200f ||
    (code >= 0x2028 && code <= 0x202e) ||
    (code >= 0x2060 && code <= 0x206f) ||
    code === 0xfeff ||
    (code >= 0xe0000 && code <= 0xe007f)
  );
}

const NUMERIC_ENTITY = /&#(?:(\d{1,7})|[xX]([0-9a-fA-F]{1,6}));/g;

/** A text's entities for unseen characters as text: "&#8238;" becomes "&amp;#8238;", which every reader reads as "&#8238;". */
const keepUnseen = (s: string): string => s.replace(NUMERIC_ENTITY, (all, dec: string | undefined, hex: string | undefined) => (unseen(dec !== undefined ? Number(dec) : parseInt(hex!, 16)) ? `&amp;${all.slice(1)}` : all));

/** Every text token under these, its entities for unseen characters made text (keepUnseen). Twice is once. */
function keepUnseenIn(tokens: readonly Token[]): void {
  for (const t of tokens) {
    const inner = (t as Tokens.Generic).tokens;
    if (t.type === "text" && !inner) (t as Tokens.Text).text = keepUnseen(String((t as Tokens.Text).text ?? ""));
    if (inner) keepUnseenIn(inner);
    if (t.type === "list") for (const item of (t as Tokens.List).items) keepUnseenIn(item.tokens);
  }
}

/**
 * The rules' lexer: marked's, and then no text token's entity stands for an unseen character (keepUnseen). The editor's
 * library makes its lexers from the instance's Lexer (new marked.Lexer(...)), and so does this file: both read the
 * entities the same way, after this.
 */
class EmailLexer extends Lexer {
  override inlineTokens(src: string, tokens: Token[] = []): Token[] {
    super.inlineTokens(src, tokens);
    keepUnseenIn(tokens);
    return tokens;
  }
}

/**
 * The one Marked instance the rules live in: the page's editor reads with it (each editor its own instance, as the
 * editor's library adds to it), and emailMarkdownToHtml, emailMarkdownToText and emailMarkdownToSnippet read with it.
 * Its `parse` gives emailMarkdownToHtml's HTML, never marked's own.
 */
export function createEmailMarked(): Marked {
  const marked = new Marked({
    gfm: true,
    breaks: true,
    pedantic: false,
    async: false,
    tokenizer: {
      // Blocks that are text here: indented and fenced code, headings (# and underlined), rules, quotes, HTML,
      // reference definitions ("[a]: https://..." would vanish from the email), tables.
      code: off,
      fences: off,
      heading: off,
      lheading: off,
      hr: off,
      blockquote: off,
      html: off,
      def: off,
      table: off,
      paragraph(src) {
        const cap = PARAGRAPH.exec(src);
        if (!cap) return undefined;
        // A line's own indentation is not kept (as in Markdown): the email has none, and the text part neither.
        const text = cap[0]
          .split("\n")
          .map((line) => line.replace(/^[ \t]+/, ""))
          .join("\n");
        return { type: "paragraph", raw: cap[0], text, tokens: this.lexer.inline(text) };
      },
      list(src) {
        // GFM reads "- [ ] a" as a task with a box. There is none in an email: with gfm off for the list alone (it is
        // the only thing marked's list reading asks gfm about) "[ ]" stays the item's first characters.
        const gfm = this.options.gfm;
        this.options.gfm = false;
        try {
          return Tokenizer.prototype.list.call(this, src);
        } finally {
          this.options.gfm = gfm;
        }
      },
      // Inline: HTML tags, `code` and ~~strikethrough~~ are text; "[a][b]" and "[a]" are never links (no definitions).
      tag: off,
      codespan: off,
      del: off,
      reflink: off,
      link(src) {
        const t = Tokenizer.prototype.link.call(this, src);
        if (!t) return undefined;
        // A picture is not drawn, and a link that may not go where it says is not a link: both stay as written,
        // whole (the address inside a picture is not made a link either).
        return t.type === "image" || !isEmailLinkTarget(t.href) ? literal(t.raw) : t;
      },
      autolink(src) {
        // <https://...> and <name@example.com>; <javascript:...> and any other scheme are their characters.
        const t = Tokenizer.prototype.autolink.call(this, src);
        return t && !isEmailLinkTarget(t.href) ? literal(t.raw) : t;
      },
      url(src) {
        // A bare address: https://, http://, www. (http) and name@example.com (mailto). GFM reads ftp:// too: text.
        const t = Tokenizer.prototype.url.call(this, src);
        return t && !isEmailLinkTarget(t.href) ? literal(t.raw) : t;
      },
    },
    hooks: {
      provideLexer: () => (src: string, options?: never) => new EmailLexer(options).lex(src),
      provideParser: () => (tokens: Token[]) => html(tokens),
    },
  });
  // The editor's library makes its lexers of this (Tiptap's MarkdownManager createLexer), as tokensOf below does.
  marked.Lexer = EmailLexer as typeof Lexer;
  return marked;
}

// ---- reading ----

/** The instance this file reads with; the editor makes its own (its library adds to the one it is given). */
let reader: Marked | null = null;
const tokensOf = (md: string): Token[] => {
  const r = (reader ??= createEmailMarked());
  return new r.Lexer(r.defaults).lex(String(md ?? ""));
};
const NAMED: Record<string, string> = { lt: "<", gt: ">", quot: '"', amp: "&" };

/**
 * A text's entities as the characters they stand for, exactly the ones the page's editor reads (Tiptap's
 * decodeHtmlEntities: numbers, and &lt; &gt; &quot; &amp;), so "&lt;b&gt;" is the text "<b>" in the editor and in the email
 * alike. Once over the text: "&amp;lt;" is "&lt;", not "<". Any other entity ("&nbsp;") stays its characters, and so does
 * one for an unseen character (the lexer has made those text already: this is only the second lock on that door).
 */
function decodeEntities(s: string): string {
  return s.replace(/&(?:#(\d{1,7})|#[xX]([0-9a-fA-F]{1,6})|(lt|gt|quot|amp));/g, (all, dec: string | undefined, hex: string | undefined, name: string | undefined) => {
    if (name) return NAMED[name]!;
    const code = dec !== undefined ? Number(dec) : parseInt(hex!, 16);
    if (unseen(code)) return all;
    if (code === 0 || code > 0x10ffff || (code >= 0xd800 && code <= 0xdfff)) return "�";
    return String.fromCodePoint(C1[code] ?? code);
  });
}

/** The words a text token stands for. An escape ("\*") is the character itself, never an entity. */
const textOf = (t: Token): string => {
  const words = String((t as Tokens.Generic).text ?? "");
  return t.type === "escape" ? words : decodeEntities(words);
};

const ESCAPES: Record<string, string> = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };
const escapeHtml = (s: string): string => s.replace(/[&<>"']/g, (c) => ESCAPES[c]!);

/** A link's address as it goes in href: percent-encoded as a browser would (what is encoded stays so), or null when it cannot be. */
function hrefOf(href: string): string | null {
  if (!isEmailLinkTarget(href)) return null;
  try {
    return encodeURI(href).replace(/%25/g, "%");
  } catch {
    return null;
  }
}

/** What a link's address is called in plain text: an email address without "mailto:", any other as it is. */
const shownAddress = (href: string): string => (/^mailto:/i.test(href) ? href.slice(7) : href);

/** Whether a link's words are its address already (a bare address, "www.x" for http://www.x, an email address). */
const saysItsAddress = (words: string, href: string): boolean => !words || words === href || words === shownAddress(href) || `http://${words}` === href;

// ---- HTML ----

function html(tokens: readonly Token[], inLink = false): string {
  let out = "";
  for (const t of tokens) {
    switch (t.type) {
      case "space":
        break;
      case "paragraph":
        out += `<p>${html(t.tokens ?? [], inLink)}</p>\n`;
        break;
      case "list": {
        const l = t as Tokens.List;
        const start = l.ordered && typeof l.start === "number" && l.start !== 1 ? ` start="${Math.max(0, Math.trunc(l.start))}"` : "";
        // An item of one paragraph is its words, in a loose list ("1. a\n\n2. b") too: the editor draws and writes no
        // other (a list's looseness is not something an email's text can be seen to have, only extra space).
        const item = (i: Tokens.ListItem) => {
          const blocks = i.tokens.filter((x) => x.type !== "space");
          return blocks.length === 1 && blocks[0]!.type === "paragraph" ? html(blocks[0]!.tokens ?? [], inLink) : html(i.tokens, inLink).replace(/\n$/, "");
        };
        out += `${l.ordered ? `<ol${start}>` : "<ul>"}\n${l.items.map((i) => `<li>${item(i)}</li>\n`).join("")}${l.ordered ? "</ol>" : "</ul>"}\n`;
        break;
      }
      case "text":
        // A list item's line (a block text token, with its own inline tokens), or words.
        out += t.tokens ? html(t.tokens, inLink) : escapeHtml(textOf(t));
        break;
      case "escape":
        out += escapeHtml(textOf(t));
        break;
      case "strong":
        out += `<strong>${html(t.tokens ?? [], inLink)}</strong>`;
        break;
      case "em":
        out += `<em>${html(t.tokens ?? [], inLink)}</em>`;
        break;
      case "br":
        out += "<br>";
        break;
      case "link": {
        const words = html(t.tokens ?? [], true);
        const href = inLink ? null : hrefOf(String(t.href ?? ""));
        // A link in a link's words is words (HTML has no link in a link).
        out += href === null ? words : `<a href="${escapeHtml(href)}" rel="noopener noreferrer" target="_blank">${words || escapeHtml(t.href)}</a>`;
        break;
      }
      default:
        // Nothing else is made by the rules above; were it ever, it is its characters.
        out += escapeHtml(String(t.raw ?? ""));
    }
  }
  return out;
}

/** The email's HTML: a fragment of <p>, <br>, <strong>, <em>, lists and links, every character of text escaped. */
export function emailMarkdownToHtml(md: string): string {
  return html(tokensOf(md)).replace(/\n$/, "");
}

// ---- plain text ----

/**
 * A run of inline tokens as plain words: formatting gone, a line break kept, a link "words (address)" (`snippet`: its
 * words only). A link in a link's words is its words (`inLink`), as the HTML has it: one address, the outer link's.
 */
function inline(tokens: readonly Token[], snippet: boolean, inLink = false): string {
  let out = "";
  for (const t of tokens) {
    switch (t.type) {
      case "text":
        out += t.tokens ? inline(t.tokens, snippet, inLink) : textOf(t);
        break;
      case "escape":
        out += textOf(t);
        break;
      case "strong":
      case "em":
        out += inline(t.tokens ?? [], snippet, inLink);
        break;
      case "br":
        out += "\n";
        break;
      case "link": {
        const words = inline(t.tokens ?? [], snippet, true);
        const href = String(t.href ?? "");
        out += inLink ? words || shownAddress(href) : snippet ? words || shownAddress(href) : saysItsAddress(words, href) ? words || shownAddress(href) : `${words} (${shownAddress(href)})`;
        break;
      }
      default:
        out += String(t.raw ?? "");
    }
  }
  return out;
}

/**
 * Blocks as plain text: list items one a line ("- a", "1. a"), nested ones indented; a blank line where the Markdown has
 * one (between paragraphs always), none where it has none ("Items:" and the list right under it). `between`: what goes
 * between blocks whatever the Markdown says (a list item's own lines: a newline; the snippet: a space).
 */
function blocks(tokens: readonly Token[], snippet: boolean, between?: string): string {
  let out = "";
  let blank = false;
  const push = (s: string) => {
    out += (out ? (between ?? (blank ? "\n\n" : "\n")) : "") + s;
    blank = false;
  };
  for (const t of tokens) {
    if (t.type === "space") {
      blank = true;
      continue;
    }
    if (t.type === "list") {
      const l = t as Tokens.List;
      const first = typeof l.start === "number" ? l.start : 1;
      const items = l.items.map((item, i) => {
        const body = blocks(item.tokens, snippet, "\n");
        if (snippet) return body;
        const mark = l.ordered ? `${first + i}. ` : "- ";
        return mark + body.replace(/\n/g, `\n${" ".repeat(mark.length)}`);
      });
      push(items.join("\n"));
    } else if (t.type === "paragraph" || t.type === "text") push(inline(t.tokens ?? [t], snippet));
    else push(String(t.raw ?? ""));
  }
  return out;
}

/**
 * The email's text/plain part: the same words without the formatting. A link is "words (address)" (just the address
 * when the words are it), a list item "- a" or "1. a", every line break where it was, a blank line between paragraphs.
 */
export function emailMarkdownToText(md: string): string {
  return blocks(tokensOf(md), false)
    .split("\n")
    .map((line) => line.replace(/[ \t]+$/, ""))
    .join("\n")
    .trim();
}

/** A one-line preview (the Agents tab's approval line): the words alone, a link's words without its address, all on one line. */
export function emailMarkdownToSnippet(md: string): string {
  return blocks(tokensOf(md), true, " ").replace(/\s+/g, " ").trim();
}

// ---- writing ----

const WORD = /[\p{L}\p{N}]/u;

/**
 * An email's text as Markdown its rules read back as the same text: fewer marks are read here than in Markdown, so
 * fewer backslashes are written. A backslash before `*`, `[`, `]`, a `_` not inside a word and a backslash that would
 * escape; `&amp;` for an entity's `&`; `\<` where an address in angle brackets would open; and at a line's start
 * (`lineStart` for the first line; every later one is), before what would start a list ("- ", "+ ", "1. "). A backtick,
 * `~`, `#`, `>` and a rule are text here as they are. An address that is text and not a link (the address in a picture's
 * "![a](https://...)", a link taken away) is kept from becoming one: a backslash in "https\://", "www\." and
 * "name\@example.com", which read back as the same characters. Not in a link's own words (`inLink`): no address there
 * becomes a link. The page's email editor writes its text with this (web notes/editor.ts).
 */
export function escapeEmailText(text: string, lineStart: boolean, inLink = false): string {
  const bare = (s: string) => (inLink ? s : s.replace(/(https?|ftp):\/\//gi, "$1\\://").replace(/www\./gi, (w) => `${w.slice(0, 3)}\\.`).replace(/([A-Za-z0-9._+-])@(?=[A-Za-z0-9_-]+\.[A-Za-z0-9])/g, "$1\\@"));
  const out = bare(
    text
      .replace(/\\(?=[!-/:-@[-`{-~\n]|$)/g, "\\\\")
      .replace(/[*[\]]/g, "\\$&")
      .replace(/_/g, (_m, i: number, s: string) => (WORD.test(s[i - 1] ?? "") && WORD.test(s[i + 1] ?? "") ? "_" : "\\_"))
      .replace(/&(?=#?\w+;)/g, "&amp;")
      .replace(/<(?=[A-Za-z][A-Za-z0-9+.-]{1,31}:|[^\s<>@]+@|$)/g, "\\<"),
  );
  const block = (line: string) => line.replace(/^([ \t]*)([+-])(?=[ \t]|$)/, "$1\\$2").replace(/^([ \t]*\d{1,9})([.)])(?=[ \t]|$)/, "$1\\$2");
  return out
    .split("\n")
    .map((line, i) => (i || lineStart ? block(line) : line))
    .join("\n");
}

/** A web address in plain text, as the rules would make it a link: written as it is, never with a backslash in it. */
const WEB_ADDRESS = /(?:https?:\/\/|www\.)[^\s<]+/gi;

/**
 * Plain text as an email's Markdown (what a box of plain text writes, the iPhone app's): the same characters in both of
 * the email's parts. Its marks escaped (escapeEmailText), its web addresses left as they are so they stay links (an
 * escape in one would be in its address), and a line's own indentation kept as "&#32;" (the rules take a line's spaces
 * away; an entity for them is the spaces again). Blank lines between paragraphs are one, as the rules read them.
 */
export function plainTextAsEmailMarkdown(text: string): string {
  const s = String(text ?? "").replace(/\r\n?/g, "\n");
  let out = "";
  let at = 0;
  for (const m of s.matchAll(WEB_ADDRESS)) {
    out += escapeEmailText(s.slice(at, m.index), at === 0 || s[at - 1] === "\n", true) + m[0];
    at = m.index + m[0].length;
  }
  out += escapeEmailText(s.slice(at), at === 0 || s[at - 1] === "\n", true);
  return out.replace(/^[ \t]+(?=\S)/gm, (ws) => ws.replace(/ /g, "&#32;").replace(/\t/g, "&#9;"));
}
