// Story: every way an attempt can end maps to exactly one row of the classification table.
//
// What these tests prove: Classify is total and follows the precedence of PLAN.md section
// 4.1: host kill causes beat anything on the drive (a run-deadline kill is TIMED_OUT even
// with a valid commit record), then drive faults in table order, then the exit code.
// How they probe: rapid draws every combination of host event, drive status and exit
// code and checks the result against an independent row-by-row restatement of the table
// (each row a predicate; the first matching row wins, and exactly one row is chosen).
// What they do not prove: that the agent detects each host event correctly (the runner
// contract suite and demo-s1 do that).
package domain

import (
	"testing"

	"pgregory.net/rapid"
)

type row struct {
	n     int
	match func(HostEvent, DriveStatus, int) bool
	want  Classification
}

var table = []row{
	{1, func(e HostEvent, _ DriveStatus, _ int) bool { return e == HostKilledStop }, Classification{Stopped: true, Reason: ReasonStopped}},
	{1, func(e HostEvent, _ DriveStatus, _ int) bool { return e == HostKilledSelfFence }, Classification{Stopped: true, Reason: ReasonSelfFenced}},
	{2, func(e HostEvent, _ DriveStatus, _ int) bool { return e == HostKilledDeadline }, Classification{State: AttemptTimedOut, Reason: ReasonRunTimeout}},
	{3, func(e HostEvent, _ DriveStatus, _ int) bool { return e == HostStageTimeout }, Classification{State: AttemptFailed, Reason: ReasonStageTimeout}},
	{3, func(e HostEvent, _ DriveStatus, _ int) bool { return e == HostCollectTimeout }, Classification{State: AttemptFailed, Reason: ReasonCollectTimeout}},
	{3, func(e HostEvent, _ DriveStatus, _ int) bool { return e == HostBlobCorrupt }, Classification{State: AttemptFailed, Reason: ReasonBlobCorrupt}},
	{3, func(e HostEvent, _ DriveStatus, _ int) bool { return e == HostStageFailed }, Classification{State: AttemptFailed, Reason: ReasonStageFailed}},
	{3, func(e HostEvent, _ DriveStatus, _ int) bool { return e == HostCollectFailed }, Classification{State: AttemptFailed, Reason: ReasonCollectFailed}},
	{4, func(e HostEvent, d DriveStatus, _ int) bool { return e == HostVMExited && d == DriveNotCommitted }, Classification{State: AttemptFailed, Reason: ReasonGuestCrashed}},
	{5, func(e HostEvent, d DriveStatus, _ int) bool { return e == HostVMExited && d == DriveInvalid }, Classification{State: AttemptFailed, Reason: ReasonOutputInvalid}},
	{6, func(e HostEvent, d DriveStatus, _ int) bool { return e == HostVMExited && d == DriveOverflow }, Classification{State: AttemptFailed, Reason: ReasonOutputTooLarge}},
	{7, func(e HostEvent, d DriveStatus, c int) bool { return e == HostVMExited && d == DriveValid && c != 0 }, Classification{State: AttemptFailed, Reason: ReasonExitNonzero}},
	{8, func(e HostEvent, d DriveStatus, c int) bool { return e == HostVMExited && d == DriveValid && c == 0 }, Classification{State: AttemptSucceeded, Reason: ReasonOK}},
}

// Pins: classification is total and ordered (PLAN.md slice 1 properties).
func TestClassifyPropertyTotalAndOrdered(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ev := HostEvent(rapid.IntRange(int(HostVMExited), int(HostCollectFailed)).Draw(t, "event"))
		d := DriveStatus(rapid.IntRange(int(DriveNotCommitted), int(DriveValid)).Draw(t, "drive"))
		code := rapid.OneOf(rapid.Just(0), rapid.IntRange(-255, 255)).Draw(t, "code")
		matches := 0
		var want Classification
		for _, r := range table {
			if r.match(ev, d, code) {
				if matches == 0 {
					want = r.want
				}
				matches++
			}
		}
		if matches != 1 {
			t.Fatalf("event %d drive %d code %d matches %d rows", ev, d, code, matches)
		}
		if got := Classify(ev, d, code); got != want {
			t.Fatalf("Classify(%d,%d,%d) = %+v, want %+v", ev, d, code, got, want)
		}
	})
}

// D32: a stage or collect step that fails before its budget is not a timeout.
func TestClassifyFailedIsNotTimeout(t *testing.T) {
	if got := Classify(HostStageFailed, DriveNotCommitted, 0); got.Reason != ReasonStageFailed || got.State != AttemptFailed {
		t.Fatalf("stage failed: got %+v", got)
	}
	if got := Classify(HostCollectFailed, DriveValid, 0); got.Reason != ReasonCollectFailed || got.State != AttemptFailed {
		t.Fatalf("collect failed: got %+v", got)
	}
}

func TestClassifyDeadlineBeatsValidRecord(t *testing.T) {
	if got := Classify(HostKilledDeadline, DriveValid, 0); got.State != AttemptTimedOut {
		t.Fatalf("got %+v", got)
	}
}
