# An integration env held in one shell variable made a mutation look caught

Reporter: Opus 5.5, promote Sol's adversarial cases, 2026-12-23.
Area: tooling

What happened: to run integration tests by hand under a planted mutation I put make
test-int's settings in one variable (`E="FLAME_TEST_PG_URL=... FLAME_TEST_S3_ENDPOINT=..."`)
and ran `env $E go test ...`. The agent's Bash tool runs zsh, which does not word-split an
unquoted variable, so `env` got one assignment whose value was the whole string; every
test then failed at once with `pgstoretest: open: pgstore: parse url: validation`. Filtered
to `--- FAIL` lines, that read exactly like "mutation caught".
Cost: about five minutes, and it would have recorded three mutations as caught for the
wrong reason had I not looked at the failure text.
Workaround: run mutations through `agent_work/scripts/model-mutations.sh` (bash, reads
the ports from the Makefile, prints each run's first failure line); I added this round's
six mutations to it. By hand, spell the variables out on the command line or use `make
test-int TESTFLAGS='-run ...'`.
Fix wanted: none in the repo; when checking that a mutation is caught, always read the
failure line, not just the FAIL status (the script already prints it).
