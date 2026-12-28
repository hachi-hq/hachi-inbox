// A person's half-written message, on all their devices (task #602). The device's own copy stays the first one; the cloud
// keeps the newest words of each chat, sealed, for that person alone, for CHAT_DRAFT_KEEP_MS at most.
//
// Owner's side only: set_chat_draft / list_chat_drafts (actions.ts) and the /live message `chatDrafts` (web.ts). Agents never
// see them. Text only, chats only (an email's draft is its mailbox's).
import { MAX_CHAT_DRAFTS, MAX_MESSAGE_TEXT_LENGTH } from "./limits.ts";
import { chatID } from "./model.ts";
import { array, boolean, integer, isoDateTime, object, text, type Infer } from "./schema.ts";

/** A draft's revision: a later one of the same chat is higher, also after the draft was cleared. */
const rev = integer({ min: 1, max: Number.MAX_SAFE_INTEGER });
const words = text({ max: MAX_MESSAGE_TEXT_LENGTH });

/** `text` "": there is none now (sent, or taken out). */
export const chatDraft = object({ chatID, text: words, rev, at: isoDateTime() });
export type ChatDraft = Infer<typeof chatDraft>;

/** `base`: the revision these words were written over, the last one the page saw of this chat; 0: none. */
export const setChatDraftParams = object({ chatID, text: words, base: integer({ min: 0, max: Number.MAX_SAFE_INTEGER }) });
/** `saved` false: another device wrote since `base`, nothing was changed, and `draft` is what that device wrote. */
export const setChatDraftResult = object({ saved: boolean(), draft: chatDraft });

/** The /live message's fields: the chats whose draft just changed. */
export const chatDraftsLiveFields = { items: array(chatDraft, { min: 1, max: MAX_CHAT_DRAFTS }) };
