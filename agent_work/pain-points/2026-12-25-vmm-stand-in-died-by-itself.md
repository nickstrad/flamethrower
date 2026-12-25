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
The guard helper (the "agent" in those tests) had the same `select {}` and died the
same way right after printing `ready`, so the owner was never really SIGKILLed by the
test, and its parent-death signal sometimes killed the stand-in before `startOwner`
looked: vm-1's own gate on this branch failed once that way (`invalid trial`, the
stand-in a zombie with exit signal 9), and 1 of 30 local repeats did.
Fixed: the stand-ins and the helper block on `time.Sleep`, and the helper's wait for
memory is bounded at 20 s; 30 of 30 repeats pass.
Lesson: a helper process meant to "block until killed" must not block with `select {}`
or on channels alone; give it a timer or a syscall to sit in.
