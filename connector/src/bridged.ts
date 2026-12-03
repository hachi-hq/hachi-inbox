// The bridged engine (hachi-bridged, bridged/): our own process running the mautrix bridges, serving the
// subset of the Beeper Desktop API this connector calls, at CONTAINER.bridgedURL with a bearer made fresh
// at each container start (HACHI_BRIDGED_TOKEN). There is no Beeper account and no sign-up: the one thing
// to wait for is GET /v1/info's `ready` (every login finished its first sync, or there are none).

/**
 * GET /v1/info answered and did not say `ready: false`. Down, an error or not JSON: not ready. An answer
 * without the field (Beeper, fake-beeper) has nothing to wait for.
 */
export async function bridgedReady(o: { url: string; token?: string | null; fetchImpl?: typeof fetch; timeoutMs?: number }): Promise<boolean> {
  const f = o.fetchImpl ?? fetch;
  try {
    const r = await f(`${o.url.replace(/\/+$/, "")}/v1/info`, { headers: o.token ? { authorization: `Bearer ${o.token}` } : {}, redirect: "manual", signal: AbortSignal.timeout(o.timeoutMs ?? 10_000) });
    if (!r.ok) return false;
    const j = (await r.json().catch(() => null)) as { ready?: unknown } | null;
    return !!j && typeof j === "object" && j.ready !== false;
  } catch {
    return false;
  }
}

/** Asks every `everyMs` until hachi-bridged is ready, or the service stops. Never throws. */
export async function waitUntilBridgedReady(o: { url: string; token?: string | null; everyMs?: number; stopped?: () => boolean; fetchImpl?: typeof fetch }): Promise<void> {
  for (;;) {
    if (o.stopped?.()) return;
    if (await bridgedReady(o)) return;
    if (o.stopped?.()) return;
    await Bun.sleep(o.everyMs ?? 2_000);
  }
}
