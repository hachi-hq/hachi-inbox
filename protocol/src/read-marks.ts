// Read marks (HAC-65, added 2026-11-15): HACHI keeps the owner's own read state for email and chats.
// The owner's page no longer tells the network (no Gmail UNREAD label change, no chat read receipt);
// it sets a mark in the cloud instead. The cloud keeps the chat id sealed and the times, never text.
//
// Owner only: set_read_marks / list_read_marks (actions.ts) and the /live message `readMarks` (web.ts).
//
// A chat is unread in HACHI when its mark says read=false; read when read=true and its lastActivity
// is at or before upTo; otherwise (no mark, or something newer came) as the network says.
//
// List marks (task #289, added 2026-12-01): Mark all read on All chats or on one app's list is one mark for
// the whole list, read up to a time, however many chats it has (the page knows only some of them, and a
// mark per chat would run into MAX_READ_MARKS). Every chat of that list is read up to upTo, as if it had a
// read mark of its own up to then (listMarkOver). The cloud keeps them beside the chats' marks; a page or
// an app gets them only when it asks (set_read_marks {lists}, list_read_marks {lists: true}, /live
// readLists), so one from before never sees them.
//
// How far a chat marked unread had been read before that (task #637, added 2026-12-28): the cloud keeps it with
// the mark (the upTo of the read mark that one of unread took the place of), so a page that was closed meanwhile counts only
// what came since, as one that was open does. Given only to a caller that asks (list_read_marks {readTo: true}).
import { array, boolean, isoDateTime, nullable, object, type Infer } from "./schema.ts";
import { chatID, networkName } from "./model.ts";

/** Marks the cloud keeps per owner at most (the newest by when they were set); list_read_marks returns at most this. */
export const MAX_READ_MARKS = 5000;
/** Marks one set_read_marks call takes at most (Mark all read sends them in chunks of this). */
export const MAX_READ_MARKS_PER_SET = 500;

/** One chat's read mark: read=true up to `upTo` (the chat's lastActivity when marked), or read=false (marked unread). */
export const readMark = object({ chatID, read: boolean(), upTo: isoDateTime() });
export type ReadMark = Infer<typeof readMark>;

/** The /live message's fields: the marks just set (to the owner's other pages). */
export const readMarksLiveFields = { items: array(readMark, { max: MAX_READ_MARKS_PER_SET }) };

/**
 * Task #508 (cloud-1; list_chats `skipReadChats`, which the cloud fills from the owner's own marks of chats): the read marks
 * of chats one list_chats request carries at most, the ones read up to the latest time first (an unread list is newest first,
 * and a mark reads a chat only up to its upTo: the marks left behind are over older chats, which the cloud leaves out itself
 * as before)...
 */
export const MAX_SKIP_READ_CHATS = 500;
/**
 * ...and their JSON's size at most, in UTF-8 bytes (a fifth of MAX_FRAME_BYTES: the request is one frame, and a chat id may be
 * MAX_ID_LENGTH long, more once escaped). The cloud sends the marks that fit, the latest first.
 */
export const MAX_SKIP_READ_CHATS_BYTES = 200_000;
/**
 * One chat the owner read in HACHI up to `upTo`: what list_chats `skipReadChats` carries (its own mark, read: true), and
 * list_read_marks {readTo: true} answers for a chat marked unread since. Never a title or text.
 */
export const chatReadUpTo = object({ chatID, upTo: isoDateTime() });
export type ChatReadUpTo = Infer<typeof chatReadUpTo>;

/**
 * Whether a mark of read up to `upTo` (ms) reads a chat now: nothing came since (its lastActivity is at or before upTo, or
 * none is known), or what came since is the owner's own message (its preview is theirs: a reply does not end the mark, as on
 * the owner's page). THE rule, read the same in the cloud (room-read-marks.ts readInHachi) and on the computer (chatMarkSkips).
 */
export function readUpToReads(upTo: number, c: { lastActivity?: string | null; preview?: { isSender?: boolean } | null }): boolean {
  const last = c.lastActivity === null || c.lastActivity === undefined ? null : Date.parse(c.lastActivity);
  return last === null || !Number.isFinite(last) || upTo >= last || c.preview?.isSender === true;
}

/** Task #508: `skipReadChats` by chat id, each the time it was read up to in ms (a chat given twice: the later). */
export function chatMarksByID(items: Iterable<ChatReadUpTo>): Map<string, number> {
  const out = new Map<string, number>();
  for (const m of items) {
    const t = Date.parse(m.upTo);
    if (Number.isFinite(t) && t > (out.get(m.chatID) ?? -Infinity)) out.set(m.chatID, t);
  }
  return out;
}

/**
 * Task #508 (list_chats `skipReadChats`): whether the owner's own mark of this chat leaves it out of the computer's answer: it
 * has one, and that mark reads it now (readUpToReads). A chat with no mark given is never left out by this.
 */
export function chatMarkSkips(c: { id: string; lastActivity: string | null; preview?: { isSender?: boolean } | null }, marks: ReadonlyMap<string, number>): boolean {
  const upTo = marks.get(c.id);
  return upTo !== undefined && readUpToReads(upTo, c);
}

// --- list marks (task #289) ---

/** List marks the cloud keeps per owner at most: All chats' and one per app (the newest by when they were set). */
export const MAX_LIST_READ_MARKS = 100;

/**
 * A whole list read up to `upTo` (Mark all read there): `network` null is All chats, which is every chat
 * (whatever its inbox: an archived or low-priority one too); a network's name (as on chats, any case) is
 * that app's list, which has its archived chats too. `upTo` is the newest activity of the list's chats the
 * page has (what the owner saw, not the page's clock); the cloud keeps it no later than its own now.
 */
export const listReadMark = object({ network: nullable(networkName), upTo: isoDateTime() });
export type ListReadMark = Infer<typeof listReadMark>;

/** The /live message's fields: the list marks just set (to the owner's pages that read them). */
export const readListsLiveFields = { items: array(listReadMark, { max: MAX_LIST_READ_MARKS }) };

/** A list mark's key: "" for All chats, else the network's name in lower case (the lists match it so). */
export const listMarkKey = (network: string | null): string => (network === null ? "" : network.toLowerCase());

/** List marks by key (listMarkKey), each the time its list was read up to in ms: what listReadUpTo reads. */
export function listMarksByKey(items: Iterable<ListReadMark>): Map<string, number> {
  const out = new Map<string, number>();
  for (const m of items) {
    const k = listMarkKey(m.network);
    const t = Date.parse(m.upTo);
    if (Number.isFinite(t) && t > (out.get(k) ?? -Infinity)) out.set(k, t);
  }
  return out;
}

/** The newest time a chat of this network was read up to by a list mark (All chats' or its app's), in ms; null: none. */
export function listReadUpTo(network: string, lists: ReadonlyMap<string, number>): number | null {
  if (!lists.size) return null;
  const all = lists.get("");
  const own = lists.get(network.toLowerCase());
  return all === undefined ? (own ?? null) : own === undefined ? all : Math.max(all, own);
}

/**
 * Task #508 (list_chats and unread_summary `skipReadUpTo`, which the cloud fills from these marks): whether the list marks leave
 * a chat out of the computer's answer: its lastActivity is at or before the newest of them over it (listReadUpTo: All chats'
 * or its network's, any case), or no lastActivity is known (read, as the cloud reads such a chat). Its own mark is not
 * known there: a chat marked unread since whose lastActivity is older is left out all the same.
 */
export function listMarkSkips(c: { network: string; lastActivity: string | null }, lists: ReadonlyMap<string, number>): boolean {
  const upTo = listReadUpTo(c.network, lists);
  if (upTo === null) return false;
  const last = c.lastActivity === null ? Number.NaN : Date.parse(c.lastActivity);
  return !Number.isFinite(last) || last <= upTo;
}

/**
 * The mark that stands for a chat with a list mark over it (read up to `upTo`, ms; null: none): a read mark up to then,
 * unless its own mark says more. Its own read=false set after the list mark (a later upTo: a mark of unread is up to when it
 * was set) keeps it unread; its own read=true up to a later time stands. Read the same way on the page and in the cloud.
 */
export function listMarkOver(m: ReadMark | undefined, chatID: string, upTo: number | null): ReadMark | undefined {
  if (upTo === null) return m;
  if (m && Date.parse(m.upTo) > upTo) return m;
  if (m && m.read && Date.parse(m.upTo) === upTo) return m;
  return { chatID, read: true, upTo: new Date(upTo).toISOString() };
}
