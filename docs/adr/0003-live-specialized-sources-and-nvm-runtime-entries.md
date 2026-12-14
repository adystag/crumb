# Live Specialized Sources, nvm Runtime Entries, and Exempt-Only Filtering

Status: accepted

Crumb's `nvm` Source reports one path-backed Entry per installed Node.js version directory (`<canonical_nvm_dir>/versions/node/<version>`, requiring an executable `bin/node` and deduplicating symlink aliases in favor of real directories) rather than scanning every executable inside `<version>/bin/`. Because `nvm` no longer claims `$NVM_DIR` via `PathOwner`, `$PATH` continues to discover the active Node version's `bin/*` executables (including active global npm CLIs), and `$NVM_DIR` is automatically added as an Exempt Path when `nvm` is enabled so switching versions with `nvm use` stays consistent without baseline mismatch. Specialized built-in Sources (`nvm` and `flatpak`) are reported live and are never snapshotted during `crumb init` or suppressed by the Baseline, while `$PATH` and user plugins remain baselined (and `flatpak` keeps `PathOwner` for `exports/bin` to avoid duplicating Flatpak apps under `$PATH`). Finally, `Ignored Path` (`ignored_paths` / `--ignore-path`) and per-Entry `[exempt]` markers are removed, leaving only Exempt Paths and Exempt Sources.

## Considered Options

- **Keeping `nvm` as a `PathOwner` so `$PATH` skips `$NVM_DIR`**: Rejected because the active Node version's executable `$PATH` entries (including global npm CLIs like `tsc`) would disappear completely from audit output.
- **Snapshotting `nvm` and `flatpak` in the Baseline by default**: Rejected because specialized ecosystems represent intentionally installed runtimes and applications that should always appear live, whereas the Baseline is meant to filter out pre-existing `$PATH` and plugin executables.
- **Bumping Baseline `schema_version` for the new `nvm` Entry identity**: Deferred while Crumb is pre-1.0 (`v0.1.0`); existing baselines remain valid because `nvm` and `flatpak` are no longer suppressed against the Baseline.

## Consequences

- `crumb init` and `crumb status` only track baselined Sources (`$PATH` and plugins); `crumb sources` marks `nvm` and `flatpak` as exempt by default.
- Switching versions with `nvm use` keeps all installed Node versions visible under `[nvm]` while `[path]` reflects whichever Node version's `bin/` is currently active on `$PATH` (global npm CLIs installed in inactive Node versions are not shown while inactive).
- Existing configs containing `ignored_paths` or CLI invocations passing `--ignore-path` fail fast with an error, and audit output omits `[exempt]` markers and the JSON `"exempt"` field.
