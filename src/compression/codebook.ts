interface CodebookEntry {
  id: string;
  pattern: string;
  frequency: number;
}

const MIN_PATTERN_LENGTH = 10;
const MIN_DOCUMENT_FREQUENCY = 3;
const MAX_ENTRIES = 50;
const MAX_TOTAL_LINES = 50_000;

export class Codebook {
  private entries: CodebookEntry[] = [];
  private patternToId = new Map<string, string>();
  private nextId = 0;
  private totalLines = 0;
  private docCount = 0;
  private sealed = false;
  private termFreq = new Map<string, number>();
  private docFreq = new Map<string, number>();
  private order: string[] = [];

  addFile(path: string, content: string): void {
    void path;
    if (this.sealed) return;
    const lines = content.split("\n");
    if (this.totalLines + lines.length > MAX_TOTAL_LINES) {
      this.sealed = true;
      this.termFreq.clear();
      this.docFreq.clear();
      this.order = [];
      return;
    }
    this.totalLines += lines.length;

    const seenInDoc = new Set<string>();
    for (const line of lines) {
      const normalized = this.normalizeLine(line);
      if (normalized.length < MIN_PATTERN_LENGTH) continue;
      this.termFreq.set(normalized, (this.termFreq.get(normalized) ?? 0) + 1);
      if (!seenInDoc.has(normalized)) {
        seenInDoc.add(normalized);
        const docs = this.docFreq.get(normalized);
        if (docs === undefined) {
          this.docFreq.set(normalized, 1);
          this.order.push(normalized);
        } else {
          this.docFreq.set(normalized, docs + 1);
        }
      }
    }

    this.docCount++;
    if (this.docCount >= MIN_DOCUMENT_FREQUENCY) {
      this.rebuildFromIndex();
    }
  }

  private rebuildFromIndex(): void {
    const candidates: Array<{ pattern: string; freq: number; df: number }> = [];
    for (const pattern of this.order) {
      const df = this.docFreq.get(pattern) ?? 0;
      if (df >= MIN_DOCUMENT_FREQUENCY) {
        candidates.push({
          pattern,
          freq: this.termFreq.get(pattern) ?? 0,
          df,
        });
      }
    }

    candidates.sort((a, b) => b.freq - a.freq);

    this.entries = [];
    this.patternToId.clear();
    this.nextId = 0;

    for (const candidate of candidates.slice(0, MAX_ENTRIES)) {
      const id = `§${this.nextId}`;
      this.nextId++;
      this.patternToId.set(candidate.pattern, id);
      this.entries.push({
        id,
        pattern: candidate.pattern,
        frequency: candidate.freq,
      });
    }
  }

  compress(content: string): { text: string; refsUsed: string[] } {
    if (this.entries.length === 0) {
      return { text: content, refsUsed: [] };
    }

    const refsUsed: string[] = [];
    const lines = content.split("\n");
    const result: string[] = [];

    for (const line of lines) {
      const normalized = this.normalizeLine(line);
      const id = this.patternToId.get(normalized);
      if (id) {
        if (!refsUsed.includes(id)) refsUsed.push(id);
        result.push(`[${id}]`);
      } else {
        result.push(line);
      }
    }

    return { text: result.join("\n"), refsUsed };
  }

  formatLegend(refsUsed: string[]): string {
    if (refsUsed.length === 0) return "";

    const lines = ["§CODEBOOK:"];
    for (const entry of this.entries) {
      if (refsUsed.includes(entry.id)) {
        const short =
          entry.pattern.length > 60
            ? `${entry.pattern.slice(0, 57)}...`
            : entry.pattern;
        lines.push(`  ${entry.id}=${short}`);
      }
    }
    return lines.join("\n");
  }

  private normalizeLine(line: string): string {
    return line.split(/\s+/).filter(Boolean).join(" ");
  }

  size(): number {
    return this.entries.length;
  }
}

const globalCodebook = new Codebook();

export function addCodebookFile(path: string, content: string): void {
  globalCodebook.addFile(path, content);
}

export function compressWithCodebook(
  content: string,
): { text: string; legend: string; refsUsed: string[] } {
  const { text, refsUsed } = globalCodebook.compress(content);
  const legend =
    refsUsed.length >= 1 ? globalCodebook.formatLegend(refsUsed) : "";
  return { text, legend, refsUsed };
}

export function getCodebookSize(): number {
  return globalCodebook.size();
}
