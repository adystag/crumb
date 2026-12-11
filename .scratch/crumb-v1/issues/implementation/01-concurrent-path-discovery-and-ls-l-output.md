# 01: Concurrent $PATH discovery and ls -l output

**What to build:** A runnable `crumb` CLI binary that audits `$PATH` concurrently using machine-bounded concurrency and renders discovered **Entries** in an aligned `ls -l`-style table on stdout, along with `crumb version` / `--version`, `--concurrency` (`-j`), `--verbose` (`-v`), and clean `SIGINT`/`SIGTERM` cancellation. Since no Baseline exists yet, `crumb` lists all discovered `$PATH` Entries and emits a one-line notice on stderr suggesting `crumb init`.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] Running `crumb` scans `$PATH` directories concurrently using a bounded worker pool capped by default at `min(clamp(runtime.GOMAXPROCS(0), 1, 16), max(1, softNofile/8))`, scanning entries sequentially within each directory (never spawning one goroutine per file).
- [ ] `--concurrency` / `-j` overrides the worker cap (rejecting values `<= 0` with exit `1`, and clamping explicit values `>= 1` to `max(1, softNofile/8)`).
- [ ] `$PATH` preparation skips empty segments, explicit relative segments (`!IsAbs`), and non-existent directories; canonicalizes directory symlinks (collapsing Linux merged-`/usr` aliases like `/bin -> /usr/bin`); and deduplicates canonical directories before scanning.
- [ ] Within each scanned directory, an Entry qualifies if it is a regular file—or a symlink resolving to a regular file—with executable bits (`0o111`), skipping directories, special files, and dangling symlinks; identity is `canonical_parent_dir + binary_name` (preserving distinct shadowing binaries across different directories per ADR-0001).
- [ ] `ls -l` metadata (`mode`, `owner`, `group`, `size`, `mod_time`, `symlink_target`) is collected via `lstat` and `readlink` with per-run cached UID/GID lookups (falling back to numeric IDs if unresolved).
- [ ] Discovered Entries are sorted canonically by `(source, id)` regardless of goroutine completion order, and printed to stdout as an aligned flat `ls -l`-style table with human-readable sizes, standard `ls -l` timestamps (`Jan _2 15:04` within 6 months; `Jan _2  2006` older), `[path]` source column, full path, and `-> target` for symlinks.
- [ ] Missing Baseline emits a one-line notice to stderr while keeping stdout clean and exiting `0`.
- [ ] Mid-scan `ENOENT` races are skipped silently; unreadable (`EACCES`) directories or files emit a non-fatal warning to stderr and continue without changing exit status from `0`.
- [ ] `SIGINT` and `SIGTERM` cleanly cancel all workers via root `context.Context` and exit `130` / `143`; `crumb version` and `--version` print the version.
- [ ] `gofmt -l .`, `go vet ./...`, and `go test -race ./...` pass with unit and integration tests covering concurrent `$PATH` scanning, symlink aliasing vs. shadowing, `EACCES`, and `ls -l` formatting.
