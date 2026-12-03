// Task #200 (2026-11-26): the words the owner reads, kept out of the components so Hachi can speak more than English.
// Here in the protocol so every package shares it: the page and the iPhone app (web/src/lib/i18n.ts re-exports it), the
// protocol's own words (protocol/src/i18n/<file>.ts, area "protocol/<file>") and the cloud's (cloud/src/i18n/<file>.ts,
// area "cloud/<file>"; a Worker has no address, so it speaks English). The protocol's catalogs mark their messages() call
// /* @__PURE__ */, so a bundle that reads none of their words leaves them out.
// Each part of the page has its own catalog (web/src/i18n/<area>.ts): `messages("area", { key: "English" })`. A value is a
// string, or a function of the sentence's own parts that returns one (a count, a name, a date already formatted), so a
// translation can put them where its own language does. The components read `m.key` or `m.key(n)`; nothing glues a
// sentence together from pieces. How to write them: design/i18n.md.
//
// The language is chosen once, before the page's modules run, and changing it loads the page again; so a catalog may be
// read anywhere, at module scope too, and nothing re-renders for it. English is the catalog itself. "pseudo" (the address
// has ?lang=pseudo) wraps every word in ⟦ ⟧: whatever shows unwrapped was not taken out (test/browser i18n scenarios).
// Task #222 (2026-11-27): "zh" (the address has ?lang=zh) is Chinese: a catalog that has its Chinese (messages()'s third
// argument) speaks it, key by key; every other word stays English until its catalog has it. Skills' words are the first.
// No DOM: the iPhone app's native screens use the same catalogs (mobile/metro.config.js).

/** A message: a sentence, or the sentence made of its parts. */
export type Message = string | ((...parts: never[]) => string);
export type Catalog = Record<string, Message>;

export type Lang = "en" | "zh" | "pseudo";
/** A language the owner can choose in Settings (task #249). */
export type LanguagePref = "en" | "zh";
/** Where this browser keeps the owner's language choice (only set when not the default English). */
export const LANG_KEY = "hachi.lang";

const OPEN = "⟦";
const CLOSE = "⟧";

/** Choose the page's language: `?lang=` in the address wins over the browser's saved choice; default is English. */
export function resolveLang(search: string, saved: string | null): Lang {
  if (/(?:^|[?&])lang=pseudo(?:&|$)/.test(search)) return "pseudo";
  if (/(?:^|[?&])lang=zh(?:&|$)/.test(search)) return "zh";
  if (/(?:^|[?&])lang=en(?:&|$)/.test(search)) return "en";
  return saved === "zh" ? "zh" : "en";
}

function initialLang(): Lang {
  try {
    // No DOM types here (the Worker's typecheck has none): the page's location, if there is one.
    const q = (globalThis as { location?: { search?: string } }).location?.search ?? "";
    const saved = (globalThis as { localStorage?: { getItem?: (k: string) => string | null } }).localStorage?.getItem?.(LANG_KEY) ?? null;
    return resolveLang(q, saved);
  } catch {
    return "en";
  }
}

// The page's first file (app.js) reads the address; the files it loads later (agents.js, chats.js, vault.js: each has
// its own copy of this module) take the same language from the page, as the address may have changed by then.
const G = globalThis as { __hachiLang?: Lang };
let lang: Lang = (G.__hachiLang ??= initialLang());

/** The language this page speaks (fixed for the page's life). */
export function currentLang(): Lang {
  return lang;
}

/** Tests only: the language the next `messages()` calls take. */
export function setLangForTests(l: Lang): void {
  lang = l;
  G.__hachiLang = l;
}

export function pseudo(s: string): string {
  return OPEN + s + CLOSE;
}

/** A catalog's Chinese (task #222): the same keys and the same parts as its English; a key left out stays English. */
export type Translation<T extends Catalog> = {
  readonly [K in keyof T]?: T[K] extends (...a: infer A) => string ? (...a: A) => string : string;
};

/**
 * A part's catalog, in the page's language. `area` names it (the file under web/src/i18n/, and later the translation's
 * key); `en` is the English, which every other language must match key for key; `zh` (task #222) its Chinese, if it has it.
 */
export function messages<T extends Catalog>(area: string, en: T, zh?: Translation<T>): T {
  void area;
  if (lang === "en") return en;
  if (lang === "zh") return zh ? ({ ...en, ...zh } as T) : en;
  const out: Catalog = {};
  for (const [k, v] of Object.entries(en)) out[k] = typeof v === "function" ? (((...a: never[]) => pseudo((v as (...p: never[]) => string)(...a))) as Message) : pseudo(v);
  return out as T;
}

/**
 * A sentence with live parts inside it (a link, a bold name, a button): `{name}` in the message marks where each goes.
 * Returns the text and the parts in order, for React to render as children (a string and elements, never HTML).
 * `fill("Sent to {who} just now", { who: <b>Ana</b> })` -> ["Sent to ", <b>Ana</b>, " just now"].
 */
export function fill<P>(message: string, parts: Record<string, P>): (string | P)[] {
  const out: (string | P)[] = [];
  let last = 0;
  for (const m of message.matchAll(/\{(\w+)\}/g)) {
    const key = m[1]!;
    if (!(key in parts)) continue;
    if (m.index! > last) out.push(message.slice(last, m.index));
    out.push(parts[key]!);
    last = m.index! + m[0].length;
  }
  if (last < message.length) out.push(message.slice(last));
  return out;
}
