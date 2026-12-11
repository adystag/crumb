# Go Testing

Reference for writing and reviewing `*_test.go` files and benchmarks.

## Structure and helpers

- **Black-box by default**: Place tests in `package foo_test` to exercise the exported API; use `package foo` only when testing unexported internals directly.
- **Table-driven tests**: Group multi-case inputs and expectations in a slice of test structs (`[]struct{ name string; ... }`) executed with `t.Run(tc.name, ...)`.
- **Test helpers**: Call `t.Helper()` at the top of every helper so failure locations report the caller line, and accept `testing.TB` when sharing helpers between tests and benchmarks.

## Assertions, fixtures, and cleanup

- **Error matching**: Assert expected errors with `errors.Is` and `errors.As` against sentinel or typed errors rather than comparing formatted error strings unless the text itself is the contract.
- **Clear failure output**: Report `got` and `want` with inputs (`t.Fatalf("Parse(%q) = %v, want %v", in, got, want)`), using `t.Fatalf` when subsequent checks depend on success and `t.Errorf` to report independent mismatches.
- **Managed lifecycle**: Use `t.TempDir()` for temporary files, `t.Setenv` for environment variables, `t.Cleanup` for teardown, `testdata/` for static fixtures, and `t.Context()` (when supported by `go.mod`) for test-scoped cancellation.

## Benchmarks

- Use `b.Loop()` when supported by `go.mod` (setup before the loop is excluded automatically), or `for range b.N` with `b.ResetTimer()` after expensive setup on older Go versions.
