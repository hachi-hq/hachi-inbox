import { emailMarkdownToHtml, plainTextAsEmailMarkdown } from "@j-inbox/protocol/email-markdown";
// Outlook draft IDs name a specific saved version. A stale editor cannot overwrite or submit
// a revision it has not seen. Drafts and send receipts stay in the encrypted mailbox partition.
import {
  MAX_EMAIL_FILES, MAX_EMAIL_RECIPIENTS, MAX_EMAIL_SUBJECT_LENGTH, MAX_UPLOAD_BYTES, MAX_SEND_TEXT_LENGTH, cleanMimeType, emailRecipient,
  is, outlookDraftMessageID, sanitizeFileName, sanitizeLine, sanitizeText,
  type ActionParams, type ActionResult, type MailDraftFile, type MailDraftView,
} from "@j-inbox/protocol";
import type { RequestContext, UploadSource } from "../actions.ts";
import { visibleText } from "../gmail/email-html.ts";
import { SourceFailure } from "../merge.ts";
import type { Authorize } from "./accounts.ts";
import { addFile, addedSize, attachFailure, bySession, fileNotAdded, fileSettling, listFiles, verifiedUploadID } from "./files.ts";
import { fail, GraphError } from "./graph.ts";
import { forgetLengths, keepLengths, knownLengths, lengthOf, shownSize, type KnownLength } from "./lengths.ts";
import { compareMessages, replyRecipients, visibleMessages } from "./map.ts";
import type { OutlookReader } from "./reader.ts";
import {
  SETTLE_CHANGES, carried, changedParts, changes, directTimes, fileChanges, fileIdentity, finishing, markOf, readWithProps, sha, stale,
  versionOf, versionRefused, type DirectFile, type Mark, type Props, type Settling, type Upload,
} from "./settle.ts";
import { MESSAGE_FIELDS, digest, itemKey, type GraphAttachment, type GraphBody, type GraphMessage, type GraphRecipient } from "./types.ts";

type Save = ActionParams<"email_draft_save">;
type Prepare = ActionResult<"outlook_prepare">;
type Send = "send_message" | "compose_email" | "forward_email";
type Submit = ActionParams<Send> & Partial<Save> & { messageID?: string; attachmentId?: string; mailDraftId?: string; idempotencyKey?: string };
type Source = { chatID: string; messageID: string; forward: boolean; quote?: GraphBody };
/**
 * `unfinished`: this version is where a save stopped when Outlook refused a file outright (files.ts fileNotAdded). The page
 * still names the version before it (`from`) and sends that save again: the files it already added (their upload IDs) and
 * dropped (their refs) are not done twice.
 */
type Unfinished = { from?: string; added: string[]; dropped: string[] };
/**
 * `mark`: the saved version part by part, to name what changed (settle.ts). `settling`: the files this or an earlier save put
 * on the draft by upload session, which Exchange may still change. `rebound`: the draftIds this version had before Exchange
 * finished them, which pages still hold; gone with Hachi's next save.
 */
type Saved = { draftId: string; text: string; source?: Source; unfinished?: Unfinished; mark?: Mark; direct?: DirectFile[]; settling?: Settling; rebound?: string[] };
/** `props`: the MAPI properties read with `m` (settle.ts), when asked for. */
type Loaded = { m: GraphMessage; files: GraphAttachment[]; known: KnownLength[]; saved?: Saved; view: MailDraftView; props?: Props };
type Receipt = { fingerprint: string; result: ActionResult<"compose_email"> } &
  ({ accepted: false; immutable: string } | { accepted: true });
// A non-repeatable POST can succeed even when its answer never reaches the editor.
// A known id alone is not permission to write. Only an explicit refusal of the
// first PATCH leaves an untouched, version-checked draft eligible for correction.
type Creation = { id?: string; retry?: { version: string; target: string }; saved?: { version: string; input: string } };
const refused = (e: unknown) => e instanceof GraphError && [400, 401, 403, 404, 409, 412, 413, 429].includes(e.status);
// The receipts and categories are read only to see them change (settle.ts markOf).
const fields = MESSAGE_FIELDS + ",body,bccRecipients,isReadReceiptRequested,isDeliveryReceiptRequested,categories";
const path = (id: string) => "/me/messages/" + encodeURIComponent(id);
const recipients = (addresses: string[]) => addresses.map((address) => ({ emailAddress: { address } }));
const addresses = (list: GraphRecipient[] = []) => list.map((v) => {
  const a = v.emailAddress?.address;
  return is(emailRecipient, a) ? a.toLowerCase() : fail("CONFLICT");
});
const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);
const settled = (parts: string[]) => `outlook: a draft changed after a file upload and matches Hachi's save: ${parts.join(", ")}`;
/** The own lengths of files Hachi uploaded, under the IDs Graph lists them by now (lengths.ts). */
const lengthsOf = (uploads: Upload[]): KnownLength[] => uploads.map(({ file, bytes }) => ({
  id: file[0], name: file[1] ?? undefined, contentType: file[3] ?? undefined, listed: file[2] ?? undefined, bytes,
}));
const addressOf = (r?: GraphRecipient) => r?.emailAddress?.address?.toLowerCase();
// Which check refused a draft. Hachi's own screens say it in their words; these name the cause for the API and the logs.
const refusals = {
  changed: "Outlook changed this draft while Hachi was saving it. Open the latest version and review it before sending.",
  sender: "This draft has another sender address. Review and send it in Outlook.",
  approval: "Outlook sends this reply from another address than the one shown, so nothing was sent. Ask for approval again in Hachi.",
  replyTo: "This draft sends replies to another address. Review and send it in Outlook.",
};
const html = (body?: GraphBody) => body?.contentType.toLowerCase() === "html" ? body.content :
  (body?.content ?? "").replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;").replace(/\r?\n/g, "<br>");
const plain = (body?: GraphBody) => plainTextAsEmailMarkdown(sanitizeText(body?.contentType.toLowerCase() === "html" ?
  visibleText(body.content) ?? fail("CONFLICT") : body?.content ?? ""));
const envelope = (m: GraphMessage) => [m.from?.emailAddress?.address, m.sender?.emailAddress?.address, m.subject, m.body?.contentType, m.body?.content,
  addresses(m.toRecipients), addresses(m.ccRecipients), addresses(m.bccRecipients), addresses(m.replyTo)];
/** Who the original went to and Microsoft's reply to all leaves out, its author aside. */
const droppedFrom = (original: GraphMessage, reply: GraphMessage) => {
  const list = (rs?: GraphRecipient[]) => (rs ?? []).flatMap((r) => addressOf(r) ?? []);
  const kept = new Set([...list(reply.toRecipients), ...list(reply.ccRecipients)]);
  const authors = new Set([addressOf(original.from), addressOf(original.sender), ...list(original.replyTo)]);
  return kept.size ? [...list(original.toRecipients), ...list(original.ccRecipients)].filter((a) => !kept.has(a) && !authors.has(a)) : [];
};
const bodyWithQuote = (text: string, quote?: GraphBody): GraphBody => {
  const words = emailMarkdownToHtml(text);
  const previous = html(quote);
  if (!previous) return { contentType: "HTML", content: words };
  // Keep the provider's original quoted history and inline references intact on every save.
  const start = /<body\b[^>]*>/i.exec(previous);
  const at = start ? start.index + start[0].length : 0;
  return { contentType: "HTML", content: previous.slice(0, at) + words + "<br>" + previous.slice(at) };
};

export class OutlookDrafts {
  constructor(private reader: OutlookReader, private authorize: Authorize, private uploads?: UploadSource, private log?: (line: string) => void) {}
  private get account() { return this.reader.account; }
  private get box() { return this.reader.box; }
  private get graph() { return this.reader.graph; }
  private get db() { return this.account.db; }
  private wire(id: string) { return itemKey(this.box.accountID, id); }
  /** `known`: the lengths of the files Hachi put on the draft. Without one, Graph's size is the stored item's, a little more. */
  private file(id: string, f: GraphAttachment, known: readonly KnownLength[] = []): MailDraftFile {
    const shown = shownSize(known, f);
    return {
      ref: "mf_" + digest(this.box.accountID, id, f.id), fileName: sanitizeFileName(f.name), mimeType: cleanMimeType(f.contentType),
      size: shown ?? f.size ?? 0, ...(shown === undefined ? { approximateSize: true as const } : {}),
    };
  }

  private async original(p: ActionParams<"outlook_prepare">, ctx: RequestContext) {
    const { accountID, chatID, messageID, forward, replyAll } = p;
    if (this.box.accountID !== accountID) fail("NOT_FOUND");
    await this.reader.ready(ctx);
    let original: GraphMessage | undefined;
    let to: string[] = [], cc: string[] = [], subject = "";
    if (chatID) {
      const latest = messageID ?? this.wire(visibleMessages(await this.reader.conversation(chatID, ctx.signal), this.reader.kind).at(-1)?.id ?? fail("NOT_FOUND"));
      original = await this.reader.message(chatID, latest, ctx.signal);
      const name = sanitizeLine(original.subject ?? "", 500);
      subject = (forward ? "Fwd: " + name : /^re:/i.test(name) ? name : "Re: " + name).slice(0, 500);
      if (!forward) ({ to, cc } = replyRecipients(this.box, original, replyAll !== false));
      if (to.length > MAX_EMAIL_RECIPIENTS || cc.length > MAX_EMAIL_RECIPIENTS) fail("TOO_LARGE");
    }
    // Microsoft can answer an email from another address than the one a new email goes from.
    const from = original ? this.account.replyFrom : this.box.email;
    const version = digest(this.account.revision, accountID, from, JSON.stringify([
      original?.id, original?.body?.content, original?.attachments?.map(fileIdentity), !!forward, to, cc, subject,
    ]));
    const preview: Prepare = { from, to, cc, subject, version, ...(original ? { messageID: this.wire(original.id) } : {}) };
    return { preview, original };
  }

  /** A new draft can have no sender yet: Outlook then sends it from the mailbox's own address. */
  private sentFrom(m: GraphMessage, shown: string) {
    return (addressOf(m.from) ?? this.box.email) === shown;
  }

  async prepare(p: ActionParams<"outlook_prepare">, ctx: RequestContext) {
    return (await this.original(p, ctx)).preview;
  }

  /** `props`: read the MAPI properties too (settle.ts), as every read does while a saved upload may be settling. */
  private async load(id: string, ctx: RequestContext, expected?: string, writingText?: string, created?: { m: GraphMessage; reply: boolean }, props = false): Promise<Loaded> {
    const wire = this.wire(id);
    if (this.db.get("submitting", wire)) fail("UNKNOWN_OUTCOME");
    let saved = this.db.get<Saved>("draft", wire) ?? undefined;
    const read = props || saved?.settling?.uploads.length ? await readWithProps(this.graph, path(id), fields, ctx.signal)
      : { m: await this.graph.get<GraphMessage>(path(id) + "?$select=" + fields, ctx.signal), props: undefined };
    const m = read.m;
    if (!m || m.id !== id || m.isDraft !== true || !m.conversationId || !m.parentFolderId || this.reader.kind(m.parentFolderId) !== "drafts") fail("CONFLICT");
    // Do not inherit send-as identities, alternate reply addresses or hidden recipients from another client.
    // The exception is the address Microsoft itself gives a reply that Hachi created and nobody has changed since.
    if (created && versionOf(created.m) !== versionOf(m)) stale(["version"], refusals.changed);
    const from = addressOf(m.from);
    if (created?.reply && is(emailRecipient, from)) this.account.learnReplyFrom(from);
    const mine = (r: GraphRecipient) => [this.box.email, this.account.replyFrom].includes(addressOf(r) ?? "");
    if ([m.from, m.sender].some((r) => r && !mine(r))) fail("CONFLICT", refusals.sender);
    if (m.replyTo?.some((r) => !mine(r))) fail("CONFLICT", refusals.replyTo);
    const files = await listFiles(this.graph, id, ctx.signal);
    const version = digest(this.account.revision, versionOf(m), JSON.stringify(envelope(m)), JSON.stringify(files.map(fileIdentity)));
    const draftId = "od_" + wire.slice(3) + "_" + version;
    // Hachi's own last version, by the draftId a page holds of it: before or after Exchange finished its uploads.
    const own = (d?: string) => !!d && !!saved && (d === saved.draftId || !!saved.rebound?.includes(d));
    let current = saved?.draftId === draftId;
    let differ: string[] | undefined;
    // Only a read of the draft as it is, never one after Hachi's own write (writingText, created).
    if (!current && saved && writingText === undefined && !created && (!expected || own(expected))) {
      const r = await this.finished(id, saved, draftId, m, files, read.props, ctx);
      if (r.saved) saved = r.saved;
      differ = r.parts;
      current = saved.draftId === draftId;
    }
    if (expected && expected !== draftId && !(current && own(expected))) {
      const since = current ? [] : differ ?? (saved?.mark ? changes(saved.mark, markOf(m, files)) : ["no record"]);
      stale([...own(expected) ? [] : ["page version"], ...since]);
    }
    // Preserve our own reply text separately from the provider's quoted history, which
    // can exceed the composer limit. Only accept it after matching the write's version.
    const ours = current ? saved : undefined;
    const text = writingText ?? ours?.text ?? plain(m.body);
    const source = ours?.source;
    const known = knownLengths(this.db, wire);
    const view: MailDraftView = {
      accountID: this.box.accountID, chatID: this.reader.chatID(m), draftId, subject: sanitizeLine(m.subject ?? "", 500), text,
      ...(source?.forward ? { forwardMessageID: source.messageID, forwardChatID: source.chatID } : source ? { replyToMessageID: source.messageID } : {}),
      ...(from && from !== this.box.email ? { from } : {}),
      to: addresses(m.toRecipients), cc: addresses(m.ccRecipients), bcc: addresses(m.bccRecipients),
      files: files.filter((f) => !f.isInline).map((f) => this.file(id, f, known)),
      updatedAt: new Date(m.lastModifiedDateTime ?? m.createdDateTime ?? Date.now()).toISOString(),
    };
    if (view.text.length > MAX_SEND_TEXT_LENGTH || view.files.length > MAX_EMAIL_FILES * 2 || [view.to, view.cc, view.bcc].some((a) => a.length > MAX_EMAIL_RECIPIENTS)) fail("TOO_LARGE");
    this.reader.sync.upsert(m);
    return { m, files, known, view, ...(ours ? { saved: ours } : {}), ...(read.props !== undefined ? { props: read.props } : {}) };
  }

  /**
   * A read of Hachi's last version that finds it changed: taken as that version, under the draftIds pages hold, when it is
   * only Exchange finishing the files the save uploaded (settle.ts finishing). Else `parts` says what differs.
   */
  private async finished(id: string, saved: Saved, draftId: string, m: GraphMessage, files: GraphAttachment[], props: Props | undefined, ctx: RequestContext) {
    if (!saved.mark) return { parts: ["no record"] };
    const now = markOf(m, files);
    const direct = await directTimes(this.graph, id, saved.mark, now, saved.direct, false, ctx.signal);
    const r = direct ? { taken: true, parts: ["file modified time"], uploads: undefined }
      : await finishing(this.graph, id, { was: saved.mark, now, at: m.lastModifiedDateTime, props, settling: saved.settling }, ctx.signal);
    if (!r.taken) return { parts: r.parts };
    const wire = this.wire(id);
    const next: Saved = {
      ...saved, draftId, mark: now,
      ...(direct ? { direct } : { settling: { ...saved.settling!, uploads: r.uploads!, left: saved.settling!.left - 1 } }),
      rebound: [saved.draftId, ...saved.rebound ?? []].slice(0, SETTLE_CHANGES),
    };
    this.account.check(ctx.signal);
    // A save may have written since this read began: then this read is not of its version. Another read (a reload, which
    // does not wait for the write queue) may have taken the same change first: then this read goes on from its record.
    const taken = this.db.transaction(() => {
      const now = this.db.get<Saved>("draft", wire);
      if (now?.draftId === draftId && now.rebound?.includes(saved.draftId)) return now;
      if (now?.draftId !== saved.draftId) return undefined;
      this.db.put("draft", wire, next);
      if (r.uploads) keepLengths(this.db, wire, files, lengthsOf(r.uploads));
      return next;
    });
    if (!taken) return { parts: r.parts };
    if (taken === next) this.log?.(settled(r.parts));
    return { saved: taken, parts: r.parts };
  }

  /** One log line for a save, Send or discard a version check refused: the parts that differ, by name only. */
  private logged<T>(step: string, run: () => Promise<T>): Promise<T> {
    return run().catch((e) => {
      const parts = changedParts(e);
      if (parts) this.log?.(`outlook: a draft changed since Hachi's save: ${parts.join(", ")} (${step})`);
      throw e;
    });
  }

  // An older client has no editor key. A reviewed, versioned edit or
  // discard can settle only the incomplete creation of this exact item.
  private settleLegacy(id: string) {
    const wire = this.wire(id);
    const creation = this.db.get<string>("partial", wire);
    if (!creation) return;
    if (this.db.get<Creation>("creating", creation)?.id === id) this.db.delete("creating", creation);
    this.db.delete("partial", wire);
  }

  private resolve(draftId: string): string {
    const key = outlookDraftMessageID(draftId);
    if (key && this.db.get("submitting", key)) fail("UNKNOWN_OUTCOME");
    const raw = key && this.reader.sync.item(key);
    if (!raw || this.wire(raw.id) !== key) fail("NOT_FOUND");
    return raw.id;
  }

  /** The version a page's draftId names: after a save that stopped on a refused file (write), the one that save left. */
  private named(id: string, draftId: string): string {
    const saved = this.db.get<Saved>("draft", this.wire(id));
    return saved?.unfinished?.from === draftId ? saved.draftId : draftId;
  }

  async get(p: ActionParams<"email_draft_get">, ctx: RequestContext): Promise<MailDraftView> {
    // A save already queued may be halfway: its reply created, not yet linked to the words Hachi saved. A reloaded page
    // asks while the page before it is still saving (writes run out after the page goes). Answer once it is done.
    await this.account.settled(ctx.signal);
    await this.reader.ready(ctx);
    if (p.accountID && p.accountID !== this.box.accountID) fail("NOT_FOUND");
    if (p.draftId) {
      const id = this.resolve(p.draftId);
      return (await this.load(id, ctx, this.named(id, p.draftId))).view;
    }
    const all = await this.reader.conversation(p.chatID!, ctx.signal);
    const draft = all.filter((m) => m.isDraft && this.reader.kind(m.parentFolderId!) === "drafts").sort(compareMessages).at(-1);
    if (!draft) fail("NOT_FOUND");
    return (await this.load(draft.id, ctx)).view;
  }

  delete(p: ActionParams<"email_draft_delete">, ctx: RequestContext) {
    return this.account.write(() => this.logged("discard", async () => {
      if (p.accountID !== this.box.accountID) fail("NOT_FOUND");
      const id = this.resolve(p.draftId);
      const loaded = await this.load(id, ctx, this.named(id, p.draftId));
      let deleted = loaded.m;
      await this.graph.delete(path(id), ctx.signal, versionOf(deleted)).catch(async (e) => {
        // Exchange's own change after an upload can land between the read and the delete: read again, delete once more.
        if (!versionRefused(e) || !loaded.saved?.settling?.uploads.length) throw e;
        const now = await this.load(id, ctx, loaded.view.draftId);
        await this.graph.delete(path(id), ctx.signal, versionOf(now.m));
        deleted = now.m;
      });
      this.db.transaction(() => {
        this.db.delete("draft", this.wire(id));
        forgetLengths(this.db, this.wire(id));
        this.settleLegacy(id);
      });
      this.reader.sync.remove(this.wire(id), deleted);
      return { accountID: p.accountID, draftId: p.draftId, deleted: true };
    }), ctx.signal);
  }

  save(p: Save, ctx: RequestContext) {
    return this.account.write(() => this.logged("save", async () => (await this.write(p, ctx)).view), ctx.signal);
  }

  private async write(p: Save, ctx: RequestContext, sendKey?: string): Promise<Loaded> {
    const sending = !!sendKey;
    const { signal } = ctx;
    const accountID = this.box.accountID;
    if (p.accountID && p.accountID !== accountID) fail("NOT_FOUND");
    // A new JSON createForward needs explicit recipients. Never infer them
    // from the original. An existing draft can still be edited with no To.
    if (p.forwardMessageID && !p.draftId && !p.to?.length) fail("BAD_PARAMS");
    if (p.chatID && !p.replyToMessageID && !p.forwardMessageID && !p.draftId) fail("BAD_PARAMS");
    await this.reader.ready(ctx);
    // Sending takes only the exact version the owner reviewed.
    const priorID = p.draftId ? this.resolve(p.draftId) : undefined;
    const prior = priorID ? await this.load(priorID, ctx, sending ? p.draftId : this.named(priorID, p.draftId!)) : null;
    const source = prior?.saved?.source;
    if (prior && ((p.chatID && p.chatID !== (source?.chatID ?? prior.view.chatID)) || (!!p.forwardMessageID !== !!source?.forward) ||
        (source && (!p.chatID || (p.replyToMessageID ?? p.forwardMessageID ?? source.messageID) !== source.messageID)))) fail("CONFLICT");
    const { preview, original } = await this.original({
      accountID, chatID: p.chatID, messageID: p.forwardMessageID ?? p.replyToMessageID ?? source?.messageID,
      replyAll: p.replyAll, forward: !!p.forwardMessageID,
    }, ctx);
    if (ctx.outlookVersion && preview.version !== ctx.outlookVersion) fail("CONFLICT");
    const text = p.text ?? (sending ? prior?.view.text : undefined) ?? "";
    let to = p.to ?? preview.to;
    let cc = p.cc ?? (p.to ? [] : preview.cc);
    const bcc = p.bcc ?? [];
    // The subject a draft reads back is one clean line. Write that same line, or every save looks changed.
    const subject = sanitizeLine(p.chatID ? preview.subject : p.subject ?? "", MAX_EMAIL_SUBJECT_LENGTH);
    if (sending && !to.length) fail("BAD_PARAMS");
    // New clients name the editor, not the text. Older clients lack such a
    // key: never infer ownership of an existing draft from a matching thread.
    // A successful legacy save releases the guard for a separate new draft.
    const keyed = !!(sendKey || p.outlookDraftKey);
    const creation = prior ? null : sendKey ? digest("send-draft", sendKey) : p.outlookDraftKey
      ? digest("editor", p.outlookDraftKey)
      : digest("legacy", p.chatID ?? accountID, p.forwardMessageID ?? p.replyToMessageID ?? JSON.stringify([to, cc, bcc, subject]));
    const targetVersion = digest(preview.version, p.forwardMessageID ? "forward" : p.replyAll === false ? "sender" : "all");
    const input = digest(targetVersion, JSON.stringify(p));
    const attempt = creation ? this.db.get<Creation>("creating", creation) : null;
    if (attempt) {
      if (!attempt.id) fail("UNKNOWN_OUTCOME");
      if (attempt.saved?.input === input) return this.load(attempt.id, ctx, attempt.saved.version);
      if (!keyed || attempt.retry?.target !== targetVersion) fail("CONFLICT");
    }
    // The same save again, after it stopped on a file Outlook refused: what it did then is not done twice.
    const retried = !prior && attempt?.id && attempt.retry ? this.db.get<Saved>("draft", this.wire(attempt.id)) : undefined;
    const resumed = prior ? prior.saved?.unfinished : retried?.draftId === attempt?.retry?.version ? retried?.unfinished : undefined;
    const ids = [...new Set(p.attachmentIds ?? [])];
    const uploaded = ids.map((id) => [id, this.uploads?.read(id) ?? fail("NOT_FOUND")] as const);
    const adding = uploaded.filter(([id]) => !resumed?.added.includes(id));
    const drops = new Set((p.dropFiles ?? []).filter((ref) => !resumed?.dropped.includes(ref)));
    if ([...drops].some((ref) => !prior?.view.files.some((file) => file.ref === ref))) fail("CONFLICT");
    // The limits are on the files the composer shows. Inline images belong to the body Outlook already holds.
    const kept = (prior?.files ?? (p.forwardMessageID ? original?.attachments : undefined) ?? []).filter((f) => !f.isInline && !drops.has(this.file(prior?.m.id ?? "", f).ref));
    // A kept file counts as the page counts it (MailDraftFile.size): its own length when Hachi put it there, else Graph's.
    const keptSize = (f: GraphAttachment) => lengthOf(prior?.known ?? [], f) ?? f.size ?? 0;
    // A draft read back lists the files a resumed save added. A draft not yet created (retried) is counted from the page.
    const counted = prior ? adding : uploaded;
    if (kept.length + counted.length > MAX_EMAIL_FILES || kept.reduce((s, f) => s + keptSize(f), 0) + counted.reduce((s, [, f]) => s + f.bytes.length, 0) > MAX_UPLOAD_BYTES) fail("TOO_LARGE");
    if (prior && !resumed && !adding.length && !drops.size && prior.saved && prior.view.text === text && prior.view.subject === subject &&
        same([prior.view.to, prior.view.cc, prior.view.bcc], [to, cc, bcc].map((list) => list.map((a) => a.toLowerCase())))) return prior;

    const envelopeFields = () => ({ subject, toRecipients: recipients(to), ccRecipients: recipients(cc), bccRecipients: recipients(bcc) });
    let draft = prior;
    let target = source;
    if (!draft) {
      if (attempt?.id && attempt.retry) {
        // A read of the draft as that save left it, before this save writes: Exchange's change to its uploads since is taken
        // as that save's (load, settle.ts), which a read after Hachi's own write (writingText) never does. With no record of
        // that version (its PATCH was refused), there is nothing to take, and the body holds the quote, not the editor's words.
        draft = await this.load(attempt.id, ctx, attempt.retry.version, retried?.draftId === attempt.retry.version ? undefined : text);
        // Once we attempt another PATCH the outcome may once again be unknown.
        this.db.put("creating", creation!, { id: attempt.id });
      } else {
        const method = p.forwardMessageID ? "createForward" : p.replyAll === false ? "createReply" : "createReplyAll";
        const url = original ? path(original.id) + "/" + method : "/me/messages";
        const args = !original ? { ...envelopeFields(), body: bodyWithQuote(text) }
          : p.forwardMessageID ? { toRecipients: recipients(to), comment: "" } : undefined;
        let created: GraphMessage;
        try {
          created = await this.graph.createDraft<GraphMessage>(url, args, signal, () => {
            this.account.check(signal);
            this.db.put("creating", creation!, {});
          });
        } catch (e) {
          if (refused(e)) this.db.delete("creating", creation!);
          throw e;
        }
        if (!created?.id || created.isDraft !== true) fail("UNKNOWN_OUTCOME");
        this.db.transaction(() => {
          this.db.put("creating", creation!, { id: created.id });
          if (!keyed) this.db.put("partial", this.wire(created.id), creation);
        });
        draft = await this.load(created.id, ctx, undefined, text, { m: created, reply: !!original });
        if (!original && draft.files.length) fail("CONFLICT");
        if (original && method === "createReplyAll") {
          this.account.learnOwn(droppedFrom(original, created));
          // What was approved goes as approved. A draft still being written loses the owner's own address at once.
          if (!sending && !p.to && !p.cc) ({ to, cc } = replyRecipients(this.box, original, true));
        }
        if (sending && !this.sentFrom(draft.m, preview.from)) {
          // Approved with another sender. Nobody else has seen this draft: take it back, so the next approval names the right one.
          await this.graph.delete(path(created.id), signal, versionOf(draft.m));
          this.db.transaction(() => {
            this.db.delete("creating", creation!);
            this.settleLegacy(created.id);
          });
          this.reader.sync.remove(this.wire(created.id), draft.m);
          fail("CONFLICT", refusals.approval);
        }
      }
      // A retry after a refused file writes around the quote that save kept, and that save checked a forward's files.
      if (draft.saved) target = draft.saved.source;
      else if (original) {
        target = { chatID: p.chatID!, messageID: this.wire(original.id), forward: !!p.forwardMessageID, quote: draft.m.body };
        if (p.forwardMessageID) {
          // A forward must include the original files. Reference links and unsupported types cannot disappear silently.
          const names = (files: GraphAttachment[]) => files.filter((f) => !f.isInline).map((f) => JSON.stringify([f.name, f.size])).sort();
          if (!same(names(original.attachments ?? []), names(draft.files))) fail("CONFLICT");
        }
      }
    }
    const id = draft.m.id;
    if (sending && !this.sentFrom(draft.m, preview.from)) fail("CONFLICT", refusals.sender);
    // The files Exchange may still be finishing (settle.ts): those the last save uploaded, then this save's own.
    let settling = draft.saved?.settling;
    let direct = [...draft.saved?.direct ?? []];
    const keptDirect = (files: GraphAttachment[]) => direct.filter(u => files.some(f => f.id === u.file[0]));
    /** A change found while saving: taken when it is only Exchange finishing an upload, else the CONFLICT names its parts. */
    const take = async (was: Mark, now: Loaded, own: boolean, message?: string) => {
      const mark = markOf(now.m, now.files);
      // An attachment write can advance the version. It cannot change sensitivity or scheduled delivery.
      const checkedWrite = own && !!draft?.props && !!now.props && same(draft.props, now.props);
      const verified = await directTimes(this.graph, id, was, mark, direct, checkedWrite, signal);
      if (verified) {
        direct = verified;
        this.log?.(settled(["file modified time"]));
        return;
      }
      const r = await finishing(this.graph, id, { was, now: mark, at: now.m.lastModifiedDateTime, props: now.props, settling, own }, signal);
      if (!r.taken) stale(r.parts, message);
      settling = { ...settling!, uploads: r.uploads!, left: settling!.left - 1 };
      this.log?.(settled(r.parts));
    };
    /**
     * A write Graph refused for its If-Match while an upload may be settling: the draft read again, the write made once more.
     * The first try's own log lines (files.ts attachFailure) are dropped then: they are not what became of the write.
     */
    const again = async <T>(write: (log?: (line: string) => void) => Promise<T>): Promise<T> => {
      const held: string[] = [];
      try {
        return await write((line) => held.push(line));
      } catch (e) {
        if (!versionRefused(e) || !settling?.uploads.length) throw e;
        const now = await this.load(id, ctx, undefined, text, undefined, true);
        await take(markOf(draft!.m, draft!.files), now, false);
        held.length = 0;
        draft = now;
        return await write(this.log);
      } finally {
        held.forEach((line) => this.log?.(line));
      }
    };
    if (prior || original || draft.saved) {
      const content = { ...envelopeFields(), body: bodyWithQuote(text, target?.quote) };
      let patched: GraphMessage;
      try {
        patched = await again(() => this.graph.patch<GraphMessage>(path(id), content, signal, versionOf(draft!.m)));
      } catch (e) {
        if (creation && p.outlookDraftKey && refused(e)) {
          this.db.put("creating", creation, { id, retry: { version: draft.view.draftId, target: targetVersion } });
        }
        throw e;
      }
      if (patched.id !== id) fail("CONFLICT", refusals.changed);
      const before = draft;
      draft = await this.load(id, ctx, undefined, text, undefined, !!direct.length);
      // Exchange's own change after an upload can land between the PATCH and this read too.
      const moved = !same(before.files.map(fileIdentity), draft.files.map(fileIdentity));
      if (moved || versionOf(patched) !== versionOf(draft.m)) await take(markOf(patched, before.files), draft, false, moved ? undefined : refusals.changed);
    }
    // Graph may normalize HTML and recipient casing. Each attachment write must change only the file set.
    const content = markOf(draft.m, []).parts;
    const unlike = (m: GraphMessage) => changes({ parts: content, files: [] }, markOf(m, [])).filter((part) => part !== "version");
    if (!same([draft.view.to, draft.view.cc, draft.view.bcc], [to, cc, bcc].map((list) => list.map((a) => a.toLowerCase()))) || draft.view.subject !== subject) fail("CONFLICT");
    // The files this save put on the draft, with their own lengths (lengths.ts).
    const learned: KnownLength[] = [];
    const lengths = (kept?: Settling) => [...learned.filter((l) => !kept?.uploads.some((u) => u.file[0] === l.id)), ...lengthsOf(kept?.uploads ?? [])];
    // The uploads still to watch: none once the MAPI properties differ from those read with them.
    const watched = (now: Loaded) => now.props !== undefined && settling && !same(now.props, settling.props) ? undefined
      : carried(settling, now.files, now.m.lastModifiedDateTime);
    const checked = async (removed: string | undefined, added: GraphAttachment | undefined, bytes: number, hash: string) => {
      const expected = draft!.files.filter((a) => a.id !== removed);
      const session = !!added && bySession(added);
      const fresh = await this.load(id, ctx, undefined, text, undefined, !!added || !!direct.length || !!settling?.uploads.length);
      const differ = unlike(fresh.m);
      if (differ.length) stale(differ);
      if (fresh.files.length !== expected.length + Number(!!added)) stale(["file count"]);
      const addedID = added && await verifiedUploadID(this.graph, id, added, fresh.files.filter((f) => !expected.some((e) => e.id === f.id)), signal, this.log);
      const file = added && fresh.files.find((f) => f.id === addedID);
      const others = fresh.files.filter((f) => f !== file);
      if (fileChanges(expected.map(fileIdentity), others.map(fileIdentity)).length) {
        await take(markOf(draft!.m, expected), { ...fresh, files: others }, true);
      }
      if (added && file) {
        const wrong = [file.name !== added.name && "file name", file.isInline && "file inline", !addedSize(added, file.size) && "file size"];
        if (wrong.some(Boolean)) stale(wrong.filter((w): w is string => !!w));
        learned.push({ id: file.id, name: file.name, contentType: file.contentType, listed: file.size, bytes });
        // The file time can be when the upload began. Use the later of it and the draft time.
        const times = [file.lastModifiedDateTime, fresh.m.lastModifiedDateTime].map((t) => Date.parse(t ?? "")).filter(Number.isFinite);
        const upload: Upload = { file: fileIdentity(file), bytes, sha: hash, at: times.length ? new Date(Math.max(...times)).toISOString() : "" };
        if (!session) direct.push({ ...upload, left: SETTLE_CHANGES });
        else {
          // Each upload brings its own changes to take (settle.ts SETTLE_CHANGES).
          settling = settling ? { ...settling, uploads: [...settling.uploads, upload], left: settling.left + SETTLE_CHANGES }
            : { uploads: [upload], props: fresh.props ?? null, left: SETTLE_CHANGES };
        }
      }
      return fresh;
    };
    const check = async (removed?: string, added?: GraphAttachment, bytes = 0, hash = ""): Promise<Loaded> => {
      for (let pass = 0; ; pass++) {
        try {
          return await checked(removed, added, bytes, hash);
        } catch (e) {
          // The new file as listed and as read by its ID moments apart differ: Exchange may be finishing it. All checks once more.
          if (pass || !fileSettling(e)) throw e;
        }
      }
    };
    const done: Unfinished = { ...(p.draftId ? { from: p.draftId } : {}), added: [...resumed?.added ?? []], dropped: [...resumed?.dropped ?? []] };
    try {
      for (const f of draft.files) {
        const ref = this.file(id, f).ref;
        if (!drops.has(ref)) continue;
        await again(() => this.graph.delete(path(id) + "/attachments/" + encodeURIComponent(f.id), signal, versionOf(draft!.m)));
        draft = await check(f.id);
        done.dropped.push(ref);
      }
      for (const [uploadId, f] of adding) {
        const added = await again((log) => addFile(this.graph, id, f, signal, versionOf(draft!.m), log));
        draft = await check(undefined, added, f.bytes.length, sha(f.bytes)).catch((e) => {
          this.log?.(attachFailure("check read", e));
          throw e;
        });
        done.added.push(uploadId);
      }
    } catch (e) {
      // The PATCH above gave the draft a new version the page never gets. Only a file refused outright, never a lost answer,
      // and only a draft that reads back exactly as this save left it, let the page's next save go on from that version.
      // An edit made in Outlook since still answers CONFLICT.
      if (!sending && (prior || p.outlookDraftKey) && fileNotAdded(e)) {
        const before = draft;
        await this.load(id, ctx, undefined, text, undefined, !!settling?.uploads.length).then(async (now) => {
          if (unlike(now.m).length) return;
          // Exchange may have finished an upload of this save or the last since: taken as anywhere else (settle.ts), or no.
          const was = markOf(before.m, before.files);
          // Creating an upload session can advance just the version even if its first chunk is refused.
          // A change to an existing file, however, is not this refused write's own change.
          if (!same(was.files, now.files.map(fileIdentity))) await take(was, now, false);
          this.account.check(signal);
          const watching = watched(now);
          this.db.transaction(() => {
            this.db.put("draft", this.wire(id), {
              draftId: now.view.draftId, text, ...(target ? { source: target } : {}), unfinished: done, direct: keptDirect(now.files), mark: markOf(now.m, now.files), ...(watching ? { settling: watching } : {}),
            } satisfies Saved);
            keepLengths(this.db, this.wire(id), now.files, lengths(watching));
            if (creation) this.db.put("creating", creation, { id, retry: { version: now.view.draftId, target: targetVersion } });
          });
        }).catch(() => { /* the refusal stands */ });
      }
      throw e;
    }
    this.account.check(signal);
    const watching = watched(draft);
    const saved: Saved = { draftId: draft.view.draftId, text, ...(target ? { source: target } : {}), direct: keptDirect(draft.files), mark: markOf(draft.m, draft.files), ...(watching ? { settling: watching } : {}) };
    const files = draft.files;
    this.db.transaction(() => {
      this.db.put("draft", this.wire(id), saved);
      // Kept after the send too: the sent email has the draft's immutable ID, and its chip shows the same lengths.
      keepLengths(this.db, this.wire(id), files, lengths(watching));
      if (creation && keyed) this.db.put("creating", creation, { id, saved: { version: saved.draftId, input } });
      else this.settleLegacy(id);
    });
    if (ids.length && !sending) this.uploads?.delete(ids);
    const known = knownLengths(this.db, this.wire(id));
    return { ...draft, known, view: { ...draft.view, text, files: files.filter((f) => !f.isInline).map((f) => this.file(id, f, known)),
      ...(target?.forward ? { forwardMessageID: target.messageID, forwardChatID: target.chatID } : target ? { replyToMessageID: target.messageID } : {}) }, saved };
  }

  private accepted(key: string, { fingerprint, result }: Receipt) {
    // We no longer need a Graph ID for recovery or an implicit draft for
    // retry. Keep both the idempotency receipt and the separate item guard.
    this.db.transaction(() => {
      this.db.put("sends", key, { fingerprint, result, accepted: true });
      this.db.delete("creating", digest("send-draft", key));
      this.db.delete("draft", result.pendingMessageID);
    });
  }

  private async replay(key: string, r: Receipt, fingerprint: string, ctx: RequestContext) {
    if (r.fingerprint !== fingerprint) fail("CONFLICT");
    if (r.accepted) return r.result;
    // Never infer success from disappearance, nor permission to resend from a draft still being there.
    const m = await this.graph.get<GraphMessage>(path(r.immutable) + "?$select=" + MESSAGE_FIELDS, ctx.signal).catch(() => null);
    if (m?.id !== r.immutable || m.isDraft !== false || !m.parentFolderId || this.reader.kind(m.parentFolderId) !== "sentitems") fail("UNKNOWN_OUTCOME");
    this.accepted(key, r);
    this.reader.sync.upsert(m);
    return r.result;
  }

  send(action: Send, p: Submit, ctx: RequestContext): Promise<ActionResult<"compose_email">> {
    return this.account.write(() => this.logged("send", async () => {
      if (!ctx.requestID || (!p.idempotencyKey && !p.mailDraftId)) fail("NOT_ALLOWED");
      const key = digest("send", p.idempotencyKey ?? p.mailDraftId!);
      const fingerprint = digest(action, JSON.stringify(p));
      const receipt = this.db.get<Receipt>("sends", key);
      if (receipt) return this.replay(key, receipt, fingerprint, ctx);
      const ids = p.attachmentId ? [p.attachmentId] : p.attachmentIds;
      const draft = await this.write({
        ...p, draftId: p.mailDraftId, attachmentIds: ids,
        ...(action === "forward_email" ? { forwardMessageID: p.messageID } : {}),
      }, ctx, key);
      const id = draft.m.id, wire = this.wire(id);
      const result = { accountID: this.box.accountID, chatID: draft.view.chatID, pendingMessageID: wire };
      const pending: Receipt = { result, immutable: id, fingerprint, accepted: false };
      // Revalidate after upload and reread the exact reviewed version. Only the second
      // check, inside the Graph slot immediately before submission, consumes the permit.
      await this.authorize(ctx.requestID, ctx.signal, true);
      // This read also takes a change Exchange made to the uploads since (load, settle.ts). A refused submit is not made again:
      // its permit is spent.
      const final = await this.load(id, ctx, draft.view.draftId);
      let submitting = false;
      try {
        await this.graph.submit(path(id), ctx.signal, versionOf(final.m), async (stop) => {
          await this.authorize(ctx.requestID!, stop);
          this.account.check(stop);
          // Both fences commit before the single irreversible call. A restart can lose the answer, never the fence.
          this.db.transaction(() => {
            this.db.put("sends", key, pending);
            // Keep the immutable-ID guard after acceptance. A lagging replica
            // can still show the draft to another editor with a different key.
            this.db.put("submitting", wire, true);
          });
          submitting = true;
        });
        this.accepted(key, pending);
        this.reader.sync.remove(wire);
        if (ids) this.uploads?.delete(ids);
      } catch (e) {
        if (!submitting) throw e;
        if (refused(e)) {
          this.db.transaction(() => { this.db.delete("sends", key); this.db.delete("submitting", wire); });
          throw e;
        }
        if (e instanceof SourceFailure && e.body.code === "UNKNOWN_OUTCOME") throw e;
        fail("UNKNOWN_OUTCOME");
      }
      return result;
    }), ctx.signal);
  }
}
