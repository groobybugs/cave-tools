import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import {
  CallToolRequestSchema,
  ListToolsRequestSchema,
  type Tool,
} from "@modelcontextprotocol/sdk/types.js";
import { filterByProfile } from "./profile.js";
import { daemonEnabled, getDaemonClient } from "./daemon-client.js";
import { detectMetricsHost, recordCallMetric } from "./call-metrics.js";
import { scheduleStatuslineEmit, flushStatuslineEmit } from "./statusline.js";
import { applyJobPiggyback } from "./job-piggyback.js";
import { runWithProgressReporter } from "./runtime/progress.js";
import { readFileSync } from "fs";
import { performance } from "perf_hooks";
import { dirname, join } from "path";
import { fileURLToPath } from "url";

const moduleDir = dirname(fileURLToPath(import.meta.url));
const packageVersion = JSON.parse(
  readFileSync(join(moduleDir, "..", "package.json"), "utf-8"),
).version as string;

const server = new Server(
  {
    name: "cave-tools",
    version: packageVersion,
  },
  {
    capabilities: {
      tools: {},
    },
  },
);

const MIN_MODERN_PROTOCOL_VERSION = "2026-07-28";

// SEP-2575 per-request protocol negotiation: params._meta carries the
// protocolVersion; only >= 2026-07-28 requires modern result metadata.
function usesModernProtocol(request: {
  params?: { _meta?: Record<string, unknown> };
}): boolean {
  const version = request.params?._meta?.["io.modelcontextprotocol/protocolVersion"];
  return typeof version === "string" && version >= MIN_MODERN_PROTOCOL_VERSION;
}

// Tool modules and dispatch load lazily: with CAVE_TOOLS_DAEMON=1 this
// process is a thin client and only loads them when falling back.
async function localTools(): Promise<Tool[]> {
  return (await import("./tool-list.js")).allTools;
}

server.setRequestHandler(ListToolsRequestSchema, async (request) => {
  const tools = (daemonEnabled() ? await getDaemonClient().list() : null) ?? (await localTools());
  const filtered = filterByProfile(tools);
  if (usesModernProtocol(request)) {
    return {
      resultType: "complete",
      ttlMs: 0,
      cacheScope: "public",
      tools: filtered,
    };
  }
  return { tools: filtered };
});

// Claude Code marks tool calls made from inside a code-mode script with these
// tool_use_id prefixes (observed, undocumented). A script needs the file text,
// not the "unchanged since read" stub, so cave__read defaults to force there.
function scriptCallArgs(
  name: string,
  args: Record<string, unknown> | undefined,
  meta: Record<string, unknown> | undefined,
): Record<string, unknown> | undefined {
  const id = meta?.["claudecode/toolUseId"];
  if (name !== "cave__read" || !args || "force" in args) return args;
  return typeof id === "string" && /^(?:toolu_cc_|repl_)/.test(id) ? { ...args, force: true } : args;
}

async function handleCallTool(request: {
  params: {
    name: string;
    arguments?: unknown;
    _meta?: Record<string, unknown>;
  };
}) {
  const { name, arguments: args } = request.params;

  // Caller session id from MCP _meta. Current opencode sends the namespaced
  // key; older clients sent plain sessionID. Claude Code and other clients
  // typically omit it, so we fall back to "default". Subagent isolation for
  // those clients is env-based: isSubagentContext() forces fresh reads.
  const meta = request.params._meta;
  const sessionId = String(meta?.["ai.opencode/sessionID"] ?? meta?.sessionID ?? "default");
  const toolArgs = scriptCallArgs(name, args as Record<string, unknown> | undefined, meta);
  if (daemonEnabled()) {
    const outcome = await getDaemonClient().call(name, toolArgs, {
      sessionId,
      cwd: process.cwd(),
      env: process.env,
    });
    if (outcome.sent) return outcome.result;
  }
  const { callTool } = await import("./dispatch.js");
  return callTool(name, toolArgs, { sessionId });
}

server.setRequestHandler(CallToolRequestSchema, async (request) => {
  // Time the actual tools/call response exactly once, here at the MCP layer:
  // the daemon path (handleCallTool -> daemon client) and the local fallback
  // both funnel through this handler, while the daemon server itself calls
  // dispatch directly and never re-enters this handler. A returned isError
  // result counts as a failed call; a thrown error is recorded before it is
  // rethrown unchanged. Recording is fail-open and writes allowlisted fields
  // only.
  const startedAt = performance.now();
  const elapsedMs = () => Math.max(0, performance.now() - startedAt);
  const host = detectMetricsHost(
    process.env,
    request.params?._meta,
    typeof server.getClientVersion === "function" ? server.getClientVersion()?.name : undefined,
  );
  const toolName = request.params?.name;
  const progressToken = request.params?._meta?.progressToken;
  const meta = request.params?._meta;
  const sessionId = String(meta?.["ai.opencode/sessionID"] ?? meta?.sessionID ?? "default");
  let result: Awaited<ReturnType<typeof handleCallTool>>;
  try {
    if (progressToken !== undefined) {
      result = await runWithProgressReporter(
        (progress, total, message) => {
          void server
            .notification({
              method: "notifications/progress",
              params: { progressToken, progress, total, message },
            })
            .catch(() => {});
        },
        () => handleCallTool(request),
      );
    } else {
      result = await handleCallTool(request);
    }
    result = applyJobPiggyback(result, {
      sessionId,
      toolName,
      args: request.params?.arguments as Record<string, unknown> | undefined,
      host,
      env: process.env,
    });
  } catch (error) {
    recordCallMetric({
      version: packageVersion,
      host,
      runtime: "ts",
      tool: toolName,
      ok: false,
      ms: elapsedMs(),
    });
    throw error;
  }
  recordCallMetric({
    version: packageVersion,
    host,
    runtime: "ts",
    tool: toolName,
    ok: result.isError !== true,
    ms: elapsedMs(),
  });
  // The statusline badge reads aggregated stats from SQLite; keep it fresh in
  // this process instead of spawning `status --emit-statusline` per tool call.
  // Debounced and fire-and-forget so it never delays or fails the response.
  scheduleStatuslineEmit();
  return usesModernProtocol(request) ? { resultType: "complete", ...result } : result;
});

export async function startServer(): Promise<void> {
  // A pending badge write must land even when the transport closes immediately
  // after a call (the debounce timer is unref'd and does not hold the process).
  process.once("exit", flushStatuslineEmit);
  const transport = new StdioServerTransport();
  await server.connect(transport);
  console.error("Cave Tools MCP server running on stdio");
  // With the daemon, housekeeping runs there; this process stays thin.
  // Housekeeping runs after the transport is ready so initialize/tools/list
  // never wait behind DB opens, migration or directory scans.
  if (!daemonEnabled()) {
    setImmediate(() => {
      void (async () => {
        const { isSubagentContext, pruneDeadSessions } = await import("./compression/utils.js");
        const { pruneJobs } = await import("./runtime/jobs.js");
        const { cleanupArchives } = await import("./compression/archive.js");
        // Probe env once so unknown Claude Code / subagent keys log at boot.
        void isSubagentContext();
        try {
          await pruneDeadSessions();
        } catch {
          // housekeeping is best-effort
        }
        try {
          pruneJobs();
        } catch {
          // housekeeping is best-effort
        }
        try {
          await cleanupArchives();
        } catch {
          // housekeeping is best-effort
        }
      })().catch(() => {});
    });
  }
}

export { server };
