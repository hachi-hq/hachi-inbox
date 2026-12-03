// Download lanes (2026-11-11): the room's streamed downloads (get_media, upload_store_read, get_email_html) go in
// three lanes, each with its own streams at once (MEDIA_LANES), so a flood of avatars never holds up an email's
// body. A download that finds its lane full waits in the lane's line (first come, first served) until a stream
// frees, up to its lane's waitMs, and only then is RATE_LIMITED; one that waits holds no stream. A connector
// without "media-lanes.v1" refuses a fifth stream itself: for it every lane shares MAX_CONCURRENT_MEDIA_STREAMS,
// and a freed stream goes to the email line first, then files, then avatars.
import { MAX_CONCURRENT_MEDIA_STREAMS, MAX_MEDIA_STREAMS_TOTAL, MEDIA_LANES, MEDIA_LANE_QUEUE_MAX } from "./limits.ts";

/** In the order a shared stream is given out (a connector without "media-lanes.v1"). */
export const MEDIA_LANE_NAMES = ["email", "file", "avatar"] as const;
export type MediaLane = (typeof MEDIA_LANE_NAMES)[number];

/**
 * A download's lane, from its action: whatever route streams get_email_html is in the email lane. `avatar`: the owner's
 * page said it is a picture of a person or a chat (POST /api/media `lane: "avatar"`); an agent's download is always a file.
 */
export function mediaLaneOf(action: string, o: { avatar?: boolean; agent?: boolean } = {}): MediaLane {
  if (action === "get_email_html") return "email";
  return action === "get_media" && o.avatar === true && o.agent !== true ? "avatar" : "file";
}

/** A place in a lane: `leave` (once, when the stream ends) gives the stream to the next in line. */
export type LaneTicket = { ok: true; lane: MediaLane; leave: () => void } | { ok: false; reason: "RATE_LIMITED" | "CANCELLED" };

export type MediaLanesOptions = {
  /** Asked at every start: the connector says "media-lanes.v1". Without it, one shared MAX_CONCURRENT_MEDIA_STREAMS. */
  lanes: () => boolean;
  /** Anything else a start needs (asked at every start too): room in an older connector's requests in flight. Call `pump` when it may have changed. */
  room?: () => boolean;
  /** How long one waits in each lane's line (default MEDIA_LANES' waitMs). */
  waitMs?: Partial<Record<MediaLane, number>>;
  queueMax?: number;
};

type Waiter = { start: () => void };

export class MediaLanes {
  private readonly active: Record<MediaLane, number> = { email: 0, file: 0, avatar: 0 };
  private readonly lines: Record<MediaLane, Waiter[]> = { email: [], file: [], avatar: [] };

  constructor(private readonly o: MediaLanesOptions) {}

  /** Streams running now, in all. */
  get streams(): number {
    return this.active.email + this.active.file + this.active.avatar;
  }

  /** Streams running and downloads waiting, by lane (tests, status). */
  stats(): Record<MediaLane, { streams: number; waiting: number }> {
    const one = (l: MediaLane) => ({ streams: this.active[l], waiting: this.lines[l].length });
    return { email: one("email"), file: one("file"), avatar: one("avatar") };
  }

  private canStart(lane: MediaLane): boolean {
    if (this.o.room && !this.o.room()) return false;
    if (!this.o.lanes()) return this.streams < MAX_CONCURRENT_MEDIA_STREAMS;
    return this.active[lane] < MEDIA_LANES[lane].streams && this.streams < MAX_MEDIA_STREAMS_TOTAL;
  }

  /** Someone waits who comes before a new one of `lane`: in its own line, or in any line while all share one limit. */
  private behind(lane: MediaLane): boolean {
    if (this.lines[lane].length) return true;
    return !this.o.lanes() && MEDIA_LANE_NAMES.some((l) => this.lines[l].length > 0);
  }

  /**
   * A stream in `lane`: at once if one is free (and nobody waits before it), else after a wait in the lane's line.
   * Its line full, or no stream within the lane's wait: RATE_LIMITED. `signal` aborted while it waits: CANCELLED (its place is gone).
   */
  enter(lane: MediaLane, signal?: AbortSignal): Promise<LaneTicket> {
    if (signal?.aborted) return Promise.resolve({ ok: false, reason: "CANCELLED" });
    if (!this.behind(lane) && this.canStart(lane)) return Promise.resolve(this.grant(lane));
    const line = this.lines[lane];
    if (line.length >= (this.o.queueMax ?? MEDIA_LANE_QUEUE_MAX)) return Promise.resolve({ ok: false, reason: "RATE_LIMITED" });
    return new Promise<LaneTicket>((resolve) => {
      const out = (t: LaneTicket) => {
        clearTimeout(timer);
        signal?.removeEventListener("abort", onAbort);
        const i = line.indexOf(w);
        if (i >= 0) line.splice(i, 1);
        resolve(t);
      };
      const w: Waiter = { start: () => out(this.grant(lane)) };
      const onAbort = () => out({ ok: false, reason: "CANCELLED" });
      const timer = setTimeout(() => out({ ok: false, reason: "RATE_LIMITED" }), this.o.waitMs?.[lane] ?? MEDIA_LANES[lane].waitMs);
      signal?.addEventListener("abort", onAbort, { once: true });
      line.push(w);
    });
  }

  private grant(lane: MediaLane): LaneTicket {
    this.active[lane]++;
    let left = false;
    return {
      ok: true,
      lane,
      leave: () => {
        if (left) return;
        left = true;
        this.active[lane]--;
        this.pump();
      },
    };
  }

  /** Give free streams to those waiting (each lane's first in line; with one shared limit, by MEDIA_LANE_NAMES). */
  pump(): void {
    for (;;) {
      const lane = MEDIA_LANE_NAMES.find((l) => this.lines[l].length > 0 && this.canStart(l));
      if (!lane) return;
      this.lines[lane][0]!.start();
    }
  }
}
