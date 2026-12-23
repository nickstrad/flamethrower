# A CLI process "racing" an in-process HTTP call almost never wins the race

Reporter: Opus 5.5, slice 4 cancel leg (clustertest), 2026-12-23 UTC.
Area: process

What happened: the "race" order of the CLI-replay test (Sol's cancel_cli, ported) started
`flame job cancel` and the fake agent's Complete together behind a barrier. The CLI pays a
process start, so the Complete reached flamed first nearly every time: the race order was
a second copy of success-first. It showed only when a mutation (ABANDONED attempts made
eligible) failed race exactly like success-first. Sol's Python version has the same skew.
Cost: about 15 minutes; without the mutation the leg would have passed for the wrong
reason.
Workaround: `DropProxy.Gate` in internal/clustertest holds both requests at the proxy
until both have arrived and forwards them together. Measured after the change: lost/race
published SUCCEEDED once and CANCELLED five times in six runs.
Fix wanted: none beyond the helper; use a gate at the I/O boundary for any race between
a process and an in-process call.
