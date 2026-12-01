package sources

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/rules"
)

func TestParseAntigravityTranscript(t *testing.T) {
	r, err := rules.Load("")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "brain", "da14676e-8895-4a42-aec7-55e22b462917", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	lines := writeLines(t, path, []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-27T06:11:07Z","content":"hi"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-27T06:11:09Z","model":"gemini-4-neon-high","content":"Hello!"}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-11-27T06:11:10Z","content":"test file says: Third-party quota reached. Resets in 2h30m50s."}`,
		`{"step_index":3,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-27T06:12:00Z","content":"continue"}`,
		`{"step_index":4,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"ERROR","created_at":"2026-11-27T06:12:02Z","content":"⚠ Third-party quota reached. Please switch to Gemini models or upgrade your subscription to increase your limits. Resets in 2h30m50s."}`,
	})

	st := &AntigravityState{}
	evs := ParseAntigravityState(r, path, lines, st, time.UTC)
	if len(evs) < 2 {
		t.Fatalf("expected at least 2 events in chronological order, got %+v", evs)
	}
	if evs[len(evs)-1].Kind != core.KindUsageLimit {
		t.Fatalf("last event must be the trailing stall (chronological order for lastStall), got %+v", evs)
	}
	var limitEv, answerEv *core.Event
	for i := range evs {
		switch evs[i].Kind {
		case core.KindUsageLimit:
			limitEv = &evs[i]
		case core.KindActivity:
			if !evs[i].RequestAt.IsZero() {
				answerEv = &evs[i]
			}
		}
	}
	if answerEv == nil || answerEv.Model != "gemini-4-neon-high" || answerEv.SessionID != "da14676e-8895-4a42-aec7-55e22b462917" {
		t.Fatalf("expected answered activity event, got %+v (all: %+v)", answerEv, evs)
	}
	if limitEv == nil {
		t.Fatalf("expected usage_limit event, got %+v", evs)
	}
	wantReset := time.Date(2026, 11, 27, 6, 12, 2, 0, time.UTC).Add(2*time.Hour + 30*time.Minute + 50*time.Second)
	if !limitEv.ResetAt.Equal(wantReset) {
		t.Fatalf("ResetAt = %v, want %v", limitEv.ResetAt, wantReset)
	}
	if limitEv.SessionID != "da14676e-8895-4a42-aec7-55e22b462917" || limitEv.Source != "transcript" {
		t.Fatalf("limit event metadata: %+v", limitEv)
	}
}

func TestParseAntigravityReplyAndNeverResumeAndToolNoise(t *testing.T) {
	r, err := rules.Load("")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "brain", "conv-42", ".system_generated", "logs", "transcript.jsonl")

	// Tool output (GENERIC), even when status is ERROR, must not trigger a stall or never_resume.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	toolOnly := writeLines(t, path, []string{
		`{"step_index":0,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-11-27T06:11:10Z","content":"⚠ Third-party quota reached. Resets in 2h30m50s."}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"ERROR","created_at":"2026-11-27T06:11:11Z","content":"billing error: Third-party quota reached. Resets in 2h30m50s."}`,
	})
	if evs := ParseAntigravity(r, path, toolOnly, time.UTC); len(evs) != 0 {
		t.Fatalf("GENERIC tool output triggered events: %+v", evs)
	}

	// Normal assistant reply mentioning a quota message produces KindReply, not KindUsageLimit.
	replyPath := filepath.Join(dir, "brain", "conv-43", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(replyPath), 0o700); err != nil {
		t.Fatal(err)
	}
	replyLines := writeLines(t, replyPath, []string{
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-27T06:15:00Z","model":"gemini-4-neon-high","content":"The error printed was: Third-party quota reached."}`,
	})
	evs := ParseAntigravity(r, replyPath, replyLines, time.UTC)
	if len(evs) != 1 || evs[0].Kind != core.KindReply {
		t.Fatalf("expected KindReply, got %+v", evs)
	}

	// Billing error produces KindNeverResume, transient error produces KindTransient.
	errPath := filepath.Join(dir, "brain", "conv-44", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(errPath), 0o700); err != nil {
		t.Fatal(err)
	}
	errLines := writeLines(t, errPath, []string{
		`{"step_index":1,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"ERROR","created_at":"2026-11-27T06:16:00Z","content":"Your AI credits balance is too low to continue."}`,
		`{"step_index":2,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"ERROR","created_at":"2026-11-27T06:17:00Z","error":"MODEL_CAPACITY_EXHAUSTED"}`,
	})
	evs = ParseAntigravity(r, errPath, errLines, time.UTC)
	if len(evs) != 2 || evs[0].Kind != core.KindNeverResume || evs[1].Kind != core.KindTransient {
		t.Fatalf("expected never_resume + transient, got %+v", evs)
	}
}

func TestParseAntigravityUserInputIsTurnStart(t *testing.T) {
	r, err := rules.Load("")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "brain", "conv-turn", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	// USER_INPUT alone (e.g. a prompt that hit a quota error, which Antigravity
	// CLI does not write to transcript.jsonl) must emit TurnStart=true so it
	// does not cancel a pending resume.
	promptOnly := writeLines(t, path, []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-28T06:50:31Z","content":"try again"}`,
	})
	st := &AntigravityState{}
	evs := ParseAntigravityState(r, path, promptOnly, st, time.UTC)
	if len(evs) != 1 || evs[0].Kind != core.KindActivity || !evs[0].TurnStart {
		t.Fatalf("expected TurnStart activity for USER_INPUT alone, got %+v", evs)
	}

	// Once PLANNER_RESPONSE DONE appears in the same scan as USER_INPUT, the
	// emitted activity must represent the completed answer (TurnStart=false)
	// with RequestAt set to the user prompt timestamp.
	answeredLines := writeLines(t, path, []string{
		`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-28T06:55:00Z","content":"hello"}`,
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-28T06:55:04Z","model":"gemini-4-neon-high","content":"hi"}`,
	})
	evs = ParseAntigravityState(r, path, answeredLines, &AntigravityState{}, time.UTC)
	if len(evs) != 1 || evs[0].Kind != core.KindActivity || evs[0].TurnStart {
		t.Fatalf("expected non-TurnStart answered activity, got %+v", evs)
	}
	wantPrompt := time.Date(2026, 11, 28, 6, 55, 0, 0, time.UTC)
	wantAnswer := time.Date(2026, 11, 28, 6, 55, 4, 0, time.UTC)
	if !evs[0].RequestAt.Equal(wantPrompt) || !evs[0].At.Equal(wantAnswer) {
		t.Fatalf("got At=%v RequestAt=%v, want At=%v RequestAt=%v", evs[0].At, evs[0].RequestAt, wantAnswer, wantPrompt)
	}

	// PLANNER_RESPONSE DONE without a prior USER_INPUT in this scan (e.g.
	// sessionActiveSince reading from mid-file) followed by another USER_INPUT
	// must NOT lose the completed response activity.
	midFileLines := writeLines(t, path, []string{
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-28T06:56:00Z","model":"gemini-4-neon-high","content":"done"}`,
		`{"step_index":5,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-28T06:56:10Z","content":"next"}`,
	})
	evs = ParseAntigravityState(r, path, midFileLines, &AntigravityState{}, time.UTC)
	if len(evs) != 2 || evs[0].Kind != core.KindActivity || evs[0].TurnStart || evs[1].Kind != core.KindActivity || !evs[1].TurnStart {
		t.Fatalf("expected [completed activity, TurnStart activity], got %+v", evs)
	}

	// USER_INPUT -> PLANNER_RESPONSE DONE -> USER_INPUT preserves both the
	// answered event (with RequestAt) and the trailing TurnStart event.
	twoTurnLines := writeLines(t, path, []string{
		`{"step_index":6,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-28T06:57:00Z","content":"q1"}`,
		`{"step_index":7,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-28T06:57:05Z","model":"gemini-4-neon-high","content":"a1"}`,
		`{"step_index":8,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-28T06:57:10Z","content":"q2"}`,
	})
	evs = ParseAntigravityState(r, path, twoTurnLines, &AntigravityState{}, time.UTC)
	if len(evs) != 2 || evs[0].Kind != core.KindActivity || evs[0].TurnStart || evs[0].RequestAt.IsZero() || evs[1].Kind != core.KindActivity || !evs[1].TurnStart {
		t.Fatalf("expected [answered activity, TurnStart activity], got %+v", evs)
	}
}

func TestAntigravityErrorPrefersMetadataOverContent(t *testing.T) {
	r := loadRules(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "brain", "conv-err", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	// A failed PLANNER_RESPONSE with an unrelated error code must not classify
	// partial model prose discussing rate limits as a usage_limit.
	lines := writeLines(t, path, []string{
		`{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"ERROR","created_at":"2026-11-28T07:00:00Z","error":{"code":"INVALID_ARGUMENT","message":"bad request"},"content":"Here is a regex for usage limit reached in tests."}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"ERROR","created_at":"2026-11-28T07:01:00Z","error":{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Quota reached. Resets in 2h30m."}},"content":"We also test billing_error and invalid api key."}`,
	})
	evs := ParseAntigravityState(r, path, lines, &AntigravityState{}, time.UTC)
	if len(evs) != 1 || evs[0].Kind != core.KindUsageLimit || evs[0].ResetAt.IsZero() {
		t.Fatalf("got %+v, want single usage_limit with parsed ResetAt from nested error.message", evs)
	}
}

func TestAntigravityIgnoresInFlightSDKRetryAttempt(t *testing.T) {
	r := loadRules(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "brain", "conv-retry", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	lines := writeLines(t, path, []string{
		`{"step_index":158,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"DONE","error":"API error (attempt 1): Error 429, Message: You exceeded your current quota, please check your plan and billing details. Generate content input tokens per minute limit exceeded on Tier 1. Please retry in 10.4s., Status: RESOURCE_EXHAUSTED","created_at":"2026-12-01T11:42:49Z"}`,
		`{"step_index":159,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T11:43:00Z","model":"gemini-4-neon-high","content":"done"}`,
	})
	evs := ParseAntigravityState(r, path, lines, &AntigravityState{}, time.UTC)
	for _, ev := range evs {
		if ev.Kind == core.KindNeverResume || ev.Kind == core.KindUsageLimit || ev.Kind == core.KindTransient {
			t.Fatalf("in-flight SDK retry emitted stall event: %+v", ev)
		}
	}
}
