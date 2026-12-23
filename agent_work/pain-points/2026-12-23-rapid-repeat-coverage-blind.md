# rapid's Repeat picks actions uniformly and says nothing about what the cases reached

Reporter: Opus 5.5, helper (model properties, slices 3-5), 2026-12-23.
Area: tooling

What happened: the first version of `TestModelControlPlane` passed 30 and then 180 cases
while never reaching a lease expiry by the reaper, a dispatch_limit failure or a late
success: `rapid.T.Repeat` draws each step uniformly over the action keys, so teardown
actions (drain, evict, deregister, 40 s clock jumps) ended most nodes before work ran, and
a green run looked the same as a meaningful one. Shrinking a 60-step failure also stopped
at 56 steps, so the minimal case had to be written by hand
(`TestLostSuccessAfterCancelIsSettled`).
Cost: about 30 minutes of reruns before the gaps were visible.
Workaround: the model test counts events in a `modelStats` map and logs them with `-v`
("what the cases reached"); actions are weighted by registering several keys per action
(`claim-0`..`claim-3`); a `tick` action advances 1-3 s and runs the reaper, as flamed does.
Fix wanted: keep the stats line in every model property and look at it before trusting a
pass; write the hand-minimised example test whenever Repeat's shrink stays long.
