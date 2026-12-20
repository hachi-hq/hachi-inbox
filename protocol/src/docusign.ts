// Task #174 (2026-11-25): DocuSign, Hachi's first sign-in tool (tools.ts). The owner connects their own DocuSign
// account; Hachi's own agent makes drafts there (never sends: the owner presses Send in DocuSign) and is woken when one is
// signed, declined or voided. The cloud runs it: the sign-in is kept sealed in the owner's Room, the tools are served on
// /mcp only to Hachi's grant, and DocuSign rings a secret address per draft. We keep ids and statuses only: never the
// files, and never the signers (read live from DocuSign each time).
import { array, boolean, enumOf, integer, object, optional, string, text } from "./schema.ts";
import { uploadID } from "./uploads.ts";
import { emailRecipient } from "./model.ts";
import { DOCUSIGN_READ_GAP_MS } from "./limits.ts";

/** The routes: start, callback and open are the web surface (/api/*, a human session), the doorbell is public. */
export const DOCUSIGN_PATHS = { start: "/api/docusign/start", callback: "/api/docusign/callback", open: "/api/docusign/open", done: "/api/docusign/done", doneScript: "/api/docusign/done.js", webhookPrefix: "/webhooks/docusign/" } as const;
/**
 * Task #290 (2026-12-01: the sign-in opens in a small window, the owner stays on their page). The small window
 * ends on DOCUSIGN_PATHS.done, which says what happened on this BroadcastChannel (the page that opened it listens; its
 * own window.opener is cut by Cross-Origin-Opener-Policy) and closes itself. The message: DocusignPopupMessage. It is a
 * hint, not proof: any page of this origin can post it, so the page reads the tool's real state from the cloud.
 */
export const TOOL_CONNECT_CHANNEL = "hachi-tool-connect";
export type DocusignPopupMessage = { tool: "docusign"; added: true; replaced: boolean } | { tool: "docusign"; error: string };
/** The line in the owner's chat with Hachi that starts the turn after a draft's status changed (as routines' lines). */
export const DOCUSIGN_TURN_PREFIX = "DocuSign update: ";
/** Task #489 D: how the owner line starts that wakes Hachi when people answered its Google Sheets proposals (a room line). */
export const SHEETS_TURN_PREFIX = "Google Sheets update: ";
/** Task #202: a scheduled task's line in the owner's chat with Hachi started with this (cloud room.ts wrote it until HAC-235 step 6 moved routines to reminders; such lines stay in the chats, and the web draws one as a quiet note). */
export const ROUTINE_TURN_PREFIX = "Scheduled task: ";
/** Our own id of a draft (never DocuSign's envelope id in a link). */
export const dsDraftID = string({ min: 20, max: 20, pattern: /^dsd_[A-Za-z0-9_-]{16}$/, format: "docusign-draft-id" });

export const DS_STATUSES = ["created", "sent", "delivered", "completed", "declined", "voided"] as const;
export type DsStatus = (typeof DS_STATUSES)[number];
/** A status only moves up: a late or replayed ring for an older status never takes a draft back. creating: before DocuSign answered. */
export const DS_RANK = { creating: -1, created: 0, sent: 1, delivered: 2, completed: 3, declined: 3, voided: 3 } as const;
export const DS_FINAL: ReadonlySet<string> = new Set(["completed", "declined", "voided"]);
/** Hachi speaks first once, at the end: "sent" and "delivered" are recorded, not woken (one line to change if wanted). */
export const DS_WAKE: ReadonlySet<string> = new Set(["completed", "declined", "voided"]);
export const DOCUSIGN_EVENTS = ["envelope-sent", "envelope-delivered", "envelope-completed", "envelope-declined", "envelope-voided"] as const;
export const DS_MAX_DOCS = 10;
/** Task #259: fixed-position tabs one signer may get (a 15-page agreement alone has about 18; a pack of forms far more). */
export const DS_MAX_TABS = 200;
export const DS_MAX_TOTAL_BYTES = 25 * 1024 * 1024;
export const DS_SIGNED_MAX_BYTES = 24 * 1024 * 1024;
/** The doorbell's body cap (a real ring is about 400 bytes). */
export const DS_RING_MAX_BYTES = 16 * 1024;

/** What a ring says. It carries no signature, so it is only a doorbell: the cloud then reads the real status itself. */
export type DsRing = { event: string; envelopeId: string; accountId: string };
const RING_EVENT = /^[a-z-]{1,64}$/;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const plain = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);
/** Lenient on purpose: DocuSign's body, not our protocol (extra fields ignored). Null when it is not a ring we can use. */
export function pickRing(v: unknown): DsRing | null {
  if (!plain(v) || typeof v.event !== "string" || !RING_EVENT.test(v.event) || !plain(v.data)) return null;
  const { envelopeId, accountId } = v.data;
  if (typeof envelopeId !== "string" || !UUID.test(envelopeId) || typeof accountId !== "string" || !UUID.test(accountId)) return null;
  return { event: v.event, envelopeId, accountId };
}

/**
 * The envelope's eventNotification, exactly as verified (work/mcp-market/verify/ds.py). Without deliveryMode SIM and
 * eventData restv2.1/json DocuSign rings in its legacy XML, which the doorbell refuses.
 */
export const DOCUSIGN_EVENT_NOTIFICATION = (url: string) => ({
  url,
  requireAcknowledgment: "true",
  loggingEnabled: "true",
  deliveryMode: "SIM",
  events: [...DOCUSIGN_EVENTS],
  eventData: { version: "restv2.1", format: "json", includeData: [] as string[] },
});

// ---- the tools on /mcp (Hachi's grant only, while usable: connected and on) ----

export const DOCUSIGN_TOOL_NAMES: ReadonlySet<string> = new Set(["docusign_create_draft", "docusign_get_status", "docusign_get_signed_file"]);
const anchor = object({
  text: text({ min: 1, max: 50 }),
  kind: enumOf(["sign", "initial", "date", "name"] as const),
  xOffset: optional(integer({ min: -500, max: 500 })),
  yOffset: optional(integer({ min: -500, max: 500 })),
});
/**
 * Task #259 (2026-11-30): a tab at a fixed place, for a PDF that must stay exactly as issued (no anchor text
 * printed into it). DocuSign's own pageNumber + xPosition + yPosition: the tab's top-left corner, in points (1/72 inch)
 * from the page's top-left corner, as PyMuPDF measures. doc is the file's place in documents (from 1), page from 1.
 */
const tab = object({
  doc: integer({ min: 1, max: DS_MAX_DOCS }),
  page: integer({ min: 1, max: 2000 }),
  kind: enumOf(["sign", "initial", "date", "name"] as const),
  x: integer({ min: 0, max: 5000 }),
  y: integer({ min: 0, max: 5000 }),
});
const signer = object({
  name: text({ min: 1, max: 100 }),
  email: emailRecipient,
  order: optional(integer({ min: 1, max: 10 })),
  anchors: optional(array(anchor, { min: 1, max: 20 })),
  tabs: optional(array(tab, { min: 1, max: DS_MAX_TABS })),
});
/** The same shape as MCP_AGENT_TOOLS (description, params, paramDocs), so the cloud's inputSchema() works; params are strict. */
export const DOCUSIGN_TOOLS = {
  docusign_create_draft: {
    description:
      "Make a DocuSign draft (status created) in the owner's own DocuSign account. Upload each file first with upload_local_file just before this call, and pass its uploadId (never file contents). If the PDF prints anchor text where people sign (for example /sn1/), pass anchors. If you know the exact places (measured on the PDF), pass tabs: the file is not changed. Otherwise the owner places the fields. Keep names and emails out of note. You cannot send it: give the owner the openUrl as a link named 'Open the draft'.",
    params: object({
      documents: array(object({ uploadId: uploadID, name: optional(text({ min: 1, max: 100 })) }), { min: 1, max: DS_MAX_DOCS }),
      signers: array(signer, { min: 1, max: 10 }),
      subject: text({ min: 1, max: 100 }),
      message: optional(text({ min: 1, max: 2000 })),
      note: object({ what: text({ min: 1, max: 300 }), next: text({ min: 1, max: 300 }) }),
    }),
    paramDocs: {
      documents: "1 to 10 files, in order: each { uploadId (from upload_local_file), name? (as the signers see it) }",
      signers: "1 to 10 people: each { name, email, order? (1-10, who signs first; default all at once), anchors? ([{ text as printed in the PDF, kind: sign, initial, date or name, xOffset?, yOffset? }]), tabs? ([{ doc (which file in documents, from 1), page (from 1), kind: sign, initial, date or name, x, y }]: the tab's top-left corner in points (1/72 inch) from the page's top-left corner; at most 200) }",
      subject: "The email subject the signers get (at most 100 characters)",
      message: "Optional: the email's message to the signers",
      note: "For you when Hachi wakes you about it: { what this is, what comes next } (no names or emails)",
    } as Record<string, string>,
  },
  docusign_get_status: {
    // Task #489 (round 3): the cloud reads DocuSign at most once per DOCUSIGN_READ_GAP_MS for a draft (cloud timing.ts docusignRingGapMs), not once a minute as this said; the words read the number.
    description: `The status of a draft you made (live, at most once every ${DOCUSIGN_READ_GAP_MS / 1000} seconds per draft). Without draftId: your latest 20 drafts.`,
    params: object({ draftId: optional(dsDraftID) }),
    paramDocs: { draftId: "Optional: the draft's id (dsd_...) from docusign_create_draft" } as Record<string, string>,
  },
  docusign_get_signed_file: {
    description: "The signed PDF of a completed draft. It is saved on your computer: the answer gives savedPath.",
    params: object({ draftId: dsDraftID, certificate: optional(boolean()) }),
    paramDocs: { draftId: "The draft's id (dsd_...)", certificate: "Optional: true adds DocuSign's certificate of completion" } as Record<string, string>,
  },
} as const;
export type DocusignToolName = keyof typeof DOCUSIGN_TOOLS;
