# The local websearch tool returns head-term-only results for specific queries

Reporter: Fable 5.2, plan, 2026-12-23.
Area: tooling

What happened: `/root/Software/web-tools/websearch search` for Firecracker on aarch64 /
Raspberry Pi and for the Go SDK's status returned only generic "firecracker" pages
(Wikipedia, a snack recipe). The tool warned about this itself. `websearch fetch` of a
known URL worked.
Cost: Pi-specific facts (which interrupt-controller versions Firecracker v1.17 accepts,
the exact aarch64 boot arguments) could not be confirmed from sources and are marked
"confirm on the device" in PLAN.md section 9.
Workaround: fetch known documentation URLs directly (`docs/kernel-policy.md` in the
Firecracker repository worked); get versions with `go list -m -json <module>@latest`.
Fix wanted: none in this repository. For Firecracker questions, fetch
`github.com/firecracker-microvm/firecracker/blob/main/docs/<page>.md` rather than search.
