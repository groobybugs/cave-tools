import { readFile, stat } from "fs/promises";
import path from "path";
import type { Tool } from "@modelcontextprotocol/sdk/types.js";
import type { ToolResult } from "../types.js";
import { applyBudget } from "../compression/utils.js";
import { collapseRepetition } from "../compression/repetition.js";
import { archiveHandle } from "../compression/archive.js";
import { lineWindowFromLines, readWindowLines, rgGrep } from "../runtime/ripgrep.js";
import { getCwd } from "../runtime/context.js";
import { rangeChecksum, toLfLines } from "./line-range.js";

const DEFAULT_LIMIT = 100;
const PER_FILE_LINE_CAP = 10;
export const grepTool: Tool & {
  handler: (args: Record<string, unknown>) => Promise<ToolResult>;
} = {
  name: "cave__grep",
  annotations: { readOnlyHint: true },
  description:
    "Use instead of Grep (ripgrep) to search file contents; respects .gitignore, caps hits per file, and trims output to a budget. Use cave__find for file paths/names, not content search. pattern is a regex by default; set literal=true for literal text (metacharacters are not escaped automatically).",
  inputSchema: {
    type: "object",
    properties: {
      pattern: {
        type: "string",
        description: "Regex by default; literal text with literal=true",
      },
      path: {
        type: "string",
        description: "File or directory to search (default: cwd)",
      },
      glob: {
        type: "string",
        description: "File filter, e.g. '*.ts'",
      },
      ignoreCase: {
        type: "boolean",
        description: "Case-insensitive search",
      },
      literal: {
        type: "boolean",
        description: "Treat pattern as literal text, not regex",
      },
      context: {
        type: "number",
        description: "Lines around each match",
      },
      limit: {
        type: "number",
        description: "Max matches (default 100)",
      },
      edit_refs: {
        type: "boolean",
        description: "Tag each match with a range_checksum for cave__edit, so it can be edited without a read.",
      },
    },
    required: ["pattern"],
  },
  handler: async (args) => {
    if (
      args.pattern === undefined ||
      args.pattern === null ||
      String(args.pattern).trim() === ""
    ) {
      return {
        content: [{ type: "text" as const, text: "Error: pattern must be a non-empty string" }],
        isError: true,
      };
    }
    const pattern = String(args.pattern);
    const searchDir = args.path ? String(args.path) : ".";
    const globArg = args.glob ?? args.include;
    const glob = globArg ? String(globArg) : undefined;
    const ignoreCase =
      args.ignoreCase !== undefined
        ? args.ignoreCase === true
        : args.caseSensitive === false;
    const literal = args.literal === true;
    const contextValue =
      typeof args.context === "number" && args.context > 0 ? args.context : 0;
    const effectiveLimit = Math.max(1, (args.limit as number) ?? DEFAULT_LIMIT);

    try {
      const searchPath = path.resolve(getCwd(), searchDir);
      let isDirectory: boolean;
      try {
        const s = await stat(searchPath);
        isDirectory = s.isDirectory();
      } catch {
        return {
          content: [
            { type: "text" as const, text: `Path not found: ${searchPath}. Check path, or use cave__find to locate files.` },
          ],
          isError: true,
        };
      }

      const cwd = isDirectory ? searchPath : path.dirname(searchPath);
      const file = isDirectory ? undefined : path.basename(searchPath);
      const result = await rgGrep({
        cwd,
        pattern,
        file,
        include: glob,
        limit: effectiveLimit,
        ignoreCase,
        literal,
      });
      const { output, full } = await formatMatches(result.matches, cwd, isDirectory ? searchPath : cwd, contextValue, result.truncated, effectiveLimit, args.edit_refs === true);

      if (!output) {
        return {
          content: [{ type: "text" as const, text: "No matches found" }],
        };
      }

      const compressed = applyBudget(output, "grep");
      const handle = await archiveHandle(full, compressed, `grep:${pattern}`);

      return {
        content: [{ type: "text" as const, text: `${compressed}${handle}` }],
      };
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      const hint = /regex parse error|error parsing regex/i.test(message)
        ? "\nHint: pattern is regex by default; set literal=true to search literal text, or use cave__find for file paths."
        : "";
      return {
        content: [
          {
            type: "text" as const,
            text: `Error: ${message}${hint}`,
          },
        ],
        isError: true,
      };
    }
  },
};

async function formatMatches(
  matches: Array<{ path: string; line: number; text: string }>,
  cwd: string,
  searchPath: string,
  contextValue: number,
  truncated: boolean,
  effectiveLimit: number,
  editRefs = false,
): Promise<{ output: string; full: string }> {
  if (matches.length === 0) return { output: "", full: "" };
  const outputLines: string[] = [];
  // Every line, without the per-file cap or repetition collapse, for the archive.
  const allLines: string[] = [];
  let linesTruncated = false;
  let currentFile = "";
  let fileLineCount = 0;
  let fileOverflow = 0;
  const linesCache = new Map<string, string[]>();
  const refCache = new Map<string, { lines: string[]; ok: boolean } | null>();

  const loadRefSource = async (absolute: string): Promise<{ lines: string[]; ok: boolean } | null> => {
    if (refCache.has(absolute)) return refCache.get(absolute) ?? null;
    let entry: { lines: string[]; ok: boolean } | null = null;
    try {
      const bytes = await readFile(absolute);
      const text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true })
        .decode(bytes)
        .replace(/^\uFEFF/, "");
      entry = { lines: toLfLines(text), ok: !/\r(?!\n)/.test(text) };
    } catch {
      entry = null;
    }
    refCache.set(absolute, entry);
    return entry;
  };

  const flushOverflow = () => {
    if (fileOverflow > 0 && currentFile) {
      outputLines.push(`+${fileOverflow} more in ${currentFile}`);
    }
  };

  const pushLine = (relative: string, line: string): void => {
    allLines.push(line);
    if (relative !== currentFile) {
      flushOverflow();
      currentFile = relative;
      fileLineCount = 0;
      fileOverflow = 0;
    }
    if (fileLineCount >= PER_FILE_LINE_CAP) {
      fileOverflow++;
      return;
    }
    fileLineCount++;
    outputLines.push(line);
  };

  for (const match of matches) {
    const absolute = path.resolve(cwd, match.path);
    const relative = path.relative(searchPath, absolute).replace(/\\/g, "/") || path.basename(absolute);
    if (contextValue === 0) {
      if (match.text.includes("...")) linesTruncated = true;
      let refTag = "";
      if (editRefs) {
        const src = await loadRefSource(absolute);
        if (
          src &&
          src.ok &&
          match.line >= 1 &&
          match.line <= src.lines.length &&
          src.lines[match.line - 1].length <= 2000 &&
          src.lines[match.line - 1] === match.text
        ) {
          refTag = ` [${rangeChecksum(src.lines, match.line, match.line)}]`;
        }
      }
      pushLine(relative, `${relative}:${match.line}${refTag}: ${match.text}`);
      continue;
    }
    try {
      let lines = linesCache.get(absolute);
      if (!lines) {
        lines = await readWindowLines(absolute);
        linesCache.set(absolute, lines);
      }
      for (const item of lineWindowFromLines(lines, match.line, contextValue)) {
        if (item.text.includes("... (truncated)")) linesTruncated = true;
        if (item.match && editRefs) {
          const src = await loadRefSource(absolute);
          if (
            src &&
            src.ok &&
            item.line >= 1 &&
            item.line <= src.lines.length &&
            src.lines[item.line - 1].length <= 500 &&
            src.lines[item.line - 1] === item.text
          ) {
            pushLine(relative, `${relative}:${item.line} [${rangeChecksum(src.lines, item.line, item.line)}]: ${item.text}`);
            continue;
          }
        }
        pushLine(
          relative,
          item.match
            ? `${relative}:${item.line}: ${item.text}`
            : `${relative}-${item.line}- ${item.text}`,
        );
      }
    } catch {
      pushLine(relative, `${relative}:${match.line}: ${match.text}`);
    }
  }
  flushOverflow();

  let output = collapseRepetition(outputLines.join("\n"));
  let full = allLines.join("\n");
  const notices: string[] = [];
  if (truncated) notices.push(`${effectiveLimit} matches limit. Use limit=${effectiveLimit * 2} for more, or refine pattern`);
  if (linesTruncated) notices.push("Some lines truncated. Use cave__read to see full lines");
  if (notices.length > 0) {
    output += `\n\n[${notices.join(". ")}]`;
    full += `\n\n[${notices.join(". ")}]`;
  }
  return { output, full };
}
