# Third-party notice: Blood search sources

These sources are copied from the Blood repository:

- Origin: https://github.com/anomalyco/blood.git
- Version: 0.0.19 (tag `v0.0.19`)
- Commit: `2d107f137191b2c89b36998034017627a48fbf34`
- License: MIT (see `LICENSE` in this directory; copyright (c) 2026 Anomaly)

The copied source directories are:

- `apps/bgrep` -> `bgrep/`
- `apps/bfd` -> `bfd/`
- `pkg/walk` -> `walk/`
- `pkg/git` -> `git/`
- `pkg/diff` -> `diff/`

Only production `.blood` sources needed by the search commands were copied.
Upstream tests, package manifests (`package.blood`), READMEs, changelogs,
scripts and C ABI test files were not copied.

## Local changes

Every change from the upstream source is listed here.

### Hidden command entry points

- `bgrep/main.blood`: replaced the standalone `main` entry with
  `pub fn hidden_main() -> u8`, which provides the host services supplied by the
  embedded cave root and skips `argv[0]` (the hidden `__bgrep` command word).
- `bfd/main.blood`: replaced the standalone `main` entry with
  `pub fn hidden_main() -> u8`, which provides the host services supplied by the
  embedded cave root and skips `argv[0]` (the hidden `__bfd` command word).

### bgrep ripgrep-compatible regex refusal formatting

- `bgrep/main.blood`:
  - Wrapped `Engine.new(opts)` so `regex.Refused` becomes a `Fault.Usage`
    message formatted by the new `format_regex_refusal()` helper.
  - Added `format_regex_refusal()` to emit ripgrep's
    `rg: regex parse error:` shape (reason, caret span and PCRE2 hint) for the
    common refusal reasons, so `is_invalid_pattern` classifies invalid patterns
    exactly like `rg`.
  - Changed the fallback `regex_error()` wording from `bgrep: regex: ...` to
    `bgrep: regex parse error: ...`.

### fd compatibility fixes

- `bfd/main.blood`: removed the `NeedsFullPath` refusal when the pattern kind
  is `Glob`, so fd-compatible `--glob '**/*.ts'` patterns match leaf names
  through a leading `**/` separator.
- `bfd/walk.blood`:
  - Added `fd_global_ignore_path(opts)` (reads
    `$XDG_CONFIG_HOME/fd/ignore`, falling back to `$HOME/.config/fd/ignore`,
    unless `-I`/`--no-ignore` is set).
  - Loaded that file into `RootIgnore.fd_global` in `root_ignore_for()`, and
    added the `std.sys.Env` need to the function.
- `bfd/serial.blood` and `bfd/par_walk.blood`: propagated the `std.sys.Env`
  need required by the fd global ignore path lookup.
- `walk/raw_walk.blood`:
  - Added `RootIgnore.fd_global: Ignore` and initialized/checked it in
    `RootIgnore.empty()`, `RootIgnore.has_any_rules()` and
    `RootIgnore.entry_verdict()`.
  - `fd_global` is evaluated after local root ignore rules, custom
    `--ignore-file` rules and the global git ignore, and is active outside a
    repository (matching fd).
- `walk/par_walk.blood` and `bgrep/walk/ignore.blood`: initialize the new
  `RootIgnore.fd_global` field in their `RootIgnore` constructors.

### Darwin bulk-listing path disabled for embedded linking

The upstream `pkg/walk` optional macOS `getattrlistbulk(2)` FFI service could
not be wired into the cave root package: the compiler requires the reserved
`.Unsafe` capability for a raw `extern service` even when the package manifest
declares the FFI symbol. The portable listing path remains unchanged.

- `walk/darwin_bulk.blood`: removed the `DarwinBulkSys` extern service declaration;
  `bulk_read_dir_chunk()` now always fails with `ENOSYS`, so callers use the
  existing portable `fstatat`/dirent fallback.
- Removed the `walk.DarwinBulkSys` service need from:
  - `bgrep/main.blood`
  - `bgrep/walk/unsorted.blood`
  - `bgrep/walk/seq.blood`
  - `bgrep/walk/par_sched.blood`
  - `bgrep/walk/par.blood`
  - `bgrep/walk/explicit.blood`
  - `bgrep/walk/ignore.blood`
  - `bfd/main.blood`
  - `bfd/serial.blood`
  - `bfd/par_walk.blood`
  - `walk/raw_walk.blood`
  - `walk/darwin_bulk.blood`

### Diff ABI exports

- `diff/ffi.blood`: removed 10 `@export(...)` attributes (`blood_diff_abi_version`,
  `blood_diff_unified`, `blood_diff_patch`, `blood_diff_lines`,
  `blood_edit_find`, `blood_edit_replace`, `blood_differ_new`,
  `blood_differ_lines`, `blood_differ_unified`, `blood_differ_free`). The
  embedded executable does not expose the C diff ABI, and keeping the exports
  made native-input resolution fail during `blood build`.
