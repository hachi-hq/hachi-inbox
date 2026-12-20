// Lists made from the lists of shapes.ts (task #489): one list and one more name, or two lists one after the other. Each
// is written here only. The file it belongs to exports it again under the same name, and its schema reads it from here.
//
// Why they are not in shapes.ts: a list made with a spread ([...A, "x"]) is not a plain literal. Hachi's runner build
// (agent/build-runner.ts) kept such a line in every bundle that used its file, so these lists were kept out of
// shapes.ts. The runner and its check went in HAC-207 PR-8; the split stays.
//
// The rule, held by protocol/test/shapes-made.test.ts: this file imports shapes.ts and nothing else. Hachi's agent
// Worker, the cloud and the protocol's own files may use it.
import { ASK_EVENT_OWN_OUTCOMES, DRAFT_OUTCOMES, HACHI_HANDOFF_OPS } from "./shapes.ts";

/**
 * How an ask (an agent's written draft or its approval request) ended, as the event tells its agent: a draft's four ends,
 * then the four only an ask has (drafts.ts says what each means). Hachi's agent Worker keeps the same list for its log.
 */
export const ASK_EVENT_OUTCOMES = [...DRAFT_OUTCOMES, ...ASK_EVENT_OWN_OUTCOMES] as const;

/** The hand-off card's ops and the agent Worker's own one (release: the cloud says the question is over). */
export const HACHI_HANDOFF_WORKER_OPS = [...HACHI_HANDOFF_OPS, "release"] as const;
