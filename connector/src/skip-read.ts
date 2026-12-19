// Task #508 (MCP speed): list_chats and unread_summary `skipReadUpTo` (protocol actions.ts, a cloudParam; "read-up-to.v1", v2):
// the owner's list marks (Mark all read in HACHI on All chats or on one app's list, protocol read-marks.ts). A chat whose
// lastActivity is at or before the later of All chats' upTo and its own network's (any case) is left out of the answer, and
// out of unread_summary's totals: the cloud would only throw it away. Gmail is asked with `after:` in its query (gmail/source.ts),
// so the older threads are never listed; Outlook and the chat apps (Beeper, hachi-bridged) are filtered here, and neither
// Beeper nor hachi-bridged is ever sent the param. A list's cursor scope carries the marks (scope below): a cursor from
// another set of them is refused, never read as this list's.
//
// Known limit: the computer does not know a chat's own read mark, so a chat the owner marked unread in HACHI after the list
// mark, whose lastActivity is older than the list mark, is left out (the cloud may ask for such chats apart).
//
// Task #508 (cloud-1): list_chats `skipReadChats` ("read-up-to.v3"): the owner's own read marks of chats, as the cloud has them
// at this request (a chat id and the time it was read up to; nothing else). A chat with one that reads it now (protocol
// chatMarkSkips: its lastActivity at or before the mark's upTo, none known, or its latest message the owner's own) is left out
// while the page is built, by Gmail's lists and the chat apps' (an Outlook mailbox is not given them: sources.ts), so the page
// comes full of chats unread in HACHI and the cloud need not ask for more to fill it. Read from the request alone and gone with
// it: nothing of them is kept here. Not part of any cursor's scope (every cursor here is a place in the source's own list,
// whatever was left out on the way), so a next page with other marks goes on from the same place.
import { chatMarkSkips, chatMarksByID, listMarkSkips, listMarksByKey, listReadUpTo, type ChatReadUpTo, type ChatSummary, type ListReadMark } from "@j-inbox/protocol";

export type SkipRead = {
  /** The newest upTo by list mark key (protocol listMarksByKey), in ms. */
  lists: ReadonlyMap<string, number>;
  /** The time a chat of this network was read up to by the marks (ms), or null: none over it. */
  upTo(network: string): number | null;
  /** Whether the marks leave this chat out (protocol listMarkSkips). */
  skips(c: { network: string; lastActivity: string | null }): boolean;
  /** The marks as a cursor scope's part: the same for the same marks, whatever their order or repeats. */
  key: string;
};

/** The skip a request's skipReadUpTo says, or null: none (absent or empty, as a request without it). */
export function skipRead(marks: readonly ListReadMark[] | undefined): SkipRead | null {
  if (!marks?.length) return null;
  const lists = listMarksByKey(marks);
  if (!lists.size) return null;
  const key = JSON.stringify([...lists].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)));
  return { lists, upTo: (network) => listReadUpTo(network, lists), skips: (c) => listMarkSkips(c, lists), key };
}

/** A cursor scope's part for it: nothing without one, so a list asked without the param keeps the scope (and cursors) it had. */
export const skipScope = (s: SkipRead | null): string => (s ? `\u0000skip${s.key}` : "");

/** Task #508 (cloud-1): what a request's skipReadChats leaves out, or null: nothing (absent or empty, as a request without it). */
export type SkipChats = {
  /** Whether the chat has a mark at all (by its id alone: before anything else of it is known). */
  marked(chatID: string): boolean;
  /** Whether its mark leaves this chat out (protocol chatMarkSkips). */
  skips(c: Pick<ChatSummary, "id" | "lastActivity" | "preview">): boolean;
};
export function skipChats(marks: readonly ChatReadUpTo[] | undefined): SkipChats | null {
  if (!marks?.length) return null;
  const by = chatMarksByID(marks);
  return by.size ? { marked: (chatID) => by.has(chatID), skips: (c) => chatMarkSkips(c, by) } : null;
}
