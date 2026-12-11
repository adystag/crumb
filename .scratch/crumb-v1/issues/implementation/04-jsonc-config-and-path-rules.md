# 04: JSONC configuration, Exempt Paths, Ignored Paths, and Source filtering

**What to build:** Persistent JSONC configuration and full **Exempt Path**, **Ignored Path**, **Exempt Source**, and `--source` filtering across both `crumb` and `crumb init`, keeping zero third-party config parser dependencies.

**Blocked by:** 02 (Baseline initialization, diffing, and crumb status)

**Status:** ready-for-agent

- [ ] Config file resolves via `--config <path>` > `CRUMB_CONFIG` env var > `$XDG_CONFIG_HOME/crumb/config.jsonc` (fallback `~/.config/crumb/config.jsonc`); a missing default config file silently uses defaults, while a missing explicit `--config` / `CRUMB_CONFIG` path fails with exit `1`.
- [ ] JSONC parsing strips `//` line comments, `/* ... */` block comments (preserving comment-like sequences inside JSON strings), and trailing commas before strict JSON decoding (`DisallowUnknownFields` rejects typos with exit `1`).
- [ ] Supports `concurrency`, `exempt_paths`, `ignored_paths`, `exempt_sources`, and built-in `sources.<name>.enabled` toggles in config, plus repeatable `--exempt-path`, `--ignore-path`, and `--source` (`-s`) flags on `crumb` (and `--ignore-path` on `crumb init`).
- [ ] Path rules use strict path-segment prefix matching (exact path or descendant on `/` boundary, no globs), expand leading `~/`, allow non-existent paths silently, reject relative paths in config (exit `1`), and resolve relative CLI flag paths against `cwd`.
- [ ] Symlink matching evaluates discovered (lexical) paths while canonicalizing existing directory aliases (e.g., `/bin` <-> `/usr/bin` on merged-`/usr`), without chasing individual binary symlinks to their targets.
- [ ] Conflict and precedence rules: longest matching path-segment prefix wins for nested paths; CLI flags override matching config rules on the same path; same-layer exact conflicts fail fast (exit `1`); Source-level exemption (`exempt_sources`) is broadest and overridden by any matching Ignored Path.
- [ ] During `crumb init`, Exempt Path Entries are still recorded into the Baseline while Ignored Paths are skipped completely; during audit, Entries included solely via Exempt Path or Exempt Source render with a trailing `[exempt]` marker in `ls -l` output and `"exempt": true` in `--json`.
- [ ] Passing an unknown Source name to `--source` fails fast with exit `1`; `go test -race ./...` passes covering JSONC edge cases, path precedence/conflicts, symlink aliasing, and `init` vs. audit path behavior.
