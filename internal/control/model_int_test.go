// Story: a short, obviously correct model runs next to the real control plane, one call
// at a time, while nodes join, vanish, drain and come back and jobs are submitted, run,
// fail, expire and get cancelled.
//
// What these tests prove (I1, I2, I3, I4, I6, I7, I8, I11, I12, and the no_eligible_node
// half of I5): for every generated sequence of the calls below, after EVERY call the real
// Service on real Postgres agrees with the model on every job (state, charged,
// dispatched, executions, the decision's state, reason, winner and counts, whether
// result.json exists, and why a pending job waits), every attempt (job, node, session,
// claim, ordinal, state, stop request, lease and deadline) and every node (state,
// session, last seq, last heartbeat), and on every reply (accepted specs and conflicts,
// fences and their reasons, grants in order, heartbeat stop lists,
// Complete's answer, published results); and independently of the model the real state
// keeps the safety invariants: states move only along PLAN.md section 2.2's edges and
// terminal states never change (I1); at most one live attempt per job (I2); attempt IDs
// never repeat, a job has one attempt row per dispatch, charged ≤ max_attempts and
// dispatched ≤ max_dispatches (I3); at most one result.json per job, its bytes never
// change, a terminal row agrees with it byte for byte and a FINALIZING row holds the
// bytes it will publish, a winner was granted here and its outcome and output.tar back
// it (I4, I13); every new attempt went to the current session of a node that was
// ACTIVE, of an eligible arch, with the capability, and no node's live reservations
// exceed its capacity (I6); a call from a stale or unknown session, a heartbeat with an
// old seq, a Complete naming an unknown attempt or one with no outcome, a register that
// is refused, change nothing at all, and an expired lease is never renewed (I7); a
// repeated register, claim_id, duplicate heartbeat seq, duplicate Complete and resent
// submit change nothing and answer the same, and specs, results, attempt rows and
// executions are counted, not only rows (I8); one spec per job_id and a different
// request is a conflict that writes nothing (I11); the decision recorded was eligible
// when recorded (the model only records eligible ones) and is the result published,
// and an acknowledged cancel is in the bucket (I12). After the run, faults stop, the
// clock jumps an hour and the reaper repairs: then no row is FINALIZING, no LOST
// attempt is left unsettled, nothing is live, and the stable projection still agrees.
// The calls: submit (two image tags; arch any or amd64; jobs too large for every
// node), resubmit (same and different request), register (fresh, repeat, supersede,
// busy, stale, rejoin, stale supersede; some nodes without the firecracker capability), claim (with a free ceiling), replay claim (and
// from another session), heartbeat (next, duplicate, old and jumping seq, with holding,
// started and stopped lists naming own, foreign and unknown attempts), the agent
// writing a success, failure or timeout outcome, Complete (and a duplicate; with the
// result write failing or its reply lost), Complete of an unknown attempt, release
// (of a live lease: ABANDONED; of an expired one the reaper has not swept: LOST, through
// the loss path in the same call, D28), drain (of an ACTIVE node; of a LOST one, which is
// remembered and starts the node DRAINING at its next register, D27; then a DRAINING node
// vanishing or having its session taken over, which keeps the drain), drain with every
// running attempt released, deregister, evict, cancel (with the
// same faults), advancing the clock (fixed steps and exactly onto a lease or session
// boundary, or 1 ms before it), a tick (1-3 s, then the reaper), a reaper tick alone and
// a control-plane restart. Run with -v to see how often each event was reached.
// How they probe: rapid.T.Repeat drives the actions; each case has its own Postgres
// schema and in-memory bucket, a 10 s lease and session TTL, 3 s stage and collect
// budgets and max_dispatches = 2 × max_attempts. The model is plain Go maps written
// from PLAN.md sections 2.2-2.4. 30 cases by default; -rapid.checks=N runs N.
// What they do not prove: anything concurrent (the *_family_int_test.go files), crash
// recovery between the steps of one call (kill-point tests), ADMITTING sweeps (the
// submit family), behaviour after a lost database, SeaweedFS (the model runs on the
// in-memory store; the families rerun on SeaweedFS), or the agent's own timers.
// Skips unless FLAME_TEST_PG_URL is set.
package control_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

// Timing of the model's control plane.
const (
	mLease        = 10 * time.Second
	mTTL          = 15 * time.Second // longer than the lease, so leases also lapse on their own
	mStage        = 3 * time.Second
	mCollect      = 3 * time.Second
	mDispatchMult = 2
)

func modelConfig(c *control.Config) {
	c.Limits.Lease, c.Limits.SessionTTL = mLease, mTTL
	c.Limits.StageBudget, c.Limits.CollectBudget = mStage, mCollect
	c.Limits.DispatchMult = mDispatchMult
}

// imageArchs: the tags the model's jobs use and the architectures each was built for.
// "stable" is never moved, unlike alpine:v1.
var imageArchs = map[string][]string{
	imageTag: {domain.ArchAMD64}, // newEnv's alpine:v1
	"stable": {domain.ArchAMD64},
}

// jobReq is a generated request.
type jobReq struct {
	variant, vcpus, maxAttempts, timeoutS int
	tag, arch                             string
}

func (r jobReq) request() domain.JobRequest {
	return domain.JobRequest{
		Image:       domain.ImageName{Name: imageName, Tag: r.tag},
		Command:     []string{"/bin/sh", "-c", fmt.Sprintf("echo variant-%d > /work/out/v.txt", r.variant)},
		Resources:   domain.Resources{VCPUs: r.vcpus},
		TimeoutS:    r.timeoutS,
		MaxAttempts: r.maxAttempts,
		Arch:        r.arch,
	}
}

// archs is the effective architecture set: arch ∩ the image's.
func (r jobReq) archs() []string {
	var out []string
	for _, a := range imageArchs[r.tag] {
		if r.arch == domain.ArchAny || r.arch == a {
			out = append(out, a)
		}
	}
	return out
}

// need is what a job reserves: vcpus as drawn, the Normalize defaults otherwise (256 MiB
// memory; disk = output 64 + log 16 + scratch 128).
func need(vcpus int) control.Capacity {
	return control.Capacity{VCPUs: vcpus, MemMiB: 256, DiskMiB: 208}
}

// ---- the model ----

type mDecision struct {
	state                           domain.JobState
	reason                          string
	winner                          domain.AttemptID // success only
	charged, dispatched, executions int              // the counts the result records
}

func (d *mDecision) key() string {
	if d == nil {
		return "none"
	}
	if d.state == domain.JobSucceeded {
		return "success:" + d.winner.String()
	}
	return string(d.state) + ":" + d.reason
}

func resultKey(r *domain.Result) string {
	if r == nil {
		return "none"
	}
	if r.State == domain.JobSucceeded {
		if r.WinningAttempt == nil {
			return "success:?"
		}
		return "success:" + r.WinningAttempt.String()
	}
	return string(r.State) + ":" + r.Reason
}

type mJob struct {
	id                              domain.JobID
	req                             jobReq
	hash                            string
	acceptedAt                      time.Time
	archs                           []string
	maxAttempts, maxDispatches      int
	state                           domain.JobState
	charged, dispatched, executions int
	dec                             *mDecision
	published                       bool // result.json exists
}

type mAttempt struct {
	id                                     domain.AttemptID
	job                                    domain.JobID
	node                                   domain.NodeID
	session                                domain.SessionID
	claim                                  domain.ClaimID
	ordinal                                int
	state                                  domain.AttemptState
	lease, deadline                        time.Time
	stopRequested, commandStarted, settled bool
	outcome                                string // "", "success", "failure", "timeout": what outcome.json says
	vcpus                                  int
}

func (a *mAttempt) live() bool {
	return a.state == domain.AttemptLeased || a.state == domain.AttemptRunning
}

// nodeSpec is one node identity: fixed for the run.
type nodeSpec struct {
	id   domain.NodeID
	arch string
	caps []string
	capy control.Capacity
}

type mNode struct {
	spec    nodeSpec
	state   control.NodeState
	session *domain.SessionID
	lastSeq int64
	lastHB  time.Time
	// drainRequested: a drain arrived while the node was LOST (D27); the next register
	// of the node spends it, an evict drops it.
	drainRequested bool
}

type mSession struct {
	node      domain.NodeID
	ended     bool
	endReason string
}

type mClaim struct {
	session  domain.SessionID
	attempts []domain.AttemptID
}

type model struct {
	now      time.Time
	jobs     map[domain.JobID]*mJob
	jobIDs   []domain.JobID          // every ID ever submitted
	sent     map[domain.JobID]jobReq // the accepted request
	atts     map[domain.AttemptID]*mAttempt
	attIDs   []domain.AttemptID
	nodes    map[domain.NodeID]*mNode
	sessions map[domain.SessionID]*mSession
	sessIDs  []domain.SessionID
	claims   map[domain.ClaimID]*mClaim
	claimIDs []domain.ClaimID
	stats    modelStats
}

func newModel(now time.Time, stats modelStats) *model {
	return &model{now: now, stats: stats, jobs: map[domain.JobID]*mJob{}, sent: map[domain.JobID]jobReq{},
		atts: map[domain.AttemptID]*mAttempt{}, nodes: map[domain.NodeID]*mNode{},
		sessions: map[domain.SessionID]*mSession{}, claims: map[domain.ClaimID]*mClaim{}}
}

// jobAtts returns a job's attempts in ID order.
func (m *model) jobAtts(id domain.JobID) []*mAttempt {
	var out []*mAttempt
	for _, a := range m.atts {
		if a.job == id {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id.String() < out[j].id.String() })
	return out
}

func (m *model) hasLive(id domain.JobID) bool {
	for _, a := range m.atts {
		if a.job == id && a.live() {
			return true
		}
	}
	return false
}

// fence is why a session's call is refused, or "" if it is its node's current session.
func (m *model) fence(sid domain.SessionID) string {
	s := m.sessions[sid]
	switch {
	case s == nil:
		return control.FenceUnknown
	case s.ended && s.endReason == "superseded":
		return control.FenceSuperseded
	case s.ended:
		return control.FenceExpired
	}
	return ""
}

func (m *model) backToPending(j *mJob) {
	if j.state == domain.JobRunning && !m.hasLive(j.id) {
		j.state = domain.JobPending
	}
}

// rfault is a fault on the result.json write.
type rfault int

const (
	fNone   rfault = iota
	fBefore        // the write fails before it reaches the store
	fLose          // the write lands, its reply is lost
)

func (f rfault) String() string { return [...]string{"none", "fail-before", "lose-reply"}[f] }

// publish is steps 2-3 of Decide for a job holding a decision; it reports an
// infrastructure error.
func (m *model) publish(j *mJob, f rfault) bool {
	if j.state.Terminal() {
		return false
	}
	switch f {
	case fBefore:
		return true
	case fLose:
		j.published = true
		return true
	}
	j.published = true
	j.state = j.dec.state
	for _, a := range m.jobAtts(j.id) {
		if !a.live() {
			a.settled = true
		}
	}
	return false
}

// decide is Decide (PLAN.md section 2.3): a stored decision wins; else the proposal is
// recorded if eligible right now. It returns the published decision (nil on an
// infrastructure error), whether the proposal was eligible or a decision already
// existed, and whether publishing failed.
func (m *model) decide(j *mJob, kind string, a *mAttempt, reason string, f rfault) (*mDecision, bool, bool) {
	if j.dec == nil {
		var d mDecision
		keep := domain.AttemptID{}
		switch kind {
		case "success": // A is LEASED, RUNNING or LOST and its outcome says success
			if a.state != domain.AttemptLeased && a.state != domain.AttemptRunning && a.state != domain.AttemptLost {
				return nil, false, false
			}
			a.state, a.settled = domain.AttemptSucceeded, true
			if !a.commandStarted {
				j.executions++
			}
			d, keep = mDecision{state: domain.JobSucceeded, reason: domain.ReasonSucceeded, winner: a.id}, a.id
		case "failure": // an attempt was just charged and the budget is spent
			if j.charged < j.maxAttempts && j.dispatched < j.maxDispatches {
				return nil, false, false
			}
			if reason == "" {
				reason = domain.ReasonAttemptsExhausted
				if j.charged < j.maxAttempts {
					reason = domain.ReasonDispatchLimit
				}
			}
			d = mDecision{state: domain.JobFailed, reason: reason}
		case "cancel": // always, while undecided
			d = mDecision{state: domain.JobCancelled, reason: domain.ReasonCancelled}
		}
		d.charged, d.dispatched, d.executions = j.charged, j.dispatched, j.executions
		m.stats["decided "+string(d.state)+":"+d.reason]++
		if kind == "success" && a.ordinal < j.dispatched {
			m.stats["decided SUCCEEDED by an earlier attempt (late success)"]++
		}
		j.dec, j.state = &d, domain.JobFinalizing
		for _, o := range m.jobAtts(j.id) {
			if o.live() && o.id != keep {
				o.stopRequested = true
			}
		}
	}
	if m.publish(j, f) {
		return nil, true, true
	}
	return j.dec, true, false
}

// settleFailure charges an attempt (D10) unless it was charged already or its job is
// decided; it returns the spent budget's reason, if any.
func (m *model) settleFailure(a *mAttempt, state domain.AttemptState, started bool) string {
	j := m.jobs[a.job]
	if started && !a.commandStarted {
		a.commandStarted = true
		j.executions++
	}
	if a.settled {
		return "" // a late failure changes nothing (D11)
	}
	if state != domain.AttemptLost {
		switch {
		case a.live():
			a.state = state
		case a.state == domain.AttemptLost:
			// D30: a late failure for a LOST attempt leaves it LOST (section 2.2 has no
			// LOST -> FAILED edge); it is charged once, as the loss.
			m.stats["late failure for an unsettled LOST attempt: stays LOST"]++
			state = domain.AttemptLost
		default:
			return ""
		}
	}
	a.settled = true
	if j.state == domain.JobFinalizing || j.state.Terminal() {
		return ""
	}
	j.charged++
	m.stats["charged "+string(state)]++
	switch {
	case j.charged >= j.maxAttempts:
		return domain.ReasonAttemptsExhausted
	case j.dispatched >= j.maxDispatches:
		return domain.ReasonDispatchLimit
	}
	m.backToPending(j)
	return ""
}

// lossPath is PLAN.md section 2.4's loss path for a LOST attempt: its outcome says
// success → Decide; otherwise charge it and return the job to PENDING or decide failure.
func (m *model) lossPath(a *mAttempt) {
	j := m.jobs[a.job]
	if a.outcome == "success" {
		if d, ok, _ := m.decide(j, "success", a, "", fNone); ok && d != nil && d.winner == a.id {
			return
		}
		m.stats["loss path: success outcome, another decision stands"]++
		m.stats["late success loses"]++
	}
	if spent := m.settleFailure(a, domain.AttemptLost, a.outcome != ""); spent != "" {
		m.decide(j, "failure", nil, spent, fNone)
	}
}

// loseLive ends every live attempt of a session: LOST, or CANCELLED if a stop was
// requested. It returns the LOST ones, which go through the loss path.
func (m *model) loseLive(sid domain.SessionID) []*mAttempt {
	var lost []*mAttempt
	ids := slices.Clone(m.attIDs)
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	for _, id := range ids {
		a := m.atts[id]
		if a.session != sid || !a.live() {
			continue
		}
		if a.stopRequested {
			a.state, a.settled = domain.AttemptCancelled, true
			continue
		}
		a.state = domain.AttemptLost
		lost = append(lost, a)
	}
	return lost
}

func (m *model) endSession(sid domain.SessionID, reason string) {
	s := m.sessions[sid]
	if !s.ended {
		s.ended, s.endReason = true, reason
	}
}

// reaper is one ReaperTick.
func (m *model) reaper() {
	var lost []*mAttempt
	nids := make([]domain.NodeID, 0, len(m.nodes))
	for id := range m.nodes {
		nids = append(nids, id)
	}
	sort.Slice(nids, func(i, j int) bool { return nids[i].String() < nids[j].String() })
	for _, id := range nids {
		n := m.nodes[id]
		if n.session == nil || n.lastHB.After(m.now.Add(-mTTL)) {
			continue
		}
		m.stats["reaper: session expired"]++
		m.endSession(*n.session, "expired")
		lost = append(lost, m.loseLive(*n.session)...)
		if n.state == control.NodeDraining {
			// D27: the drain outlives the session. LOST carries it as the mark.
			n.drainRequested = true
			m.stats["reaper: a DRAINING node vanished, its drain is kept"]++
		}
		n.state, n.session = control.NodeLost, nil
	}
	for _, id := range m.attIDs {
		if a := m.atts[id]; a.live() && !a.lease.After(m.now) {
			m.stats["reaper: lease expired"]++
			a.state = domain.AttemptLost
			lost = append(lost, a)
		}
	}
	for _, id := range m.attIDs {
		if a := m.atts[id]; a.state == domain.AttemptLost && !a.settled && !slices.Contains(lost, a) {
			lost = append(lost, a)
		}
	}
	for _, a := range lost {
		m.lossPath(a)
	}
	for _, j := range m.sortedJobs() {
		if j.state == domain.JobFinalizing {
			m.publish(j, fNone)
		}
	}
	for _, j := range m.sortedJobs() {
		if j.state != domain.JobRunning || m.hasLive(j.id) {
			continue
		}
		unsettled := false
		for _, a := range m.jobAtts(j.id) {
			unsettled = unsettled || (a.state == domain.AttemptLost && !a.settled)
		}
		if unsettled {
			continue
		}
		if j.charged >= j.maxAttempts || j.dispatched >= j.maxDispatches {
			m.decide(j, "failure", nil, "", fNone)
		} else {
			m.backToPending(j)
		}
	}
}

func (m *model) sortedJobs() []*mJob {
	out := make([]*mJob, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, j)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].id.String() < out[k].id.String() })
	return out
}

func (m *model) reservations(nid domain.NodeID) control.Capacity {
	var c control.Capacity
	for _, a := range m.atts {
		if a.node == nid && a.live() {
			n := need(a.vcpus)
			c.VCPUs, c.MemMiB, c.DiskMiB = c.VCPUs+n.VCPUs, c.MemMiB+n.MemMiB, c.DiskMiB+n.DiskMiB
		}
	}
	return c
}

func eligibleNode(j *mJob, n nodeSpec) bool {
	return slices.Contains(j.archs, n.arch) && slices.Contains(n.caps, domain.CapFirecracker) && n.capy.Fits(need(j.req.vcpus))
}

// claimOrder is the jobs a new claim grants, in order (PLAN.md section 2.4, Claim; D23).
func (m *model) claimOrder(n *mNode, free control.Capacity, maxGrants int) []*mJob {
	avail := n.spec.capy.Sub(m.reservations(n.spec.id)).Min(free)
	var cands []*mJob
	for _, j := range m.jobs {
		if j.state == domain.JobPending && eligibleNode(j, n.spec) {
			cands = append(cands, j)
		}
	}
	sort.Slice(cands, func(i, k int) bool {
		if !cands[i].acceptedAt.Equal(cands[k].acceptedAt) {
			return cands[i].acceptedAt.Before(cands[k].acceptedAt)
		}
		return cands[i].id.String() < cands[k].id.String()
	})
	var out []*mJob
	for _, j := range cands {
		if len(out) >= maxGrants {
			break
		}
		if !avail.Fits(need(j.req.vcpus)) {
			break // head of line
		}
		if j.dispatched >= j.maxDispatches {
			continue
		}
		out = append(out, j)
		avail = avail.Sub(need(j.req.vcpus))
	}
	return out
}

func (m *model) grant(j *mJob, aid domain.AttemptID, n *mNode, cid domain.ClaimID) {
	j.dispatched++
	j.state = domain.JobRunning
	deadline := m.now.Add(mStage + time.Duration(j.req.timeoutS)*time.Second + mCollect)
	lease := m.now.Add(mLease)
	if lease.After(deadline) {
		lease = deadline
	}
	m.atts[aid] = &mAttempt{id: aid, job: j.id, node: n.spec.id, session: *n.session, claim: cid, ordinal: j.dispatched,
		state: domain.AttemptLeased, lease: lease, deadline: deadline, vcpus: j.req.vcpus}
	m.attIDs = append(m.attIDs, aid)
	m.claims[cid].attempts = append(m.claims[cid].attempts, aid)
}

// ---- the real state ----

type realState struct {
	jobs    map[domain.JobID]control.JobRow
	atts    map[domain.AttemptID]control.AttemptRow
	nodes   map[domain.NodeID]control.NodeRow
	results map[domain.JobID][]byte
	keys    []string // every object under jobs/

	admitting []domain.JobID // ADMITTING rows, left out of jobs
}

func equalState(a, b realState) bool {
	return reflect.DeepEqual(a.jobs, b.jobs) && reflect.DeepEqual(a.atts, b.atts) && reflect.DeepEqual(a.nodes, b.nodes) &&
		reflect.DeepEqual(a.results, b.results) && slices.Equal(a.keys, b.keys)
}

// ---- the run ----

// modelStats counts interesting events across a property's cases, so a run with -v
// shows what the generated histories reached (a model property that never reaches a
// late success proves nothing about it).
type modelStats map[string]int

func (s modelStats) String() string {
	keys := make([]string, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&sb, "  %-40s %d\n", k, s[k])
	}
	return sb.String()
}

type mrun struct {
	rt     *rapid.T
	ctx    context.Context
	e      *env
	m      *model
	pool   []nodeSpec
	prev   realState
	seen   map[domain.AttemptID]domain.JobID // I3: every attempt ID ever observed
	firstR map[domain.JobID][]byte           // I4: the first result bytes seen
	specs  map[domain.JobID][]byte           // I11: the spec bytes returned first
	step   int
	last   string // the current action, for messages
	stats  modelStats
	// membership: the current action may have changed which nodes are ACTIVE, so compare
	// GetJob's wait reason for every pending job (I5) after it.
	membership bool
	// disruption (model_disrupt_int_test.go): pending is drawn by the disrupt action and
	// consumed by the next real call; lenient is set once a disruption happened (a crash
	// point was reached or a fault fired), so the retry's reply and state are checked
	// against the model only after recovery;
	// firstKind is the disrupted call's own reply.
	pending   *disruption
	lenient   bool
	firstKind string
}

func (r *mrun) fatalf(format string, a ...any) {
	r.rt.Helper()
	r.rt.Fatalf("step %d (%s): %s", r.step, r.last, fmt.Sprintf(format, a...))
}

func (r *mrun) read() realState {
	r.rt.Helper()
	st := realState{jobs: map[domain.JobID]control.JobRow{}, atts: map[domain.AttemptID]control.AttemptRow{},
		nodes: map[domain.NodeID]control.NodeRow{}, results: map[domain.JobID][]byte{}}
	jobs, err := r.e.pg.ListJobs(r.ctx, "", 500)
	if err != nil {
		r.fatalf("ListJobs: %v", err)
	}
	for _, j := range jobs {
		if j.State == domain.JobAdmitting {
			// Only a disrupted submit leaves one, until its retry; the model never holds
			// one. Its spec.json, if written, is not counted either (safety).
			st.admitting = append(st.admitting, j.JobID)
			continue
		}
		st.jobs[j.JobID] = j
		atts, err := r.e.pg.JobAttempts(r.ctx, j.JobID)
		if err != nil {
			r.fatalf("JobAttempts: %v", err)
		}
		for _, a := range atts {
			st.atts[a.AttemptID] = a
		}
		b, _, err := r.e.raw.Get(r.ctx, domain.ResultKey(j.JobID).String(), 1<<20)
		if err == nil {
			st.results[j.JobID] = b
		} else if !errors.Is(err, domain.ErrNotFound) {
			r.fatalf("read result: %v", err)
		}
	}
	nodes, err := r.e.pg.ListNodes(r.ctx)
	if err != nil {
		r.fatalf("ListNodes: %v", err)
	}
	for _, n := range nodes {
		st.nodes[n.NodeID] = n
	}
	st.keys = listKeys(r.rt, r.ctx, r.e.raw, "jobs/")
	return st
}

// done ends an action: the real state agrees with the model and keeps every safety
// invariant relative to the state before the action; unchanged demands the action
// changed nothing at all (I7, I8).
func (r *mrun) done(unchanged bool) {
	r.rt.Helper()
	cur := r.read()
	if unchanged && !equalState(r.prev, cur) {
		r.fatalf("the call changed the state; it must change nothing (I7/I8)\n%s", diffState(r.prev, cur))
	}
	r.safety(r.prev, cur)
	if !r.lenient {
		r.compare(cur)
	}
	r.prev = cur
}

// answerf fails on a reply that differs from the model's, unless the call is the retry of
// a disrupted call (its reply may reflect the first try's partial work; the state after
// recovery is what must agree).
func (r *mrun) answerf(format string, a ...any) {
	r.rt.Helper()
	if !r.lenient {
		r.fatalf(format, a...)
	}
}

func diffState(a, b realState) string {
	var sb strings.Builder
	for id, j := range b.jobs {
		if !reflect.DeepEqual(a.jobs[id], j) {
			fmt.Fprintf(&sb, "job %s: %+v\n  -> %+v\n", id, a.jobs[id], j)
		}
	}
	for id, x := range b.atts {
		if !reflect.DeepEqual(a.atts[id], x) {
			fmt.Fprintf(&sb, "attempt %s: %+v\n  -> %+v\n", id, a.atts[id], x)
		}
	}
	for id, n := range b.nodes {
		if !reflect.DeepEqual(a.nodes[id], n) {
			fmt.Fprintf(&sb, "node %s: %+v\n  -> %+v\n", id, a.nodes[id], n)
		}
	}
	if !slices.Equal(a.keys, b.keys) {
		fmt.Fprintf(&sb, "keys %v\n  -> %v\n", a.keys, b.keys)
	}
	return sb.String()
}

var jobNext = map[domain.JobState][]domain.JobState{
	domain.JobPending:    {domain.JobRunning, domain.JobFinalizing},
	domain.JobRunning:    {domain.JobPending, domain.JobFinalizing},
	domain.JobFinalizing: {domain.JobSucceeded, domain.JobFailed, domain.JobCancelled},
}

var attNext = map[domain.AttemptState][]domain.AttemptState{
	domain.AttemptLeased: {domain.AttemptRunning, domain.AttemptSucceeded, domain.AttemptFailed, domain.AttemptTimedOut,
		domain.AttemptLost, domain.AttemptAbandoned, domain.AttemptCancelled},
	domain.AttemptRunning: {domain.AttemptSucceeded, domain.AttemptFailed, domain.AttemptTimedOut, domain.AttemptLost,
		domain.AttemptAbandoned, domain.AttemptCancelled},
	domain.AttemptLost: {domain.AttemptSucceeded}, // a late success (D11)
}

// reachable: to is from, or reachable from it along the edges in next (one call may take
// several edges, e.g. RUNNING → FINALIZING → CANCELLED).
func reachable[S comparable](next map[S][]S, from, to S) bool {
	seen := map[S]bool{from: true}
	work := []S{from}
	for len(work) > 0 {
		s := work[0]
		work = work[1:]
		if s == to {
			return true
		}
		for _, n := range next[s] {
			if !seen[n] {
				seen[n] = true
				work = append(work, n)
			}
		}
	}
	return false
}

// safety checks the invariants on the real state alone.
func (r *mrun) safety(prev, cur realState) {
	r.rt.Helper()
	now := r.e.clock.Now()
	live := map[domain.JobID]int{}
	rows := map[domain.JobID]int{}
	resv := map[domain.NodeID]control.Capacity{}
	for id, a := range cur.atts {
		if j, ok := r.seen[id]; ok && j != a.JobID {
			r.fatalf("attempt ID %s reused for job %s and %s (I3)", id, j, a.JobID)
		}
		r.seen[id] = a.JobID
		rows[a.JobID]++
		if a.LeaseExpiresAt.After(a.DeadlineAt) {
			r.fatalf("attempt %s lease %v past its deadline %v (S2)", id, a.LeaseExpiresAt, a.DeadlineAt)
		}
		p, existed := prev.atts[id]
		r.stats["reached attempt "+string(a.State)]++
		if existed && p.State != a.State {
			r.stats["edge attempt "+string(p.State)+" -> "+string(a.State)]++
		}
		if !existed {
			// A new attempt is a grant (I6): to the then-current session of a node that
			// was ACTIVE, of an eligible arch, with the capability.
			if a.State != domain.AttemptLeased && a.State != domain.AttemptRunning {
				r.fatalf("new attempt %s is %s (I1)", id, a.State)
			}
			n, ok := prev.nodes[a.NodeID]
			job := cur.jobs[a.JobID]
			if !ok || n.State != control.NodeActive || n.SessionID == nil || *n.SessionID != a.SessionID {
				r.fatalf("attempt %s granted to node %s session %s; the node was %+v (I6)", id, a.NodeID, a.SessionID, n)
			}
			if !slices.Contains(job.Archs, n.Arch) {
				r.fatalf("attempt %s of a %v job granted to an %s node (I6)", id, job.Archs, n.Arch)
			}
			for _, c := range job.Requires {
				if !slices.Contains(n.Capabilities, c) {
					r.fatalf("attempt %s needs %q; node has %v (I6)", id, c, n.Capabilities)
				}
			}
		} else {
			if p.State != a.State && !reachable(attNext, p.State, a.State) {
				r.fatalf("attempt %s moved %s → %s (I1)", id, p.State, a.State)
			}
			if p.Live() && a.Live() && !p.LeaseExpiresAt.After(now) && !a.LeaseExpiresAt.Equal(p.LeaseExpiresAt) {
				r.fatalf("attempt %s: expired lease %v renewed to %v (I7)", id, p.LeaseExpiresAt, a.LeaseExpiresAt)
			}
			if !p.Live() && !a.LeaseExpiresAt.Equal(p.LeaseExpiresAt) {
				r.fatalf("attempt %s is %s but its lease moved (I1)", id, a.State)
			}
		}
		if a.Live() {
			live[a.JobID]++
			c := resv[a.NodeID]
			resv[a.NodeID] = control.Capacity{VCPUs: c.VCPUs + a.VCPUs, MemMiB: c.MemMiB + a.MemMiB, DiskMiB: c.DiskMiB + a.DiskMiB}
		}
	}
	for id := range prev.atts {
		if _, ok := cur.atts[id]; !ok {
			r.fatalf("attempt %s disappeared", id)
		}
	}
	for _, n := range cur.nodes {
		r.stats["reached node "+string(n.State)]++
	}
	for nid, c := range resv {
		if n := cur.nodes[nid]; !n.Capacity.Fits(c) {
			r.fatalf("node %s reserves %+v of %+v (I6)", nid, c, n.Capacity)
		}
	}
	resultObjs := map[string]int{} // job prefix → objects named result* directly under it
	for _, k := range cur.keys {
		if i := strings.LastIndex(k, "/"); strings.HasPrefix(k[i+1:], "result") {
			resultObjs[k[:i+1]]++
		}
	}
	for id, j := range cur.jobs {
		if live[id] > 1 {
			r.fatalf("job %s has %d live attempts (I2)", id, live[id])
		}
		if rows[id] != j.Dispatched || j.Charged > j.MaxAttempts || j.Dispatched > j.MaxDispatches {
			r.fatalf("job %s: %d attempt rows, dispatched %d/%d, charged %d/%d (I3)", id, rows[id], j.Dispatched,
				j.MaxDispatches, j.Charged, j.MaxAttempts)
		}
		r.stats["reached job "+string(j.State)]++
		if p, ok := prev.jobs[id]; ok {
			if p.State != j.State {
				r.stats["edge job "+string(p.State)+" -> "+string(j.State)]++
			}
			if p.State != j.State && !reachable(jobNext, p.State, j.State) {
				r.fatalf("job %s moved %s → %s (I1)", id, p.State, j.State)
			}
		} else if j.State != domain.JobPending {
			r.fatalf("new job %s is %s", id, j.State)
		}
		if n := resultObjs[domain.JobPrefix(id)]; n > 1 {
			r.fatalf("job %s has %d result objects (I4)", id, n)
		}
		res, has := cur.results[id]
		if first, ok := r.firstR[id]; ok && !bytes.Equal(first, res) {
			r.fatalf("job %s result.json changed: %q → %q (I4)", id, first, res)
		} else if has {
			r.firstR[id] = res
		}
		switch {
		case j.State.Terminal():
			if !has || !bytes.Equal(res, j.Decision) {
				r.fatalf("job %s is %s with decision %q but result.json %q (I4)", id, j.State, j.Decision, res)
			}
			dec, err := domain.DecodeResult(res)
			if err != nil || dec.State != j.State {
				r.fatalf("job %s row %s, result %+v, %v (I4)", id, j.State, dec, err)
			}
			if dec.State == domain.JobSucceeded {
				var atts []control.AttemptRow
				for _, a := range cur.atts {
					if a.JobID == id {
						atts = append(atts, a)
					}
				}
				checkWinner(r.rt, r.ctx, r.e, id, dec, atts)
			}
		case has:
			if j.State != domain.JobFinalizing || !bytes.Equal(res, j.Decision) {
				r.fatalf("job %s is %s (decision %q) but result.json %q exists (I4)", id, j.State, j.Decision, res)
			}
		case j.State == domain.JobFinalizing:
			if j.Decision == nil {
				r.fatalf("job %s FINALIZING with no decision", id)
			}
		}
	}
	for id := range prev.jobs {
		if _, ok := cur.jobs[id]; !ok {
			r.fatalf("job %s disappeared", id)
		}
	}
	specs := 0
	for _, k := range cur.keys {
		if strings.HasSuffix(k, "/spec.json") && !slices.ContainsFunc(cur.admitting, func(id domain.JobID) bool {
			return strings.HasPrefix(k, domain.JobPrefix(id))
		}) {
			specs++
		}
	}
	if specs != len(cur.jobs) {
		r.fatalf("%d spec.json objects for %d jobs (I8, I11)", specs, len(cur.jobs))
	}
}

// compare checks the real state against the model.
func (r *mrun) compare(cur realState) {
	r.rt.Helper()
	m := r.m
	if !m.now.Equal(r.e.clock.Now()) {
		r.fatalf("model clock %v, real %v", m.now, r.e.clock.Now())
	}
	if len(cur.jobs) != len(m.jobs) || len(cur.atts) != len(m.atts) || len(cur.nodes) != len(m.nodes) {
		r.fatalf("real has %d jobs, %d attempts, %d nodes; model %d, %d, %d", len(cur.jobs), len(cur.atts), len(cur.nodes),
			len(m.jobs), len(m.atts), len(m.nodes))
	}
	for _, j := range m.sortedJobs() {
		g, ok := cur.jobs[j.id]
		if !ok {
			r.fatalf("job %s missing", j.id)
		}
		if g.State != j.state || g.Charged != j.charged || g.Dispatched != j.dispatched || g.Executions != j.executions ||
			g.MaxDispatches != j.maxDispatches || g.RequestSHA256 != j.hash {
			r.fatalf("job %s real {%s charged %d dispatched %d/%d executions %d}, model {%s charged %d dispatched %d/%d executions %d}",
				j.id, g.State, g.Charged, g.Dispatched, g.MaxDispatches, g.Executions, j.state, j.charged, j.dispatched,
				j.maxDispatches, j.executions)
		}
		_, has := cur.results[j.id]
		if has != j.published {
			r.fatalf("job %s: result.json exists %v, model %v", j.id, has, j.published)
		}
		if j.dec == nil {
			if g.Decision != nil {
				r.fatalf("job %s has decision %q; model has none", j.id, g.Decision)
			}
		} else {
			d, err := domain.DecodeResult(g.Decision)
			if err != nil {
				r.fatalf("job %s decision unreadable: %v", j.id, err)
			}
			if resultKey(&d) != j.dec.key() || d.ChargedAttempts != j.dec.charged || d.Dispatches != j.dec.dispatched ||
				d.Executions != j.dec.executions {
				r.fatalf("job %s decision %s (charged %d, dispatches %d, executions %d); model %s (%d, %d, %d) (I12)",
					j.id, resultKey(&d), d.ChargedAttempts, d.Dispatches, d.Executions, j.dec.key(), j.dec.charged,
					j.dec.dispatched, j.dec.executions)
			}
		}
		if j.state == domain.JobPending && r.membership {
			v, err := r.e.svc.GetJob(r.ctx, j.id)
			if err != nil {
				r.fatalf("GetJob: %v", err)
			}
			want := domain.ReasonNoEligibleNode
			for _, n := range m.nodes {
				if n.state == control.NodeActive && eligibleNode(j, n.spec) {
					want = ""
				}
			}
			if v.WaitReason != want {
				r.fatalf("job %s waits %q; model %q (I5)", j.id, v.WaitReason, want)
			}
		}
	}
	for _, id := range m.attIDs {
		a, g := m.atts[id], cur.atts[id]
		if g.JobID != a.job || g.NodeID != a.node || g.SessionID != a.session || g.ClaimID != a.claim ||
			g.Ordinal != a.ordinal || g.State != a.state || g.StopRequested != a.stopRequested ||
			!g.LeaseExpiresAt.Equal(a.lease) || !g.DeadlineAt.Equal(a.deadline) {
			r.fatalf("attempt %s real {%s stop %v lease %v deadline %v ord %d}, model {%s stop %v lease %v deadline %v ord %d}",
				id, g.State, g.StopRequested, g.LeaseExpiresAt.UTC(), g.DeadlineAt.UTC(), g.Ordinal, a.state, a.stopRequested,
				a.lease.UTC(), a.deadline.UTC(), a.ordinal)
		}
	}
	for id, n := range m.nodes {
		g, ok := cur.nodes[id]
		sess := func(s *domain.SessionID) string {
			if s == nil {
				return "-"
			}
			return s.String()
		}
		if !ok || g.State != n.state || sess(g.SessionID) != sess(n.session) || g.LastSeq != n.lastSeq ||
			!g.LastHeartbeatAt.Equal(n.lastHB) || g.Arch != n.spec.arch || g.Capacity != n.spec.capy ||
			g.DrainRequested != n.drainRequested {
			r.fatalf("node %s real {%s session %s seq %d hb %v drain requested %v}, model {%s session %s seq %d hb %v drain requested %v}",
				id, g.State, sess(g.SessionID), g.LastSeq, g.LastHeartbeatAt.UTC(), g.DrainRequested, n.state, sess(n.session),
				n.lastSeq, n.lastHB.UTC(), n.drainRequested)
		}
		if g.DrainRequested && g.State != control.NodeLost {
			r.fatalf("node %s is %s with a drain remembered; the mark lives only on a LOST node (D27)", id, g.State)
		}
	}
}

// ---- generators ----

func drawReq(t *rapid.T) jobReq {
	return jobReq{
		variant:     rapid.IntRange(0, 2).Draw(t, "variant"),
		tag:         rapid.SampledFrom([]string{imageTag, "stable", "stable"}).Draw(t, "tag"),
		arch:        rapid.SampledFrom([]string{domain.ArchAny, domain.ArchAny, domain.ArchAny, domain.ArchAMD64}).Draw(t, "arch"),
		vcpus:       rapid.SampledFrom([]int{1, 1, 1, 2, 2, 3, 5}).Draw(t, "vcpus"),
		maxAttempts: rapid.IntRange(1, 3).Draw(t, "max_attempts"),
		timeoutS:    rapid.SampledFrom([]int{1, 5, 30}).Draw(t, "timeout_s"),
	}
}

// drawNodeSpec draws node identity i. Node 0 always has the capability and room for
// two small jobs, so most cases run work; the others may be anything.
func drawNodeSpec(t *rapid.T, i int) nodeSpec {
	caps := []string{domain.CapFirecracker}
	if i > 0 && rapid.IntRange(0, 3).Draw(t, fmt.Sprintf("node%d-no-vm", i)) == 0 {
		caps = []string{} // started with --allow-no-vm
	}
	return nodeSpec{id: domain.NewNodeID(), arch: domain.ArchAMD64,
		caps: caps, capy: control.Capacity{VCPUs: rapid.IntRange(min(i+2, 3)-1, 4).Draw(t, fmt.Sprintf("node%d-vcpus", i)), MemMiB: 4096, DiskMiB: 8192}}
}

func (r *mrun) registerInput(s nodeSpec, sid domain.SessionID, sup *domain.SessionID) control.RegisterInput {
	return control.RegisterInput{NodeID: s.id, SessionID: sid, Name: "node-" + s.id.String()[:8], Arch: s.arch,
		Capabilities: s.caps, FCVersion: "v1.19.0", Capacity: s.capy, Supersedes: sup}
}

// drawSession picks a session to call with: usually a node's current one, sometimes an
// ended one, rarely one never registered.
func (r *mrun) drawSession(t *rapid.T, label string) domain.SessionID {
	var current, stale []domain.SessionID
	for _, sid := range r.m.sessIDs {
		if r.m.fence(sid) == "" {
			current = append(current, sid)
		} else {
			stale = append(stale, sid)
		}
	}
	kind := rapid.IntRange(0, 9).Draw(t, label+"-kind")
	switch {
	case kind < 7 && len(current) > 0:
		return rapid.SampledFrom(current).Draw(t, label)
	case kind < 9 && len(stale) > 0:
		return rapid.SampledFrom(stale).Draw(t, label)
	case len(current) > 0 && kind < 9:
		return rapid.SampledFrom(current).Draw(t, label)
	}
	return domain.NewSessionID()
}

// drawAttempt picks an attempt: usually one pref likes (if any), sometimes any, rarely
// one that was never granted.
func (r *mrun) drawAttempt(t *rapid.T, label string, pref func(*mAttempt) bool) (domain.AttemptID, bool) {
	if len(r.m.attIDs) == 0 || rapid.IntRange(0, 19).Draw(t, label+"-unknown") == 0 {
		return domain.NewAttemptID(), false
	}
	var liked []domain.AttemptID
	for _, id := range r.m.attIDs {
		if pref(r.m.atts[id]) {
			liked = append(liked, id)
		}
	}
	if len(liked) > 0 && rapid.IntRange(0, 3).Draw(t, label+"-preferred") > 0 {
		return rapid.SampledFrom(liked).Draw(t, label), true
	}
	return rapid.SampledFrom(r.m.attIDs).Draw(t, label), true
}

// completable: live, finished, or LOST (its late outcome may still win).
func (a *mAttempt) completable() bool {
	return a.live() || a.outcome != "" || a.state == domain.AttemptLost
}

func errKind(err error) string {
	var fe *control.FencedError
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &fe):
		return "fenced:" + fe.Reason
	case codeOf(err) != "":
		return codeOf(err)
	case errors.Is(err, domain.ErrInfrastructure):
		return "infra"
	case errors.Is(err, domain.ErrNotFound):
		return "not_found"
	case errors.Is(err, domain.ErrValidation):
		return "validation"
	case errors.Is(err, domain.ErrConflict):
		return "conflict"
	}
	return "other:" + err.Error()
}

// ---- actions ----

func (r *mrun) begin(name string) {
	r.stats["action "+name]++
	r.membership = strings.HasPrefix(name, "register") || strings.HasPrefix(name, "repair") ||
		strings.HasPrefix(name, "submit") || slices.Contains([]string{"drain", "evict", "deregister", "reaper", "tick"}, name)
	r.step++
	r.last = name
	r.rt.Logf("step %d: %s", r.step, name)
}

func (r *mrun) submit(t *rapid.T) {
	r.begin("submit")
	r.doSubmit(domain.NewJobID(), drawReq(t))
}

func (r *mrun) resubmit(t *rapid.T) {
	if len(r.m.jobIDs) == 0 {
		r.submit(t)
		return
	}
	id := rapid.SampledFrom(r.m.jobIDs).Draw(t, "job")
	req := r.m.sent[id]
	same := rapid.Bool().Draw(t, "same-request")
	if !same {
		req.variant += 1 + rapid.IntRange(0, 1).Draw(t, "variant-shift")
	}
	r.begin(fmt.Sprintf("resubmit(same=%v)", same))
	r.doSubmit(id, req)
}

func (r *mrun) doSubmit(id domain.JobID, req jobReq) {
	r.rt.Helper()
	hash := req.request().Normalize().Hash()
	r.disrupt(func() error { _, err := r.e.svc.Submit(r.ctx, id, req.request()); return err })
	spec, err := r.e.svc.Submit(r.ctx, id, req.request())
	got := errKind(err)
	r.checkFirst(got)
	j := r.m.jobs[id]
	switch {
	case j != nil && j.hash != hash:
		if got != "job_id_conflict" {
			r.fatalf("resubmit with a different request: %s, want job_id_conflict (I11)", got)
		}
		r.done(true)
		return
	case j != nil:
		if err != nil || !bytes.Equal(domain.Encode(spec), r.specs[id]) {
			r.fatalf("resubmit with the same request: %v, spec equal %v (I11, I8)", err, err == nil && bytes.Equal(domain.Encode(spec), r.specs[id]))
		}
		r.done(true)
		return
	}
	if err != nil || spec.RequestSHA256 != hash || !slices.Equal(spec.Archs, req.archs()) {
		r.fatalf("submit: %v (archs %v, want %v)", err, spec.Archs, req.archs())
	}
	r.specs[id] = domain.Encode(spec)
	r.m.jobs[id] = &mJob{id: id, req: req, hash: hash, acceptedAt: r.m.now, archs: req.archs(), maxAttempts: req.maxAttempts,
		maxDispatches: req.maxAttempts * mDispatchMult, state: domain.JobPending}
	if !slices.Contains(r.m.jobIDs, id) {
		r.m.jobIDs = append(r.m.jobIDs, id)
	}
	r.m.sent[id] = req
	r.done(false)
}

func (r *mrun) register(t *rapid.T) {
	m := r.m
	var fresh, withSession, without []nodeSpec
	var staleS, staleSup []domain.SessionID
	for _, s := range r.pool {
		n := m.nodes[s.id]
		switch {
		case n == nil:
			fresh = append(fresh, s)
		case n.session != nil:
			withSession = append(withSession, s)
		default:
			without = append(without, s)
		}
	}
	for _, sid := range m.sessIDs {
		if m.fence(sid) != "" {
			staleS = append(staleS, sid)
			if n := m.nodes[m.sessions[sid].node]; n.session != nil {
				staleSup = append(staleSup, sid)
			}
		}
	}
	var kinds []string
	if len(fresh) > 0 {
		kinds = append(kinds, "fresh")
	}
	if len(withSession) > 0 {
		kinds = append(kinds, "repeat", "supersede", "busy")
	}
	if len(without) > 0 {
		kinds = append(kinds, "rejoin")
	}
	if len(staleS) > 0 {
		kinds = append(kinds, "stale")
	}
	if len(staleSup) > 0 {
		kinds = append(kinds, "stale-supersede")
	}
	kind := rapid.SampledFrom(kinds).Draw(t, "register-kind")
	r.begin("register(" + kind + ")")
	var spec nodeSpec
	var sid domain.SessionID
	var sup *domain.SessionID
	switch kind {
	case "fresh":
		spec, sid = rapid.SampledFrom(fresh).Draw(t, "node"), domain.NewSessionID()
	case "rejoin":
		spec, sid = rapid.SampledFrom(without).Draw(t, "node"), domain.NewSessionID()
	case "repeat":
		spec = rapid.SampledFrom(withSession).Draw(t, "node")
		sid = *m.nodes[spec.id].session
	case "supersede":
		spec, sid = rapid.SampledFrom(withSession).Draw(t, "node"), domain.NewSessionID()
		cur := *m.nodes[spec.id].session
		sup = &cur
	case "busy":
		spec, sid = rapid.SampledFrom(withSession).Draw(t, "node"), domain.NewSessionID()
	case "stale":
		sid = rapid.SampledFrom(staleS).Draw(t, "session")
		spec = m.nodes[m.sessions[sid].node].spec
	case "stale-supersede":
		old := rapid.SampledFrom(staleSup).Draw(t, "session")
		spec, sid, sup = m.nodes[m.sessions[old].node].spec, domain.NewSessionID(), &old
	}
	r.doRegister(spec, sid, sup)
}

// doRegister is Register of node spec with session sid (superseding sup), checked
// against the model.
func (r *mrun) doRegister(spec nodeSpec, sid domain.SessionID, sup *domain.SessionID) {
	r.rt.Helper()
	m := r.m
	r.disrupt(func() error { _, err := r.e.svc.Register(r.ctx, r.registerInput(spec, sid, sup)); return err })
	ans, err := r.e.svc.Register(r.ctx, r.registerInput(spec, sid, sup))
	got := errKind(err)
	r.checkFirst(got)

	// The model.
	n := m.nodes[spec.id]
	want, unchanged := "ok", false
	started := false // this register starts the session DRAINING, with a fresh deadline
	var lost []*mAttempt
	switch {
	case n == nil:
		m.nodes[spec.id] = &mNode{spec: spec, state: control.NodeActive, session: &sid, lastHB: m.now}
		m.sessions[sid] = &mSession{node: spec.id}
		m.sessIDs = append(m.sessIDs, sid)
	case m.sessions[sid] != nil:
		if f := m.fence(sid); f != "" {
			want = "fenced:" + f
		}
		unchanged = true
	case n.session != nil && (sup == nil || *sup != *n.session):
		want, unchanged = "fenced:"+control.FenceNodeBusy, true
	default:
		// D27: a takeover of a DRAINING session (the agent restarted in the middle of
		// its drain) does not end the drain; the new session starts DRAINING too.
		takeover := n.session != nil && n.state == control.NodeDraining
		if n.session != nil {
			m.endSession(*n.session, "superseded")
			lost = m.loseLive(*n.session)
		}
		m.sessions[sid] = &mSession{node: spec.id}
		m.sessIDs = append(m.sessIDs, sid)
		n.state, n.session, n.lastSeq, n.lastHB = control.NodeActive, &sid, 0, m.now
		switch {
		case n.drainRequested:
			// D27: the drain asked of the LOST node, or kept when it vanished while
			// DRAINING, is spent; it starts DRAINING.
			n.state, n.drainRequested = control.NodeDraining, false
			started = true
			m.stats["register: a pending drain starts the node DRAINING"]++
		case takeover:
			n.state, started = control.NodeDraining, true
			m.stats["register: a takeover of a DRAINING session stays DRAINING"]++
		}
	}
	if got != want {
		r.fatalf("Register: %s (%v), model %s", got, err, want)
	}
	if err == nil {
		mn := m.nodes[spec.id]
		if ans.Node.State != mn.state || ans.Node.SessionID == nil || *ans.Node.SessionID != *mn.session {
			r.fatalf("Register answered %+v; model state %s session %s", ans.Node, mn.state, mn.session)
		}
		if want := m.now.Add(r.e.cfg.DrainGrace); started && !r.lenient && (ans.Node.DrainDeadline == nil || !ans.Node.DrainDeadline.Equal(want)) {
			r.fatalf("Register started the node DRAINING with deadline %v; want %v, the drain grace from now (D27)", ans.Node.DrainDeadline, want)
		}
	}
	for _, a := range lost {
		m.lossPath(a)
	}
	r.done(unchanged)
}

func (r *mrun) claim(t *rapid.T) {
	sid := r.drawSession(t, "session")
	free := control.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192}
	if rapid.IntRange(0, 3).Draw(t, "limit-free") == 0 {
		free.VCPUs = rapid.IntRange(0, 3).Draw(t, "free-vcpus")
	}
	r.begin(fmt.Sprintf("claim(free %d)", free.VCPUs))
	r.doClaim(sid, domain.NewClaimID(), free)
}

func (r *mrun) replayClaim(t *rapid.T) {
	if len(r.m.claimIDs) == 0 {
		r.claim(t)
		return
	}
	cid := rapid.SampledFrom(r.m.claimIDs).Draw(t, "claim")
	sid := r.m.claims[cid].session
	if rapid.IntRange(0, 4).Draw(t, "foreign-session") == 0 {
		sid = r.drawSession(t, "session")
	}
	r.begin("replay-claim")
	r.doClaim(sid, cid, control.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192})
}

func (r *mrun) doClaim(sid domain.SessionID, cid domain.ClaimID, free control.Capacity) {
	r.rt.Helper()
	m := r.m
	r.disrupt(func() error { _, err := r.e.svc.Claim(r.ctx, sid, cid, free); return err })
	grants, err := r.e.svc.Claim(r.ctx, sid, cid, free)
	got := errKind(err)
	r.checkFirst(got)
	if f := m.fence(sid); f != "" {
		if got != "fenced:"+f {
			r.fatalf("Claim from a %s session: %s, want fenced:%s (I7)", f, got, f)
		}
		r.stats["fenced "+f]++
		r.done(true)
		return
	}
	if c := m.claims[cid]; c != nil {
		if c.session != sid {
			if got != "conflict" {
				r.fatalf("Claim replaying another session's claim_id: %s, want conflict", got)
			}
			r.done(true)
			return
		}
		want := slices.Clone(c.attempts)
		sort.Slice(want, func(i, j int) bool {
			ai, aj := m.atts[want[i]], m.atts[want[j]]
			if ai.ordinal != aj.ordinal {
				return ai.ordinal < aj.ordinal
			}
			return ai.id.String() < aj.id.String()
		})
		var gotIDs []domain.AttemptID
		for _, g := range grants {
			gotIDs = append(gotIDs, g.AttemptID)
		}
		if err != nil || !slices.Equal(gotIDs, want) {
			r.fatalf("replayed claim: %v, %v; want the same grants %v (I8)", gotIDs, err, want)
		}
		r.done(true)
		return
	}
	if err != nil {
		r.fatalf("Claim: %v", err)
	}
	m.claims[cid] = &mClaim{session: sid}
	m.claimIDs = append(m.claimIDs, cid)
	n := m.nodes[m.sessions[sid].node]
	var order []*mJob
	if n.state == control.NodeActive {
		order = m.claimOrder(n, free, r.e.cfg.MaxGrants)
	}
	r.stats[fmt.Sprintf("claim granted %d", len(order))]++
	if len(order) == 0 {
		why := "no pending job"
		for _, j := range m.jobs {
			if j.state == domain.JobPending {
				why = "pending jobs, none eligible"
				if eligibleNode(j, n.spec) {
					why = "eligible job, no room"
				}
			}
		}
		if n.state != control.NodeActive {
			why = "node " + string(n.state)
		}
		r.stats["claim granted 0: "+why]++
	}
	if len(grants) != len(order) {
		r.fatalf("Claim granted %d jobs; model %d", len(grants), len(order))
	}
	inOrder := slices.Clone(order)
	for i, g := range grants {
		if g.Spec.JobID != inOrder[i].id {
			// The retry of a disrupted claim replays grants the first try committed, in
			// replay order (ordinal, attempt ID), not in D23 order: match them by job.
			r.answerf("grant %d is job %s; model %s (D23 order)", i, g.Spec.JobID, inOrder[i].id)
		}
		k := slices.IndexFunc(order, func(j *mJob) bool { return j != nil && j.id == g.Spec.JobID })
		if k < 0 {
			r.fatalf("grant %d is job %s, which the model does not grant", i, g.Spec.JobID)
		}
		if _, dup := m.atts[g.AttemptID]; dup {
			r.fatalf("attempt ID %s granted twice (I3)", g.AttemptID)
		}
		m.grant(order[k], g.AttemptID, n, cid)
		order[k] = nil
	}
	r.done(false)
}

func (r *mrun) heartbeat(t *rapid.T) {
	m := r.m
	sid := r.drawSession(t, "session")
	var last int64
	if s := m.sessions[sid]; s != nil && m.fence(sid) == "" {
		last = m.nodes[s.node].lastSeq
	}
	var cands []domain.AttemptID
	for _, id := range m.attIDs {
		if a := m.atts[id]; a.session == sid && a.live() {
			cands = append(cands, id)
		}
	}
	if rapid.Bool().Draw(t, "agent-like") {
		// What a healthy agent sends: the next seq, holding every attempt it has, the
		// leased ones reported started.
		req := control.HeartbeatReq{SessionID: sid, Seq: last + 1, Holding: cands}
		for _, id := range cands {
			if m.atts[id].state == domain.AttemptLeased {
				req.Started = append(req.Started, id)
			}
		}
		r.begin("heartbeat(agent)")
		r.doHeartbeat(req)
		return
	}
	seqKind := rapid.SampledFrom([]string{"next", "next", "next", "duplicate", "old", "jump"}).Draw(t, "seq")
	seq := map[string]int64{"next": last + 1, "duplicate": last, "old": last - 1, "jump": last + 3}[seqKind]
	if len(m.attIDs) > 0 && rapid.Bool().Draw(t, "name-foreign") {
		cands = append(cands, rapid.SampledFrom(m.attIDs).Draw(t, "foreign"))
	}
	if rapid.IntRange(0, 5).Draw(t, "name-unknown") == 0 {
		cands = append(cands, domain.NewAttemptID())
	}
	req := control.HeartbeatReq{SessionID: sid, Seq: seq}
	for i, id := range cands {
		if rapid.IntRange(0, 4).Draw(t, fmt.Sprintf("hold%d", i)) > 0 {
			req.Holding = append(req.Holding, id)
		}
		if rapid.IntRange(0, 2).Draw(t, fmt.Sprintf("started%d", i)) == 0 {
			req.Started = append(req.Started, id)
		}
		if rapid.IntRange(0, 5).Draw(t, fmt.Sprintf("stopped%d", i)) == 0 {
			req.Stopped = append(req.Stopped, control.StoppedAttempt{AttemptID: id, Reason: domain.ReasonSelfFenced})
		}
	}
	r.begin(fmt.Sprintf("heartbeat(%s, holding %d, started %d, stopped %d)", seqKind, len(req.Holding), len(req.Started), len(req.Stopped)))
	r.doHeartbeat(req)
}

func (r *mrun) doHeartbeat(req control.HeartbeatReq) {
	r.rt.Helper()
	m, sid, seq := r.m, req.SessionID, req.Seq
	r.disrupt(func() error { _, err := r.e.svc.Heartbeat(r.ctx, req); return err })
	ans, err := r.e.svc.Heartbeat(r.ctx, req)
	got := errKind(err)
	r.checkFirst(got)
	if f := m.fence(sid); f != "" {
		if got != "fenced:"+f {
			r.fatalf("Heartbeat from a %s session: %s (I7)", f, got)
		}
		r.stats["fenced "+f]++
		r.done(true)
		return
	}
	if err != nil {
		r.fatalf("Heartbeat: %v", err)
	}
	n := m.nodes[m.sessions[sid].node]
	accepted := n.lastSeq < seq
	var lost []*mAttempt
	if accepted {
		n.lastSeq, n.lastHB = seq, m.now
		for _, id := range req.Started {
			if a := m.atts[id]; a != nil && a.session == sid && a.state == domain.AttemptLeased {
				a.state, a.commandStarted = domain.AttemptRunning, true
				m.jobs[a.job].executions++
			}
		}
		for _, id := range req.Holding {
			if a := m.atts[id]; a != nil && a.session == sid && a.live() && a.lease.After(m.now) {
				a.lease = m.now.Add(mLease)
				if a.lease.After(a.deadline) {
					a.lease = a.deadline
				}
			}
		}
		for _, st := range req.Stopped {
			a := m.atts[st.AttemptID]
			if a == nil || a.session != sid || !a.live() {
				continue
			}
			if a.stopRequested {
				a.state, a.settled = domain.AttemptCancelled, true
				continue
			}
			a.state = domain.AttemptLost
			lost = append(lost, a)
		}
	}
	var stop []domain.AttemptID
	for _, id := range req.Holding {
		a := m.atts[id]
		if a == nil || a.session != sid || !a.live() || a.stopRequested || !a.lease.After(m.now) {
			stop = append(stop, id)
		}
	}
	for _, a := range lost {
		m.lossPath(a)
	}
	r.stats[fmt.Sprintf("heartbeat accepted=%v stops=%v lost=%d", accepted, len(stop) > 0, len(lost))]++
	if ans.Accepted != accepted || !slices.Equal(ans.Stop, stop) || ans.Draining != (n.state == control.NodeDraining) {
		r.answerf("Heartbeat answered accepted %v stop %v draining %v; model %v %v %v", ans.Accepted, ans.Stop, ans.Draining,
			accepted, stop, n.state == control.NodeDraining)
	}
	r.done(!accepted)
}

// agentFinish: the agent writes an attempt's outcome (output.tar first on success) and
// does not call Complete (it crashed, or its reply is still to come).
func (r *mrun) agentFinish(t *rapid.T) {
	if len(r.m.attIDs) == 0 {
		r.submit(t)
		return
	}
	id, _ := r.drawAttempt(t, "attempt", (*mAttempt).live)
	if r.m.atts[id] == nil {
		id = rapid.SampledFrom(r.m.attIDs).Draw(t, "any-attempt")
	}
	kind := rapid.SampledFrom([]string{"success", "success", "failure", "timeout"}).Draw(t, "outcome")
	r.begin("agent-writes-" + kind)
	r.writeOutcome(r.m.atts[id], kind)
	r.done(false)
}

func (r *mrun) writeOutcome(a *mAttempt, kind string) {
	r.rt.Helper()
	if a.outcome != "" {
		return // create-if-absent: the first outcome stands
	}
	n := node{id: a.node, sid: a.session}
	o := outcomeFor(a.job, a.id, n, kind == "success")
	if kind == "timeout" {
		o.State, o.Reason, o.ExitCode = domain.AttemptTimedOut, domain.ReasonRunTimeout, nil
	}
	if kind == "success" {
		if err := r.e.raw.CreateIfAbsent(r.ctx, domain.OutputKey(a.job, a.id).String(), outputFor(a.id)); err != nil {
			r.fatalf("write output.tar: %v", err)
		}
	}
	if err := r.e.raw.CreateIfAbsent(r.ctx, domain.OutcomeKey(a.job, a.id).String(), domain.Encode(o)); err != nil {
		r.fatalf("write outcome.json: %v", err)
	}
	a.outcome = kind
}

func drawFault(t *rapid.T) rfault {
	return rapid.SampledFrom([]rfault{fNone, fNone, fNone, fBefore, fLose}).Draw(t, "result-fault")
}

func (r *mrun) installFault(job domain.JobID, f rfault) {
	key := objstore.KeyIs(domain.ResultKey(job).String())
	switch f {
	case fBefore:
		r.e.fault.FailNext(objstore.OpCreateIfAbsent, key, 1)
	case fLose:
		r.e.fault.LoseResponses(objstore.OpCreateIfAbsent, key, 1)
	}
}

func (r *mrun) complete(t *rapid.T) {
	if len(r.m.attIDs) == 0 {
		r.claim(t)
		return
	}
	id, known := r.drawAttempt(t, "attempt", (*mAttempt).completable)
	if known && r.m.atts[id].outcome == "" && (r.pending != nil || rapid.IntRange(0, 3).Draw(t, "write-first") > 0) {
		r.writeOutcome(r.m.atts[id], rapid.SampledFrom([]string{"success", "success", "failure", "timeout"}).Draw(t, "outcome"))
	}
	f := drawFault(t)
	if r.pending != nil {
		f = fNone // the drawn disruption is this call's fault
	}
	dup := f == fNone && r.pending == nil && rapid.Bool().Draw(t, "duplicate")
	r.begin(fmt.Sprintf("complete(known %v, fault %s, duplicate %v)", known, f, dup))
	if known {
		r.installFault(r.m.atts[id].job, f)
	}
	r.disrupt(func() error { _, err := r.e.svc.Complete(r.ctx, id); return err })
	ans, err := r.e.svc.Complete(r.ctx, id)
	r.e.fault.Reset()
	got := errKind(err)
	r.checkFirst(got)
	want, wantRec, wantRes, unchanged := r.modelComplete(id, known, f)
	r.stats[fmt.Sprintf("complete -> %s recorded=%v result=%v", want, wantRec, wantRes != "none")]++
	if r.lenient && got == "infra" {
		r.fatalf("the retry of a disrupted Complete, with no fault left, answered infra: %v", err)
	}
	if got != want || (err == nil && (ans.Recorded != wantRec || resultKey(ans.Result) != wantRes)) {
		r.answerf("Complete: %s recorded %v result %s; model %s %v %s", got, ans.Recorded, resultKey(ans.Result), want, wantRec, wantRes)
	}
	if err == nil && ans.Result != nil && !r.lenient {
		r.checkAcked(*ans.Result)
	}
	r.done(unchanged)
	if dup {
		r.begin("duplicate complete")
		ans2, err2 := r.e.svc.Complete(r.ctx, id)
		if errKind(err2) != got || ans2.Recorded != ans.Recorded || resultKey(ans2.Result) != resultKey(ans.Result) {
			r.fatalf("duplicate Complete: %s %v %s; first %s %v %s (I8)", errKind(err2), ans2.Recorded, resultKey(ans2.Result),
				got, ans.Recorded, resultKey(ans.Result))
		}
		r.done(true)
	}
}

// doComplete is Complete of a known attempt with no result fault, checked against the
// model (the retry, if a disruption is pending).
func (r *mrun) doComplete(id domain.AttemptID) {
	r.rt.Helper()
	r.disrupt(func() error { _, err := r.e.svc.Complete(r.ctx, id); return err })
	ans, err := r.e.svc.Complete(r.ctx, id)
	got := errKind(err)
	r.checkFirst(got)
	want, wantRec, wantRes, unchanged := r.modelComplete(id, true, fNone)
	if r.lenient && got == "infra" {
		r.fatalf("the retry of a disrupted Complete, with no fault left, answered infra: %v", err)
	}
	if got != want || (err == nil && (ans.Recorded != wantRec || resultKey(ans.Result) != wantRes)) {
		r.answerf("Complete: %s recorded %v result %s; model %s %v %s", got, ans.Recorded, resultKey(ans.Result), want, wantRec, wantRes)
	}
	if err == nil && ans.Result != nil && !r.lenient {
		r.checkAcked(*ans.Result)
	}
	r.done(unchanged)
}

// checkAcked: an acknowledged result is the published one (I12).
func (r *mrun) checkAcked(res domain.Result) {
	r.rt.Helper()
	b, _, err := r.e.raw.Get(r.ctx, domain.ResultKey(res.JobID).String(), 1<<20)
	if err != nil || !bytes.Equal(b, domain.Encode(res)) {
		r.fatalf("acknowledged result %s is not the published one %q (%v) (I12)", resultKey(&res), b, err)
	}
}

// modelComplete is Complete on the model: the expected error kind, Recorded, result key,
// and whether the call changes nothing.
func (r *mrun) modelComplete(id domain.AttemptID, known bool, f rfault) (string, bool, string, bool) {
	m := r.m
	if !known {
		return "unknown_attempt", false, "none", true
	}
	a := m.atts[id]
	j := m.jobs[a.job]
	if a.outcome == "" {
		return "no_outcome", false, "none", true
	}
	answer := func() string {
		if j.state.Terminal() {
			return j.dec.key()
		}
		return "none"
	}
	if a.outcome == "success" {
		d, ok, infra := m.decide(j, "success", a, "", f)
		switch {
		case infra:
			return "infra", false, "", false
		case ok:
			if d.winner != id {
				m.stats["late success loses"]++ // another decision stood
			}
			return "ok", true, d.key(), false
		}
		m.stats["late success loses"]++
		return "ok", false, answer(), false
	}
	state := domain.AttemptFailed
	if a.outcome == "timeout" {
		state = domain.AttemptTimedOut
	}
	spent := m.settleFailure(a, state, true)
	if spent != "" {
		d, ok, infra := m.decide(j, "failure", nil, spent, f)
		if infra {
			return "infra", false, "", false
		}
		if ok {
			return "ok", true, d.key(), false
		}
	}
	return "ok", true, answer(), false
}

func (r *mrun) release(t *rapid.T) {
	id, known := r.drawAttempt(t, "attempt", (*mAttempt).live)
	sid := domain.NewSessionID()
	if known {
		sid = r.m.atts[id].session
	}
	if rapid.IntRange(0, 4).Draw(t, "other-session") == 0 {
		sid = r.drawSession(t, "session")
	}
	r.begin(fmt.Sprintf("release(known %v)", known))
	r.doRelease(sid, id, known)
}

func (r *mrun) doRelease(sid domain.SessionID, id domain.AttemptID, known bool) {
	r.rt.Helper()
	r.disrupt(func() error { return r.e.svc.Release(r.ctx, sid, id) })
	err := r.e.svc.Release(r.ctx, sid, id)
	got := errKind(err)
	r.checkFirst(got)
	m := r.m
	want, unchanged := "ok", true
	switch {
	case m.fence(sid) != "":
		want = "fenced:" + m.fence(sid)
	case !known:
		want = "not_found"
	default:
		unchanged = !m.release(m.atts[id], sid)
	}
	if got != want {
		r.fatalf("Release: %s (%v); model %s", got, err, want)
	}
	r.done(unchanged)
}

// release is Release of attempt a by session sid, which is current (PLAN.md section 2.4,
// D10, D28); it reports whether anything changed. Only this session's attempt is
// touched. Live with an unexpired lease: ABANDONED, uncharged, and at the dispatch limit
// the job is decided FAILED. Live with an expired lease: not a release; LOST, and the
// loss path runs in the same call. A LOST attempt of this session still unsettled (the
// loss path failed earlier) is settled.
func (m *model) release(a *mAttempt, sid domain.SessionID) bool {
	j := m.jobs[a.job]
	changed := false
	switch {
	case a.session != sid:
	case a.live() && a.lease.After(m.now):
		a.state, a.settled = domain.AttemptAbandoned, true
		if j.dispatched < j.maxDispatches { // at the limit it waits for Decide
			m.backToPending(j)
		}
		m.stats["release: lease live, ABANDONED"]++
		changed = true
	case a.live():
		a.state = domain.AttemptLost
		m.stats["release: refused, the lease had expired (LOST)"]++
		if a.outcome == "success" {
			m.stats["release: refused, the lease had expired, success outcome"]++
		}
		m.lossPath(a)
		return true
	case a.state == domain.AttemptLost && !a.settled:
		m.lossPath(a)
		return true
	}
	if a.session == sid && a.state == domain.AttemptAbandoned && j.dec == nil && j.dispatched >= j.maxDispatches {
		m.decide(j, "failure", nil, domain.ReasonDispatchLimit, fNone)
		changed = true
	}
	return changed
}

// releaseExpired drives D28: a grant's lease runs out and, before any reaper tick, the
// agent's Release arrives (a drain whose hand-back came too late). The attempt is LOST
// and charged exactly as if the reaper had found it first; a success it had uploaded
// still wins. Sometimes the reaper is first, and the Release then changes nothing.
func (r *mrun) releaseExpired(t *rapid.T) {
	req := jobReq{tag: "stable", arch: domain.ArchAny, vcpus: 1, maxAttempts: rapid.IntRange(1, 2).Draw(t, "expired-max-attempts"), timeoutS: 30}
	a := r.makeBusy(req, true)
	if a == nil {
		return
	}
	outcome := rapid.SampledFrom([]string{"", "success", "success", "success", "failure"}).Draw(t, "expired-outcome")
	// Exactly onto the lease (the first instant it is not live), or past it.
	d := a.lease.Sub(r.m.now) + rapid.SampledFrom([]time.Duration{0, time.Millisecond, time.Second}).Draw(t, "past-lease")
	r.begin(fmt.Sprintf("advance(%v, scenario: past the lease)", d))
	r.e.clock.Advance(d)
	r.m.now = r.m.now.Add(d)
	r.done(true)
	if outcome != "" {
		// The agent finished (or failed) but its Complete never arrived; the files are
		// there for the loss path to read.
		r.writeOutcome(a, outcome)
	}
	if rapid.IntRange(0, 2).Draw(t, "reaper-first") == 0 {
		pend := r.pending
		r.pending = nil
		r.reaper(t)
		r.pending = pend
		r.stats["release: after the reaper had expired the lease"]++
	}
	r.begin("release(scenario: lease expired)")
	r.doRelease(a.session, a.id, true)
}

// drainLost drives D27: a node misses its heartbeats past the session TTL and is LOST;
// the operator drains it (remembered, since nothing can be told to a node that is not
// there); the node comes back and registers, and must start DRAINING, be granted nothing
// and leave.
func (r *mrun) drainLost(t *rapid.T) {
	m := r.m
	var withSession, lost []nodeSpec
	for _, s := range r.pool {
		switch n := m.nodes[s.id]; {
		case n == nil:
		case n.state == control.NodeLost:
			lost = append(lost, s)
		case n.session != nil:
			withSession = append(withSession, s)
		}
	}
	var s nodeSpec
	switch {
	case len(lost) > 0:
		s = rapid.SampledFrom(lost).Draw(t, "lost-node")
	case len(withSession) > 0:
		s = rapid.SampledFrom(withSession).Draw(t, "node-to-lose")
		d := m.nodes[s.id].lastHB.Add(mTTL).Sub(m.now)
		if d > 0 {
			r.begin(fmt.Sprintf("advance(%v, scenario: to the session TTL)", d))
			r.e.clock.Advance(d)
			m.now = m.now.Add(d)
			r.done(true)
		}
		r.reaper(t)
	default:
		r.drain(t)
		return
	}
	if m.nodes[s.id].state != control.NodeLost {
		return // a disrupted reaper may not have got there; the random actions go on
	}
	r.doDrain(s)
	if rapid.IntRange(0, 4).Draw(t, "evict-instead") == 0 {
		// The operator's override: the node is LEFT and the drain is dropped with it.
		r.doEvict(s)
		r.stats["evict: of a LOST node with a drain pending"]++
	}
	sid := domain.NewSessionID()
	r.begin("register(scenario: the drained LOST node returns)")
	r.doRegister(s, sid, nil)
	if n := m.nodes[s.id]; n.session != nil && *n.session == sid {
		r.begin("claim(scenario: by the returned node)")
		r.doClaim(sid, domain.NewClaimID(), control.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192})
	}
}

// drainRelease is what an agent does on SIGTERM past its drain deadline: the node is
// drained and every attempt it still runs is handed back (ABANDONED, not charged; D10).
func (r *mrun) drainRelease(t *rapid.T) {
	var current []domain.SessionID
	for _, sid := range r.m.sessIDs {
		if r.m.fence(sid) == "" {
			current = append(current, sid)
		}
	}
	if len(current) == 0 {
		r.drain(t)
		return
	}
	sid := rapid.SampledFrom(current).Draw(t, "session")
	n := r.m.nodes[r.m.sessions[sid].node]
	r.doDrain(n.spec)
	for _, id := range slices.Clone(r.m.attIDs) {
		a := r.m.atts[id]
		if a.session != sid || !a.live() {
			continue
		}
		// A lease that ran out before the hand-back is a loss, not a release (D28).
		r.begin("release(drained)")
		if err := r.e.svc.Release(r.ctx, sid, id); err != nil {
			r.fatalf("Release: %v", err)
		}
		r.m.release(a, sid)
		r.done(false)
	}
}

func (r *mrun) drawNode(t *rapid.T) nodeSpec { return rapid.SampledFrom(r.pool).Draw(t, "node") }

func (r *mrun) drain(t *rapid.T) { r.doDrain(r.drawNode(t)) }

// doDrain is Drain of node s, checked against the model (PLAN.md section 2.4, D27): by
// the state the node is found in. ACTIVE becomes DRAINING; LOST keeps the request for
// the node's next register; DRAINING and LEFT are left alone; unknown is not_found. The
// answer names the state found and whether the drain is pending.
func (r *mrun) doDrain(s nodeSpec) {
	r.rt.Helper()
	r.begin("drain")
	ans, err := r.e.svc.Drain(r.ctx, s.id)
	n := r.m.nodes[s.id]
	want := "ok"
	unchanged := true
	var wantAns control.DrainAnswer
	if n == nil {
		want = "unknown_node" // 404, kind not_found
	} else {
		wantAns.Found = n.state
		switch n.state {
		case control.NodeActive:
			n.state, unchanged = control.NodeDraining, false
		case control.NodeLost:
			wantAns.Pending = true
			unchanged = n.drainRequested // a repeat changes nothing
			n.drainRequested = true
			r.stats["drain: of a LOST node, remembered"]++
		}
		r.stats["drain: found "+string(wantAns.Found)]++
	}
	if got := errKind(err); got != want {
		r.fatalf("Drain: %s (%v); model %s", got, err, want)
	}
	if ans != wantAns {
		r.fatalf("Drain answered %+v; model %+v (D27)", ans, wantAns)
	}
	r.done(unchanged)
}

func (r *mrun) evict(t *rapid.T) { r.doEvict(r.drawNode(t)) }

// evictBusy evicts a node that holds live attempts, after the agent wrote the outcome of
// some of them (the node died after finishing them, before Complete): every one goes
// through the loss path, which reads outcome.json and output.tar.
func (r *mrun) evictBusy(t *rapid.T) {
	var busy []nodeSpec
	for _, s := range r.pool {
		for _, a := range r.m.atts {
			if a.node == s.id && a.live() && !slices.ContainsFunc(busy, func(b nodeSpec) bool { return b.id == s.id }) {
				busy = append(busy, s)
			}
		}
	}
	if len(busy) == 0 {
		// Make one busy: an eligible job claimed by an ACTIVE node.
		if a := r.makeBusy(jobReq{tag: "stable", arch: domain.ArchAny, vcpus: 1, maxAttempts: 2, timeoutS: 30}, true); a != nil {
			busy = append(busy, r.m.nodes[a.node].spec)
		}
	}
	if len(busy) == 0 {
		r.evict(t)
		return
	}
	s := rapid.SampledFrom(busy).Draw(t, "busy-node")
	for _, id := range r.m.attIDs {
		if a := r.m.atts[id]; a.node == s.id && a.live() && a.outcome == "" && rapid.IntRange(0, 3).Draw(t, "busy-outcome") > 0 {
			r.writeOutcome(a, rapid.SampledFrom([]string{"success", "success", "success", "failure", "timeout"}).Draw(t, "outcome"))
		}
	}
	r.doEvict(s)
}

// drainVanish drives the other order of D27: the operator drains a node that is there,
// and the node goes away before it has left. Either the reaper ends its session (LOST,
// with the drain kept as the mark, which an evict still drops) and the node registers
// again, or its restarted agent supersedes the DRAINING session before the reaper runs.
// Both ways the node must start DRAINING with a fresh deadline and be granted nothing.
func (r *mrun) drainVanish(t *rapid.T) {
	m := r.m
	var draining, active []nodeSpec
	for _, s := range r.pool {
		switch n := m.nodes[s.id]; {
		case n == nil || n.session == nil:
		case n.state == control.NodeDraining:
			draining = append(draining, s)
		case n.state == control.NodeActive:
			active = append(active, s)
		}
	}
	var s nodeSpec
	switch {
	case len(draining) > 0 && (len(active) == 0 || rapid.Bool().Draw(t, "already-draining")):
		s = rapid.SampledFrom(draining).Draw(t, "draining-node")
	case len(active) > 0:
		s = rapid.SampledFrom(active).Draw(t, "node-to-drain")
		r.doDrain(s)
	default:
		r.drain(t)
		return
	}
	n := m.nodes[s.id]
	sid := domain.NewSessionID()
	if rapid.Bool().Draw(t, "takeover") {
		old := *n.session
		r.begin("register(scenario: the draining node's agent restarted)")
		r.doRegister(s, sid, &old)
	} else {
		if d := n.lastHB.Add(mTTL).Sub(m.now); d > 0 {
			r.begin(fmt.Sprintf("advance(%v, scenario: to the session TTL of the draining node)", d))
			r.e.clock.Advance(d)
			m.now = m.now.Add(d)
			r.done(true)
		}
		r.reaper(t)
		if n.state != control.NodeLost {
			return // a disrupted reaper may not have got there; the random actions go on
		}
		if rapid.IntRange(0, 4).Draw(t, "evict-instead") == 0 {
			r.doEvict(s)
		}
		r.begin("register(scenario: the node that vanished while DRAINING returns)")
		r.doRegister(s, sid, nil)
	}
	if n.session != nil && *n.session == sid {
		r.begin("claim(scenario: by the returned node)")
		r.doClaim(sid, domain.NewClaimID(), control.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192})
	}
}

// makeBusy submits req and claims it on an ACTIVE node with the capability; it returns
// the new attempt, or nil if the claim granted it nothing (older jobs come first, D23).
// With hold, a pending disruption waits for the caller's own call.
func (r *mrun) makeBusy(req jobReq, hold bool) *mAttempt {
	r.rt.Helper()
	p := r.pending
	if hold {
		r.pending = nil
		defer func() { r.pending = p }()
	}
	for _, sp := range r.pool {
		if !slices.Contains(sp.caps, domain.CapFirecracker) {
			continue
		}
		n := r.m.nodes[sp.id]
		if n == nil || n.session == nil || n.state != control.NodeActive {
			// Bring the node (back) in. A drain is not ended by a new session (D27): a
			// DRAINING node finishes leaving first, as its agent would, and a node that
			// comes back to a drain kept for it leaves and then starts again.
			pend := r.pending
			r.pending = nil
			for range 2 {
				if n != nil && n.session != nil {
					r.doDeregister(*n.session, "deregister(scenario: the drain ends)")
				}
				r.begin("register(scenario)")
				r.doRegister(sp, domain.NewSessionID(), nil)
				if n = r.m.nodes[sp.id]; n.state == control.NodeActive {
					break
				}
			}
			r.pending = pend
		}
		id := domain.NewJobID()
		pend := r.pending
		r.pending = nil
		r.begin("submit(scenario)")
		r.doSubmit(id, req)
		r.pending = pend
		r.begin("claim(scenario)")
		r.doClaim(*n.session, domain.NewClaimID(), control.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192})
		for _, a := range r.m.atts {
			if a.job == id && a.live() {
				return a
			}
		}
		r.stats["scenario: claim did not grant the new job"]++
		return nil
	}
	r.stats["scenario: no ACTIVE node with the capability"]++
	return nil
}

// lateSuccess drives the history a late success needs: attempt A's lease runs out with
// no outcome, the reaper charges it and the job is claimed again (B), then A's success
// arrives and Complete(A) races B (D11: the earlier attempt's success may still win).
func (r *mrun) lateSuccess(t *rapid.T) {
	a := r.makeBusy(jobReq{tag: "stable", arch: domain.ArchAny, vcpus: 1, maxAttempts: 2, timeoutS: 30}, false)
	if a == nil {
		return
	}
	n := r.m.nodes[a.node]
	r.begin("heartbeat(scenario: renew the session, not A)")
	r.doHeartbeat(control.HeartbeatReq{SessionID: *n.session, Seq: n.lastSeq + 1})
	d := a.lease.Sub(r.m.now)
	r.begin(fmt.Sprintf("advance(%v, scenario: to A's lease)", d))
	r.e.clock.Advance(d)
	r.m.now = r.m.now.Add(d)
	r.done(true)
	r.reaper(t)
	if n.session != nil {
		r.begin("claim(scenario: B)")
		r.doClaim(*n.session, domain.NewClaimID(), control.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192})
	}
	var b *mAttempt
	for _, x := range r.m.jobAtts(a.job) {
		if x.live() {
			b = x
		}
	}
	bFirst := b != nil && rapid.Bool().Draw(t, "b-first")
	if bFirst {
		// B succeeds first: A's late success then loses (and is not charged).
		r.writeOutcome(b, "success")
		r.begin("complete(scenario: B first)")
		r.doComplete(b.id)
	}
	r.writeOutcome(a, "success")
	r.begin("complete(scenario: A late)")
	r.doComplete(a.id)
	if b != nil && !bFirst {
		// A won; B's timeout arrives after the decision and charges nothing (D11).
		r.writeOutcome(b, rapid.SampledFrom([]string{"timeout", "failure"}).Draw(t, "b-outcome"))
		r.begin("complete(scenario: B after A won)")
		r.doComplete(b.id)
	}
}

// cancelRunning cancels a job while its attempt runs, then the agent reports the stop:
// the attempt ends CANCELLED, not LOST (PLAN.md section 2.4, stop_requested).
func (r *mrun) cancelRunning(t *rapid.T) {
	a := r.makeBusy(jobReq{tag: "stable", arch: domain.ArchAny, vcpus: 1, maxAttempts: 2, timeoutS: 30}, false)
	if a == nil {
		return
	}
	r.begin("cancel(scenario: running)")
	res, err := r.e.svc.Cancel(r.ctx, a.job)
	d, _, _ := r.m.decide(r.m.jobs[a.job], "cancel", nil, "", fNone)
	if err != nil || resultKey(&res) != d.key() {
		r.fatalf("Cancel: %v %s; model %s", err, resultKey(&res), d.key())
	}
	r.done(false)
	n := r.m.nodes[a.node]
	if n.session == nil || *n.session != a.session {
		return
	}
	r.begin("heartbeat(scenario: stopped)")
	r.doHeartbeat(control.HeartbeatReq{SessionID: a.session, Seq: n.lastSeq + 1,
		Stopped: []control.StoppedAttempt{{AttemptID: a.id, Reason: domain.ReasonStopped}}})
}

// completeBusy: a fresh attempt finishes with a drawn outcome and Complete is called,
// often on a job with max_attempts 1 so a failure spends the budget and Decide runs.
func (r *mrun) completeBusy(t *rapid.T) {
	req := jobReq{tag: "stable", arch: domain.ArchAny, vcpus: 1, maxAttempts: rapid.IntRange(1, 2).Draw(t, "busy-max-attempts"), timeoutS: 30}
	a := r.makeBusy(req, true)
	if a == nil {
		return
	}
	r.writeOutcome(a, rapid.SampledFrom([]string{"success", "failure", "timeout"}).Draw(t, "busy-outcome"))
	r.begin("complete(busy)")
	r.doComplete(a.id)
}

// dispatchLimit drives a job with max_attempts 1 (2 dispatches) through two releases:
// the second hands it back at the limit and Decide fails it (dispatch_limit, D10).
func (r *mrun) dispatchLimit(*rapid.T) {
	req := jobReq{tag: "stable", arch: domain.ArchAny, vcpus: 1, maxAttempts: 1, timeoutS: 30}
	a := r.makeBusy(req, false)
	for range 2 {
		if a == nil {
			return
		}
		r.begin("release(scenario)")
		r.doRelease(a.session, a.id, true)
		j := r.m.jobs[a.job]
		if j.state != domain.JobPending {
			return
		}
		a = nil
		n := r.m.nodes[r.m.atts[r.m.jobAtts(j.id)[0].id].node]
		if n.session == nil {
			return
		}
		r.begin("claim(scenario: again)")
		r.doClaim(*n.session, domain.NewClaimID(), control.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192})
		for _, x := range r.m.jobAtts(j.id) {
			if x.live() {
				a = x
			}
		}
	}
}

func (r *mrun) doEvict(s nodeSpec) {
	r.begin("evict")
	r.disrupt(func() error { return r.e.svc.Evict(r.ctx, s.id) })
	err := r.e.svc.Evict(r.ctx, s.id)
	r.checkFirst(errKind(err))
	m := r.m
	n := m.nodes[s.id]
	want := "ok"
	if n == nil {
		want = "not_found"
	} else {
		var lost []*mAttempt
		if n.session != nil {
			m.endSession(*n.session, "evicted")
			lost = m.loseLive(*n.session)
		}
		n.state, n.session, n.drainRequested = control.NodeLeft, nil, false // LEFT drops a remembered drain (D27)
		for _, a := range lost {
			m.lossPath(a)
		}
	}
	if got := errKind(err); got != want {
		r.fatalf("Evict: %s (%v); model %s", got, err, want)
	}
	r.done(n == nil)
}

func (r *mrun) deregister(t *rapid.T) { r.doDeregister(r.drawSession(t, "session"), "deregister") }

// doDeregister is Deregister of session sid, checked against the model.
func (r *mrun) doDeregister(sid domain.SessionID, step string) {
	r.begin(step)
	r.disrupt(func() error { return r.e.svc.Deregister(r.ctx, sid) })
	err := r.e.svc.Deregister(r.ctx, sid)
	r.checkFirst(errKind(err))
	if err != nil {
		r.fatalf("Deregister: %v (it is idempotent: a fenced session answers nil)", err)
	}
	m := r.m
	if m.fence(sid) != "" {
		r.done(true)
		return
	}
	n := m.nodes[m.sessions[sid].node]
	m.endSession(sid, "deregistered")
	lost := m.loseLive(sid)
	n.state, n.session = control.NodeLeft, nil
	for _, a := range lost {
		m.lossPath(a)
	}
	r.done(false)
}

func (r *mrun) cancel(t *rapid.T) {
	var id domain.JobID
	if len(r.m.jobIDs) == 0 || rapid.IntRange(0, 9).Draw(t, "unknown-job") == 0 {
		id = domain.NewJobID()
	} else {
		id = rapid.SampledFrom(r.m.jobIDs).Draw(t, "job")
	}
	f := drawFault(t)
	if r.pending != nil {
		f = fNone // the drawn disruption is this call's fault
	}
	r.begin("cancel(fault " + f.String() + ")")
	r.installFault(id, f)
	r.disrupt(func() error { _, err := r.e.svc.Cancel(r.ctx, id); return err })
	res, err := r.e.svc.Cancel(r.ctx, id)
	r.e.fault.Reset()
	got := errKind(err)
	r.checkFirst(got)
	j := r.m.jobs[id]
	if j == nil {
		if got != "not_found" {
			r.fatalf("Cancel of an unknown job: %s", got)
		}
		r.done(true)
		return
	}
	terminal := j.state.Terminal()
	d, _, infra := r.m.decide(j, "cancel", nil, "", f)
	switch {
	case infra:
		if got != "infra" {
			r.fatalf("Cancel with result write %s: %s, want infra", f, got)
		}
	case got != "ok" || resultKey(&res) != d.key():
		r.fatalf("Cancel: %s %s; model %s (I12)", got, resultKey(&res), d.key())
	default:
		r.checkAcked(res)
	}
	r.done(terminal)
}

var advanceSteps = []time.Duration{time.Millisecond, time.Second, 2 * time.Second, 5 * time.Second, 9 * time.Second,
	10 * time.Second, 11 * time.Second, 40 * time.Second}

func (r *mrun) advance(t *rapid.T) {
	m := r.m
	var d time.Duration
	var bounds []time.Time
	for _, a := range m.atts {
		if a.live() && a.lease.After(m.now) {
			bounds = append(bounds, a.lease)
		}
	}
	for _, n := range m.nodes {
		if n.session != nil && n.lastHB.Add(mTTL).After(m.now) {
			bounds = append(bounds, n.lastHB.Add(mTTL))
		}
	}
	sort.Slice(bounds, func(i, j int) bool { return bounds[i].Before(bounds[j]) })
	if len(bounds) > 0 && rapid.Bool().Draw(t, "to-boundary") {
		b := rapid.SampledFrom(bounds).Draw(t, "boundary")
		d = b.Sub(m.now)
		if rapid.Bool().Draw(t, "just-before") && d > time.Millisecond {
			d -= time.Millisecond
		}
	} else {
		d = rapid.SampledFrom(advanceSteps).Draw(t, "step")
	}
	r.begin(fmt.Sprintf("advance(%v)", d))
	r.e.clock.Advance(d)
	m.now = m.now.Add(d)
	r.done(true)
}

// tick: a little time passes and the reaper runs, as it does every second in flamed.
func (r *mrun) tick(t *rapid.T) {
	d := time.Duration(rapid.IntRange(1, 3).Draw(t, "tick-s")) * time.Second
	r.begin("tick")
	r.e.clock.Advance(d)
	r.m.now = r.m.now.Add(d)
	if err := r.e.svc.ReaperTick(r.ctx); err != nil {
		r.fatalf("ReaperTick: %v", err)
	}
	r.m.reaper()
	r.done(false)
}

func (r *mrun) reaper(*rapid.T) {
	r.begin("reaper")
	r.disrupt(func() error { return r.e.svc.ReaperTick(r.ctx) })
	if err := r.e.svc.ReaperTick(r.ctx); err != nil {
		r.fatalf("ReaperTick: %v", err)
	}
	r.m.reaper()
	r.done(false)
}

func (r *mrun) restart(*rapid.T) {
	r.begin("restart")
	r.disrupt(func() error { return r.e.tryRestart(r.ctx) })
	r.e.restart(r.rt, r.ctx)
	for _, j := range r.m.sortedJobs() {
		if j.state == domain.JobFinalizing {
			r.m.publish(j, fNone)
		}
	}
	r.done(false)
}

// Pins: I1, I2, I3, I4, I6, I7, I8, I11, I12, I13 (and I5's no_eligible_node).
func TestModelControlPlane(t *testing.T) {
	runModel(t, 40, map[string]int{"disrupt": 2}, baseCoverage)
}

// TestModelControlPlane_Disruptions is the same model with the disrupt action drawn far
// more often (model_disrupt_int_test.go): faults on every store operation the modelled
// calls make and crashes at every control crash point, each a coverage verdict.
// Pins: I3, I4, I12 under faults and crashes; section 2.3's "charged only after its
// outcome was checked" (review finding 1).
func TestModelControlPlane_Disruptions(t *testing.T) {
	runModel(t, 40, map[string]int{"disrupt": 24, "submit": 2}, disruptCoverage)
}

// runModel runs the model property: cases rapid cases (unless -rapid.checks is given),
// the action weights below with weight overrides, and coverage as a verdict
// (model_coverage_int_test.go).
func runModel(t *testing.T, cases int, weights map[string]int, required func(*testing.T) []string) {
	pgURL := pgstoretest.URL(t)
	budget := newCaseBudget(cases)
	stats := modelStats{}
	defer func() {
		t.Logf("what the cases reached:\n%s", stats)
		coverageVerdict(t, stats, required(t))
	}()
	budget.check(t, func(rt *rapid.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		e := newEnvWith(rt, pgURL, memoryBackend, modelConfig)
		e.publishImage(rt, ctx, "stable", domain.ArchAMD64)
		r := &mrun{rt: rt, ctx: ctx, e: e, m: newModel(e.clock.Now(), stats), stats: stats, seen: map[domain.AttemptID]domain.JobID{},
			firstR: map[domain.JobID][]byte{}, specs: map[domain.JobID][]byte{}}
		for i := range rapid.IntRange(1, 3).Draw(rt, "nodes") {
			r.pool = append(r.pool, drawNodeSpec(rt, i))
		}
		r.prev = r.read()
		// Start with a node and a few jobs so the actions have something to work on.
		r.begin("register(fresh)")
		sid := domain.NewSessionID()
		if _, err := e.svc.Register(ctx, r.registerInput(r.pool[0], sid, nil)); err != nil {
			rt.Fatalf("Register: %v", err)
		}
		r.m.nodes[r.pool[0].id] = &mNode{spec: r.pool[0], state: control.NodeActive, session: &sid, lastHB: r.m.now}
		r.m.sessions[sid] = &mSession{node: r.pool[0].id}
		r.m.sessIDs = append(r.m.sessIDs, sid)
		r.done(false)
		for range rapid.IntRange(1, 3).Draw(rt, "initial-jobs") {
			r.submit(rt)
		}
		// rapid picks actions uniformly by key; the weights below are how many keys each
		// action has, so the agent-side calls dominate and nodes are not torn down faster
		// than work can run on them.
		actions := map[string]func(*rapid.T){}
		for name, w := range map[string]struct {
			n int
			f func(*rapid.T)
		}{
			"submit": {3, r.submit}, "resubmit": {1, r.resubmit}, "register": {2, r.register},
			"claim": {4, r.claim}, "claim-replay": {1, r.replayClaim}, "heartbeat": {4, r.heartbeat},
			"agent-finish": {2, r.agentFinish}, "complete": {3, r.complete}, "release": {1, r.release}, "drain-release": {1, r.drainRelease},
			"drain": {1, r.drain}, "evict": {1, r.evict}, "deregister": {1, r.deregister}, "cancel": {1, r.cancel},
			"advance": {2, r.advance}, "tick": {3, r.tick}, "reaper": {1, r.reaper}, "restart": {1, r.restart},
			"disrupt": {0, r.disrupted}, "late-success": {2, r.lateSuccess}, "dispatch-limit": {1, r.dispatchLimit}, "cancel-running": {1, r.cancelRunning},
			"release-expired": {6, r.releaseExpired}, "drain-lost": {2, r.drainLost},
			"drain-vanish": {2, r.drainVanish},
		} {
			if n, ok := weights[name]; ok {
				w.n = n
			}
			for i := range w.n {
				actions[fmt.Sprintf("%s-%d", name, i)] = w.f
			}
		}
		// Two rounds of rapid's average 30 steps: long enough for jobs to run out of
		// attempts and for nodes to leave and come back.
		rt.Repeat(actions)
		rt.Repeat(actions)
		r.repair()
	})
}

// repair: faults stop, the clock jumps an hour (every lease, deadline and session runs
// out) and the reaper runs twice; then the stable projection must agree and nothing may
// be left half done.
func (r *mrun) repair() {
	r.rt.Helper()
	r.e.fault.Reset()
	r.begin("repair: advance 1h")
	r.e.clock.Advance(time.Hour)
	r.m.now = r.m.now.Add(time.Hour)
	r.done(true)
	for i := range 2 {
		r.begin(fmt.Sprintf("repair: reaper %d", i))
		if err := r.e.svc.ReaperTick(r.ctx); err != nil {
			r.fatalf("ReaperTick: %v", err)
		}
		r.m.reaper()
		r.done(false)
	}
	cur := r.prev
	for id, j := range cur.jobs {
		if j.State != domain.JobPending && !j.State.Terminal() {
			r.fatalf("after repair job %s is %s", id, j.State)
		}
		if _, has := cur.results[id]; has != j.State.Terminal() {
			r.fatalf("after repair job %s is %s, result.json exists %v (I4)", id, j.State, has)
		}
	}
	for id, a := range cur.atts {
		if a.Live() {
			r.fatalf("after repair attempt %s is %s", id, a.State)
		}
	}
	uns, err := r.e.pg.UnsettledLost(r.ctx, 100)
	if err != nil || len(uns) > 0 {
		r.fatalf("after repair %d LOST attempts are unsettled (%v): the reaper rereads them every tick", len(uns), err)
	}
	for id, n := range cur.nodes {
		if n.State == control.NodeActive || n.State == control.NodeDraining {
			r.fatalf("after an hour with no heartbeat node %s is %s", id, n.State)
		}
	}
	for id, want := range r.specs {
		b, _, err := r.e.raw.Get(r.ctx, domain.SpecKey(id).String(), 1<<20)
		if err != nil || !bytes.Equal(b, want) {
			r.fatalf("spec.json of %s is %q (%v); the submit returned %q (I11)", id, b, err, want)
		}
	}
}
