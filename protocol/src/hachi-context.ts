// The Context list (task #223): what Hachi's own agent read in the owner's chat with it (hachi-chat.ts), shown beside
// the chat: the Library's files it opened (vault_get, vault_pull, vault_put of a file) and the chats it read (read_chat).
//
// - Who appears in it: Hachi's own CURRENT agent, only inside one of its running hch_ turns and only while no hand-off of
//   that agent is pending. A hand-off counts while it waits (up to 30 minutes, longer when the agent asks the owner) and,
//   once the agent reports it working, for 30 minutes after its last report: in that time Hachi's chat reads are not
//   listed (nothing says which of the two they were for), so the list can stay empty then. Other agents, the owner's own
//   reads and approved runs never come in. Clear chat and Hachi off empty it. The owner alone reads it (list_hachi_context); a change comes as the live {type:"hachi_context"}.
// - Privacy: the cloud keeps only the reference, the turn and the time (cloud room-context.ts). A chat id is sealed (the
//   owner approved recording which chat was read, for this list alone); a vault id is kept plain, as the Vault keeps it.
//   No name is kept: a file is described as it is now when the list is read (one no longer in the Library is left out),
//   a chat comes as its id alone.
// - The cloud records it for Hachi's current agent in its running turns alone.
import { array, discriminated, integer, isoDateTime, literal, object, string, type Infer } from "./schema.ts";
import { chatID } from "./model.ts";
import { hachiChatRequestID } from "./hachi-chat.ts";
import { fileName } from "./uploads.ts";
import { MAX_VAULT_FILE_BYTES, vaultID } from "./vault.ts";

/** The Context list keeps this many items at most (one per file or chat); the oldest read goes first. */
export const MAX_HACHI_CONTEXT = 500;
/** A file of the Library as it is now (looked up when the list is read; nothing of it is kept with the list): its name, type and size, for the preview. */
export const hachiContextFile = object({ name: fileName, mimeType: string({ min: 1, max: 255 }), size: integer({ min: 0, max: MAX_VAULT_FILE_BYTES }) });
export type HachiContextFile = Infer<typeof hachiContextFile>;
/** One thing Hachi read in the chat: the turn that read it last and when. A Library file comes as it is now. */
export const hachiContextItem = discriminated("type", {
  library: object({ type: literal("library"), id: vaultID, requestId: hachiChatRequestID, at: isoDateTime(), file: hachiContextFile }),
  chat: object({ type: literal("chat"), chatID, requestId: hachiChatRequestID, at: isoDateTime() }),
});
export type HachiContextItem = Infer<typeof hachiContextItem>;
/** list_hachi_context: newest read first. */
export const listHachiContextResult = object({ items: array(hachiContextItem, { max: MAX_HACHI_CONTEXT }) });
export type ListHachiContextResult = Infer<typeof listHachiContextResult>;
