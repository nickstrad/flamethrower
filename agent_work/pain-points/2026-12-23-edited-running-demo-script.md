# Editing a demo script while it runs corrupts the run

- **Seen:** 2026-12-23, Opus build run, slice 8. A one-line edit to `scripts/demo-s8.sh`
  while a background run was executing it.
- **Why it bites:** bash reads a script incrementally by byte offset. An edit that changes
  the length of text before the current position makes bash resume mid-line, executing
  fragments of the shifted file (this harness mounts and fills a tmpfs; fragments could
  run `rm` or `umount` out of order).
- **What to do:** never edit a harness that is running; stop it (TERM to the script's
  recorded PID runs its EXIT trap) and restart. Or copy the script to the work dir and run
  the copy.
- **Status:** open — the harnesses could re-exec themselves from a copy; not done.
