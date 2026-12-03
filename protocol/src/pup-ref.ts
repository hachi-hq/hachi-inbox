// A pup's id, name and avatar (HAC-102, task #238), and a pup as other views name it (task #277).
//
// Task #277 (a Pup can do what Hachi Main can): a draft, an ask's answer, the chat's last agent and a routine may be a
// pup's, not Hachi Main's. They name it with `pupRef` ({id, name, avatar?}, the same shapes as hachiPupView's pup, name
// and avatar). This module imports nothing of the protocol's but schema.ts, so drafts.ts, stories.ts, asks.ts and
// mcp-agents.ts can use it without an import cycle through hachi-chat.ts (which re-exports all of it unchanged).

import { object, optional, refine, string, text, type Infer } from "./schema.ts";

/** A pup's id: a slug, as a file name too (/data/agents/<pup>). "hachi" and "main" are refused: Main has one spelling, none. */
export const PUP_ID_PATTERN = /^[a-z][a-z0-9-]{0,31}$/;
export const PUP_ID_RESERVED: readonly string[] = ["hachi", "main"];
export const PUP_NAME_MAX = 60;
/**
 * An avatar (task #238, 2026-11-29): the logo dog with a hat and a thing it holds, kept as two words, `<hat>+<prop>`,
 * either one empty ("cap+pencil", "beret+", "+coffee", "+": the dog as it is). The page draws it; the cloud keeps the two
 * words and knows no list of them (a word a page does not know is drawn as none), so a new hat needs no change here.
 */
export const AVATAR_WORD_MAX = 24;
export const AVATAR_CODE_MAX = AVATAR_WORD_MAX * 2 + 1;
export const AVATAR_CODE_PATTERN = /^[a-z0-9-]{0,24}\+[a-z0-9-]{0,24}$/;

export const isPupID = (v: unknown): v is string => typeof v === "string" && PUP_ID_PATTERN.test(v) && !PUP_ID_RESERVED.includes(v);
export const pupID = refine(string({ min: 1, max: 32, pattern: PUP_ID_PATTERN, format: "pup-id" }), (v) => (PUP_ID_RESERVED.includes(v) ? "reserved pup id" : null));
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
