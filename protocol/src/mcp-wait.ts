// Task #561: Claude Duet is woken by a wait of its own. Where NEW_AGENTS names duet, Hachi also speaks MCP protocol revision
// 2026-07-28 to a Duet (each request says its version and the client's capabilities in its _meta) and offers it
// wait_for_request. A call that declares the MCP tasks extension (io.modelcontextprotocol/tasks) is answered with a task
// that stays `working` while Claude polls it with tasks/get; the room completes it with a request's id when the owner
// hands one over, and Duet's run then calls get_request, submit_result, and wait_for_request again. A call that does not
// declare the extension cannot wait: Hachi says so plainly, and cannot wake that Duet there. Nothing else stands in.

import { object } from "./schema.ts";

/** The protocol revision of the wait (the modern era: no initialize, version and capabilities in each request's _meta). */
export const MCP_MODERN_VERSION = "2026-07-28";
/** The MCP tasks extension, as a client declares it under its capabilities' extensions. */
export const MCP_TASKS_EXTENSION = "io.modelcontextprotocol/tasks";
/** The tool that waits, offered to an agent of kind duet alone. */
export const MCP_WAIT_TOOL = "wait_for_request";
export const MCP_WAIT_TOOL_DEF = {
  description:
    "For Claude Duet: waits until Hachi has a request for you, then returns its requestId. Call get_request with it, then submit_result, then call wait_for_request again. Any earlier wait ends when you call it. Waiting works only where your chat runs tool calls as MCP tasks; if it says waiting does not work here, tell the owner.",
  params: object({}),
  paramDocs: {} as Record<string, string>,
};
/**
 * The wake view's target for a wait (wakeView): Duet waits (a wait it polls, or one that just told it a request it is on),
 * or not; "cannot wait": its last wait_for_request was in a chat where waiting does not work (no tasks extension).
 */
export const MCP_WAIT_STATES = ["waiting", "not waiting", "cannot wait"] as const;
/** How often Duet is asked to poll its wait (the task's pollIntervalMs). */
export const DUET_WAIT_POLL_MS = 10_000;
/** A wait with nothing for this long is completed with "nothing yet": Claude tracks a task for 7 days. */
export const DUET_WAIT_RENEW_MS = 6.5 * 86_400_000;
/** How long the room keeps a wait (the task's ttlMs): its longest life, and the hour its end is kept after. */
export const DUET_WAIT_TTL_MS = 7 * 86_400_000;
/** A finished wait stays readable this long at least (Claude may poll late, or after the owner resumes a session). */
export const DUET_WAIT_KEEP_MS = 3_600_000;
