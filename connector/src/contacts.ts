// Names for the numbers and addresses iMessage gives instead of names, and the one form a number or address is compared
// in. Nothing fills the book of names in this connector (no helper app reads the owner's Contacts any more), so numbers stay numbers.
let book: ReadonlyMap<string, string> = new Map();

// The invisible direction marks Contacts and iOS put around numbers.
const clean = (s: string) => s.replace(/[\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, "").trim();
const PHONE = /^\+?[\d\s().-]{7,24}$/;
const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

export function isAddress(s: string): boolean {
  const t = clean(s);
  return EMAIL.test(t) || (PHONE.test(t) && t.replace(/\D/g, "").length >= 7);
}

/** One form for a number or email however it is written; a North American number with or without its 1. */
export function contactKey(s: string): string | null {
  const t = clean(s);
  if (EMAIL.test(t)) return t.toLowerCase();
  if (!PHONE.test(t)) return null;
  const d = t.replace(/\D/g, "");
  if (d.length < 7) return null;
  return d.length === 11 && d.startsWith("1") ? d.slice(1) : d;
}

export function sameAddress(a: string, b: string): boolean {
  const k = contactKey(a);
  return k !== null && k === contactKey(b);
}

export function contactName(s: unknown): string | undefined {
  if (typeof s !== "string") return undefined;
  const k = contactKey(s);
  return k ? book.get(k) : undefined;
}

export function setContacts(next: ReadonlyMap<string, string>): void {
  book = next;
}
