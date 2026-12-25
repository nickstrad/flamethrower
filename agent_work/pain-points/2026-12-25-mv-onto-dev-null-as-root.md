# `mv FILE /dev/null` as root replaces the device, host-wide

Reporter: Fable 5.2, chunk n1, 2026-12-25 UTC.
Area: environment | operator error

What happened: I appended `mv <pid file> /dev/null 2>&1` to a launch command, meaning to
discard a file. As root that renames the file over the device node: `/dev/null` became a
30-byte regular file on vm-1 at about 23:11:10 UTC. Every process on the host that opened
`/dev/null` after that wrote into, or read from, a regular file (a reader gets bytes, not
end of file). I noticed in the next command's output, and at 23:11:35 put the device back:

    mknod -m 666 /dev/null.fix c 1 3 && mv -f /dev/null.fix /dev/null
    stat -c '%F %t:%T %a' /dev/null      # character special file 1:3 666

Containers have their own `/dev` and were not affected. Processes that already held
`/dev/null` open kept the real device. Other chunks' runs were alive afterwards; a run
that was starting processes in those 25 seconds may have seen odd stdin or lost output.
Cost: nothing observed, but it could have cost another chunk a run; reported at the top
of chunk n1's report.
Workaround: `rm -f FILE`, never `mv FILE /dev/null`. After any slip, check
`test -c /dev/null`.
Fix wanted: none in this repository; a host guard (a systemd-tmpfiles rule or a periodic
check that `/dev/null` is character device 1:3) belongs to the machine's own tooling.
