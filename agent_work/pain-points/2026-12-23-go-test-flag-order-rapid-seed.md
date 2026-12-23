# `go test -rapid.seed=N ./pkg` silently tests the wrong package

Reporter: Opus 5.5, repair round, 2026-12-23.
Area: tooling / gate

What happened: the new `make test-seeds` target ran
`go test -run X -rapid.seed=9700381385910583831 ./internal/control/`. `go test` does not
know `-rapid.seed`, so it passes that flag *and everything after it* to the test binary;
`./internal/control/` became a test argument and the package defaulted to `.`, which has
no Go files: `FAIL . [setup failed]`. It cost one full gate run (~12 minutes).
Fix (done): name the package before any test-binary flag:
`go test ./internal/control/ -run X -rapid.seed=N` (Makefile comment says why).
Rule for scripts: package paths first, then `-run`, then `-rapid.*` flags.
