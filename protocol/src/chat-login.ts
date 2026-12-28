// Connecting chat apps from the owner's page (Settings > Chats): the shapes of the chat_apps and
// chat_login_* actions. The connector runs Beeper's own sign-in for a network (Beeper Client API:
// GET /v1/bridges, login flows, login sessions and their steps) and hands the page only what a step
// needs: a QR code's data, a code to type on the phone, a form's fields, or "a sign-in window is open
// on your Mac" (a website sign-in, done in a small window the connector opens on the Mac).
// What the owner types (a phone number, a code, a password) goes page -> cloud -> connector ->
// Beeper and is kept nowhere on the way; a QR code's data and a website's cookies are sign-in
// secrets too. None of it is logged.
import { array, boolean, discriminated, enumOf, integer, literal, object, optional, record, string, text, type Infer } from "./schema.ts";
import { ACCOUNT_STATUSES, accountID } from "./model.ts";
import { SIGNIN_EXTRACT_JS_MAX, SIGNIN_STEP_IMAGE_MAX } from "./limits.ts";

/**
 * The chat apps J-Inbox offers, in the order Settings > Chats lists them. Nothing else is ever
 * offered or shown there, and Beeper's own account (its Matrix network) never is. Matched to
 * Beeper's bridges by the bridge's id and type (`chatAppOf`), never by a display name.
 * iMessage runs on the Mac itself: shown, never connected from the page.
 */
export const CHAT_APP_KEYS = ["whatsapp", "telegram", "instagram", "messenger", "linkedin", "x", "discord", "slack", "signal", "imessage"] as const;
export type ChatAppKey = (typeof CHAT_APP_KEYS)[number];
/** The ones the page can connect (iMessage is "On this Mac"). */
export const CONNECTABLE_CHAT_APPS = CHAT_APP_KEYS.filter((k) => k !== "imessage") as Exclude<ChatAppKey, "imessage">[];
export type ConnectableChatApp = Exclude<ChatAppKey, "imessage">;

/**
 * iMessage read from the owner's own Mac by hachi-bridged (its account "local-imessage_mac"): what the owner does there is done
 * in Messages itself. It takes only its own six reactions (MAC_REACTIONS), and there one can edit, unsend and delete a message
 * and start a chat (edit_message, unsend_message, start_chat), which no other network here can.
 */
export const isMacMessages = (accountID: string | undefined): boolean => !!accountID?.startsWith("local-imessage_");
/** The reactions Messages takes from another program. */
export const MAC_REACTIONS = ["❤️", "👍", "👎", "😂", "‼️", "❓"] as const;

/**
 * How Beeper names each app's bridges: a bridge whose id (without "local-") or whose type is one of
 * these belongs to the app. Bridge ids seen in 2026-11: "local-whatsapp", "local-telegram",
 * "local-signal", "local-discord", "local-slack", "local-facebook", "local-instagram"; cloud bridges
 * use their type ("discordgo", "slackgo", "instagramgo", "linkedin", "twitter").
 */
export const CHAT_APP_BRIDGES: Record<ChatAppKey, readonly string[]> = {
  whatsapp: ["whatsapp"],
  telegram: ["telegram"],
  instagram: ["instagram", "instagramgo"],
  messenger: ["facebook", "facebookgo", "messenger"],
  linkedin: ["linkedin"],
  x: ["twitter", "x"],
  discord: ["discord", "discordgo"],
  slack: ["slack", "slackgo"],
  signal: ["signal"],
  imessage: ["imessage", "imessagego"],
};

/** The words for each app (the page's own; never Beeper's display text). */
export const CHAT_APP_NAMES: Record<ChatAppKey, string> = {
  whatsapp: "WhatsApp",
  telegram: "Telegram",
  instagram: "Instagram",
  messenger: "Messenger",
  linkedin: "LinkedIn",
  x: "X",
  discord: "Discord",
  slack: "Slack",
  signal: "Signal",
  imessage: "iMessage",
};

const lower = (v: unknown) => (typeof v === "string" ? v.toLowerCase() : "");

/** The app a Beeper bridge belongs to, by its id first, then its type; null for anything else (Beeper's own "matrix", Google Voice, LINE...). */
export function chatAppOf(bridge: { id?: unknown; type?: unknown }): ChatAppKey | null {
  const idKey = lower(bridge.id).replace(/^local-/, "");
  const typeKey = lower(bridge.type);
  for (const k of CHAT_APP_KEYS) if (CHAT_APP_BRIDGES[k].includes(idKey)) return k;
  for (const k of CHAT_APP_KEYS) if (CHAT_APP_BRIDGES[k].includes(typeKey)) return k;
  return null;
}

/**
 * Which login flow the page asks for, best first, by where it is. On a computer a QR code is
 * scanned with the phone; on the phone itself it cannot be, so there WhatsApp and Telegram use their
 * code flows, Signal and Discord (QR only) say to connect on a computer ("computer"), and Instagram,
 * whose sign-in is its own website in a window on the Mac, says it needs the Mac ("mac"). A flow the
 * bridge does not offer is skipped; none left: Beeper's default.
 */
export const CHAT_APP_FLOWS: Record<ConnectableChatApp, { computer: readonly string[]; phone: readonly string[] | "computer" | "mac" }> = {
  whatsapp: { computer: ["qr"], phone: ["phone"] },
  telegram: { computer: ["qr"], phone: ["phone"] },
  signal: { computer: ["qr"], phone: "computer" },
  discord: { computer: ["qr"], phone: "computer" },
  slack: { computer: ["email"], phone: ["email"] },
  messenger: { computer: ["messenger-lite-android", "messenger", "facebook"], phone: ["messenger-lite-android"] },
  instagram: { computer: ["instagram"], phone: "mac" },
  linkedin: { computer: [], phone: [] },
  x: { computer: [], phone: [] },
};

/**
 * The same for a cloud inbox (Hachi Cloud): its connector has no sign-in window, so a website's own
 * sign-in cannot happen there. Instagram, Messenger, LinkedIn and X sign in with their username and
 * password instead (Beeper's bridges offer it; Beeper signs in from its own servers), on a computer and
 * on a phone alike. Flow ids measured on Beeper's cloud bridges, 2026-11-08.
 */
export const CLOUD_CHAT_APP_FLOWS: Record<ConnectableChatApp, { computer: readonly string[]; phone: readonly string[] | "computer" }> = {
  whatsapp: { computer: ["qr"], phone: ["phone"] },
  telegram: { computer: ["qr"], phone: ["phone"] },
  signal: { computer: ["qr"], phone: "computer" },
  discord: { computer: ["qr"], phone: "computer" },
  slack: { computer: ["email"], phone: ["email"] },
  messenger: { computer: ["messenger-lite-android", "messenger-lite"], phone: ["messenger-lite-android", "messenger-lite"] },
  instagram: { computer: ["instagram-password", "android"], phone: ["instagram-password", "android"] },
  linkedin: { computer: ["password"], phone: ["password"] },
  x: { computer: ["password"], phone: ["password"] },
};

/**
 * The same for a cloud inbox on the bridged engine (hachi-bridged, protocol hosting.ts HOSTED_ENGINES): the
 * mautrix bridges in our own process, bridge ids "local-<network>" with provider "local", so chatAppOf
 * and the connector's bridgeForNew take them as they are. WhatsApp (mautrix-whatsapp's connector):
 * "qr", or "phone", a pairing code typed on the phone (LoginFlowIDQR / LoginFlowIDPhone, v0.2610.0).
 * Instagram (mautrix-meta's igconnector, bridge "local-instagram", type "instagramgo"): "android", its
 * username and password through Instagram's Android API, then a code from an authenticator app (as
 * Beeper's Instagram sign-in). Its other flows, "instagram" (cookies from a web view) and
 * "instagram-password" (Instagram's web API), stay on the bridge but the page does not use them.
 * LinkedIn (mautrix-linkedin, bridge "local-linkedin", type "linkedin"): "password", the email or phone
 * number and password, then the check LinkedIn asks for (a code by email, text or authenticator app, or
 * approval in the LinkedIn app). Its "cookies" flow stays on the bridge but the page does not use it.
 * Messenger (mautrix-meta's Messenger connector, bridge "local-messenger", type "facebookgo"):
 * "messenger-lite-android", the email or phone and password through Messenger's Android API, then a code
 * from an authenticator app, then (optional) the secure storage PIN for encrypted chats' history.
 * Telegram (mautrix-telegram, bridge "local-telegram", type "telegram"): the cloud's own flows, its QR code
 * on a computer and the phone number and code on the phone.
 * The others keep the cloud's until their bridges come to hachi-bridged (the page shows them Coming soon).
 */
export const BRIDGED_CHAT_APP_FLOWS: Record<ConnectableChatApp, { computer: readonly string[]; phone: readonly string[] | "computer" }> = {
  ...CLOUD_CHAT_APP_FLOWS,
  whatsapp: { computer: ["qr"], phone: ["phone"] },
  instagram: { computer: ["android"], phone: ["android"] },
  linkedin: { computer: ["password"], phone: ["password"] },
  messenger: { computer: ["messenger-lite-android"], phone: ["messenger-lite-android"] },
};

/** The chat apps hachi-bridged connects today (the image's HACHI_BRIDGED_NETWORKS). X only through its website (WEBSITE_CHAT_APP_FLOWS). */
export const BRIDGED_CHAT_APPS: readonly ConnectableChatApp[] = ["whatsapp", "telegram", "instagram", "linkedin", "messenger", "x"];

/**
 * Signing in on the app's own website, in the iPhone app (HAC-55): the page hands the bridge's cookies step to the
 * app, which shows the site in a sheet of its own and gives back what the bridge asked for (cookies, a page's request
 * headers), as the Mac's sign-in window does. The bridges' cookie flows on hachi-bridged, best first: X (mautrix-twitter),
 * Instagram and Messenger (mautrix-meta: facebook.com before messenger.com), LinkedIn (its cookies and request headers).
 */
export const WEBSITE_CHAT_APP_FLOWS: Partial<Record<ConnectableChatApp, readonly string[]>> = {
  x: ["cookies"],
  instagram: ["instagram"],
  messenger: ["facebook", "messenger"],
  linkedin: ["cookies"],
};

/** Apps whose only sign-in on hachi-bridged is their website: X (its password sign-in needs a token only a real browser makes). */
export const WEBSITE_ONLY_CHAT_APPS: readonly ConnectableChatApp[] = ["x"];

/** The site a website flow signs in on, as the page names it ("Sign in on x.com instead"). */
export const WEBSITE_CHAT_APP_SITES: Partial<Record<ConnectableChatApp, string>> = { x: "x.com", instagram: "instagram.com", messenger: "facebook.com", linkedin: "linkedin.com" };

/** The flow to use: the first preferred one the bridge offers; undefined = Beeper's default (or none offered). */
export function pickFlow(preferred: readonly string[], offered: readonly { id: string }[]): string | undefined {
  for (const id of preferred) if (offered.some((f) => f.id === id)) return id;
  return undefined;
}

/** Beeper's bridge ids (e.g. "local-whatsapp", "telegram"). */
export const bridgeID = string({ min: 1, max: 128, pattern: /^[A-Za-z0-9_.-]+$/, format: "bridge-id" });
/** A login flow's id (e.g. "qr", "phone", "messenger-lite-android"). */
export const loginFlowID = string({ min: 1, max: 128, pattern: /^[A-Za-z0-9_.:-]+$/, format: "flow-id" });
/** The connector's own name for one sign-in in progress (not Beeper's). */
export const chatLoginSessionID = string({ min: 8, max: 64, pattern: /^cl_[A-Za-z0-9_-]+$/, format: "chat-login-id" });
/** A step's id as Beeper names it (e.g. "fi.mau.whatsapp.qr"): printable ASCII. */
export const loginStepID = string({ min: 1, max: 256, pattern: /^[\x21-\x7e]+$/, format: "step-id" });
/** A form field's id, as Beeper names it. */
export const loginFieldID = string({ min: 1, max: 128, pattern: /^[\x21-\x7e]+$/, format: "field-id" });
/** One value the owner typed. Long enough for a pasted token; nothing keeps it. */
export const loginFieldValue = string({ min: 0, max: 4000 });
export const MAX_LOGIN_FIELDS = 10;
export const chatAppKey = enumOf(CHAT_APP_KEYS);
export const connectableChatApp = enumOf(CONNECTABLE_CHAT_APPS);

/**
 * How a field is shown: password is masked; code is a one-time code (numeric keyboard where it
 * fits); tel a phone number. The connector maps Beeper's suggested types onto these.
 */
export const CHAT_LOGIN_FIELD_KINDS = ["text", "password", "email", "tel", "code", "url", "select"] as const;
export type ChatLoginFieldKind = (typeof CHAT_LOGIN_FIELD_KINDS)[number];

export const chatLoginField = object({
  id: loginFieldID,
  label: string({ min: 1, max: 200 }),
  kind: enumOf(CHAT_LOGIN_FIELD_KINDS),
  placeholder: optional(string({ min: 1, max: 200 })),
  optional: optional(boolean()),
  /** Beeper's own suggestion for the field (never anything the owner typed). */
  initial: optional(string({ min: 1, max: 500 })),
  /** A select field's choices (an app's own dialog: "Try again", "Forgot password?"); the value sent is one of them. */
  options: optional(array(string({ min: 1, max: 100 }), { max: 10 })),
  /**
   * How long the value must be, as the app says (added 2026-11-14: X's passcode is exactly 4 digits, where the page
   * guessed 6). Both equal: exactly that many; absent: not said.
   */
  minLength: optional(integer({ min: 1, max: 64 })),
  maxLength: optional(integer({ min: 1, max: 64 })),
});
export type ChatLoginField = Infer<typeof chatLoginField>;

export const chatLoginFlow = object({ id: loginFlowID, name: string({ min: 1, max: 100 }) });
export type ChatLoginFlow = Infer<typeof chatLoginFlow>;

/** One account of a chat app, as the page shows it. */
export const chatAppAccount = object({
  accountID,
  /** Who the owner is there (Beeper's user name, phone number or handle). */
  name: optional(string({ min: 1, max: 200 })),
  status: enumOf(ACCOUNT_STATUSES),
  statusText: optional(string({ min: 1, max: 200 })),
  /** Signed out or stopped: Reconnect runs the same sign-in again for this account. */
  needsReconnect: boolean(),
  /** Remove… can sign Beeper out of it (it has a bridge login). */
  removable: boolean(),
  /**
   * Task #419: it was connected with Hachi Connect, the browser extension (its last sign-in's website step was answered by
   * it). The cloud's own record, added only for a page that asks (chat_apps connectedWith); never from the computer.
   */
  connectedWith: optional(literal("hachiConnect")),
});
export type ChatAppAccount = Infer<typeof chatAppAccount>;

/**
 * available: Connect works; full: the app's own limit of accounts is reached (another cannot be
 * added); unavailable: Beeper cannot add one right now, or this Beeper has no bridge for it.
 */
export const CHAT_APP_STATES = ["available", "full", "unavailable"] as const;

/** One chat app as Beeper has it on this computer. */
export const chatApp = object({
  app: chatAppKey,
  state: enumOf(CHAT_APP_STATES),
  /** The bridge a new account would use runs on this computer (an on-device bridge), not on Beeper's servers. */
  onDevice: boolean(),
  /** The ways to sign in Beeper offers for it (ids the page picks from with CHAT_APP_FLOWS). Empty: Beeper's default. */
  flows: array(chatLoginFlow, { max: 8 }),
  accounts: array(chatAppAccount, { max: 20 }),
});
export type ChatApp = Infer<typeof chatApp>;

/** What a display step shows: a QR code to scan, a code to type on the phone, an emoji picture, or nothing (just wait). */
export const CHAT_LOGIN_SHOW = ["qr", "code", "emoji", "nothing"] as const;

/** What a website sign-in collects, as the bridge asks (the Mac's sign-in window and the iPhone app take the same). */
export const SIGNIN_FIELD_TYPES = ["cookie", "header", "local_storage"] as const;
export const signinRequest = object({
  /** The sheet's or window's title: "Sign in to X". */
  title: string({ min: 1, max: 200 }),
  /** https; or http on the computer itself, a local test page (the connector's own rule; the iPhone app opens https only). */
  url: string({ min: 9, max: 2048, pattern: /^(?:https:\/\/|http:\/\/(?:127\.0\.0\.1|localhost)[:/])[^\s<>"'`]+$/, format: "signin-url" }),
  /** The bridge's browser: the site must see it (Meta ties the session to it). */
  userAgent: optional(string({ min: 1, max: 1000 })),
  /** Collect only once the site's address matches this (none: any address). */
  expectedFinalURLRegex: optional(string({ min: 1, max: 2000 })),
  /** optional: the bridge can do without it (Instagram's rur, shbid...); the sheet finishes once the others have values. */
  fields: array(object({ id: loginFieldID, name: string({ min: 1, max: 256 }), type: enumOf(SIGNIN_FIELD_TYPES), optional: optional(literal(true)) }), { min: 1, max: 32 }),
  /** The bridge's helper script, run in the site's page as is; its answer may hold some of the fields. */
  extractJS: optional(string({ min: 1, max: SIGNIN_EXTRACT_JS_MAX })),
});
export type SigninRequest = Infer<typeof signinRequest>;

/** What a website sign-in collected (cookies, a request header such as LinkedIn's whole Cookie header): only to the bridge. */
export const signinFields = record(loginFieldID, string({ min: 0, max: 8192 }), { max: 32 });

/**
 * One HTTP request of a sign-in that the owner's phone makes in the bridge's place ("chat-login-request.v1", added
 * 2026-11-16, task #16). X's Cloudflare refuses a sign-in's requests from a data-centre address (a cloud inbox), and
 * accepts them from the phone's own network; once signed in, the inbox keeps the session by itself (tested one day on
 * dev). The iPhone app runs the request exactly as given (no redirect followed, no cookie kept, every Set-Cookie as its
 * own pair) and gives the answer back with chat_login_request. Only to the app's own hosts: SIGNIN_REQUEST_HOSTS, which
 * the connector checks before it hands the step over and the app checks again before it asks, so that a phone is never
 * a way out to wherever an inbox names.
 */
export const SIGNIN_REQUEST_METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"] as const;
/** The hosts a chat app's sign-in may ask through the phone: each one and its subdomains. An app not here: none. */
export const SIGNIN_REQUEST_HOSTS: Partial<Record<ChatAppKey, readonly string[]>> = { x: ["x.com", "twitter.com"] };
/**
 * `url` as the phone is to ask it, or null: an https address of one of `app`'s sign-in hosts (no user, password or
 * port of its own), written as this parser reads it (its `href`). What goes on to the phone is this, never the text
 * that came in: two readers of one text may not agree on its host. "https://x.com\@evil.test/" is x.com to this
 * parser (a backslash is a slash to it) and evil.test to iOS's (the text before an @ is a user's name), so the text
 * passed here and the phone asked evil.test (2026-11-16, review of #222). A backslash, a space, or anything that is
 * not printable ASCII is refused outright: an address a bridge builds has none.
 */
export function signinRequestURL(app: ChatAppKey, url: string): string | null {
  if (typeof url !== "string" || /[^\x21-\x7e]/.test(url) || url.includes("\\")) return null;
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    return null;
  }
  if (u.protocol !== "https:" || u.username || u.password || u.port) return null;
  const host = u.hostname.toLowerCase();
  return (SIGNIN_REQUEST_HOSTS[app] ?? []).some((h) => host === h || host.endsWith(`.${h}`)) ? u.href : null;
}
/** Whether `url` is an https address of one of `app`'s sign-in hosts (signinRequestURL): what to ask is that function's answer. */
export function signinRequestAllowed(app: ChatAppKey, url: string): boolean {
  return signinRequestURL(app, url) !== null;
}
/** A header as [name, value]: pairs, since a name may come more than once (Set-Cookie) and their order is the bridge's. */
export const signinHeader = array(string({ min: 0, max: 16_384 }), { min: 2, max: 2 });
export const SIGNIN_REQUEST_MAX_HEADERS = 100;
export const SIGNIN_RESPONSE_MAX_HEADERS = 200;
/** A request's body, base64: a sign-in's are small. */
export const SIGNIN_REQUEST_MAX_BODY_BASE64 = 400_000;
/**
 * One part of an answer's body, base64 (about 450 kB of bytes): a frame holds 1 MB, and a page of X's is more than that
 * once the phone has undone its compression, so a body goes in parts (chat_login_request `more`).
 */
export const SIGNIN_RESPONSE_PART_BASE64 = 600_000;
/** All the parts of one answer's body together, in bytes (what hachi-bridged takes in one answer): past it the sign-in fails. */
export const SIGNIN_RESPONSE_MAX_BYTES = 10 * 1024 * 1024;
const base64Text = (max: number) => string({ min: 0, max, pattern: /^[A-Za-z0-9+/]*={0,2}$/ });
export const signinHTTPRequest = object({
  method: enumOf(SIGNIN_REQUEST_METHODS),
  url: string({ min: 9, max: 4096, pattern: /^https:\/\/[^\s<>"'`]+$/, format: "signin-request-url" }),
  headers: array(signinHeader, { max: SIGNIN_REQUEST_MAX_HEADERS }),
  bodyBase64: optional(base64Text(SIGNIN_REQUEST_MAX_BODY_BASE64)),
});
export type SigninHTTPRequest = Infer<typeof signinHTTPRequest>;

export const chatLoginStep = discriminated("kind", {
  display: object({
    kind: literal("display"),
    stepID: loginStepID,
    show: enumOf(CHAT_LOGIN_SHOW),
    /** The QR code's text or the code. A sign-in secret: shown, never kept. */
    data: optional(string({ min: 1, max: 4096 })),
    /** emoji: the picture, base64 (PNG, JPEG, GIF or WebP), with its type. */
    image: optional(string({ min: 1, max: SIGNIN_STEP_IMAGE_MAX, pattern: /^[A-Za-z0-9+/]+={0,2}$/ })),
    imageType: optional(enumOf(["image/png", "image/jpeg", "image/gif", "image/webp"] as const)),
    instructions: optional(text({ min: 1, max: 1000 })),
  }),
  form: object({
    kind: literal("form"),
    stepID: loginStepID,
    fields: array(chatLoginField, { min: 1, max: MAX_LOGIN_FIELDS }),
    instructions: optional(text({ min: 1, max: 1000 })),
    /** A picture that goes with the form (a captcha to read), base64 (PNG, JPEG, GIF or WebP), with its type. */
    image: optional(string({ min: 1, max: SIGNIN_STEP_IMAGE_MAX, pattern: /^[A-Za-z0-9+/]+={0,2}$/ })),
    imageType: optional(enumOf(["image/png", "image/jpeg", "image/gif", "image/webp"] as const)),
  }),
  /**
   * A website sign-in (Beeper's cookies step): a window on the Mac shows the site; what the site
   * hands over after the sign-in goes from there to Beeper, never to the page. `site`: the host it
   * shows. `window`: open (waiting for the owner there), or not opened (asked not to, or the
   * window's helper is not on this Mac: the sign-in was cancelled).
   */
  browser: object({
    kind: literal("browser"),
    stepID: loginStepID,
    site: string({ min: 1, max: 253, pattern: /^[A-Za-z0-9.-]+$/ }),
    window: enumOf(["open", "not-opened", "missing"] as const),
  }),
  /**
   * A website sign-in the page hands to the iPhone app (chat_login_start appWindow): the app shows `request.url` in a
   * sheet of its own and gives back the fields (chat_login_website), which go from there to the bridge. `site`: the host.
   */
  website: object({
    kind: literal("website"),
    stepID: loginStepID,
    site: string({ min: 1, max: 253, pattern: /^[A-Za-z0-9.-]+$/ }),
    request: signinRequest,
  }),
  /**
   * One request the iPhone app makes for the bridge (chat_login_start appRequests): the app runs `request` and gives
   * the answer back (chat_login_request); the next step may be another. `site`: the host it goes to.
   */
  request: object({
    kind: literal("request"),
    stepID: loginStepID,
    site: string({ min: 1, max: 253, pattern: /^[A-Za-z0-9.-]+$/ }),
    request: signinHTTPRequest,
  }),
});
export type ChatLoginStep = Infer<typeof chatLoginStep>;

/**
 * waiting: Beeper works, or waits for the phone or the Mac's window (a display or browser step);
 * input: a form to fill; done: the account is connected; failed, cancelled, expired: over (start
 * again). `retry`: what was just sent did not work (a wrong code) and the same form asks again.
 */
export const CHAT_LOGIN_STATUSES = ["waiting", "input", "done", "failed", "cancelled", "expired"] as const;
export type ChatLoginStatus = (typeof CHAT_LOGIN_STATUSES)[number];

/**
 * Why it ended, when the page has words for it: window-closed (the sign-in window on the Mac was
 * closed), no-window (that window's helper is not on this Mac), needs-mac (a website sign-in, and
 * the page asked for no window: on a phone), busy (Beeper still has another sign-in open).
 */
export const CHAT_LOGIN_PROBLEMS = ["window-closed", "no-window", "needs-mac", "busy"] as const;

export const chatLoginState = object({
  sessionID: chatLoginSessionID,
  app: connectableChatApp,
  status: enumOf(CHAT_LOGIN_STATUSES),
  step: optional(chatLoginStep),
  retry: optional(literal(true)),
  problem: optional(enumOf(CHAT_LOGIN_PROBLEMS)),
  /** retry or failed: the bridge's own code and words for what went wrong, when it gave them (the page words them for the owner). */
  reason: optional(object({ code: string({ min: 1, max: 100 }), message: string({ min: 1, max: 300 }) })),
  /** done: who the owner is on the app now. */
  account: optional(object({ name: optional(string({ min: 1, max: 200 })) })),
});
export type ChatLoginState = Infer<typeof chatLoginState>;

export const chatLoginFields = record(loginFieldID, loginFieldValue, { max: MAX_LOGIN_FIELDS });

/** How long the page waits between asks while a sign-in runs. */
export const CHAT_LOGIN_POLL_MS = 1500;
/** A sign-in nobody asked about for this long is cancelled on Beeper (the page went away). */
export const CHAT_LOGIN_IDLE_MS = 60_000;
/**
 * The same while the person is likely in another app: a QR code or a code to type on the phone, or a
 * code sent to them. A phone's browser stops asking while it is in the background, so this is longer.
 */
export const CHAT_LOGIN_AWAY_MS = 5 * 60_000;
/** The longest a sign-in may run before it is cancelled as expired. */
export const CHAT_LOGIN_MAX_MS = 10 * 60_000;
