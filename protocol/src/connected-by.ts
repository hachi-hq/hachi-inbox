// Task:#491 (2026-12-15): everyone of a workspace connects accounts into it (chat apps, Gmail,
// Google's tools, DocuSign), so the room keeps who connected each one: that person and the Owner may disconnect it
// (permissions.ts "disconnect", actions.ts orConnector). One connected before this was kept has no record: the Owner's.
import { array, boolean, enumOf, nullable, object, string, type Infer } from "./schema.ts";

/** tool: a tool's sign-in (its tool id); account: a chat app's or Gmail's (its accountID); web: a website (its preset id); sheet: a picked spreadsheet (its id). */
export const CONNECTED_KINDS = ["tool", "account", "web", "sheet"] as const;
export type ConnectedKind = (typeof CONNECTED_KINDS)[number];

export const connectedBy = object({
  kind: enumOf(CONNECTED_KINDS),
  id: string({ min: 1, max: 400 }),
  /** Who connected it (their name in the workspace), when known. */
  name: nullable(string({ min: 1, max: 200 })),
  /** The asker connected it: they may disconnect it. */
  mine: boolean(),
});
export const connectedByView = object({ items: array(connectedBy, { max: 1000 }) });
export type ConnectedBy = Infer<typeof connectedBy>;
export type ConnectedByView = Infer<typeof connectedByView>;
