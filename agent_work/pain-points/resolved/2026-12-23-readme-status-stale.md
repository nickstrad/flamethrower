# README's status line still says the build is on an unreviewed branch

Reporter: Opus 5.5, UX work guide, 2026-12-23.
Area: docs

What happened: README.md opens with "Status: slices 0–8 built on branch `opus/build`
(awaiting review ...)", but STATE.md and `git log --merges` show `opus/build` and
`opus/strengthen` merged to `main` after passing reviews. A reader who starts at the README,
as a user of the new `docs/ux-work-guide.md` would, gets the wrong picture of what is usable.
Cost: a few minutes reconciling README against STATE.md and git before trusting either.
Workaround: trusted STATE.md and git. The UX-guide branch was documentation-only and told
not to change project status, so the line was left alone.
Fix wanted: point README's status line at STATE.md rather than restating it, or update it
with every STATE.md status change.

Resolved: f0c9cc1 — README's status line now reads "slices 0–8 are on `main`" and points at
STATE.md; the fix landed on `main` while this branch was open (noted by Fable 5.2, UX guide
review, 2026-12-23).
