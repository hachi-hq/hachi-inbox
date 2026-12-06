// Task #210: why a file was refused for its type (file-types.ts fileTypeRefusal), in words for the owner.
import { messages } from "../i18n.ts";

export const m = /* @__PURE__ */ messages("protocol/file-types", {
  extension: "its name does not end in a file type Hachi takes",
  mime: "its name and its declared type do not match",
  content: "its first bytes are not what its name says",
  attachment: (why: string) => `That kind of file can't be attached here: ${why}. Allowed: PDF, images, Office and Apple documents, text, audio and video.`,
  library: (why: string) => `That kind of file can't be added to Files: ${why}. Allowed: PDF, images, Office and Apple documents, text, audio and video.`,
  artifact: (why: string) => `That kind of file can't be part of an artifact: ${why}. Allowed: PDF, images, Office and Apple documents, text, audio, video, and a page's HTML, CSS, JavaScript, SVG and fonts.`,
  feedback: (why: string) => `That kind of file can't be attached: ${why}. Allowed: pictures and screen recordings.`,
  picture: (why: string) => `That picture can't be your photo: ${why}. Allowed: PNG, JPEG and WebP.`,
}, {
  extension: "文件名的扩展名不是 Hachi 接受的类型",
  mime: "文件名与声明的类型不一致",
  content: "文件开头的内容与文件名所说的类型不符",
  attachment: (why: string) => `这种文件不能在这里附加：${why}。可以附加：PDF、图片、Office 和 Apple 文档、文本、音频和视频。`,
  library: (why: string) => `这种文件不能添加到文件中：${why}。可以添加：PDF、图片、Office 和 Apple 文档、文本、音频和视频。`,
  artifact: (why: string) => `这种文件不能放进 Artifact 中：${why}。可以放入：PDF、图片、Office 和 Apple 文档、文本、音频、视频，以及网页的 HTML、CSS、JavaScript、SVG 和字体。`,
  feedback: (why: string) => `这种文件不能附加：${why}。可以附加：图片和屏幕录像。`,
  picture: (why: string) => `这张图片不能用作头像：${why}。可以使用：PNG、JPEG 和 WebP。`,
});
