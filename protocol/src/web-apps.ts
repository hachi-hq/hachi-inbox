// Task #364 (Flow 1 — Pre-connect Web Apps): websites the owner signs in to once in Hachi's cloud browser
// (Browser Use Cloud shared owner profile) so Hachi Main and every Pup stay signed in across runs.
// Generic `web_apps` schema underneath so adding more presets or custom URLs later is a config entry;
// v1 exposes preset IDs only (starting with SingleKey) and the server resolves loginUrl/host from this list.
import { array, boolean, enumOf, isoDateTime, nullable, object, optional, refine, string, text, type Infer } from "./schema.ts";
import { hachiBrowserLiveURL } from "./textutil.ts";

/** Stable preset IDs (additive only). */
export const WEB_APP_IDS = ["singlekey"] as const;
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

export const WEB_APP_PRESETS: readonly WebAppPreset[] = [
  {
    id: "singlekey",
    name: "SingleKey",
    host: "app.singlekey.com",
    loginUrl: "https://app.singlekey.com/login",
    loggedInPath: "/l/",
    proxyCountry: null,
    icon: "singlekey",
  },
];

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

/** card ops: read it (and, on a tested page, check whether the step is done), the owner is done, or skips it. */
export const HACHI_HANDOFF_OPS = ["status", "done", "skip"] as const;
export type HachiHandoffOp = (typeof HACHI_HANDOFF_OPS)[number];
/** The agent Worker's own op too: the cloud says the question is over (answered from an old app, replaced, request ended). */
export const HACHI_HANDOFF_WORKER_OPS = [...HACHI_HANDOFF_OPS, "release"] as const;
export type HachiHandoffWorkerOp = (typeof HACHI_HANDOFF_WORKER_OPS)[number];
/** waiting: the owner may act; done: Done pressed, or a tested page showed its result; skipped; timeout: the time ran out. */
export const HACHI_HANDOFF_STATES = ["waiting", "done", "skipped", "timeout"] as const;
export type HachiHandoffState = (typeof HACHI_HANDOFF_STATES)[number];
/** The agent's one sentence for the owner, as the card shows it. */
export const HACHI_HANDOFF_MESSAGE_MAX = 200;
/**
 * The answer that closes a hand-off question, by how it ended (fixed words: the page maps them back to its own words, and
 * Hachi reads them in get_request). Not "waiting": an open question has no answer.
 */
export const HACHI_HANDOFF_ANSWERS = { done: "Done", skipped: "Skipped", timeout: "Not done: the time ran out" } as const satisfies Record<Exclude<HachiHandoffState, "waiting">, string>;
/** An app from before the card: its two choices (the first is Done). */
export const HANDOFF_CHOICES = ["Done", "Skip"] as const;

export const hachiHandoffView = object({
  requestId: string({ min: 8, max: 64, pattern: /^(?:drq|dlg|hch)_[A-Za-z0-9_-]+$/ }),
  questionId: string({ min: 12, max: 40, pattern: /^qst_hb_[A-Za-z0-9_-]+$/ }),
  state: enumOf(HACHI_HANDOFF_STATES),
  message: text({ min: 1, max: HACHI_HANDOFF_MESSAGE_MAX }),
  /** The live view of Hachi's browser, while waiting only (checked: hachiBrowserLiveURL). */
  liveUrl: nullable(refine(string({ min: 10, max: 2048 }), (v) => (hachiBrowserLiveURL(v) ? null : "must be a live view of Hachi's browser"))),
  /** Until when the browser waits for the owner. */
  deadline: isoDateTime(),
  /** A page we tested: the window closes by itself when the step is done (Done still works). */
  auto: boolean(),
});
export type HachiHandoffView = Infer<typeof hachiHandoffView>;
