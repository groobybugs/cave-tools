---
inclusion: always
---

# Edit Safety

- Known unique text: `cave__edit` with `exact:true` (batch `edits[]`). New file: `cave__write` with `create_only:true`. Read for context, before destructive changes, or when host rules require it.
- Built-in write tools and Cave Tools both need a prior read of the target path when the host enforces it.
- In Plan Mode / read-only phase, never call write-capable tools: `fs_write`, `write`, `cave__edit`, `cave__write`, `cave__apply_patch`, or shell commands that modify files.
- Wait for any read your edit depends on. Batch independent changes, not dependent operations.
- Prefer `cave__read` for inspection, then `cave__edit` or `cave__apply_patch` for edits.
- Reads check external changes automatically. Use `force:true` for full text or `cave__invalidate` only for cache recovery.
