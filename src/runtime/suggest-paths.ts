import { readdir, stat } from "fs/promises";
import path from "path";
import { getCwd } from "./context.js";
import { containsPath } from "./path.js";

const SKIP_DIR_NAMES = new Set(["node_modules", "dist", "build", "target", "vendor"]);

function bytewiseCompare(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

function segments(p: string): string[] {
  return p.split(/[\\/]+/).filter(Boolean);
}

function trailingEqualCount(a: string[], b: string[]): number {
  let count = 0;
  while (
    count < a.length &&
    count < b.length &&
    a[a.length - 1 - count] === b[b.length - 1 - count]
  ) {
    count++;
  }
  return count;
}

async function nearestExistingAncestorDir(missingPath: string): Promise<string | null> {
  let dir = path.dirname(missingPath);
  for (;;) {
    try {
      const info = await stat(dir);
      if (info.isDirectory()) return dir;
    } catch {
      // Keep walking up to an existing ancestor directory.
    }
    const parent = path.dirname(dir);
    if (parent === dir) return null;
    dir = parent;
  }
}

export async function suggestPaths(missingPath: string, cwd: string = getCwd()): Promise<string> {
  try {
    const dir = path.dirname(missingPath);
    const base = path.basename(missingPath).toLowerCase();
    const entries = await readdir(dir);
    const sameDirMatches = entries
      .filter(
        (e) =>
          e.toLowerCase().includes(base) || base.includes(e.toLowerCase()),
      )
      .slice(0, 3)
      .map((e) => path.join(dir, e));
    if (sameDirMatches.length > 0) {
      return `\n\nDid you mean one of these?\n${sameDirMatches.join("\n")}`;
    }
  } catch {
    // Same-directory lookup failed or found nothing; fall through to tree search.
  }

  try {
    const cwdAbs = path.resolve(cwd);
    const missingAbs = path.resolve(cwdAbs, missingPath);
    const root = containsPath(cwdAbs, missingAbs)
      ? cwdAbs
      : await nearestExistingAncestorDir(missingAbs);
    if (!root) return "";
    if (segments(root).length < 3) return "";

    const targetBase = path.basename(missingAbs).toLowerCase();
    const queue: string[] = [root];
    const hits: string[] = [];
    let seen = 0;

    for (let qi = 0; qi < queue.length && hits.length < 50 && seen < 20000; qi++) {
      const current = queue[qi];
      // An unreadable subdirectory is skipped, not fatal to the search.
      const entries = await readdir(current, { withFileTypes: true }).catch(() => []);
      entries.sort((a, b) => bytewiseCompare(a.name, b.name));
      for (const entry of entries) {
        seen++;
        if (seen > 20000) break;
        const full = path.join(current, entry.name);
        if (entry.isDirectory()) {
          if (!entry.name.startsWith(".") && !SKIP_DIR_NAMES.has(entry.name)) {
            queue.push(full);
          }
        } else if (entry.isFile() && entry.name.toLowerCase() === targetBase) {
          hits.push(full);
          if (hits.length >= 50) break;
        }
      }
    }

    if (hits.length === 0) return "";
    const missingSegs = segments(missingAbs);
    const ranked = hits.map((hit) => {
      const segs = segments(hit);
      return { path: hit, segCount: segs.length, trailing: trailingEqualCount(segs, missingSegs) };
    });
    ranked.sort(
      (a, b) =>
        b.trailing - a.trailing ||
        a.segCount - b.segCount ||
        bytewiseCompare(a.path, b.path),
    );
    const best = ranked.slice(0, 3).map((r) => r.path);
    return `\n\nDid you mean one of these?\n${best.join("\n")}`;
  } catch {
    return "";
  }
}
