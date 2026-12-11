# 06: Built-in flatpak Source and non-filesystem ls -l rendering

**What to build:** Built-in `flatpak` **Source** that discovers installed Flatpak applications via `flatpak list --app`, claims Flatpak `exports/bin` ownership from `$PATH`, renders non-filesystem Entries cleanly in `ls -l` / `--json` / `--plain` output, and integrates with `exempt_sources`, `--source flatpak`, and Baseline diffing.

**Blocked by:** 04 (JSONC configuration, Exempt Paths, Ignored Paths, and Source filtering)

**Status:** ready-for-agent

- [ ] Checks `exec.LookPath("flatpak")` and returns `ErrUnavailable` quietly (zero Entries, no error or stderr warning) when `flatpak` is not installed on the host.
- [ ] Runs `flatpak list --app --columns=application,arch,branch,origin,installation,name,version,size` under the default 10-second timeout, Linux process-group cleanup (`Setpgid: true`, killing `-pgid` on timeout/cancellation), and subprocess output caps (32 MiB stdout, 1 MiB line, 64 KiB captured stderr).
- [ ] Parses headerless tab-separated (`\t`) rows across `user`, `system`, and custom installations (`system (<id>)`), excluding runtimes/extensions, with `Source = "flatpak"`, `ID = "<installation>/<application>/<arch>/<branch>"` (excluding `version` per ADR-0001), `Name = "<application>"`, empty `Path`, parsed integer `Size` bytes when parseable, and `Metadata` (`installation`, `arch`, `branch`, `origin`, `version`, `display_name`).
- [ ] Implements `PathOwner` owning Flatpak `exports/bin` directories (system, user, `$FLATPAK_SYSTEM_DIR`, `$FLATPAK_USER_DIR`, and custom `/etc/flatpak/installations.d/*.conf` installations) so `$PATH` skips them when `flatpak` is enabled.
- [ ] Non-filesystem Entries render cleanly in `ls -l` output with `----------` mode placeholder, `-` placeholders for unavailable owner/group/mtime, human-readable parsed size (or `-`), `[flatpak]` source tag, `<application> (<installation>, <branch>)`, and trailing `[exempt]` when shown via `exempt_sources`.
- [ ] Respects `sources.flatpak.enabled`, `exempt_sources`, `--source flatpak`, and Baseline diffing (routine app version bumps do not register as newly installed).
- [ ] `go test -race ./...` passes with tests using fake `flatpak` scripts/executables covering absent binary, multi-installation TSV parsing, version-update stability, timeout/process-group kill, `exports/bin` ownership, and non-filesystem `ls -l` rendering.
