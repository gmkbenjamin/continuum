package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
)

const histFixture = `{"action":"scheduled","attempt":1,"due":"2026-12-11T23:40:00Z","harness":"codex","key":"codex:01a25fc9-3a48-7c72-846d-a7ef7c8a6ec1","kind":"usage_limit","reset_at":"2026-12-11T23:39:00Z","reset_known":true,"session":"01a25fc9-3a48-7c72-846d-a7ef7c8a6ec1","source":"rollout","state":"pending","cwd":"/work/api-server","time":"2026-12-11T19:05:00Z"}
{"action":"scheduled","attempt":1,"due":"2026-12-11T23:40:05Z","harness":"codex","key":"codex:01a25fc9-3a48-7c72-846d-a7ef7c8a6ec1","kind":"usage_limit","reset_at":"2026-12-11T23:39:05Z","reset_known":true,"session":"01a25fc9-3a48-7c72-846d-a7ef7c8a6ec1","source":"wrapper","state":"pending","cwd":"/work/api-server","time":"2026-12-11T19:06:00Z"}
not json
{"action":"scheduled","attempt":2,"due":"2026-12-11T20:14:00Z","harness":"claude","key":"claude@wrapper:255226c7be7aa502","kind":"transient","session":"","source":"wrapper","state":"pending","time":"2026-12-11T20:12:00Z"}
{"action":"lifted","due":"2026-12-11T21:01:00Z","harness":"codex","key":"codex:01a25fc9-3a48-7c72-846d-a7ef7c8a6ec1","reason":"Codex reports included usage is available again","session":"01a25fc9-3a48-7c72-846d-a7ef7c8a6ec1","state":"pending","cwd":"/work/api-server","time":"2026-12-11T21:00:00Z","was_due":"2026-12-11T23:40:00Z"}
{"action":"delivered","detail":"typed into continuum run 255226c7be7aa502","harness":"codex","key":"codex:01a25fc9-3a48-7c72-846d-a7ef7c8a6ec1","session":"01a25fc9-3a48-7c72-846d-a7ef7c8a6ec1","state":"delivered","cwd":"/work/api-server","time":"2026-12-11T21:01:02Z","via":"wrapper"}
{"action":"needs_user","harness":"claude","key":"claude:5e551011-0000-4000-8000-000000000001","message":"Your credit balance is too low","session":"5e551011-0000-4000-8000-000000000001","state":"needs_user","cwd":"/work/web","time":"2026-12-12T06:15:00Z"}
{"action":"needs_user","harness":"claude","key":"claude:5e551011-0000-4000-8000-000000000001","message":"Your credit balance is too low","session":"5e551011-0000-4000-8000-000000000001","state":"needs_user","cwd":"/work/web","time":"2026-12-12T06:20:00Z"}
{"action":"retry","error":"no delivery route reached the session","harness":"claude","key":"claude:77777777-0000-4000-8000-000000000001","next":"2026-12-12T08:30:00Z","session":"77777777-0000-4000-8000-000000000001","state":"pending","time":"2026-12-12T08:00:00Z"}
{"action":"skipped","harness":"claude","key":"claude:77777777-0000-4000-8000-000000000001","reason":"already resumed through claude:5e551011-0000-4000-8000-000000000001","session":"77777777-0000-4000-8000-000000000001","state":"skipped","time":"2026-12-12T08:31:00Z"}
`

func writeHistFixture(t *testing.T) core.Paths {
	t.Helper()
	sandboxHome(t)
	p := core.GetPaths()
	if err := os.MkdirAll(p.Home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.History, []byte(histFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHistoryReadsInPlainWords(t *testing.T) {
	p := writeHistFixture(t)
	// The folder of an entry written before history recorded it comes from
	// the resume Continuum still knows.
	os.WriteFile(p.Jobs, []byte(`{"claude:77777777-0000-4000-8000-000000000001": {"key": "claude:77777777-0000-4000-8000-000000000001", "harness": "claude", "cwd": "/work/docs"}}`), 0o600)
	list := loadHistory(p)
	fillFolders(p, list)
	var out bytes.Buffer
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	if err := printHistory(&out, collapseHistory(list), historyView{Now: now, Limit: 30}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"Yesterday, Friday 11 December\n",
		"  19:05  codex · api-server · 01a25fc9  ",
		"⏸ hit its usage limit · resume planned for 23:40, when it resets",
		"claude · wrapper 255226c7",
		"⏸ stopped on a temporary API error · retry planned for 20:14 (attempt 2)",
		"⏩ limit back early: Codex reports included usage is available again · resume moved up to 21:01 from 23:40",
		"▶ resumed · typed into its terminal",
		"\nToday, Saturday 12 December\n",
		"  06:15  claude · web · 5e551011",
		"✋ needs you: billing, credits, a spend cap or sign-in; Continuum will not resume it",
		"claude · docs · 77777777",
		"↻ could not resume: no delivery route reached the session · next try planned for 08:30",
		"· not resumed: already resumed through claude:5e551011\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	// The same limit reported again, and the same stop repeated, show once.
	for _, once := range []string{"⏸ hit its usage limit", "✋ needs you"} {
		if n := strings.Count(got, once); n != 1 {
			t.Errorf("%q shown %d times:\n%s", once, n, got)
		}
	}
	if strings.Contains(got, "Your credit balance") {
		t.Errorf("the agent's message is shown:\n%s", got)
	}
}

func TestHistoryShowsTheLatestAndSaysSo(t *testing.T) {
	p := writeHistFixture(t)
	var out bytes.Buffer
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	printHistory(&out, collapseHistory(loadHistory(p)), historyView{Now: now, Limit: 2})
	got := out.String()
	if strings.Contains(got, "Friday") || !strings.Contains(got, "↻ could not resume") || !strings.Contains(got, "The latest 2 of 7 events.") {
		t.Fatalf("latest two:\n%s", got)
	}
	out.Reset()
	printHistory(&out, nil, historyView{Now: now})
	if !strings.Contains(out.String(), "Nothing yet.") {
		t.Fatalf("empty history: %s", out.String())
	}
}

func TestHistoryCommandFilters(t *testing.T) {
	writeHistFixture(t)
	run := func(args ...string) string {
		t.Helper()
		var err error
		out := capture(t, func() { err = cmdHistory(args) })
		if err != nil {
			t.Fatalf("history %v: %v", args, err)
		}
		return out
	}
	// A session by the start of its id, with an option after it.
	if out := run("01a25f", "-n", "1"); !strings.Contains(out, "▶ resumed") || strings.Contains(out, "⏩") || !strings.Contains(out, "The latest 1 of 3 events.") {
		t.Errorf("session with -n after it:\n%s", out)
	}
	// A folder by name, and an agent.
	if out := run("web"); !strings.Contains(out, "✋ needs you") || strings.Contains(out, "api-server") {
		t.Errorf("folder:\n%s", out)
	}
	if out := run("--agent", "claude"); strings.Contains(out, "api-server") || !strings.Contains(out, "wrapper 255226c7") {
		t.Errorf("agent:\n%s", out)
	}
	// A terminal that has no conversation id, by its wrapper id.
	if out := run("255226c7"); !strings.Contains(out, "temporary API error") || strings.Contains(out, "api-server") {
		t.Errorf("wrapper id:\n%s", out)
	}
	if out := run("nothing-here"); !strings.Contains(out, "Nothing on record for that.") {
		t.Errorf("no match:\n%s", out)
	}
	// --json: the stored records, repeats included.
	out := run("--json", "01a25fc9")
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 4 || !strings.HasPrefix(lines[0], `{"action":"scheduled"`) {
		t.Errorf("json:\n%s", out)
	}
	if err := cmdHistory([]string{"--since", "sometime"}); err == nil || !strings.Contains(err.Error(), "--since") {
		t.Errorf("bad --since: %v", err)
	}
	if err := cmdHistory([]string{"a", "b"}); err == nil {
		t.Error("two sessions accepted")
	}
}

func TestHistoryFolderPath(t *testing.T) {
	e := histEntry{Key: "codex:abc", Harness: "codex", Session: "abcdef12-0000", Cwd: filepath.Join(t.TempDir(), "api-server")}
	if !e.matches(e.Cwd) || e.matches(filepath.Dir(e.Cwd)) || !e.matches("API-Server") || !e.matches("codex:abcd") || e.matches("abc") {
		t.Fatalf("matching: %+v", e)
	}
	// Ids in any case; a folder reached through a link.
	if !e.matches("ABCDEF12") || !e.matches("codex:ABCD") || e.matches("claude:abcd") {
		t.Fatalf("id case: %+v", e)
	}
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err == nil {
		if linked := (histEntry{Key: "codex:x", Harness: "codex", Session: "x", Cwd: real}); !linked.matches(link) {
			t.Fatal("a folder named through a link was not found")
		}
	}
	// A terminal with no conversation id, in every way it is written.
	w := histEntry{Key: "claude@wrapper:255226c7be7aa502", Harness: "claude"}
	for _, sel := range []string{"255226c7", "wrapper:255226c7", "wrapper:255226c7be7aa502", "claude@wrapper:2552", "claude@wrapper:255226c7be7aa502"} {
		if !w.matches(sel) {
			t.Errorf("%q does not find %s", sel, w.Key)
		}
	}
	for _, sel := range []string{"255", "codex@wrapper:255226c7", "tmux:255226c7", "wrapper:9999"} {
		if w.matches(sel) {
			t.Errorf("%q finds %s", sel, w.Key)
		}
	}
	pane := histEntry{Key: "gemini@tmux:%4@/tmp/sock", Harness: "gemini"}
	if !pane.matches("tmux:%4@/tmp/sock") || !pane.matches("gemini@tmux:%4@/tmp/sock") || pane.matches("tmux:%5@/tmp/sock") {
		t.Fatalf("pane: %+v", pane)
	}
}

// A stop that is reported again much later is shown again, and one session's
// repeats never hide another's.
func TestHistoryCollapseIsBoundedInTime(t *testing.T) {
	at := func(h int) time.Time {
		return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(h) * time.Hour)
	}
	ignored := func(key string, h int) histEntry {
		return histEntry{Time: at(h), Action: "ignored", Key: key, Reason: "not chosen"}
	}
	got := collapseHistory([]histEntry{
		ignored("claude:a", 0), ignored("claude:a", 1), ignored("claude:a", 5), ignored("claude:a", 9), // each within 6h of the one before
		ignored("claude:b", 9),
		ignored("claude:a", 40), ignored("claude:a", 41),
		{Time: at(42), Action: "skipped", Reason: "x"}, {Time: at(43), Action: "skipped", Reason: "x"}, // no key: never merged
	})
	var hours []int
	for _, e := range got {
		hours = append(hours, int(e.Time.Sub(at(0)).Hours()))
	}
	if want := []int{0, 9, 40, 42, 43}; len(hours) != len(want) || hours[1] != 9 || hours[2] != 40 || hours[4] != 43 || got[1].Key != "claude:b" {
		t.Fatalf("kept hours %v, want %v", hours, want)
	}
}

func TestHistoryLimitOptions(t *testing.T) {
	writeHistFixture(t)
	count := func(args ...string) int {
		t.Helper()
		var err error
		out := capture(t, func() { err = cmdHistory(args) })
		if err != nil {
			t.Fatalf("history %v: %v", args, err)
		}
		n := 0
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "  ") && len(l) > 8 && l[4] == ':' || strings.HasPrefix(l, "{") {
				n++
			}
		}
		return n
	}
	// 9 records, 7 events once repeats are left out.
	for want, args := range map[int][]string{
		7: {"--all"},
		3: {"-n", "3"},
		2: {"--since", "2020-01-01", "-n", "2"},
		9: {"--json"},
		4: {"--json", "-n", "4"},
	} {
		if got := count(args...); got != want {
			t.Errorf("history %v: %d rows, want %d", args, got, want)
		}
	}
	if got := count("--since", "2020-01-01"); got != 7 {
		t.Errorf("--since alone: %d rows, want everything since then (7)", got)
	}
	for _, bad := range [][]string{{"-n", "0"}, {"-n", "-3"}, {"-n", "5", "--all"}} {
		if err := cmdHistory(bad); err == nil {
			t.Errorf("history %v accepted", bad)
		}
	}
}

func TestHistoryWaitingAndTwinIDs(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	at := now.Add(-time.Hour)
	var out bytes.Buffer
	printHistory(&out, []histEntry{
		{Time: at, Action: "waiting_open", Key: "claude:a", Harness: "claude", Session: "01a26162-af5b-7bd0-a058-89f50018581c", Error: "only an out-of-date copy of this conversation is open (pid 4242)"},
		{Time: at, Action: "waiting_open", Key: "claude:b", Harness: "claude", Session: "01a26162-774b-7bd0-a058-89f50018581c", Error: "no delivery route reached the session; the session is (or may be) still open"},
		{Time: at, Action: "cancelled", Key: "claude:c", Harness: "claude", Session: "5e551011-0000-4000-8000-000000000001"},
	}, historyView{Now: now})
	got := out.String()
	for _, want := range []string{
		"claude · 01a26162-af5b  … waiting · only an out-of-date copy of this conversation is open (pid 4242); Continuum won't type into it",
		"claude · 01a26162-774b  … waiting · it is open somewhere Continuum can't type",
		"claude · 5e551011       · cancelled by you",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"90m":              now.Add(-90 * time.Minute),
		"12h":              now.Add(-12 * time.Hour),
		"3d":               now.AddDate(0, 0, -3),
		"1w":               now.AddDate(0, 0, -7),
		"today":            time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC),
		"Yesterday":        time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
		"2026-12-01":       time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		"2026-12-01 08:15": time.Date(2026, 12, 1, 8, 15, 0, 0, time.UTC),
	} {
		got, err := parseSince(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("%q: %v %v, want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "soon", "-3h", "3x"} {
		if _, err := parseSince(bad, now); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestHistoryClock(t *testing.T) {
	ref := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	for want, t2 := range map[string]time.Time{
		"18:40":            ref.Add(9*time.Hour + 40*time.Minute),
		"Thu 18:40":        time.Date(2026, 12, 17, 18, 40, 0, 0, time.UTC),
		"Sat 2 Jan 06:34":  time.Date(2027, 1, 2, 6, 34, 0, 0, time.UTC),
		"Fri 06:34":        time.Date(2026, 12, 18, 6, 34, 0, 0, time.UTC),
		"Sat 19 Dec 06:34": time.Date(2026, 12, 19, 6, 34, 0, 0, time.UTC),
	} {
		if got := histClock(t2, ref); got != want {
			t.Errorf("%v: %q, want %q", t2, got, want)
		}
	}
}
