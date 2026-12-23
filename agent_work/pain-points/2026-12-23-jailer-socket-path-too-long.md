# A jailed Firecracker's API socket host path is too long to dial

Reporter: Opus 5.5 (helper), slice 8 jailer, 2026-12-23.
Area: code

What happened: the SDK launcher under the jailer failed every contract case with
`Firecracker did not create API socket /tmp/TestFirecrackerSDKJailedRunnerContractsuccess…/001/attempt/jail/firecracker/<32 hex>/root/run/fc.sock: context deadline exceeded`.
Firecracker had created the socket (inside the chroot it is just `/run/fc.sock`); the host
path is ~150 bytes and a unix socket address holds at most 108, so the SDK could never
dial it. The config-file launcher has no socket and passed at once.
Cost: ~10 minutes.
Workaround: the SDK runner opens the chroot's `run/` directory (close-on-exec) and gives
the SDK `/proc/self/fd/<n>/fc.sock`, which is short and resolves through procfs
(`internal/vmm/firecracker/sdk_linux.go`).
Fix wanted: none beyond that; remember it for any other unix socket the agent places under
an attempt directory (the jail layout `<dir>/jail/firecracker/<id>/root/…` is long by
construction).
