// A seat: a sign-in of its own for each workspace that shows the app in its page (FRAME_ANCESTORS). A browser has one
// session cookie per seat, beside the normal one of its own tabs, so two workspaces may be signed in to two accounts at
// once. The seat gives no right: it says which of the browser's cookies a request is read with, and nothing else.
//
// It travels as the space does (web.ts SPACE_HEADER, SPACE_PARAM): a header on fetches, `?seat=` on what the browser asks
// for itself (a page, /live, a picture, a download, a sign-in's start), a sign-in's own sealed state for its way back. None
// named: the normal cookie, as before there were seats. One that names no seat of an allowed host is refused (400
// BAD_PARAMS), the page too: never read with another cookie in its place.
import { SEAT_SERVER_ID_MAX } from "./limits.ts";

/** The seat of a request with headers: `<host>~<server id>`. With SEAT_PARAM in the address too, both must say the same. */
export const SEAT_HEADER = "x-hachi-seat";
/** The same in an address: `?seat=<host>~<server id>`, once. */
export const SEAT_PARAM = "seat";

const SEAT_RE = new RegExp(`^([a-z0-9-]+(?:\\.[a-z0-9-]+)+)~([A-Za-z0-9_-]{1,${SEAT_SERVER_ID_MAX}})$`);

/** The two parts of a seat: the host of the page around the app (lower case, no port), and which of its workspaces. Null: not a seat. Whether the host may have one is the cloud's to say. */
export function parseSeat(v: unknown): { host: string; server: string } | null {
  const p = typeof v === "string" ? SEAT_RE.exec(v) : null;
  return p ? { host: p[1]!, server: p[2]! } : null;
}

/** A name shared by every page of the app in a browser (a store, a channel), kept apart for a seat. None: as it is. */
export const nameInSeat = (name: string, seat: string | null | undefined): string => (seat ? `${name}@${seat}` : name);

/** An address of the app's own with the seat in its query, before its #fragment. None, or one there already: as it is. */
export function withSeat(url: string, seat: string | null | undefined): string {
  if (!seat) return url;
  const hash = url.indexOf("#");
  const head = hash < 0 ? url : url.slice(0, hash);
  if (/[?&]seat=/.test(head)) return url;
  return `${head}${head.includes("?") ? "&" : "?"}${SEAT_PARAM}=${encodeURIComponent(seat)}${hash < 0 ? "" : url.slice(hash)}`;
}
