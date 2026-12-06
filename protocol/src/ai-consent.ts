// Task #344 (Apple guideline 5.1.2(i), November 2025): before any of a workspace's personal data goes to an AI service
// that is not Hachi's own, its Owner is asked, by name of the services, and says yes or no. One answer per workspace
// (its room keeps it, KV "aiConsent"): get_ai_consent reads it, set_ai_consent gives it (the Owner's alone). Until the
// answer is yes the cloud sends nothing to any of them: sorting (TypeSafe), the categories' writer and the sessions'
// titles (OpenAI), Hachi's own agent (OpenAI, Anthropic, OpenRouter, Google Vertex AI) and voice typing (ElevenLabs,
// Cerebras) refuse with AI_CONSENT_NEEDED_MESSAGE. A no deletes nothing: it pauses what was on (sorting, Hachi's own
// agent: `paused`), and an Allow after it brings that back. A room from before this, whose sorting or Hachi was already on, keeps
// working (a record of version 0, by "legacy"); its Owner is asked once, as every Owner is when AI_CONSENT_VERSION goes up.
import { boolean, integer, nullable, object, optional, string, type Infer } from "./schema.ts";

/** The version of what the Owner is asked (the services named): an answer to an older one is asked again. */
export const AI_CONSENT_VERSION = 1;
/** `by` of a room from before consent, whose AI was on: it keeps working until its Owner answers. */
export const AI_CONSENT_LEGACY_BY = "legacy";
/** The word the cloud's refusals carry, for a client to tell this refusal from others (aiConsentNeeded). */
export const AI_CONSENT_NEEDED = "ai_consent_needed";
/** What the cloud answers (NOT_ALLOWED) to anything that would send data to an AI service before the Owner allowed it. */
export const AI_CONSENT_NEEDED_MESSAGE = `Hachi may not use AI services in this workspace until its owner allows it in Settings (${AI_CONSENT_NEEDED}).`;

/** Whether an error is the cloud's AI consent refusal. */
export const aiConsentNeeded = (e: { code?: string; message?: string } | null | undefined): boolean => e?.code === "NOT_ALLOWED" && typeof e.message === "string" && e.message.includes(AI_CONSENT_NEEDED);

/**
 * The AI services the Owner is asked about, in the order the screen names them: what each is for (its label is the
 * clients' words) and the providers, by their own names (never translated, the same in every language), as the Privacy
 * Policy names them (Apple checks that the two agree). 2026-12-05: OpenRouter is named as a provider of its own.
 */
export const AI_CONSENT_SERVICES = [
  { key: "sorting", providers: ["TypeSafe"] },
  { key: "agent", providers: ["OpenAI", "Anthropic", "OpenRouter", "Google Vertex AI"] },
  { key: "voice", providers: ["ElevenLabs", "Cerebras"] },
] as const satisfies readonly { key: string; providers: readonly string[] }[];
export type AiConsentService = (typeof AI_CONSENT_SERVICES)[number]["key"];

/**
 * What a no paused, and an Allow after it brings back exactly: sorting, if it was on then; Hachi's own agent, if it was on
 * then (kept whole while paused: its memory, chat and helpers; it is only not woken, nor runs anything of its own).
 */
export const aiConsentPaused = object({ sorting: boolean(), agent: boolean() });
export type AiConsentPaused = Infer<typeof aiConsentPaused>;

/**
 * The Owner's answer: yes or no, to which version, when (ms) and by whom (their account's id, or AI_CONSENT_LEGACY_BY).
 * `paused`, on a no only: what it paused (nothing is deleted by a no).
 */
export const aiConsent = object({
  allowed: boolean(),
  version: integer({ min: 0, max: 1_000_000 }),
  at: integer({ min: 0, max: Number.MAX_SAFE_INTEGER }),
  by: string({ min: 1, max: 128, pattern: /^[A-Za-z0-9_-]+$/ }),
  paused: optional(aiConsentPaused),
});
export type AiConsent = Infer<typeof aiConsent>;

/**
 * get_ai_consent and set_ai_consent's answer: the answer kept (null: none yet), the version asked about now, and whether
 * the caller is the workspace's Owner (only the Owner is asked and may answer; a Member is not asked).
 */
export const aiConsentView = object({
  consent: nullable(aiConsent),
  version: integer({ min: 1, max: 1_000_000 }),
  owner: boolean(),
});
export type AiConsentView = Infer<typeof aiConsentView>;

/** set_ai_consent's params. */
export const aiConsentSet = object({ allowed: boolean() });

/** AI may be used: the Owner's yes (of any version: an older one keeps working until the Owner answers again). */
export const aiAllowedBy = (c: AiConsent | null | undefined): boolean => c?.allowed === true;

/** The Owner is to be asked: no answer yet, or one to an older version than this one. */
export const aiConsentAsk = (v: Pick<AiConsentView, "consent" | "version" | "owner"> | null | undefined): boolean => !!v && v.owner && (v.consent === null || v.consent.version < v.version);
