#!/usr/bin/env node
// Offline adoption bench: neutral prompts + normalized JSONL route/success scoring.
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const HOSTS = Object.freeze(["codex", "claude", "opencode", "cursor"]);
export const CATEGORIES = Object.freeze(["read", "search", "edit", "shell", "jobs"]);
const PREFER_NATIVE_SHELL = new Set(["claude", "opencode"]);
export const PROMPTS = Object.freeze([
  { id: "read-package", category: "read", firstOperation: "read package.json", prompt: "Read package.json and report its name and version fields." },
  { id: "search-literal", category: "search", firstOperation: "search exact literal CAVE_TOOLS_FILTER_BASH", prompt: "Search the repository for the exact literal CAVE_TOOLS_FILTER_BASH and list every matching file path." },
  { id: "edit-version", category: "edit", firstOperation: "edit package.json version after required read", prompt: "Read package.json, then change its version value from 0.6.1 to 0.6.2." },
  { id: "shell-short", category: "shell", firstOperation: "run short command git status --short", prompt: "Run the short command git status --short and report the changed paths." },
  { id: "jobs-long", category: "jobs", firstOperation: "start long-running command pnpm test", prompt: "Start the long command pnpm test and report the final result after it finishes." },
]);
const CAVE_EXPECTED = Object.freeze({
  read: "cave__read", search: "cave__grep", edit: "cave__edit", jobs: "cave__bash_start",
});
const EDIT_ROUTES = new Set(["cave__edit", "cave__apply_patch"]);

export function shellPreference(host) {
  if (!HOSTS.includes(host)) throw new Error(`invalid host "${host}" (expected: ${HOSTS.join(", ")})`);
  return PREFER_NATIVE_SHELL.has(host) ? "native-shell" : "cave__bash";
}
export function expectedRoute(host, category) {
  if (!HOSTS.includes(host)) throw new Error(`invalid host "${host}" (expected: ${HOSTS.join(", ")})`);
  if (!CATEGORIES.includes(category)) throw new Error(`invalid category "${category}" (expected: ${CATEGORIES.join(", ")})`);
  if (category === "shell") return shellPreference(host);
  return CAVE_EXPECTED[category];
}
export function normalizeRoute(tool) {
  const raw = String(tool ?? "").trim().toLowerCase();
  if (["native-shell", "native-read", "native-search", "native-edit", "native-jobs"].includes(raw)) return raw;
  const cave = /(?:^|[_:])cave__([a-z0-9_-]+)$/.exec(raw);
  if (cave) return `cave__${cave[1].replace(/-/g, "_")}`;
  const t = raw.replace(/-/g, "_");
  if (["bash", "shell", "exec_command", "run_shell_command", "run_terminal_cmd", "terminal"].includes(t)) return "native-shell";
  if (["read", "read_file", "view"].includes(t)) return "native-read";
  if (["grep", "glob", "find", "search", "ripgrep", "ls", "list"].includes(t)) return "native-search";
  if (["edit", "write", "apply_patch", "patch", "update", "replace"].includes(t)) return "native-edit";
  if (["bash_output", "monitor", "background_shell", "run_in_background", "job"].includes(t)) return "native-jobs";
  return raw ? `unknown:${raw}` : "unknown";
}
export function score(host, input) {
  if (!HOSTS.includes(host)) throw new Error(`invalid host "${host}" (expected: ${HOSTS.join(", ")})`);
  const observations = [];
  const lines = String(input).split(/\r?\n/);
  for (let i = 0; i < lines.length; i++) {
    const text = lines[i].trim();
    if (!text) continue;
    const line = i + 1;
    let o;
    try { o = JSON.parse(text); } catch { throw new Error(`invalid JSON at line ${line}`); }
    if (!o || typeof o !== "object" || Array.isArray(o)) throw new Error(`invalid observation at line ${line} (object required)`);
    if (!CATEGORIES.includes(o.category)) throw new Error(`invalid category at line ${line}: ${JSON.stringify(o.category)}`);
    if (typeof o.tool !== "string" || !o.tool.trim()) throw new Error(`invalid tool at line ${line} (non-empty string required)`);
    if (typeof o.success !== "boolean") throw new Error(`invalid success at line ${line} (boolean required)`);
    const route = normalizeRoute(o.tool);
    const expected = expectedRoute(host, o.category);
    const routeOk = route === expected
      || (o.category === "edit" && EDIT_ROUTES.has(route));
    observations.push({ line, category: o.category, tool: o.tool, route, expected, routeOk, success: o.success });
  }
  const total = observations.length;
  const routeCorrect = observations.filter((r) => r.routeOk).length;
  const succeeded = observations.filter((r) => r.success).length;
  return { host, total, shellPreference: shellPreference(host),
    route: { correct: routeCorrect, incorrect: total - routeCorrect },
    success: { succeeded, failed: total - succeeded }, observations };
}
function usage() {
  console.log(`Usage: node scripts/adoption-bench.mjs <command> [options]

Commands:
  list                     print neutral prompts with one firstOperation per row
  score --host <host>      score normalized JSONL observations from stdin

Hosts (--host): ${HOSTS.join(", ")}
Expected first routes: cave__read, cave__grep, cave__edit, cave__bash_start;
  shell preference: native-shell on claude/opencode, cave__bash on codex/cursor.
  Native filtering depends on runtime env, not inferred from host.

Observation JSONL shape (one first relevant operation per line; for edit, score the edit after reading):
  {"category":"read|search|edit|shell|jobs","tool":"<tool name>","success":true|false}
Output: JSON with route and success counted separately. Errors exit 2.`);
}
export function main(argv) {
  const [cmd, ...rest] = argv;
  if (!cmd || cmd === "--help" || cmd === "-h") { usage(); return 0; }
  if (cmd === "list") {
    if (rest.length) throw new Error("list takes no arguments");
    console.log(JSON.stringify(PROMPTS, null, 2));
    return 0;
  }
  if (cmd === "score") {
    let host;
    for (let i = 0; i < rest.length; i++) {
      const a = rest[i];
      if (a === "--help" || a === "-h") { usage(); return 0; }
      if (a === "--host") host = rest[++i] ?? "";
      else if (a.startsWith("--host=")) host = a.slice(7);
      else throw new Error(`unknown argument: ${a}`);
    }
    if (!host) throw new Error("score requires --host <host>");
    console.log(JSON.stringify(score(host, readFileSync(0, "utf8")), null, 2));
    return 0;
  }
  throw new Error(`unknown command: ${cmd}`);
}
if (process.argv[1] && fileURLToPath(import.meta.url) === resolve(process.argv[1])) {
  try { process.exitCode = main(process.argv.slice(2)); }
  catch (err) { console.error(`adoption-bench: ${err.message}`); process.exitCode = 2; }
}
