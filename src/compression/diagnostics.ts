import { stripAnsi } from "./utils.js";

const DIAGNOSTIC_RE =
  /^(?:\S.*?\(\d+,\d+\): error |\S.*?:\d+(?::\d+)?(?::| -) (?:fatal )?error\b|\S+\.go:\d+:\d+: |error(?:\[E\d+\])?: |\s*--- FAIL: |FAILED \S|FAIL\s+\S|not ok \d|\s*[●✕×] \S)/;
const LOCATION_RE = /^\s*--> (\S+)$/;

export function diagnosticsPrefix(full: string, budgeted: string): string {
  const lines = stripAnsi(full)
    .split("\n")
    .map((line) => (line.endsWith("\r") ? line.slice(0, -1) : line));

  const items: string[] = [];
  const seen = new Set<string>();
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (line.length > 1000) continue;
    if (!DIAGNOSTIC_RE.test(line)) continue;
    let item = line;
    if (line.startsWith("error") && i + 1 < lines.length) {
      const loc = LOCATION_RE.exec(lines[i + 1]);
      if (loc) item = `${line} (${loc[1]})`;
    }
    if (budgeted.includes(line)) continue;
    if (seen.has(item)) continue;
    seen.add(item);
    items.push(item);
  }

  const n = items.length;
  if (n === 0) return "";
  const shown = items
    .slice(0, 20)
    .map((item) => (item.length > 240 ? `${item.slice(0, 240)}...` : item))
    .join("\n");
  return (
    `[cave: ${n} diagnostic${n === 1 ? "" : "s"} from the trimmed output]\n` +
    shown +
    (n > 20 ? `\n+${n - 20} more` : "") +
    "\n\n"
  );
}
