# The cancel and complete replies carry the result re-encoded, not result.json's bytes

Reporter: Opus 5.5, slice 4 cancel leg (clustertest), 2026-12-23 UTC.
Area: code | docs

What happened: comparing the bytes of a `POST /v1/jobs/{id}/cancel` reply's `result`
field with `jobs/<id>/result.json` failed: `CancelResponse.Result` (and
`CompleteResponse.Result`, `JobDTO.Result`) is a `json.RawMessage` that `writeJSON`
re-encodes inside the reply, so it arrives compacted and without the trailing newline
`domain.Encode` writes. The decoded documents are equal; the bytes are not.
Cost: one failed run and ten minutes to see the test, not the code, was wrong.
Workaround: decode the wire result with `domain.DecodeResult` and compare
`domain.Encode(decoded)` with the stored bytes (`sameResult` in
`internal/clustertest/cancel_crash_int_test.go`).
Fix wanted: one line in docs/knowledge (or the DTO comments) saying the wire form of a
result is the same document, not the same bytes, so an oracle compares decoded values.
