// Task #222: the words of Settings > Skills and of Hachi's card that asks to turn a skill on (skills.ts): each skill's
// name and its one sentence, and the card's question. skills.ts's SKILLS keeps the same English as literals (the
// parity test reads them as text and holds them to skills/<id>/SKILL.md's front matter); test/i18n.test.ts holds the two
// the same. `zh` is the Chinese, key for key (design/i18n.md: Hachi will speak English and Chinese): a page opened with
// ?lang=zh speaks it (protocol i18n.ts, the web's stage of task #222). The Worker always speaks English.
// Task #267: also the words for what is wrong with a skill the owner picked to add (custom-skills.ts).
// Task #307: and with an edit Hachi or a pup proposes, and the approval card's plain question.
// Task #489: a sentence that says a limit reads its number from the limit (limits.ts). Each such sentence is a function,
// with no parameter when it has no part of its own, so the number is read when it is called: a string made from a
// constant when this file loads would keep this whole catalog in every bundle that uses any part of the protocol.
import { messages } from "../i18n.ts";
import { SKILL_FILES_MAX, SKILL_FILE_MAX, SKILL_MAX, SKILL_NAME_MAX, SKILL_SENTENCE_MAX } from "../limits.ts";

/** The English (also what the Worker says: task #222 review, skills.ts skillOfEnglishName). */
export const en = {
  expenseReportName: "Expense report",
  expenseReportSentence: "Turns receipts and invoices into one expense sheet (xlsx).",
  meetingNotesName: "Meeting notes",
  meetingNotesSentence: "Turns a chat or a transcript into the decisions and the to-dos.",
  fillFormName: "Fill a form",
  fillFormSentence: "Fills a PDF form from what Hachi knows about you.",
  invoiceName: "Invoice",
  invoiceSentence: "Makes one PDF invoice from a few words.",
  findTimeName: "Find a time",
  findTimeSentence: "Reads your calendar, offers three times and writes the reply.",
  /** Task #302: what Hachi reads when the owner asks how the app works (its prompt stays short: task #235). */
  hachiHelpName: "How Hachi works",
  hachiHelpSentence: "Explains how Hachi works when you ask how to do something in it.",
  /** The card's question, as an app from before shows it: `skill` is the skill's name. */
  turnOnSkillQuestion: (skill: string) => `Turn on ${skill}? Hachi wants to use this skill.`,
  // Task #267: what is wrong with a skill the owner picked to add (custom-skills.ts checkSkillUpload, skillUploadProblemText).
  uploadNoSkillMd: "There is no SKILL.md in what you picked.",
  uploadNoFrontMatter: "SKILL.md must start with front matter (between --- lines) with a name and a description.",
  uploadNoName: "SKILL.md's front matter needs a name (or metadata.title).",
  uploadNoDescription: "SKILL.md's front matter needs a description: one sentence on what the skill does.",
  uploadNameTooLong: () => `The skill's name is too long (at most ${SKILL_NAME_MAX} characters).`,
  uploadDescriptionTooLong: () => `The skill's description is too long (at most ${SKILL_SENTENCE_MAX} characters).`,
  /** `path`: the file's path inside the skill, as picked. */
  uploadBadPath: (path: string) => `${path}: a file name may have only letters, digits, . _ and - (no hidden files).`,
  uploadSamePath: (path: string) => `${path} is there twice.`,
  uploadNotText: (path: string) => `${path} is not a text file. A skill has text files only.`,
  uploadFileTooLarge: (path: string) => `${path} is over ${SKILL_FILE_MAX / 1024} KB.`,
  uploadTooLarge: () => `A skill can be at most ${SKILL_MAX / 1024} KB in all.`,
  uploadTooManyFiles: () => `A skill can have at most ${SKILL_FILES_MAX} files.`,
  uploadEmpty: "Pick a SKILL.md, or the folder of a skill.",
  // Task #472: what the company's machine cannot keep (box-skills.ts boxSkillFilesProblem). `path`: the skill's folder there.
  uploadReservedName: (path: string) => `The skill's name gives the folder ${path}, a name the company's machine keeps for itself: give the skill another name.`,
  /** `path`: the file's path inside the skill. */
  uploadBoxPath: (path: string) => `${path}: the company's machine does not keep this file (too many folders deep, node_modules, or a sign-in file such as auth.json).`,
  /** A file whose path is not known, in place of its path in the sentences above. */
  uploadSomeFile: "A file",
  // Task #307: what is wrong with an edit Hachi or a pup proposes (custom-skills.ts applySkillEdit, skillEditProblemText).
  editEmpty: (max: number) => `Give 1 to ${max} changes.`,
  editTooLong: (max: number) => `The change is too long: at most ${max} characters of from and to in all. Propose a bigger change in parts.`,
  /** `path`: the file's path inside the skill. */
  editNoFile: (path: string) => `${path} is not in this skill. To make a new file, leave from empty.`,
  editNotFound: (path: string) => `The text to replace is not in ${path}. Read the file again and copy the text exactly.`,
  editNotUnique: (path: string) => `The text to replace is in ${path} more than once. Take more of the text around it, so it is there only once.`,
  editFileExists: (path: string) => `${path} is already in this skill. To change it, give the text to replace in from.`,
  editNoChange: (path: string) => `This change to ${path} changes nothing.`,
  editRenames: "An edit cannot change the skill's name in SKILL.md's front matter (it is the skill's id).",
  /** Task #307: the approval card's question, as an app from before shows it: `skill` is the skill's name, `files` its files that change. */
  editSkillQuestion: (skill: string, files: string) => `Apply this change to the skill ${skill} (${files})?`,
};

/** The Chinese, for when the page speaks it (the same keys, the same parts). */
export const zh: { readonly [K in keyof typeof en]: (typeof en)[K] } = {
  expenseReportName: "报销单",
  expenseReportSentence: "把收据和发票整理成一张报销表（xlsx）。",
  meetingNotesName: "会议纪要",
  meetingNotesSentence: "把一段聊天或文字记录整理成决定和待办事项。",
  fillFormName: "填写表格",
  fillFormSentence: "用 Hachi 了解的你的信息填写 PDF 表格。",
  // Task #222 review: never 发票 (fapiao: only the tax system issues one); the skill's SKILL.md calls its PDF 账单.
  invoiceName: "账单",
  invoiceSentence: "用几句话做出一张 PDF 账单。",
  findTimeName: "约时间",
  findTimeSentence: "查看你的日历，给出三个时间，并写好回复。",
  hachiHelpName: "Hachi 怎么用",
  hachiHelpSentence: "当你问怎么在 Hachi 里做某件事时，讲解 Hachi 怎么用。",
  turnOnSkillQuestion: (skill: string) => `要打开“${skill}”吗？Hachi 想用这个技能。`,
  uploadNoSkillMd: "你选择的文件里没有 SKILL.md。",
  uploadNoFrontMatter: "SKILL.md 开头必须有前置信息（两行 --- 之间），包含 name 和 description。",
  uploadNoName: "SKILL.md 的前置信息需要 name（或 metadata.title）。",
  uploadNoDescription: "SKILL.md 的前置信息需要 description：用一句话说明这个技能做什么。",
  uploadNameTooLong: () => `技能名称太长（最多 ${SKILL_NAME_MAX} 个字符）。`,
  uploadDescriptionTooLong: () => `技能描述太长（最多 ${SKILL_SENTENCE_MAX} 个字符）。`,
  uploadBadPath: (path: string) => `${path}：文件名只能包含字母、数字、. _ 和 -（不能是隐藏文件）。`,
  uploadSamePath: (path: string) => `${path} 出现了两次。`,
  uploadNotText: (path: string) => `${path} 不是文本文件。技能只能包含文本文件。`,
  uploadFileTooLarge: (path: string) => `${path} 超过 ${SKILL_FILE_MAX / 1024} KB。`,
  uploadTooLarge: () => `一个技能总共最多 ${SKILL_MAX / 1024} KB。`,
  uploadTooManyFiles: () => `一个技能最多 ${SKILL_FILES_MAX} 个文件。`,
  uploadEmpty: "请选择一个 SKILL.md，或一个技能文件夹。",
  uploadReservedName: (path: string) => `这个技能的名称会生成文件夹 ${path}，这个名字由公司的机器自己使用，请给技能换个名称。`,
  uploadBoxPath: (path: string) => `${path}：公司的机器不保存这个文件（文件夹层级太深、node_modules，或 auth.json 这类登录文件）。`,
  uploadSomeFile: "一个文件",
  editEmpty: (max: number) => `请给出 1 到 ${max} 处修改。`,
  editTooLong: (max: number) => `修改太长：from 和 to 加起来最多 ${max} 个字符。较大的修改请分几次提出。`,
  editNoFile: (path: string) => `这个技能里没有 ${path}。要新建文件，请让 from 留空。`,
  editNotFound: (path: string) => `${path} 里找不到要替换的文字。请重新读取文件，并准确复制那段文字。`,
  editNotUnique: (path: string) => `要替换的文字在 ${path} 里出现了不止一次。请多带上前后的文字，让它只出现一次。`,
  editFileExists: (path: string) => `这个技能里已经有 ${path}。要修改它，请在 from 里给出要替换的文字。`,
  editNoChange: (path: string) => `对 ${path} 的这处修改没有改变任何内容。`,
  editRenames: "修改不能更改 SKILL.md 前置信息里的技能名称（它是技能的 id）。",
  editSkillQuestion: (skill: string, files: string) => `要对技能“${skill}”应用这处修改吗（${files}）？`,
};

export const m = /* @__PURE__ */ messages("protocol/skills", en, zh);
