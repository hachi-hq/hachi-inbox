// Task #200: what connecting Raft answers a person in the browser (auth.ts handleRaftCallback's human path). The agent
// path's hints are for agents and stay in auth.ts.
import { messages } from "../i18n.ts";

export const m = /* @__PURE__ */ messages("protocol/auth", {
  raftExpired: "Connecting Raft expired or is invalid. Start again from Settings > Connections.",
  raftNoMatch: "Connecting Raft did not match. Start again from Settings > Connections.",
  raftUsed: "This Raft sign-in expired or was already used. Start again from Settings > Connections.",
  raftForPeople: "Connecting Raft is for people. Agents sign in with raft integration login --service hachi.",
  raftAnswerNoMatch: "Raft's answer does not match. Start again from Settings > Connections.",
}, {
  raftExpired: "连接 Raft 已过期或无效，请从“设置 › 连接”重新开始。",
  raftNoMatch: "连接 Raft 校验不匹配，请从“设置 › 连接”重新开始。",
  raftUsed: "这次 Raft 登录已过期或已被使用，请从“设置 › 连接”重新开始。",
  raftForPeople: "连接 Raft 仅适用于个人账号。Agent 请使用 raft integration login --service hachi 登录。",
  raftAnswerNoMatch: "Raft 的返回结果不匹配，请从“设置 › 连接”重新开始。",
});
