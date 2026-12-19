// T-A1 W2: the workspace's always-on machine (an InstaBox box made from the Hachi snapshot, box/). Task #477: it starts
// by itself for an Enterprise workspace; its Owner asks for it again (provision) or gives it back (deprovision) at
// HACHI_BOX_PATH, and every person of the workspace reads its view there; the cloud makes it, hands
// it the workspace's daemon key and waits for its daemon's hello on the hub (hachi-hub.ts). The page reads one small view:
// the state, since when, and the last error in fixed words. Nothing here names the machine, its key or InstaBox's key.
// Self-contained (schema.ts only).
import { enumOf, isoDateTime, nullable, object, string, type Infer } from "./schema.ts";

/**
 * GET: the view (task #477: every person's of the workspace). POST {op} (the Owner's alone): provision, deprovision or
 * backup; the answer is the view right after. Off for the workspace (not Enterprise now,
 * or the cloud has no InstaBox settings): 404 like any unknown route, except while its room still holds a box
 * (made while it was on): then GET and deprovision answer as before, and only provision is 404.
 */
export const HACHI_BOX_PATH = "/api/hachi/box";

/**
 * none: no machine. requested: asked for, nothing made yet. creating: InstaBox is making it. credential: it is up and is
 * given its key; its daemon has not said hello yet. connected: its daemon said hello. failed: it stopped on `error` (what
 * was made is taken away again). removing: it is being taken away.
 */
export const HACHI_BOX_STATES = ["none", "requested", "creating", "credential", "connected", "failed", "removing"] as const;
export type HachiBoxState = (typeof HACHI_BOX_STATES)[number];

/** Why a box failed (or why its removal is being tried again). The words are fixed: HACHI_BOX_ERROR_WORDS. */
export const HACHI_BOX_ERRORS = ["settings_missing", "hachi_off", "create_failed", "create_timeout", "credential_refused", "credential_unreachable", "no_hello", "instabox_refused", "remove_retrying", "restore_failed"] as const;
export type HachiBoxError = (typeof HACHI_BOX_ERRORS)[number];

export const HACHI_BOX_ERROR_WORDS: Readonly<Record<HachiBoxError, string>> = {
  settings_missing: "The cloud has no InstaBox settings.",
  hachi_off: "Hachi's own agent is off for this workspace.",
  create_failed: "InstaBox could not make the machine.",
  create_timeout: "The machine was not ready in time.",
  credential_refused: "The machine refused its credential.",
  credential_unreachable: "The machine could not be reached to give it its credential.",
  no_hello: "The machine's daemon did not connect in time.",
  instabox_refused: "InstaBox refused the request.",
  remove_retrying: "The machine is not deleted yet. Deleting it is tried again.",
  // Task #458 (G1): a new machine gets the workspace's files back from their last backup before it starts; a machine
  // they could not be put back on is not kept (the backup is: the next provision tries again).
  restore_failed: "The workspace's files could not be put back on the new machine.",
};

/** `backup` (task #458, G1): the connected machine's files backed up now, not at the next hour (the view is unchanged). */
export const hachiBoxBody = object({ op: enumOf(["provision", "deprovision", "backup"] as const) });
export type HachiBoxBody = Infer<typeof hachiBoxBody>;

export const hachiBoxView = object({
  state: enumOf(HACHI_BOX_STATES),
  /** When the box came into this state (null: none). */
  since: nullable(isoDateTime()),
  error: nullable(object({ code: enumOf(HACHI_BOX_ERRORS), message: string({ min: 1, max: 200 }) })),
});
export type HachiBoxView = Infer<typeof hachiBoxView>;

/** The view of no box. */
export const HACHI_BOX_NONE: HachiBoxView = { state: "none", since: null, error: null };

