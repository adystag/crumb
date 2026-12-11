# Define the Source domain model and item identity

Type: grilling
Status: resolved
Blocked by: 01

## Question

Informed by [Research nvm and flatpak discovery mechanisms on Linux](./01-research-nvm-and-flatpak-discovery.md), what is the canonical domain model for discovered items across heterogeneous Sources (`$PATH`, `nvm`, `flatpak`, and runtime extensions), and how does Crumb identify and deduplicate them against the Baseline?

Decisions to resolve:
- **Canonical domain terminology**: What should we name a single discovered binary/application in `GLOSSARY.md` (e.g., Entry, Artifact, Record, Crumb)?
- **Item attributes & identity key**: What metadata an item carries (including what's needed to support `ls -l`-style listing such as path, permissions, size, mtime, and symlink target where applicable, vs what non-filesystem Sources like `flatpak` provide) and what uniquely identifies an item when comparing against the Baseline? For example:
  - In `$PATH`: binary name only vs full path `(dir, name)` vs resolved symlink target? What if the same binary name appears in two `$PATH` directories (shadowing) or `/bin` and `/usr/bin` symlink to the same directory?
  - In `nvm`: should Crumb list Node versions, globally installed npm CLI tools per version, or all binaries across all installed versions (not just the active one)?
  - In `flatpak`: Application ID (e.g., `org.mozilla.firefox`) + installation scope (`user`/`system`), or exported binary name?
- **Cross-Source overlap & deduplication**: When a tool appears in both `$PATH` and another Source (e.g., active `nvm` version's `bin/` is in `$PATH`, or `flatpak`'s `exports/bin` is in `$PATH`), should Crumb deduplicate it, attribute it to the more specific Source, or report both under their respective Sources?

## Answer

Recorded in [GLOSSARY.md](../../../GLOSSARY.md) and [ADR-0001: Entry Identity and Source Ownership](../../../docs/adr/0001-entry-identity-and-source-ownership.md).

### Canonical Terminology
- **Entry**: A single installed executable or application discovered by a Source, uniquely identified within its Source for Baseline comparison (`_Avoid_: item, artifact, binary, record`).

### Runtime Entry Model vs. Baseline Projection
- **Runtime `Entry`** (returned by Sources during discovery):
  - **Core required fields**:
    - `source` (`string`): Source name (e.g., `"path"`, `"nvm"`, `"flatpak"`, or custom plugin name).
    - `id` (`string`): Source-scoped stable identity key used for Baseline comparison.
    - `name` (`string`): Human-facing executable or application name.
  - **Optional filesystem / `ls -l` metadata**:
    - `path` (`string`): Discovered filesystem path when applicable (also evaluated by Exempt Path and Ignored Path rules).
    - `mode`, `owner`, `group`, `size`, `mod_time`, `symlink_target`: Populated automatically by Crumb via `lstat` for any Entry carrying a `path` (`$PATH`, `nvm`, or runtime plugins reporting paths). Non-filesystem Sources (like `flatpak`) populate what they have (e.g., `size`) and leave unavailable file stats empty to render as placeholders in `ls -l` output.
  - **Optional Source-specific metadata**:
    - `metadata` (`map[string]string`): Ecosystem-specific details (e.g., `nvm` `node_version`; `flatpak` `installation`, `branch`, `origin`, `version`, `arch`) exposed in structured output (`--json`) and optional display.
- **Baseline JSON projection**:
  - `baseline.json` persists only the stable identity record (`source`, `id`, `name`, and optional `path`), omitting volatile `ls -l` stats (`mode`, `owner`, `group`, `size`, `mod_time`, `symlink_target`).
  - Baseline comparison matches strictly on the composite key **`(source, id)`**.

### Per-Source Discovery & Identity Rules
- **`$PATH` (`source = "path"`)**:
  - `id` = `filepath.Join(canonical_parent_dir, name)`, collapsing directory aliases (e.g., merged-`/usr` `/bin -> /usr/bin`) while keeping distinct directories separate so newly installed shadowing binaries (e.g., `/usr/local/bin/python3` over `/usr/bin/python3`) are detected and both copies are reported if both are post-Baseline.
- **`nvm` (`source = "nvm"`)**:
  - Discovers all executables in `$NVM_DIR/versions/node/<version>/bin/` across **all installed Node versions** (active and inactive), resolving `$NVM_DIR` via `$NVM_DIR` → `$XDG_CONFIG_HOME/nvm` (if set) → `~/.config/nvm` → `~/.nvm`.
  - Modern layout only (`versions/node/<version>/bin`); legacy pre-2015 Node `< v0.12.0` and `io.js` layouts are skipped.
  - `id` = canonical full path (encoding both Node version and binary name); `metadata["node_version"] = <version>`.
- **`flatpak` (`source = "flatpak"`)**:
  - Discovers **applications only** (`flatpak list --app --columns=...`), excluding runtimes and extensions.
  - `id` = `<installation>/<application>/<arch>/<branch>` (intentionally excluding `version` so routine app updates do not trigger false drift).
  - Non-filesystem Entry (`path` is empty, governed by Source-level enable/exempt rather than path rules); populates `size` and `metadata` (`installation`, `arch`, `branch`, `origin`, `version`, `display_name`).

### Cross-Source Ownership & Deduplication
- **Up-front ownership**: When `nvm` is enabled, `$PATH` automatically skips directories under `$NVM_DIR`; when `flatpak` is enabled, `$PATH` automatically skips Flatpak `exports/bin` directories.
- **General canonical-path precedence**: Across all enabled Sources (including user-defined runtime plugins), if a specialized Source and `$PATH` both emit an Entry with the same canonical `path`, **the specialized Source wins** and the duplicate `$PATH` Entry is dropped.
