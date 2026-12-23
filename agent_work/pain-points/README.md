# Pain points

One file per pain point, named `YYYY-MM-DD-short-slug.md`, written when it happens:

```markdown
# <what hurt, in one line>

Reporter: <seat/model>, <item>, <UTC date>.
Area: tooling | environment | code | docs | process

What happened: <what you were doing, what went wrong, the exact error or symptom>
Cost: <time lost, or what it blocked>
Workaround: <what you did instead, if anything>
Fix wanted: <the change that would remove it>
```

When fixed, add `Resolved: <commit> — <how>` and move the file to `resolved/`.
Before starting work, read the file names here and open the ones in your area.
