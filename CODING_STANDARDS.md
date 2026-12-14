# Coding Standards

Judgement-call standards enforced during code review. Mechanical checks (`gofmt`, `go vet`, `go test -race`) live in `Makefile` (`make check`) and CI.

## References

- Go style, concurrency, and testing idioms: `.agents/skills/effective-go/SKILL.md`, `.agents/skills/effective-go/CONCURRENCY.md`, and `.agents/skills/effective-go/TESTING.md`.
- Domain language and architecture decisions: `GLOSSARY.md` and `docs/adr/`.

## Repo Conventions

- **Domain vocabulary**: Use canonical terms from `GLOSSARY.md` (`Entry`, `Baseline`, `Source`, `Exempt Path`, `Exempt Source`) across code, test names, comments, docs, and CLI output.
- **Consumer-defined Source capabilities**: Express optional `Source` behaviours through small consumer-defined interfaces (such as `PathOwner` or `pathExempter`) rather than type-asserting concrete Source packages in orchestration code.
- **Canonical absolute paths at boundaries**: Normalize filesystem paths crossing package boundaries (such as `NVM_DIR` or path rules) to absolute canonical paths before passing them to `filter` or emitting them as Entry `ID`/`Path`.
- **Table-driven tests with diagnostic output**: Group multi-case tests into `[]struct{ name string; ... }` tables executed with `t.Run`, reporting inputs alongside `got` and `want`. Isolate host state with `t.TempDir()` and `t.Setenv()`.
