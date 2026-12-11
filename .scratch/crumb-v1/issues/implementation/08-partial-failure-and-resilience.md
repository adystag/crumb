# 08: Multi-Source partial failure and resilience semantics

**What to build:** End-to-end multi-Source failure handling and resilience across `crumb init` and audit runs: all-or-nothing `init`, best-effort partial audit output with distinct exit codes (`2` vs. `1`), and comprehensive multi-Source integration verification under `-race`.

**Blocked by:** 05 (Built-in nvm Source with $PATH ownership), 06 (Built-in flatpak Source and non-filesystem ls -l rendering), 07 (Runtime NDJSON plugin Sources and crumb sources)

**Status:** ready-for-agent

- [ ] Enabled Sources (`path`, `nvm`, `flatpak`, and custom plugins) run concurrently bounded by the configured worker limit under a single cancellation `context.Context`.
- [ ] During `crumb init`, absent built-ins returning `ErrUnavailable` are omitted from `baseline.json`'s `sources` list without error, while any real Source error (timeout, non-zero exit, missing custom plugin binary, malformed NDJSON, stdout cap exceeded) aborts `init`, prints all Source errors to stderr, leaves any existing `baseline.json` untouched, and exits `1`.
- [ ] During audit (`crumb`), when at least one enabled Source succeeds and one or more others fail, Crumb emits all valid Entries from succeeding Sources to stdout (properly sorted, deduplicated, and Baseline-diffed), prints all failing Source errors to stderr, and exits `2` (partial failure).
- [ ] During audit (`crumb`), when all enabled Sources fail (zero succeeded), Crumb writes nothing to stdout, prints all Source errors to stderr, and exits `1`.
- [ ] When a specialized Source like `nvm` or `flatpak` fails during audit, `$PATH` still respects its `PathOwner` exclusions so failing Sources never cause misattributed duplicates under `[path]`.
- [ ] `gofmt -l .`, `go vet ./...`, and `go test -race ./...` pass with full end-to-end integration tests exercising `$PATH` + `nvm` + `flatpak` + custom plugins together across healthy runs, `ErrUnavailable`, partial failure (exit `2`), total failure (exit `1`), all-or-nothing `init`, and `SIGINT`/`SIGTERM` cancellation.
