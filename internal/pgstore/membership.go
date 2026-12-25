package pgstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/pgstore/db"
)

func fenced(reason string) error { return &control.FencedError{Reason: reason} }

func endReasonFence(r *string) string {
	if r != nil && *r == "superseded" {
		return control.FenceSuperseded
	}
	return control.FenceExpired
}

// checkSession locks the node of a session and requires the session to be its current
// one (PLAN.md section 2.4, fencing). The node lock is the first lock of every
// membership transaction.
func checkSession(ctx context.Context, q *db.Queries, sid domain.SessionID) (db.Node, error) {
	ses, err := q.GetSession(ctx, sid.String())
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Node{}, fenced(control.FenceUnknown)
	}
	if err != nil {
		return db.Node{}, err
	}
	n, err := q.GetNodeForUpdate(ctx, ses.NodeID)
	if err != nil {
		return db.Node{}, err
	}
	// Re-read the session under the node lock: it may have ended meanwhile.
	ses, err = q.GetSession(ctx, sid.String())
	if err != nil {
		return db.Node{}, err
	}
	if ses.EndedAt.Valid {
		return db.Node{}, fenced(endReasonFence(ses.EndReason))
	}
	if n.SessionID == nil || *n.SessionID != sid.String() {
		return db.Node{}, fenced(control.FenceSuperseded)
	}
	return n, nil
}

func (s *Store) CheckSession(ctx context.Context, sid domain.SessionID) (control.NodeRow, error) {
	var out control.NodeRow
	err := s.tx(ctx, func(q *db.Queries) error {
		n, err := checkSession(ctx, q, sid)
		out = nodeRow(n)
		return err
	})
	return out, err
}

// loseLive moves every live attempt of a session to LOST (or CANCELLED if a stop was
// requested) and returns those that need the loss path.
func loseLive(ctx context.Context, q *db.Queries, sid string, reason string, now time.Time) ([]control.AttemptRow, error) {
	live, err := q.SessionLiveAttempts(ctx, sid)
	if err != nil {
		return nil, err
	}
	var lost []control.AttemptRow
	for _, a := range live {
		r, err := q.LoseAttempt(ctx, db.LoseAttemptParams{AttemptID: a.AttemptID, Reason: &reason, EndedAt: ts(now)})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := event(ctx, q, r.JobID, r.AttemptID, r.NodeID, now, "flamed", a.State, r.State, reason); err != nil {
			return nil, err
		}
		if r.State == string(domain.AttemptLost) {
			lost = append(lost, attemptRow(r))
		}
	}
	return lost, nil
}

// errNodeRace: two first registrations of one node raced to insert its row. It wraps
// ErrConflict so wrap passes it through and Register can tell it apart.
var errNodeRace = fmt.Errorf("%w: node row inserted concurrently", domain.ErrConflict)

func (s *Store) Register(ctx context.Context, req control.RegisterReq, now time.Time) (control.NodeRow, []control.AttemptRow, error) {
	node, lost, err := s.register(ctx, req, now)
	if errors.Is(err, errNodeRace) {
		// The loser runs again and finds (and locks) the winner's row: a duplicated first
		// register gets the same answer, a different session node_busy (I8).
		node, lost, err = s.register(ctx, req, now)
	}
	return node, lost, err
}

func (s *Store) register(ctx context.Context, req control.RegisterReq, now time.Time) (control.NodeRow, []control.AttemptRow, error) {
	var node control.NodeRow
	var lost []control.AttemptRow
	err := s.tx(ctx, func(q *db.Queries) error {
		lost = nil
		nid, sid := req.NodeID.String(), req.SessionID.String()
		n, err := q.GetNodeForUpdate(ctx, nid)
		if errors.Is(err, pgx.ErrNoRows) {
			if err := q.InsertNode(ctx, db.InsertNodeParams{
				NodeID: nid, Name: req.Name, Arch: req.Arch, Capabilities: req.Capabilities, FcVersion: req.FCVersion,
				CapVcpus: int32(req.Capacity.VCPUs), CapMemMib: int32(req.Capacity.MemMiB), CapDiskMib: int32(req.Capacity.DiskMiB),
				SessionID: &sid, LastHeartbeatAt: ts(now),
			}); err != nil {
				var pe *pgconn.PgError
				if errors.As(err, &pe) && pe.Code == "23505" {
					return errNodeRace
				}
				return err
			}
			if err := q.InsertSession(ctx, db.InsertSessionParams{SessionID: sid, NodeID: nid, StartedAt: ts(now), RegisterHash: req.Hash}); err != nil {
				return err
			}
			n, err = q.GetNode(ctx, nid)
			node = nodeRow(n)
			return err
		}
		if err != nil {
			return err
		}
		// A repeat of this session's own register returns the same answer.
		if ses, err := q.GetSession(ctx, sid); err == nil {
			if ses.NodeID != nid {
				return fmt.Errorf("%w: session belongs to another node", domain.ErrConflict)
			}
			if ses.EndedAt.Valid {
				return fenced(endReasonFence(ses.EndReason))
			}
			if ses.RegisterHash != req.Hash {
				return fmt.Errorf("%w: session_id reused with a different register request", domain.ErrConflict)
			}
			node = nodeRow(n)
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if n.SessionID != nil {
			if req.Supersedes == nil || req.Supersedes.String() != *n.SessionID {
				return fenced(control.FenceNodeBusy)
			}
			reason := "superseded"
			if err := q.EndSession(ctx, db.EndSessionParams{SessionID: *n.SessionID, EndedAt: ts(now), EndReason: &reason}); err != nil {
				return err
			}
			if lost, err = loseLive(ctx, q, *n.SessionID, "superseded", now); err != nil {
				return err
			}
		}
		if err := q.InsertSession(ctx, db.InsertSessionParams{SessionID: sid, NodeID: nid, StartedAt: ts(now), RegisterHash: req.Hash}); err != nil {
			return err
		}
		// D27: a drain asked of this node while it was LOST, or kept for it when it
		// vanished while DRAINING, is spent here. The node starts DRAINING with a fresh
		// deadline, so it is granted nothing, and its agent drains and deregisters.
		up := db.UpdateNodeSessionParams{
			NodeID: nid, Name: req.Name, Arch: req.Arch, Capabilities: req.Capabilities, FcVersion: req.FCVersion,
			CapVcpus: int32(req.Capacity.VCPUs), CapMemMib: int32(req.Capacity.MemMiB), CapDiskMib: int32(req.Capacity.DiskMiB),
			SessionID: &sid, LastHeartbeatAt: ts(now), State: string(control.NodeActive),
		}
		// A node whose DRAINING session is superseded here (its agent restarted in the
		// middle of the drain, before the reaper saw it gone) is still being drained.
		if n.DrainRequested || n.State == string(control.NodeDraining) {
			up.State, up.DrainDeadline = string(control.NodeDraining), ts(req.DrainDeadline)
		}
		if err := q.UpdateNodeSession(ctx, up); err != nil {
			return err
		}
		n, err = q.GetNode(ctx, nid)
		node = nodeRow(n)
		return err
	})
	return node, lost, err
}

func (s *Store) Heartbeat(ctx context.Context, req control.HeartbeatReq, lim control.Limits, now time.Time) (control.HeartbeatResult, error) {
	var res control.HeartbeatResult
	err := s.tx(ctx, func(q *db.Queries) error {
		res = control.HeartbeatResult{}
		n, err := checkSession(ctx, q, req.SessionID)
		if err != nil {
			return err
		}
		sid := req.SessionID.String()
		acc, err := q.AcceptBeat(ctx, db.AcceptBeatParams{NodeID: n.NodeID, SessionID: &sid, LastSeq: req.Seq, LastHeartbeatAt: ts(now)})
		if err != nil {
			return err
		}
		res.Accepted = acc == 1
		if res.Accepted {
			// D29: job, then attempt. The beat may write any attempt of this session it
			// names (and counts an execution on a started attempt's job), so it locks
			// those jobs first, in the queue's order, and only then touches attempts.
			named := make([]string, 0, len(req.Started)+len(req.Holding)+len(req.Stopped))
			for _, a := range req.Started {
				named = append(named, a.String())
			}
			for _, a := range req.Holding {
				named = append(named, a.String())
			}
			for _, st := range req.Stopped {
				named = append(named, st.AttemptID.String())
			}
			if len(named) > 0 {
				if _, err := q.LockJobsOfAttempts(ctx, db.LockJobsOfAttemptsParams{Ids: named, SessionID: sid}); err != nil {
					return err
				}
			}
			for _, a := range req.Started {
				k, err := q.MarkStarted(ctx, db.MarkStartedParams{AttemptID: a.String(), SessionID: sid})
				if err != nil {
					return err
				}
				if k == 1 {
					if err := q.CountExecution(ctx, mustJobOf(ctx, q, a)); err != nil {
						return err
					}
					if err := event(ctx, q, mustJobOf(ctx, q, a), a.String(), n.NodeID, now, "agent", "LEASED", "RUNNING", "vm_started"); err != nil {
						return err
					}
				}
			}
			for _, a := range req.Holding {
				if _, err := q.RenewLease(ctx, db.RenewLeaseParams{AttemptID: a.String(), SessionID: sid,
					NewExpiry: ts(now.Add(lim.Lease)), Now: ts(now)}); err != nil {
					return err
				}
			}
			for _, st := range req.Stopped {
				// Read without a lock: another session's attempt is not this beat's to lock
				// (its job is not locked above). LoseAttempt below is the guarded write.
				a, err := q.GetAttempt(ctx, st.AttemptID.String())
				if errors.Is(err, pgx.ErrNoRows) || (err == nil && a.SessionID != sid) {
					continue
				}
				if err != nil {
					return err
				}
				reason := "stopped:" + st.Reason
				r, err := q.LoseAttempt(ctx, db.LoseAttemptParams{AttemptID: a.AttemptID, Reason: &reason, EndedAt: ts(now)})
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				if err != nil {
					return err
				}
				if err := event(ctx, q, r.JobID, r.AttemptID, r.NodeID, now, "agent", a.State, r.State, reason); err != nil {
					return err
				}
				if r.State == string(domain.AttemptLost) {
					res.Lost = append(res.Lost, attemptRow(r))
				}
			}
		}
		// The reply: every named attempt that is not live, unexpired and this session's,
		// or that has a stop request, must stop.
		ids := make([]string, 0, len(req.Holding))
		for _, a := range req.Holding {
			ids = append(ids, a.String())
		}
		rows, err := q.SessionAttemptsByIDs(ctx, ids)
		if err != nil {
			return err
		}
		known := map[string]db.Attempt{}
		for _, r := range rows {
			known[r.AttemptID] = r
		}
		for _, a := range req.Holding {
			r, ok := known[a.String()]
			live := ok && (r.State == "LEASED" || r.State == "RUNNING")
			if !ok || r.SessionID != sid || !live || r.StopRequested || !r.LeaseExpiresAt.Time.After(now) {
				res.Stop = append(res.Stop, a)
			}
		}
		return nil
	})
	return res, err
}

func mustJobOf(ctx context.Context, q *db.Queries, a domain.AttemptID) string {
	r, err := q.GetAttempt(ctx, a.String())
	if err != nil {
		return ""
	}
	return r.JobID
}

// Claim grants pending jobs to a node (PLAN.md section 2.4, Claim).
func (s *Store) Claim(ctx context.Context, sid domain.SessionID, cid domain.ClaimID, free control.Capacity, lim control.Limits, max int, now time.Time) ([]control.Grant, error) {
	var grants []control.Grant
	err := s.tx(ctx, func(q *db.Queries) error {
		grants = nil
		n, err := checkSession(ctx, q, sid)
		if err != nil {
			return err
		}
		if c, err := q.GetClaim(ctx, cid.String()); err == nil {
			if c.SessionID != sid.String() {
				return fmt.Errorf("%w: claim_id belongs to another session", domain.ErrConflict)
			}
			as, err := q.ClaimAttempts(ctx, cid.String())
			if err != nil {
				return err
			}
			for _, a := range as {
				j, err := q.GetJob(ctx, a.JobID)
				if err != nil {
					return err
				}
				grants = append(grants, control.Grant{Attempt: attemptRow(a), Spec: j.Spec})
			}
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := q.InsertClaim(ctx, db.InsertClaimParams{ClaimID: cid.String(), SessionID: sid.String(), ClaimedAt: ts(now)}); err != nil {
			return err
		}
		if n.State != string(control.NodeActive) {
			return nil
		}
		capy := control.Capacity{VCPUs: int(n.CapVcpus), MemMiB: int(n.CapMemMib), DiskMiB: int(n.CapDiskMib)}
		resv, err := q.NodeReservations(ctx, n.NodeID)
		if err != nil {
			return err
		}
		avail := capy.Sub(control.Capacity{VCPUs: int(resv.Vcpus), MemMiB: int(resv.MemMib), DiskMiB: int(resv.DiskMib)}).Min(free)
		cands, err := q.PendingCandidates(ctx, db.PendingCandidatesParams{
			Arch: n.Arch, Caps: n.Capabilities, CapVcpus: n.CapVcpus, CapMem: n.CapMemMib, CapDisk: n.CapDiskMib,
			Lim: int32(max + 16),
		})
		if err != nil {
			return err
		}
		for _, j := range cands {
			if len(grants) >= max {
				break
			}
			need := control.Capacity{VCPUs: int(j.Vcpus), MemMiB: int(j.MemMib), DiskMiB: int(j.DiskMib)}
			if !avail.Fits(need) {
				break // head-of-line: stop at the first job that does not fit (D23)
			}
			if j.Dispatched >= j.MaxDispatches {
				continue // the loss path decides it; never dispatch past the limit (I3)
			}
			k, err := q.DispatchJob(ctx, j.JobID)
			if err != nil {
				return err
			}
			if k == 0 {
				continue
			}
			aid := domain.NewAttemptID()
			deadline := now.Add(lim.StageBudget + time.Duration(j.TimeoutS)*time.Second + lim.CollectBudget)
			lease := now.Add(lim.Lease)
			if lease.After(deadline) {
				lease = deadline
			}
			if err := q.InsertAttempt(ctx, db.InsertAttemptParams{
				AttemptID: aid.String(), JobID: j.JobID, Ordinal: j.Dispatched + 1, NodeID: n.NodeID, SessionID: sid.String(),
				ClaimID: cid.String(), Vcpus: j.Vcpus, MemMib: j.MemMib, DiskMib: j.DiskMib, GrantedAt: ts(now),
				LeaseExpiresAt: ts(lease), DeadlineAt: ts(deadline),
			}); err != nil {
				return err
			}
			if err := event(ctx, q, j.JobID, aid.String(), n.NodeID, now, "flamed", "PENDING", "RUNNING", "granted"); err != nil {
				return err
			}
			a, err := q.GetAttempt(ctx, aid.String())
			if err != nil {
				return err
			}
			grants = append(grants, control.Grant{Attempt: attemptRow(a), Spec: j.Spec})
			avail = avail.Sub(need)
		}
		return nil
	})
	return grants, err
}

// Release hands an attempt back: ABANDONED, uncharged, if it is this session's, live and
// its lease has not expired. An attempt whose lease has expired is not released (D28):
// it becomes LOST here, exactly as the reaper's ExpireLeases would make it, and the
// caller runs the loss path. Anything else (already ended, another session's) is returned
// as it is, so a repeated Release changes nothing.
func (s *Store) Release(ctx context.Context, sid domain.SessionID, aid domain.AttemptID, now time.Time) (control.JobRow, control.AttemptRow, error) {
	var job control.JobRow
	var att control.AttemptRow
	err := s.tx(ctx, func(q *db.Queries) error {
		if _, err := checkSession(ctx, q, sid); err != nil {
			return err
		}
		a0, err := q.GetAttempt(ctx, aid.String())
		if err != nil {
			return err
		}
		j, err := q.GetJobForUpdate(ctx, a0.JobID)
		if err != nil {
			return err
		}
		a, err := q.AbandonAttempt(ctx, db.AbandonAttemptParams{AttemptID: aid.String(), SessionID: sid.String(), Now: ts(now)})
		if errors.Is(err, pgx.ErrNoRows) {
			a, err = q.ExpireReleasedAttempt(ctx, db.ExpireReleasedAttemptParams{AttemptID: aid.String(), SessionID: sid.String(), Now: ts(now)})
			if err == nil {
				err = event(ctx, q, a.JobID, a.AttemptID, a.NodeID, now, "flamed", a0.State, string(domain.AttemptLost), "lease_expired_at_release")
			} else if errors.Is(err, pgx.ErrNoRows) {
				a, err = q.GetAttempt(ctx, aid.String())
			}
			att, job = attemptRow(a), jobRow(j)
			return err
		}
		if err != nil {
			return err
		}
		if err := event(ctx, q, a.JobID, a.AttemptID, a.NodeID, now, "agent", a0.State, "ABANDONED", "released"); err != nil {
			return err
		}
		// At the dispatch limit the job stays RUNNING for the follow-up Decide; if
		// flamed dies first, OrphanRunning finds it (RUNNING, nothing live, spent). Put
		// back to PENDING it would be skipped by Claim and swept by nothing (I5).
		if j.Dispatched < j.MaxDispatches {
			if err := backToPending(ctx, q, j, now, "released"); err != nil {
				return err
			}
		}
		j, err = q.GetJob(ctx, a0.JobID)
		att, job = attemptRow(a), jobRow(j)
		return err
	})
	return job, att, err
}

// backToPending returns a RUNNING job with no live attempt to PENDING.
func backToPending(ctx context.Context, q *db.Queries, j db.Job, now time.Time, why string) error {
	if j.State != string(domain.JobRunning) {
		return nil
	}
	live, err := q.LiveAttemptCount(ctx, j.JobID)
	if err != nil || live > 0 {
		return err
	}
	k, err := q.SetJobState(ctx, db.SetJobStateParams{JobID: j.JobID, ToState: "PENDING", FromState: "RUNNING"})
	if err != nil || k == 0 {
		return err
	}
	return event(ctx, q, j.JobID, "", "", now, "flamed", "RUNNING", "PENDING", why)
}

func (s *Store) Deregister(ctx context.Context, sid domain.SessionID, now time.Time) ([]control.AttemptRow, error) {
	var lost []control.AttemptRow
	err := s.tx(ctx, func(q *db.Queries) error {
		n, err := checkSession(ctx, q, sid)
		if err != nil {
			return err
		}
		reason := "deregistered"
		if err := q.EndSession(ctx, db.EndSessionParams{SessionID: sid.String(), EndedAt: ts(now), EndReason: &reason}); err != nil {
			return err
		}
		if lost, err = loseLive(ctx, q, sid.String(), reason, now); err != nil {
			return err
		}
		return q.SetNodeState(ctx, db.SetNodeStateParams{NodeID: n.NodeID, State: string(control.NodeLeft)})
	})
	return lost, err
}

// Drain acts by the state it finds (D27): an ACTIVE node becomes DRAINING with the
// deadline; a LOST node keeps the request (drain_requested) for its next Register; a
// DRAINING or LEFT node is left as it is. A drain, once DRAINING, outlives the session:
// ExpireSessions turns it into the mark and a takeover in register carries it over. It returns the state the node was found in and
// whether the drain now waits for the node to register again.
func (s *Store) Drain(ctx context.Context, nid domain.NodeID, deadline, now time.Time) (control.NodeState, bool, error) {
	var found control.NodeState
	var pending bool
	err := s.tx(ctx, func(q *db.Queries) error {
		n, err := q.GetNodeForUpdate(ctx, nid.String())
		if err != nil {
			return err
		}
		found, pending = control.NodeState(n.State), false
		switch found {
		case control.NodeActive:
			return q.SetNodeState(ctx, db.SetNodeStateParams{NodeID: n.NodeID, State: string(control.NodeDraining),
				SessionID: n.SessionID, DrainDeadline: ts(deadline)})
		case control.NodeLost:
			pending = true
			return q.RequestDrain(ctx, n.NodeID)
		}
		return nil
	})
	return found, pending, err
}

func (s *Store) Evict(ctx context.Context, nid domain.NodeID, now time.Time) ([]control.AttemptRow, error) {
	var lost []control.AttemptRow
	err := s.tx(ctx, func(q *db.Queries) error {
		n, err := q.GetNodeForUpdate(ctx, nid.String())
		if err != nil {
			return err
		}
		if n.SessionID != nil {
			reason := "evicted"
			if err := q.EndSession(ctx, db.EndSessionParams{SessionID: *n.SessionID, EndedAt: ts(now), EndReason: &reason}); err != nil {
				return err
			}
			if lost, err = loseLive(ctx, q, *n.SessionID, reason, now); err != nil {
				return err
			}
		}
		// LEFT also drops a drain remembered for a LOST node (D27): the node has left,
		// which is what the drain asked for. SetNodeState writes the mark false here.
		return q.SetNodeState(ctx, db.SetNodeStateParams{NodeID: n.NodeID, State: string(control.NodeLeft)})
	})
	return lost, err
}

// ---- expiry and the loss path ----

func (s *Store) ExpireLeases(ctx context.Context, now time.Time, limit int) ([]control.AttemptRow, error) {
	var out []control.AttemptRow
	err := s.tx(ctx, func(q *db.Queries) error {
		as, err := q.ExpireLeases(ctx, db.ExpireLeasesParams{Now: ts(now), Lim: int32(limit)})
		if err != nil {
			return err
		}
		out = attemptRows(as)
		for _, a := range as {
			if err := event(ctx, q, a.JobID, a.AttemptID, a.NodeID, now, "reaper", "LIVE", "LOST", "lease_expired"); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

func (s *Store) ExpireSessions(ctx context.Context, lim control.Limits, now time.Time) ([]control.AttemptRow, error) {
	var out []control.AttemptRow
	err := s.tx(ctx, func(q *db.Queries) error {
		out = nil
		ns, err := q.ExpiredNodes(ctx, ts(now.Add(-lim.SessionTTL)))
		if err != nil {
			return err
		}
		for _, n := range ns {
			reason := "expired"
			if err := q.EndSession(ctx, db.EndSessionParams{SessionID: *n.SessionID, EndedAt: ts(now), EndReason: &reason}); err != nil {
				return err
			}
			lost, err := loseLive(ctx, q, *n.SessionID, "session_expired", now)
			if err != nil {
				return err
			}
			out = append(out, lost...)
			// D27: a node that vanishes while DRAINING keeps its drain. LOST carries it as
			// the mark, exactly as if the drain had been asked of the LOST node, and the
			// node's next Register spends it.
			if err := q.SetNodeState(ctx, db.SetNodeStateParams{NodeID: n.NodeID, State: string(control.NodeLost),
				DrainRequested: n.State == string(control.NodeDraining)}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

func (s *Store) UnsettledLost(ctx context.Context, limit int) ([]control.AttemptRow, error) {
	as, err := db.New(s.pool).UnsettledLost(ctx, int32(limit))
	if err != nil {
		return nil, wrap(err)
	}
	return attemptRows(as), nil
}

// SettleFailure charges an attempt (D10) and either returns its job to PENDING or reports
// which budget is spent. state is LOST for the loss path (the attempt is already LOST) or
// FAILED / TIMED_OUT for a failure outcome reported through Complete. A failure reported
// for an attempt that is already LOST leaves it LOST (D30): the reported reason and exit
// code are kept as detail, and the attempt is charged once, as the loss it is. What the
// attempt was settled as is decided here, on the attempt row locked under its job, and
// returned (Settlement.EndedAs): the caller's earlier read of the attempt may be stale.
func (s *Store) SettleFailure(ctx context.Context, aid domain.AttemptID, state domain.AttemptState, reason string, exit *int32, commandStarted bool, now time.Time) (control.Settlement, error) {
	var out control.Settlement
	err := s.tx(ctx, func(q *db.Queries) error {
		out = control.Settlement{}
		a0, err := q.GetAttempt(ctx, aid.String())
		if err != nil {
			return err
		}
		j, err := q.GetJobForUpdate(ctx, a0.JobID)
		if err != nil {
			return err
		}
		a, err := q.GetAttemptForUpdate(ctx, aid.String())
		if err != nil {
			return err
		}
		out.Job = jobRow(j)
		if commandStarted && !a.CommandStarted {
			k, err := q.MarkCommandStarted(ctx, a.AttemptID)
			if err != nil {
				return err
			}
			if k == 1 {
				if err := q.CountExecution(ctx, a.JobID); err != nil {
					return err
				}
				j.Executions++
				out.Job.Executions++
			}
		}
		late := state != domain.AttemptLost && a.State == string(domain.AttemptLost)
		if late {
			// D30: detail only, whether or not the loss was charged already. The query
			// notes it once (late_failure_noted), so a repeated Complete adds nothing.
			if err := q.NoteLateFailure(ctx, db.NoteLateFailureParams{AttemptID: a.AttemptID, ExitCode: exit, Reported: reason}); err != nil {
				return err
			}
		}
		if a.Settled {
			return nil // already charged: a late failure changes nothing (D11)
		}
		endedAs := reason
		switch {
		case late:
			// The outcome was read and is a failure: that is the loss path's outcome
			// check, so the loss is charged now instead of at the next reaper tick.
			if err := q.SettleAttempt(ctx, a.AttemptID); err != nil {
				return err
			}
			reason, endedAs = "lost", "lost"
		case state == domain.AttemptLost:
			if a.State != string(domain.AttemptLost) {
				return fmt.Errorf("%w: attempt is %s, not LOST", domain.ErrConflict, a.State)
			}
			if err := q.SettleAttempt(ctx, a.AttemptID); err != nil {
				return err
			}
			endedAs = "lost"
		default:
			k, err := q.FinishAttempt(ctx, db.FinishAttemptParams{AttemptID: a.AttemptID, ToState: string(state),
				Reason: &reason, ExitCode: exit, EndedAt: ts(now)})
			if err != nil {
				return err
			}
			if k == 0 {
				return nil
			}
			if err := event(ctx, q, a.JobID, a.AttemptID, a.NodeID, now, "agent", a.State, string(state), reason); err != nil {
				return err
			}
		}
		out.EndedAs = endedAs
		if j.State == string(domain.JobFinalizing) || domain.JobState(j.State).Terminal() {
			return nil
		}
		if err := q.ChargeJob(ctx, j.JobID); err != nil {
			return err
		}
		j.Charged++
		switch {
		case j.Charged >= j.MaxAttempts:
			out.Spent = domain.ReasonAttemptsExhausted
		case j.Dispatched >= j.MaxDispatches:
			out.Spent = domain.ReasonDispatchLimit
		default:
			if err := backToPending(ctx, q, j, now, "attempt_"+reason); err != nil {
				return err
			}
		}
		j, err = q.GetJob(ctx, j.JobID)
		out.Job = jobRow(j)
		return err
	})
	if err != nil {
		return control.Settlement{}, err
	}
	return out, nil
}

func (s *Store) OrphanRunning(ctx context.Context, now time.Time, limit int) ([]domain.JobID, error) {
	ids, err := db.New(s.pool).OrphanRunning(ctx, int32(limit))
	if err != nil {
		return nil, wrap(err)
	}
	var out []domain.JobID
	for _, id := range ids {
		var spent bool
		err := s.tx(ctx, func(q *db.Queries) error {
			j, err := q.GetJobForUpdate(ctx, id)
			if err != nil {
				return err
			}
			if j.Charged >= j.MaxAttempts || j.Dispatched >= j.MaxDispatches {
				spent = true
				return nil
			}
			return backToPending(ctx, q, j, now, "no_live_attempt")
		})
		if err != nil {
			return out, err
		}
		if spent {
			out = append(out, mustJob(id))
		}
	}
	return out, nil
}

// ---- Decide ----

// DecideIntent is step 1 of Decide (PLAN.md section 2.3): under the job lock, return the
// existing decision if there is one; otherwise check the proposal is eligible right now
// and store the decision bytes built by build, set FINALIZING and request a stop of every
// other live attempt.
func (s *Store) DecideIntent(ctx context.Context, job domain.JobID, p control.DecideProposal, build func(control.JobRow, []control.AttemptRow) ([]byte, error), now time.Time) (control.JobRow, bool, string, error) {
	var row control.JobRow
	var eligible bool
	var why string
	err := s.tx(ctx, func(q *db.Queries) error {
		eligible, why = false, ""
		j, err := q.GetJobForUpdate(ctx, job.String())
		if err != nil {
			return err
		}
		row = jobRow(j)
		if j.Decision != nil {
			eligible = true // already decided: the caller publishes / returns what is stored
			return nil
		}
		if j.State == string(domain.JobAdmitting) {
			why = "job not admitted"
			return nil
		}
		keep := ""
		switch p.Kind {
		case "success":
			a, err := q.GetAttemptForUpdate(ctx, p.Attempt.String())
			if errors.Is(err, pgx.ErrNoRows) {
				why = "attempt unknown in this epoch"
				return nil
			}
			if err != nil {
				return err
			}
			st := domain.AttemptState(a.State)
			if a.JobID != j.JobID || (st != domain.AttemptLeased && st != domain.AttemptRunning && st != domain.AttemptLost) {
				why = "attempt is " + a.State
				return nil
			}
			o := p.Outcome
			if o == nil || !o.Success() || o.JobID.String() != a.JobID || o.AttemptID.String() != a.AttemptID ||
				o.NodeID.String() != a.NodeID || o.SessionID.String() != a.SessionID {
				why = "outcome does not prove success for this attempt"
				return nil
			}
			if _, err := q.WinAttempt(ctx, db.WinAttemptParams{AttemptID: a.AttemptID, EndedAt: ts(now)}); err != nil {
				return err
			}
			if o.CommandStarted && !a.CommandStarted {
				if err := q.CountExecution(ctx, j.JobID); err != nil {
					return err
				}
			}
			keep = a.AttemptID
		case "failure":
			if !(j.Charged >= j.MaxAttempts || j.Dispatched >= j.MaxDispatches) {
				why = "budget not spent"
				return nil
			}
		case "cancel":
		default:
			return fmt.Errorf("%w: proposal kind %q", domain.ErrValidation, p.Kind)
		}
		j, err = q.GetJob(ctx, j.JobID)
		if err != nil {
			return err
		}
		as, err := q.JobAttemptsForUpdate(ctx, j.JobID)
		if err != nil {
			return err
		}
		dec, err := build(jobRow(j), attemptRows(as))
		if err != nil {
			return err
		}
		k, err := q.StoreDecision(ctx, db.StoreDecisionParams{JobID: j.JobID, Decision: dec})
		if err != nil {
			return err
		}
		if k == 0 {
			why = "job state " + j.State
			return nil
		}
		if err := q.CancelLiveAttempts(ctx, db.CancelLiveAttemptsParams{JobID: j.JobID, Keep: keep}); err != nil {
			return err
		}
		if err := event(ctx, q, j.JobID, keep, "", now, "flamed", j.State, "FINALIZING", "decide_"+p.Kind); err != nil {
			return err
		}
		j, err = q.GetJob(ctx, j.JobID)
		row = jobRow(j)
		eligible = true
		return err
	})
	return row, eligible, why, err
}

func (s *Store) ReplaceDecision(ctx context.Context, job domain.JobID, decision []byte) error {
	return s.tx(ctx, func(q *db.Queries) error {
		_, err := q.ReplaceDecision(ctx, db.ReplaceDecisionParams{JobID: job.String(), Decision: decision})
		return err
	})
}

func (s *Store) ConfirmTerminal(ctx context.Context, job domain.JobID, res domain.Result, decision []byte, now time.Time) (control.JobRow, error) {
	var row control.JobRow
	err := s.tx(ctx, func(q *db.Queries) error {
		var winner *string
		if res.WinningAttempt != nil {
			w := res.WinningAttempt.String()
			winner = &w
		}
		reason := res.Reason
		k, err := q.ConfirmTerminal(ctx, db.ConfirmTerminalParams{JobID: job.String(), ToState: string(res.State),
			Decision: decision, Reason: &reason, Winner: winner, ExitCode: res.ExitCode, DecidedAt: ts(res.DecidedAt)})
		if err != nil {
			return err
		}
		if k == 1 {
			if err := q.CloseJobAttempts(ctx, job.String()); err != nil {
				return err
			}
			if err := event(ctx, q, job.String(), str(winner), "", now, "flamed", "FINALIZING", string(res.State), res.Reason); err != nil {
				return err
			}
		}
		j, err := q.GetJob(ctx, job.String())
		row = jobRow(j)
		return err
	})
	return row, err
}

func (s *Store) Finalizing(ctx context.Context, limit int) ([]control.JobRow, error) {
	js, err := db.New(s.pool).Finalizing(ctx, int32(limit))
	if err != nil {
		return nil, wrap(err)
	}
	out := make([]control.JobRow, 0, len(js))
	for _, j := range js {
		out = append(out, jobRow(j))
	}
	return out, nil
}

func (s *Store) MarkStopRequested(ctx context.Context, aid domain.AttemptID) error {
	return s.tx(ctx, func(q *db.Queries) error { return q.SetStopRequested(ctx, aid.String()) })
}
