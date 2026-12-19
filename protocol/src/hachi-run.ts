// A run as the inbox sends it to Hachi's agent Worker (task #489): the JSON body of the Worker's /run, /person/run and
// /restricted/... routes. The cloud makes it (cloud/src/hachi-agent.ts wakeHachi) and the agent Worker checks it
// (agent/src/run-input.ts parseRun); both read this one type. It goes over the service binding only: it is the agent
// Worker's internal API, never a frame or an action of the protocol.
//
// This file holds TYPES only, and imports types only. It has no value, so it adds nothing to any bundle, and a file that
// imports it must write `import type`.
import type { HACHI_AGENT_LEVELS, HACHI_MODELS, HACHI_RUN_KINDS, TOOL_IDS } from "./shapes.ts";
import type { SkillID } from "./skills.ts";

/**
 * What the agent Worker is told for a run: who it is, the request, where Hachi's MCP is, and how clever to be. Task #84
 * (a review): `deliveryId` names this wake-up (a renewal of it, a fresh token for the same delivery, carries the
 * same id; a follow-up wake-up gets its own), `tokenExpiresAt` when its token ends, `deadline` the request's own end.
 * Task #130 (the memory plan, phase 2): `chatID`, the request's chat when the room knows it (a drq_ or dlg_), so the agent
 * Worker can put Hachi's last hand-offs in that chat (its daily log, which keeps only the chat's HMAC) under the run's
 * first prompt; absent for a test and a turn of Hachi's own chat (its chat is always that one). Over the service binding
 * only (the agent Worker's internal API, no protocol), as get_request would tell the agent anyway. `timeZone`: the owner's,
 * as their device said it (set_time_zone), for the nightly dream at ~03:00 there. Task #174: `toolsOff`, the tools the
 * owner has off or not connected (Settings > Tools), always sent (maybe []): the run goes without them and may ask for one.
 * Task #192: `chatEpoch`, a turn of the owner's chat with Hachi only: the chat's generation (hachi-chat.ts), so Hachi's long
 * session of it on its computer is used for that generation only (a clear or a turn-off makes a new one). Task #222:
 * `skillsOff`, the skills the owner turned off (Settings > Skills), always sent (maybe []): the run on its computer lists
 * the others; `skill`, a turn of the owner's chat only: the skill (on) their newest message named, said in the turn's prompt.
 * Task #267: `skillsOff` is every id the run must not list: the catalogue's off or deleted, and the owner's own that are
 * off (u-...). `skillsHidden`, only when some: the catalogue's the owner deleted (ask_tool must not offer them).
 * `customSkills`, always sent by the cloud (maybe []): the owner's own skills, on and off, in the order added
 * ({id, name, sentence, sha256}); the run installs them on the computer by their SHA (the files from hachi-internal
 * /internal/skills/files) and removes any u- skill not in it. Absent (a cloud from before): the run leaves u- skills as
 * they are. `skill` may be one of the owner's own (listed).
 * Task #283: `model`, always sent by the cloud: the model the owner picked (Gemini 4 Neon only while the account is
 * Enterprise); `level`, still always sent, is hachiLevelOfModel(model, plan): Sol's effort (high: medium) and what an agent
 * Worker from before (it ignores `model`) runs on. Absent `model` (a cloud from before, an old queued run): the level's model.
 * HAC-102: `pup` and `session`, a turn of a pup's session only (both or neither): the chat it is a turn of. A turn of Hachi
 * Main's chat has neither, so its run is exactly what it was. With them: `pupName`, what the owner calls the pup, and
 * `instructions`, what the owner wrote for it (only when there is some): the pup's run says who it is and follows them.
 */
export type HachiRun = { agentID: string; requestId: string; kind: (typeof HACHI_RUN_KINDS)[number]; ask?: boolean; answer?: boolean; token: string; mcpURL: string; level: (typeof HACHI_AGENT_LEVELS)[number]; model?: (typeof HACHI_MODELS)[number]; deliveryId: string; tokenExpiresAt: number; deadline: number | null; chatID?: string; timeZone?: string; toolsOff?: (typeof TOOL_IDS)[number][]; skillsOff?: string[]; skillsHidden?: SkillID[]; customSkills?: HachiRunCustomSkill[]; skill?: string; chatEpoch?: string; pup?: string; session?: string; pupName?: string; instructions?: string; /** HAC #363: a Member's Hachi Main (their person key, hachi-people.ts): sent to /person/run, never /run. */ person?: string; /** HAC #363: every person's own skill ids (u-...): one on the computer not in it is removed. */ customSkillsKeep?: string[]; /** Task #272: a turn of the owner's chat: the cloud keeps memory asks, so the run's remember and forget ask the owner (Room.hachiMemoryAsk) and write nothing themselves. */ memoryAsk?: true; /** Task #26: a restricted run (an automatic hand-off for a sender the owner does not know, or a pup's turn that takes one up): sent to /restricted/run (or /restricted/person/run) only. */ restricted?: true };
/** Task #267: one of the owner's own skills as a run is told of it (its files come over /internal/skills/files). */
export type HachiRunCustomSkill = { id: string; name: string; sentence: string; sha256: string };
