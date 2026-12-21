// Task #26 (2026-12-16): the restricted tool tier. A hand-off dynamic delegation made on its own for a message whose
// sender the owner does not know is restricted, and so is every run or turn that works on it (a drq_ run of the agent
// Worker, or the hch_ turn of a pup that takes it up): only the tools below are offered and run. The owner's own Send to…,
// Hand off and own turns are never restricted.
// One table, by tool name: what such a turn may use (RESTRICTED_ALLOWED) and what it may not (RESTRICTED_DENIED).
// A name in neither list is REFUSED (fail closed): a tool added later is denied in a restricted turn until it is put
// in RESTRICTED_ALLOWED here on purpose.
// It is written here only (task #489) and imports nothing: Hachi's agent Worker and its runner (agent/) and the daemon
// import this file itself, so they get this file alone, never the schema code.

/**
 * Allowed in a restricted turn: reads, drafting and asking the owner, the owner's tasks, web lookups, everything that takes
 * effect only on the owner's tap (a send, a proposal, a new routine), reading its own memory (recall) and the runner's read-only
 * file tools.
 */
export const RESTRICTED_ALLOWED: ReadonlySet<string> = new Set([
  // Reads of the inbox, the request, the Vault, Google, the artifacts, DocuSign and the routines.
  "status",
  "list_chats",
  "unread_summary",
  "read_chat",
  "read_chats",
  "search_messages",
  "get_media",
  "list_snoozed",
  "get_request",
  "get_request_file",
  "whoami",
  "approval_status",
  "vault_search",
  "vault_get",
  "sheets_list",
  "sheets_read",
  "sheets_proposals",
  "gdrive_search",
  "gdrive_list_recent",
  "gdrive_get_file",
  "gdrive_read_file",
  "gdrive_download_file",
  "artifact_list",
  "artifact_get",
  "gcal_list_events",
  "gcal_get_event",
  "gcal_search_events",
  "gcal_list_calendars",
  "gcal_suggest_time",
  "docusign_get_status",
  "docusign_get_signed_file",
  "list_routines",
  // HAC-235: reading its own reminders (setting or changing one is refused below).
  "list_reminders",
  "reminder_log",
  // Answering the request: a draft, an answer, a question to the owner; the owner's tasks; the session done.
  "draft_reply",
  "submit_result",
  "ask_owner",
  "create_task",
  "update_task",
  "list_tasks",
  "mark_session_done",
  // Web lookups (never a page read: read_page is denied).
  "web_search",
  "news_search",
  "find_places",
  "directions",
  "weather",
  // Effect only on the owner's tap (an approval or a proposal waits for them).
  "send_message",
  "compose_email",
  "forward_email",
  "react",
  "archive",
  "mark_read",
  "snooze_chat",
  "unsnooze_chat",
  "gcal_propose_create_event",
  "gcal_propose_update_event",
  "docusign_create_draft",
  "sheets_propose_update",
  "sheets_propose_append",
  "schedule_routine",
  // Its own memory, read only.
  "recall",
  // The older runtime's file tools that only read (agent/runner/runner.ts BUILTIN).
  "read",
  "grep",
  "find",
  "ls",
  // Task #510: a hub turn's own card taken back (closes it, with no message and no turn).
  "withdraw_card",
  // Task:#27: a stranger's message handed back to the owner (it only gives the work back).
  "report_misrouted",
  //:#11: feedback on a tool for Hachi's team: it reads nothing of the inbox and changes nothing for the owner
  // (capped per agent per day). Today only agents connected from outside have it (cloud mcp.ts NOT_HACHI_TOOLS).
  "report_issue",
]);

/** Refused in a restricted turn: the cloud browser, reading pages and data sources, and every write that needs no tap. */
export const RESTRICTED_DENIED: ReadonlySet<string> = new Set([
  // The cloud browser.
  "hachi-browser",
  "browser/open",
  "handoff_browser",
  // Pages and data sources the other side could point it at.
  "read_page",
  "find_data_tool",
  "use_data_tool",
  // Writes that take effect with no tap.
  "vault_put",
  "vault_push",
  "vault_pull",
  "gdrive_create_file",
  "artifact_create",
  "artifact_update",
  "upload_local_file",
  "upload_file",
  "upload_begin",
  "upload_chunk",
  "upload_commit",
  "delete_draft",
  // Task #26 (review): these take effect at once, with no tap: cancel_routine deletes a routine, and withdraw_approval
  // takes back any pending approval of the same agent (every Hachi and pup turn shares one agent id), the owner's own
  // turns' too.
  "cancel_routine",
  "withdraw_approval",
  // HAC-235: a reminder wakes its agent later with its full tools: a stranger's hand-off never plants or changes one.
  "schedule_reminder",
  "snooze_reminder",
  "update_reminder",
  "cancel_reminder",
  // Memory written (the older runtime; on the machine the read-only shell stops it), and its review pass's tool.
  "remember",
  "forget",
  "note_change",
  // The older runtime's shell and file writes.
  "bash",
  "edit",
  "write",
  // Known, not in the agreed list: setup and wake-up registration, tasks of delegations, cards that turn things on, the plan.
  "hachi_setup",
  "register_wake_email",
  "register_wake_webhook",
  "register_wake_push",
  "report_task",
  "list_pending_requests",
  //:#11: other agents' draft cards are not for a run on a stranger's message.
  "list_chat_drafts",
  "ask_tool",
  "ask_sign_in",
  "update_plan",
  // Task:#8: feedback to Hachi's team is the owner's own, never drafted while working on a stranger's message.
  "draft_feedback",
  //:#27: a new pup (and the list of pups) is the owner's own business, never while on a stranger's message.
  "draft_pup",
  "pups_overview",
]);

/**
 * What the model reads when a restricted turn calls a tool it may not use (or its machine asks for the cloud browser):
 * fixed words, the same on every path (the hub, /mcp, the agent Worker).
 */
export const RESTRICTED_REFUSAL =
  "This tool is not available while you work on a message from someone the owner does not know. Go on with the tools you were listed: draft a reply, or ask the owner.";

/** Whether a restricted turn may use the tool `name`: only one RESTRICTED_ALLOWED names (an unknown name: no). */
export function restrictedMay(name: unknown): boolean {
  return typeof name === "string" && RESTRICTED_ALLOWED.has(name) && !RESTRICTED_DENIED.has(name);
}
