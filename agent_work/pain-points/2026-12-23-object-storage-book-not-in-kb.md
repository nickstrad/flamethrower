# The "object-storage-as-infrastructure book" analysis is not findable in the machine kb

Reporter: Fable 5.2, plan, 2026-12-23.
Area: environment

What happened: the brief said to find Nick's book analysis with `kb search "object
storage"`. Four differently worded `kb search --global` queries (searches 1050, 1053,
1055 and one for the exact phrase) returned the DST-talk analysis, RDP book chapters and
the repo-rename note, and nothing titled as an object-storage book analysis. The material
was found by grepping `/root/AI/briefs` and `/root/runs` instead: the research is
`/root/Software/agentic-platforms-ideas/OBJECT-STORAGE.md` with `evidence/os-*.md`
(local-only repo), and the measured store behaviour is
`/root/Software/walfleet/agent_work/probes/seaweedfs-s3/RESULT.md`.
Cost: about ten minutes, and the plan cannot be sure it used the document Nick meant
(PLAN.md section 11, question 3).
Workaround: used the two sources above and said so in PLAN.md section 0.
Fix wanted: a machine kb entry pointing at the object-storage research and the SeaweedFS
probe, once Nick confirms which document he meant.
