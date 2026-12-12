package daemon

import (
	"time"

	"github.com/continuum-dev/continuum/internal/core"
)

// JobPhase is the single, unambiguous lifecycle phase of a Job, replacing
// ad-hoc combinations of State + WaitingOpen + StaleCopyPID + TurnFailed.
type JobPhase string

const (
	PhaseNone             JobPhase = ""
	PhaseScheduled        JobPhase = "scheduled"
	PhaseWaitingOpen      JobPhase = "waiting_open"
	PhaseWaitingStaleCopy JobPhase = "waiting_stale_copy"
	PhaseWaitingAgent     JobPhase = "waiting_agent"
	PhaseDelivered        JobPhase = "delivered"
	PhaseTurnFailed       JobPhase = "turn_failed"
	PhaseNeedsUser        JobPhase = "needs_user"
	PhaseIgnored          JobPhase = "ignored"
	PhaseSkipped          JobPhase = "skipped"
	PhaseFailed           JobPhase = "failed"
	PhaseCancelled        JobPhase = "cancelled"
)

// JobPhaseOf derives the canonical phase of j.
func JobPhaseOf(j *core.Job) JobPhase {
	if j == nil {
		return PhaseNone
	}
	switch j.State {
	case core.StatePending:
		if j.StaleCopyPID > 0 {
			return PhaseWaitingStaleCopy
		}
		if j.WaitingAgent {
			return PhaseWaitingAgent
		}
		if j.WaitingOpen {
			return PhaseWaitingOpen
		}
		return PhaseScheduled
	case core.StateDelivered:
		if j.TurnFailed != "" {
			return PhaseTurnFailed
		}
		return PhaseDelivered
	case core.StateNeedsUser:
		return PhaseNeedsUser
	case core.StateIgnored:
		return PhaseIgnored
	case core.StateSkipped:
		return PhaseSkipped
	case core.StateFailed:
		return PhaseFailed
	case core.StateCancelled:
		return PhaseCancelled
	default:
		return PhaseNone
	}
}

// Explicit job state transition helpers keep mutually-interacting flags
// (WaitingOpen, StaleCopyPID, WaitingSince, TurnFailed, ResumeSettled)
// consistent whenever a job changes state.

func clearJobWait(j *core.Job) {
	j.WaitingOpen = false
	j.WaitingAgent = false
	j.StaleCopyPID = 0
	j.WaitingSince = time.Time{}
}

func markJobPending(j *core.Job, dueAt, now time.Time) {
	clearJobWait(j)
	j.RetryResetUnconfirmed = false
	j.BackgroundOK = false
	j.State = core.StatePending
	j.Result = ""
	j.DueAt = dueAt
	j.UpdatedAt = now
}

// markJobResumeNow: the user asked for this resume, so it also goes ahead
// while the agent is not open anywhere (BackgroundOK).
func markJobResumeNow(j *core.Job, now time.Time) {
	markJobPending(j, now, now)
	j.BackgroundOK = true
	j.TurnFailed = ""
	j.TurnFailedAt = time.Time{}
	j.ResumeSettled = false
}

func markJobRequeued(j *core.Job, now time.Time) {
	clearJobWait(j)
	j.BackgroundOK = false
	j.State = core.StatePending
	j.Result = ""
	j.DueAt = now
	j.UpdatedAt = now
	j.DeliveredVia = ""
	j.DeliveredAt = time.Time{}
	j.TurnFailed = ""
	j.TurnFailedAt = time.Time{}
	j.ResumeSettled = false
}

// markJobWaitingOpen puts j into PhaseWaitingOpen and reports whether this
// began a new wait period.
func markJobWaitingOpen(j *core.Job, reason string, now time.Time) bool {
	first := !j.WaitingOpen || j.WaitingAgent
	if first {
		// Going from waiting for the agent to waiting for the session is
		// one wait: the day it may last started with the first.
		if !j.WaitingOpen || j.WaitingSince.IsZero() {
			j.WaitingSince = now
		}
		j.WaitingOpen = true
	}
	j.WaitingAgent = false
	j.StaleCopyPID = 0
	j.Result = reason
	j.UpdatedAt = now
	return first
}

// markJobWaitingStaleCopy puts j into PhaseWaitingStaleCopy and reports
// whether this began a new stale-copy wait period.
func markJobWaitingStaleCopy(j *core.Job, pid int, reason string, now time.Time) bool {
	first := j.StaleCopyPID == 0
	if first {
		j.WaitingOpen = true
		j.WaitingSince = now
	}
	j.WaitingAgent = false
	j.StaleCopyPID = pid
	j.Result = reason
	j.UpdatedAt = now
	return first
}

// markJobWaitingAgent puts j into PhaseWaitingAgent (the agent is not open
// anywhere and background resumes are off) and reports whether this began a
// new wait period.
func markJobWaitingAgent(j *core.Job, reason string, now time.Time) bool {
	first := !j.WaitingAgent
	if first {
		if !j.WaitingOpen || j.WaitingSince.IsZero() {
			j.WaitingSince = now // else the wait it was already in goes on
		}
		j.WaitingOpen = true
		j.WaitingAgent = true
	}
	j.StaleCopyPID = 0
	j.Result = reason
	j.UpdatedAt = now
	return first
}

func markJobSkipped(j *core.Job, reason string, now time.Time) {
	clearJobWait(j)
	j.State = core.StateSkipped
	j.Result = reason
	j.UpdatedAt = now
}

func markJobFailed(j *core.Job, reason string, now time.Time) {
	clearJobWait(j)
	j.State = core.StateFailed
	j.Result = reason
	j.UpdatedAt = now
}

func markJobNeedsUser(j *core.Job, reason string, manualOnly bool, now time.Time) {
	clearJobWait(j)
	j.State = core.StateNeedsUser
	j.Result = reason
	if manualOnly {
		j.ManualResumeOnly = true
	}
	j.UpdatedAt = now
}

func markJobIgnored(j *core.Job, reason string, now time.Time) {
	clearJobWait(j)
	j.State = core.StateIgnored
	j.Result = reason
	j.UpdatedAt = now
}

func markJobCancelled(j *core.Job, reason string, now time.Time) {
	clearJobWait(j)
	j.HoldScreenAfterCancel = j.State == core.StateNeedsUser && (j.ManualResumeOnly || j.Kind == core.KindNeverResume)
	j.State = core.StateCancelled
	j.Result = reason
	j.UpdatedAt = now
}

func markJobDelivered(j *core.Job, via, detail string, now time.Time) {
	clearJobWait(j)
	j.State = core.StateDelivered
	j.BackgroundOK = false
	j.TurnFailed = ""
	j.TurnFailedAt = time.Time{}
	j.ResumeSettled = false
	j.DeliveredAt = now
	j.DeliveredVia = via
	j.Result = detail
	j.UpdatedAt = now
}

func markJobTurnFailed(j *core.Job, errText string, at, now time.Time) {
	j.TurnFailed = errText
	j.TurnFailedAt = at
	j.ResumeSettled = true
	j.UpdatedAt = now
}

func markJobSettled(j *core.Job) {
	j.ResumeSettled = true
}

func clearJobTurnFailed(j *core.Job) {
	j.TurnFailed = ""
	j.TurnFailedAt = time.Time{}
}
