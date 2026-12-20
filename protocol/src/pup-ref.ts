// A pup's id, name and avatar (HAC-102, task #238), and a pup as other views name it (task #277).
//
// Task #277 (a Pup can do what Hachi Main can): a draft, an ask's answer, the chat's last agent and a routine may be a
// pup's, not Hachi Main's. They name it with `pupRef` ({id, name, avatar?}, the same shapes as hachiPupView's pup, name
// and avatar). This module imports nothing of the protocol's but schema.ts, limits.ts and shapes.ts, so drafts.ts, stories.ts,
// asks.ts and mcp-agents.ts can use it without an import cycle through hachi-chat.ts (which re-exports all of it unchanged).

import { object, optional, refine, string, text, type Infer } from "./schema.ts";
import { PUP_NAME_MAX } from "./limits.ts";
import { PUP_ID_PATTERN, PUP_ID_RESERVED } from "./shapes.ts";

/** A pup's id: a slug, as a file name too (/data/agents/<pup>). "hachi" and "main" are refused: Main has one spelling, none. Both: shapes.ts. */
export { PUP_ID_PATTERN, PUP_ID_RESERVED } from "./shapes.ts";
/** A pup's name, at most: limits.ts. */
export { PUP_NAME_MAX } from "./limits.ts";
/**
 * An avatar (task #238, 2026-11-29): the logo dog with a hat and a thing it holds, kept as two words, `<hat>+<prop>`,
 * either one empty ("cap+pencil", "beret+", "+coffee", "+": the dog as it is). The page draws it; the cloud keeps the two
 * words as they are (a word a page does not know is drawn as none).:#27: the words a page knows are
 * HACHI_HATS and HACHI_PROPS here (the web's picker reads them), so the cloud checks a look Hachi drafts (draft_pup) against
 * them; create_pup and update_pup still keep any well-formed word (a newer page's hat).
 */
/** The hats and the props, in the order the picker offers them (the mock's selector's: web lib/hachi-avatar.ts). */
export const HACHI_HATS = ["cap", "hardhat", "beret", "deerstalker", "tophat", "gradcap", "beanie", "cowboy", "chef", "crown", "safari", "headphones"] as const;
export const HACHI_PROPS = ["pencil", "pen", "magnifier", "clipboard", "wrench", "key", "phone", "coffee", "book", "calculator", "envelope", "brush", "megaphone", "laptop", "calendar", "moneybag"] as const;
/** A look of known words only: each side empty or one of HACHI_HATS / HACHI_PROPS (a well-formed code, "+" included). */
export function isKnownAvatar(code: string): boolean {
  if (!AVATAR_CODE_PATTERN.test(code)) return false;
  const [hat, prop] = code.split("+") as [string, string];
  return (hat === "" || (HACHI_HATS as readonly string[]).includes(hat)) && (prop === "" || (HACHI_PROPS as readonly string[]).includes(prop));
}
export const AVATAR_WORD_MAX = 24;
export const AVATAR_CODE_MAX = AVATAR_WORD_MAX * 2 + 1;
export const AVATAR_CODE_PATTERN = /^[a-z0-9-]{0,24}\+[a-z0-9-]{0,24}$/;

export const isPupID = (v: unknown): v is string => typeof v === "string" && PUP_ID_PATTERN.test(v) && !PUP_ID_RESERVED.includes(v);
export const pupID = refine(string({ min: 1, max: 32, pattern: PUP_ID_PATTERN, format: "pup-id" }), (v) => (PUP_ID_RESERVED.includes(v) ? "reserved pup id" : null));
/**
 * HAC-207: whose a session of Hachi's is: a pup's id, or "main" for a session of Hachi's own (an Enterprise hand-off's on
 * the company's machine, one per incoming chat, all in the Owner's Main's one conversation). Only where a chat is named
 * (hachiChatAt, a session's story chat, list_hachi_sessions); never a pup's id (pupRef, pup_op).
 */
export const HACHI_OWN_SESSIONS = "main";
export const isSessionOwnerID = (v: unknown): v is string => v === HACHI_OWN_SESSIONS || isPupID(v);
export const sessionOwnerID = refine(string({ min: 1, max: 32, pattern: PUP_ID_PATTERN, format: "pup-id" }), (v) => (v !== HACHI_OWN_SESSIONS && PUP_ID_RESERVED.includes(v) ? "reserved pup id" : null));
export const pupName = text({ min: 1, max: PUP_NAME_MAX });
export const avatarCode = string({ min: 1, max: AVATAR_CODE_MAX, pattern: AVATAR_CODE_PATTERN, format: "avatar-code" });

/**
 * Task #277: a pup of Hachi's as a draft (draftMeta.pup), an ask's answer (agentAnswer.pup), the chat's last agent
 * (chatLastAgent.pup) or a routine (hachiRoutine.pup) names it: its id, its name now and its avatar when it has one. Always
 * optional where it appears: absent is Hachi Main's (or any other agent's), and a pup deleted since is left out (the page
 * falls back to the agent's name).
 */
export const pupRef = object({ id: pupID, name: pupName, avatar: optional(avatarCode) });
export type PupRef = Infer<typeof pupRef>;
