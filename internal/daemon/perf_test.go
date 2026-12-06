package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/live"
	"github.com/continuum-dev/continuum/internal/proc"
	"github.com/continuum-dev/continuum/internal/sources"
	"github.com/continuum-dev/continuum/internal/store"
)

func TestBuildSnapshotCachesFinderAcrossManySessions(t *testing.T) {
	h := setup(t)
	d := h.d
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	d.Config.Binaries = map[string]string{"claude": bin}
	d.Config.Harnesses = map[string]bool{}
	for _, name := range d.Rules.HarnessNames() {
		d.Config.Harnesses[name] = name == "claude" || name == "codex"
	}

	// Populate 8 recent closed Claude sessions + 8 recent closed Codex sessions.
	for i := 0; i < 8; i++ {
		cid := fmt.Sprintf("claude-s-%d", i)
		d.Sessions["claude:"+cid] = &store.Session{
			Harness: "claude", SessionID: cid, Cwd: "/work/c", LastSeen: h.now.Add(-time.Duration(i) * time.Minute),
		}
		xid := fmt.Sprintf("codex-s-%d", i)
		d.Sessions["codex:"+xid] = &store.Session{
			Harness: "codex", SessionID: xid, Cwd: "/work/x", LastSeen: h.now.Add(-time.Duration(i) * time.Minute),
		}
	}

	var runCalls, helpCalls, procCalls, cwdCalls int
	finder := &live.Finder{
		Run: func(_ time.Duration, _ ...string) (string, error) {
			runCalls++
			return `[{"sessionId":"claude-open","kind":"interactive","status":"idle","pid":123}]`, nil
		},
		HelpOK: func(string, []string) bool {
			helpCalls++
			return true
		},
		Procs: func() ([]proc.Process, error) {
			procCalls++
			return []proc.Process{
				{PID: 500, Args: []string{"codex"}, Line: "codex"},
				{PID: 501, Args: []string{"codex"}, Line: "codex"},
			}, nil
		},
		Cwd: func(pid int) string {
			cwdCalls++
			return "/work/other"
		},
		Alive: func(int) bool { return false },
	}

	snap := buildSnapshot(d.Paths, d.Config, d.Rules, d.Sessions, d.Jobs, d.Instances, d.Compat, h.now, finder)
	if len(snap.Sessions) != 17 {
		t.Fatalf("expected 17 sessions (1 open + 16 recent), got %d", len(snap.Sessions))
	}
	if runCalls != 1 {
		t.Fatalf("expected claude live_sessions command to run once, got %d", runCalls)
	}
	if helpCalls != 1 {
		t.Fatalf("expected HelpOK called once, got %d", helpCalls)
	}
	if procCalls != 1 {
		t.Fatalf("expected Procs called once across all 16 sessions, got %d", procCalls)
	}
	if cwdCalls != 2 {
		t.Fatalf("expected Cwd called once per unique codex PID (2), got %d", cwdCalls)
	}
}

func TestBuildSnapshotSkipsProcsWhenAllWrappersClaimed(t *testing.T) {
	h := setup(t)
	d := h.d
	d.Config.Harnesses = map[string]bool{}
	for _, name := range d.Rules.HarnessNames() {
		d.Config.Harnesses[name] = name == "codex"
	}

	makeLiveWrapper(t, d.Paths, "w-claimed")
	if err := store.SaveJSON(filepath.Join(d.Paths.Wrappers, "w-claimed", "meta.json"), deliver.WrapperInfo{
		Harness: "codex", Cwd: "/work/app",
	}); err != nil {
		t.Fatal(err)
	}
	d.Instances["w-claimed"] = &store.Instance{ID: "w-claimed", Harness: "codex", ActiveSessionID: "s-active"}
	d.Sessions["codex:s-active"] = &store.Session{
		Harness: "codex", SessionID: "s-active", Cwd: "/work/app", LastSeen: h.now,
	}

	procCalls := 0
	finder := &live.Finder{
		Procs: func() ([]proc.Process, error) {
			procCalls++
			return nil, nil
		},
		Cwd:   func(int) string { return "" },
		Alive: func(int) bool { return true },
	}
	snap := buildSnapshot(d.Paths, d.Config, d.Rules, d.Sessions, d.Jobs, d.Instances, d.Compat, h.now, finder)
	if len(snap.Sessions) != 1 || !snap.Sessions[0].Open {
		t.Fatalf("expected bound open session, got %+v", snap.Sessions)
	}
	if procCalls != 0 {
		t.Fatalf("expected 0 Procs calls when all wrappers are claimed, got %d", procCalls)
	}
}

func TestIdleTickDoesNotDirtyOrRepublishSnapshot(t *testing.T) {
	h := setup(t)
	h.d.Config.Harnesses = map[string]bool{"claude": false, "codex": false, "antigravity": false}
	if err := store.SaveJSON(h.d.Paths.Config, h.d.Config); err != nil {
		t.Fatal(err)
	}
	h.d.PublishSnapshot = true

	// First tick baselines offsets and publishes initial snapshot (without touching jobs.json).
	h.d.Tick()
	snap1, ok := LoadSnapshot(h.d.Paths)
	if !ok {
		t.Fatal("expected initial snapshot on first tick")
	}
	offStat1, err := os.Stat(h.d.Paths.Offsets)
	if err != nil {
		t.Fatalf("expected offsets.json after baseline tick: %v", err)
	}
	if _, err := os.Stat(h.d.Paths.Jobs); !os.IsNotExist(err) {
		t.Fatalf("expected idle baseline tick not to write jobs.json, got err=%v", err)
	}

	// Advance time past 2*Poll() and past snapshot interval with no changes.
	h.now = h.now.Add(30 * time.Second)
	h.d.Tick()

	if h.d.dirty || h.d.offsetsDirty {
		t.Fatalf("idle tick left dirty=%v offsetsDirty=%v", h.d.dirty, h.d.offsetsDirty)
	}
	snap2, ok := LoadSnapshot(h.d.Paths)
	if !ok || !snap2.GeneratedAt.Equal(snap1.GeneratedAt) {
		t.Fatalf("idle tick unexpectedly republished snapshot: %v -> %v", snap1.GeneratedAt, snap2.GeneratedAt)
	}
	offStat2, err := os.Stat(h.d.Paths.Offsets)
	if err != nil {
		t.Fatal(err)
	}
	if !offStat2.ModTime().Equal(offStat1.ModTime()) {
		t.Fatalf("idle tick rewrote offsets.json needlessly")
	}
}

func TestAntigravityScanSkipsTranscriptFullAndSteps(t *testing.T) {
	root := filepath.Join(t.TempDir(), "brain")
	logsDir := filepath.Join(root, "conv-1", ".system_generated", "logs")
	stepsDir := filepath.Join(root, "conv-1", ".system_generated", "steps", "1")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stepsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	compact := filepath.Join(logsDir, "transcript.jsonl")
	full := filepath.Join(logsDir, "transcript_full.jsonl")
	stepFile := filepath.Join(stepsDir, "output.jsonl")

	if err := os.WriteFile(compact, []byte(`{"step_index":0,"type":"USER_INPUT"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(`{"step_index":0,"huge":"payload"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stepFile, []byte(`{"ignored":true}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tl := sources.NewTailer()
	scanned, changed := tl.ScanAntigravity(root, time.Now().Add(-time.Hour), time.Time{})
	if !changed {
		t.Fatal("expected changed=true on first scan")
	}
	if len(scanned) != 1 || len(scanned[compact]) != 1 {
		t.Fatalf("expected only transcript.jsonl to be scanned, got %v", scanned)
	}
	if _, bad := tl.Offsets[full]; bad {
		t.Fatal("ScanAntigravity must never read or track transcript_full.jsonl")
	}
	if _, bad := tl.Offsets[stepFile]; bad {
		t.Fatal("ScanAntigravity must never walk .system_generated/steps")
	}

	// Second scan with no new data reports changed=false.
	scanned2, changed2 := tl.ScanAntigravity(root, time.Now().Add(-time.Hour), time.Time{})
	if changed2 || len(scanned2) != 0 {
		t.Fatalf("expected no changes on idle rescan, got changed=%v len=%d", changed2, len(scanned2))
	}
}
