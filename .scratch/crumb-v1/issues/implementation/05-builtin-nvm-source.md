# 05: Built-in nvm Source with $PATH ownership

**What to build:** Built-in `nvm` **Source** that inspects installed Node.js versions on disk (never invoking the `nvm` shell function), runs concurrently alongside `$PATH`, claims `$NVM_DIR` ownership so active `nvm` binaries are never duplicated or falsely drifted on `nvm use`, and integrates with Baseline diffing, path rules, and `--source nvm`.

**Blocked by:** 04 (JSONC configuration, Exempt Paths, Ignored Paths, and Source filtering)

**Status:** ready-for-agent

- [ ] Resolves the `nvm` root directory in order: `$NVM_DIR` (trailing slashes stripped) → `$XDG_CONFIG_HOME/nvm` (when `$XDG_CONFIG_HOME` is non-empty) → `~/.config/nvm` → `~/.nvm`; returns `ErrUnavailable` quietly (zero Entries, no error or stderr warning) when no `nvm` root exists.
- [ ] Scans modern `$NVM_DIR/versions/node/<version>/bin/` across all installed Node versions (active and inactive) using the bounded directory worker pool, skipping pre-2015 Node `< v0.12.0` and `io.js` layouts.
- [ ] Discovers all qualifying executables (bundled `node`/`npm`/`npx`/`corepack` and globally installed npm CLI symlinks) with canonical full path as both `Path` and `ID`, `Source = "nvm"`, `Metadata["node_version"] = <version>`, and `lstat`/`readlink` metadata.
- [ ] Implements `PathOwner` owning canonical `$NVM_DIR` so when `nvm` is enabled, the `$PATH` Source skips directories under `$NVM_DIR` (preventing double-listing and false drift when switching active versions via `nvm use`, per ADR-0001).
- [ ] When `sources.nvm.enabled` is `false`, `nvm` does not run and does not claim `$NVM_DIR`, allowing `$PATH` to scan any active `$NVM_DIR` bin directory on `$PATH` naturally.
- [ ] Respects Exempt Paths, Ignored Paths (including skipping ignored version dirs on `init`), `exempt_sources`, `--source nvm`, and Baseline diffing, rendering `[nvm]` rows in `ls -l` output.
- [ ] `go test -race ./...` passes with fixture-directory tests covering `$NVM_DIR` resolution order, absent `nvm`, multi-version active/inactive discovery, `$PATH` ownership deduplication, and `nvm use` drift stability.
