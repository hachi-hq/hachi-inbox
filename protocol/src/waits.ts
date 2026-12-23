// Task #577: how long people wait, for product analytics (cloud/src/analytics.ts wait_timed): a page times itself and says it
// once (POST API_ROUTES.waits), long after its first screen; the room times Hachi's drafts. Closed words and whole
// milliseconds only: never which chat, an address or a word of anyone's.
import { WAIT_CHAT_OPENS_MAX } from "./limits.ts";
import { array, enumOf, integer, object, optional, refine, type Infer } from "./schema.ts";

/**
 * What a page may say. page_start: the navigation's start to the first paint of the inbox. first_row: to its first chat row.
 * chat_open: the press to the chat's messages painted. app_launch: the iPhone app's own (no app sends it yet).
 */
export const PAGE_WAITS = ["page_start", "first_row", "chat_open", "app_launch"] as const;
/** Every kind: and hachi_draft, the owner's hand-off to Hachi's draft, which only the room times. */
export type WaitKind = (typeof PAGE_WAITS)[number] | "hachi_draft";
/** Where an opened chat's messages came from: kept on the device (or in memory), or read from the server. */
export const WAIT_SOURCES = ["device", "server"] as const;
export type WaitSource = (typeof WAIT_SOURCES)[number];

const wait = object({ what: enumOf(PAGE_WAITS), ms: integer({ min: 0, max: Number.MAX_SAFE_INTEGER }), source: optional(enumOf(WAIT_SOURCES)) });
export type Wait = Infer<typeof wait>;

/** Body of POST API_ROUTES.waits: each kind once, but chat_open, WAIT_CHAT_OPENS_MAX times at most and alone with a source. */
export const waitsBody = object({
  waits: refine(array(wait, { min: 1, max: PAGE_WAITS.length - 1 + WAIT_CHAT_OPENS_MAX }), (waits) => {
    if (waits.some((w) => (w.what === "chat_open") !== (w.source !== undefined))) return "a source goes with chat_open alone";
    return PAGE_WAITS.some((k) => waits.filter((w) => w.what === k).length > (k === "chat_open" ? WAIT_CHAT_OPENS_MAX : 1)) ? "said too many times" : null;
  }),
});
export type WaitsBody = Infer<typeof waitsBody>;
