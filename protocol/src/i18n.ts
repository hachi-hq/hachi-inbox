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
// read anywhere, at module scope too, and nothing re-renders for it. The iPhone app's native screens are the exception
// (task #557, `__hachiLiveLang` below): they switch in place, so what they show reads its words as it renders. English is the catalog itself. "pseudo" (the address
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
// Task #557 (HAC-261): `__hachiLiveLang`, set before any module loads (the iPhone app's index.ts, with the choice it
// keeps), makes every catalog follow setLang(): the app's native screens switch in place, keeping where the owner is and
// what they typed. Nowhere else: a page loads again for a new language, and a catalog keeps the one it was made in.
const G = globalThis as { __hachiLang?: Lang; __hachiLiveLang?: boolean };
let lang: Lang = (G.__hachiLang ??= initialLang());
const live = G.__hachiLiveLang === true;
const langListeners = new Set<() => void>();

/** The language this page speaks (fixed for the page's life; the iPhone app's native screens: until setLang). */
export function currentLang(): Lang {
  return lang;
}

/** Tests only: the language the next `messages()` calls take. */
export function setLangForTests(l: Lang): void {
  lang = l;
  G.__hachiLang = l;
}

/**
 * Task #557: the language the catalogs speak from now on, where they follow it (`__hachiLiveLang`, the iPhone app);
 * told to onLang's listeners. False, and nothing changes, anywhere else or when it is the language already.
 */
export function setLang(l: Lang): boolean {
  if (!live || l === lang) return false;
  lang = l;
  G.__hachiLang = l;
  for (const f of [...langListeners]) f();
  return true;
}

/** Task #557: told after each setLang that changes the language (the iPhone app renders its screens again). */
export function onLang(f: () => void): () => void {
  langListeners.add(f);
  return () => void langListeners.delete(f);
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
  return live ? following(en, zh) : speaking(lang, en, zh);
}

/** A catalog in one language. */
function speaking<T extends Catalog>(l: Lang, en: T, zh?: Translation<T>): T {
  if (l === "en") return en;
  if (l === "zh") return zh ? ({ ...en, ...zh } as T) : en;
  const out: Catalog = {};
  for (const [k, v] of Object.entries(en)) out[k] = typeof v === "function" ? (((...a: never[]) => pseudo((v as (...p: never[]) => string)(...a))) as Message) : pseudo(v);
  return out as T;
}

/**
 * Task #557: a catalog that speaks the language of the moment each time a word is read (the iPhone app's). The same keys,
 * each a getter; a language's catalog is made once, when it is first read.
 */
function following<T extends Catalog>(en: T, zh?: Translation<T>): T {
  return followed((l) => speaking(l, en, zh), en);
}

/**
 * Task #557: words worked out from catalogs and kept (a list's names by kind, an empty list's two lines). Where the
 * catalogs follow the language (the iPhone app) each is read again in the language of the moment, as a catalog's words
 * are; anywhere else this is `make()`, made once.
 */
export function wordsFrom<T extends object>(make: () => T): T {
  if (!live) return make();
  const first = make();
  const firstLang = lang;
  // make() reads the catalogs, which speak the language of the moment: `followed` calls it only in the language asked for.
  return followed((l) => (l === firstLang ? first : make()), first);
}

/** The same keys as `shape` (an array's indexes too), each a getter reading `make(language)`, made once per language. */
function followed<T extends object>(make: (l: Lang) => T, shape: T): T {
  const made = new Map<Lang, T>();
  const now = (): Record<string, unknown> => {
    let w = made.get(lang);
    if (!w) made.set(lang, (w = make(lang)));
    return w as Record<string, unknown>;
  };
  const out = (Array.isArray(shape) ? new Array(shape.length) : {}) as T;
  for (const k of Object.keys(shape)) Object.defineProperty(out, k, { enumerable: true, get: () => now()[k] });
  return out;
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
