# Entry Identity and Source Ownership

Status: superseded by ADR-0003

Crumb identifies every discovered Entry against the Baseline using a Source-scoped composite key `(source, id)` and assigns overlapping filesystem paths to the more specialized Source rather than `$PATH`. Specifically: `$PATH` and `nvm` use `canonical_parent_dir + binary_name` (collapsing Linux merged-`/usr` directory aliases like `/bin -> /usr/bin` while keeping shadowed binaries in distinct directories separate); `flatpak` uses `<installation>/<application>/<arch>/<branch>` and intentionally omits `version` so routine app updates do not register as newly installed drift; and when specialized Sources are enabled, `$PATH` skips `$NVM_DIR` and Flatpak `exports/bin`, with canonical-path deduplication letting any specialized Source (including runtime plugins) take precedence over `$PATH`.

## Considered Options

- **Binary-name-only identity for `$PATH`**: Rejected because installing `/usr/local/bin/python3` to shadow a baselined `/usr/bin/python3` would be hidden as already present.
- **Independent Sources with no overlap deduplication**: Rejected because an active `nvm` version's `bin/` is on `$PATH`, which would double-list active binaries and cause false "newly installed" drift every time the user switches versions with `nvm use`.
- **Including `version` in `flatpak` identity**: Rejected because v1 tracks additions only; routine package updates would repeatedly resurface already-installed apps.

## Consequences

- Baseline keys are stable across `nvm use` switches, merged-`/usr` `$PATH` ordering changes, and Flatpak version upgrades.
- Disabling a specialized Source (such as `nvm`) cleanly falls back to `$PATH` discovering whatever is currently on `$PATH`, though Entries discovered under `source="path"` will not match Baseline records saved under `source="nvm"`.
- Changing an Entry's `id` format in future versions requires a Baseline `schema_version` migration.
