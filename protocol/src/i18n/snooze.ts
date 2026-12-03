// Task #200: what is wrong with a snooze's end, in words for the owner (snooze.ts snoozeUntilProblem).
import { messages } from "../i18n.ts";

export const m = /* @__PURE__ */ messages("protocol/snooze", {
  notValidTime: "Not a valid time.",
  tooSoon: "Pick a time at least a minute from now.",
  tooLong: "Snooze for at most 7 days.",
}, {
  notValidTime: "时间无效。",
  tooSoon: "请选择至少 1 分钟后的时间。",
  tooLong: "最多只能延后 7 天。",
});
