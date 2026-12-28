// Task #200: the plans' names and the refusals the cloud sends for a redeem code (plans.ts), which
// the pages show as they are.
import { messages } from "../i18n.ts";

export const m = /* @__PURE__ */ messages("protocol/plans", {
  free: "Free",
  plus: "Plus",
  pro: "Pro",
  max: "Max",
  redeemInvalid: "That code does not work. It may have been used already. Check it, or ask for a new one.",
  /** `has` is the account's plan's name, `code` the code's. */
  redeemLower: (has: string, code: string) => `Your plan is ${has}, which already has everything ${code} has. The code stays unused: give it to someone else.`,
  redeemPaid: "Your plan is paid for. A code cannot change it. The code stays unused.",
  redeemNoEnd: "Your plan already has no end date. The code stays unused.",
}, {
  free: "免费版",
  plus: "Plus",
  pro: "Pro",
  max: "Max",
  redeemInvalid: "这个兑换码无效，可能已经被使用过。请检查后重试，或重新获取一个。",
  redeemLower: (has: string, code: string) => `你当前的方案是 ${has}，已包含 ${code} 的全部权益。这个兑换码未被使用，你可以转赠给别人。`,
  redeemPaid: "你当前的方案为付费订阅，无法使用兑换码更改。这个兑换码未被使用。",
  redeemNoEnd: "你当前的方案本就没有到期时间。这个兑换码未被使用。",
});
