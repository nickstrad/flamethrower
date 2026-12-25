package domain

// AttemptState is an attempt's lifecycle state (PLAN.md section 2.2).
type AttemptState string

const (
	AttemptLeased    AttemptState = "LEASED"
	AttemptRunning   AttemptState = "RUNNING"
	AttemptSucceeded AttemptState = "SUCCEEDED"
	AttemptFailed    AttemptState = "FAILED"
	AttemptTimedOut  AttemptState = "TIMED_OUT"
	AttemptLost      AttemptState = "LOST"
	AttemptAbandoned AttemptState = "ABANDONED"
	AttemptCancelled AttemptState = "CANCELLED"
)

// Reasons an attempt ends, as recorded in outcome.json.
const (
	ReasonOK               = "ok"
	ReasonRunTimeout       = "run_timeout"
	ReasonStageTimeout     = "stage_timeout"     // the stage budget ran out (D32: and nothing else)
	ReasonCollectTimeout   = "collect_timeout"   // the collect budget ran out (D32: and nothing else)
	ReasonStageFailed      = "stage_failed"      // a stage step failed before its budget ended (D32)
	ReasonCollectFailed    = "collect_failed"    // a collect step failed before its budget ended (D32)
	ReasonArtifactConflict = "artifact_conflict" // the attempt's own key holds a different object (D32)
	ReasonBlobCorrupt      = "blob_corrupt"
	ReasonGuestCrashed     = "guest_crashed"
	ReasonOutputInvalid    = "output_invalid"
	ReasonOutputTooLarge   = "output_too_large"
	ReasonExitNonzero      = "exit_nonzero"
	ReasonRunnerFailed     = "runner_failed"
	ReasonStopped          = "stopped"
	ReasonSelfFenced       = "self_fenced"
)

// HostEvent is what the agent did to (or saw of) the attempt before reading the output
// drive. The zero value means the VM exited on its own.
type HostEvent int

const (
	HostVMExited        HostEvent = iota // the VM exited by itself
	HostKilledStop                       // killed for a stop request
	HostKilledSelfFence                  // killed on self-fence
	HostKilledDeadline                   // killed at the run deadline
	HostStageTimeout                     // stage budget ran out (VM may never have started)
	HostCollectTimeout                   // collect budget ran out
	HostBlobCorrupt                      // a fetched blob failed its digest
	HostStageFailed                      // a stage step failed before the stage budget ended (D32)
	HostCollectFailed                    // a collect step failed before the collect budget ended (D32)
)

// DriveStatus is what verifying the output drive found.
type DriveStatus int

const (
	DriveNotCommitted DriveStatus = iota // block 0 all zero
	DriveInvalid                         // block 0 or payload failed a check
	DriveOverflow                        // valid record with the overflow flag
	DriveValid                           // valid record and payload
)

// Classification is the agent's verdict on one attempt. Stopped means no outcome is
// written: the attempt is reported in the heartbeat's stopped list.
type Classification struct {
	Stopped bool
	State   AttemptState
	Reason  string
}

// Classify applies the table in PLAN.md section 4.1, in its order of precedence. It is
// total: every combination of inputs maps to exactly one row. exitCode is only read for
// DriveValid.
func Classify(ev HostEvent, drive DriveStatus, exitCode int) Classification {
	switch ev {
	case HostKilledStop:
		return Classification{Stopped: true, Reason: ReasonStopped}
	case HostKilledSelfFence:
		return Classification{Stopped: true, Reason: ReasonSelfFenced}
	case HostKilledDeadline:
		return Classification{State: AttemptTimedOut, Reason: ReasonRunTimeout}
	case HostStageTimeout:
		return Classification{State: AttemptFailed, Reason: ReasonStageTimeout}
	case HostCollectTimeout:
		return Classification{State: AttemptFailed, Reason: ReasonCollectTimeout}
	case HostBlobCorrupt:
		return Classification{State: AttemptFailed, Reason: ReasonBlobCorrupt}
	case HostStageFailed:
		return Classification{State: AttemptFailed, Reason: ReasonStageFailed}
	case HostCollectFailed:
		return Classification{State: AttemptFailed, Reason: ReasonCollectFailed}
	}
	switch drive {
	case DriveNotCommitted:
		return Classification{State: AttemptFailed, Reason: ReasonGuestCrashed}
	case DriveInvalid:
		return Classification{State: AttemptFailed, Reason: ReasonOutputInvalid}
	case DriveOverflow:
		return Classification{State: AttemptFailed, Reason: ReasonOutputTooLarge}
	}
	if exitCode != 0 {
		return Classification{State: AttemptFailed, Reason: ReasonExitNonzero}
	}
	return Classification{State: AttemptSucceeded, Reason: ReasonOK}
}
