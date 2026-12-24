import type { ToolResult } from "../types.js";
import type { Tool } from "@modelcontextprotocol/sdk/types.js";
import { lstat, readFile } from "fs/promises";
import { createHash } from "crypto";
import { invalidateFileCache, recordEdit } from "../compression/utils.js";
import { createTextExclusive, writeTextPreservingBom } from "../runtime/file-mutation.js";

export const writeTool: Tool & {
  handler: (args: Record<string, unknown>) => Promise<ToolResult>;
} = {
  name: "cave__write",
  description:
    "Create or overwrite one file and refresh the read cache. Empty content or truncate=true writes an empty file. For cache-only refresh use cave__invalidate.",
  inputSchema: {
    type: "object",
    properties: {
      file_path: {
        type: "string",
        description: "Absolute path",
      },
      content: {
        type: "string",
        description: "Omit only with truncate",
      },
      truncate: {
        type: "boolean",
        description: "Write a 0-byte file",
        default: false,
      },
      create_only: {
        type: "boolean",
        description: "Create exclusively; fail if the path already exists.",
        default: false,
      },
    },
    required: ["file_path"],
  },
  handler: async (args) => {
    const filePath = String(args.file_path ?? "");
    if (filePath.length === 0) {
      return err("`file_path` is required");
    }

    if (args.create_only !== undefined && typeof args.create_only !== "boolean") {
      return err("create_only must be a boolean");
    }
    const truncate = args.truncate === true;
    const hasContent = typeof args.content === "string";

    if (!truncate && !hasContent) {
      return err("provide `content` to write, or set `truncate: true`. For cache-only invalidation use cave__invalidate.");
    }

    const content = truncate ? "" : String(args.content);
    try {
      const result = args.create_only
        ? await createTextExclusive(filePath, content)
        : await writeTextPreservingBom(filePath, content);
      invalidateFileCache(result.canonical);
      invalidateFileCache(filePath);
      recordEdit(result.canonical);
      return ok(
        truncate
          ? `Truncated ${result.canonical} (0 bytes)`
          : `Wrote ${content.length} chars to ${result.canonical} (${result.existed ? "overwrote existing file" : "created new file"})`,
      );
    } catch (error) {
      if (args.create_only) {
        let suffix = "";
        try {
          const info = await lstat(filePath);
          if (info.isFile() && info.size <= 1048576) {
            const bytes = await readFile(filePath);
            const hash = createHash("sha256").update(bytes).digest("hex").slice(0, 16);
            suffix = `\nexisting: ${bytes.length} bytes, file_hash: ${hash}`;
          }
        } catch {
          // Keep the base create_only message when lstat/read fails.
        }
        return err(`cannot create ${filePath} (create_only: path exists or is not writable)${suffix}`);
      }
      return err(`cannot write ${filePath}`);
    }
  },
};

function ok(text: string): ToolResult {
  return { content: [{ type: "text", text }] };
}
function err(text: string): ToolResult {
  return { content: [{ type: "text", text: `Error: ${text}` }], isError: true };
}
