// Pup templates (task #264, 2026-11-30): a pup made ready for one kind of work. An Enterprise account's New pup
// dialog offers them; another account never sees one. A template gives the pup its instructions and its first message
// (it says how the work goes and asks what to change), and may name a pack (Tenant Check names none, task #297): files
// the pup puts into the owner's Library with vault_import_pack, only after the owner agreed in the chat. What a template
// says is the cloud's (cloud pup-templates.ts): the page gets only what the dialog shows.
import { array, enumOf, object, optional, string } from "./schema.ts";
import { avatarCode } from "./hachi-chat.ts";

/** A template's id, and a pack's: lower-case words joined by "-". */
export const PUP_TEMPLATE_ID_RE = /^[a-z0-9]+(?:-[a-z0-9]+){0,7}$/;
export const pupTemplateID = string({ min: 3, max: 48, pattern: PUP_TEMPLATE_ID_RE, format: "pup-template-id" });

/** The languages a template's words come in. */
export const pupTemplateLang = enumOf(["en", "zh"]);

/**
 * A template as the New pup dialog shows it (2026-12-01: picked there, never edited there): its title, one line
 * about it, and a few short things its pup does; the name and the avatar its pup starts with (changed after, on the
 * pup's own page).
 */
export const pupTemplateView = object({
  id: pupTemplateID,
  title: string({ min: 1, max: 60 }),
  summary: string({ min: 1, max: 120 }),
  points: array(string({ min: 1, max: 120 }), { max: 5 }),
  name: string({ min: 1, max: 60 }),
  avatar: optional(avatarCode),
});
export type PupTemplateView = { id: string; title: string; summary: string; points: string[]; name: string; avatar?: string };
/** The most templates an account is offered. */
export const MAX_PUP_TEMPLATES = 20;
