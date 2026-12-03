// The Context list (task #223): what Hachi's own agent read in the owner's chat with it (hachi-chat.ts), shown beside
// the chat: the Library cards and files it opened (vault_get, vault_pull, vault_put of a card that exists) and the chats
// it read (read_chat).
//
// - Who appears in it: Hachi's own CURRENT agent, only inside one of its running hch_ turns and only while no hand-off of
//   that agent is pending. A hand-off counts while it waits (up to 30 minutes, longer when the agent asks the owner) and,
//   once the agent reports it working, for 30 minutes after its last report: in that time Hachi's chat reads are not
//   listed (nothing says which of the two they were for), so the list can stay empty then. Other agents, the owner's own
//   reads and approved runs never come in. Clear chat and Hachi off empty it. The owner alone reads it (list_hachi_context); a change comes as the live {type:"hachi_context"}.
// - Privacy: the cloud keeps only the reference, the turn and the time (cloud room-context.ts). A chat id is sealed (the
//   owner approved recording which chat was read, for this list alone); a vault id is kept plain, as the Vault keeps it.
//   No title is kept: a card is described as it is now when the list is read, a chat comes as its id alone.
// - The cloud's switch (CONTEXT_ON): on in production (2026-11-27), dev and the tests; preview leaves it unset.
//   Off, nothing is recorded and the action answers as one that does not exist.
import { array, discriminated, enumOf, integer, isoDateTime, literal, nullable, object, optional, string, text, type Infer } from "./schema.ts";
import { chatID } from "./model.ts";
import { hachiChatRequestID } from "./hachi-chat.ts";
import { fileName } from "./uploads.ts";
import { MAX_VAULT_FILE_BYTES, MAX_VAULT_LABEL, VAULT_ICONS, vaultID, vaultName } from "./vault.ts";

/** The Context list keeps this many items at most (one per card, file or chat); the oldest read goes first. */
export const MAX_HACHI_CONTEXT = 500;
/** A card or a file of the Library as it is now (looked up when the list is read; nothing of it is kept with the list). */
export const hachiContextCard = object({
  kind: vaultName,
  title: text({ min: 1, max: 200 }),
  /** The kind's definition's label (the table's name), when it has one. */
  label: optional(text({ min: 1, max: MAX_VAULT_LABEL })),
  icon: optional(enumOf(VAULT_ICONS)),
  /** A file's card (kind "file"): its name, type and size, for the preview. */
  file: optional(object({ name: fileName, mimeType: string({ min: 1, max: 255 }), size: integer({ min: 0, max: MAX_VAULT_FILE_BYTES }) })),
});
export type HachiContextCard = Infer<typeof hachiContextCard>;
/** One thing Hachi read in the chat: the turn that read it last and when. `card: null`: no longer in the Library. */
export const hachiContextItem = discriminated("type", {
  library: object({ type: literal("library"), id: vaultID, requestId: hachiChatRequestID, at: isoDateTime(), card: nullable(hachiContextCard) }),
  chat: object({ type: literal("chat"), chatID, requestId: hachiChatRequestID, at: isoDateTime() }),
});
export type HachiContextItem = Infer<typeof hachiContextItem>;
/** list_hachi_context: newest read first. */
export const listHachiContextResult = object({ items: array(hachiContextItem, { max: MAX_HACHI_CONTEXT }) });
export type ListHachiContextResult = Infer<typeof listHachiContextResult>;
