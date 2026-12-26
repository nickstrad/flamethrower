package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// JobState is a job's lifecycle state (PLAN.md section 2.2).
type JobState string

const (
	JobAdmitting  JobState = "ADMITTING"
	JobPending    JobState = "PENDING"
	JobRunning    JobState = "RUNNING"
	JobFinalizing JobState = "FINALIZING"
	JobSucceeded  JobState = "SUCCEEDED"
	JobFailed     JobState = "FAILED"
	JobCancelled  JobState = "CANCELLED"
)

// Terminal reports whether s is absorbing.
func (s JobState) Terminal() bool {
	return s == JobSucceeded || s == JobFailed || s == JobCancelled
}

// Job-level reasons recorded in result.json.
const (
	ReasonAttemptsExhausted = "attempts_exhausted"
	ReasonDispatchLimit     = "dispatch_limit"
	ReasonCancelled         = "cancelled"
	ReasonSucceeded         = "succeeded"
	ReasonNoEligibleNode    = "no_eligible_node"
)

// Arch names as used in manifests, specs and node registration (Go's GOARCH names).
// The platform is x86_64 only (PLAN.md D26): amd64 is the one architecture a node, a
// manifest or a job pin may name.
const (
	ArchAMD64 = "amd64"
	ArchAny   = "any"
)

// CapFirecracker is the capability every v1 job requires (D9).
const CapFirecracker = "firecracker"

// Document size bounds (I9): decoders refuse anything larger before parsing.
const (
	MaxSpecBytes     = 256 << 10
	MaxManifestBytes = 64 << 10
	MaxOutcomeBytes  = 256 << 10
	MaxResultBytes   = 64 << 10
	MaxCommandArgs   = 256
	MaxArgBytes      = 8 << 10
	MaxEnvVars       = 128
	MaxInputs        = 256
)

// Resources is a job's resource request.
type Resources struct {
	VCPUs      int `json:"vcpus"`
	MemMiB     int `json:"mem_mib"`
	ScratchMiB int `json:"scratch_mib"`
	OutputMiB  int `json:"output_mib"`
	LogMiB     int `json:"log_mib"`
}

// DiskMiB is what an attempt of this job reserves on a node's disk: the output drive,
// the log cap, and the input drive (bounded by scratch).
func (r Resources) DiskMiB() int { return r.OutputMiB + r.LogMiB + r.ScratchMiB }

// Input is one input file of a job: a content-addressed blob.
type Input struct {
	Name   string `json:"name"`
	Digest Digest `json:"digest"`
	Size   int64  `json:"size"`
}

// ImageName is the client's reference to an image tag.
type ImageName struct {
	Name string `json:"name"`
	Tag  string `json:"tag"`
}

// JobRequest is what the client sends (PLAN.md section 2.1). Its canonical encoding is
// what request_sha256 covers.
type JobRequest struct {
	Image       ImageName         `json:"image"`
	Command     []string          `json:"command"`
	Env         map[string]string `json:"env"`
	Inputs      []Input           `json:"inputs"`
	Resources   Resources         `json:"resources"`
	TimeoutS    int               `json:"timeout_s"`
	MaxAttempts int               `json:"max_attempts"`
	Arch        string            `json:"arch"`
}

// Normalize fills defaults so that two requests meaning the same thing hash the same.
func (r JobRequest) Normalize() JobRequest {
	if r.Env == nil {
		r.Env = map[string]string{}
	}
	if r.Inputs == nil {
		r.Inputs = []Input{}
	}
	if r.Arch == "" {
		r.Arch = ArchAny
	}
	if r.MaxAttempts == 0 {
		r.MaxAttempts = 3
	}
	if r.Resources.VCPUs == 0 {
		r.Resources.VCPUs = 1
	}
	if r.Resources.MemMiB == 0 {
		r.Resources.MemMiB = 256
	}
	if r.Resources.ScratchMiB == 0 {
		r.Resources.ScratchMiB = 128
	}
	if r.Resources.OutputMiB == 0 {
		r.Resources.OutputMiB = 64
	}
	if r.Resources.LogMiB == 0 {
		r.Resources.LogMiB = 16
	}
	if r.TimeoutS == 0 {
		r.TimeoutS = 300
	}
	ins := append([]Input(nil), r.Inputs...)
	sort.Slice(ins, func(i, j int) bool { return ins[i].Name < ins[j].Name })
	r.Inputs = ins
	return r
}

func vErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrValidation, fmt.Sprintf(format, a...))
}

func validInputName(s string) bool {
	if s == "" || len(s) > 255 || s == "." || s == ".." {
		return false
	}
	return !strings.ContainsAny(s, "/\x00")
}

// Validate checks a normalized request against the rules checked at submit, including
// the resource rules (S4): sum(inputs) + output_mib ≤ scratch_mib, scratch_mib + 64 ≤
// mem_mib.
func (r JobRequest) Validate() error {
	if _, err := NewImageRef(r.Image.Name, r.Image.Tag); err != nil {
		return vErr("image: %v", err)
	}
	if len(r.Command) == 0 || len(r.Command) > MaxCommandArgs {
		return vErr("command must have 1..%d arguments", MaxCommandArgs)
	}
	for _, a := range r.Command {
		if len(a) > MaxArgBytes || strings.ContainsRune(a, 0) {
			return vErr("command argument too long or contains NUL")
		}
	}
	if len(r.Env) > MaxEnvVars {
		return vErr("too many env vars")
	}
	for k, v := range r.Env {
		if k == "" || strings.ContainsAny(k, "=\x00") || len(k) > 256 || len(v) > MaxArgBytes || strings.ContainsRune(v, 0) {
			return vErr("bad env var %q", k)
		}
	}
	if len(r.Inputs) > MaxInputs {
		return vErr("too many inputs")
	}
	var sum int64
	seen := map[string]bool{}
	for _, in := range r.Inputs {
		if !validInputName(in.Name) {
			return vErr("bad input name %q", in.Name)
		}
		if seen[in.Name] {
			return vErr("duplicate input %q", in.Name)
		}
		seen[in.Name] = true
		if in.Digest.IsZero() {
			return vErr("input %q has no digest", in.Name)
		}
		if in.Size < 0 {
			return vErr("input %q has negative size", in.Name)
		}
		sum += (in.Size + 4095) / 4096 * 4096
	}
	res := r.Resources
	if res.VCPUs < 1 || res.VCPUs > 32 || res.MemMiB < 128 || res.MemMiB > 65536 ||
		res.ScratchMiB < 1 || res.OutputMiB < 0 || res.LogMiB < 1 || res.LogMiB > 1024 {
		return vErr("resources out of range: %+v", res)
	}
	if sum+int64(res.OutputMiB)<<20 > int64(res.ScratchMiB)<<20 {
		return vErr("inputs (%d bytes) plus output_mib (%d) exceed scratch_mib (%d)", sum, res.OutputMiB, res.ScratchMiB)
	}
	if res.ScratchMiB+64 > res.MemMiB {
		return vErr("scratch_mib + 64 must be ≤ mem_mib")
	}
	if r.TimeoutS < 1 || r.TimeoutS > 7*24*3600 {
		return vErr("timeout_s out of range")
	}
	if r.MaxAttempts < 1 || r.MaxAttempts > 100 {
		return vErr("max_attempts out of range")
	}
	switch r.Arch {
	case ArchAny, ArchAMD64:
	default:
		return vErr("arch must be any or amd64")
	}
	return nil
}

// Canonical is the canonical encoding of a normalized request: encoding/json with the
// struct's fixed field order and sorted map keys, no HTML escaping.
func (r JobRequest) Canonical() []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		panic(fmt.Sprintf("domain: encode request: %v", err))
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// Hash is request_sha256: hex SHA-256 of the canonical encoding of the normalized request.
func (r JobRequest) Hash() string {
	s := sha256.Sum256(r.Normalize().Canonical())
	return hex.EncodeToString(s[:])
}

// ArchImage is one architecture's boot artifacts in a manifest.
type ArchImage struct {
	Kernel   Digest `json:"kernel"`
	Rootfs   Digest `json:"rootfs"`
	BootArgs string `json:"boot_args"`
}

// Manifest is images/<name>/<tag>.json.
type Manifest struct {
	Version      int                  `json:"version"`
	Name         string               `json:"name"`
	Tag          string               `json:"tag"`
	InitContract int                  `json:"init_contract"`
	Archs        map[string]ArchImage `json:"archs"`
}

// Validate checks a manifest.
func (m Manifest) Validate() error {
	if m.Version != 1 {
		return vErr("manifest version %d", m.Version)
	}
	if _, err := NewImageRef(m.Name, m.Tag); err != nil {
		return vErr("manifest: %v", err)
	}
	if m.InitContract != 1 {
		return vErr("init_contract %d unsupported", m.InitContract)
	}
	if len(m.Archs) == 0 {
		return vErr("manifest has no architectures")
	}
	for a, im := range m.Archs {
		if a != ArchAMD64 {
			return vErr("manifest arch %q", a)
		}
		if im.Kernel.IsZero() || im.Rootfs.IsZero() || len(im.BootArgs) > 2048 {
			return vErr("manifest arch %q incomplete", a)
		}
	}
	return nil
}

// Spec is jobs/<id>/spec.json: the request plus what flamed resolved.
type Spec struct {
	Version       int               `json:"version"`
	JobID         JobID             `json:"job_id"`
	RequestSHA256 string            `json:"request_sha256"`
	AcceptedAt    time.Time         `json:"accepted_at"`
	Image         Manifest          `json:"image"`
	Command       []string          `json:"command"`
	Env           map[string]string `json:"env"`
	Inputs        []Input           `json:"inputs"`
	Resources     Resources         `json:"resources"`
	TimeoutS      int               `json:"timeout_s"`
	MaxAttempts   int               `json:"max_attempts"`
	Arch          string            `json:"arch"`
	Archs         []string          `json:"archs"` // effective: arch ∩ manifest
	Requires      []string          `json:"requires"`
}

// EffectiveArchs is arch ∩ the manifest's architectures, sorted.
func EffectiveArchs(arch string, m Manifest) []string {
	var out []string
	for a := range m.Archs {
		if arch == ArchAny || arch == a {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}

// NewSpec builds the spec for an accepted request. The request must be normalized and
// valid; the manifest valid. It fails with ErrValidation if no architecture remains.
func NewSpec(id JobID, req JobRequest, m Manifest, acceptedAt time.Time) (Spec, error) {
	archs := EffectiveArchs(req.Arch, m)
	if len(archs) == 0 {
		return Spec{}, vErr("image %s:%s has no %s build", m.Name, m.Tag, req.Arch)
	}
	return Spec{
		Version: 1, JobID: id, RequestSHA256: req.Hash(), AcceptedAt: acceptedAt.UTC().Truncate(time.Microsecond),
		Image: m, Command: req.Command, Env: req.Env, Inputs: req.Inputs, Resources: req.Resources,
		TimeoutS: req.TimeoutS, MaxAttempts: req.MaxAttempts, Arch: req.Arch, Archs: archs,
		Requires: []string{CapFirecracker},
	}, nil
}

// Request recovers the request part of a spec.
func (s Spec) Request() JobRequest {
	return JobRequest{
		Image: ImageName{Name: s.Image.Name, Tag: s.Image.Tag}, Command: s.Command, Env: s.Env,
		Inputs: s.Inputs, Resources: s.Resources, TimeoutS: s.TimeoutS, MaxAttempts: s.MaxAttempts, Arch: s.Arch,
	}
}

// Validate checks a decoded spec.
func (s Spec) Validate() error {
	if s.Version != 1 || s.JobID.IsZero() || len(s.RequestSHA256) != 64 || s.AcceptedAt.IsZero() {
		return vErr("spec header incomplete")
	}
	if err := s.Image.Validate(); err != nil {
		return err
	}
	if err := s.Request().Validate(); err != nil {
		return err
	}
	if s.Request().Hash() != s.RequestSHA256 {
		return vErr("spec request_sha256 does not match its request")
	}
	if len(s.Archs) == 0 {
		return vErr("spec has no effective architecture")
	}
	return nil
}

// Outcome is jobs/<id>/attempts/<attempt>/outcome.json, written by the agent.
type Outcome struct {
	Version        int          `json:"version"`
	JobID          JobID        `json:"job_id"`
	AttemptID      AttemptID    `json:"attempt_id"`
	NodeID         NodeID       `json:"node_id"`
	SessionID      SessionID    `json:"session_id"`
	State          AttemptState `json:"state"`
	Reason         string       `json:"reason"`
	ExitCode       *int32       `json:"exit_code,omitempty"`
	CommandStarted bool         `json:"command_started"`
	StartedAt      time.Time    `json:"started_at"`
	EndedAt        time.Time    `json:"ended_at"`
	OutputDigest   *Digest      `json:"output_digest,omitempty"`
	OutputLen      int64        `json:"output_len"`
	Entries        uint32       `json:"entries"`
	LogSegments    int          `json:"log_segments"`
	LogBytes       int64        `json:"log_bytes"`
	LogTruncated   bool         `json:"log_truncated"`
	LogDropped     int64        `json:"log_dropped"`
}

// Validate checks a decoded outcome.
func (o Outcome) Validate() error {
	if o.Version != 1 || o.JobID.IsZero() || o.AttemptID.IsZero() || o.NodeID.IsZero() || o.SessionID.IsZero() {
		return vErr("outcome header incomplete")
	}
	switch o.State {
	case AttemptSucceeded:
		if o.OutputDigest == nil || o.ExitCode == nil || *o.ExitCode != 0 {
			return vErr("a successful outcome needs an output digest and exit code 0")
		}
	case AttemptFailed, AttemptTimedOut:
	default:
		return vErr("outcome state %q", o.State)
	}
	if o.LogSegments < 0 || o.LogSegments > MaxLogSeq || o.OutputLen < 0 {
		return vErr("outcome counts out of range")
	}
	return nil
}

// Success reports whether the outcome says success with a verified commit record.
func (o Outcome) Success() bool { return o.State == AttemptSucceeded && o.OutputDigest != nil }

// Result is jobs/<id>/result.json, the terminal record. Its bytes never change (I4).
//
// The FinalAttempt fields (D41) are set only on a FAILED result decided after they were
// added: the job's final charged attempt, and that attempt's own reason and exit code,
// next to the job-level reason. They come last and are omitted when empty, so a result
// without them encodes exactly as it did before they existed, and an older result
// decodes as it always did.
type Result struct {
	Version         int        `json:"version"`
	JobID           JobID      `json:"job_id"`
	State           JobState   `json:"state"`
	Reason          string     `json:"reason"`
	WinningAttempt  *AttemptID `json:"winning_attempt,omitempty"`
	ExitCode        *int32     `json:"exit_code,omitempty"`
	OutputDigest    *Digest    `json:"output_digest,omitempty"`
	ChargedAttempts int        `json:"charged_attempts"`
	Executions      int        `json:"executions"`
	Dispatches      int        `json:"dispatches"`
	DecidedAt       time.Time  `json:"decided_at"`
	Epoch           EpochID    `json:"epoch"`

	FinalAttemptID       *AttemptID `json:"final_attempt_id,omitempty"`
	FinalAttemptReason   string     `json:"final_attempt_reason,omitempty"`
	FinalAttemptExitCode *int32     `json:"final_attempt_exit_code,omitempty"`
}

// KeptAttempt is the attempt whose files a result keeps (GC and retention never delete
// them): the winner of a success, or the final charged attempt a failure names (D41).
// Nil when the result names neither.
func (r Result) KeptAttempt() *AttemptID {
	if r.WinningAttempt != nil {
		return r.WinningAttempt
	}
	return r.FinalAttemptID
}

// Validate checks a decoded result.
func (r Result) Validate() error {
	if r.Version != 1 || r.JobID.IsZero() || !r.State.Terminal() || r.DecidedAt.IsZero() || r.Epoch.IsZero() {
		return vErr("result header incomplete")
	}
	if r.State == JobSucceeded && (r.WinningAttempt == nil || r.OutputDigest == nil) {
		return vErr("a successful result names its winner and output digest")
	}
	if r.FinalAttemptID == nil && (r.FinalAttemptReason != "" || r.FinalAttemptExitCode != nil) {
		return vErr("a final attempt's reason or exit code without its ID")
	}
	if r.FinalAttemptID != nil && (r.State != JobFailed || r.FinalAttemptID.IsZero() || r.FinalAttemptReason == "") {
		return vErr("only a failed result names a final attempt, with its reason")
	}
	return nil
}

// Encode is the canonical byte form of a document.
func Encode(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(fmt.Sprintf("domain: encode: %v", err))
	}
	return buf.Bytes()
}

// decodeStrict decodes at most max bytes of JSON into v with unknown fields refused.
func decodeStrict(b []byte, max int, v any) error {
	if len(b) > max {
		return vErr("document is %d bytes, limit %d", len(b), max)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return vErr("decode: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return vErr("trailing data after document")
	}
	return nil
}

// DecodeSpec, DecodeManifest, DecodeOutcome and DecodeResult are the bounded,
// validating decoders (I9).
func DecodeSpec(b []byte) (Spec, error) {
	var s Spec
	if err := decodeStrict(b, MaxSpecBytes, &s); err != nil {
		return Spec{}, err
	}
	return s, s.Validate()
}

func DecodeManifest(b []byte) (Manifest, error) {
	var m Manifest
	if err := decodeStrict(b, MaxManifestBytes, &m); err != nil {
		return Manifest{}, err
	}
	return m, m.Validate()
}

func DecodeOutcome(b []byte) (Outcome, error) {
	var o Outcome
	if err := decodeStrict(b, MaxOutcomeBytes, &o); err != nil {
		return Outcome{}, err
	}
	return o, o.Validate()
}

func DecodeResult(b []byte) (Result, error) {
	var r Result
	if err := decodeStrict(b, MaxResultBytes, &r); err != nil {
		return Result{}, err
	}
	return r, r.Validate()
}
