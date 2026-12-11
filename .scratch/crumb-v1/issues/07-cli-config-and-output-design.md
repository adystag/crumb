# Design CLI interface, configuration, and output format

Type: grilling
Status: resolved
Blocked by: 02, 03, 05, 06, 08

## Question

Bringing together [Design Baseline lifecycle and storage](./02-baseline-lifecycle-and-storage.md), [Design Exempt Path and Ignored Path rules](./03-exempt-and-ignored-path-rules.md), [Design the extensible Source contract and runtime plugin model](./05-extensible-source-contract-and-plugins.md), [Design PATH scanning and bounded concurrency](./06-path-scanning-and-bounded-concurrency.md), and [Design partial failure and resilience semantics](./08-partial-failure-and-resilience-semantics.md), what should Crumb's CLI command surface, configuration file, and output formats look like for v1?

Decisions to resolve:
- **Commands & invocation**: Exact subcommands and default behavior (e.g., `crumb` or `crumb list` / `crumb audit`, `crumb init`, `crumb sources`, `crumb baseline`?).
- **Flags & filtering**: Flags for filtering by Source, showing all items ignoring Baseline, overriding concurrency/config/baseline paths, forcing re-init, and toggling output format.
- **Configuration file**: Location (XDG config dir), format (TOML, YAML, or JSON), and schema tying together Exempt Paths, Ignored Paths, built-in Source toggles, runtime Source definitions, and concurrency settings.
- **Output formats**: Default human-readable presentation modeled after **`ls -l`** (which metadata columns to show—e.g., mode/permissions, owner/group, size, modified time, symlink `-> target`, source, path/name, exempt indicator—and how non-filesystem Sources like `flatpak` or runtime plugins render in that `ls -l`-style layout), plus machine-readable output (e.g., `--json`, plain names for piping).
- **Exit codes & streams**: Conventions for stdout (audit data) vs stderr (warnings, missing-baseline notices, source errors) and exit codes.

## Answer

### CLI Command Surface
- `crumb [flags]` — default and sole audit command (no redundant `crumb list` subcommand); lists post-Baseline and Exempt Entries.
- `crumb init [--force] [--ignore-path ...]` — captures the Baseline across all enabled Sources.
- `crumb status` — read-only inspection of Baseline metadata (path, `created_at`, `crumb_version`, recorded Sources, Entry counts).
- `crumb sources` — lists configured Sources (built-in + custom plugins, enabled/disabled, exempt status).
- `crumb version` (and `--version`) — prints the Crumb version.

### CLI Flags
- **Global**:
  - `--config <path>` (overrides `CRUMB_CONFIG` and XDG default)
  - `--baseline <path>` (overrides `CRUMB_BASELINE` and XDG default)
  - `--concurrency <n>`, `-j <n>` (overrides config `concurrency`)
  - `--verbose`, `-v` (surface extra diagnostics such as skipped relative `$PATH` segments and subprocess stderr)
  - `--help`, `-h`
- **Audit (`crumb [flags]`)**:
  - `--source <name>`, `-s <name>` (repeatable; audit only the named Source(s))
  - `--all`, `-a` (ignore Baseline and list all discovered Entries from enabled Sources)
  - `--exempt-path <path>` (repeatable; overrides matching config path rules)
  - `--ignore-path <path>` (repeatable; overrides matching config path rules)
  - `--json` (structured JSON array output)
  - `--plain` (one `path` or `id` per line for shell piping)
  - Passing `--json` and `--plain` together fails fast with exit `1`.
- **`crumb init`**:
  - `--force`, `-f` (cleanly overwrite an existing or corrupted Baseline)
  - `--ignore-path <path>` (repeatable; skip extra paths during `init`)

### Configuration File (JSONC)
- **Location**: `$XDG_CONFIG_HOME/crumb/config.jsonc` (falling back to `~/.config/crumb/config.jsonc`), overridable via `CRUMB_CONFIG` env var and `--config <path>` CLI flag.
  - Missing default config file silently uses built-in defaults; missing explicit `--config` path fails with exit `1`.
- **Format**: JSONC supporting `//` line comments, `/* ... */` block comments, and trailing commas, stripped before strict JSON decoding (`DisallowUnknownFields` so typos fail fast; zero third-party config parser dependencies).
- **Schema**:
  ```jsonc
  {
    "concurrency": 8,
    "exempt_paths": ["~/.local/bin"],
    "ignored_paths": ["/usr/sbin"],
    "exempt_sources": ["flatpak"],
    "sources": {
      "path": { "enabled": true },
      "nvm": { "enabled": true },
      "flatpak": { "enabled": true }
    },
    "plugins": [
      {
        "name": "cargo",
        "command": ["~/.config/crumb/plugins/cargo.sh"],
        "timeout": "10s",
        "enabled": true
      }
    ]
  }
  ```

### Output Formats
- **Default (`ls -l`-style flat aligned table)**:
  - Columns: `mode`, `owner`, `group`, human-readable `size`, `mtime` (`Jan _2 15:04` within last 6 months; `Jan _2  2006` older), `[source]`, display `path` (or `name` + summary metadata for non-filesystem Sources like `org.mozilla.firefox (user, stable)`) + `-> symlink_target` for symlinks, and trailing `[exempt]` marker when shown solely due to an Exempt Path/Source despite being present in the Baseline.
  - Non-filesystem Sources (`flatpak`, non-path plugins) render unavailable file stats as `----------` / `-` placeholders.
  - Example:
    ```text
    -rwxr-xr-x  adystag adystag  4.2M Dec 11 10:15  [path]     /usr/local/bin/rg
    lrwxrwxrwx  adystag adystag    38 Dec 10 08:40  [path]     /home/adystag/.local/bin/fd -> /opt/fd/bin/fd  [exempt]
    lrwxrwxrwx  adystag adystag    41 Dec 09 14:22  [nvm]      /home/adystag/.nvm/versions/node/v22.14.0/bin/tsc
    ----------  -       -       248M  -             [flatpak]  org.mozilla.firefox (user, stable)
    ```
- **`--json`**: JSON array of Entries (`[]` when empty, never `null`), containing `source`, `id`, `name`, `exempt` (`bool`), optional `path`, `mode`, `owner`, `group`, `size` (integer bytes), `mod_time` (RFC 3339), `symlink_target`, and `metadata`.
- **`--plain`**: One Entry per line—`path` if present, otherwise `id`—for piping to `xargs`, `fzf`, or `wc -l`.

### Streams & Exit Codes
- **Streams**: `stdout` carries strictly command data; `stderr` carries all notices (no-Baseline notice), warnings (`EACCES`, re-init warning), Source errors, and verbose diagnostics.
- **Exit codes**:
  - `0` — success (including no-Baseline listing and non-fatal `EACCES` warnings)
  - `1` — fatal/general error (CLI usage, invalid flags, config validation, corrupt Baseline, re-init without `--force`, `init` aborted on Source error, all enabled Sources failed on audit)
  - `2` — partial failure on audit (at least one Source succeeded and emitted Entries to stdout, while one or more other Sources failed)
  - `130` / `143` — interrupted by `SIGINT` / `SIGTERM`
