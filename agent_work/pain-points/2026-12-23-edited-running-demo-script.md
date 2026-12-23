# Editing a demo script while it runs corrupts the run

Reporter: Opus 5.5, build slice 8, 2026-12-23.
Area: harness

What happened: a one-line edit to `scripts/demo-s8.sh` while a background run was
executing it. bash reads a script incrementally by byte offset, so an edit that changes
the length of text before the current position makes bash resume mid-line and execute
fragments of the shifted file (this harness mounts and fills a tmpfs; fragments could run
`rm` or `umount` out of order). The run had to be stopped and restarted.
Cost: ~5 minutes.
Workaround: never edit a harness that is running; stop it (TERM to the script's recorded
PID runs its EXIT trap) and restart, or run a copy from the work dir.
Status: open — the harnesses could re-exec themselves from a copy; not done.
