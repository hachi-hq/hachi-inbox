// HAC-109 step 3 (task #322): a workspace's people, as its own people see them, and the Owner's invitation.
//
// A team is a workspace with more than one person: its Owner (the person it was made for) and Members the Owner
// invited. Off for every workspace until the operator turns it on for one (cloud team.ts): until then nothing below is
// offered, and GET API_ROUTES.team says `on: false` with the Owner alone.
//
// The invitation is for an ADDRESS. Task:#542: an address with a Hachi account too (not one already in
// the workspace): that account joins signed in (API_ROUTES.teamJoin) and keeps every space it is in; it is never moved.
// It lasts TEAM_INVITE_HOURS (48: CASA 1.1.2, task #210). The person joins by proving the address is theirs, as every sign-in does (a code by email,
// or Google): that sign-in makes their account as a Member of the workspace, and asks for no invite code. The link in
// the invitation's email opens the sign-in page with what the invitation says (WEB_PAGES.signIn?join=<token>,
// JOIN_PARAM); it is no secret that lets anyone in.
import { accountEmail, accountUserID, joinToken } from "./account.ts";
import { array, boolean, enumOf, id, integer, isoDateTime, nullable, object, optional, refine, string, type Infer } from "./schema.ts";

/** A workspace takes this many people at most, its Owner among them; invitations not yet taken count too. */
export const TEAM_PEOPLE_MAX = 10;
/** How long an invitation can be taken, in hours. Sending it again makes a new link (the old one stops working) for the same hours. */
export const TEAM_INVITE_HOURS = 48;
/** The team's name: at most this many characters. */
export const TEAM_NAME_MAX = 60;

/**
 * What a person is in the workspace. HACHI-USER-OPS #10 added "guest": a Member with an end time who cannot send
 * (cloud roles.ts). Said only to a page that asks with TEAM_GUESTS_HEADER: a page from before parses this strictly and
 * is told a Guest is a "member" (what it shows only; the cloud refuses a Guest's sends whatever the page shows).
 */
export const teamRole = enumOf(["owner", "member", "guest"] as const);
export type TeamRole = Infer<typeof teamRole>;
/** The roles an invitation can make: a Member (the default) or a Guest. */
export const teamInviteRole = enumOf(["member", "guest"] as const);
export type TeamInviteRole = Infer<typeof teamInviteRole>;

/** How long a Guest's access lasts, in days: one of these, GUEST_DAYS_DEFAULT when not said. */
export const GUEST_DAYS = [7, 30, 90] as const;
export type GuestDays = (typeof GUEST_DAYS)[number];
export const GUEST_DAYS_DEFAULT: GuestDays = 30;
export const guestDays = refine(integer({ min: 7, max: 90 }), (v) => ((GUEST_DAYS as readonly number[]).includes(v) ? null : `must be one of ${GUEST_DAYS.join(", ")}`));

/**
 * A page that sends this header ("1") is told of Guests: teamRole "guest", a person's endsAt and an invitation's role and
 * days. Without it (a page from before, which parses teamView strictly) the answer is what it was: a Guest is a
 * "member", and none of those fields is there.
 */
export const TEAM_GUESTS_HEADER = "x-hachi-team-guests";

/** A person of the workspace. joinedAt null: the Owner of a workspace from before teams. */
export const teamPerson = object({
  userID: id(64),
  name: nullable(string({ max: 200 })),
  email: accountEmail,
  role: teamRole,
  joinedAt: nullable(isoDateTime()),
  /**
   * Only with TEAM_GUESTS_HEADER: when a Guest's access ends (in the past: it has ended, and the person is still listed
   * until the Owner extends it or removes them); null for the Owner and a Member.
   */
  endsAt: optional(nullable(isoDateTime())),
  /** Task #365, only with PICTURE_AT_HEADER (web.ts): when they uploaded their picture (ms), null: none. For its address (profilePicturePath). */
  pictureAt: optional(nullable(integer({ min: 0, max: Number.MAX_SAFE_INTEGER }))),
});
export type TeamPerson = Infer<typeof teamPerson>;

/**
 * An invitation not yet taken (one that ended, was taken or was taken back is not listed). by: who sent it, by name.
 * role and days (only with TEAM_GUESTS_HEADER): what the account it makes is, and for a Guest how many days their access
 * lasts from when they join (null for a Member).
 */
export const teamInvite = object({ id: id(64), email: accountEmail, by: nullable(string({ max: 200 })), sentAt: isoDateTime(), endsAt: isoDateTime(), role: optional(teamInviteRole), days: optional(nullable(guestDays)) });
export type TeamInvite = Infer<typeof teamInvite>;

/**
 * GET API_ROUTES.team, for every person of the workspace: whether teams are on for it, its name (null: none given), who
 * is asking and as what, its people (the Owner first) and its open invitations.
 */
export const teamView = object({
  on: boolean(),
  name: nullable(string({ max: TEAM_NAME_MAX })),
  /** endsAt (only with TEAM_GUESTS_HEADER): a Guest's own end; null for the Owner and a Member. */
  me: object({ userID: id(64), role: teamRole, endsAt: optional(nullable(isoDateTime())) }),
  people: array(teamPerson, { max: TEAM_PEOPLE_MAX }),
  invites: array(teamInvite, { max: TEAM_PEOPLE_MAX }),
  max: integer({ min: 1, max: TEAM_PEOPLE_MAX }),
});
export type TeamView = Infer<typeof teamView>;

/**
 * POST API_ROUTES.teamInvite (the Owner): the address to invite. role: what the account it makes is ("member" when not
 * said: a page from before sends the address alone). days: a Guest's days (GUEST_DAYS_DEFAULT when not said); with a
 * Member it is refused. Response: apiResponse(teamView).
 */
export const teamInviteBody = object({ email: accountEmail, role: optional(teamInviteRole), days: optional(guestDays) });
/** POST API_ROUTES.teamExtend (the Owner): a Guest's access ends `days` from now (also before it has ended). Response: apiResponse(teamView). */
export const teamExtendBody = object({ days: guestDays });
/** POST API_ROUTES.teamName (the Owner): the team's name; null or "": none. Response: apiResponse(teamView). */
export const teamNameBody = object({ name: nullable(string({ max: TEAM_NAME_MAX })) });
/** The operator's POST /fleet/admin/users/<userID>/team: teams on or off for the workspace that account owns. by: who. */
export const teamSetBody = object({ team: boolean(), by: optional(string({ min: 1, max: 64, pattern: /^[\p{L}\p{N} ._@-]+$/u })) });

/**
 * GET API_ROUTES.join?t=<the link's token>, with no session: what an invitation says, for the sign-in page.
 * state "open": it can be taken (email: the invited address, by: who invited, team: the team's name or null);
 * "ended": it is past its days, was taken or was taken back, or there is none (nothing else is said).
 */
export const joinView = object({
  state: enumOf(["open", "ended"] as const),
  email: optional(accountEmail),
  by: optional(nullable(string({ max: 200 }))),
  team: optional(nullable(string({ max: TEAM_NAME_MAX }))),
});
export type JoinView = Infer<typeof joinView>;
/** The invitation link's query parameter: WEB_PAGES.signIn?join=<token> (account.ts joinToken). ACCOUNT_AUTH_ROUTES.join takes it as ?t=. */
export const JOIN_PARAM = "join";

/**
 * Task:#542: POST API_ROUTES.teamJoin, a signed-in account takes an invitation to its own address (the
 * link's token: WEB_PAGES.signIn?join=<token>). A sign-in with `join` makes a NEW account a Member; an account that
 * exists signs in as itself, and then its page sends this. The account keeps every space it is in (its own among them).
 */
export const teamJoinBody = object({ token: joinToken });
/** The answer to API_ROUTES.teamJoin: the space joined (its id, for SPACE_HEADER) and the account's role there. */
export const teamJoinResponse = object({ space: accountUserID, role: teamRole });
export type TeamJoinResponse = Infer<typeof teamJoinResponse>;

/**
 * GET ACCOUNT_AUTH_ROUTES.guestEnded, with the session cookie but no live session needed: whether the signed-in person
 * is a Guest whose access has ended (every other request of theirs is refused as signed out), for the sign-in page's
 * words "Your Guest access to <team> has ended. Ask <owner> to extend it." team: the team's name, null: none given.
 * owner: the workspace's Owner by name, null: none given. Anyone else (no session, a Guest still in, a Member): ended false.
 */
export const guestEndedView = object({
  ended: boolean(),
  team: optional(nullable(string({ max: TEAM_NAME_MAX }))),
  owner: optional(nullable(string({ max: 200 }))),
});
export type GuestEndedView = Infer<typeof guestEndedView>;
