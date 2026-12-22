import { AsyncLocalStorage } from "async_hooks";

// Per-call progress reporting for MCP notifications/progress.
export type ProgressReporter = (progress: number, total: number, message: string) => void;

const storage = new AsyncLocalStorage<ProgressReporter>();

export const DEFAULT_PROGRESS_INTERVAL_MS = 15000;

/** Runs fn with reporter available to nested tool handlers through ALS. */
export function runWithProgressReporter<T>(reporter: ProgressReporter, fn: () => T): T {
  return storage.run(reporter, fn);
}

/** Returns the progress reporter active for this call, if any. */
export function getProgressReporter(): ProgressReporter | undefined {
  return storage.getStore();
}

/** Interval between progress updates; env override exists for tests. */
export function progressIntervalMs(env: NodeJS.ProcessEnv = process.env): number {
  const raw = env.CAVE_TOOLS_PROGRESS_INTERVAL_MS;
  if (typeof raw === "string" && raw.trim() !== "") {
    const parsed = Number(raw);
    if (Number.isFinite(parsed) && parsed > 0) return parsed;
  }
  return DEFAULT_PROGRESS_INTERVAL_MS;
}
