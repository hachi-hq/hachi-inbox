// Task #200: what the pairing page answers the owner for a code that does not work (pairing.ts).
import { messages } from "../i18n.ts";

export const m = /* @__PURE__ */ messages("protocol/pairing", {
  codeNotFound: "Code not found or expired. Type the code shown in your terminal, or run j-inbox pair again.",
}, {
  codeNotFound: "未找到该配对码或已过期。请输入终端中显示的配对码，或重新运行 j-inbox pair。",
});
