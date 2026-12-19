// Task #364 (Flow 1 — Pre-connect Web Apps): websites the owner signs in to once in Hachi's cloud browser
// (Browser Use Cloud shared owner profile) so Hachi Main and every Pup stay signed in across runs.
// Generic `web_apps` schema underneath so adding more presets or custom URLs later is a config entry;
// v1 exposes preset IDs only (starting with SingleKey) and the server resolves loginUrl/host from this list.
import { array, boolean, enumOf, integer, isoDateTime, nullable, number, object, optional, refine, string, text, type Infer } from "./schema.ts";
import { hachiBrowserLiveURL } from "./textutil.ts";
import { AGENT_REQUEST_ID_MAX, AGENT_REQUEST_ID_MIN, CARD_QUESTION_ID_MIN, HACHI_HANDOFF_MESSAGE_MAX, HACHI_HANDOFF_PREVIEW_MAX_BYTES, QUESTION_ID_MAX } from "./limits.ts";
import { HACHI_HANDOFF_OPS, HACHI_HANDOFF_PREVIEW_PREFIX, HACHI_HANDOFF_STATES, HANDOFF_QUESTION_ID_RE, WEB_APP_IDS, WEB_APP_PRESET_ROWS } from "./shapes.ts";
import { HACHI_HANDOFF_WORKER_OPS } from "./shapes-made.ts";

/** Stable preset IDs (additive only). The list: shapes.ts. */
export { WEB_APP_IDS } from "./shapes.ts";
export type WebAppID = (typeof WEB_APP_IDS)[number];
export type WebAppIcon = "singlekey" | "globe";

export type WebAppPreset = {
  readonly id: WebAppID;
  readonly name: string;
  readonly host: string;
  readonly loginUrl: string;
  readonly loggedInPath?: string;
  readonly proxyCountry: string | null;
  readonly icon: WebAppIcon;
};

/** The presets. Their rows are written in shapes.ts (WEB_APP_PRESET_ROWS), which the agent Worker reads too. */
export const WEB_APP_PRESETS: readonly WebAppPreset[] = WEB_APP_PRESET_ROWS;

export const isWebAppID = (v: unknown): v is WebAppID => typeof v === "string" && (WEB_APP_IDS as readonly string[]).includes(v);
export const webAppPreset = (id: WebAppID): WebAppPreset => WEB_APP_PRESETS.find((w) => w.id === id)!;

export const webAppID = enumOf(WEB_APP_IDS);

/** One website entry as returned to Settings > Capabilities. */
export const webAppView = object({
  id: webAppID,
  name: text({ min: 1, max: 120 }),
  host: string({ min: 3, max: 253 }),
  loginUrl: string({ min: 10, max: 512 }),
  loggedInPath: optional(string({ min: 1, max: 120 })),
  proxyCountry: nullable(string({ min: 2, max: 8 })),
  connectedAt: nullable(string({ min: 10, max: 40 })),
  /** 2026-12-06: shown as DocuSign's "Connected as …": the account's name (or email) read from the site at sign-in. */
  account: optional(nullable(text({ min: 1, max: 120 }))),
  /** The row's switch, as a tool's: off, Hachi does not use the website (default on). */
  on: optional(boolean()),
});
export const webAppsView = object({
  available: boolean(),
  apps: array(webAppView, { max: 32 }),
});
export const webAppConnectResult = object({
  liveUrl: string({ min: 10, max: 2048 }),
});
export const webAppFinishResult = object({
  connected: boolean(),
  apps: array(webAppView, { max: 32 }),
});

export type WebAppView = Infer<typeof webAppView>;
export type WebAppsView = Infer<typeof webAppsView>;
export type WebAppConnectResult = Infer<typeof webAppConnectResult>;
export type WebAppFinishResult = Infer<typeof webAppFinishResult>;

// ---- Task #368 (Browser Handoff, 2026-12-06): Hachi hands its live browser to the owner for one step.
// Hachi's agent calls handoff_browser(message) with one sentence for the owner; the owner gets a card (and a push) whose
// window shows that very browser, half-filled as Hachi left it. Skip and Done are always there. For a few pages we tested
// (the agent Worker's own list, never the agent's), the window also closes by itself on a definite result. Done never
// stops the browser: Hachi reads the page and decides whether it worked.

/**
 * card ops: read it (and, on a tested page, check whether the step is done), the owner is done, or skips it. `preview`
 * (the product owner's feedback on task #368, 2026-12-07): read it with a small picture of the page as it is now
 * (hachiHandoffPreview), for the card while it waits; it changes nothing. The list: shapes.ts.
 */
export { HACHI_HANDOFF_OPS } from "./shapes.ts";
export type HachiHandoffOp = (typeof HACHI_HANDOFF_OPS)[number];
/** The agent Worker's own op too: the cloud says the question is over (answered from an old app, replaced, request ended). The list is made in shapes-made.ts; the agent Worker reads it. */
export { HACHI_HANDOFF_WORKER_OPS } from "./shapes-made.ts";
export type HachiHandoffWorkerOp = (typeof HACHI_HANDOFF_WORKER_OPS)[number];
/** waiting: the owner may act; done: Done pressed, or a tested page showed its result; skipped; timeout: the time ran out. The list: shapes.ts. */
export { HACHI_HANDOFF_STATES } from "./shapes.ts";
export type HachiHandoffState = (typeof HACHI_HANDOFF_STATES)[number];
/** The agent's one sentence for the owner, as the card shows it, at most: limits.ts. */
export { HACHI_HANDOFF_MESSAGE_MAX } from "./limits.ts";
/**
 * The answer that closes a hand-off question, by how it ended (fixed words: the page maps them back to its own words, and
 * Hachi reads them in get_request). Not "waiting": an open question has no answer.
 */
export const HACHI_HANDOFF_ANSWERS = { done: "Done", skipped: "Skipped", timeout: "Not done: the time ran out" } as const satisfies Record<Exclude<HachiHandoffState, "waiting">, string>;
/** An app from before the card: its two choices (the first is Done). */
export const HANDOFF_CHOICES = ["Done", "Skip"] as const;

/** The preview's picture at most (its JPEG's bytes): a bigger one is left out (image null), never cut. The number: limits.ts. */
export { HACHI_HANDOFF_PREVIEW_MAX_BYTES } from "./limits.ts";
/** How the picture's data: URL starts: shapes.ts. */
export { HACHI_HANDOFF_PREVIEW_PREFIX } from "./shapes.ts";
/** The preview's picture as a data: URL at most: HACHI_HANDOFF_PREVIEW_MAX_BYTES in base64, with its prefix. */
export const HACHI_HANDOFF_PREVIEW_MAX = HACHI_HANDOFF_PREVIEW_PREFIX.length + Math.ceil(HACHI_HANDOFF_PREVIEW_MAX_BYTES / 3) * 4;
/** A place on the page in its CSS pixels (a field scrolled above the window is above 0). */
const pagePx = number({ min: -1_000_000, max: 1_000_000 });

/**
 * The product owner's feedback on task #368 (2026-12-07): the card showed nothing of the page, and the window was black
 * for a few seconds while the live view connected. This is what Hachi's browser shows now: on the card (op preview, about
 * every 3 seconds while it waits and the page is in sight), and in the window until its live view is drawn. Taken over
 * the browser's own connection when asked, only while the hand-off waits, for the owner of its request only (as status);
 * never kept and never written to a log: it may show personal details.
 */
export const hachiHandoffPreview = object({
  /** The page's visible part, a small JPEG (about 640 pixels wide); null when it could not be taken or was too big. */
  image: nullable(string({ min: HACHI_HANDOFF_PREVIEW_PREFIX.length + 4, max: HACHI_HANDOFF_PREVIEW_MAX, pattern: /^data:image\/jpeg;base64,[A-Za-z0-9+/]+={0,2}$/ })),
  /** When it was taken. */
  at: isoDateTime(),
  /** The picture code's field on the page (else its picture), in CSS pixels from the window's top left; null: none. */
  box: nullable(object({ x: pagePx, y: pagePx, w: number({ min: 0, max: 1_000_000 }), h: number({ min: 0, max: 1_000_000 }) })),
  /** The window's size in CSS pixels; the picture is all of it, so the box is drawn at box / viewport of the picture. */
  viewport: nullable(object({ w: integer({ min: 1, max: 100_000 }), h: integer({ min: 1, max: 100_000 }) })),
});
export type HachiHandoffPreview = Infer<typeof hachiHandoffPreview>;

export const hachiHandoffView = object({
  requestId: string({ min: AGENT_REQUEST_ID_MIN, max: AGENT_REQUEST_ID_MAX, pattern: /^(?:drq|dlg|hch)_[A-Za-z0-9_-]+$/ }),
  questionId: string({ min: CARD_QUESTION_ID_MIN, max: QUESTION_ID_MAX, pattern: HANDOFF_QUESTION_ID_RE }),
  state: enumOf(HACHI_HANDOFF_STATES),
  message: text({ min: 1, max: HACHI_HANDOFF_MESSAGE_MAX }),
  /** The live view of Hachi's browser, while waiting only (checked: hachiBrowserLiveURL). */
  liveUrl: nullable(refine(string({ min: 10, max: 2048 }), (v) => (hachiBrowserLiveURL(v) ? null : "must be a live view of Hachi's browser"))),
  /** Until when the browser waits for the owner. */
  deadline: isoDateTime(),
  /** A page we tested: the window closes by itself when the step is done (Done still works). */
  auto: boolean(),
  /** op preview only, while it waits: what the browser shows now. */
  preview: optional(hachiHandoffPreview),
});
export type HachiHandoffView = Infer<typeof hachiHandoffView>;
