# Crumb v1 Specification

**Crumb** is a Linux-only, non-interactive CLI tool for personal inventory and setup-drift auditing. It discovers installed executables and applications across `$PATH`, `nvm`, `flatpak`, and user-defined runtime plugins, and reports **Entries** added since a manually captured **Baseline** (plus any Entries matched by **Exempt Paths** or **Exempt Sources**).

- **Domain Glossary**: [GLOSSARY.md](../../GLOSSARY.md)
- **Architectural Decisions**:
  - [ADR-0001: Entry Identity and Source Ownership](../../docs/adr/0001-entry-identity-and-source-ownership.md)
  - [ADR-0002: Runtime Source Plugin Protocol](../../docs/adr/0002-runtime-source-plugin-protocol.md)
- **Primary-Source Research**: [nvm-and-flatpak-discovery.md](./research/nvm-and-flatpak-discovery.md)
- **Wayfinder Map**: [map.md](./map.md)

---

## 1. Scope & Non-Goals

### In Scope (v1)
- **Target OS**: Linux only (POSIX paths, `lstat`/`stat`, Linux `Setpgid`, `RLIMIT_NOFILE`, XDG Base Directories).
- **Audit goal**: Additions-only personal inventory & setup-drift tracking (Entries not suppressed by the Baseline, plus Exempt Path and Exempt Source Entries).
- **Built-in Sources**: `path` (`$PATH`), `nvm`, and `flatpak`.
- **Extensibility**: Hybrid model—internal Go `Source` interface for built-ins plus explicitly configured external command plugins over NDJSON.
- **Concurrency**: Machine-bounded concurrent discovery across Sources and filesystem directories.
- **Interface**: Non-interactive CLI with `ls -l`-style default output, `--json`, and `--plain`.

### Out of Scope (v1)
- macOS and Windows support.
- Security / integrity monitoring (checksums, tamper detection, mtime drift alerts).
- Removal and modification tracking (reporting deleted or replaced Baseline Entries).
- Direct OS package database parsing (`dpkg`, `rpm`, `pacman`) and GUI discovery beyond Sources.
- Built-in Sources beyond `path`, `nvm`, and `flatpak` (other ecosystems use runtime plugins).
- Flatpak runtimes/extensions (`--runtime`) and legacy pre-2015 `nvm` layouts (Node `< v0.12.0`, `io.js`).
- Auto-discovered plugin executables (`crumb-source-*` on `$PATH` or plugin directories).
- Granular Baseline editing (per-item add/remove) and per-source partial `init` (`init --source`).
- Glob patterns (`*`, `**`) in path rules and stateful config-mutating CLI subcommands.
- TUI and background daemon / filesystem watchers.

---

## 2. Domain Model & Entry Identity

Use the canonical vocabulary in [GLOSSARY.md](../../GLOSSARY.md): **Entry**, **Baseline**, **Source**, **Exempt Path**, **Ignored Path**.

### 2.1 Runtime `Entry` Model
Every Source returns `[]Entry`:

| Field | Type | Required | Description |
|---|---|---|---|
| `Source` | `string` | Yes | Source name (`"path"`, `"nvm"`, `"flatpak"`, or custom plugin name). Always stamped by Crumb. |
| `ID` | `string` | Yes | Source-scoped stable unique key used for Baseline diffing. |
| `Name` | `string` | Yes | Human-facing executable or application name (e.g., `rg`, `tsc`, `org.mozilla.firefox`). |
| `Path` | `string` | Optional | Discovered filesystem path when applicable; evaluated by Exempt/Ignored Path rules. Empty for non-filesystem Sources (`flatpak`). |
| `Mode` | `fs.FileMode` | Optional | File mode/permissions from `os.Lstat` (for `ls -l` rendering). |
| `Owner` | `string` | Optional | Resolved username (or numeric UID fallback) from `os.Lstat`. |
| `Group` | `string` | Optional | Resolved group name (or numeric GID fallback) from `os.Lstat`. |
| `Size` | `*int64` | Optional | Size in bytes (from `os.Lstat` for files; parsed installed size for `flatpak`; optional plugin value). |
| `ModTime` | `*time.Time` | Optional | Modification timestamp from `os.Lstat`. |
| `SymlinkTarget` | `string` | Optional | Link target from `os.Readlink` when `Mode&fs.ModeSymlink != 0`. |
| `Metadata` | `map[string]string` | Optional | Source-specific key-value metadata (e.g., `node_version`, `installation`, `branch`, `origin`, `version`, `arch`, `display_name`). |

For any Entry carrying a non-empty `Path`, Crumb populates `Mode`, `Owner`, `Group`, `Size`, `ModTime`, and `SymlinkTarget` automatically via `os.Lstat` + `os.Readlink`, caching UID→username and GID→groupname lookups in memory per run.

### 2.2 Baseline Comparison Key
- Baseline comparison matches strictly on the composite key **`(source, id)`** (see [ADR-0001](../../docs/adr/0001-entry-identity-and-source-ownership.md)).
- Volatile `ls -l` stats (`mode`, `owner`, `group`, `size`, `mod_time`, `symlink_target`) are **never** stored in `baseline.json` and never influence drift detection.

### 2.3 Cross-Source Ownership & Deduplication
1. **Up-front directory ownership**: Built-in Sources may implement an optional internal `PathOwner` interface (`OwnedPaths() []string`). When `nvm` is enabled, `path` skips directories under `$NVM_DIR`; when `flatpak` is enabled, `path` skips Flatpak `exports/bin` directories.
2. **General canonical-path precedence**: After all enabled Sources finish discovery, if any specialized Source (built-in or custom runtime plugin) and `path` both emit an Entry with the same canonical `Path`, **the specialized Source wins** and the duplicate `path` Entry is dropped.
3. **Fallback when disabled**: If a specialized Source (e.g., `nvm`) is disabled in config, it does not claim owned paths, so `$PATH` scans whatever active directory is on `$PATH` normally.

---

## 3. Built-in Sources

All three built-in Sources (`path`, `nvm`, `flatpak`) are enabled by default and individually toggleable in config.

### 3.1 `path` (`$PATH`)
- **Directory preparation** (before spawning scan workers):
  1. Split `$PATH` by `:`, preserving order.
  2. Skip empty segments (`""`, leading/trailing `:`, `::`) and explicit relative segments (`!filepath.IsAbs(dir)`, such as `.` or `./bin`) so audits are independent of the current working directory.
  3. Silently skip non-existent directories.
  4. Exclude directories matched by **Ignored Paths** or built-in `PathOwner` directories (`$NVM_DIR`, Flatpak `exports/bin`).
  5. Canonicalize remaining directories via `filepath.EvalSymlinks` + `filepath.Clean` (collapsing Linux merged-`/usr` aliases like `/bin -> /usr/bin` and `/sbin -> /usr/sbin`) and deduplicate by canonical directory path so each real directory is scanned at most once.
- **Executable qualification** (sequential within each directory):
  - Qualify an entry if it is a regular file—or a symlink resolving via `os.Stat` to a regular file—with any executable bit set (`mode.Perm()&0o111 != 0`, matching Go's `exec.LookPath`).
  - Skip subdirectories, FIFOs, sockets, device files, and dangling symlinks.
- **Identity & metadata**:
  - `Source = "path"`
  - `Path = filepath.Join(canonicalDir, entryName)`
  - `ID = Path` (distinct directories such as `/usr/bin/python3` and `/usr/local/bin/python3` stay distinct so shadowing installations are detected; merged-`/usr` aliases collapse to one Entry).
  - `Name = entryName`
  - Populate `ls -l` stats from `os.Lstat` + `os.Readlink` (not `os.Stat`), faithfully matching `ls -l`.

### 3.2 `nvm`
- **Root resolution**: Never invoke `nvm` as a subprocess (it is strictly a shell function). Resolve the `nvm` root directory in order:
  1. `$NVM_DIR` (if set and non-empty, trailing slashes stripped)
  2. `$XDG_CONFIG_HOME/nvm` (if `$XDG_CONFIG_HOME` is set and non-empty and directory exists)
  3. `$HOME/.config/nvm` (defensive XDG fallback if directory exists)
  4. `$HOME/.nvm` (if directory exists)
  - If no `nvm` root directory exists, return `ErrUnavailable` (quietly yielding zero Entries).
- **Discovery**:
  - Scan modern `$NVM_DIR/versions/node/<version>/bin/` across **all installed Node versions** (both active and inactive). Skip pre-2015 Node `< v0.12.0` and `io.js` layouts.
  - Skip directories matched by **Ignored Paths**; scan version `bin/` directories concurrently using the shared bounded worker pool.
  - Apply the same executable qualification (`os.Stat` regular + `0o111`) and `os.Lstat` + `os.Readlink` enrichment as `path`, discovering all executables (bundled `node`/`npm`/`npx`/`corepack` and all `npm install -g` binaries).
- **Identity & metadata**:
  - `Source = "nvm"`
  - `Path = canonicalFullPath` (e.g., `/home/user/.nvm/versions/node/v22.14.0/bin/tsc`)
  - `ID = Path`
  - `Name = binaryName`
  - `Metadata = {"node_version": "<version>"}`
- **Ownership**: Implements `PathOwner`, owning canonical `$NVM_DIR`.

### 3.3 `flatpak`
- **Availability**: Look up `flatpak` via `exec.LookPath("flatpak")`. If `exec.ErrNotFound`, return `ErrUnavailable` (quietly yielding zero Entries).
- **Discovery**:
  - Execute:
    ```sh
    flatpak list --app --columns=application,arch,branch,origin,installation,name,version,size
    ```
    under the default 10-second subprocess timeout, Linux process-group cleanup (`Setpgid: true`), and output bounds (Section 4.3 / Section 8.4).
  - Because stdout is a pipe (`!isatty`), Flatpak emits headerless, unpadded, tab-separated (`\t`) lines covering `user`, `system`, and custom `/etc/flatpak/installations.d/*.conf` installations (excluding runtimes and extensions).
- **Identity & metadata**:
  - `Source = "flatpak"`
  - `ID = "<installation>/<application>/<arch>/<branch>"` (intentionally omitting `version` so routine updates do not trigger drift).
  - `Name = "<application>"` (reverse-DNS Application ID, e.g., `org.mozilla.firefox`).
  - `Path = ""` (non-filesystem Entry; controlled by Source-level enable/exempt rather than path rules).
  - `Size`: Parse Flatpak's formatted size column (e.g., `248.3 MB`, `12.4 kB`) into integer bytes when parseable; leave nil if empty/unparseable.
  - `Metadata = {"installation": ..., "arch": ..., "branch": ..., "origin": ..., "version": ..., "display_name": ...}`.
- **Ownership**: Implements `PathOwner`, owning Flatpak `exports/bin` directories (`<system_dir>/exports/bin` defaulting to `/var/lib/flatpak/exports/bin` or `$FLATPAK_SYSTEM_DIR/exports/bin`, `<user_dir>/exports/bin` defaulting to `$XDG_DATA_HOME/flatpak/exports/bin` / `~/.local/share/flatpak/exports/bin` or `$FLATPAK_USER_DIR/exports/bin`, and any `Path=...` entries configured in `/etc/flatpak/installations.d/*.conf`).

---

## 4. Extensible Source Contract & Runtime Plugins

### 4.1 Internal Go Interfaces
```go
var ErrUnavailable = errors.New("source unavailable")

type Source interface {
    Name() string
    Discover(ctx context.Context) ([]Entry, error)
}

// Optional internal interface for built-in directory-owning Sources.
type PathOwner interface {
    OwnedPaths() []string
}
```

### 4.2 Runtime Plugin Registration
- Custom Sources are declared explicitly in `config.jsonc` under `plugins` (`name`, `command` `[]string`, optional `timeout` duration string defaulting to `"10s"`, optional `enabled` defaulting to `true`).
- Config validation fails fast (exit `1`) if:
  - `name` is empty, reuses a reserved built-in name (`path`, `nvm`, `flatpak`), or duplicates another plugin's `name`.
  - `command` is empty or `command[0]` is empty.
  - `timeout` is unparseable or `<= 0`.
- Leading `~/` on `command[0]` is expanded to `$HOME`.
- No `owned_paths` plugin config field in v1; cross-Source canonical-path deduplication (Section 2.3) automatically prefers the plugin over `path`.

### 4.3 Subprocess Execution & Wire Protocol (NDJSON)
See [ADR-0002](../../docs/adr/0002-runtime-source-plugin-protocol.md):
- **Invocation**: Execute `command` directly via `exec.CommandContext` (never implicitly wrapping in `sh -c`). Set `SysProcAttr{Setpgid: true}` and kill the process group (`-pgid`) on timeout, cancellation, or stdout-limit violation.
- **Environment**: Inherit current process env plus:
  - `CRUMB_PROTOCOL_VERSION=1`
  - `CRUMB_SOURCE_NAME=<name>`
- **Exit codes**:
  - `0`: Success. Empty stdout is valid and yields zero Entries (idiomatic opt-out for shared dotfiles, e.g., `command -v cargo >/dev/null || exit 0`).
  - Non-zero or missing executable: Loud Source error reporting exit status (or exec error) and captured stderr.
- **Stdout format (JSON Lines / NDJSON)**:
  - One JSON object per line; blank/whitespace-only lines are skipped.
  - Supported fields per JSON object:
    ```json
    {"id": "...", "name": "...", "path": "...", "size": 12345, "metadata": {"k": "v"}}
    ```
  - **Ergonomic defaults**:
    - If `path` is provided (non-empty): `id` defaults to the canonicalized `path` (if omitted), `name` defaults to `filepath.Base(path)` (if omitted), and Crumb automatically enriches `ls -l` stats via `os.Lstat` + `os.Readlink` (respecting Ignored Paths).
    - If `path` is omitted: both `id` and `name` are required.
  - Crumb always overwrites `entry.Source` with the configured plugin `name`.
  - Malformed JSON or missing required fields fails the Source with a line-numbered error.
  - Duplicate `id`s emitted within the same plugin are silently deduplicated, keeping the first seen.

---

## 5. Baseline Storage & Lifecycle

### 5.1 Location & Format
- **Path precedence**: `--baseline <path>` > `CRUMB_BASELINE` env var > `$XDG_STATE_HOME/crumb/baseline.json` (fallback `~/.local/state/crumb/baseline.json`).
- **Write atomicity**: Create parent directories as needed (`0755`), write to a temporary file in the same directory (`os.CreateTemp`), `Sync`/`Close`, and atomically `os.Rename` over the target path. On any error or signal cancellation, remove the temporary file and leave any existing `baseline.json` untouched.
- **JSON Envelope (`schema_version = 1`)**:
  ```json
  {
    "schema_version": 1,
    "created_at": "2026-12-11T03:00:00Z",
    "crumb_version": "0.1.0",
    "sources": ["flatpak", "nvm", "path"],
    "items": [
      {
        "source": "path",
        "id": "/usr/bin/ls",
        "name": "ls",
        "path": "/usr/bin/ls"
      }
    ]
  }
  ```
  - `sources` is sorted lexicographically and lists the enabled Sources that completed discovery (absent built-in Sources returning `ErrUnavailable` are omitted so `crumb status` accurately reflects which ecosystems were present on the host at `init` time).
  - `items` is canonically sorted by `(source, id)` and stores only stable identity fields (`source`, `id`, `name`, optional `path` with `omitempty`).

### 5.2 Lifecycle Rules
- **No Baseline (`os.ErrNotExist`)**: Audit lists all discovered Entries (after Ignored Path filtering) to stdout, prints a one-line notice to stderr (`crumb: no baseline found; listing all discovered entries (run 'crumb init' to create one)`), and exits `0`.
- **Corrupt / unreadable / unsupported Baseline**: If the Baseline file exists but cannot be read, contains invalid JSON, or has `schema_version != 1`, audit and `status` commands fail hard with an error on stderr and exit `1` (never silently falling back to no-Baseline mode).
- **Re-running `crumb init`**: If a Baseline file already exists (even if unreadable/corrupt), `crumb init` without `--force` prints a warning to stderr (including `created_at` when readable) and exits `1` without modifying the file. With `--force`, `crumb init --force` performs a clean atomic overwrite (no `.bak` files).
- **New Source enabled after `init`**: Entries from a Source added after `init` are absent from `baseline.json` and naturally appear as newly installed until the user runs `crumb init --force`.
- **Path rules during `crumb init`**:
  - **Exempt Paths**: `init` **records** Entries under Exempt Paths into `baseline.json` (keeping Exempt Path purely an audit-time override so un-exempting a path later does not flag pre-existing binaries as newly installed).
  - **Ignored Paths**: `init` **skips** scanning Ignored Paths completely.

---

## 6. Exempt Path, Ignored Path, and Source Filtering Rules

### 6.1 Matching & Normalization
- **Path-segment prefix matching**: A rule matches if the candidate path equals the rule path or is a strict descendant underneath it on a `/` boundary (`/usr/local/bin` matches `/usr/local/bin/foo` and `/usr/local/bin/sub/bar`, never `/usr/local/bin2`; `/usr/local/bin/foo` matches that exact file). No globbing (`*`, `**`).
- **Expansion & validation**:
  - Expand leading `~/` to `$HOME` and normalize with `filepath.Clean`.
  - Non-existent paths are allowed silently (falling back to lexical normalization for portable dotfiles).
  - Relative paths are **rejected** in `config.jsonc` (exit `1`); relative paths passed via CLI flags are resolved against the current working directory.
- **Symlinks**:
  - Match against the Entry's discovered (lexical) path, while canonicalizing **directory aliases** (when paths exist on disk via `filepath.EvalSymlinks`) so Linux merged-`/usr` aliases like `/bin` and `/usr/bin` match transparently.
  - Do **not** chase individual binary symlinks to their targets (e.g., `~/.local/bin/fd -> /opt/fd/bin/fd` is evaluated by `~/.local/bin/fd`, not `/opt/fd/bin/fd`).
- **Applicability**: Path rules apply to **any Entry carrying a non-empty `Path`** (`path`, `nvm`, and filesystem-backed runtime plugins).

### 6.2 Precedence & Conflict Resolution
1. **Same-layer exact conflict**: If the exact same normalized/canonicalized path appears in both `exempt_paths` and `ignored_paths` within `config.jsonc`, or in both `--exempt-path` and `--ignore-path` on the same CLI invocation, fail fast with a validation error (exit `1`).
2. **Cross-layer override**: A CLI `--exempt-path` or `--ignore-path` flag **overrides** a conflicting config rule on the exact same normalized path.
3. **Nested paths**: **Longest matching path-segment prefix wins** (e.g., ignoring `/opt` while exempting `/opt/custom/bin`, or exempting `~/.local/bin` while ignoring `~/.local/bin/noisy`).
4. **Source-level exemption (`exempt_sources`)**: Broadest (least-specific) rule—marks all Entries from a named Source (e.g., `flatpak` or `nvm`) as exempt from Baseline suppression, while any matching **Ignored Path** still suppresses matching Entries.

### 6.3 Audit Inclusion Logic
For each discovered Entry (after cross-Source dedup and `--source` filtering):
1. If matched by an **Ignored Path** → **exclude**.
2. If `--all` is set or no Baseline exists → **include** (`exempt = false`).
3. If `(entry.Source, entry.ID)` is **not** in Baseline → **include** (`exempt = false`).
4. If `(entry.Source, entry.ID)` **is** in Baseline AND matched by an **Exempt Path** or **Exempt Source** → **include** (`exempt = true`, rendered with `[exempt]` marker).
5. Otherwise → **exclude**.

---

## 7. Bounded Concurrency & Determinism

- **Topology**:
  - Enabled **Sources** run concurrently (bounded by the worker limit) so subprocess Sources (`flatpak`, custom plugins) overlap with filesystem scans (`path`, `nvm`).
  - Filesystem directories (`$PATH` directories and `nvm` version `bin/` directories) are scanned concurrently via a bounded worker pool; entries within a single directory are scanned sequentially (never one goroutine per file).
  - Every goroutine has an explicit owner (`sync.WaitGroup` / `errgroup.Group`) and respects `context.Context` cancellation.
- **Machine-limit cap**:
  - Query Linux `RLIMIT_NOFILE` soft limit (`syscall.Getrlimit`) to compute `fdCap = max(1, softNofile/8)`.
  - Default worker count: `min(clamp(runtime.GOMAXPROCS(0), 1, 16), fdCap)` (leveraging Go 1.27's cgroup-aware `GOMAXPROCS`).
  - User override (`config.jsonc` `concurrency`, overridden by `--concurrency` / `-j`): reject values `<= 0` (exit `1`); honor any value `>= 1` clamped only to `fdCap` to prevent `EMFILE`.
- **Determinism**: Sort all merged Entries canonically by **`(source, id)`** before Baseline serialization or audit rendering.

---

## 8. Resilience, Signals, & Partial Failure Semantics

### 8.1 Source Failures
- **`ErrUnavailable`** (absent `nvm` dir or `flatpak` binary): Never an error; quietly yields zero Entries.
- **`crumb init`**: **All-or-nothing**. If any enabled Source returns a real error (timeout, non-zero exit, missing plugin executable, malformed NDJSON, stdout cap exceeded), print all Source errors to stderr, leave `baseline.json` untouched, and exit `1`.
- **Audit (`crumb`)**: **Best-effort**:
  - If **some** enabled Sources succeed and **some** fail: emit all valid Entries from succeeding Sources to stdout (sorted and filtered normally), print failing Source errors to stderr, and exit **`2`** (partial failure).
  - If **all** enabled Sources fail (zero succeeded): emit nothing to stdout, print Source errors to stderr, and exit **`1`**.

### 8.2 Filesystem Races & Permissions
- **Mid-scan `ENOENT`** (file vanishes between `ReadDir` and `Lstat`/`Stat`): Silently skip.
- **Unreadable directory or file (`EACCES`)**: Print a warning to stderr naming the path and continue scanning remaining entries, during both `init` and audit. Non-fatal—does not change exit code from `0`.

### 8.3 Signals (`SIGINT` / `SIGTERM`)
- Wire `signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)` at the CLI root.
- Cancellation immediately stops worker loops, kills all active subprocess process groups (`-pgid`), removes any in-progress temporary Baseline file without modifying an existing `baseline.json`, and exits `130` (`SIGINT`) or `143` (`SIGTERM`).

### 8.4 Subprocess Output Bounds
- **Stdout**: Cap total read at **32 MiB** and single NDJSON line length at **1 MiB**. Exceeding either kills `-pgid` and fails that Source with a size-limit error.
- **Stderr**: Cap captured diagnostics at **64 KiB**, truncating cleanly with `... (truncated)` rather than failing on verbose stderr.

---

## 9. Configuration File (`config.jsonc`)

- **Path precedence**: `--config <path>` > `CRUMB_CONFIG` env var > `$XDG_CONFIG_HOME/crumb/config.jsonc` (fallback `~/.config/crumb/config.jsonc`).
  - Missing default config file silently uses built-in defaults.
  - Missing explicit `--config` (or `CRUMB_CONFIG`) path fails with exit `1`.
- **Parsing**: Strip JSONC comments (`//` line comments, `/* ... */` block comments, preserving comment-like sequences inside JSON string literals) and trailing commas, then decode with `json.Decoder` + `DisallowUnknownFields()` so typos fail fast with exit `1`.
- **Full Schema & Defaults**:
  ```jsonc
  {
    // Optional worker cap override (>= 1, clamped to RLIMIT_NOFILE / 8).
    // Omitted or null uses machine-derived default.
    "concurrency": 8,

    // Always list Entries under these paths even if in Baseline.
    // Must be absolute or ~/...
    "exempt_paths": ["~/.local/bin"],

    // Never scan or list Entries under these paths (skipped on init too).
    // Must be absolute or ~/...
    "ignored_paths": ["/usr/sbin"],

    // Exempt entire Sources from Baseline suppression (overridden by ignored_paths).
    "exempt_sources": ["flatpak"],

    // Built-in Source toggles (all enabled by default).
    "sources": {
      "path": { "enabled": true },
      "nvm": { "enabled": true },
      "flatpak": { "enabled": true }
    },

    // Runtime plugin Sources (NDJSON on stdout).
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

---

## 10. CLI Interface, Output Formats, & Exit Codes

### 10.1 Commands & Flags
| Command | Purpose | Command-Specific Flags |
|---|---|---|
| `crumb [flags]` | Run audit (default and sole audit command; no `list` subcommand) | `--source`/`-s <name>` (repeatable), `--all`/`-a`, `--exempt-path <path>` (repeatable), `--ignore-path <path>` (repeatable), `--json`, `--plain` |
| `crumb init [flags]` | Capture Baseline across enabled Sources | `--force`/`-f`, `--ignore-path <path>` (repeatable) |
| `crumb status` | Read-only Baseline info (`path`, `created_at`, `crumb_version`, recorded Sources, counts) | `--json` (optional convenience) |
| `crumb sources` | List configured Sources (built-in + plugins, enabled/disabled, exempt status) | `--json` (optional convenience) |
| `crumb version` | Print Crumb version (also `--version`) | — |

**Global flags** (all commands): `--config <path>`, `--baseline <path>`, `--concurrency`/`-j <n>`, `--verbose`/`-v`, `--help`/`-h`.

**Validation**:
- Passing `--json` and `--plain` together fails fast with exit `1`.
- Passing an unknown Source name to `--source` fails fast with exit `1`.

### 10.2 Output Formats
- **Default (`ls -l`-style flat aligned table)**:
  - Columns: `mode`, `owner`, `group`, human-readable `size` (bytes up to 1023, then `K`/`M`/`G`/`T` with 1 decimal under 10), `mtime` (`Jan _2 15:04` within last 6 months; `Jan _2  2006` older), `[source]`, display target (`path` for filesystem Entries; `<name> (<installation>, <branch>)` for `flatpak`; `<name>` for non-path plugins), `-> <symlink_target>` when symlink, and trailing `[exempt]` when `exempt == true`.
  - Unavailable filesystem columns render as `----------` (mode) and `-` (owner, group, size, mtime).
  - Example:
    ```text
    -rwxr-xr-x  adystag adystag  4.2M Dec 11 10:15  [path]     /usr/local/bin/rg
    lrwxrwxrwx  adystag adystag    38 Dec 10 08:40  [path]     /home/adystag/.local/bin/fd -> /opt/fd/bin/fd  [exempt]
    lrwxrwxrwx  adystag adystag    41 Dec 09 14:22  [nvm]      /home/adystag/.nvm/versions/node/v22.14.0/bin/tsc
    ----------  -       -       248M  -             [flatpak]  org.mozilla.firefox (user, stable)
    ```
- **`--json`**:
  - Emits a JSON array (`[]` when empty, never `null`):
    ```json
    [
      {
        "source": "path",
        "id": "/usr/local/bin/rg",
        "name": "rg",
        "exempt": false,
        "path": "/usr/local/bin/rg",
        "mode": "-rwxr-xr-x",
        "owner": "adystag",
        "group": "adystag",
        "size": 4404019,
        "mod_time": "2026-12-11T10:15:00+07:00"
      }
    ]
    ```
  - Optional fields (`path`, `mode`, `owner`, `group`, `size`, `mod_time`, `symlink_target`, `metadata`) use `omitempty`.
- **`--plain`**:
  - One Entry per line: `path` when non-empty, otherwise `id` (clean for piping to `xargs`, `fzf`, `wc -l`).

### 10.3 Streams & Exit Codes
- **`stdout`**: Strictly command data.
- **`stderr`**: All notices, warnings, errors, and `--verbose` diagnostics.
- **Exit codes**:
  - `0` — Success (including no-Baseline listing and non-fatal `EACCES` warnings).
  - `1` — Fatal/general error (CLI usage, invalid flags, config validation, corrupt/unsupported Baseline, re-init without `--force`, `init` aborted by Source failure, all enabled Sources failed on audit).
  - `2` — Partial audit failure (at least one Source succeeded and emitted output to stdout, while one or more other Sources failed).
  - `130` — Interrupted by `SIGINT`.
  - `143` — Interrupted by `SIGTERM`.

---

## 11. Suggested Go Package Layout & Verification Criteria

Following [effective-go](../../.agents/skills/effective-go/SKILL.md) (short focused packages, consumer-defined small interfaces, zero third-party config parser dependencies):

```text
cmd/crumb/main.go        # Entrypoint, signal.NotifyContext, exit-code dispatch
internal/
  cli/                   # Subcommand & flag parsing, wiring
  config/                # JSONC comment/trailing-comma stripper, config loader & validation
  model/                 # Entry, AuditEntry, Baseline structs & canonical sorting
  filter/                # Exempt/Ignored path matching, directory-alias canonicalization, precedence
  baseline/              # Atomic JSON load/save, schema validation, status inspection
  source/                # Source & PathOwner interfaces, ErrUnavailable, lstat/UID-GID cache
    pathsrc/             # $PATH directory prep, bounded directory worker pool
    nvm/                 # $NVM_DIR resolution, modern versions/node/*/bin scanner
    flatpak/             # flatpak list --app TSV parser & exports/bin ownership
    plugin/              # Runtime NDJSON subprocess adapter, Setpgid, output caps
  audit/                 # Concurrent Source runner, cross-Source dedup, Baseline diffing
  output/                # ls -l table formatter, JSON formatter, plain formatter
```

### Verification Checklist for Implementation
- `gofmt -l .` produces empty output; `go vet ./...` and `go test -race ./...` pass.
- Unit & integration tests cover:
  - JSONC stripping (strings containing `//` and `/*`, nested/block comments, trailing commas, unknown fields rejected).
  - Path rules (segment boundaries, `~/` expansion, merged-`/usr` directory aliases, non-chased binary symlinks, longest-prefix precedence, CLI override vs same-layer conflict error, Source-level exempt overridden by Ignored Path).
  - Baseline lifecycle (atomic write, missing file notice, corrupt/future-schema hard fail, re-init refusal vs `--force`, Exempt recorded / Ignored skipped on `init`).
  - Entry identity & dedup (`$PATH` shadowing vs alias collapse, `nvm` active+inactive + `$NVM_DIR` exclusion, `flatpak` TSV parsing + version-independent ID, custom plugin canonical-path precedence over `$PATH`).
  - Runtime plugin protocol (NDJSON `path` defaults, malformed line numbers, duplicate ID dedup, `Setpgid` timeout kill, 32 MiB stdout / 1 MiB line / 64 KiB stderr caps, exit `0` empty stdout).
  - Bounded concurrency (machine cap formula with `GOMAXPROCS` and `RLIMIT_NOFILE`, deterministic `(source, id)` ordering under `-race`).
  - Partial failure & signals (all-or-nothing `init`, audit exit `2` partial vs exit `1` all-failed, `EACCES` warn + exit `0`, `SIGINT`/`SIGTERM` cleanup).
  - Output formats (`ls -l` alignment, symlinks, non-filesystem placeholders, `[exempt]` tag, `--json` `[]`, `--plain`).
