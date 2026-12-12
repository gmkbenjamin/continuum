package daemon

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
)

func blockedCodexSnapshot(h *harnessT, reset time.Time, credits *codexResetCredits) codexQuotaSnapshot {
	allowed := false
	return codexQuotaSnapshot{
		AccountID: "test-account", Allowed: &allowed, ResetCredits: credits,
		Legacy: codexQuotaBucket{LimitID: "codex", Reached: "rate_limit_reached",
			Primary: quotaWindow(28, h.now.Add(5*time.Hour)), Secondary: quotaWindow(100, reset)},
	}
}

func bankedOffers(t *testing.T, h *harnessT) int {
	t.Helper()
	return strings.Count(historyText(t, h), `"banked_available"`)
}

// Codex reports the account's banked resets with its limits. Hitting the
// weekly limit while holding one is said once per limit of the account.
func TestCodexBankedResetIsOfferedAtAWeeklyLimit(t *testing.T) {
	h := setup(t)
	reset := h.now.Add(72 * time.Hour)
	j := codexQuotaJob(h, "waiting", h.codex, "codex", reset)
	second := codexQuotaJob(h, "second", h.codex, "codex", reset)
	expires := h.now.Add(9 * 24 * time.Hour).Unix()
	credits := &codexResetCredits{AvailableCount: 1, Credits: &[]codexResetCredit{{Status: "available", ExpiresAt: &expires}}}

	h.d.observeCodexQuota(blockedCodexSnapshot(h, reset, credits), h.codex, h.now, h.now)
	if j.BankedHint != "1 banked reset, expires Fri 20 Nov" || j.BankedPromptedAt.IsZero() {
		t.Fatalf("hint %q prompted %v", j.BankedHint, j.BankedPromptedAt)
	}
	if second.BankedHint == "" || second.BankedPromptedAt.IsZero() {
		t.Fatalf("the account's other session: hint %q prompted %v", second.BankedHint, second.BankedPromptedAt)
	}
	if n := bankedOffers(t, h); n != 1 {
		t.Fatalf("offered %d times for one limit of one account, want 1", n)
	}
	if !j.LiftedAt.IsZero() || len(h.delivered) != 0 || j.State != core.StatePending {
		t.Fatal("offering a banked reset must not resume or spend anything")
	}
	h.now = h.now.Add(time.Minute)
	h.d.observeCodexQuota(blockedCodexSnapshot(h, reset, credits), h.codex, h.now, h.now)
	if n := bankedOffers(t, h); n != 1 {
		t.Fatalf("offered again on the next poll: %d", n)
	}
}

func TestCodexBankedResetIsNotOfferedOtherwise(t *testing.T) {
	one := &codexResetCredits{AvailableCount: 1}
	for name, c := range map[string]struct {
		resetIn time.Duration
		credits *codexResetCredits
	}{
		"a 5-hour limit":       {3 * time.Hour, one},
		"no banked reset":      {72 * time.Hour, &codexResetCredits{}},
		"older Codex (no key)": {72 * time.Hour, nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := setup(t)
			reset := h.now.Add(c.resetIn)
			j := codexQuotaJob(h, "waiting", h.codex, "codex", reset)
			snap := blockedCodexSnapshot(h, reset, c.credits)
			if c.resetIn < 5*time.Hour {
				snap.Legacy.Primary, snap.Legacy.Secondary = quotaWindow(100, reset), quotaWindow(40, h.now.Add(72*time.Hour))
			}
			h.d.observeCodexQuota(snap, h.codex, h.now, h.now)
			if j.CodexQuota == nil {
				t.Fatal("the blocked quota was not matched to the session")
			}
			if n := bankedOffers(t, h); n != 0 || !j.BankedPromptedAt.IsZero() {
				t.Fatalf("offered %d times (prompted %v)", n, j.BankedPromptedAt)
			}
		})
	}
}

// A reset granted while the session is already waiting is offered too.
func TestCodexBankedResetGrantedWhileWaiting(t *testing.T) {
	h := setup(t)
	reset := h.now.Add(72 * time.Hour)
	j := codexQuotaJob(h, "waiting", h.codex, "codex", reset)
	h.d.observeCodexQuota(blockedCodexSnapshot(h, reset, nil), h.codex, h.now, h.now)
	if j.CodexQuota == nil || bankedOffers(t, h) != 0 {
		t.Fatal("setup")
	}
	h.now = h.now.Add(time.Hour)
	h.d.observeCodexQuota(blockedCodexSnapshot(h, reset, &codexResetCredits{AvailableCount: 2}), h.codex, h.now, h.now)
	if j.BankedHint != "2 banked resets" || bankedOffers(t, h) != 1 {
		t.Fatalf("hint %q offers %d", j.BankedHint, bankedOffers(t, h))
	}
}

func TestCodexBankedHint(t *testing.T) {
	now := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *int64 { v := now.Add(d).Unix(); return &v }
	list := func(c ...codexResetCredit) *[]codexResetCredit { return &c }
	for _, c := range []struct {
		name string
		in   *codexResetCredits
		want string
	}{
		{"nil", nil, ""},
		{"none", &codexResetCredits{}, ""},
		{"count only", &codexResetCredits{AvailableCount: 1}, "1 banked reset"},
		{"never expires", &codexResetCredits{AvailableCount: 1, Credits: list(codexResetCredit{Status: "available"})}, "1 banked reset"},
		{"soonest expiry", &codexResetCredits{AvailableCount: 2, Credits: list(
			codexResetCredit{Status: "available", ExpiresAt: at(30 * 24 * time.Hour)},
			codexResetCredit{Status: "available", ExpiresAt: at(2 * 24 * time.Hour)})}, "2 banked resets, first expires Fri 13 Nov"},
		{"already expired", &codexResetCredits{AvailableCount: 1, Credits: list(codexResetCredit{Status: "available", ExpiresAt: at(-time.Hour)})}, ""},
		{"already redeemed", &codexResetCredits{AvailableCount: 1, Credits: list(codexResetCredit{Status: "redeemed"})}, ""},
		// The backend caps the list: more are available than it shows.
		{"capped list", &codexResetCredits{AvailableCount: 3, Credits: list(codexResetCredit{Status: "redeemed"})}, "3 banked resets"},
	} {
		if got := codexBankedHint(c.in, now, time.UTC); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCodexQuotaSnapshotReadsResetCredits(t *testing.T) {
	var snap codexQuotaSnapshot
	reply := `{"ordinaryUsageAllowed": false, "accountId": "a", "rateLimits": {"limitId": "codex"},
		"rateLimitResetCredits": {"availableCount": 2, "credits": [
			{"id": "c1", "resetType": "codexRateLimits", "status": "available", "grantedAt": 1796000000, "expiresAt": 1799000000, "title": null, "description": null},
			{"id": "c2", "resetType": "codexRateLimits", "status": "available", "grantedAt": 1796000000, "expiresAt": null}]}}`
	if err := json.Unmarshal([]byte(reply), &snap); err != nil {
		t.Fatal(err)
	}
	c := snap.ResetCredits
	if c == nil || c.AvailableCount != 2 || c.Credits == nil || len(*c.Credits) != 2 || (*c.Credits)[0].ExpiresAt == nil || (*c.Credits)[1].ExpiresAt != nil {
		t.Fatalf("reset credits: %+v", c)
	}
	// Count only (a background poll that skipped the details).
	snap = codexQuotaSnapshot{}
	if err := json.Unmarshal([]byte(`{"rateLimitResetCredits": {"availableCount": 1, "credits": null}}`), &snap); err != nil || snap.ResetCredits == nil || snap.ResetCredits.Credits != nil {
		t.Fatalf("count only: %+v %v", snap.ResetCredits, err)
	}
}

// Claude Code and Antigravity show a banked reset next to the limit. The
// screen that shows it may be read after the hook reported the limit.
func TestBankedResetOnScreenIsOfferedAtAWeeklyLimit(t *testing.T) {
	h := setup(t)
	h.d.Handle(limitEvent(h, "s1", 96*time.Hour))
	j := h.d.Jobs["claude:s1"]
	if bankedOffers(t, h) != 0 {
		t.Fatal("offered with nothing said about a banked reset")
	}
	hint := "/limit-reset to use your banked reset · 1 left · use by Oct 22"
	screen := limitEvent(h, "s1", 96*time.Hour)
	screen.Source, screen.BankedHint = "wrapper", hint
	h.d.Handle(screen)
	if j.BankedHint != hint || j.BankedPromptedAt.IsZero() || bankedOffers(t, h) != 1 {
		t.Fatalf("hint %q prompted %v offers %d", j.BankedHint, j.BankedPromptedAt, bankedOffers(t, h))
	}
	h.d.Handle(screen) // a redraw
	if bankedOffers(t, h) != 1 {
		t.Fatalf("offered again on a redraw: %d", bankedOffers(t, h))
	}
	if !strings.Contains(historyText(t, h), hint) {
		t.Fatal("history does not say what the agent showed")
	}

	// A 5-hour limit is not worth a banked reset: nothing is said.
	short := limitEvent(h, "s2", 3*time.Hour)
	short.BankedHint = hint
	h.d.Handle(short)
	if j2 := h.d.Jobs["claude:s2"]; j2.BankedHint != hint || !j2.BankedPromptedAt.IsZero() || bankedOffers(t, h) != 1 {
		t.Fatalf("5-hour limit: prompted %v offers %d", j2.BankedPromptedAt, bankedOffers(t, h))
	}
}

func TestBankedResetOfferNotification(t *testing.T) {
	h := setup(t)
	cfg, err := os.ReadFile(h.d.Paths.Config)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(h.d.Paths.Config, []byte(strings.Replace(string(cfg), `"notify": false`, `"notify": true`, 1)), 0o600)
	h.d.reload()
	var notes []string
	h.d.NotifyFn = func(title, body string) { notes = append(notes, title+" | "+body) }
	ev := limitEvent(h, "s1", 96*time.Hour)
	ev.BankedHint = "/limit-reset to use your banked reset · 1 left · use by Oct 22"
	h.d.Handle(ev)
	var offer string
	for _, n := range notes {
		if strings.Contains(n, "Banked reset available") {
			offer = n
		}
	}
	for _, want := range []string{"weekly limit", "1 left · use by Oct 22", "run /limit-reset in Claude Code", "Continuum resumes"} {
		if !strings.Contains(offer, want) {
			t.Fatalf("notification %q lacks %q (all: %q)", offer, want, notes)
		}
	}
}

// The same weekly limit hit again by the user's next message is the limit
// they were already told about: the notice is not repeated.
func TestBankedResetIsNotOfferedAgainForTheSameLimit(t *testing.T) {
	h := setup(t)
	hint := "/limit-reset to use your banked reset · 1 left · use by Oct 22"
	first := limitEvent(h, "s1", 96*time.Hour)
	first.BankedHint = hint
	h.d.Handle(first)
	if bankedOffers(t, h) != 1 {
		t.Fatalf("offers %d, want 1", bankedOffers(t, h))
	}
	h.advance(10 * time.Minute)
	again := limitEvent(h, "s1", 96*time.Hour-10*time.Minute) // the same reset
	again.BankedHint = hint
	h.d.Handle(again)
	j := h.d.Jobs["claude:s1"]
	if bankedOffers(t, h) != 1 || j.BankedPromptedAt.IsZero() || j.BankedHint != hint {
		t.Fatalf("offers %d prompted %v hint %q", bankedOffers(t, h), j.BankedPromptedAt, j.BankedHint)
	}
	// The next week's limit is a new one.
	h.advance(97 * time.Hour) // resumed
	h.advance(time.Hour)
	next := limitEvent(h, "s1", 120*time.Hour)
	next.BankedHint = hint
	h.d.Handle(next)
	if bankedOffers(t, h) != 2 {
		t.Fatalf("offers %d after a new limit, want 2", bankedOffers(t, h))
	}
}

// The screen is read without knowing which conversation it shows: its notice
// reaches the resume the hook scheduled for that session.
func TestBankedResetFromAScreenWithoutASessionID(t *testing.T) {
	h := setup(t)
	h.d.Handle(limitEvent(h, "s1", 96*time.Hour))
	hint := "/limit-reset · 2 resets held · first expires Oct 22"
	screen := limitEvent(h, "", 96*time.Hour)
	screen.Source, screen.BankedHint, screen.PID = "wrapper", hint, 0
	screen.Message, screen.Hit = "You've hit your weekly limit · resets Sun 9am", "You've hit your weekly limit"
	h.d.Handle(screen)
	j := h.d.Jobs["claude:s1"]
	if j.BankedHint != hint || j.BankedPromptedAt.IsZero() || bankedOffers(t, h) != 1 {
		t.Fatalf("hint %q prompted %v offers %d (jobs %d)", j.BankedHint, j.BankedPromptedAt, bankedOffers(t, h), len(h.d.Jobs))
	}
}
