package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/store"
)

func TestInterruptedDeliveryIsHeldOnRestart(t *testing.T) {
	h := setup(t)
	h.d.Handle(limitEvent(h, "interrupted", time.Minute))
	key := "claude:interrupted"
	h.d.DeliverFn = func(_ deliver.Options, j *core.Job) (deliver.Result, error) {
		// Simulate a daemon restart before the send returns.
		restarted, err := New(h.d.Paths)
		if err != nil {
			t.Fatal(err)
		}
		got := restarted.Jobs[key]
		if got == nil || got.State != core.StateNeedsUser || !got.ManualResumeOnly {
			t.Fatalf("interrupted attempt could be resent: %+v", got)
		}
		restarted.control("resume-now " + key)
		if got.State != core.StateNeedsUser {
			t.Fatalf("resume-now requeued an interrupted attempt: %+v", got)
		}
		return deliver.Result{Via: "test"}, nil
	}
	h.advance(3 * time.Minute)
	jobs, err := store.LoadJobs(h.d.Paths.Jobs)
	if err != nil || jobs[key] == nil || jobs[key].State != core.StateDelivered || jobs[key].DeliveryInFlight {
		t.Fatalf("completed attempt not checkpointed: %+v (%v)", jobs[key], err)
	}
}

func TestFailedCheckpointRetainsSpoolAndBlocksDelivery(t *testing.T) {
	h := setup(t)
	p := h.d.Paths
	// Renaming the jobs file over a directory fails on every platform.
	if err := os.Mkdir(p.Jobs, 0o700); err != nil {
		t.Fatal(err)
	}
	ev := limitEvent(h, "spooled", time.Minute)
	if err := core.SpoolEvent(p, ev); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Minute)
	if entries, err := os.ReadDir(p.Spool); err != nil || len(entries) != 1 {
		t.Fatalf("event removed before save: %v (%v)", entries, err)
	}
	if len(h.delivered) != 0 {
		t.Fatal("delivered with an unwritable jobs file")
	}
	if err := os.Remove(p.Jobs); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	if entries, err := os.ReadDir(p.Spool); err != nil || len(entries) != 0 || len(h.delivered) != 1 {
		t.Fatalf("failed to recover spool: %v (%v), delivered %d", entries, err, len(h.delivered))
	}
}

func TestDueJobsPauseWhenDisabled(t *testing.T) {
	for _, config := range []string{`{"enabled":false}`, `{"harnesses":{"claude":false}}`, `{"enabled":`} {
		t.Run(config, func(t *testing.T) {
			h := setup(t)
			path := h.d.Paths.Config
			good, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			h.d.Handle(limitEvent(h, "paused", time.Minute))
			if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			h.advance(3 * time.Minute)
			if awake, _ := h.d.wantAwake(); len(h.delivered) != 0 || !h.d.nextDue().IsZero() || awake {
				t.Fatalf("disabled job remained active: delivered %d, awake %t", len(h.delivered), awake)
			}
			if err := os.WriteFile(path, good, 0o600); err != nil {
				t.Fatal(err)
			}
			h.advance(time.Second)
			if len(h.delivered) != 1 {
				t.Fatalf("re-enabled job did not resume: delivered %d", len(h.delivered))
			}
		})
	}
}

func TestBillingHoldSurvivesScreenDeduplication(t *testing.T) {
	for _, billingFirst := range []bool{false, true} {
		h := setup(t)
		billing := limitEvent(h, "billing", time.Minute)
		billing.Kind, billing.Message = core.KindNeverResume, "Check your billing details"
		screen := billing
		screen.Kind, screen.Message, screen.SessionID, screen.Source = core.KindTransient, "", "", "pane-scan"
		if billingFirst {
			h.d.Handle(billing)
			h.d.Handle(screen)
		} else {
			h.d.Handle(screen)
			h.d.Handle(billing)
		}
		j := h.d.Jobs["claude:billing"]
		if j == nil || j.State != core.StateNeedsUser || j.Kind != core.KindNeverResume {
			t.Fatalf("billing job became resumable (billing first: %t): %+v", billingFirst, j)
		}
		h.advance(3 * time.Minute)
		if len(h.delivered) != 0 {
			t.Fatal("delivered after billing hold")
		}
	}
}

func TestWrapperDoesNotResumePreviousConversation(t *testing.T) {
	h := setup(t)
	p := h.d.Paths
	makeLiveWrapper(t, p, "switched")
	loc := &core.Location{Kind: "wrapper", Target: "switched"}
	argv := []string{"claude", "--resume", "a0123456"}
	if err := store.SaveJSON(filepath.Join(p.Wrappers, loc.Target, "meta.json"), map[string]any{
		"harness": "claude", "argv": argv,
	}); err != nil {
		t.Fatal(err)
	}
	h.d.Handle(core.Event{Kind: core.KindWrapperStart, Harness: "claude", Location: loc, At: h.now})
	old := limitEvent(h, "a0123456", time.Minute)
	old.Location = loc
	h.d.Handle(old)
	h.d.Handle(core.Event{Kind: core.KindSessionStart, Harness: "claude", Location: loc, SessionID: "b0123456", At: h.now.Add(time.Second)})
	h.d.Handle(old) // late hook from the previous conversation
	if _, ok := h.d.boundWrapper("claude", old.SessionID); ok {
		t.Fatal("launch arguments beat the wrapper's current conversation")
	}
	h.advance(3 * time.Minute)
	if len(h.delivered) != 0 {
		t.Fatal("sent the old conversation's prompt to the new one")
	}
}

func TestNamedControlCannotMatchNewJobsByPrefix(t *testing.T) {
	h := setup(t)
	h.d.Handle(limitEvent(h, "abcd1", time.Hour))
	second := limitEvent(h, "abcd2", time.Hour)
	second.Location = &core.Location{Kind: "tmux", Target: "%2"}
	h.d.Handle(second)
	h.d.control("cancel abcd", "claude:abcd1")
	if h.d.Jobs["claude:abcd1"].State != core.StateCancelled || h.d.Jobs["claude:abcd2"].State != core.StatePending {
		t.Fatal("named cancel affected a second conversation")
	}
}

func TestRestartPreservesUnreadableState(t *testing.T) {
	for _, name := range []string{"jobs.json", "sessions.json", "instances.json", "offsets.json"} {
		t.Run(name, func(t *testing.T) {
			h := setup(t)
			path := filepath.Join(h.d.Paths.Home, name)
			cases := []string{"", "{", "[]", " null\n"}
			if name == "sessions.json" {
				cases = append(cases, `{"claude:x":null}`)
			}
			for _, broken := range cases {
				if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := New(h.d.Paths); err == nil || !strings.Contains(err.Error(), path) {
					t.Fatalf("invalid %s: %v", name, err)
				}
				if data, err := os.ReadFile(path); err != nil || string(data) != broken {
					t.Fatalf("lost original %s: %q (%v)", name, data, err)
				}
			}
			if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := New(h.d.Paths); err != nil {
				t.Fatalf("restart after repair: %v", err)
			}
		})
	}
}

func TestDelayedHooksKeepCurrentSessionRoute(t *testing.T) {
	h := setup(t)
	limit := limitEvent(h, "reopened", time.Hour)
	opened := limit
	opened.Kind, opened.At = core.KindSessionStart, limit.At.Add(time.Minute)
	opened.Location, opened.PID = &core.Location{Kind: "tmux", Target: "%2"}, 23456
	h.d.Handle(opened)
	h.d.Handle(limit)
	j := h.d.Jobs["claude:reopened"]
	if j == nil || j.Location != opened.Location || j.PID != opened.PID {
		t.Fatalf("late limit routed to the old pane: %+v", j)
	}
	end := limit
	end.Kind = core.KindSessionEnd
	h.d.Handle(end)
	s := h.d.Sessions[j.Key]
	if s.Ended || s.Location != opened.Location || j.Location != opened.Location || j.PID != opened.PID {
		t.Fatalf("old end cleared the reopened session: %+v, %+v", s, j)
	}
	end.At = opened.At.Add(time.Second)
	h.d.Handle(end)
	h.d.Handle(opened)
	if !s.Ended || !s.EndedAt.Equal(end.At) || j.Location != nil {
		t.Fatalf("old start reopened a closed session: %+v, %+v", s, j)
	}
}

func TestLimitFirstReadAfterSessionEndHasNoTerminalRoute(t *testing.T) {
	h := setup(t)
	limit := limitEvent(h, "closed-before-scan", time.Hour)
	end := limit
	end.Kind, end.At = core.KindSessionEnd, limit.At.Add(time.Second)
	h.d.Handle(end)
	h.d.Handle(limit)
	if job := h.d.Jobs["claude:closed-before-scan"]; job == nil || job.Location != nil || job.PID != 0 || job.State != core.StatePending {
		t.Fatalf("late limit on a closed session: %+v", job)
	}
}

func TestReopenedSessionLeavesPreviousPane(t *testing.T) {
	h := setup(t)
	limit := limitEvent(h, "plain-terminal", time.Minute)
	h.d.Handle(limit)
	open := limit
	open.At, open.Kind, open.Location, open.PID = limit.At.Add(time.Second), core.KindSessionStart, nil, 0
	h.d.Handle(open)
	j := h.d.Jobs["claude:plain-terminal"]
	h.advance(3 * time.Minute)
	if j.Location != nil || j.PID != 0 {
		t.Fatalf("reopened in a plain terminal but still routed to %+v, pid %d", j.Location, j.PID)
	}
}
