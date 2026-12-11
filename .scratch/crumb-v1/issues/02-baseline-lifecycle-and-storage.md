# Design Baseline lifecycle and storage

Type: grilling
Status: resolved

## Question

How should Crumb create, store, warn on, and evolve the **Baseline** on Linux?

Decisions to resolve:
- **Storage location & format**: Where does the Baseline live by default (XDG state/data dir, override via env/flag), and what file format should it use (JSON, SQLite, plain text, etc.)?
- **No-Baseline behavior**: When `init` has never been run, confirm exact output and whether Crumb emits any notice/hint on stderr while listing all discovered items.
- **Re-init warning & flow**: When `init` is invoked and a Baseline already exists, what exact behavior should happen—warn and refuse unless `--force` is passed, prompt for interactive confirmation, or overwrite while keeping a backup?
- **Baseline evolution**: Should v1 support only full `init` snapshots, or also commands to inspect/reset/update the Baseline (e.g., acknowledging newly installed items without a full re-init)?
- **Adding a new Source after `init`**: If a user enables a new runtime Source (or installs `flatpak`/`nvm`) *after* the Baseline was created, should all items from that new Source appear as newly installed until the Baseline is updated, or be handled differently?

## Answer

### Storage Location & Format
- **Default path**: `$XDG_STATE_HOME/crumb/baseline.json` (falling back to `~/.local/state/crumb/baseline.json` when `$XDG_STATE_HOME` is unset or empty), matching Linux XDG conventions for machine-local persistent state.
- **Overrides**: Overridable via the `CRUMB_BASELINE` environment variable and the `--baseline <path>` CLI flag (flag takes precedence over env var, which takes precedence over the XDG default).
- **Format**: A single schema-versioned JSON file written atomically via temp file in the target directory + `rename` (creating parent directories as needed).
- **Top-level JSON envelope**:
  - `schema_version` (`int`, starting at `1`)
  - `created_at` (RFC 3339 UTC timestamp)
  - `crumb_version` (`string`)
  - `sources` (sorted list of Source names included in the snapshot)
  - `items` (list of snapshotted items; exact item schema deferred to [Define the Source domain model and item identity](./04-source-domain-model-and-item-identity.md))

### Lifecycle & Safety Semantics
- **No Baseline (`os.ErrNotExist`)**: Crumb lists all discovered items to stdout, prints a one-line notice to stderr explaining that no Baseline exists and suggesting `crumb init`, and exits `0`.
- **Corrupted, unreadable, or unsupported Baseline**: If the Baseline file exists but cannot be read, contains invalid JSON, or specifies an unsupported `schema_version`, audit commands fail hard with a clear error on stderr and a non-zero exit code (never silently falling back to no-Baseline mode).
- **Re-running `init` when a Baseline exists**: `crumb init` prints a warning to stderr (including the existing Baseline's `created_at` timestamp when readable) and exits non-zero without modifying the file. Passing `--force` performs a clean atomic overwrite (including over a corrupted Baseline file), leaving no `.bak` files behind.
- **Scope of Baseline mutations in v1**: Full-snapshot only (`crumb init` and `crumb init --force`), plus read-only inspection of Baseline metadata (creation timestamp, recorded Sources, counts). Granular per-item Baseline editing (`add`/`remove`) and per-source partial init (`init --source`) are out of scope for v1.
- **New Source enabled after `init`**: Items from a Source added after the Baseline was created naturally appear as newly installed until the user runs `crumb init --force`.
- **Interaction with Exempt Paths and Ignored Paths during `init`**:
  - **Exempt Paths**: `init` **does** record items in Exempt Paths into the Baseline, keeping Exempt Path purely an audit-time override (un-exempting a path later will not retroactively flag pre-existing binaries as newly installed).
  - **Ignored Paths**: `init` **skips** scanning Ignored Paths completely, so slow, noisy, or broken ignored directories are never touched during initialization either.
