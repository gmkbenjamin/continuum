package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/hooks"
	"github.com/continuum-dev/continuum/internal/live"
	"github.com/continuum-dev/continuum/internal/mux"
	"github.com/continuum-dev/continuum/internal/proc"
	"github.com/continuum-dev/continuum/internal/store"
)

func TestUpdateRemovedOurHooksTheyComeBack(t *testing.T) {
	h := setup(t)
	bin := filepath.Join(t.TempDir(), "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' 'Commands:' '  attach' '  agents' 'Options:' '  --bg' '  --resume' '  --print'\n"), 0o755)
	cfg := `{"claude_home": ` + jsonStr(h.claude) + `, "codex_home": ` + jsonStr(h.codex) + `, "binaries": {"claude": ` + jsonStr(bin) + `}, "scan_panes": false}`
	os.WriteFile(h.d.Paths.Config, []byte(cfg), 0o600)
	h.d.reload()
	var notes []string
	h.d.NotifyFn = func(title, body string) { notes = append(notes, title+": "+body) }
	h.d.Compat = LoadCompat(h.d.Paths)

	settings := filepath.Join(h.claude, "settings.json")
	os.WriteFile(settings, []byte(`{"theme": "dark"}`), 0o600) // an update rewrote it
	rec, _ := json.Marshal(Install{Bin: "/opt/continuum", Hooks: []string{"claude"}})
	os.WriteFile(InstallPath(h.d.Paths), rec, 0o600)

	h.d.checkCompat(true)
	var target hooks.Target
	for _, tg := range hooks.Targets(h.d.Config) {
		if tg.Harness == "claude" {
			target = tg
		}
	}
	if ok, why := hooks.Installed(target); !ok {
		t.Fatalf("hooks not restored: %s", why)
	}
	data, _ := os.ReadFile(settings)
	if !strings.Contains(string(data), `"theme": "dark"`) {
		t.Fatalf("other settings lost:\n%s", data)
	}
	if len(notes) == 0 || !strings.Contains(notes[0], "re-added its hooks") {
		t.Fatalf("user not told: %v", notes)
	}
	// Nothing changed since: no repeat work or notifications.
	notes = nil
	h.d.checkCompat(false)
	if len(notes) != 0 {
		t.Fatalf("repeated: %v", notes)
	}
}

// An agent turned off with `continuum agents` keeps its folder to itself:
// the daemon doesn't put its hooks back, nor tell about it.
func TestHooksOfAnAgentThatIsOffStayOut(t *testing.T) {
	h := setup(t)
	bin := filepath.Join(t.TempDir(), "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	cfg := `{"claude_home": ` + jsonStr(h.claude) + `, "codex_home": ` + jsonStr(h.codex) + `, "binaries": {"claude": ` + jsonStr(bin) + `}, "scan_panes": false, "harnesses": {"*": false}}`
	os.WriteFile(h.d.Paths.Config, []byte(cfg), 0o600)
	h.d.reload()
	var notes []string
	h.d.NotifyFn = func(title, body string) { notes = append(notes, title+": "+body) }
	h.d.Compat = LoadCompat(h.d.Paths)
	settings := filepath.Join(h.claude, "settings.json")
	os.WriteFile(settings, []byte(`{"theme": "dark"}`), 0o600)
	rec, _ := json.Marshal(Install{Bin: "/opt/continuum", Hooks: []string{"claude"}})
	os.WriteFile(InstallPath(h.d.Paths), rec, 0o600)

	h.d.checkCompat(true)
	if data, _ := os.ReadFile(settings); string(data) != `{"theme": "dark"}` || len(notes) != 0 {
		t.Fatalf("touched an agent that is off: %s, %v", data, notes)
	}
}

func TestLearnsThatClaudesListCoversDesktop(t *testing.T) {
	h := setup(t)
	h.d.Compat = LoadCompat(h.d.Paths)
	ch := h.d.Rules.Harness("claude")
	if h.d.trustRegistry(ch)["Claude Desktop"] {
		t.Fatal("trusted before anything was seen")
	}
	reg := filepath.Join(h.claude, "sessions")
	os.MkdirAll(reg, 0o700)
	entry := `{"pid":` + itoa(int64(os.Getpid())) + `,"sessionId":"d1","entrypoint":"claude-desktop","version":"9.9.9","kind":"interactive"}`
	os.WriteFile(filepath.Join(reg, "1.json"), []byte(entry), 0o600)
	h.d.observeDesktop()
	dc := h.d.Compat.Desktop["Claude Desktop"]
	if dc == nil || dc.CoveredVersion == "" {
		t.Fatalf("not learned: %+v", dc)
	}
	// Trusted for the version it was seen with (or, without a version
	// folder to compare, for two weeks).
	if bundledVersion(ch.DesktopApps[0], h.d.homes()) == dc.CoveredVersion || bundledVersion(ch.DesktopApps[0], h.d.homes()) == "" {
		if !h.d.trustRegistry(ch)["Claude Desktop"] {
			t.Fatal("not trusted after being seen")
		}
	}
	// The app updates to a version not yet seen: distrust until seen again.
	dc.CoveredVersion = "0.0.1"
	if cur := bundledVersion(ch.DesktopApps[0], h.d.homes()); cur != "" && h.d.trustRegistry(ch)["Claude Desktop"] {
		t.Fatal("still trusted after the app updated")
	}
}

// The daemon never runs a command of an agent that is turned off, not even
// to see whether it is open.
func TestAgentThatIsOffIsNeverRun(t *testing.T) {
	h := setup(t)
	os.WriteFile(h.d.Paths.Config, []byte(`{"harnesses": {"claude": false}, "scan_panes": false}`), 0o600)
	h.d.reload()
	ran := false
	h.d.liveFinder = &live.Finder{
		Run:   func(time.Duration, ...string) (string, error) { ran = true; return "[]", nil },
		Procs: func() ([]proc.Process, error) { ran = true; return nil, nil },
	}
	if _, running, checked := h.d.agentRunning(h.d.Rules.Harness("claude")); running || checked || ran {
		t.Fatalf("looked at an agent that is off: running=%v checked=%v ran=%v", running, checked, ran)
	}
	// Not for a session of it seen just now, nor one with a resume waiting.
	h.d.Sessions["claude:recent"] = &store.Session{Harness: "claude", SessionID: "recent", Cwd: "/w", LastSeen: h.now}
	j := &core.Job{Harness: "claude", SessionID: "recent", Cwd: "/w"}
	if h.d.liveState(j) != nil || LiveState(h.d.Paths, h.d.Config, h.d.Rules, j) != nil || ran {
		t.Fatalf("asked an agent that is off whether its session is open (ran=%v)", ran)
	}
	snap := buildSnapshot(h.d.Paths, h.d.Config, h.d.Rules, h.d.Sessions, h.d.Jobs, h.d.Instances, h.d.Compat, h.now, h.d.liveFinder)
	if ran {
		t.Fatal("the session list ran an agent that is off")
	}
	for _, s := range snap.Sessions {
		if s.Harness == "claude" && s.Checked {
			t.Fatalf("checked a session of an agent that is off: %+v", s)
		}
	}
	if _, err := deliver.Binary(h.d.Config, h.d.Rules.Harness("claude")); err != deliver.ErrTurnedOff {
		t.Fatalf("Binary of an agent that is off: %v", err)
	}
}

// A pane running an agent that is off is that agent's, and left alone, not
// taken for an unknown agent ("generic") and typed into.
func TestPaneOfAnAgentThatIsOffIsNotGeneric(t *testing.T) {
	h := setup(t)
	pane := func(cmd string) mux.Pane {
		return mux.Pane{Location: &core.Location{Kind: "tmux", Target: "%1"}, Command: cmd}
	}
	name := func(cmd string) string {
		if g := h.d.paneHarness(pane(cmd)); g != nil {
			return g.Name
		}
		return ""
	}
	// `agent` is Cursor's command, and the name of other agents too.
	if got := name("agent") + "," + name("gemini"); got != "generic,gemini" {
		t.Fatalf("all on: %s", got)
	}
	os.WriteFile(h.d.Paths.Config, []byte(`{"harnesses": {"cursor": false, "gemini": false}, "scan_panes": false}`), 0o600)
	h.d.reload()
	if got := name("agent") + "," + name("gemini"); got != "," {
		t.Fatalf("panes of agents that are off taken for: %s", got)
	}
}
