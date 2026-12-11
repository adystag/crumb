# Crumb v1 Specification Map

Labels: `wayfinder:map`

## Destination

Produce a complete, implementable **v1 specification** (`.scratch/crumb-v1/spec.md`), backed by [GLOSSARY.md](../../GLOSSARY.md) and any qualifying ADRs in `docs/adr/`, for **Crumb**—a Linux-only, non-interactive CLI personal inventory and setup-drift auditor. Reaching the destination means every design decision is locked and ready to hand off to Go implementation (no production code written during wayfinding).

## Notes

- **Domain & standing scope**:
  - Target platform: **Linux only** for v1.
  - Primary purpose: **Personal inventory and setup drift** (reporting items added since the Baseline, plus Exempt Path items).
  - Built-in Sources: **`$PATH`**, **`nvm`**, and **`flatpak`**.
  - Extensibility: **Hybrid (Option C)**—a shared internal Go `Source` contract powering built-in Sources plus a runtime adapter for user-defined Sources without recompiling `crumb`.
  - Baseline: Manually created via `init`, snapshotting **all enabled Sources**. If never initialized, Crumb lists all discovered items. Re-running `init` warns the user.
  - Path rules: Supports both **Exempt Paths** (always listed even if in Baseline) and **Ignored Paths** (never listed).
  - Concurrency: Concurrent discovery (especially `$PATH` scanning) bounded to machine limits so Crumb does not spawn unbounded goroutines.
  - Interface: Non-interactive CLI only; default list output should resemble `ls -l` (detailed metadata columns).
- **Skills to consult**: `grilling`, `domain-modeling`, `effective-go` (when shaping Go interfaces/concurrency design), and `research` (for AFK research tickets).
- **Repo note**: This workspace is not currently a Git repository, so `research` tickets capture findings under `.scratch/crumb-v1/research/` and link them from the ticket rather than pushing a throwaway git branch.

## Decisions so far

<!-- the index: one line per closed ticket, enough to judge relevance, then zoom the link for the detail the ticket holds -->

- [Research nvm and flatpak discovery mechanisms on Linux](./issues/01-research-nvm-and-flatpak-discovery.md): `nvm` is a shell function (no binary) requiring filesystem inspection of `$NVM_DIR/versions/node/<ver>/bin` (noting `npm`/`npx`/`corepack` are also `../lib/node_modules/` symlinks and active versions overlap `$PATH`); `flatpak` is best discovered via `flatpak list --app --columns=...` (headerless TSV when piped), with unique host identity `(installation, application, arch, branch)` and `exports/bin` not on `$PATH` by default.
- [Design Baseline lifecycle and storage](./issues/02-baseline-lifecycle-and-storage.md): Schema-versioned JSON at `$XDG_STATE_HOME/crumb/baseline.json` (`CRUMB_BASELINE`/`--baseline` overrides) with atomic writes; missing file lists all items with stderr notice while corrupt/incompatible files fail hard; re-init warns and refuses unless `--force` (clean overwrite); full-snapshot only; `init` records Exempt Paths and skips Ignored Paths.
- [Design Exempt Path and Ignored Path rules](./issues/03-exempt-and-ignored-path-rules.md): Path-segment prefix matching with `~` expansion (no globs), matching discovered paths with directory-alias canonicalization (not binary symlink targets); longest-prefix wins, CLI overrides config, same-layer ties fail fast; applies to any filesystem-backed Source plus Source-level exemption (overridden by more-specific Ignored Paths); config file + repeatable CLI flags.
- [Define the Source domain model and item identity](./issues/04-source-domain-model-and-item-identity.md): Adopted **Entry** as canonical term; strict `(source, id)` Baseline matching (persisting only stable identity, not volatile `ls -l` stats); `$PATH` & modern `nvm` keyed by canonical path, `flatpak` (`--app` only, non-filesystem) keyed by `(installation, application, arch, branch)`; specialized Sources own overlapping paths over `$PATH` (captured in ADR-0001).
- [Design the extensible Source contract and runtime plugin model](./issues/05-extensible-source-contract-and-plugins.md): 2-method Go `Source` interface + internal `PathOwner` + `ErrUnavailable` sentinel for absent built-ins; runtime plugins via explicit config-declared argv commands outputting NDJSON (`path` defaults `id`/`name` + auto `lstat`), 10s default timeout with process-group cleanup, Crumb-stamped `source`, reserved built-in names (captured in ADR-0002).
- [Design PATH scanning and bounded concurrency](./issues/06-path-scanning-and-bounded-concurrency.md): Pre-filter and deduplicate canonical `$PATH` dirs (skipping empty, relative, missing, ignored, and owned dirs); qualify regular/symlink-to-regular executables (`0o111`) with `os.Lstat`+`os.Readlink` for `ls -l` metadata and cached UID/GID lookups; bounded concurrency across Sources and directories (`min(clamp(GOMAXPROCS, 1, 16), softNofile/8)`, overridable clamped to FD ceiling); canonical `(source, id)` sort.
- [Design partial failure and resilience semantics](./issues/08-partial-failure-and-resilience-semantics.md): All-or-nothing `init` (abort on any real Source error, ignoring `ErrUnavailable`); best-effort partial output + distinct partial-failure exit code on audit (general error if all Sources fail); silent skip on mid-scan `ENOENT` and non-fatal stderr warning on `EACCES`; root `signal.NotifyContext` (`SIGINT`/`SIGTERM` -> `130`/`143`) with temp-file and `-pgid` cleanup; subprocess caps at 32 MiB stdout (1 MiB/line) and 64 KiB stderr.
- [Design CLI interface, configuration, and output format](./issues/07-cli-config-and-output-design.md): Bare `crumb [flags]` audit (no `list` subcommand) plus `init`/`status`/`sources`/`version`; JSONC config at `$XDG_CONFIG_HOME/crumb/config.jsonc` with strict unknown-field validation; flat aligned `ls -l`-style default output (`[source]`, human sizes, `-> target`, `[exempt]` tag, placeholders for non-filesystem Sources) plus `--json` and `--plain`; strict stdout/stderr split and exit codes `0`/`1`/`2`/`130`/`143`.

## Not yet specified

<!-- see "Fog of war": in-scope fog you can't ticket yet; graduates as the frontier advances -->

*(None — all design decisions for v1 are resolved and ready to assemble into `.scratch/crumb-v1/spec.md`.)*

## Out of scope

<!-- see "Out of scope": work ruled beyond the destination; closed, never graduates -->

- **macOS and Windows support**: Deferred beyond v1; Linux-only for v1.
- **Security / integrity monitoring**: Checksums, tamper detection, mtime drift, and alerting are out of scope for v1 (Crumb is a personal inventory / setup-drift tool).
- **Removal and modification tracking**: Reporting baseline items that were deleted or replaced/moved is out of scope for v1; v1 reports additions only (plus Exempt Paths).
- **Direct OS package database auditing & GUI app discovery beyond Sources**: Rely on `$PATH` (which already surfaces package-manager binaries) plus `flatpak` and extensible Sources; native `dpkg`/`rpm`/`pacman` database parsing is out of scope for v1.
- **TUI and background daemon / filesystem watcher**: v1 is strictly a non-interactive CLI.
- **Built-in Sources beyond `$PATH`, `nvm`, and `flatpak`**: Additional ecosystems (`pyenv`, `mise`, `cargo`, `snap`, `AppImage`, etc.) are out of scope as v1 built-ins and should be served by the runtime extension model.
- **Granular Baseline editing and partial per-source `init`**: Per-item Baseline acknowledge/remove commands and `init --source <name>` are out of scope for v1; v1 uses full snapshots via `crumb init` / `crumb init --force` only.
- **Glob patterns in path rules & config-mutating CLI subcommands**: Path rules use path-segment prefix matching only (no `*`/`**` globs), and config edits are done directly in the config file rather than via stateful CLI subcommands in v1.
- **Flatpak runtimes/extensions and legacy pre-2015 `nvm` layouts**: `flatpak` audits applications only (`--app`), and `nvm` scans modern `$NVM_DIR/versions/node/<ver>/bin` only (excluding Node `< v0.12.0` and `io.js`).
- **Auto-discovered runtime plugin executables (`crumb-source-*`)**: Custom Sources are explicitly declared in config for v1; implicit `$PATH` / plugin-directory executable auto-discovery is out of scope for v1.
