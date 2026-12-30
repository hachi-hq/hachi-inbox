// Accounts (task #13): a person signs in with Google or with a code sent by email, to an account of
// their own; Raft is a connection of that account, not how they sign in.
//
// The cloud runs Better Auth under ACCOUNT_AUTH_BASE and answers only ACCOUNT_AUTH_ROUTES there
// (anything else under it is 404). The page calls them with fetch (no Better Auth client), with
// the CSRF header and an Origin of the app's own. Its session cookie is the human one
// (web.ts sessionCookieName(origin, "human"): __Host- on https, HttpOnly, SameSite=Lax, Path=/).
// The sign-in email is kept by the cloud (the account's tables) and never logged; the code is kept
// hashed only, and never logged either.
import { array, boolean, discriminated, enumOf, httpUrl, integer, literal, nullable, object, optional, string, type Infer } from "./schema.ts";
import { m } from "./i18n/account.ts";

export const ACCOUNT_AUTH_BASE = "/api/auth";

export const ACCOUNT_AUTH_ROUTES = {
  /** No body, no session needed. Response: signInMethods, which ways to sign in this cloud offers (the page draws only those). Cacheable for SIGN_IN_METHODS_MAX_AGE_SECONDS. */
  methods: { method: "GET", path: "/api/auth/methods" },
  /** Body: emailCodeRequest. Response: `{success: true}` (also for an address with no account: one is made at sign-in, with an invite code). Sends EMAIL_CODE_LENGTH digits from EMAIL_CODE_FROM. */
  sendCode: { method: "POST", path: "/api/auth/email-otp/send-verification-otp" },
  /** Body: emailCodeSignIn. Response: `{token, user}` and the session cookie. A wrong code: 400 `INVALID_OTP`; after EMAIL_CODE_MAX_ATTEMPTS wrong ones 403 `TOO_MANY_ATTEMPTS` (ask for a new code); an old one 400 `OTP_EXPIRED`. A new account without a usable invite code: NOT_ALLOWED / NOT_FOUND (the emailed code still works). */
  signInWithCode: { method: "POST", path: "/api/auth/sign-in/email-otp" },
  /** Body: googleSignInRequest. Response: `{url, redirect: true}`: the page goes to `url` (Google, scopes `openid email profile` only). */
  google: { method: "POST", path: "/api/auth/sign-in/social" },
  /** Google's way back (a top-level navigation): 302 to `/` signed in, or to WEB_PAGES.signIn with `?error=<code>` (INVITE_SIGN_IN_ERRORS among them). */
  googleCallback: { method: "GET", path: "/api/auth/callback/google" },
  /** HAC-109 step 3: `?t=<an invitation link's token>`, no session needed. Response: apiResponse(joinView) (team.ts): what the invitation says, for the sign-in page. */
  join: { method: "GET", path: "/api/auth/join" },
  /** HACHI-USER-OPS #10: no live session needed (the cookie's, if any). Response: apiResponse(guestEndedView) (team.ts): whether this is a Guest whose access ended, for the sign-in page. */
  guestEnded: { method: "GET", path: "/api/auth/guest-ended" },
  /** A seat's sign-in page (seat.ts): the account this browser's own tabs are signed in to, to go on with. Response: apiResponse(seatAccount). No seat: none. */
  seatAccount: { method: "GET", path: "/api/auth/seat" },
  /** "Continue as <email>": this seat is signed in with that session (the same one, not a new one). Body: seatContinueRequest. Response: as signInWithCode's; NOT_FOUND when the tabs are signed in to another account by now, or to none. */
  seatContinue: { method: "POST", path: "/api/auth/seat" },
  /** Raft Desktop: start a Google sign-in that finishes in the system browser (RAFT_HANDOFF below). Body: raftHandoffStartRequest. Response: raftHandoffStarted. */
  raftHandoffStart: { method: "POST", path: "/api/auth/raft-handoff/start" },
  /** The browser's page (WEB_PAGES.raftSignIn): `?h=<id>`, no session. Response: raftHandoffLook (its code and state only, never the secret). */
  raftHandoffLook: { method: "GET", path: "/api/auth/raft-handoff/look" },
  /** Raft's page, every RAFT_HANDOFF_POLL_SECONDS: body raftHandoffClaimRequest. Response: raftHandoffClaim; "signedIn" comes with the human session cookie. */
  raftHandoffClaim: { method: "POST", path: "/api/auth/raft-handoff/claim" },
  /** Raft's page gives up ("Use email instead", leaving the page): body raftHandoffClaimRequest. Response: `{cancelled: true}`. */
  raftHandoffCancel: { method: "POST", path: "/api/auth/raft-handoff/cancel" },
} as const;

export const EMAIL_CODE_LENGTH = 6;
export const EMAIL_CODE_TTL_SECONDS = 600;
/** Wrong codes allowed for one sent code; then it is dead and a new one must be asked for. */
export const EMAIL_CODE_MAX_ATTEMPTS = 3;
/** The page offers "send again" this long after a code went out. */
export const EMAIL_CODE_RESEND_SECONDS = 30;
/** Who the code comes from (Cloudflare's send_email binding). */
export const EMAIL_CODE_FROM = "noreply@hachi.im";

/** One @, a dot in the domain, no spaces; at most 254 characters. The cloud keeps it in lower case. */
export const accountEmail = string({ min: 3, max: 254, pattern: /^[^\s@]{1,64}@[^\s@]+\.[^\s@]+$/, format: "email" });
/** ACCOUNT_AUTH_ROUTES.seatAccount: the address of the account a seat may go on with; null: none. */
export const seatAccount = object({ email: nullable(accountEmail) });
export type SeatAccount = Infer<typeof seatAccount>;
/** ACCOUNT_AUTH_ROUTES.seatContinue: the address the button said, so a press never signs in to an account that was not shown. */
export const seatContinueRequest = object({ email: accountEmail });
export const emailCodeRequest = object({ email: accountEmail, type: literal("sign-in") });

// ---- invite codes (2026-11-08) ----
// J-Inbox is invite-only for now: making an account needs an invite code, by either way of signing
// in; an account that already exists signs in as ever, a code neither asked for nor used. A code
// makes one account, then it is spent. Only the operator makes them (POST INVITE_ADMIN_PATH,
// HOSTING_ADMIN_TOKEN); the cloud keeps a keyed hash of each, never the code.

/** No 0/O, 1/I/L or U/V: read off a screen or a message and typed without a doubt. */
export const INVITE_CODE_ALPHABET = "23456789ABCDEFGHJKMNPQRSTWXYZ";
export const INVITE_CODE_LENGTH = 10;
/** What a page may send as an invite code: what was typed (the cloud takes it as normalizeInviteCode does). */
export const inviteCodeInput = string({ min: 1, max: 64, format: "invite-code" });

type InviteRandom = (n: number) => Uint8Array;

/** A new invite code, crypto-random, as it is shown: "XXXXX-XXXXX". */
export function generateInviteCode(random: InviteRandom = (n) => crypto.getRandomValues(new Uint8Array(n))): string {
  const n = INVITE_CODE_ALPHABET.length;
  const limit = 256 - (256 % n);
  let out = "";
  while (out.length < INVITE_CODE_LENGTH)
    for (const b of random(32)) {
      if (b >= limit) continue;
      out += INVITE_CODE_ALPHABET[b % n];
      if (out.length === INVITE_CODE_LENGTH) break;
    }
  return `${out.slice(0, 5)}-${out.slice(5)}`;
}

/** The code's own characters ("XXXXXXXXXX"), in any case, with spaces and dashes typed into it gone; null: it cannot be one. */
export function normalizeInviteCode(input: unknown): string | null {
  if (typeof input !== "string" || input.length > 64) return null;
  const c = input.toUpperCase().replace(/[\s-]+/g, "");
  if (c.length !== INVITE_CODE_LENGTH) return null;
  for (const ch of c) if (!INVITE_CODE_ALPHABET.includes(ch)) return null;
  return c;
}

/** A new account without an invite code: what the cloud says (NOT_ALLOWED), and the page with it. */
export const INVITE_REQUIRED_MESSAGE = m.inviteRequired;
/** An invite code that is no code, or was used already (NOT_FOUND): which of the two is never said. */
export const INVITE_INVALID_MESSAGE = m.inviteInvalid;
/** Google's way back to the sign-in page (`?error=<code>`) for a new account: no invite code, one that does not work, too many tried, a team invitation that cannot be taken (join_invalid, HAC-109). */
export const INVITE_SIGN_IN_ERRORS = ["invite_required", "invite_invalid", "invite_rate_limited", "join_invalid"] as const;
export type InviteSignInError = (typeof INVITE_SIGN_IN_ERRORS)[number];
/** Invite codes tried per minute from one address (Cloudflare's connecting IP), either way of signing in; then RATE_LIMITED. */
export const INVITE_CODE_TRIES_PER_MINUTE = 5;

/** The operator's: POST makes codes (inviteCreateBody -> inviteCreated), GET lists them (inviteList). */
export const INVITE_ADMIN_PATH = "/fleet/admin/invites";
export const INVITE_CREATE_MAX = 50;
/**
 * Enterprise invite codes (task #287, 2026-12-01): a code made with `enterpriseDays` makes an account that is
 * enterprise (enterprise.ts) from the moment it is made, for that many days, then ends on its own. One code per person,
 * as every invite code. Only a new account: an account that exists is never changed by a code. 30 for RE/MAX's agents.
 */
export const INVITE_ENTERPRISE_DAYS_MAX = 365;
export const inviteCreateBody = object({ count: integer({ min: 1, max: INVITE_CREATE_MAX }), note: optional(string({ min: 0, max: 200 })), enterpriseDays: optional(integer({ min: 1, max: INVITE_ENTERPRISE_DAYS_MAX })) });
/** An invite as the list shows it: its id, never its code. Times in epoch ms. `enterpriseDays`: null for an ordinary code. */
export const inviteView = object({ id: string({ min: 1, max: 40, pattern: /^inv_[A-Za-z0-9_-]+$/ }), createdAt: integer({ min: 0, max: Number.MAX_SAFE_INTEGER }), note: nullable(string({ min: 0, max: 200 })), used: boolean(), usedAt: nullable(integer({ min: 0, max: Number.MAX_SAFE_INTEGER })), enterpriseDays: nullable(integer({ min: 1, max: INVITE_ENTERPRISE_DAYS_MAX })) });
/** The codes just made, each shown this once. */
export const inviteCreated = object({ items: array(object({ id: inviteView.shape.id, code: string({ min: 11, max: 11 }) }), { min: 1, max: INVITE_CREATE_MAX }) });

/**
 * HAC-109 step 3 (team.ts): the token of a team invitation's link, sent with a sign-in from the page that link opened.
 * A new account made by that sign-in, for the invited address, is a Member of the inviting workspace and needs no invite
 * code. For an account that exists it does nothing.
 */
export const joinToken = string({ min: 32, max: 64, pattern: /^[A-Za-z0-9]+$/ });
/** A team invitation that cannot be taken with this sign-in (NOT_FOUND): it ended, or it is for another address. */
export const JOIN_INVALID_MESSAGE = m.joinInvalid;
/** HAC-109 step 4: the name a person gives as they join a team with an emailed code (Google gives its own): what the team sees beside their words. */
export const JOIN_NAME_MAX = 60;
export const joinName = string({ min: 1, max: JOIN_NAME_MAX });
export const emailCodeSignIn = object({ email: accountEmail, otp: string({ min: EMAIL_CODE_LENGTH, max: EMAIL_CODE_LENGTH, pattern: /^[0-9]+$/ }), inviteCode: optional(inviteCodeInput), join: optional(joinToken), name: optional(joinName) });

/**
 * Task #343 (App Review 5.1.1(v)): POST API_ROUTES.deleteAccount, the signed-in person deleting their own account from
 * Settings. `confirm` says it was meant (the page's confirm step), so nothing deletes an account by a body left empty.
 * A Member's account goes alone (the workspace stays); an Owner's goes with its workspace and everything in it (its
 * cloud inbox and backups, Hachi's agent, its files, its paid plan at Stripe), and only once it has no Members:
 * CONFLICT until then. Response: `{deleted: true}`; the person is signed out (their sessions are gone).
 */
export const deleteAccountBody = object({ confirm: literal("delete") });
export const deleteAccountResponse = object({ deleted: literal(true) });
/** `google`: Continue with Google works here (the cloud has GOOGLE_SIGNIN_CLIENT_ID and _SECRET). A code by email always does. */
export const signInMethods = object({ google: boolean() });
/** How long a browser may keep the methods' answer: Google set up (or taken away) shows on the page within this. */
export const SIGN_IN_METHODS_MAX_AGE_SECONDS = 60;
/** An account's id (Better Auth's, opaque). The browser binds its tab and its cache to it (SESSION_SUB_HEADER, localCacheKey). */
export const accountUserID = string({ min: 1, max: 128, pattern: /^[A-Za-z0-9_-]+$/, format: "user-id" });

// ---- Raft Desktop's Google sign-in, by the system browser (a "handoff") ----
// Raft Desktop shows Hachi in an Electron webview that cannot sign in with Google itself: Raft hands accounts.google.com
// to the system browser (so Better Auth's state cookie is in the webview's jar, not the browser's), and Google refuses
// Electron's own browser. So Raft's page makes a handoff (raftHandoffStart) and opens WEB_PAGES.raftSignIn?h=<id> in the
// system browser; that browser signs in with Google as ever, and the cloud marks the handoff complete for the session it
// just made there. Raft's page, which alone holds the handoff's secret, claims it (raftHandoffClaim) once and gets a
// new session of its own. The id travels in an address and alone gets nothing; the RAFT_HANDOFF_CODE_LENGTH digits are
// shown on both screens only so that a person sees they match (a link forwarded by someone else would not).

export const RAFT_HANDOFF_TTL_SECONDS = 600;
/** How often Raft's page asks whether the browser is done. */
export const RAFT_HANDOFF_POLL_SECONDS = 2;
/** Raft's page offers "Open it again" this long after it opened the browser (it may not have opened). */
export const RAFT_HANDOFF_AGAIN_SECONDS = 10;
export const RAFT_HANDOFF_CODE_LENGTH = 4;
/** Handoffs started per minute from one address (Cloudflare's connecting IP); then RATE_LIMITED. In the spirit of INVITE_CODE_TRIES_PER_MINUTE. */
export const RAFT_HANDOFF_STARTS_PER_MINUTE = 5;
/** The browser page's query parameter for the handoff's id. */
export const RAFT_HANDOFF_PARAM = "h";
/**
 * Google's way back to WEB_PAGES.raftSignIn as `&error=` when this browser signed in but the handoff could not be
 * completed for it (another browser on the link was first, or it ended): the page says the link no longer works, never
 * "You're signed in" for a sign-in Raft does not get.
 */
export const RAFT_HANDOFF_LINK_GONE = "link_gone";
export const raftHandoffID = string({ min: 27, max: 27, pattern: /^rh_[A-Za-z0-9_-]{24}$/ });
export const raftHandoffSecret = string({ min: 43, max: 43, pattern: /^[A-Za-z0-9_-]{43}$/ });
export const raftHandoffCode = string({ min: RAFT_HANDOFF_CODE_LENGTH, max: RAFT_HANDOFF_CODE_LENGTH, pattern: /^[0-9]{4}$/ });
/** What Raft's form had for a new account: an invite code as typed, or a team invitation's token (then no invite code). */
export const raftHandoffStartRequest = object({ inviteCode: optional(inviteCodeInput), join: optional(joinToken) });
/** `url`: the browser page to open; `expiresIn` seconds; `interval`: seconds between claims. The secret stays in Raft's page alone. */
export const raftHandoffStarted = object({ id: raftHandoffID, secret: raftHandoffSecret, code: raftHandoffCode, url: httpUrl(), expiresIn: integer({ min: 1, max: 3600 }), interval: integer({ min: 1, max: 60 }) });
export const RAFT_HANDOFF_STATES = ["pending", "complete", "cancelled", "expired"] as const;
export const raftHandoffLook = object({ code: raftHandoffCode, state: enumOf(RAFT_HANDOFF_STATES) });
export const raftHandoffClaimRequest = object({ id: raftHandoffID, secret: raftHandoffSecret });
/** `error` on cancelled: Google's or the account hook's code (access_denied, invite_required, ...; "abandoned": Raft's page gave up). */
export const raftHandoffClaim = discriminated("state", {
  pending: object({ state: literal("pending") }),
  cancelled: object({ state: literal("cancelled"), error: string({ min: 1, max: 64, pattern: /^[a-z_]+$/ }) }),
  expired: object({ state: literal("expired") }),
  signedIn: object({ state: literal("signedIn"), user: object({ id: accountUserID, name: nullable(string({ min: 0, max: 200 })), email: accountEmail }) }),
});
/** `handoff`: Continue with Google on WEB_PAGES.raftSignIn, for that handoff (what goes with it as an invite code is the handoff's, not this body's). */
export const googleSignInRequest = object({ provider: literal("google"), inviteCode: optional(inviteCodeInput), join: optional(joinToken), handoff: optional(raftHandoffID) });

// ---- Raft as a connection ----
// GET RAFT_CONNECT_PATH (a top-level navigation, signed in) goes to Raft's sign-in and comes back
// to Settings > Connections: `?raft=connected`, or `?raft_error=<RaftConnectError>`. One Raft
// server <-> one account. POST API_ROUTES.raftDisconnect ends it: agents lose the inbox at once, the
// inbox itself is untouched. Raft's token for the agent directory lives 1 h: after that the page
// asks to connect again (the same server is fine), never to sign in again. Connecting the same
// server while connected (Settings' Reconnect) refreshes the token and keeps the owner's agent list
// and settings; after a disconnect, connecting that same server again brings the list and the
// agent-access switch back, and another server starts with none (access on).

export const RAFT_CONNECT_ERRORS = [
  /** Only a Raft server's owner or admin can connect it. */
  "role",
  /** That Raft server is connected to another account. */
  "taken",
  /** This account is connected to another Raft server: disconnect it first. */
  "linked",
  /** The Raft sign-in did not match this browser's session (expired, another account, replayed). */
  "state",
  /** Raft did not give a usable answer. */
  "raft",
  /** Task #561: only the workspace's Owner connects Raft (own.outside): a Member or a Guest started it. */
  "owner",
] as const;
export type RaftConnectError = (typeof RAFT_CONNECT_ERRORS)[number];

/** What the cloud answers (NOT_ALLOWED) for anything agents need while the account has no Raft connection. */
export const RAFT_NOT_CONNECTED_MESSAGE = m.raftNotConnected;

// ---- per-account flags ----

export const userFlags = object({
  /** Always false: installing on a Mac is gone (pairing as a Mac answers NOT_ALLOWED with MAC_CONNECTOR_OFF_MESSAGE). Kept for the iPhone app's older builds, which read it. */
  macConnector: boolean(),
});
export const MAC_CONNECTOR_OFF_MESSAGE = m.macConnectorOff;
/**
 * Task #293 (2026-12-01): what /api/hosted/start answers (NOT_ALLOWED) to a Free account that has no cloud inbox, or
 * whose cloud inbox's end came: Free runs its inbox itself (a self-hosted inbox); the cloud inbox comes with a plan.
 */
export const HOSTED_FREE_MESSAGE = m.hostedFree;

export type EmailCodeRequest = Infer<typeof emailCodeRequest>;
export type EmailCodeSignIn = Infer<typeof emailCodeSignIn>;
export type SignInMethods = Infer<typeof signInMethods>;
export type UserFlags = Infer<typeof userFlags>;
export type InviteCreateBody = Infer<typeof inviteCreateBody>;
export type InviteView = Infer<typeof inviteView>;
export type RaftHandoffStarted = Infer<typeof raftHandoffStarted>;
export type RaftHandoffLook = Infer<typeof raftHandoffLook>;
export type RaftHandoffClaim = Infer<typeof raftHandoffClaim>;
