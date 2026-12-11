---
name: effective-go
description: Effective Go and modern Go idioms. Use when writing or editing Go code, designing Go packages or interfaces, or reviewing Go code.
---

# Effective Go

Apply every rule below when writing, designing, or reviewing Go code. Check `go.mod` for the module's Go version before choosing language or standard-library features (prefer `any`, `slices`, `maps`, `cmp`, `min`/`max`, and integer `range` loops when supported).

- When writing or reviewing goroutines, channels, `sync` primitives, or `context` propagation, read [`CONCURRENCY.md`](CONCURRENCY.md).
- When writing or reviewing `*_test.go` files or benchmarks, read [`TESTING.md`](TESTING.md).

## Packages and naming

- **Short, focused packages**: Use short, lowercase, single-word package names (`ring`, `codec`, `store`) centered on one capability; split responsibilities rather than grouping unrelated code under `util`, `common`, or `helpers`.
- **Stutter-free identifiers**: Omit the package name from exported symbols (`http.Server`, `ring.New`).
- **Getters and setters**: Name getters directly after the field (`x.Owner()`) and reserve `Set` for setters (`x.SetOwner(...)`).
- **Interface names**: Name single-method interfaces with `-er` (`Reader`, `Formatter`) matching standard-library verbs.
- **Doc comments**: Start every exported declaration's comment with its exact identifier as a complete sentence (`// Compile parses a regular expression...`).

## Zero values, data, and control flow

- **Zero-value-ready structs**: Design structs so their zero value is valid and immediately usable (`sync.Mutex`, `bytes.Buffer`) whenever practical; add `New...` constructors when invariants, external resources, or configuration are required.
- **Nil slices as empty**: Declare empty slices with `var s []T` so `len`, `append`, and `range` work without allocation; preallocate with `make([]T, 0, n)` or `make(map[K]V, n)` when the size is known.
- **Early returns**: Handle guard conditions and error checks first so the happy path stays flat and unindented; scope short-lived setup variables inside `if err := f(); err != nil`.
- **Explicit returns**: Return values explicitly; use named return parameters only to disambiguate multiple returns of the same type or to let `defer` inspect or update the returned error.
- **Explicit initialization**: Construct dependencies and state in `main` or constructors, keeping `init()` only for deterministic local setup that cannot live in a variable initializer.

## Errors

- **Explicit error handling**: Handle or return every returned error; when intentionally discarding one, assign `_ = ...` with a brief comment explaining why it is safe.
- **Error messages**: Format error strings lowercase with no trailing punctuation (`fmt.Errorf("open config: %w", err)`), naming the failed operation concisely.
- **Wrap vs hide**: Use `%w` when callers need `errors.Is` or `errors.As` inspection; use `%v` to keep internal error types behind a package boundary.
- **Programmatic inspection**: Define sentinel errors (`var ErrNotFound = errors.New(...)`) or concrete error types and match them with `errors.Is` and `errors.As`.
- **Errors over panics**: Return errors for all runtime and caller failures; reserve `panic` for unrecoverable programmer bugs or violated internal invariants, and `recover` only at package or goroutine boundaries when converting panics into errors.

## Methods, interfaces, and generics

- **Consistent receivers**: Keep all methods on a type on the same receiver kind—use a pointer receiver (`*T`) when any method mutates state, holds a `sync` lock, or would copy a large struct; use a value receiver (`T`) for small immutable values and slice, map, or func types.
- **Consumer-defined interfaces**: Accept interfaces and return concrete structs; define small interfaces (1–3 methods) in the consuming package.
- **Standard interfaces and assertions**: Implement standard-library interfaces (`io.Reader`, `io.Writer`, `fmt.Stringer`, `error`) when semantics match, and assert compliance at compile time with `var _ io.Writer = (*MyType)(nil)`.
- **Intentional embedding**: Embed a type only when promoting its methods or satisfying an interface is intended, remembering promoted methods receive the embedded value rather than the outer struct.
- **Restrained generics**: Reach for concrete types or interfaces first; introduce type parameters only when the same algorithm operates uniformly across multiple types.

## Verification

- **Writing or editing**: After the final edit, run `gofmt -l .` (clean output), `go vet ./...`, and `go test ./...` (add `-race` when concurrent code changed), fixing every failure before finishing.
- **Reviewing**: Check every rule above (and any triggered reference file) against the diff, reporting concrete `file:line` findings.
