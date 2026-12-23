# The Firecracker serial console moves only ~21 KB/s, so log caps take minutes to reach

Reporter: Opus 5.5, build slices 0–1, 2026-12-23.
Area: environment

What happened: the runner contract's log-cap case printed 1.5 MB with `yes | head -c` and
`log_mib: 1`; it hit the 60 s run timeout first. Measured: 211,155 console bytes in 9.8 s
(`FLAME_TEST_DEBUG=1 FLAME_TEST_KVM=1 go test -run TestFirecrackerRunnerContract/log_cap
./internal/vmm/runnertest/`), i.e. ~21 KB/s through the emulated 8250 UART.
Cost: ~10 minutes and one false failure.
Workaround: `AttemptPlan.LogCapBytes` (test knob) caps the log at 64 KiB in the contract case;
the guest prints 200 KB.
Fix wanted: none in code. Anyone sizing demos or the slice 6 live-log harness should assume
~20 KB/s of console per VM; a chatty guest is throttled by its console, not by the agent.
