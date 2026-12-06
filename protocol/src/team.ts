// HAC-109 step 3 (task #322): a workspace's people, as its own people see them, and the Owner's invitation.
//
// A team is a workspace with more than one person: its Owner (the person it was made for) and Members the Owner
// invited. Off for every workspace until the operator turns it on for one (cloud team.ts): until then nothing below is
// offered, and GET API_ROUTES.team says `on: false` with the Owner alone.
//
// The invitation is for an ADDRESS that has no Hachi account (an account that exists is never moved into a workspace).
// It lasts TEAM_INVITE_HOURS (48: CASA 1.1.2, task #210). The person joins by proving the address is theirs, as every sign-in does (a code by email,
// or Google): that sign-in makes their account as a Member of the workspace, and asks for no invite code. The link in
// the invitation's email opens the sign-in page with what the invitation says (WEB_PAGES.signIn?join=<token>,
// JOIN_PARAM); it is no secret that lets anyone in.
import { accountEmail } from "./account.ts";
import { array, boolean, enumOf, id, integer, isoDateTime, nullable, object, optional, string, type Infer } from "./schema.ts";

/** A workspace takes this many people at most, its Owner among them; invitations not yet taken count too. */
export const TEAM_PEOPLE_MAX = 10;
/** How long an invitation can be taken, in hours. Sending it again makes a new link (the old one stops working) for the same hours. */
export const TEAM_INVITE_HOURS = 48;
/** The team's name: at most this many characters. */
export const TEAM_NAME_MAX = 60;

export const teamRole = enumOf(["owner", "member"] as const);
export type TeamRole = Infer<typeof teamRole>;

/** A person of the workspace. joinedAt null: the Owner of a workspace from before teams. */
export const teamPerson = object({
  userID: id(64),
  name: nullable(string({ max: 200 })),
  email: accountEmail,
  role: teamRole,
  joinedAt: nullable(isoDateTime()),
  /** Task #365, only with PICTURE_AT_HEADER (web.ts): when they uploaded their picture (ms), null: none. For its address (profilePicturePath). */
  pictureAt: optional(nullable(integer({ min: 0, max: Number.MAX_SAFE_INTEGER }))),
});
export type TeamPerson = Infer<typeof teamPerson>;

/** An invitation not yet taken (one that ended, was taken or was taken back is not listed). by: who sent it, by name. */
export const teamInvite = object({ id: id(64), email: accountEmail, by: nullable(string({ max: 200 })), sentAt: isoDateTime(), endsAt: isoDateTime() });
export type TeamInvite = Infer<typeof teamInvite>;

/**
 * GET API_ROUTES.team, for every person of the workspace: whether teams are on for it, its name (null: none given), who
 * is asking and as what, its people (the Owner first) and its open invitations.
 */
export const teamView = object({
  on: boolean(),
  name: nullable(string({ max: TEAM_NAME_MAX })),
  me: object({ userID: id(64), role: teamRole }),
  people: array(teamPerson, { max: TEAM_PEOPLE_MAX }),
  invites: array(teamInvite, { max: TEAM_PEOPLE_MAX }),
  max: integer({ min: 1, max: TEAM_PEOPLE_MAX }),
});
export type TeamView = Infer<typeof teamView>;

/** POST API_ROUTES.teamInvite (the Owner): the address to invite. Response: apiResponse(teamView). */
export const teamInviteBody = object({ email: accountEmail });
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
