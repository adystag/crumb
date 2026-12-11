# 02: Baseline initialization, diffing, and crumb status

**What to build:** Full **Baseline** lifecycle on Linux: `crumb init` atomically snapshots all discovered Entries to a schema-versioned JSON file, warns and refuses on re-init unless `--force` is passed, subsequent `crumb` runs list only newly added Entries (unless `--all` is passed), corrupt or incompatible Baselines fail hard, and `crumb status` provides read-only Baseline inspection.

**Blocked by:** 01 (Concurrent $PATH discovery and ls -l output)

**Status:** ready-for-agent

- [ ] Baseline location follows precedence: `--baseline <path>` > `CRUMB_BASELINE` env var > `$XDG_STATE_HOME/crumb/baseline.json` (falling back to `~/.local/state/crumb/baseline.json`).
- [ ] `crumb init` writes a schema-versioned JSON envelope (`schema_version: 1`, RFC 3339 UTC `created_at`, `crumb_version`, sorted `sources`, and `(source, id)`-sorted `items` storing only stable identity fields `source`, `id`, `name`, and optional `path`—no volatile `ls -l` stats).
- [ ] Baseline writes are atomic (creating parent directories, writing to a temp file in the target directory, syncing, and renaming), cleaning up any temp file on error or `SIGINT`/`SIGTERM` without touching an existing Baseline.
- [ ] Running `crumb init` when a Baseline file already exists (even if corrupt) prints a warning to stderr (including existing `created_at` when readable) and exits `1` without modifying the file; passing `--force` (`-f`) performs a clean atomic overwrite with no `.bak` file left behind.
- [ ] During audit (`crumb`), Entries matching `(source, id)` in the Baseline are suppressed so only newly added Entries are printed; passing `--all` (`-a`) bypasses Baseline suppression and lists all discovered Entries.
- [ ] When a Baseline file exists on disk but is unreadable, invalid JSON, or has an unsupported `schema_version`, `crumb` and `crumb status` fail hard with a clear error on stderr and exit `1` (never falling back to no-Baseline mode).
- [ ] `crumb status` prints read-only Baseline metadata (Baseline path, `created_at`, `crumb_version`, recorded Sources, and Entry counts per Source), with a clean message if no Baseline exists yet.
- [ ] `go test -race ./...` passes with tests covering atomic write/re-init refusal/`--force`, Baseline diffing and `--all`, corrupt/unsupported schema errors, and `crumb status`.
