// Task:#570 (2026-12-22: "for every user and every chat-app sign-in, exactly where it ended"): one
// record for every screen a chat app's sign-in shows, for product analytics (cloud/src/login-track.ts sends them on as
// `login_screen`; the page side is web/src/chats/login-track.ts).
//
// An ATTEMPT is one opening of the connect dialog until it closes or connects. It keeps its id through QR <-> phone, Try
// again, new codes and new sessions. The page makes the id: random, it says nothing about the person.
// Every screen is one record, numbered `n` from 1 (its order), each time it comes: three wrong codes are three records.
// The last record is how the attempt ended (LOGIN_ENDS); one whose page said no end is ended `left` by the cloud.
// Closed values only: never a phone number, a code, a password, a name, or an error's own words.
import { connectableChatApp } from "./chat-login.ts";
import { LOGIN_CODE_MAX, LOGIN_SCREENS_MAX, LOGIN_SCREEN_AT_MAX_MS } from "./limits.ts";
import { array, boolean, enumOf, integer, object, optional, refine, string, type Infer } from "./schema.ts";

/** How an attempt ends, as its last record. `failed`: closed on a screen that said it stopped; `left`: the cloud's word for a page that vanished. */
export const LOGIN_ENDS = ["connected", "failed", "cancelled", "timed-out", "page-closed", "left"] as const;
export type LoginEndScreen = (typeof LOGIN_ENDS)[number];

/** WhatsApp's screens: the ids of the states in bridged/internal/networks/whatsapp/login_states.json, one to one. */
export const WHATSAPP_LOGIN_SCREENS = [
  "preparing", "qr", "qr-renewed", "phone", "code", "finishing", "connected", "reconnect", "number-short", "number-no-country",
  "number-refused", "rate-limited", "code-renewed", "network-lost", "unreachable", "client-outdated", "passkey", "pair-error",
  "cut-off", "temp-banned", "multidevice-off", "replaced", "inbox-offline", "ten-minutes", "cancel", "page-closed",
  "other-number", "phone-silent", "never-seen",
] as const;

/** Telegram's: the ids of the states in bridged/internal/networks/telegram/login_states.json, one to one. */
export const TELEGRAM_LOGIN_SCREENS = [
  "start", "reconnect", "preparing", "inbox-getting-ready", "start-refused", "start-conflict", "hachi-problem", "page-outdated",
  "plan-limit", "account-gone", "self-hosted", "qr", "qr-renewed", "qr-failed", "phone-number", "number-short", "number-sent",
  "number-refused", "number-banned", "not-registered", "email-required", "code-not-sent", "code-flood", "code-app", "code-sms",
  "code-call", "code-email", "code-fragment", "code-word", "code-options", "code-checking", "wrong-code", "code-expired",
  "password", "password-checking", "wrong-password", "password-forgot", "password-not-checked", "finishing",
  "signed-out-at-once", "account-deactivated", "connected", "other-account", "second-account", "offline", "inbox-offline",
  "check-failing", "unreachable", "rate-limited", "generic-stop", "never-seen", "timed-out", "moved", "cancelled", "page-closed",
] as const;

/** Instagram's: the ids of the states in bridged/internal/networks/instagram/login_states.json, one to one. */
export const INSTAGRAM_LOGIN_SCREENS = [
  "start", "reconnect", "preparing", "no-connection-place", "start-refused", "password", "phone-way", "signing-in",
  "website-sheet", "website-google-passkey", "website-sending", "website-closed", "website-refused", "wrong-password",
  "unknown-username", "not-a-username", "details-refused", "password-again", "choose-account", "generic-dialog", "choose-way",
  "need-authenticator", "totp", "sms-code", "whatsapp-code", "email-code", "backup-code", "choose-number", "code-options",
  "wrong-code", "stop-looks-like-wrong-code", "sms-not-available", "sms-link", "approve", "approve-number", "approve-refused",
  "was-it-you", "confirm-in-app", "web-challenge", "captcha", "captcha-wrong", "recaptcha", "google", "passkey",
  "no-way-we-can-use", "recovery", "reset-password", "add-email", "suspended", "pending-deletion", "rate-limited", "generic-stop",
  "never-seen", "several-checks", "finishing", "choose-profile", "profile-own-login", "inbox-not-loaded", "signed-out-at-once",
  "connected", "new-device-notice", "other-account", "unreachable", "offline", "inbox-offline", "timed-out", "stopped",
  "cancelled", "page-closed",
] as const;

/** Messenger's: the ids of the states in bridged/internal/networks/messenger/login_states.json, one to one. */
export const MESSENGER_LOGIN_SCREENS = [
  "start", "reconnect", "preparing", "no-connection-place", "start-refused", "password", "phone-way", "on-phone", "website-sheet",
  "website-google-passkey", "website-sending", "website-closed", "website-refused", "signing-in", "was-it-you", "wrong-password",
  "unknown-email", "phone-number-typed", "details-refused", "password-again", "choose-account", "generic-dialog", "choose-way",
  "choose-number", "need-authenticator", "totp", "sms-code", "whatsapp-code", "email-code", "backup-code", "code-options",
  "wrong-code", "stop-looks-like-wrong-code", "sms-not-available", "approve", "approve-number", "approve-refused", "captcha",
  "captcha-wrong", "refused-no-reason", "checkpoint", "recaptcha", "google", "passkey", "no-way-we-can-use", "recovery",
  "half-signed-in", "suspended", "rate-limited", "generic-stop", "never-seen", "several-checks", "finishing", "inbox-not-loaded",
  "signed-out-at-once", "pin", "pin-short", "pin-history-unread", "pin-checking", "pin-wrong", "pin-last", "pin-locked",
  "pin-forgot", "pin-not-checked", "pin-restore-failed", "pin-unconfirmed", "pin-save-failed", "connected", "no-pin-backup",
  "connected-new-only", "closed-at-pin", "restore-later", "remove-then-connect", "new-device-notice", "other-account",
  "unreachable", "offline", "inbox-offline", "timed-out", "stopped", "cancelled", "page-closed",
] as const;

/** LinkedIn's: the ids of the states in bridged/internal/networks/linkedin/login_states.json, one to one. */
export const LINKEDIN_LOGIN_SCREENS = [
  "start", "reconnect", "preparing", "no-connection-place", "start-refused", "password", "phone-way", "no-iphone", "signing-in",
  "wrong-details", "website-sheet", "website-check", "website-google-passkey", "website-not-picked-up", "website-sending",
  "website-closed", "website-refused", "email-code", "sms-code", "totp", "recovery-code", "wrong-code", "code-missing",
  "stop-looks-like-wrong-code", "approve", "approve-expired", "approve-refused", "several-checks", "web-check", "captcha",
  "restricted", "blocked", "page-unreadable", "region", "verified-not-finished", "finishing", "session-refused",
  "signed-out-at-once", "connected", "other-account", "rate-limited", "unreachable", "generic-stop", "never-seen", "offline",
  "inbox-offline", "timed-out", "stopped", "cancelled", "page-closed",
] as const;

/** X's: the ids of the states in bridged/internal/networks/twitter/login_states.json, one to one. */
export const X_LOGIN_SCREENS = [
  "connect-press", "reconnect-press", "preparing", "handoff-qr", "handoff-phone-browser", "link-in-browser", "no-iphone",
  "link-expired", "phone-again-loop", "sheet-x-login", "sheet-x-checks", "sheet-buttons-left", "sheet-google-stopped",
  "sheet-passkey-stopped", "sheet-no-cookies", "sheet-closed", "sheet-load-failed", "send-lost", "handoff-goes-on",
  "finishing-phone", "phone-left", "cloudflare", "session-refused", "no-account-id", "account-locked", "account-suspended",
  "x-rate-limited", "passcode", "passcode-short", "passcode-checking", "passcode-wrong", "passcode-last", "passcode-locked",
  "passcode-locked-already", "passcode-forgot", "passcode-create", "passcode-create-unsaid", "passcode-create-failed",
  "passcode-not-registered", "passcode-rate-limited", "passcode-not-verified", "passcode-server-down", "hachi-outdated",
  "passcode-phone-left", "connected", "phone-connected", "connected-load-fails", "reconnect-passcode-only",
  "reconnect-minute-wait", "reconnect-other-account", "second-account", "account-gone", "mac-window", "mac-window-closed",
  "mac-window-missing", "ext-offer", "ext-finish-on-x", "ext-cannot-read", "network-lost", "inbox-offline", "check-failing",
  "start-refused", "start-conflict", "inbox-restarting", "no-secure-connection", "page-outdated", "plan-limit", "not-offered",
  "old-app", "expired", "replaced", "cancelled", "page-closed", "never-seen",
] as const;

/**
 * The other apps' (Signal, Discord, Slack), and what an older page said of the four above, by what is on show. The ones above fit too (`qr`, `password`, `wrong-code`, `finishing` ...).
 */
export const OTHER_LOGIN_SCREENS = [
  /** The start was asked for, nothing is shown yet; and a wait with nothing for the person to do. */
  "starting", "waiting",
  /** A form by what it asks for: a username (with its password), an email, a code, anything else. */
  "login-form", "email", "code-entry", "form",
  /** A code to type on the phone, and an emoji or picture to match there. */
  "code-to-type", "picture",
  /** Ways to pick from; approving in the app on another device. */
  "choice", "approve",
  /** The app's own website: in the phone's sheet or the browser's extension, in the Mac's window, or handed to the phone. */
  "website", "mac-window", "handoff",
  /** Cannot happen on this device or in this inbox. */
  "elsewhere",
  /** What was sent did not work and the same form asks again (its `code` says why); a send that did not get there. */
  "wrong", "not-sent",
  /** The start itself failed; over, with Try again. */
  "not-started", "failed",
] as const;

/** Things the page does that are no screen of an app's own, for all of them. */
export const SHARED_LOGIN_SCREENS = [
  "offline", "inbox-offline", "help-opened", "help-closed", "way-changed", "try-again", "cancelled", "page-closed", "timed-out", "moved", "connected",
  /** The records were cut here: the attempt passed LOGIN_SCREENS_MAX (its end still comes), or the account LOGIN_ATTEMPTS_MAX. */
  "too-many",
] as const;

/** Every screen the page may say. `left` is the cloud's alone. */
export const LOGIN_PAGE_SCREENS = [.../* @__PURE__ */ new Set([...SHARED_LOGIN_SCREENS, ...WHATSAPP_LOGIN_SCREENS, ...TELEGRAM_LOGIN_SCREENS, ...INSTAGRAM_LOGIN_SCREENS, ...MESSENGER_LOGIN_SCREENS, ...LINKEDIN_LOGIN_SCREENS, ...X_LOGIN_SCREENS, ...OTHER_LOGIN_SCREENS])] as readonly LoginPageScreen[];
export type LoginPageScreen =
  | (typeof SHARED_LOGIN_SCREENS)[number] | (typeof WHATSAPP_LOGIN_SCREENS)[number] | (typeof TELEGRAM_LOGIN_SCREENS)[number] | (typeof OTHER_LOGIN_SCREENS)[number]
  | (typeof INSTAGRAM_LOGIN_SCREENS)[number] | (typeof MESSENGER_LOGIN_SCREENS)[number] | (typeof LINKEDIN_LOGIN_SCREENS)[number] | (typeof X_LOGIN_SCREENS)[number];
/** Every screen a record may have (`login_screen`'s `screen`). */
export const LOGIN_SCREENS = [...LOGIN_PAGE_SCREENS, "left"] as readonly LoginScreen[];
export type LoginScreen = LoginPageScreen | "left";
/** The ends the page says. */
export type LoginPageEnd = Exclude<LoginEndScreen, "left">;

export const isLoginEnd = (screen: string): screen is LoginEndScreen => (LOGIN_ENDS as readonly string[]).includes(screen);

export const LOGIN_WAYS = ["qr", "phone"] as const;
export type LoginWay = (typeof LOGIN_WAYS)[number];

/**
 * A bridge's constant (a step's id, an error's code) as a record may carry it: words of letters joined by dots
 * ("FI.MAU.WHATSAPP.PAIR_ERROR"). Anything with a longer number, an @ or a space could be somebody's: undefined.
 */
export function loginConstant(v: unknown): string | undefined {
  return typeof v === "string" && v.length <= LOGIN_CODE_MAX && /^[A-Za-z][A-Za-z0-9_-]*(?:\.[A-Za-z0-9_-]+)*$/.test(v) && !/[0-9]{3}/.test(v) ? v : undefined;
}

/** An attempt's id: random (loginAttemptID). */
export const loginAttempt = string({ min: 19, max: 35, pattern: /^la_[a-z0-9]+$/, format: "login-attempt-id" });

export const loginScreenRecord = object({
  /** From 1, one more for each record of the attempt: the order, and what a record sent again is known by. */
  n: integer({ min: 1, max: LOGIN_SCREENS_MAX }),
  screen: enumOf(LOGIN_PAGE_SCREENS),
  way: optional(enumOf(LOGIN_WAYS)),
  /** The bridge's constant error code (loginConstant), when there was one. */
  code: optional(refine(string({ min: 1, max: LOGIN_CODE_MAX }), (v) => (loginConstant(v) ? null : "is not a constant"))),
  /** Milliseconds since the attempt began. */
  at: integer({ min: 0, max: LOGIN_SCREEN_AT_MAX_MS }),
});
export type LoginScreenRecord = Infer<typeof loginScreenRecord>;

/** Body of POST API_ROUTES.loginScreen. A record may be sent again (its answer lost): it counts once. */
export const loginScreenBody = object({
  attempt: loginAttempt,
  app: connectableChatApp,
  /** An account signs in again (Reconnect). */
  again: boolean(),
  screens: array(loginScreenRecord, { min: 1, max: LOGIN_SCREENS_MAX }),
});
export type LoginScreenBody = Infer<typeof loginScreenBody>;
