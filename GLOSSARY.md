# Crumb

A personal Linux inventory and setup-drift auditor that tracks executables, applications, and runtimes installed after an initial snapshot.

## Language

**Entry**:
A single installed executable, application, or runtime discovered by a Source, uniquely identified within its Source for Baseline comparison.
_Avoid_: item, artifact, binary, record

**Baseline**:
The reference snapshot of already-present Entries (from `$PATH` and plugins) captured during initialization, used to suppress pre-existing Entries from audit output.
_Avoid_: database, note, inventory db

**Source**:
An installation ecosystem from which Crumb discovers Entries, such as `$PATH`, `nvm`, `flatpak`, or a user-defined extension.
_Avoid_: provider, collector, scanner, backend

**Exempt Path**:
A configured filesystem path whose Entries are always reported in audit output even when present in the Baseline.
_Avoid_: blacklist, blacklisted path, always-list path

**Exempt Source**:
A configured Source whose Entries are always reported in audit output even when present in the Baseline.
_Avoid_: always-list source, unbaselined source
