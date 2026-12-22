import type { ToolResult } from "../types.js";
import type { Tool } from "@modelcontextprotocol/sdk/types.js";
import { resolveExistingDirectory } from "../runtime/path.js";
import { startJob } from "../runtime/jobs.js";
import { redactSecrets } from "../compression/redact.js";

export const bashStartTool: Tool & {
  handler: (args: Record<string, unknown>) => Promise<ToolResult>;
} = {
  name: "cave__bash_start",
  description:
    "Start a long command (builds, tests, installs) detached when parallelizing or surviving restarts and its final output should be compressed; returns a jobId and log path immediately. Use cave__bash (timeout<=600s) when waiting sequentially without parallel work, or native background shell for servers/watchers. Continue other work when notifications are enabled; otherwise poll cave__bash_status with jobId and wait<=300 (returns on exit). Stop with cave__bash_stop; never sleep-poll.",
  inputSchema: {
    type: "object",
    properties: {
      command: {
        type: "string",
        description: "Shell command to run detached",
      },
      description: {
        type: "string",
        description: "5-10 word summary",
      },
      workdir: {
        type: "string",
        description: "Use instead of cd",
      },
    },
    required: ["command", "description"],
  },
  handler: async (args) => {
    if (args != null && !Object.prototype.hasOwnProperty.call(args, "command") && Object.prototype.hasOwnProperty.call(args, "cmd")) {
      return {
        content: [
          {
            type: "text",
            text: 'Missing required key "command". Use "command", not "cmd"; aliases are not accepted.',
          },
        ],
        isError: true,
      };
    }
    const command = String(args.command);
    const description = String(args.description ?? "");
    const sessionId = String(args.__sessionId ?? "default");

    let cwd: string | undefined;
    if (args.workdir) {
      try {
        cwd = await resolveExistingDirectory(String(args.workdir));
      } catch {
        return {
          content: [
            { type: "text", text: `Path not found or not a directory: ${String(args.workdir)}. Check that workdir exists and is a directory.` },
          ],
          isError: true,
        };
      }
    }

    try {
      const job = await startJob({ command, sessionId, workdir: cwd });
      const commandText = redactSecrets(command);
      return {
        content: [
          {
            type: "text",
            text: [
              `Background job started: ${description || commandText}`,
              `jobId: ${job.jobId}`,
              `pid: ${job.pid}`,
              `logPath: ${job.logPath}`,
              ``,
              `With notifications enabled, continue other work. Blocked or no notifications? Poll with cave__bash_status { "jobId": "${job.jobId}", "wait": 300 } — wait returns on exit. Use tail_lines=0 for status only, or reuse next_cursor for new output only. Stop with cave__bash_stop.`,
            ].join("\n"),
          },
        ],
      };
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      return {
        content: [
          {
            type: "text",
            text: redactSecrets(`Failed to start background job: ${message}`),
          },
        ],
        isError: true,
      };
    }
  },
};
