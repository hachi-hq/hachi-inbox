// Agents' email drafts mirrored into Gmail's Drafts (task #356, 2026-12-06: "agents' email drafts ... are mirrored
// into Gmail Drafts in that thread: approving in Hachi sends that draft, discarding deletes it, and if the owner sends it
// from Gmail itself Hachi sees it went out and clears the request").
//
//   - An agent's draft for a Gmail thread kept here (draft_store_set_text) is saved as a Gmail draft in that thread, a
//     reply as the owner's Send would make it (reply-all to the thread's newest email), its file on it; a newer text of the
//     same request brings the same Gmail draft up to date. In the background, one request at a time: the agent's call
//     never waits for Gmail, and a Gmail that fails leaves the draft in Hachi as before. Its earlier file comes off (task
//     #610, mirror-copy.ts: by what this computer put there); a file a person added stays, and a draft a person changed in
//     Gmail is left as it is.
//   - The request forgotten here (draft_store_delete: sent, discarded, replaced, cancelled; or the store's own 7 days) takes
//     its Gmail draft with it, unless a person changed it in Gmail or put a file on it (task #652): that one stays there, as
//     any other draft of theirs. One sent from Hachi with mailDraftId is gone already, and that is fine.
//   - Where a mirror stands (draft_store_get with `mail`): still in Drafts, or gone. Gone with an email the owner sent in
//     the thread after the mirror was made: the owner sent it from Gmail (sent), and the cloud ends the request as sent;
//     else the owner deleted it in Gmail (gone): the request stays in Hachi, now with no mirror.
// A computer with gmail-drafts.v1 does this; an older one keeps drafts in Hachi alone, as before.
import { parseGmailChatID, type StoredDraft } from "@j-inbox/protocol";
import type { DraftStore, MirrorInfo } from "../drafts.ts";
import type { UploadStore } from "../uploads.ts";
import type { GmailService } from "./service.ts";
import { MIRROR_CHECK_MS } from "./source.ts";
import type { OutgoingFile } from "./mime.ts";
import { CopySave, filePrint, markdownPrint, type CopyPuts } from "./mirror-copy.ts";

/** How long one mirror's save or check may take. */
const MIRROR_TIMEOUT_MS = 30_000;

export class DraftMirror {
  private chains = new Map<string, Promise<void>>();
  /**
   * Task #356 review: requests whose mirror the owner is sending from Hachi (send_message mailDraftId), or sent: the agent's
   * newer text never lands between the owner's last save of it and Gmail's send, nor makes a new mirror after it went.
   */
  private sending = new Set<string>();
  private checked = new Map<string, { at: number; state: "kept" | "sent" | "gone" }>();
  /** Task #652: what is on a request's Gmail draft by the save or Send on its way, which its request may not live to be told. */
  private puts = new Map<string, { draftId: string; puts: CopyPuts }>();
  private readonly now: () => number;

  constructor(private readonly o: { gmail: () => GmailService | null; drafts: DraftStore; uploads: UploadStore; now?: () => number; log?: (msg: string) => void }) {
    this.now = o.now ?? Date.now;
    o.drafts.onForget = (gone) => this.forget(gone);
  }

  private source(chatID: string) {
    const g = parseGmailChatID(chatID);
    const gmail = this.o.gmail();
    if (!g || !gmail || gmail.paused(g.email)) return null;
    const s = gmail.source(g.email);
    return s ? { s, threadId: g.threadId } : null;
  }

  /** One request's work after the one before it (its saves never cross): its own outcome. */
  private run<T>(requestId: string, work: () => Promise<T>): Promise<T> {
    const out = (this.chains.get(requestId) ?? Promise.resolve()).then(work);
    const next = out.then(
      () => {},
      () => {},
    );
    this.chains.set(requestId, next);
    void next.then(() => {
      if (this.chains.get(requestId) !== next) return;
      this.chains.delete(requestId);
      this.puts.delete(requestId);
    });
    return out;
  }

  private chain(requestId: string, work: () => Promise<void>): Promise<void> {
    return this.run(requestId, work).catch(() => {});
  }

  private filesOf(m: MirrorInfo): OutgoingFile[] {
    if (!m.attachmentId) return [];
    try {
      const f = this.o.uploads.read(m.attachmentId);
      return [{ fileName: f.fileName, mimeType: f.mimeType, bytes: f.bytes, source: m.requestId }];
    } catch {
      // Its file is not here any more: the mirror goes without it (Send in Hachi says so).
      return [];
    }
  }

  /**
   * Task #610: what is on a request's Gmail draft from here. One put there by a version that kept no list: what the request
   * has now, so ask before its text changes (remember).
   */
  private putsOf(m: MirrorInfo): CopyPuts {
    return m.mailPuts ?? { puts: m.text === undefined ? [] : [{ words: markdownPrint(m.text), files: this.filesOf(m).map(filePrint) }], old: true };
  }

  /** Before a request's instruction or text changes here (draft_store_put, draft_store_set_text). */
  remember(requestId: string): void {
    const m = this.o.drafts.mirrorOf(requestId);
    if (!m?.mailDraftId || m.mailPuts) return;
    try {
      this.o.drafts.setMailPuts(requestId, m.mailDraftId, this.putsOf(m));
    } catch {}
  }

  /** A save of a request's Gmail draft, or its owner's Send of it. */
  private copy(m: MirrorInfo, send: boolean): CopySave {
    const { requestId, mailDraftId: draftId } = m;
    if (!draftId) return new CopySave({ known: null, send });
    const keep = (puts: CopyPuts) => {
      this.o.drafts.setMailPuts(requestId, draftId, puts);
      this.puts.set(requestId, { draftId, puts });
    };
    return new CopySave({ known: this.putsOf(m), send, keep });
  }

  /**
   * Task #356 review: the owner's send of a Gmail draft (send_message mailDraftId). An agent's mirror goes after the mirror's
   * saves on their way, and none after it (update); refused, the agent's next text updates it again. Any other draft: at once.
   * `work` gets what to tell of a mirror's (task #610).
   */
  sendAs<T extends { ok: boolean }>(draftId: string, work: (copy?: CopySave) => Promise<T>): Promise<T> {
    const requestId = this.o.drafts.requestOfMirror(draftId);
    if (!requestId) return work();
    this.sending.add(requestId);
    return this.run(requestId, () => {
      const m = this.o.drafts.mirrorOf(requestId);
      return m?.mailDraftId === draftId ? work(this.copy(m, true)) : work();
    }).then(
      (r) => {
        if (!r.ok) this.sending.delete(requestId);
        return r;
      },
      (e) => {
        this.sending.delete(requestId);
        throw e;
      },
    );
  }

  /** After draft_store_set_text: the request's Gmail draft made, or brought up to its new text. */
  update(requestId: string): Promise<void> {
    return this.chain(requestId, async () => {
      const m = this.o.drafts.mirrorOf(requestId);
      if (!m?.text || this.sending.has(requestId)) return;
      const where = this.source(m.chatID);
      if (!where) return;
      const ctx = { signal: AbortSignal.timeout(MIRROR_TIMEOUT_MS) };
      const content = { threadId: where.threadId, text: m.text, files: this.filesOf(m) };
      let copy = this.copy(m, false);
      let r = await where.s.saveDraft({ ...content, ...(m.mailDraftId ? { draftId: m.mailDraftId } : {}) }, ctx, false, copy);
      if (!r.ok && r.error.code === "NOT_FOUND" && m.mailDraftId) {
        // Task #356 review: sent from Gmail meanwhile (an email of the owner's in the thread since): that is where it stands,
        // and no new mirror hides it from the cloud. Deleted in Gmail: a new one (the agent's newer text is a new draft to look at).
        const state = await where.s.mirrorState(m.mailDraftId, where.threadId, m.mailMirroredAt ?? 0, ctx).catch(() => null);
        if (state !== "gone") {
          if (state === "sent") {
            this.o.drafts.setMirror(requestId, { mailDraft: "sent" });
            this.checked.set(requestId, { at: this.now(), state });
          }
          return;
        }
        copy = this.copy({ requestId, chatID: m.chatID }, false);
        r = await where.s.saveDraft(content, ctx, false, copy);
      }
      if (!r.ok) return this.o.log?.(`gmail: an agent's draft was not mirrored into Gmail (${r.error.code})`);
      this.checked.delete(requestId);
      // Handled while it was being saved: it goes at once.
      if (!this.o.drafts.setMirror(requestId, { mailDraftId: r.data.draftId, mailMirroredAt: this.now(), mailPuts: copy.list })) await where.s.deleteCopy(r.data.draftId, copy.list, ctx);
    });
  }

  /** Before draft_store_delete, and for what the store forgets by itself: their Gmail drafts go (in the background), but those a person changed there. */
  forget(gone: readonly MirrorInfo[]): void {
    for (const m of gone) {
      this.checked.delete(m.requestId);
      this.sending.delete(m.requestId);
      if (!m.mailDraftId) continue;
      const id = m.mailDraftId;
      const where = this.source(m.chatID);
      if (!where) continue;
      // Now: its file goes with the request.
      const had = this.putsOf(m);
      void this.chain(m.requestId, async () => {
        const last = this.puts.get(m.requestId);
        const r = await where.s.deleteCopy(id, last?.draftId === id ? last.puts : had, { signal: AbortSignal.timeout(MIRROR_TIMEOUT_MS) });
        if (!r.ok) this.o.log?.(`gmail: an agent's mirrored draft was not deleted (${r.error.code})`);
      });
    }
  }

  /** draft_store_get with `mail`: each item with its mirror (mailDraftId while it is in Drafts) and where it stands. */
  async withMail(items: StoredDraft[]): Promise<StoredDraft[]> {
    return Promise.all(
      items.map(async (d): Promise<StoredDraft> => {
        const m = this.o.drafts.mirrorOf(d.requestId);
        if (!m) return d;
        if (!m.mailDraftId) return m.mailDraft ? { ...d, mailDraft: m.mailDraft } : d;
        const state = await this.stateOf(m);
        if (state === "kept") return { ...d, mailDraftId: m.mailDraftId, mailDraft: "kept" };
        if (state === null) return { ...d, mailDraftId: m.mailDraftId };
        this.o.drafts.setMirror(d.requestId, { mailDraft: state });
        return { ...d, mailDraft: state };
      }),
    );
  }

  private async stateOf(m: MirrorInfo): Promise<"kept" | "sent" | "gone" | null> {
    const seen = this.checked.get(m.requestId);
    if (seen && this.now() - seen.at < MIRROR_CHECK_MS) return seen.state;
    const where = this.source(m.chatID);
    if (!where || !m.mailDraftId) return null;
    const state = await where.s.mirrorState(m.mailDraftId, where.threadId, m.mailMirroredAt ?? 0, { signal: AbortSignal.timeout(MIRROR_TIMEOUT_MS) }).catch(() => null);
    if (state) this.checked.set(m.requestId, { at: this.now(), state });
    if (this.checked.size > 500) this.checked.delete(this.checked.keys().next().value!);
    return state;
  }

  /** Tests: every save and delete begun so far is done. */
  async settled(): Promise<void> {
    while (this.chains.size) await Promise.all([...this.chains.values()]);
  }
}
