# Design partial failure and resilience semantics

Type: grilling
Status: resolved

## Question

Now that [Design Baseline lifecycle and storage](./02-baseline-lifecycle-and-storage.md) and [Design the extensible Source contract and runtime plugin model](./05-extensible-source-contract-and-plugins.md) are settled, how should Crumb behave when one Source or directory fails during `crumb init` vs. during audit listing?

Decisions to resolve:
- **Failing Source during `crumb init`**: If an enabled Source errors or times out during `init` (e.g., a broken custom plugin or failing `flatpak list`), should `init` abort without writing/modifying `baseline.json` (all-or-nothing snapshot), or write a partial Baseline with a warning?
- **Failing Source during audit listing**: If one Source errors or times out during audit listing while other Sources succeed, should Crumb fail fast with no output, or emit valid Entries from succeeding Sources to stdout, print Source errors to stderr, and exit non-zero (partial-failure exit code)?
- **Unreadable `$PATH` / `nvm` directories or individual files**: How should permission errors (`EACCES`) or non-existent directories listed in `$PATH` be handled during `init` and audit listing (silent skip for non-existent `$PATH` dirs vs. stderr warning for permission-denied dirs)?
- **Signal interruption (`SIGINT`/`SIGTERM`)**: Ensuring clean cancellation of concurrent scans and subprocesses via `context.Context` with no partial Baseline file left on disk.
- **Runaway subprocess output bounds**: Whether to cap captured stdout/stderr sizes (or max NDJSON line length) from subprocess Sources so a misbehaving custom plugin cannot exhaust memory before hitting its timeout.

## Answer

### Failing Sources: `crumb init` vs. Audit Listing
- **`crumb init` (all-or-nothing)**:
  - Absent built-in ecosystems returning `ErrUnavailable` (`nvm`/`flatpak` not installed) are **not** errors and quietly yield zero Entries.
  - If any enabled Source returns a real error (timeout, non-zero exit, missing custom plugin executable, malformed NDJSON, stdout size limit exceeded), `crumb init` prints all Source errors to stderr, **aborts without writing or modifying `baseline.json`**, and exits non-zero.
- **Audit listing (best-effort partial output)**:
  - When **some** enabled Sources succeed and **some** fail: emit all valid Entries from succeeding Sources to stdout (sorted and diffed normally), print failing Source errors to stderr, and exit with a **distinct non-zero partial-failure exit code** (numeric exit codes finalized in [Design CLI interface, configuration, and output format](./07-cli-config-and-output-design.md)).
  - When **all** enabled Sources fail (zero succeeded): emit nothing to stdout, print Source errors to stderr, and exit with the **general error exit code**.

### Filesystem Permission Errors & Mid-Scan Races
- **Mid-scan vanished files (`ENOENT`)**: Silently skip (benign race when files change between `ReadDir` and `Lstat`/`Stat`).
- **Unreadable directories or files (`EACCES`)**: Print a warning to stderr naming the path and continue scanning remaining directories/files during both `init` and audit listing. This is a non-fatal warning and does **not** change exit status from `0`.

### Signal Interruption (`SIGINT` / `SIGTERM`)
- Wire `signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)` at the CLI root so cancellation propagates to all worker pools and triggers process-group termination (`-pgid`) for all active subprocess Sources.
- During `crumb init`, clean up any in-progress temporary Baseline file without modifying any existing `baseline.json`.
- Exit with standard Unix signal exit codes (`130` for `SIGINT`, `143` for `SIGTERM`).

### Runaway Subprocess Output Bounds
- **Stdout**: Cap total read per subprocess Source at **32 MiB** and single NDJSON line length at **1 MiB**. Exceeding either limit terminates the subprocess process group (`-pgid`) and fails that Source with a size-limit error.
- **Stderr**: Cap captured diagnostics at **64 KiB**, truncating cleanly with a `... (truncated)` marker rather than failing on verbose stderr.
