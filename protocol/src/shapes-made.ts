// Lists made from the lists of shapes.ts (task #489): one list and one more name, or two lists one after the other. Each
// is written here only. The file it belongs to exports it again under the same name, and its schema reads it from here.
//
// Why they are not in shapes.ts: a list made with a spread ([...A, "x"]) is not a plain literal. The runner's build
// (agent/build-runner.ts) keeps such a line in every bundle that uses its file, whether the bundle uses that line or not.
// In shapes.ts, which the runner uses, each such line would be in the runner and change its version for nothing.
//
// Two rules, held by protocol/test/shapes-made.test.ts:
// 1. This file imports shapes.ts and nothing else.
// 2. No file that the runner bundles may use this file (agent/runner/*, and the files of agent/src that those import):
//    one name used there brings every list here into the runner. agent/test/computer.test.ts checks the built runner.
//    Hachi's agent Worker, the cloud and the protocol's own files may use it.
import { ASK_EVENT_OWN_OUTCOMES, DRAFT_OUTCOMES, HACHI_HANDOFF_OPS, HACHI_SIGN_IN_OPS } from "./shapes.ts";

/**
 * How an ask (an agent's written draft or its approval request) ended, as the event tells its agent: a draft's four ends,
 * then the four only an ask has (drafts.ts says what each means). Hachi's agent Worker keeps the same list for its log.
 */
export const ASK_EVENT_OUTCOMES = [...DRAFT_OUTCOMES, ...ASK_EVENT_OWN_OUTCOMES] as const;

/** The sign-in card's ops and the agent Worker's own one (release: the cloud says the question is over). */
export const HACHI_SIGN_IN_WORKER_OPS = [...HACHI_SIGN_IN_OPS, "release"] as const;

/** The hand-off card's ops and the agent Worker's own one (release: the cloud says the question is over). */
export const HACHI_HANDOFF_WORKER_OPS = [...HACHI_HANDOFF_OPS, "release"] as const;
