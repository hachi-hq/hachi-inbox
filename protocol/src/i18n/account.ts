// Task #200: the refusals of account.ts the owner reads as they come (the sign-in page, Settings).
import { messages } from "../i18n.ts";

export const m = /* @__PURE__ */ messages("protocol/account", {
  inviteRequired: "Hachi is invite-only for now. Enter your invite code.",
  inviteInvalid: "That invite code does not work. It may have been used already. Check it, or ask for a new one.",
  joinInvalid: "This invitation can't be used with this address. It may have ended, or it is for another address. Ask the person who invited you to send it again.",
  raftNotConnected: "Connect Raft in Settings > Connections to use agents.",
  macConnectorOff: "Installing Hachi on a Mac is not available for this account.",
  macConnectorFree: "A Free account can't install Hachi on a Mac. Plus and up can (hachi.im/pricing).",
  /** Task #293: /api/hosted/start for a Free account with no cloud inbox (or one whose end came). */
  hostedFree: "A Free account runs its inbox itself, on its own computer: Hachi's cloud inbox comes with a plan. Run it yourself, or get a plan (hachi.im/pricing).",
}, {
  inviteRequired: "Hachi 目前仅限受邀使用，请输入你的邀请码。",
  inviteInvalid: "这个邀请码无效，可能已经被使用过。请检查后重试，或重新获取一个。",
  joinInvalid: "这个邀请不能用于这个邮箱。它可能已经失效，或者是发给另一个邮箱的。请让邀请你的人重新发送。",
  raftNotConnected: "请在“设置 › 连接”中连接 Raft 后再使用 Agent。",
  macConnectorOff: "当前账号暂不支持在 Mac 上安装 Hachi。",
  macConnectorFree: "免费版账号无法在 Mac 上安装 Hachi。升级至 Plus 及以上方案即可使用（hachi.im/pricing）。",
  hostedFree: "免费版账号需在自己的电脑上运行收件箱，Hachi 的云端收件箱需订阅方案。你可以自行运行，或选择一个方案（hachi.im/pricing）。",
});
