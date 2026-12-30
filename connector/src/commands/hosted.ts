// `j-inbox hosted run | provision | status`: the connector inside a tenant's container in Hachi's cloud
// (J_INBOX_HOSTED=1, design/cloud-hosting.md §2, schemas in protocol/src/hosting.ts).
//
//   run        the container's entrypoint: hachi-bridged and `j-inbox run`, each restarted when it exits
//   provision  stdin hostedProvisionInput: the device token (sealed), its device id and the cloud URL (config)
//   status     no stdin: the cloud link, the version
//
// The engine is hachi-bridged (bridged/), the only one (HACHI_ENGINE=bridged, config.ts hostedEngine): no
// Beeper account, so no sign-up step. Beeper Server, its sign-in (`hosted beeper`) and the server engine
// were removed on 2026-11-14. hachi-bridged's bearer is made here at each start.
//
// Self-hosted (task #293: the image on the owner's own machine, no hostd's /run/hachi): `run` makes and keeps the
// container's own data key instead of waiting for hostd's, and the connector pairs itself (hosted/self-hosted.ts).
//
// provision and status read one JSON object from stdin and write one JSON object to stdout
// (hostedCommandOutput / hostedStatusOutput), exit 0 also for an expected failure ({ok: false}). Secrets
// come only on stdin and never go to stdout, stderr, argv or env.
import { randomBytes } from "node:crypto";
import { mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { BRIDGED_NETWORKS_ENV, BRIDGED_TOKEN_ENV, CONTAINER, HOSTED_DEVICE_NAME, formatIssues, proxyHost, proxyURL, hostedCommandOutput, hostedProvisionInput, hostedStatusOutput, parse, type HostResult, type Schema } from "@j-inbox/protocol";
import { bridgedURL, hostedEngine, loadConfig, saveConfig, validateCloudURL } from "../config.ts";
import { DataKeyError, readDataKey } from "../hosted/sealed-secrets.ts";
import { dataKeyFileOf, ensureOwnDataKey, isSelfHosted } from "../hosted/self-hosted.ts";
import { realSpawn, Supervisor, type ChildSpec, type Spawn } from "../hosted/supervisor.ts";
import { pidHeldSince } from "../probe.ts";
import { readState } from "../service.ts";
import { CONNECTOR_VERSION } from "../version.ts";
import { UsageError, serviceProgram, type Ctx } from "./context.ts";

export const HOSTED_SUBCOMMANDS = ["run", "provision", "status"] as const;
export type HostedSubcommand = (typeof HOSTED_SUBCOMMANDS)[number];

const MAX_STDIN = 64 * 1024;

/**
 * After a host reboot a container may start before hostd has written its data key (hostd then writes it
 * and restarts the container): `hosted run` waits this long for the key before it gives up (exit 1).
 */
export const DATA_KEY_WAIT_MS = 60_000;
const DATA_KEY_POLL_MS = 1000;

/** Supervisor wiring that tests replace (fake children, short timings). */
export type HostedRunOverrides = { spawn?: Spawn; supervisor?: Partial<ConstructorParameters<typeof Supervisor>[0]>; dataKeyWaitMs?: number; dataKeyPollMs?: number; execve?: Execve | null };
/** process.execve: replaces this process (same pid) and does not return. */
export type Execve = (file: string, args: string[], env: Record<string, string>) => void;
/** hachi-bridged's process manager takes the children from this (bridged/internal/supervise SpecEnv). */
export const SUPERVISE_SPEC_ENV = "HACHI_SUPERVISE_SPEC";
/** Where the image keeps hachi-supervise (bridged/cmd/hachi-supervise; HACHI_SUPERVISE_BIN moves it: tests). */
export const SUPERVISE_BIN = "/usr/local/bin/hachi-supervise";
const realExecve: Execve = (file, args, env) => (process as unknown as { execve: Execve }).execve(file, args, env);
let runOverrides: HostedRunOverrides = {};
export function setHostedRunOverrides(o: HostedRunOverrides): void {
  runOverrides = o;
}

export async function hostedCommand(ctx: Ctx): Promise<number> {
  const sub = ctx.flags.subcommand as HostedSubcommand | undefined;
  if (!ctx.paths.hosted) throw new UsageError("`j-inbox hosted` runs only in Hachi's cloud container (J_INBOX_HOSTED=1).");
  if (sub === "run") return hostedRun(ctx);
  if (sub === "provision") return answer(ctx, hostedCommandOutput, () => provision(ctx));
  if (sub === "status") return answer(ctx, hostedStatusOutput, () => status(ctx));
  throw new UsageError(`Usage: j-inbox hosted ${HOSTED_SUBCOMMANDS.join("|")}`);
}

type Out = HostResult | { ok: true; connected: boolean; version: string };

/** Runs one JSON command: exactly one JSON line on stdout, valid against the contract, whatever happens. */
async function answer(ctx: Ctx, schema: Schema<unknown>, fn: () => Promise<Out>): Promise<number> {
  let out: Out;
  try {
    out = await fn();
  } catch (e) {
    // Messages here are ours (no secret is ever put in one), but keep them short. No data key yet:
    // the container is not (yet) running as it should (hostd writes the key, then restarts it).
    out = { ok: false, error: e instanceof DataKeyError ? "NOT_RUNNING" : "INTERNAL", message: String((e as Error).message ?? "failed").slice(0, 300) };
  }
  const checked = out.ok ? parse(schema, out) : parse(hostedCommandOutput, out);
  if (!checked.ok) out = { ok: false, error: "INTERNAL", message: "The connector made an answer outside the contract." };
  ctx.deps.out(JSON.stringify(out));
  return 0;
}

async function readInput<T>(ctx: Ctx, schema: Schema<T>): Promise<{ ok: true; value: T } | { ok: false; out: HostResult }> {
  const raw = await ctx.deps.readStdin();
  if (raw.length > MAX_STDIN) return { ok: false, out: { ok: false, error: "INTERNAL", message: "stdin is too large." } };
  let j: unknown;
  try {
    j = JSON.parse(raw);
  } catch {
    return { ok: false, out: { ok: false, error: "INTERNAL", message: "stdin is not one JSON object." } };
  }
  const r = parse(schema, j);
  // formatIssues names paths and rules, never the values (they may be secrets).
  if (!r.ok) return { ok: false, out: { ok: false, error: "INTERNAL", message: `stdin does not match the contract: ${formatIssues(r.issues)}`.slice(0, 300) } };
  return { ok: true, value: r.value };
}

async function provision(ctx: Ctx): Promise<HostResult> {
  const input = await readInput(ctx, hostedProvisionInput);
  if (!input.ok) return input.out;
  let cloudURL: string;
  try {
    cloudURL = validateCloudURL(input.value.cloudURL);
  } catch (e) {
    return { ok: false, error: "INTERNAL", message: (e as Error).message };
  }
  hostedEngine(ctx.deps.env); // not bridged: refused before anything is written
  mkdirSync(ctx.paths.configDir, { recursive: true, mode: 0o700 });
  await ctx.secrets.set("device-token", input.value.deviceToken);
  const config = loadConfig(ctx.paths);
  saveConfig(ctx.paths, { ...config, cloudURL, deviceID: input.value.deviceID, beeperURL: bridgedURL(ctx.deps.env), deviceName: HOSTED_DEVICE_NAME });
  ctx.audit.lifecycle("paired");
  // Legacy (protocol hostResult): `beeper: "ready"` as connectors before 2026-11-14 said it, so that a Worker
  // from before then (a rollback) goes on to building. The Fleet of today ignores it. Remove after every
  // host and tenant runs this change.
  return { ok: true, beeper: "ready" };
}

async function status(ctx: Ctx): Promise<Out> {
  // Not sent by hostd, but a stray stdin is not an error: status reads nothing.
  readDataKey(dataKeyFileOf(ctx.paths)); // no key: NOT_RUNNING, before anything else
  hostedEngine(ctx.deps.env); // an image that is not bridged: INTERNAL, saying so
  const st = readState(ctx.paths);
  const connected = !!st && pidHeldSince(st.pid, st.startedAt) && st.cloud.status === "connected";
  return { ok: true, connected, version: CONNECTOR_VERSION };
}

/** hachi-bridged's --networks: a comma list of network names (it refuses one it does not know). */
const NETWORKS_RE = /^[a-z0-9]{1,32}(,[a-z0-9]{1,32}){0,15}$/;
/** Where the image keeps hachi-bridged (HACHI_BRIDGED_BIN moves it: tests). */
export const BRIDGED_BIN = "/usr/local/bin/hachi-bridged";

type EnginePlan = { engine: ChildSpec; dataDir: string; connectorEnv: Record<string, string | undefined>; token: string; secrets: string[] };

/** Where hachi-bridged takes the proxy Messenger, Instagram, LinkedIn and X go out through (bridged/internal/bridges/proxy.go, tasks #160, #167). */
export const META_PROXY_ENV = "HACHI_META_PROXY";
/** The address hachi-bridged moves to by itself when that one dies (task #590, bridged/internal/egress). */
export const META_PROXY_BACKUP_ENV = "HACHI_META_PROXY_BACKUP";

/**
 * Task #161: the tenant's proxy, as hostd wrote it (CONTAINER.proxyFile, memory only): null when it has none.
 * One that is not a proxy URL is refused (an error naming the file, never its content). The backup (task #590,
 * CONTAINER.proxyBackupFile) is read the same way, and an empty file means there is none.
 */
export function readProxy(file: string, emptyIsNone = false): string | null {
  if (!file) return null;
  let raw: string;
  try {
    raw = readFileSync(file, "utf8");
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code === "ENOENT") return null;
    throw new Error(`the proxy at ${file} cannot be read`);
  }
  const url = raw.trim();
  if (!url && emptyIsNone) return null;
  if (!parse(proxyURL, url).ok) throw new Error(`the proxy at ${file} is not an http, https or socks5 URL with a port`);
  return url;
}

/**
 * The engine child: hachi-bridged on CONTAINER.bridgedURL's port with --data CONTAINER.bridgedDataDir and the
 * image's networks, and a bearer made now (32 random bytes) that it and the connector get in their
 * environment only: never argv, a file or a log. Its restarts keep it; a new container start makes another.
 * A setting that is not right (HACHI_ENGINE=server among them) throws.
 */
export function enginePlan(env: Record<string, string | undefined>, newToken: () => string = () => randomBytes(32).toString("base64url"), proxy: string | null = null, proxyBackup: string | null = null): EnginePlan {
  hostedEngine(env);
  const bin = env.HACHI_BRIDGED_BIN || BRIDGED_BIN;
  if (!bin.startsWith("/")) throw new Error("HACHI_BRIDGED_BIN must be an absolute path.");
  const dataDir = env.J_INBOX_BRIDGED_DATA_DIR || CONTAINER.bridgedDataDir;
  if (!dataDir.startsWith("/")) throw new Error("J_INBOX_BRIDGED_DATA_DIR must be an absolute path.");
  const networks = env[BRIDGED_NETWORKS_ENV] || "whatsapp,instagram";
  if (!NETWORKS_RE.test(networks)) throw new Error(`${BRIDGED_NETWORKS_ENV} must be a comma list of network names, e.g. whatsapp.`);
  const port = new URL(bridgedURL(env)).port || "80";
  const token = newToken();
  const withToken: Record<string, string | undefined> = { ...env, [BRIDGED_TOKEN_ENV]: token };
  // The proxy (with its password) is the host's word only: one in the image's own environment is not used.
  delete withToken[META_PROXY_ENV];
  delete withToken[META_PROXY_BACKUP_ENV];
  const proxies = { ...(proxy && { [META_PROXY_ENV]: proxy }), ...(proxy && proxyBackup && { [META_PROXY_BACKUP_ENV]: proxyBackup }) };
  return {
    engine: { name: "bridged", cmd: [bin, "--listen", `127.0.0.1:${port}`, "--data", dataDir, "--networks", networks], env: { ...withToken, ...proxies } },
    dataDir,
    connectorEnv: withToken,
    token,
    secrets: [token, ...Object.values(proxies)],
  };
}

/**
 * The container's entrypoint. Waits up to DATA_KEY_WAIT_MS for hostd's data key, then refuses to start without it.
 * Self-hosted: the container's own key, made at the first start.
 */
async function hostedRun(ctx: Ctx): Promise<number> {
  const { deps, paths } = ctx;
  const log = (line: string) => deps.out(`${new Date().toISOString()} ${line}`);
  if (isSelfHosted(paths)) {
    try {
      if (ensureOwnDataKey(paths)) log(`j-inbox hosted: self-hosted; made this inbox's data key at ${paths.ownDataKeyFile} (back it up with the rest of the volume)`);
      else log(`j-inbox hosted: self-hosted; the data key is ${paths.ownDataKeyFile}`);
    } catch (e) {
      log(`j-inbox hosted: ${(e as Error).message}`);
      return 1;
    }
    return supervise(ctx, log);
  }
  const envWait = deps.env.J_INBOX_DATA_KEY_WAIT_MS;
  if (envWait !== undefined && envWait !== "" && !(/^\d+$/.test(envWait) && Number(envWait) <= 600_000)) throw new UsageError("J_INBOX_DATA_KEY_WAIT_MS must be 0-600000.");
  const waitMs = runOverrides.dataKeyWaitMs ?? (envWait ? Number(envWait) : DATA_KEY_WAIT_MS);
  const pollMs = runOverrides.dataKeyPollMs ?? DATA_KEY_POLL_MS;
  const until = Date.now() + waitMs;
  let stopped = false;
  const offWait = deps.onSignal(() => (stopped = true));
  try {
    for (let said = false; ; ) {
      try {
        readDataKey(paths.dataKeyFile);
        if (said) log("j-inbox hosted: the data key is there now");
        break;
      } catch (e) {
        if (stopped || Date.now() >= until) {
          log(`j-inbox hosted: ${(e as Error).message}${waitMs > 0 ? ` (waited ${Math.round(waitMs / 1000)} s)` : ""}`);
          return 1;
        }
        if (!said) log(`j-inbox hosted: waiting up to ${Math.round(waitMs / 1000)} s for the data key at ${paths.dataKeyFile}`);
        said = true;
        await Bun.sleep(Math.max(1, Math.min(pollMs, until - Date.now())));
      }
    }
  } finally {
    offWait();
  }
  return supervise(ctx, log);
}

/** With the data key there: hachi-bridged and the connector, under hachi-supervise (or here). */
async function supervise(ctx: Ctx, log: (line: string) => void): Promise<number> {
  const { deps, paths } = ctx;
  let plan: EnginePlan;
  try {
    const proxy = readProxy(paths.proxyFile);
    let backup: string | null = null;
    try {
      backup = readProxy(paths.proxyBackupFile, true);
    } catch (e) {
      log(`j-inbox hosted: going without a backup proxy: ${(e as Error).message}`); // it must not be what stops an inbox
    }
    plan = enginePlan(deps.env, undefined, proxy, backup);
    if (proxy) log(`j-inbox hosted: Messenger, Instagram, LinkedIn and X go out through ${proxyHost(proxy)}`);
    if (proxy && backup) log("j-inbox hosted: they have a backup proxy");
  } catch (e) {
    log(`j-inbox hosted: ${(e as Error).message}`);
    return 1;
  }
  mkdirSync(paths.configDir, { recursive: true, mode: 0o700 });
  mkdirSync(plan.dataDir, { recursive: true, mode: 0o700 });
  // The image points HOME, TMPDIR and the XDG dirs into /data (the root file system is read-only).
  for (const k of ["HOME", "TMPDIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"]) {
    const d = deps.env[k];
    if (d && d.startsWith("/") && d.startsWith(`${CONTAINER.dataDir}/`))
      try {
        mkdirSync(d, { recursive: true, mode: 0o700 });
      } catch {}
  }
  const connector: ChildSpec = { name: "connector", cmd: serviceProgram(deps), env: plan.connectorEnv, waitsOn: [paths.secretsFile, paths.configFile] };
  // bridged: hand the children to hachi-supervise (Go, ~2 MB) instead of keeping this Bun runtime (~11 MB)
  // only to supervise. Same pid, same rules (bridged/internal/supervise). HACHI_SUPERVISOR=bun keeps this one.
  const execve = runOverrides.execve !== undefined ? runOverrides.execve : runOverrides.spawn ? null : realExecve;
  if (execve && deps.env.HACHI_SUPERVISOR !== "bun") {
    // hachi-supervise gives every child its own environment: the proxy goes to both, and out of every line.
    const spec = { children: [{ name: plan.engine.name, cmd: plan.engine.cmd }, { name: connector.name, cmd: connector.cmd, waitsOn: connector.waitsOn }], redactEnv: [BRIDGED_TOKEN_ENV, META_PROXY_ENV, ...(plan.engine.env?.[META_PROXY_BACKUP_ENV] ? [META_PROXY_BACKUP_ENV] : [])], logKeyFile: join(plan.dataDir, "log.key") };
    const env: Record<string, string> = {};
    for (const [k, v] of Object.entries(plan.engine.env ?? plan.connectorEnv)) if (v !== undefined && k !== SUPERVISE_SPEC_ENV) env[k] = v;
    env[SUPERVISE_SPEC_ENV] = JSON.stringify(spec);
    const bin = deps.env.HACHI_SUPERVISE_BIN || SUPERVISE_BIN;
    log(`j-inbox hosted ${CONNECTOR_VERSION}: handing over to hachi-supervise`);
    try {
      execve(bin, [bin], env);
      return 1; // a test's execve returns
    } catch (e) {
      log(`j-inbox hosted: hachi-supervise did not start (${(e as Error).message}); supervising here instead`);
    }
  }
  const sup = new Supervisor({
    children: [
      plan.engine,
      // `j-inbox run` exits 0 while it has nothing to do (not provisioned, revoked): it is started again
      // when provision writes these files.
      connector,
    ],
    // The bridged token is ours, not a shape redactLine knows: taken out of every child's line by value.
    // hachi-bridged's lines say who and which chat; only hachi-supervise makes codes of that, so here they are left out.
    spawn: runOverrides.spawn ?? realSpawn((l) => l.startsWith(`[${plan.engine.name}] `) || deps.out(plan.secrets.reduce((line, s) => line.split(s).join("[redacted]"), l))),
    log,
    ...runOverrides.supervisor,
  });
  let signal: string | null = null;
  const off = deps.onSignal((sig) => {
    signal ??= typeof sig === "string" ? sig : "SIGTERM";
    log(`j-inbox hosted: stopping (${signal})`);
    void sup.stop();
  });
  log(`j-inbox hosted ${CONNECTOR_VERSION}: starting hachi-bridged and the connector`);
  try {
    const code = await sup.run();
    if (signal) return signal === "SIGINT" ? 130 : 143;
    return code;
  } finally {
    off();
  }
}
