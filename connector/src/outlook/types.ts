import { createHash } from "node:crypto";

export type Mailbox = { accountID: string; email: string; aliases: string[] };
export type FolderKind = "inbox" | "sentitems" | "drafts" | "archive" | "deleteditems" | "junkemail" | "outbox" | "custom";
export type GraphFolder = {
  id: string;
  displayName?: string;
  parentFolderId?: string;
  childFolderCount?: number;
  isHidden?: boolean;
  "@removed"?: { reason?: string };
};
export type GraphPage<T> = { value: T[]; "@odata.nextLink"?: string; "@odata.deltaLink"?: string };
export type GraphRecipient = { emailAddress?: { name?: string; address?: string } };
export type GraphAttachment = {
  id: string;
  "@odata.type"?: string;
  name?: string;
  contentType?: string;
  contentBytes?: string;
  contentId?: string | null;
  isInline?: boolean;
  size?: number;
  lastModifiedDateTime?: string;
};
export type GraphBody = { contentType: string; content: string };
export type GraphMessage = {
  id: string;
  "@odata.etag"?: string;
  "@removed"?: { reason?: string };
  changeKey?: string;
  conversationId?: string;
  parentFolderId?: string;
  internetMessageId?: string;
  createdDateTime?: string;
  lastModifiedDateTime?: string;
  sentDateTime?: string;
  receivedDateTime?: string;
  from?: GraphRecipient;
  sender?: GraphRecipient;
  toRecipients?: GraphRecipient[];
  ccRecipients?: GraphRecipient[];
  bccRecipients?: GraphRecipient[];
  replyTo?: GraphRecipient[];
  subject?: string;
  bodyPreview?: string;
  body?: GraphBody;
  uniqueBody?: GraphBody;
  internetMessageHeaders?: { name: string; value: string }[];
  hasAttachments?: boolean;
  attachments?: GraphAttachment[];
  flag?: { flagStatus?: string };
  importance?: string;
  inferenceClassification?: string;
  isRead?: boolean;
  isDraft?: boolean;
  isReadReceiptRequested?: boolean;
  isDeliveryReceiptRequested?: boolean;
  categories?: string[];
};
export const MESSAGE_FIELDS = [
  "id", "changeKey", "conversationId", "parentFolderId", "createdDateTime", "lastModifiedDateTime", "sentDateTime",
  "receivedDateTime", "from", "sender", "toRecipients", "ccRecipients", "replyTo", "subject", "bodyPreview",
  "hasAttachments", "flag", "importance", "inferenceClassification", "isRead", "isDraft",
].join(",");

export const digest = (...parts: string[]) => createHash("sha256").update(JSON.stringify(parts)).digest("hex").slice(0, 32);
export const threadKey = (accountID: string, conversationId: string) => digest(accountID, "thread", conversationId);
export const itemKey = (accountID: string, id: string) => "om_" + digest(accountID, "message", id);
export const folderKey = (accountID: string, id: string) => digest(accountID, "folder", id);
export const attachmentKey = (accountID: string, message: string, id: string) => digest(accountID, "attachment", message, id);
