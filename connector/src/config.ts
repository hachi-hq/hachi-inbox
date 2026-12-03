// Where the connector keeps things, and its (secret-free) config file.
//   config  ~/.config/j-inbox/config.json      cloud URL, Beeper URL, device id and name
//   data    ~/Library/Application Support/j-inbox   idempotency journal, asset allowlist (hashes), draft store, upload store, To do store, inbox.db
//   logs    ~/Library/Logs/j-inbox              audit.jsonl (metadata only), service.log
// J_INBOX_CONFIG_DIR moves all of it, including the LaunchAgents dir, under one directory (tests).
// Hosted (J_INBOX_HOSTED=1, a tenant's container in Hachi's cloud, design/cloud-hosting.md §2): all of
// it under J_INBOX_DATA_DIR (default /data/connector), secrets sealed in secrets.enc there with the
// data key in /run/hachi/data-key, hachi-bridged at http://127.0.0.1:23375 with HACHI_BRIDGED_TOKEN (the
// only hosted engine since Beeper Server was removed, 2026-11-14). No launchd, Keychain or helper apps.
// Self-hosted (task #293: the same image on the owner's own machine, no hostd, so no /run/hachi): the data key
// is the container's own, beside J_INBOX_DATA_DIR (/data/data-key), made at its first start (hosted/self-hosted.ts).
import { chmodSync, closeSync, fsyncSync, mkdirSync, openSync, readFileSync, renameSync, writeSync } from "node:fs";
import { dirname, isAbsolute, join } from "node:path";
import { BRIDGED_TOKEN_ENV, CONTAINER, HOSTED_ENGINE_ENV, HOSTED_ENGINES, ownId, type HostedEngine } from "@j-inbox/protocol";
import { parse } from "@j-inbox/protocol";

export const DEFAULT_CLOUD_URL = "https://app.hachi.im";
export const DEFAULT_BEEPER_URL = "http://127.0.0.1:23373";
/** hachi-bridged's own port (bridged/), beside Beeper Desktop's 23373. */
export const DEFAULT_BRIDGED_URL = CONTAINER.bridgedURL;

export type Paths = {
  configDir: string;
  configFile: string;
  stateFile: string;
  dataDir: string;
  logDir: string;
  auditFile: string;
  serviceLog: string;
  launchAgentsDir: string;
  secretsFile: string;
  idempotencyFile: string;
  assetsFile: string;
  /** Names for numbers (contacts.ts): written by the helper app, which alone may read Contacts. */
  contactsFile: string;
  contactsHelperApp: string;
  /** The sign-in window for website sign-ins (signin-window.ts), installed by install.sh. */
  signinHelperApp: string;
  /** Gmail accounts this connector runs (addresses and status; the tokens are in the Keychain). */
  gmailFile: string;
  /** Draft requests' instructions and drafts (drafts.ts): kept here, never in the cloud. */
  draftsFile: string;
  /** Files being sent (uploads.ts): kept here until sent, never in the cloud. */
  uploadsDir: string;
  /** Where To do's state was kept until HAC-63 (2026-11-19): the service removes what is left of it at start. */
  todoFile: string;
  /** Gmail thread metadata for the lists (gmail/meta-cache.ts), sealed with the Keychain's `gmail-cache-key`. */
  gmailCacheFile: string;
  /** The inbox kept for sync (inbox/db.ts, "sync.v1"): the window's chats and their newest messages, and the changelog. Kept here, never in the cloud. */
  inboxFile: string;
  /** Everything lives under J_INBOX_CONFIG_DIR. */
  testMode: boolean;
  /** Hosted mode (J_INBOX_HOSTED=1): everything under J_INBOX_DATA_DIR; secretsFile is the sealed secrets.enc. */
  hosted: boolean;
  /** Hosted: the tenant's data key (32 bytes, base64url), on a memory-only mount. */
  dataKeyFile: string;
  /** Hosted, self-hosted (no hostd's mount, task #293): the container's own data key, beside the connector's directory (/data/data-key). */
  ownDataKeyFile: string;
  /** Hosted: the tenant's proxy (task #161), on the same mount; absent when it has none. */
  proxyFile: string;
};

/** Hosted mode: the connector runs in a tenant's container in Hachi's cloud (set by the image). */
export function isHosted(env: Record<string, string | undefined>): boolean {
  return env.J_INBOX_HOSTED === "1";
}

function absoluteOr(env: Record<string, string | undefined>, key: string, fallback: string): string {
  const v = env[key];
  if (v === undefined || v === "") return fallback;
  if (!isAbsolute(v)) throw new Error(`${key} must be an absolute path.`);
  return v;
}

function hostedPaths(env: Record<string, string | undefined>): Paths {
  if (env.J_INBOX_CONFIG_DIR !== undefined) throw new Error("J_INBOX_CONFIG_DIR is not used in hosted mode (J_INBOX_HOSTED=1); the connector's directory is J_INBOX_DATA_DIR.");
  const dir = absoluteOr(env, "J_INBOX_DATA_DIR", CONTAINER.connectorDir);
  const dataDir = join(dir, "data");
  const logDir = join(dir, "logs");
  // What the inbox knows is the engine's: hachi-bridged's chat ids are not Beeper's, so its inbox, To do and drafts are files
  // of their own (the switch from Beeper Server started them empty, 2026-11; no migration). Every tenant is on it now.
  const own = ".bridged";
  return {
    configDir: dir,
    configFile: join(dir, "config.json"),
    stateFile: join(dir, "state.json"),
    dataDir,
    logDir,
    auditFile: join(logDir, "audit.jsonl"),
    serviceLog: join(logDir, "service.log"),
    launchAgentsDir: join(dir, "LaunchAgents"),
    secretsFile: join(dir, "secrets.enc"),
    idempotencyFile: join(dataDir, "idempotency.json"),
    assetsFile: join(dataDir, "assets.json"),
    contactsFile: join(dataDir, "contacts.json"),
    contactsHelperApp: join(dir, "J-Inbox Contacts.app"),
    signinHelperApp: join(dir, "J-Inbox Sign-in.app"),
    gmailFile: join(dataDir, "gmail.json"),
    draftsFile: join(dataDir, `drafts${own}.json`),
    uploadsDir: join(dataDir, "uploads"),
    todoFile: join(dataDir, `todo${own}.json`),
    gmailCacheFile: join(dataDir, "gmail-cache.json"),
    inboxFile: join(dataDir, `inbox${own}.db`),
    testMode: false,
    hosted: true,
    dataKeyFile: absoluteOr(env, "J_INBOX_DATA_KEY_FILE", CONTAINER.dataKeyFile),
    ownDataKeyFile: join(dirname(dir), "data-key"),
    proxyFile: absoluteOr(env, "J_INBOX_PROXY_FILE", CONTAINER.proxyFile),
  };
}

/**
 * Hosted: the image's engine (HACHI_ENGINE): bridged (hachi-bridged), also when absent. Beeper Server
 * (server) was removed on 2026-11-14: an image that still asks for it, or anything else, is an error.
 */
export function hostedEngine(env: Record<string, string | undefined>): HostedEngine {
  const v = env[HOSTED_ENGINE_ENV];
  if (v === undefined || v === "") return "bridged";
  if (v === "server") throw new Error(`${HOSTED_ENGINE_ENV}=server (Beeper Server) is no longer supported; the image must use bridged.`);
  if (!(HOSTED_ENGINES as readonly string[]).includes(v)) throw new Error(`${HOSTED_ENGINE_ENV} must be ${HOSTED_ENGINES.join(" or ")}.`);
  return v as HostedEngine;
}

/** hachi-bridged: CONTAINER.bridgedURL, or J_INBOX_BRIDGED_URL (loopback; tests). */
export function bridgedURL(env: Record<string, string | undefined>): string {
  const v = env.J_INBOX_BRIDGED_URL;
  return v === undefined || v === "" ? DEFAULT_BRIDGED_URL : validateBeeperURL(v);
}

/**
 * hachi-bridged's bearer, from HACHI_BRIDGED_TOKEN only (`hosted run` makes a fresh one at each container
 * start and gives it to both children; it is never written down). null: not set, or not a token.
 */
export function bridgedToken(env: Record<string, string | undefined>): string | null {
  const v = env[BRIDGED_TOKEN_ENV];
  return v && /^[A-Za-z0-9._~+/=-]{16,512}$/.test(v) ? v : null;
}

export function resolvePaths(env: Record<string, string | undefined>): Paths {
  if (isHosted(env)) return hostedPaths(env);
  const override = env.J_INBOX_CONFIG_DIR;
  const home = env.HOME;
  let configDir: string, dataDir: string, logDir: string, launchAgentsDir: string;
  if (override !== undefined) {
    if (!override || !isAbsolute(override)) throw new Error("J_INBOX_CONFIG_DIR must be an absolute path.");
    configDir = override;
    dataDir = join(override, "data");
    logDir = join(override, "logs");
    launchAgentsDir = join(override, "LaunchAgents");
  } else {
    if (!home || !isAbsolute(home)) throw new Error("HOME is not set.");
    configDir = join(home, ".config", "j-inbox");
    dataDir = join(home, "Library", "Application Support", "j-inbox");
    logDir = join(home, "Library", "Logs", "j-inbox");
    launchAgentsDir = join(home, "Library", "LaunchAgents");
  }
  return {
    configDir,
    configFile: join(configDir, "config.json"),
    stateFile: join(configDir, "state.json"),
    dataDir,
    logDir,
    auditFile: join(logDir, "audit.jsonl"),
    serviceLog: join(logDir, "service.log"),
    launchAgentsDir,
    secretsFile: join(configDir, "dev-secrets.json"),
    idempotencyFile: join(dataDir, "idempotency.json"),
    assetsFile: join(dataDir, "assets.json"),
    contactsFile: join(dataDir, "contacts.json"),
    contactsHelperApp: override !== undefined ? join(override, "J-Inbox Contacts.app") : join(home!, "Applications", "J-Inbox Contacts.app"),
    signinHelperApp: override !== undefined ? join(override, "J-Inbox Sign-in.app") : join(home!, "Applications", "J-Inbox Sign-in.app"),
    gmailFile: join(dataDir, "gmail.json"),
    draftsFile: join(dataDir, "drafts.json"),
    uploadsDir: join(dataDir, "uploads"),
    todoFile: join(dataDir, "todo.json"),
    gmailCacheFile: join(dataDir, "gmail-cache.json"),
    inboxFile: join(dataDir, "inbox.db"),
    testMode: override !== undefined,
    hosted: false,
    dataKeyFile: "",
    ownDataKeyFile: "",
    proxyFile: "",
  };
}

const LOOPBACK = new Set(["127.0.0.1", "localhost", "[::1]"]);

function plainOrigin(raw: string, what: string): URL {
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    throw new Error(`${what} is not a valid URL.`);
  }
  if (u.username || u.password) throw new Error(`${what} must not contain a user name or password.`);
  if ((u.pathname !== "/" && u.pathname !== "") || u.search || u.hash) throw new Error(`${what} must be just a scheme, host and port.`);
  return u;
}

/** The Beeper API must be on this computer: the token is sent to it in clear text. */
export function validateBeeperURL(raw: string): string {
  const u = plainOrigin(raw, "The Beeper URL");
  if ((u.protocol !== "http:" && u.protocol !== "https:") || !LOOPBACK.has(u.hostname)) throw new Error("The Beeper URL must point at this computer, e.g. http://127.0.0.1:23373.");
  return u.origin;
}

export function validateCloudURL(raw: string): string {
  const u = plainOrigin(raw, "The cloud URL");
  if (u.protocol === "https:") return u.origin;
  if (u.protocol === "http:" && LOOPBACK.has(u.hostname)) return u.origin;
  throw new Error("The cloud URL must use https:// (http:// only for a local dev server on 127.0.0.1).");
}

/** desktop: Beeper Desktop; bridged: hachi-bridged (bridged/, our own bridges; no Beeper account). */
export type Engine = "desktop" | "bridged";

/** A config from before 2026-11-15 may say engine "server" (Beeper Server, since removed on the Mac too). */
export const SERVER_ENGINE_REMOVED = "Beeper Server is no longer supported (removed 2026-11-15); run `j-inbox setup` to use Beeper Desktop.";
export class ServerEngineRemovedError extends Error {
  constructor() {
    super(SERVER_ENGINE_REMOVED);
  }
}
export type Config = { cloudURL: string; beeperURL: string; deviceID?: string; deviceName?: string; engine?: Engine };
const KEYS = new Set(["cloudURL", "beeperURL", "deviceID", "deviceName", "engine"]);

function check(c: Record<string, unknown>): Config {
  for (const k of Object.keys(c)) if (!KEYS.has(k)) throw new Error(`Unknown config field "${k.slice(0, 32).replace(/[^\w-]/g, "?")}". Tokens are never stored in the config file.`);
  const out: Config = { cloudURL: validateCloudURL(String(c.cloudURL ?? DEFAULT_CLOUD_URL)), beeperURL: validateBeeperURL(String(c.beeperURL ?? DEFAULT_BEEPER_URL)) };
  if (c.deviceID !== undefined) {
    if (!parse(ownId, c.deviceID).ok) throw new Error("The config's deviceID is invalid. Run `j-inbox pair` again.");
    out.deviceID = c.deviceID as string;
  }
  if (c.deviceName !== undefined) {
    if (typeof c.deviceName !== "string" || c.deviceName.length < 1 || c.deviceName.length > 64 || /[\u0000-\u001f\u007f]/.test(c.deviceName)) throw new Error("The config's deviceName is invalid.");
    out.deviceName = c.deviceName;
  }
  if (c.engine !== undefined) {
    if (c.engine !== "desktop" && c.engine !== "bridged") throw new Error("The config's engine must be desktop or bridged.");
    out.engine = c.engine;
  }
  return out;
}

/**
 * The config file, or the defaults when there is none. A legacy engine "server" (Beeper Server) is an error
 * on a Mac (ServerEngineRemovedError), unless `dropServerEngine` (setup, which switches to Beeper Desktop):
 * then the engine and its Beeper URL are left out and the rest (cloud, pairing) is kept. Hosted, where the
 * image's engine decides and provision writes bridged, it is always left out.
 */
export function loadConfig(p: Paths, o: { dropServerEngine?: boolean } = {}): Config {
  let raw: string;
  try {
    raw = readFileSync(p.configFile, "utf8");
  } catch {
    return { cloudURL: DEFAULT_CLOUD_URL, beeperURL: DEFAULT_BEEPER_URL };
  }
  let j: unknown;
  try {
    j = JSON.parse(raw);
  } catch {
    throw new Error(`${p.configFile} is not valid JSON. Fix or delete it, then run \`j-inbox setup\`.`);
  }
  if (!j || typeof j !== "object" || Array.isArray(j)) throw new Error(`${p.configFile} is not a config object.`);
  const { v, ...rest } = j as Record<string, unknown>;
  if (v !== 1) throw new Error(`${p.configFile} has an unknown version.`);
  if (rest.engine === "server") {
    if (!p.hosted && !o.dropServerEngine) throw new ServerEngineRemovedError();
    delete rest.engine;
    delete rest.beeperURL;
  }
  return check(rest);
}

export function saveConfig(p: Paths, c: Config): void {
  const clean = check(c as Record<string, unknown>);
  writeAtomic(p.configFile, JSON.stringify({ v: 1, ...clean }, null, 2) + "\n");
}

export function writeAtomic(path: string, text: string, mode = 0o600): void {
  mkdirSync(join(path, ".."), { recursive: true, mode: 0o700 });
  const tmp = `${path}.${process.pid}.tmp`;
  const fd = openSync(tmp, "w", mode);
  try {
    writeSync(fd, text);
    fsyncSync(fd);
  } finally {
    closeSync(fd);
  }
  renameSync(tmp, path);
  chmodSync(path, mode);
}

/**
 * Google endpoints. Real Google by default; J_INBOX_GMAIL_API_URL / J_INBOX_GOOGLE_OAUTH_URL / J_INBOX_PEOPLE_API_URL may
 * point at a loopback fake, and only in test mode (J_INBOX_CONFIG_DIR set), like J_INBOX_SECRETS=file.
 */
export function googleEndpoints(env: Record<string, string | undefined>, p: Paths): { gmailURL: string; oauthURL: string; peopleURL: string } {
  const pick = (key: string, fallback: string) => {
    const v = env[key];
    if (v === undefined || v === "") return fallback;
    if (!p.testMode) throw new Error(`${key} is only allowed together with J_INBOX_CONFIG_DIR (tests and local development).`);
    const u = plainOrigin(v, key);
    if (u.protocol !== "http:" || !LOOPBACK.has(u.hostname)) throw new Error(`${key} must be a loopback http:// URL.`);
    return u.origin;
  };
  return { gmailURL: pick("J_INBOX_GMAIL_API_URL", "https://gmail.googleapis.com"), oauthURL: pick("J_INBOX_GOOGLE_OAUTH_URL", "https://oauth2.googleapis.com"), peopleURL: pick("J_INBOX_PEOPLE_API_URL", "https://people.googleapis.com") };
}

/**
 * The sign-in window's executable: J-Inbox Sign-in.app's, or J_INBOX_SIGNIN_HELPER, a stand-in (a
 * script that answers like it), only in test mode (J_INBOX_CONFIG_DIR set).
 */
export function signinHelperExecutable(env: Record<string, string | undefined>, p: Paths, inApp: (app: string) => string): string {
  const v = env.J_INBOX_SIGNIN_HELPER;
  if (v === undefined || v === "") return inApp(p.signinHelperApp);
  if (!p.testMode) throw new Error("J_INBOX_SIGNIN_HELPER is only allowed together with J_INBOX_CONFIG_DIR (tests and local development).");
  if (!isAbsolute(v)) throw new Error("J_INBOX_SIGNIN_HELPER must be an absolute path.");
  return v;
}

/** J_INBOX_GMAIL_POLL_MS (tests only, with J_INBOX_CONFIG_DIR): a shorter Gmail history poll. undefined: the default. */
export function gmailPollOverride(env: Record<string, string | undefined>, p: Paths): number | undefined {
  const v = env.J_INBOX_GMAIL_POLL_MS;
  if (v === undefined || v === "") return undefined;
  if (!p.testMode) throw new Error("J_INBOX_GMAIL_POLL_MS is only allowed together with J_INBOX_CONFIG_DIR (tests and local development).");
  const n = Number(v);
  if (!Number.isInteger(n) || n < 200 || n > 600_000) throw new Error("J_INBOX_GMAIL_POLL_MS must be 200-600000.");
  return n;
}
