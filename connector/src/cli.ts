#!/usr/bin/env bun
// j-inbox: the J-Inbox connector CLI.
import { AuditLog } from "./audit.ts";
import { resolvePaths } from "./config.ts";
import { CONNECTOR_VERSION } from "./version.ts";
import { UsageError, secretStore, type CliDeps, type Ctx, type Flags } from "./commands/context.ts";
import { logsCommand } from "./commands/logs.ts";
import { runCommand } from "./commands/run.ts";
import { HOSTED_SUBCOMMANDS, hostedCommand } from "./commands/hosted.ts";

export type { CliDeps } from "./commands/context.ts";

type FlagSpec = Record<string, "bool" | "string">;
type Command = {
  summary: string;
  flags: FlagSpec;
  run: (ctx: Ctx) => Promise<number>;
  /** Its one positional argument (flags.subcommand). */
  subcommands?: readonly string[];
  /** Only in hosted mode: left out of the help. */
  hostedOnly?: boolean;
};

const COMMANDS: Record<string, Command> = {
  run: { summary: "Run the connector in the foreground", flags: {}, run: runCommand },
  logs: { summary: "Recent operations (metadata only: what, when, ok/error)", flags: { n: "string", service: "bool" }, run: logsCommand },
  hosted: { summary: "In Hachi's cloud container: run | provision | status (JSON on stdin and stdout)", flags: {}, run: hostedCommand, subcommands: HOSTED_SUBCOMMANDS, hostedOnly: true },
};

const GLOBAL: FlagSpec = { json: "bool", help: "bool", version: "bool", "config-dir": "string" };
const SHORT: Record<string, string> = { h: "help", v: "version", n: "n" };

function usage(): string {
  const lines = [
    `j-inbox ${CONNECTOR_VERSION}: links a Hachi inbox to your account (source available, FSL-1.1-ALv2).`,
    "",
    "Usage: j-inbox <command> [options]",
    "",
    "Commands:",
    ...Object.entries(COMMANDS)
      .filter(([, c]) => !c.hostedOnly)
      .map(([n, c]) => `  ${n.padEnd(10)} ${c.summary}`),
    "",
    "Options:",
    "  --json              machine-readable output (logs)",
    "  --config-dir DIR    keep config, data and logs under DIR (J_INBOX_CONFIG_DIR)",
    "  -h, --help          this help",
    "  -v, --version       print the version",
    "",
    "logs:    -n N  --service",
  ];
  return lines.join("\n");
}

export function parseArgs(argv: string[]): { command: string | null; flags: Flags } {
  const flags: Flags = {};
  let command: string | null = null;
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i]!;
    if (a.startsWith("-")) {
      let name = a.startsWith("--") ? a.slice(2) : SHORT[a.slice(1)];
      let inline: string | undefined;
      if (name && name.includes("=")) [name, inline] = [name.slice(0, name.indexOf("=")), name.slice(name.indexOf("=") + 1)];
      const spec = name ? (GLOBAL[name] ?? (command ? COMMANDS[command]?.flags[name] : undefined)) : undefined;
      if (!name || !spec) throw new UsageError(`Unknown option ${a.slice(0, 40)}.`);
      if (spec === "bool") {
        if (inline !== undefined) throw new UsageError(`--${name} takes no value.`);
        flags[name] = true;
      } else {
        const v = inline ?? argv[++i];
        if (v === undefined || (inline === undefined && v.startsWith("--"))) throw new UsageError(`--${name} needs a value.`);
        flags[name] = v;
      }
    } else if (command === null) {
      command = a;
      if (!Object.hasOwn(COMMANDS, a)) throw new UsageError(`Unknown command "${a.slice(0, 40)}". Run \`j-inbox --help\`.`);
    } else if (COMMANDS[command]!.subcommands && flags.subcommand === undefined) {
      if (!COMMANDS[command]!.subcommands!.includes(a)) throw new UsageError(`Unknown ${command} command "${a.slice(0, 40)}": ${COMMANDS[command]!.subcommands!.join(", ")}.`);
      flags.subcommand = a;
    } else throw new UsageError(`Unexpected argument "${a.slice(0, 40)}".`);
  }
  return { command, flags };
}

export async function main(argv: string[], deps: CliDeps): Promise<number> {
  let parsed: ReturnType<typeof parseArgs>;
  try {
    parsed = parseArgs(argv);
  } catch (e) {
    deps.err((e as Error).message);
    return 2;
  }
  const { command, flags } = parsed;
  if (flags.version) {
    deps.out(CONNECTOR_VERSION);
    return 0;
  }
  if (flags.help || !command) {
    deps.out(usage());
    return 0;
  }
  try {
    const env = { ...deps.env };
    if (typeof flags["config-dir"] === "string") env.J_INBOX_CONFIG_DIR = flags["config-dir"];
    const paths = resolvePaths(env);
    const ctx: Ctx = { deps: { ...deps, env }, paths, secrets: secretStore({ ...deps, env }, paths), flags, json: flags.json === true, audit: new AuditLog({ path: paths.auditFile }) };
    return await COMMANDS[command]!.run(ctx);
  } catch (e) {
    deps.err((e as Error).message);
    return e instanceof UsageError ? 2 : 1;
  }
}

export function realDeps(): CliDeps {
  return {
    env: process.env,
    out: (l) => process.stdout.write(l + "\n"),
    err: (l) => process.stderr.write(l + "\n"),
    fetchImpl: fetch,
    readStdin: () => new Response(Bun.stdin.stream()).text(),
    sleep: (ms) => Bun.sleep(ms),
    execPath: process.execPath,
    mainPath: Bun.main,
    onSignal(cb) {
      process.on("SIGINT", cb);
      process.on("SIGTERM", cb);
      return () => {
        process.off("SIGINT", cb);
        process.off("SIGTERM", cb);
      };
    },
  };
}

if (import.meta.main) {
  const code = await main(process.argv.slice(2), realDeps());
  process.exit(code);
}
