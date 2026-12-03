package daemon

import (
	"bufio"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/store"
)

func codexQuotaJob(h *harnessT, id, home, bucket string, reset time.Time) *core.Job {
	h.d.Handle(core.Event{
		Harness: "codex", Kind: core.KindUsageLimit, SessionID: id, At: h.now, Source: "rollout",
		TranscriptPath: filepath.Join(home, "sessions", "2026", "11", "11", id+".jsonl"),
		ResetAt:        reset, LimitID: bucket,
	})
	return h.d.Jobs["codex:"+id]
}

func quotaWindow(used float64, reset time.Time) *codexQuotaWindow {
	return &codexQuotaWindow{UsedPercent: &used, ResetsAt: reset.Unix()}
}

func TestCodexQuotaEarlyReset(t *testing.T) {
	for _, renewal := range []time.Duration{0, 7 * 24 * time.Hour} {
		t.Run(renewal.String(), func(t *testing.T) {
			h := setup(t)
			reset := h.now.Add(72 * time.Hour)
			j := codexQuotaJob(h, "waiting", h.codex, "codex", reset)
			legacy := codexQuotaJob(h, "legacy", h.codex, "premium", reset)
			foreign := codexQuotaJob(h, "foreign", h.codex+"-other", "codex", reset)
			otherBucket := codexQuotaJob(h, "other-bucket", h.codex, "codex_other", reset)

			allowed := false
			snap := codexQuotaSnapshot{
				AccountID: "test-account", Allowed: &allowed,
				Legacy: codexQuotaBucket{LimitID: "codex", Reached: "rate_limit_reached",
					Primary: quotaWindow(28, h.now.Add(5*time.Hour)), Secondary: quotaWindow(100, reset.Add(16*time.Second))},
			}
			h.d.observeCodexQuota(snap, h.codex, h.now, h.now)
			if j.CodexQuota == nil || legacy.CodexQuota == nil || foreign.CodexQuota != nil || otherBucket.CodexQuota != nil {
				t.Fatal("blocked quota was not matched to just the two eligible jobs")
			}
			if len(h.delivered) != 0 || !j.LiftedAt.IsZero() {
				t.Fatal("the blocked snapshot triggered an early resume")
			}

			// Keep the account and quota association across a daemon restart.
			h.d.save()
			jobs, err := store.LoadJobs(h.d.Paths.Jobs)
			if err != nil {
				t.Fatal(err)
			}
			h.d.Jobs = jobs
			j, legacy = jobs[j.Key], jobs[legacy.Key]
			h.now = h.now.Add(time.Hour)
			allowed = true
			snap.Legacy.Reached = ""
			snap.Legacy.Secondary = quotaWindow(0, reset.Add(renewal))
			h.d.observeCodexQuota(snap, h.codex, h.now, h.now)
			if !j.LiftedAt.Equal(h.now) || !legacy.LiftedAt.Equal(h.now) || !j.LiftedFrom.Equal(reset) {
				t.Fatalf("expected immediate rescheduling after quota returned: %+v, %+v", j, legacy)
			}
			h.advance(time.Minute)
			if len(h.delivered) != 2 || !h.d.Jobs[foreign.Key].LiftedAt.IsZero() || !h.d.Jobs[otherBucket.Key].LiftedAt.IsZero() {
				t.Fatalf("unexpected deliveries: %+v", h.delivered)
			}
		})
	}
}

func TestCodexQuotaRequiresConfirmedMatchingRecovery(t *testing.T) {
	h := setup(t)
	reset := h.now.Add(72 * time.Hour)
	j := codexQuotaJob(h, "waiting", h.codex, "codex", reset)
	allowed, denied := true, false
	blocked := codexQuotaSnapshot{
		AccountID: "test-account", Allowed: &denied,
		Legacy: codexQuotaBucket{LimitID: "codex", Secondary: quotaWindow(100, reset)},
	}
	h.d.observeCodexQuota(blocked, h.codex, h.now, h.now)
	h.now = h.now.Add(time.Hour)
	fresh := codexQuotaSnapshot{
		AccountID: blocked.AccountID, Allowed: &allowed,
		Legacy: codexQuotaBucket{LimitID: "codex", Secondary: quotaWindow(0, reset.Add(24*time.Hour))},
	}
	for name, change := range map[string]func(*codexQuotaSnapshot){
		"wrong account":       func(s *codexQuotaSnapshot) { s.AccountID = "other-account" },
		"unknown account":     func(s *codexQuotaSnapshot) { s.AccountID = "" },
		"unknown permission":  func(s *codexQuotaSnapshot) { s.Allowed = nil },
		"still blocked":       func(s *codexQuotaSnapshot) { s.Allowed = &denied },
		"other bucket":        func(s *codexQuotaSnapshot) { s.Legacy.LimitID = "codex_other" },
		"still full":          func(s *codexQuotaSnapshot) { s.Legacy.Secondary = quotaWindow(100, reset) },
		"missing window":      func(s *codexQuotaSnapshot) { s.Legacy.Secondary = nil },
		"expired window":      func(s *codexQuotaSnapshot) { s.Legacy.Secondary = quotaWindow(0, h.now.Add(-time.Minute)) },
		"workspace spend cap": func(s *codexQuotaSnapshot) { s.Legacy.SpendControlReached = true },
		"billing state":       func(s *codexQuotaSnapshot) { s.Legacy.Reached = "workspace_owner_credits_depleted" },
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := fresh
			change(&snapshot)
			h.d.observeCodexQuota(snapshot, h.codex, h.now, h.now)
			if !j.LiftedAt.IsZero() {
				t.Fatalf("inconclusive quota lifted %+v", j)
			}
		})
	}
	h.d.observeCodexQuota(fresh, h.codex, h.now, h.now)
	if j.LiftedAt.IsZero() {
		t.Fatal("recovery did not lift the job")
	}
}

func TestReadCodexQuotaReplySkipsNotifications(t *testing.T) {
	reader := bufio.NewScanner(strings.NewReader(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex"}}}
{"id":"server-1","method":"account/chatgptAuthTokens/refresh"}
{"id":2,"result":{"accountId":"test-account","ordinaryUsageAllowed":true,"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":5,"resetsAt":1795000000}}}}}
`))
	var snapshot codexQuotaSnapshot
	if err := readCodexQuotaReply(reader, 2, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.AccountID != "test-account" || snapshot.Allowed == nil || !*snapshot.Allowed || snapshot.Buckets["codex"].Primary.ResetsAt != 1795000000 {
		t.Fatalf("unexpected result: %+v", snapshot)
	}
}

func TestQuotaCheckOnlyReadsAccountLimits(t *testing.T) {
	var requests strings.Builder
	_, err := queryCodexQuota(&requests, strings.NewReader(`{"id":1,"result":{}}
{"id":2,"result":{"accountId":"test"}}
`))
	if err != nil {
		t.Fatal(err)
	}
	var methods []string
	for line := range strings.Lines(requests.String()) {
		var req struct{ Method string }
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			t.Fatal(err)
		}
		methods = append(methods, req.Method)
	}
	if !slices.Equal(methods, []string{"initialize", "initialized", "account/rateLimits/read"}) {
		t.Fatalf("unexpected quota-check requests: %v", methods)
	}
}
