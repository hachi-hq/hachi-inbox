// Task #200: what is wrong with a snooze's end, in words for the owner (snooze.ts snoozeUntilProblem).
// Task #489: tooLong reads its days from the limit (limits.ts: snooze.ts imports this file, so the number is not taken
// from there). It is a function with no parameter, so the number is read when it is called and a bundle that uses none
// of these words can still leave them out.
import { messages } from "../i18n.ts";
import { MAX_SNOOZE_MS } from "../limits.ts";

export const m = /* @__PURE__ */ messages("protocol/snooze", {
  notValidTime: "Not a valid time.",
  tooSoon: "Pick a time at least a minute from now.",
  tooLong: () => `Snooze for at most ${MAX_SNOOZE_MS / 86_400_000} days.`,
}, {
  notValidTime: "时间无效。",
  tooSoon: "请选择至少 1 分钟后的时间。",
  tooLong: () => `最多只能延后 ${MAX_SNOOZE_MS / 86_400_000} 天。`,
});
