# Design Exempt Path and Ignored Path rules

Type: grilling
Status: resolved

## Question

How should **Exempt Paths** (always listed even if in Baseline) and **Ignored Paths** (never listed) be specified, matched, and resolved?

Decisions to resolve:
- **Matching semantics**: Do path rules match exact directories only, directory subtrees (recursive prefix), glob patterns, or individual binary paths?
- **Symlink handling**: When a `$PATH` entry or binary is a symlink (e.g., `/bin -> /usr/bin` on modern Linux, or `~/.local/bin/foo -> /opt/foo/bin/foo`), do path rules match the `$PATH` entry path, the resolved target path, or both?
- **Precedence & conflicts**: What wins when a path matches both an Exempt Path and an Ignored Path, or when nested rules conflict (e.g., Ignored `/usr/local/bin` vs Exempt `/usr/local/bin/custom`, or most-specific-rule wins)?
- **Scope across Sources**: Do Exempt Paths and Ignored Paths apply strictly to `$PATH` (and filesystem paths reported by other Sources like `nvm`), or should there also be Source-level exempt/ignore controls (e.g., exempting an entire Source like `flatpak`)?
- **Configuration surface**: Are path rules managed via config file, CLI flags (for one-off overrides), dedicated subcommands, or a combination?

## Answer

### Matching Semantics & Normalization
- **Path-segment prefix matching**: Rules match the exact normalized path or any descendant underneath it on strict path-segment boundaries (so `/usr/local/bin` matches `/usr/local/bin/foo` and `/usr/local/bin/sub/bar`, never `/usr/local/bin2`; `/usr/local/bin/foo` matches that exact binary). Glob patterns (`*`, `**`) are out of scope for v1.
- **Expansion & validation**:
  - Leading `~/` expands to the current user's home directory, followed by `filepath.Clean`.
  - Non-existent paths are allowed silently (for portable dotfiles), falling back to lexical normalization.
  - Relative paths are **rejected** in the config file (must be absolute or `~/...`), while relative paths passed via CLI flags are resolved against the current working directory.

### Symlink Handling
- Match against the item's **discovered (lexical) path**, while canonicalizing **directory aliases** (when paths exist on disk) so Linux merged-`/usr` aliases like `/bin` and `/usr/bin` match each other transparently.
- Do **not** chase individual binary symlinks to their targets (e.g., `~/.local/bin/mytool -> /opt/mytool/bin/mytool` is evaluated by its discovered location under `~/.local/bin`, not `/opt/mytool`).

### Precedence & Conflict Resolution
- **Nested paths**: Most-specific (longest matching path-segment prefix) rule wins, allowing e.g. ignoring `/opt` while exempting `/opt/custom/bin`, or exempting `~/.local/bin` while ignoring `~/.local/bin/noisy`.
- **Same-path conflicts**:
  - Within the same layer (both in config, or both `--exempt-path` and `--ignore-path` on the same CLI invocation) after canonicalization: **fail fast with a validation error**.
  - Across layers: **CLI flags override** matching config rules on the same normalized path.
- **Source-level exemption vs. Ignored Path**: Source-level exemption is the broadest (least-specific) rule—any more-specific **Ignored Path** still suppresses matching items from that Source.

### Scope Across Sources & Configuration Surface
- **Path rules**: Apply to **any item that carries a filesystem path** (`$PATH`, `nvm`, and runtime plugin Sources reporting paths), not exclusively `$PATH`.
- **Source-level controls**: v1 also supports **Source-level exemption** (e.g., exempting `flatpak` so all its apps are always listed even if in Baseline), while disabling a Source acts as Source-level ignore.
- **Surface**: Persistent rules live in the config file; one-off per-run additions/overrides are passed via repeatable CLI flags (`--exempt-path`, `--ignore-path`). Stateful config-mutating subcommands are out of scope for v1.
