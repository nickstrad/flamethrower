# The slow-dying VMM stand-in died by itself, and CI hung for 30 minutes

Reporter: Opus 5.5, CI chunk, 2026-12-25 UTC.
Area: tests | CI

What happened: the first GitHub Actions run of the gate sat in `make test-int` for 33
minutes until `internal/vmm/cgroup` hit go test's 30-minute timeout, after the same
package had failed in the fast budget (`the stand-in never reached its memory`, `invalid
trial`). The stand-in (`hog` in `guard_linux_test.go`, copied in
`internal/clustertest/leftdown_int_test.go`) parked every goroutine on `select {}`, so the
Go runtime killed it with "all goroutines are asleep - deadlock!" right after it touched
its memory; the guard helper then waited forever for memory a dead process never had.
On vm-1 it crashes too (`FLAME_GUARD_TEST_HOG_MIB=256 ./cg.test -test.run='^$'` exits 2
at once), but the tests usually finished their checks before it did.
Cost: one 37-minute CI run, plus a probe run to read the crash.
Fixed: the stand-ins block on `time.Sleep`, and the helper's wait is bounded at 20 s.
Lesson: a helper process meant to "block until killed" must not block with `select {}`
or on channels alone; give it a timer or a syscall to sit in.
