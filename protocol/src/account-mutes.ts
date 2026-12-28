// Muting an account (task #627, 2026-12-27): a person of the workspace mutes one connected account
// (a mailbox, or one chat app's account) for themselves, in Settings > Email or Settings > Chats. It is about what comes
// while it is muted: a chat of that account with something new is not in their Needs you, nor in its count, and no draft
// alert of it goes to their phone. All chats and the app's own list show it as before, unread. Nobody else's page changes,
// nor does the app itself, nor what the agents do.
//
// What waited in Needs you when they muted it stays there until they read it: a chat with nothing new since then
// (lastActivity at or before `since`), and one that was there then (`waiting`, up to what it had) and was not read since,
// whatever came after.
//
// Unmuting works from then on: what came while it was muted does not come back by itself, so the cloud keeps each time it
// was muted (a period, `since` to `until`), not only whether it is. A chat whose latest falls in one of them is kept out,
// unless it waited then and still does; with something newer than the period it is in Needs you as any other.
//
// Kept in the cloud per person, the same on all their devices (get_muted_accounts / set_account_muted, actions.ts).
import { array, isoDateTime, object, optional, type Infer } from "./schema.ts";
import { MAX_ACCOUNTS } from "./limits.ts";
import { accountID, chatID } from "./model.ts";

/** The chats already in Needs you that a mute keeps at most, the newest first. Of older ones, each still shows until something new comes. */
export const MAX_MUTE_WAITING = 500;
/** The chats an agent's work moved back to the inbox during one mute that are kept at most, the last ones. */
export const MAX_MUTE_MOVED = 100;
/** The periods the cloud keeps for one person and account at most; past that the oldest that ended goes. */
export const MAX_MUTE_PERIODS = 20;

/** A chat in Needs you when its account was muted: `upTo` is its lastActivity then. A read mark up to there ends its stay. */
export const muteWaiting = object({ chatID, upTo: isoDateTime() });
export type MuteWaiting = Infer<typeof muteWaiting>;
export const muteWaitingList = array(muteWaiting, { max: MAX_MUTE_WAITING });

/**
 * One time a person muted an account: from when until when (the cloud's clock; what came after `since`, up to `until` with
 * it), and the chats that waited then. No `until`: it is muted now. `moved`: the chats that were archived or snoozed and that an
 * agent's draft brought back to the inbox meanwhile: unread from before, they are not in Needs you for that.
 */
export const accountMute = object({ accountID, since: isoDateTime(), until: optional(isoDateTime()), waiting: muteWaitingList, moved: optional(array(chatID, { max: MAX_MUTE_MOVED })) });
export type AccountMute = Infer<typeof accountMute>;
/** All of a person's, by `since`: several of one account, at most one of them with no `until`. */
export const accountMutes = array(accountMute, { max: MAX_ACCOUNTS * MAX_MUTE_PERIODS });
