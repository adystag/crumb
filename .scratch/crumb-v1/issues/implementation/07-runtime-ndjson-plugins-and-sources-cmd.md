# 07: Runtime NDJSON plugin Sources and crumb sources

**What to build:** User-defined runtime plugin **Sources** declared in `config.jsonc` communicating over NDJSON (per ADR-0002), general canonical-path deduplication letting any specialized Source beat `$PATH` (per ADR-0001), and the `crumb sources` command listing all built-in and custom Sources.

**Blocked by:** 04 (JSONC configuration, Exempt Paths, Ignored Paths, and Source filtering)

**Status:** ready-for-agent

- [ ] Parses `plugins` entries from `config.jsonc` (`name`, `command` argv array, optional `timeout` defaulting to `10s`, optional `enabled` defaulting to `true`), expanding leading `~/` on `command[0]` and failing fast (exit `1`) on empty/reserved (`path`, `nvm`, `flatpak`)/duplicate names, empty `command`, or invalid/`<= 0` `timeout`.
- [ ] Executes each enabled plugin directly via `exec.CommandContext` (never implicitly wrapping in `sh -c`) with `Setpgid: true` process-group termination on timeout/cancellation, passing current env plus `CRUMB_PROTOCOL_VERSION=1` and `CRUMB_SOURCE_NAME=<name>`.
- [ ] Enforces subprocess output bounds: 32 MiB stdout cap and 1 MiB max NDJSON line length (killing `-pgid` and failing the Source if exceeded), and 64 KiB captured stderr (truncating cleanly with `... (truncated)` and surfacing on error or `--verbose`).
- [ ] Parses stdout NDJSON line by line: skips blank lines; when `path` is present, defaults `id` to canonical path, defaults `name` to `filepath.Base(path)`, and enriches `ls -l` stats via `lstat`/`readlink`; when `path` is absent, requires both `id` and `name`; always stamps `Source` with the configured plugin name; fails with a line-numbered error on malformed JSON or missing required fields; deduplicates duplicate `id`s within a plugin keeping first seen.
- [ ] Exit `0` with empty stdout succeeds with zero Entries; missing plugin executable or non-zero exit returns a Source error including exit status and captured stderr.
- [ ] General cross-Source canonical-path deduplication runs across all enabled Sources so if any specialized Source (built-in or runtime plugin) and `$PATH` emit the same canonical `path`, the specialized Source wins and the duplicate `$PATH` Entry is dropped.
- [ ] `crumb sources` (with optional `--json`) lists all configured built-in and plugin Sources along with their type, enabled/disabled state, and exempt status.
- [ ] `go test -race ./...` passes with real subprocess plugin tests covering `path`-only plugins, non-filesystem plugins, empty exit-0 opt-out, malformed NDJSON line errors, duplicate IDs, timeout process-group cleanup, stdout/stderr caps, canonical-path precedence over `$PATH`, and `crumb sources`.
