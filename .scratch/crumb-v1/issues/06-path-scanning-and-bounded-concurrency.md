# Design PATH scanning and bounded concurrency

Type: grilling
Status: resolved
Blocked by: 04

## Question

Aligning with [Define the Source domain model and item identity](./04-source-domain-model-and-item-identity.md), how should `$PATH` binary discovery work on Linux, and how should Crumb bound concurrency across `$PATH` directories and Sources?

Decisions to resolve:
- **Executable qualification**: Which directory entries in a `$PATH` segment count as binaries (regular files with executable bit for current user, symlinks resolving to executable regular files, ignoring directories/FIFOs/dangling symlinks, handling empty `$PATH` segments meaning `.`)?
- **Duplicate & aliased `$PATH` directories**: How to handle repeated entries in `$PATH` and merged-`/usr` symlinks (`/bin` -> `/usr/bin`, `/sbin` -> `/usr/sbin`) so directories are not scanned redundantly or double-counted?
- **Concurrency topology**: Should concurrency run across `$PATH` directories, across Sources in parallel, or both under a shared concurrency budget?
- **Machine-limit bounding**: How should the concurrency cap be calculated by default (e.g., derived from `runtime.GOMAXPROCS(0)` / `runtime.NumCPU()`, with a reasonable ceiling for filesystem I/O and open file descriptors) and should users be able to override it via flag/config?
- **Deterministic output**: Ensuring concurrent scanning always produces stable, deterministic ordering for both Baseline serialization and CLI output.

## Answer

### `$PATH` Directory Preparation & Deduplication
- Split `$PATH` in order before spawning workers:
  - Skip empty segments (`""`, leading/trailing `:`, `::`) and explicit relative segments (`!filepath.IsAbs(dir)`, such as `.` or `./bin`) so `$PATH` audits never depend on the current working directory.
  - Silently skip non-existent directories.
  - Filter out configured **Ignored Paths** and built-in Source-owned directories (`$NVM_DIR` when `nvm` is enabled; Flatpak `exports/bin` when `flatpak` is enabled).
  - Canonicalize directory symlinks via `filepath.EvalSymlinks` + `filepath.Clean` (collapsing merged-`/usr` aliases like `/bin -> /usr/bin`) and deduplicate by canonical directory path so each real directory is scanned at most once.

### Executable Qualification & `ls -l` Metadata
- Within each scanned directory (`$PATH` and `nvm` version `bin/` directories):
  - Qualify an entry as a discoverable binary when it is a regular file—or a symlink resolving (via `os.Stat`) to a regular file—with executable permission bits set (`mode.Perm()&0o111 != 0`, matching Go's `exec.LookPath`).
  - Skip subdirectories, FIFOs, sockets, device files, and dangling symlinks.
  - Populate the Entry's `ls -l` metadata (`mode`, `owner`, `group`, `size`, `mod_time`, `symlink_target`) using **`os.Lstat` + `os.Readlink`** so symlinks render faithfully like `ls -l` (`lrwxrwxrwx ... foo -> target`).
  - Cache UID→username and GID→groupname lookups in memory per run (falling back to numeric ID strings when unresolved) to avoid redundant `/etc/passwd` and `/etc/group` lookups under concurrency.

### Bounded Concurrency Model
- **Topology**:
  - Enabled **Sources** (`path`, `nvm`, `flatpak`, and runtime plugins) run concurrently, bounded by the worker cap, so subprocess Sources overlap with filesystem scanning.
  - Filesystem directories (`$PATH` directories and `nvm` version `bin/` directories) are scanned concurrently using a bounded directory worker pool; entries *within* a single directory are scanned sequentially (never spawning one goroutine per file).
  - Every goroutine has an explicit owner (`sync.WaitGroup` / `errgroup`) and honors `context.Context` cancellation for bounded lifetimes.
- **Machine-limit cap & override**:
  - Default worker cap: `min(clamp(runtime.GOMAXPROCS(0), 1, 16), max(1, softNofile/8))`, respecting both Linux cgroup/CPU quotas (built into Go 1.27's `GOMAXPROCS`) and open file descriptor limits (`RLIMIT_NOFILE`).
  - Overridable via config (`concurrency`) and CLI flag (`--concurrency`): reject values `<= 0`; honor explicit values `>= 1` while still clamping to `max(1, softNofile/8)` to prevent `EMFILE` failures.

### Deterministic Output
- At the end of discovery (after merging Sources and applying canonical-path ownership deduplication), sort all Entries canonically by **`(source, id)`**, ensuring deterministic `baseline.json` diffs and reproducible CLI output regardless of goroutine completion order.
