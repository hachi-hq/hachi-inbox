// Task:#567 (2026-12-21: "if you do not have the data, you are blind"): the steps of setting Hachi up,
// for product analytics (cloud/src/setup-steps.ts sends them): where a new account stops between signing up and its
// first reply. Closed values only. The page says the steps only it can see (POST API_ROUTES.setupStep) and the cloud
// takes nothing that is not listed here; every other step the cloud sees by itself. Never an address, a name, a code,
// what someone typed, or an error's own words.
import { CONNECTABLE_CHAT_APPS } from "./chat-login.ts";
import { enumOf, object, optional, string, type Infer } from "./schema.ts";

/** Why someone does not want to set up now (the first run's small question, answered only by who opens it). */
export const NOT_NOW_REASONS = ["no_card", "no_computer", "no_trust", "just_looking"] as const;
export type NotNowReason = (typeof NOT_NOW_REASONS)[number];

/** The steps the page says, each with the details it may carry (null: none). */
export const SETUP_PAGE_STEPS = {
  /** The first run's card (Hachi Cloud's free month, and running it yourself) was shown; its two buttons; "Not now?". */
  offer_seen: null,
  offer_start: null,
  offer_self_host: null,
  not_now: NOT_NOW_REASONS,
  /** "Not ready to set up?" pressed: straight into the empty inbox (task #345), in place of the question above. */
  offer_skipped: null,
  /** "Run it yourself": shown, the computer picked, what was copied, the Mac app's download, the link sent on from a phone. */
  self_host_seen: null,
  self_host_place: ["remote", "mac"],
  self_host_copy: ["agent", "command", "docker"],
  self_host_download: null,
  self_host_share: null,
  /** "Connect your email" (or a chat app): shown, an app pressed (before any sign-in started), left with none connected. */
  apps_seen: null,
  app_pressed: [...CONNECTABLE_CHAT_APPS, "gmail", "outlook"],
  apps_skipped: null,
  /** The inbox with something in it, the first time. */
  inbox_seen: null,
} as const satisfies Record<string, readonly string[] | null>;
export type SetupPageStep = keyof typeof SETUP_PAGE_STEPS;

/** Body of POST API_ROUTES.setupStep. */
export const setupStepBody = object({
  step: enumOf(Object.keys(SETUP_PAGE_STEPS) as [SetupPageStep, ...SetupPageStep[]]),
  detail: optional(string({ min: 1, max: 32 })),
});
export type SetupStepBody = Infer<typeof setupStepBody>;

/** Whether the detail is one this step may carry: a step with details needs one of them, one without takes none. */
export function setupDetailOk(b: SetupStepBody): boolean {
  const allowed: readonly string[] | null = SETUP_PAGE_STEPS[b.step];
  return allowed ? b.detail !== undefined && allowed.includes(b.detail) : b.detail === undefined;
}
