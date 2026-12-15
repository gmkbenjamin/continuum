package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/daemon"
	"github.com/continuum-dev/continuum/internal/hooks"
	"github.com/continuum-dev/continuum/internal/rules"
)

func TestResolveAgentByNameOrCommand(t *testing.T) {
	r, err := rules.Load("")
	if err != nil {
		t.Fatal(err)
	}
	for typed, want := range map[string]string{
		"claude": "claude", "Codex": "codex", "agy": "antigravity", "antigravity": "antigravity",
		"cursor-agent": "cursor", "agent": "cursor", "kilo": "kilocode", "kilocode": "kilocode",
		"Claude Code": "claude", "acli": "rovodev", "cn": "continue", "generic": "generic",
	} {
		if got, ok := resolveAgent(r, typed); !ok || got != want {
			t.Errorf("%q: got %q (%v), want %q", typed, got, ok, want)
		}
	}
	for _, bad := range []string{"", "*", "nope"} {
		if got, ok := resolveAgent(r, bad); ok {
			t.Errorf("%q resolved to %q", bad, got)
		}
	}
	names, err := resolveAgents(r, []string{"claude,agy", "codex", "claude"})
	if err != nil || strings.Join(names, " ") != "claude antigravity codex" {
		t.Fatalf("got %v, %v", names, err)
	}
	if _, err := resolveAgents(r, []string{"claude", "nope"}); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("unknown agent not reported: %v", err)
	}
}

func TestHarnessEnabledDefault(t *testing.T) {
	for _, c := range []struct {
		m                    map[string]bool
		claude, codex, other bool
	}{
		{nil, true, true, true},
		{map[string]bool{"codex": false}, true, false, true},
		{map[string]bool{"*": false, "claude": true}, true, false, false},
		{map[string]bool{"*": true, "codex": false}, true, false, true},
	} {
		cfg := core.Config{Harnesses: c.m}
		if cfg.HarnessEnabled("claude") != c.claude || cfg.HarnessEnabled("codex") != c.codex || cfg.HarnessEnabled("aider") != c.other {
			t.Errorf("%v: claude=%v codex=%v aider=%v", c.m, cfg.HarnessEnabled("claude"), cfg.HarnessEnabled("codex"), cfg.HarnessEnabled("aider"))
		}
	}
	if (core.Config{Harnesses: map[string]bool{"*": false}}).AgentsChosen() != true || (core.Config{Harnesses: map[string]bool{"codex": false}}).AgentsChosen() {
		t.Fatal("AgentsChosen")
	}
	if got := normalizeAgents(map[string]bool{"*": true, "claude": true, "codex": false}); len(got) != 1 || got["codex"] {
		t.Fatalf("normalize: %v", got)
	}
	if got := normalizeAgents(map[string]bool{"claude": true}); got != nil {
		t.Fatalf("normalize: %v, want nil (every agent)", got)
	}
}

// `continuum agents only claude` leaves every other agent alone: Codex's
// hooks and skill come out of ~/.codex, and stay out across the record
// update and repairs; turning it back on puts them back.
func TestAgentsOnlyThenBack(t *testing.T) {
	home := sandboxHome(t)
	p := writeInstall(t, daemon.Install{Bin: "/x/continuum", Version: core.Version, Hooks: []string{"claude", "codex"}, NoSkill: false})
	cfg, _ := core.LoadConfig(p.Config)
	targets := map[string]hooks.Target{}
	for _, tg := range hooks.Targets(cfg) {
		targets[tg.Harness] = tg
	}
	for _, h := range []string{"claude", "codex"} {
		if _, err := hooks.Install(targets[h], "/x/continuum", false); err != nil {
			t.Fatal(err)
		}
	}
	codexSkill := filepath.Join(home, ".codex", "skills", "continuum")
	os.MkdirAll(codexSkill, 0o755)
	os.WriteFile(skillFile(codexSkill), []byte(skillHead+"x"), 0o644)
	installed := func(h string) bool { ok, _ := hooks.Installed(targets[h]); return ok }

	out := capture(t, func() {
		if err := cmdAgents([]string{"only", "claude"}); err != nil {
			t.Fatal(err)
		}
	})
	cfg, _ = core.LoadConfig(p.Config)
	if !cfg.HarnessEnabled("claude") || cfg.HarnessEnabled("codex") || cfg.HarnessEnabled("gemini") || cfg.HarnessEnabled("generic") {
		t.Fatalf("only claude: %v", cfg.Harnesses)
	}
	if !strings.Contains(out, "only Claude Code") || !strings.Contains(out, "removed Continuum's hooks from ~/.codex/hooks.json") {
		t.Fatalf("output:\n%s", out)
	}
	if installed("codex") || !installed("claude") {
		t.Fatalf("hooks: codex %v, claude %v", installed("codex"), installed("claude"))
	}
	if ourSkill(codexSkill) {
		t.Fatal("Codex still has the skill")
	}
	if rec, _ := daemon.LoadInstall(p); strings.Join(rec.Hooks, ",") != "claude" {
		t.Fatalf("install record still lists %v", rec.Hooks)
	}
	// The install plan (update) leaves Codex out, and doesn't add it back.
	r, _ := rules.Load("")
	for _, it := range installPlanItems(installOptions{Update: true}, p, cfg, r) {
		if it.What == "Codex hooks" {
			t.Fatalf("update would touch Codex: %+v", it)
		}
	}
	if s := capture(t, func() { cmdAgents(nil) }); !strings.Contains(s, "✗ Codex (codex") || !strings.Contains(s, "✓ Claude Code (claude)") {
		t.Fatalf("list:\n%s", s)
	}

	// Back on, by name: hooks return and the record lists it again.
	out = capture(t, func() {
		if err := cmdAgents([]string{"on", "codex"}); err != nil {
			t.Fatal(err)
		}
	})
	if !installed("codex") || !strings.Contains(out, "added Continuum's hooks to ~/.codex/hooks.json") {
		t.Fatalf("codex not back:\n%s", out)
	}
	if rec, _ := daemon.LoadInstall(p); !containsString(rec.Hooks, "codex") {
		t.Fatalf("record: %v", rec.Hooks)
	}
	// Off by command name, then every agent again.
	capture(t, func() { cmdAgents([]string{"off", "codex"}) })
	if installed("codex") {
		t.Fatal("codex hooks kept after off")
	}
	capture(t, func() { cmdAgents([]string{"all"}) })
	data, _ := os.ReadFile(p.Config)
	if strings.Contains(string(data), "harnesses") || !installed("codex") {
		t.Fatalf("all: codex hooks %v, config %s", installed("codex"), data)
	}
	if err := cmdAgents([]string{"only"}); err == nil {
		t.Fatal("only with no agent accepted")
	}
	if err := cmdAgents([]string{"off", "nope"}); err == nil {
		t.Fatal("unknown agent accepted")
	}
}

// An earlier install hooked Codex; with Codex off, install and update plan
// to take those hooks out, and --agents chooses at install time.
func TestInstallLeavesAgentsThatAreOffAlone(t *testing.T) {
	sandboxHome(t)
	p := core.GetPaths()
	cfg, _ := core.LoadConfig(p.Config)
	for _, tg := range hooks.Targets(cfg) {
		if tg.Harness == "codex" {
			hooks.Install(tg, "/x/continuum", false)
		}
	}
	r, _ := rules.Load("")
	o := installOptions{Agents: []string{"claude"}}
	cfg, _, err := installSettings(p, o)
	if err != nil {
		t.Fatal(err)
	}
	m := whats(installPlanItems(o, p, cfg, r))
	if it, ok := m["Codex hooks|~/.codex/hooks.json"]; !ok || !strings.Contains(it.Purpose, "removes Continuum's hooks") {
		t.Fatalf("plan for codex: %+v (have %v)", it, keys(m))
	}
	if _, ok := m["Claude Code hooks|~/.claude/settings.json"]; !ok {
		t.Fatalf("plan lost claude: %v", keys(m))
	}
	if footer := strings.Join(installFooterFor(cfg, r), "\n"); !strings.Contains(footer, "only Claude Code") {
		t.Fatalf("footer: %s", footer)
	}
}

// Nothing of Continuum's reaches an agent that is turned off: no message is
// typed into its sessions (nor its resume command run for one), and
// `continuum run` starts it on its own, not as Continuum's child.
func TestAgentThatIsOffIsLeftAlone(t *testing.T) {
	calls := fakeSend(t, nil, ok)
	p := core.GetPaths()
	setConfigKey(p, "harnesses", map[string]bool{"*": false, "codex": true})
	code, err := cmdSend([]string{"api-refactor", "hello"})
	if err == nil || code != 1 || !strings.Contains(err.Error(), "turned off") || len(*calls) != 0 {
		t.Fatalf("code=%d err=%v calls=%d", code, err, len(*calls))
	}
	if name, off := harnessOff("", []string{"gemini", "-m", "x"}); !off || name != "gemini" {
		t.Fatalf("gemini: %q %v", name, off)
	}
	if _, off := harnessOff("", []string{"codex"}); off {
		t.Fatal("codex is on")
	}
	if wantWrap("", []string{"gemini"}) {
		t.Fatal("the shell hook would wrap gemini")
	}
	// A terminal opened before runs it directly: the shell hook checks for
	// a file named after the agent.
	syncAgentsOff(p)
	exists := func(name string) bool { _, err := os.Stat(filepath.Join(p.AgentsOff(), name)); return err == nil }
	if !exists("gemini") || !exists("antigravity") || exists("codex") {
		t.Fatal("agents-off doesn't list the agents that are off")
	}
	setConfigKey(p, "harnesses", nil)
	syncAgentsOff(p)
	if exists("gemini") {
		t.Fatal("agents-off still lists gemini, turned on again")
	}
	for _, sh := range []string{"zsh", "fish", "pwsh"} {
		out, _ := shellFunctions(sh, "/x/continuum", []hookAgent{{"gemini", "gemini"}})
		if !strings.Contains(out, p.AgentsOff()) || !strings.Contains(out, "__continuum_off") {
			t.Fatalf("%s hook doesn't check agents-off:\n%s", sh, out)
		}
	}
}
