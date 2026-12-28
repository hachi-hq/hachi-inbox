// Hosting (task #6, contract: design/cloud-hosting.md):
// the connector runs in the cloud, one container per user (a "tenant") on servers we run. Three
// interfaces, all here so the three lanes build against one contract:
//
// 1. hostd <-> Fleet DO (wss://<app>/fleet/connect). One hostd per server dials out (the server takes
//    no inbound connections), authenticates with its host token, says hello, and keeps reporting. The
//    Fleet DO keeps each host's manifest (the tenants it should run) and sends it whole; hostd converges
//    to it, so a lost, repeated or half-done instruction is fixed by the next manifest. One-shot work
//    (provision a new tenant, a restart, a remove) goes as a request with an id and gets a result.
// 2. hostd -> the tenant's container: `j-inbox hosted <command>` run inside it, one JSON object in on
//    stdin, one JSON object out on stdout. Secrets travel only on stdin: never argv, env or logs.
//    What connects the chats lives behind these commands, in the image, not in hostd or the Fleet.
// 3. The page -> the Worker (HOSTING_PATHS): start, then status. The page never sees a host, a tenant
//    or a container; it sees one HostedStatus.
//
// Every cloud inbox runs hachi-bridged (bridged/: our own bridges in the container, HACHI_ENGINE=bridged).
// There is no Beeper account and no sign-up step: a provisioned tenant goes straight to building, then
// ready. Beeper Server, the cloud's Beeper sign-up and its code by mail were removed (2026-11-14). What is
// left of them below is one legacy field that older hosts and tenants still send, marked where it is.
//
// Privacy: hostd never learns who a tenant is (a tenantID is random, mapped to its owner only in the
// Fleet DO). A device token passes through memory once and is kept only sealed in its tenant.
import { array, boolean, discriminated, enumOf, httpUrl, integer, isoDateTime, literal, nullable, object, optional, string, type Infer } from "./schema.ts";
import { ownId, versionString } from "./model.ts";
import { DEVICE_TOKEN_RE, type DeviceKind } from "./pairing.ts";

// ---------- identifiers ----------

export const hostID = string({ min: 14, max: 14, pattern: /^h_[a-z0-9]{12}$/, format: "host-id" });
export const tenantID = string({ min: 24, max: 24, pattern: /^t_[A-Za-z0-9_-]{22}$/, format: "tenant-id" });
/** The secret a hostd dials in with. The cloud keeps only its hash, like a device token. */
export const HOST_TOKEN_RE = /^hst_[A-Za-z0-9_-]{43}$/;
export const hostToken = string({ min: 47, max: 47, pattern: HOST_TOKEN_RE, format: "host-token" });
/**
 * A container image, pinned by digest: what runs is exactly what was tested. The registry may have a
 * port (a host's own registry on localhost:5000, phase 1's one server; a shared registry later).
 */
export const imageRef = string({ min: 20, max: 300, pattern: /^[a-z0-9][a-z0-9.-]*(:[0-9]{1,5})?(\/[a-z0-9._-]+)+(:[A-Za-z0-9._-]+)?@sha256:[a-f0-9]{64}$/, format: "image-ref" });
export const requestID = string({ min: 8, max: 40, pattern: /^rq_[A-Za-z0-9]+$/, format: "request-id" });
/** A tenant's data key: 32 random bytes, base64url, made with the tenant and kept by the Fleet (no master key); a host holds only its own tenants' keys, in memory. */
export const dataKey = string({ min: 43, max: 43, pattern: /^[A-Za-z0-9_-]{43}$/, format: "data-key" });
/**
 * Task #161: the proxy a tenant's strict networks (Messenger, Instagram) go out through: http, https or socks5,
 * a host and port, and its user and password (a secret: it goes the data key's way, never to a log or a page).
 */
export const proxyURL = string({
  min: 12,
  max: 512,
  pattern: /^(https?|socks5h?):\/\/([A-Za-z0-9._~%!$&'()*+,;=-]+(:[A-Za-z0-9._~%!$&'()*+,;=-]*)?@)?[A-Za-z0-9.-]{1,253}:[0-9]{1,5}\/?$/,
  format: "proxy-url",
});
/** An operator's name for one proxy address in the Fleet's pool, e.g. ca-1. */
export const proxyID = string({ min: 1, max: 32, pattern: /^[a-z0-9][a-z0-9-]{0,31}$/, format: "proxy-id" });
/** A country as ISO 3166-1 alpha-2 (CA, US, DE). */
export const countryCode = string({ min: 2, max: 2, pattern: /^[A-Z]{2}$/, format: "country" });
/** A tenant's proxy setting revision (task #167): the Fleet's proxy_set_at, ms since 1970. */
export const proxyRev = integer({ min: 1, max: 9_007_199_254_740_991 });
/** The first hostd that takes manifestTenant.proxy and .proxyRev (an older one refuses the whole manifest: strict schema). 0.2.0 took proxy only. */
export const TENANT_PROXY_HOSTD_VERSION = "0.2.1";
/**
 * Task #170: the first hostd that checks its tenants' proxies (proxyCheck, in its reports). The Fleet says it takes
 * them in its welcome (`proxyChecks`) only to a hostd this new or newer; hostd sends them only after that welcome.
 */
export const PROXY_CHECKS_HOSTD_VERSION = "0.2.2";
/** Task #590: the first hostd that takes manifestTenant.proxyBackup (an older one refuses the whole manifest: strict schema). */
export const PROXY_BACKUP_HOSTD_VERSION = "0.2.6";
/** A proxy URL without its user and password: what a page or a log may show. */
export function proxyHost(url: string): string {
  const m = /^([a-z0-9]+):\/\/(?:[^@/]*@)?([^/]+)\/?$/.exec(url);
  return m ? `${m[1]}://${m[2]}` : "invalid";
}

/** The device row the cloud makes for a tenant's connector (pairing's approve makes one per Mac). A cloud from before device kinds (task #293) is told by it. */
export const HOSTED_DEVICE_NAME = "Hachi Cloud";
/** Task #293: the device's kind (pairing.ts DEVICE_KINDS) as the cloud says it, or, from a cloud before kinds, by its name. */
export function deviceKindOf(d: { name: string; kind?: DeviceKind } | null | undefined): DeviceKind | null {
  return d ? (d.kind ?? (d.name === HOSTED_DEVICE_NAME ? "hosted" : "mac")) : null;
}

// ---------- self-hosted (task #293): the same image on the owner's own machine ----------

/** The name a self-hosted inbox pairs with when it is not told its computer's (connector hosted/self-hosted.ts selfHostedDeviceName); the owner sees it where a paired computer's name shows. Nothing tells a self-hosted inbox by this name: its kind does. */
export const SELF_HOSTED_DEVICE_NAME = "Self-hosted inbox";
/** The cloud a self-hosted inbox pairs with and connects to (absent: production's, https://app.hachi.im). */
export const CLOUD_URL_ENV = "HACHI_CLOUD_URL";
/**
 * The oldest connector this cloud supports (the Worker's CONNECTOR_MIN_VERSION raises it): /api/me says it, and a
 * self-hosted inbox older than it gets "update your inbox" on the page. A connector says the version it was built as
 * (connector/src/version.ts); versions compare as x.y.z (model.ts versionAtLeast).
 */
export const MIN_CONNECTOR_VERSION = "0.3.1";
/**
 * Task #414: the oldest connector a self-hosted inbox (its owner's Mac app, Linux install or Docker container) may run, above
 * MIN_CONNECTOR_VERSION: /api/me says the later of the two for such a device, so the page asks its owner to update. 0.3.4
 * (the Mac app and Linux, 2026-12-08) is the first whose X sign-in through the iPhone finishes (X's guest cookies, #689; its
 * account ID, #720). Hachi's cloud inboxes keep MIN_CONNECTOR_VERSION: we update those ourselves.
 */
export const MIN_SELF_HOSTED_CONNECTOR_VERSION = "0.3.4";

// ---------- limits ----------

/** hostd reports this often; a host silent for HOST_SILENT_ALERT_MS is reported to us. */
export const HOST_REPORT_INTERVAL_MS = 30_000;
export const HOST_SILENT_ALERT_MS = 120_000;
/** Phase 2 (design §5, §6): backups run nightly; none succeeding this long is an alert. */
export const BACKUP_ALERT_MS = 36 * 3_600_000;
/** A tenant whose connector is not connected to its Room this long (while its container runs) is an alert (task #145: 1 min, was 5). */
export const TENANT_OFFLINE_ALERT_MS = 60_000;
/** Task #145: a chat account in a broken status (BROKEN_ACCOUNT_STATUSES) this long, its connector online, is an alert. */
export const APP_BROKEN_ALERT_MS = 60_000;
/** Subkeys hostd derives from a tenant's data key: HKDF-SHA256(key bytes, salt HOSTING_KDF_SALT, info), 32 bytes. */
export const HOSTING_KDF_SALT = "hachi-tenant";
export const HOSTING_KDF_INFO = { fscrypt: "fscrypt v1", backup: "restic v1" } as const;
export const MAX_TENANTS_PER_HOST = 500;
/**
 * Memory a tenant's container may use. With hachi-bridged in place of Beeper Server (measured 2026-11-12):
 * a team member's account (about 4,000 chats, five chat apps, two Gmail accounts) 160 MB, peak 212 MB; small
 * accounts about 60 MB. 512 MB leaves room above the peak (was 1 GB with Beeper Server, peak about 600 MB).
 */
export const DEFAULT_TENANT_MEMORY_MB = 512;
/**
 * The share of its memory limit a tenant counts for when the Fleet places tenants and sums what a host
 * has committed (2026-11-12): 512 MB inboxes count 256 MB, about 55 on a 16 GB host. Even all of
 * them at the highest measured inbox (212 MB) fit; hostd starts containers apart (TENANT_START_GAP_MS)
 * so a release does not peak them all at once, and Grafana alerts at 70% host memory.
 */
export const TENANT_PLACEMENT_SHARE = 0.5;
/** The memory a tenant with this limit counts for on its host. */
export const placementMB = (memoryMB: number) => Math.ceil(memoryMB * TENANT_PLACEMENT_SHARE);
export const MIN_TENANT_MEMORY_MB = 256;
export const MAX_TENANT_MEMORY_MB = 4096;
/** The Fleet asks us for another host once this share of all hosts' usable memory is committed. */
export const FLEET_COMMIT_ALERT_RATIO = 0.7;
/** A request (a provision, a restart, a remove) that takes longer fails; the page may retry it. */
export const HOST_REQUEST_TIMEOUT_MS = 60_000;

export const HOSTING_CLOSE_CODES = {
  BAD_FRAME: 4400,
  UNAUTHENTICATED: 4401,
  /** The host token was revoked (a server we no longer trust): stop, do not reconnect. */
  REVOKED: 4403,
  HELLO_TIMEOUT: 4408,
  /** Another hostd connected with this host's token; this one stops. */
  REPLACED: 4409,
  /** hostd is older than the Fleet accepts: update, then reconnect. */
  TOO_OLD: 4426,
} as const;
/** Close codes after which hostd stops instead of reconnecting. */
export const HOSTING_NO_RECONNECT = new Set<number>([HOSTING_CLOSE_CODES.UNAUTHENTICATED, HOSTING_CLOSE_CODES.REVOKED, HOSTING_CLOSE_CODES.REPLACED, HOSTING_CLOSE_CODES.TOO_OLD]);

export const HOSTING_PATHS = {
  /** WebSocket: hostd dials in, `Authorization: Bearer <hostToken>`. */
  fleetConnect: "/fleet/connect",
  /** The page (signed in): GET the sign-up status. */
  status: "/api/hosted/status",
  /** POST {}: start (allocate a tenant on a host, provision it). Safe to repeat. */
  start: "/api/hosted/start",
  /** POST {app}: before a chat app's sign-in on a cloud inbox, its proxy address (task #167). Safe to repeat. */
  proxy: "/api/hosted/proxy",
} as const;

// ---------- tenants on a host ----------

export const runtimeName = enumOf(["runsc", "runc"] as const);
export type RuntimeName = Infer<typeof runtimeName>;

/** One tenant a host should run. The manifest carries no identity and no long-lived secret. */
export const manifestTenant = object({
  tenantID,
  image: imageRef,
  memoryMB: integer({ min: MIN_TENANT_MEMORY_MB, max: MAX_TENANT_MEMORY_MB }),
  /** runsc (gVisor) unless the host proved it cannot run the image there. */
  runtime: runtimeName,
  /** running: keep it up. stopped: keep its data, stop it (moving away, suspended). */
  desired: enumOf(["running", "stopped"] as const),
  /** Written to the container's memory-only /run/hachi at every start; never to disk. */
  dataKey,
  /** Task #161: written like dataKey (CONTAINER.proxyFile); absent: straight from the host. Only to a hostd of TENANT_PROXY_HOSTD_VERSION or newer. */
  proxy: optional(proxyURL),
  /**
   * Task #167: the revision of the tenant's proxy setting (the Fleet's proxy_set_at, ms): new on every give,
   * removal and URL change, with or without `proxy` (a removal has a rev and no proxy). Not a secret. Only to a
   * hostd of TENANT_PROXY_HOSTD_VERSION or newer, which reports back the rev its running container started with.
   */
  proxyRev: optional(proxyRev),
  /**
   * Task #590: the address its inbox moves to by itself when `proxy` dies, written like it (CONTAINER.proxyBackupFile). A new,
   * changed or removed one has no rev and restarts nothing: the container reads it at its next start. Only to a hostd of
   * PROXY_BACKUP_HOSTD_VERSION or newer.
   */
  proxyBackup: optional(proxyURL),
});
export type ManifestTenant = Infer<typeof manifestTenant>;

export const tenantState = enumOf(["starting", "running", "restarting", "stopped", "failed", "missing"] as const);
export type TenantState = Infer<typeof tenantState>;

export const tenantReport = object({
  tenantID,
  state: tenantState,
  image: nullable(imageRef),
  /** Resident memory now, as the container's cgroup counts it. */
  memoryMB: integer({ min: 0, max: 1_000_000 }),
  restarts: integer({ min: 0, max: 1_000_000_000 }),
  startedAt: nullable(isoDateTime()),
  /** Phase 2: the tenant's directory is fscrypt-encrypted (design §4). Absent: an older hostd. */
  encrypted: optional(boolean()),
  /** Phase 2: the last backup that succeeded (design §5). null: none yet. Absent: an older hostd. */
  lastBackupAt: optional(nullable(isoDateTime())),
  /**
   * Task #167: the proxy setting the running container started with (its connector reads the proxy at start
   * only): the manifest's proxyRev when the container started after hostd wrote it, null while it has not
   * (pending, stopped, not running). Only for a tenant whose manifest had a proxyRev (an older Worker never sees it).
   */
  proxyRev: optional(nullable(proxyRev)),
});
export type TenantReport = Infer<typeof tenantReport>;

const hostStats = object({
  memTotalMB: integer({ min: 0, max: 100_000_000 }),
  /** What the host keeps for itself (system, Docker, hostd): never given to tenants. */
  memReservedMB: integer({ min: 0, max: 100_000_000 }),
  memUsedMB: integer({ min: 0, max: 100_000_000 }),
  diskFreeMB: integer({ min: 0, max: 1_000_000_000 }),
  /** The 1-minute load average in hundredths (1.25 is 125). */
  load1: integer({ min: 0, max: 1_000_000 }),
});
export type HostStats = Infer<typeof hostStats>;

// ---------- requests (Fleet -> hostd) and what they carry into the container ----------

/**
 * Where a Beeper sign-up stood (Beeper Server's states). Only the legacy `beeper` of hostResult and
 * hostedStatusOutput below reads it: an image from before 2026-11-14 answers `ready` there. Remove it with them.
 */
export const beeperSetupState = enumOf(["needs_email", "code_sent", "invalid_code", "needs_account", "preparing", "needs_recovery_key", "invalid_recovery_key", "ready"] as const);
export type BeeperSetupState = Infer<typeof beeperSetupState>;

export const hostRequest = discriminated("op", {
  /** A new tenant: create its data, write its connector's device token (inside, encrypted with its data key). Then the manifest runs it. */
  provision: object({ op: literal("provision"), id: requestID, tenantID, deviceID: ownId, deviceToken: string({ min: 47, max: 47, pattern: DEVICE_TOKEN_RE, format: "device-token" }), cloudURL: httpUrl() }),
  restart: object({ op: literal("restart"), id: requestID, tenantID }),
  /**
   * Stop it and delete its container and data. Only after the owner deleted the account (or we moved it).
   * purgeBackups (an account deleted on request): first every snapshot in its backup repository is
   * forgotten and pruned; if that fails, nothing is removed. The ok answer then says backups: purged (or
   * none: no repository, or backups off on this host). An older hostd refuses the field (strict schema).
   */
  remove: object({ op: literal("remove"), id: requestID, tenantID, purgeBackups: optional(literal(true)) }),
});
export type HostRequest = Infer<typeof hostRequest>;

export const hostRequestError = enumOf(["UNKNOWN_TENANT", "NOT_RUNNING", "TIMEOUT", "RATE_LIMITED", "INTERNAL"] as const);

export const hostResult = discriminated("ok", {
  true: object({
    ok: literal(true),
    /**
     * Legacy, ignored by the Fleet: connectors from before 2026-11-14 (image 0.6.1 and older) answer
     * provision with `beeper: "ready"`, and this one still does, so that a Worker from before this change
     * (a rollback) goes on to building. Remove after every host and tenant runs this change.
     */
    beeper: optional(beeperSetupState),
    /** Only in the answer to a remove with purgeBackups (HostRequest above). */
    backups: optional(enumOf(["purged", "none"] as const)),
  }),
  false: object({ ok: literal(false), error: hostRequestError, message: optional(string({ max: 300 })) }),
});
export type HostResult = Infer<typeof hostResult>;

/**
 * Task #170: one proxy as a host saw it, through the proxy: whether it answered, where it comes out (exit IP and its
 * country, from ipinfo.io) and the exit IP's registry country (RDAP, the record Facebook places a login by).
 * `proxy` is scheme://host:port only (proxyHost): never its user or password. `error`: a short reason when not ok.
 */
export const proxyCheck = object({
  proxy: string({ min: 10, max: 300, pattern: /^(https?|socks5h?):\/\/[A-Za-z0-9.-]{1,253}:[0-9]{1,5}$/, format: "proxy-host" }),
  ok: boolean(),
  exitIP: nullable(string({ min: 3, max: 45, pattern: /^[0-9A-Fa-f:.]+$/, format: "ip" })),
  exitCountry: nullable(countryCode),
  registryCountry: nullable(countryCode),
  at: isoDateTime(),
  error: optional(enumOf(["no_answer", "bad_answer", "no_registry"] as const)),
});
export type ProxyCheck = Infer<typeof proxyCheck>;
/** Most proxies one host reports (its tenants' distinct addresses). */
export const MAX_PROXY_CHECKS = 32;

// ---------- the Fleet socket's frames ----------

export const hostFrame = discriminated("type", {
  hello: object({
    type: literal("hello"),
    hostID,
    hostdVersion: versionString,
    arch: enumOf(["arm64", "x64"] as const),
    runtimes: array(runtimeName, { min: 1, max: 2 }),
    stats: hostStats,
    tenants: array(tenantReport, { max: MAX_TENANTS_PER_HOST }),
  }),
  report: object({
    type: literal("report"),
    at: isoDateTime(),
    stats: hostStats,
    tenants: array(tenantReport, { max: MAX_TENANTS_PER_HOST }),
    /** Task #170: the last check of each proxy its tenants use; only after a welcome with proxyChecks. */
    proxies: optional(array(proxyCheck, { max: MAX_PROXY_CHECKS })),
  }),
  result: object({ type: literal("result"), id: requestID, result: hostResult }),
  ping: object({ type: literal("ping") }),
});
export type HostFrame = Infer<typeof hostFrame>;

export const fleetFrame = discriminated("type", {
  welcome: object({
    type: literal("welcome"),
    hostID,
    reportIntervalMs: integer({ min: 1_000, max: 600_000 }),
    /** Task #170: the Fleet takes report.proxies (sent only to hostd PROXY_CHECKS_HOSTD_VERSION or newer). */
    proxyChecks: optional(boolean()),
  }),
  /** The whole manifest, every time (version increases). hostd starts what is missing, stops what is not listed or stopped, replaces a different image. */
  manifest: object({ type: literal("manifest"), version: integer({ min: 1, max: Number.MAX_SAFE_INTEGER }), tenants: array(manifestTenant, { max: MAX_TENANTS_PER_HOST }) }),
  request: object({ type: literal("request"), request: hostRequest }),
  pong: object({ type: literal("pong") }),
});
export type FleetFrame = Infer<typeof fleetFrame>;

// ---------- inside the container: `j-inbox hosted <command>` ----------

/** Paths and names inside a tenant's container (the image and hostd both keep to them). */
export const CONTAINER = {
  /** The tenant's data, persistent, encrypted at rest. */
  dataDir: "/data",
  connectorDir: "/data/connector",
  /** Memory only (tmpfs), written by hostd at each start. Not there at all: a self-hosted container (task #293). */
  runDir: "/run/hachi",
  dataKeyFile: "/run/hachi/data-key",
  /** Task #293: a self-hosted container's own data key, made by `hosted run` on its first start (no hostd to keep one). */
  ownDataKeyFile: "/data/data-key",
  /** Task #161: the tenant's proxy (manifestTenant.proxy), when it has one. */
  proxyFile: "/run/hachi/proxy",
  /** Task #590: the address that takes over when that one dies, written the same way, when it has one. */
  proxyBackupFile: "/run/hachi/proxy-backup",
  /** hachi-bridged (bridged/): our own bridges, serving the Beeper API's subset the connector calls, inside the container only. */
  bridgedURL: "http://127.0.0.1:23375",
  /** hachi-bridged's --data: its store.db, the networks' databases, media, cache, LOCK. */
  bridgedDataDir: "/data/bridged",
  /** The entrypoint: runs hachi-bridged and the connector, restarts whichever exits. */
  entrypoint: ["j-inbox", "hosted", "run"],
} as const;

/**
 * What connects a tenant's chats (the image's HACHI_ENGINE): hachi-bridged, the mautrix bridges in our own
 * process, with no Beeper account. The only engine since Beeper Server was removed (2026-11-14).
 */
export const HOSTED_ENGINES = ["bridged"] as const;
export type HostedEngine = (typeof HOSTED_ENGINES)[number];
/** The image's engine (HACHI_ENGINE). Absent: bridged; anything else (server) is refused. */
export const HOSTED_ENGINE_ENV = "HACHI_ENGINE";
/** The secret the connector and hachi-bridged share: made fresh at each container start by `hosted run`, given to both children in their environment only. */
export const BRIDGED_TOKEN_ENV = "HACHI_BRIDGED_TOKEN";
/** hachi-bridged's --networks (a comma list), from the image; default whatsapp,instagram. */
export const BRIDGED_NETWORKS_ENV = "HACHI_BRIDGED_NETWORKS";

export const hostedCommand = enumOf(["provision", "status"] as const);
export type HostedCommand = Infer<typeof hostedCommand>;

/** stdin of `j-inbox hosted provision` (once, before the first run). */
/** deviceID: the device row the token belongs to; the Room refuses a hello whose deviceID is not the token's. */
export const hostedProvisionInput = object({ deviceID: ownId, deviceToken: string({ min: 47, max: 47, pattern: DEVICE_TOKEN_RE, format: "device-token" }), cloudURL: httpUrl() });
/** stdout of every hosted command. */
export const hostedCommandOutput = hostResult;

/** stdout of `j-inbox hosted status` (also what hostd learns about a running tenant beyond its cgroup). */
export const hostedStatusOutput = object({
  ok: literal(true),
  /**
   * Legacy: connectors from before 2026-11-14 (image 0.6.1 and older) send `beeper: "ready"`; this one does
   * not (hostd never runs `hosted status`). Remove after every tenant runs this change.
   */
  beeper: optional(beeperSetupState),
  /** The connector's own link to the cloud. */
  connected: boolean(),
  version: versionString,
});

// ---------- the page <-> the Worker ----------

/**
 * Everything the page knows about its cloud inbox. The page shows one screen per state:
 * none (offer to start), preparing (a moment: the cloud makes room and provisions), then the first build
 * (its progress comes from the connector as today), then ready. failed: something on our side; retry.
 */
export const hostedPhase = enumOf(["none", "preparing", "building", "ready", "failed"] as const);
export type HostedPhase = Infer<typeof hostedPhase>;

export const hostedStatus = object({
  phase: hostedPhase,
  /** This account also has a paired computer (a Mac connector): starting moves the inbox to the cloud and stops it there. */
  replacesComputer: optional(boolean()),
});
export type HostedStatus = Infer<typeof hostedStatus>;

export const hostedStartBody = object({ replaceComputer: optional(boolean()) });

/**
 * Task #167: the chat apps whose sign-in needs the inbox's proxy address first, for every plan (Meta, LinkedIn and X
 * place a sign-in by its IP address and check it again later; they go out through it, hachi-bridged). A paid account gets one before any chat app's first sign-in.
 */
export const PROXIED_CHAT_APPS: readonly string[] = ["messenger", "instagram", "linkedin", "x"];
/** Where an account goes out when the pool has no address in its country, nor in its region (PROXY_REGION_COUNTRY). */
export const PROXY_FALLBACK_COUNTRY = "US";
/**
 * Task #197 (2026-11-26: reliability first): an owner's country (ISO 3166-1, two letters) -> the country of its
 * region's address, asked after its own country and before PROXY_FALLBACK_COUNTRY. A login from a neighbouring country is
 * re-checked less often than one from another continent (hachi's research, 2026-11-26). Europe -> Germany; East and
 * Southeast Asia -> Japan (2026-11-26: a Japanese home provider, not Singapore's backbone one). A country
 * not listed goes from its own country straight to the fallback.
 */
const PROXY_REGIONS: Readonly<Record<string, readonly string[]>> = {
  DE: [
    "AD", "AL", "AT", "BA", "BE", "BG", "CH", "CY", "CZ", "DK", "EE", "ES", "FI", "FO", "FR", "GB", "GG", "GI", "GR", "HR",
    "HU", "IE", "IM", "IS", "IT", "JE", "LI", "LT", "LU", "LV", "MC", "MD", "ME", "MK", "MT", "NL", "NO", "PL", "PT", "RO",
    "RS", "SE", "SI", "SK", "SM", "UA", "VA", "XK",
  ],
  JP: ["BN", "CN", "HK", "ID", "KH", "KR", "LA", "MM", "MN", "MO", "MY", "PH", "SG", "TH", "TL", "TW", "VN"],
};
export const PROXY_REGION_COUNTRY: Readonly<Record<string, string>> = Object.freeze(
  Object.fromEntries(Object.entries(PROXY_REGIONS).flatMap(([to, from]) => from.map((c) => [c, to]))),
);
export const hostedProxyBody = object({ app: string({ min: 1, max: 32, pattern: /^[a-z0-9]+$/, format: "chat-app" }) });
/**
 * set: an address was given now (its inbox restarts once: `restarting`; wait until it is connected again before the
 * sign-in starts); kept: it had one (never moved); none: none needed (not a cloud inbox in use, an app that does not
 * need one, or an account already signed in straight to one of these apps, which is not moved); unavailable: one is
 * needed and cannot be given now (no address free, a host too old): the sign-in does not start. `restarting` with none:
 * not known yet whether the account is signed in to one of these apps (its inbox has not said): wait and ask again.
 */
export const hostedProxy = object({ proxy: enumOf(["set", "kept", "none", "unavailable"] as const), restarting: boolean() });
export type HostedProxy = Infer<typeof hostedProxy>;
