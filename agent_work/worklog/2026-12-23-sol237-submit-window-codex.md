# Reassigned submit ADMITTING window — Sol/Codex fresh unit — 2026-12-23

Branch / commits: sol/submit237-window; base 5a10fbf.

## What was done

Changed only submit_case() in the lane driver, plus this work log and STATE checkpoint.
The first real spec PUT is held after persistence, with an explicit ADMITTING row check.
The image tag moves before concurrent explicit-default and changed-input resends.
After both resend replies, the fixture loses only the original API reply and releases
one real agent on the same job. It records phase times without signed URLs or tokens,
asserts one spec/job/grant/execution and checks extracted output plus bucket audit.
A 12 s barrier-work budget stays below the existing 15 s API and 20 s proxy limits.
Syntax and whitespace checks passed; parent owns runtime validation. No services ran.

## Pain points

none — reused the existing generic PUT suffix barrier without additional tooling.

## Scripts

Reused agent_work/adversarial/sol/cluster.py and changed the existing lane driver;
no new script was needed. The parent will update the helper's runtime index after its run.

## Knowledge

none — the barrier reuse is existing fixture behavior; runtime evidence is pending,
so this unit makes no new durable product or environment claim.

## Questions

none — no plan or product contract changed.
