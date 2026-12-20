/**
 *:#11 (2026-12-20, Notion "RAM": read_chat's agent experience): read_chat and read_chats as an agent reads
 * them. The same messages in about half the tokens:
 * - chatID and accountID once, at the top of the page, not on every message (they are the chat's own);
 * - no senderAvatarURL (a picture link an agent never opens) and no sortKey (items are in order already: oldest first);
 * - reactions as counts per reaction ({ "👍": 2 }), and ownReaction: the owner's own (react with remove takes it back);
 * - a later page (a cursor was given) leaves out `chat`: the first page said it.
 * The owner's pages read the full answer (the room's own read_chat); only agents get this one.
 */

type Json = Record<string, unknown>;
const isObject = (v: unknown): v is Json => !!v && typeof v === "object" && !Array.isArray(v);

/** One message, compact: see the file's note. */
export function compactMessage(m: unknown): unknown {
  if (!isObject(m)) return m;
  const { chatID: _chat, accountID: _account, senderAvatarURL: _avatar, sortKey: _sort, reactions, ...rest } = m;
  if (!Array.isArray(reactions) || !reactions.length) return rest;
  const counts: Record<string, number> = {};
  let own: string | undefined;
  for (const r of reactions) {
    if (!isObject(r) || typeof r.reactionKey !== "string") continue;
    counts[r.reactionKey] = (counts[r.reactionKey] ?? 0) + 1;
    if (r.isSelf === true) own = r.reactionKey;
  }
  return { ...rest, reactions: counts, ...(own !== undefined ? { ownReaction: own } : {}) };
}

/** One read_chat page, compact. `later`: a page asked for with a cursor (its `chat` is left out, chatID stays). */
export function compactReadChat(page: unknown, later = false): unknown {
  if (!isObject(page) || !Array.isArray(page.items)) return page;
  const { chat, items, ...rest } = page;
  const chatID = isObject(chat) && typeof chat.id === "string" ? chat.id : firstOf(items, "chatID");
  const accountID = isObject(chat) && typeof chat.accountID === "string" ? chat.accountID : firstOf(items, "accountID");
  const head = later ? { ...(chatID ? { chatID } : {}), ...(accountID ? { accountID } : {}) } : { chat };
  return { ...head, items: items.map(compactMessage), ...rest };
}

/** read_chats' answer, compact: each chat that was read, as compactReadChat (its first page). */
export function compactReadChats(result: unknown): unknown {
  if (!isObject(result) || !Array.isArray(result.chats)) return result;
  return {
    ...result,
    chats: result.chats.map((c) => {
      if (!isObject(c) || c.ok !== true) return c;
      const { chatID, ok, ...page } = c;
      return { chatID, ok, ...(compactReadChat(page) as Json) };
    }),
  };
}

function firstOf(items: unknown[], key: string): string | undefined {
  const m = items.find((i) => isObject(i) && typeof i[key] === "string") as Json | undefined;
  return m ? (m[key] as string) : undefined;
}
