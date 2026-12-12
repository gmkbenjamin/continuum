package daemon

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/live"
	"github.com/continuum-dev/continuum/internal/rules"
)

// deliverUnlessAgentClosed stands in for delivery through the agent's own
// command: held while the agent is not open and background resumes are off.
func deliverUnlessAgentClosed(h *harnessT, open *bool, calls *int) func(deliver.Options, *core.Job) (deliver.Result, error) {
	return func(o deliver.Options, j *core.Job) (deliver.Result, error) {
		*calls++
		if !*open && !o.Config.BackgroundResumesAllowed() && !j.BackgroundOK {
			return deliver.Result{}, fmt.Errorf("%w; %w (native: Claude Code is not open)", deliver.ErrNoRoute, deliver.ErrAgentNotRunning)
		}
		cp := *j
		h.delivered = append(h.delivered, &cp)
		return deliver.Result{Via: "test"}, nil
	}
}

// backgroundOn sets background_resumes=true in the settings file.
func backgroundOn(h *harnessT) {
	cfg, _ := os.ReadFile(h.d.Paths.Config)
	os.WriteFile(h.d.Paths.Config, []byte(strings.Replace(string(cfg), "{", `{"background_resumes": true, `, 1)), 0o600)
	h.d.reload()
}

func historyText(t *testing.T, h *harnessT) string {
	t.Helper()
	data, _ := os.ReadFile(h.d.Paths.History)
	return string(data)
}

// With background resumes off (the default), a closed session whose agent is
// not open anywhere is held, then continues once the agent is opened.
func TestResumeWaitsForTheAgentToBeOpen(t *testing.T) {
	h := setup(t)
	open, calls := false, 0
	h.d.AgentRunningFn = func(*rules.Harness) (string, bool, bool) { return "", open, true }
	h.d.DeliverFn = deliverUnlessAgentClosed(h, &open, &calls)
	h.live = &live.State{Checked: true}
	h.d.Handle(limitEvent(h, "s1", 30*time.Minute))

	if on, why := h.d.wantAwake(); on {
		t.Fatalf("kept the computer awake for a resume that would be held: %s", why)
	}
	h.advance(32 * time.Minute)
	j := h.d.Jobs["claude:s1"]
	if j.State != core.StatePending || !j.WaitingAgent || !j.WaitingOpen || len(h.delivered) != 0 {
		t.Fatalf("not held: state %s waiting_agent %v delivered %d result %q", j.State, j.WaitingAgent, len(h.delivered), j.Result)
	}
	if JobPhaseOf(j) != PhaseWaitingAgent {
		t.Fatalf("phase %s", JobPhaseOf(j))
	}
	if j.Attempts != 0 || !strings.Contains(j.Result, "background resumes are off") {
		t.Fatalf("attempts %d result %q", j.Attempts, j.Result)
	}
	if got := strings.Count(historyText(t, h), `"waiting_agent"`); got != 1 {
		t.Fatalf("waiting_agent recorded %d times, want 1", got)
	}
	if on, why := h.d.wantAwake(); on {
		t.Fatalf("kept the computer awake while held: %s", why)
	}

	// Still closed: only that is asked, the routes are not walked again.
	before := calls
	h.advance(5 * time.Minute)
	if calls != before || len(h.delivered) != 0 || !h.d.Jobs["claude:s1"].WaitingAgent {
		t.Fatalf("walked the routes again while the agent was closed (%d calls)", calls-before)
	}
	if got := strings.Count(historyText(t, h), `"waiting_agent"`); got != 1 {
		t.Fatalf("waiting_agent repeated: %d", got)
	}

	open = true
	h.advance(2 * time.Minute)
	j = h.d.Jobs["claude:s1"]
	if len(h.delivered) != 1 || j.State != core.StateDelivered || j.WaitingAgent || j.WaitingOpen {
		t.Fatalf("not resumed once the agent opened: state %s delivered %d", j.State, len(h.delivered))
	}
}

func TestHeldResumeNeedsYouAfterADay(t *testing.T) {
	h := setup(t)
	open, calls := false, 0
	h.d.AgentRunningFn = func(*rules.Harness) (string, bool, bool) { return "", open, true }
	h.d.DeliverFn = deliverUnlessAgentClosed(h, &open, &calls)
	h.live = &live.State{Checked: true}
	h.d.Handle(limitEvent(h, "s1", 30*time.Minute))
	h.advance(32 * time.Minute)
	h.advance(25 * time.Hour)
	j := h.d.Jobs["claude:s1"]
	if j.State != core.StateNeedsUser || j.WaitingAgent || j.ManualResumeOnly || !strings.Contains(j.Result, "24 hours") {
		t.Fatalf("state %s waiting_agent %v manual %v result %q", j.State, j.WaitingAgent, j.ManualResumeOnly, j.Result)
	}
}

// resume-now is the user asking: it goes ahead with the agent closed.
func TestResumeNowContinuesInTheBackground(t *testing.T) {
	h := setup(t)
	open, calls := false, 0
	h.d.AgentRunningFn = func(*rules.Harness) (string, bool, bool) { return "", open, true }
	h.d.DeliverFn = deliverUnlessAgentClosed(h, &open, &calls)
	h.live = &live.State{Checked: true}
	h.d.Handle(limitEvent(h, "s1", 30*time.Minute))
	h.advance(32 * time.Minute)
	if !h.d.Jobs["claude:s1"].WaitingAgent {
		t.Fatal("not held")
	}
	h.d.Handle(core.Event{Kind: "control", Message: "resume-now s1"})
	h.advance(time.Second)
	j := h.d.Jobs["claude:s1"]
	if len(h.delivered) != 1 || j.State != core.StateDelivered {
		t.Fatalf("resume-now did not continue it: state %s delivered %d result %q", j.State, len(h.delivered), j.Result)
	}
	if j.BackgroundOK {
		t.Fatal("the next limit of this session must be held again")
	}
}

// background_resumes=true is the old behaviour: nothing is held.
func TestBackgroundResumesOnNeverHolds(t *testing.T) {
	h := setup(t)
	backgroundOn(h)
	open, calls := false, 0
	h.d.AgentRunningFn = func(*rules.Harness) (string, bool, bool) { return "", open, true }
	h.d.DeliverFn = deliverUnlessAgentClosed(h, &open, &calls)
	h.live = &live.State{Checked: true}
	h.d.Handle(limitEvent(h, "s1", 30*time.Minute))
	if on, _ := h.d.wantAwake(); !on {
		t.Fatal("a background resume is due: the computer should be kept awake")
	}
	h.advance(32 * time.Minute)
	if j := h.d.Jobs["claude:s1"]; len(h.delivered) != 1 || j.State != core.StateDelivered {
		t.Fatalf("state %s delivered %d", j.State, len(h.delivered))
	}
}

// Turning background resumes on releases a resume that was being held.
func TestTurningBackgroundOnReleasesAHeldResume(t *testing.T) {
	h := setup(t)
	open, calls := false, 0
	h.d.AgentRunningFn = func(*rules.Harness) (string, bool, bool) { return "", open, true }
	h.d.DeliverFn = deliverUnlessAgentClosed(h, &open, &calls)
	h.live = &live.State{Checked: true}
	h.d.Handle(limitEvent(h, "s1", 30*time.Minute))
	h.advance(32 * time.Minute)
	if !h.d.Jobs["claude:s1"].WaitingAgent {
		t.Fatal("not held")
	}
	backgroundOn(h)
	h.advance(2 * time.Minute)
	if j := h.d.Jobs["claude:s1"]; len(h.delivered) != 1 || j.State != core.StateDelivered {
		t.Fatalf("state %s delivered %d result %q", j.State, len(h.delivered), j.Result)
	}
}

// An open session is typed into whatever else runs: the computer is kept
// awake for its resume even when the agent's program is not recognised.
func TestKeepAwakeForAnOpenSessionWhoseAgentIsNotRecognised(t *testing.T) {
	h := setup(t)
	h.d.AgentRunningFn = func(*rules.Harness) (string, bool, bool) { return "", false, true }
	ev := limitEvent(h, "s1", 20*time.Minute)
	ev.PID = os.Getpid()
	h.d.Handle(ev)
	if on, why := h.d.wantAwake(); !on {
		t.Fatalf("did not keep the computer awake for an open session's resume (%s)", why)
	}
}

// A held resume whose session was reopened goes to its routes, even while
// the look for the agent still answers "not open".
func TestHeldResumeGoesOnOnceItsSessionIsOpen(t *testing.T) {
	h := setup(t)
	open, calls := false, 0
	h.d.AgentRunningFn = func(*rules.Harness) (string, bool, bool) { return "", false, true }
	h.d.DeliverFn = deliverUnlessAgentClosed(h, &open, &calls)
	h.live = &live.State{Checked: true}
	h.d.Handle(limitEvent(h, "s1", 30*time.Minute))
	h.advance(32 * time.Minute)
	if j := h.d.Jobs["claude:s1"]; !j.WaitingAgent {
		t.Fatalf("not held: %+v", j)
	}
	open = true
	h.live = &live.State{Checked: true, Open: true, Authoritative: true}
	h.advance(2 * time.Minute)
	if j := h.d.Jobs["claude:s1"]; len(h.delivered) != 1 || j.State != core.StateDelivered || j.WaitingAgent {
		t.Fatalf("still held with the session open: state %s waiting_agent %v delivered %d", j.State, j.WaitingAgent, len(h.delivered))
	}
}
