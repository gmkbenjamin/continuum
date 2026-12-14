package rules

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func load(t *testing.T) *Rules {
	t.Helper()
	r, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A built-in list command runs during monitoring, so every entry must be a
// reviewed metadata command that cannot start a model turn.
func TestBuiltInSessionListCommands(t *testing.T) {
	r := load(t)
	for _, name := range r.HarnessNames() {
		ls := r.Harness(name).LiveSessions
		if ls == nil || len(ls.Command) == 0 {
			continue
		}
		var command []string
		switch name {
		case "claude":
			command = []string{"{bin}", "agents", "--json"}
		case "muse":
			command = []string{"env", "MUSE_NO_AUTO_UPDATE=1", "{bin}", "sessions", "--json"}
		default:
			t.Fatalf("%s has an unreviewed monitoring command %v", name, ls.Command)
		}
		if !slices.Equal(command, ls.Command) || !slices.Contains(ls.RequiresHelp, command[len(command)-2]) {
			t.Errorf("%s monitoring command %v, help gates %v", name, ls.Command, ls.RequiresHelp)
		}
	}
}

func TestClassifyKnownMessages(t *testing.T) {
	r := load(t)
	cases := []struct{ harness, text, kind string }{
		{"claude", "You've hit your session limit · resets 10am (Australia/Sydney)", "usage_limit"},
		{"claude", "You’ve hit your weekly limit · resets Nov 14, 6pm", "usage_limit"},
		{"claude", "You've hit your 5-hour limit · resets 11pm (Australia/Sydney)", "usage_limit"},
		{"claude", "You've hit your Opus 4.5 limit · resets 6pm", "usage_limit"},
		{"claude", "You've hit your stride. The rate limit docs say", ""},
		{"claude", "You've hit your Opus limit · resets 6pm", "usage_limit"},
		{"claude", "Claude usage limit reached. Your limit will reset at 5pm.", "usage_limit"},
		{"claude", "  ⎿  API Error: 529 {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\"}}", "transient"},
		{"codex", "■ You've hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), or try again at 5:53 PM.", "usage_limit"},
		{"codex", "error: usage_limit_exceeded", "usage_limit"},
		{"codex", "■ rate limit exceeded: Your requests to gpt-6.2-astra for gpt-6.2-astra in australiaeast have exceeded token rate limit.", "transient"},
		{"codex", "■ rate limit exceeded: Your requests to gpt-6.2-astra\n  have exceeded token rate limit.", "transient"},
		{"codex", "Automatic approval review failed: rate limit exceeded: Your requests exceeded token rate limit.", ""},
		{"codex", "› rate limit exceeded: what does this mean?", ""},
		{"generic", "Error: rate limit exceeded, quota resets in 10 minutes", "usage_limit"},
		{"generic", "Quota reached. Resets in 1h5m.", "usage_limit"},
	}
	for _, c := range cases {
		m := r.Harness(c.harness).Classify(c.text, 40)
		if c.kind == "" { // must not match
			if m != nil {
				t.Errorf("%s: Classify(%q) = %+v, want no match", c.harness, c.text, m)
			}
			continue
		}
		if m == nil || m.Kind != c.kind {
			t.Errorf("%s: Classify(%q) = %+v, want %s", c.harness, c.text, m, c.kind)
		}
	}
}

func TestClassifyOnlyLooksAtTheBottom(t *testing.T) {
	r := load(t)
	h := r.Harness("claude")
	// The agent discussed limits long ago; the screen now shows normal work.
	var b strings.Builder
	b.WriteString("Earlier we saw: You've hit your session limit · resets 10am\n")
	for i := 0; i < 60; i++ {
		b.WriteString("● Editing file number something\n")
	}
	if m := h.Classify(b.String(), 40); m != nil {
		t.Fatalf("matched old text: %+v", m)
	}
}

func TestNoFalsePositives(t *testing.T) {
	r := load(t)
	for _, name := range r.HarnessNames() {
		h := r.Harness(name)
		for _, s := range []string{
			"● I'll add rate limiting to the API handler.",
			"Tests passed: 42",
			"Your claude.ai usage limit has reset. Continue the task you were working on.",
			"> continue",
			"> has it been keep trying to continue sessions even though usage limit hit? check logs, if no logs, implement debug/diagnostic logs.",
			"❯ did we hit the rate limit?",
		} {
			if m := h.Classify(s, 40); m != nil {
				t.Errorf("%s matched %q as %s", name, s, m.Kind)
			}
		}
	}
}

func TestNeverResumeAndNative(t *testing.T) {
	r := load(t)
	c := r.Harness("claude")
	if !c.NeverResume("You're out of usage credits · add funds to continue") {
		t.Error("out of credits should need the user")
	}
	if c.NeverResume("You've hit your session limit · resets 10am") {
		t.Error("ordinary limit should not need the user")
	}
	if !c.NativeWaiting("Usage limit reached · continuing automatically at 10:00 · esc to cancel") {
		t.Error("native wait not recognised")
	}
	if !c.NativeGaveUp("Claude Code exited during the wait, so the task will not resume on its own when the usage limit resets") {
		t.Error("native give-up not recognised")
	}
}

func TestProcessNames(t *testing.T) {
	r := load(t)
	if !r.Harness("claude").IsHarnessProcess("claude") || !r.Harness("codex").IsHarnessProcess(`C:\bin\codex.exe`) {
		t.Error("process names not matched")
	}
	if !r.Harness("claude").IsHarnessProcess("2.1.322") {
		t.Error("tmux reports the native Claude Code binary by its version")
	}
	if r.Harness("codex").IsHarnessProcess("2.1.322") {
		t.Error("version-named binary is not codex")
	}
	if r.Harness("claude").IsHarnessProcess("zsh") {
		t.Error("zsh is not claude")
	}
}

func TestOverrideMerge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rules.json")
	override := `{
	  "defaults": {"delay_after_reset_seconds": 5},
	  "harnesses": {
	    "claude": {"resume_prompt": "keep going"},
	    "aider": {"display_name": "Aider", "process_names": ["aider"],
	              "patterns": [{"kind": "usage_limit", "regex": "(?i)quota gone"}]}
	  },
	  "multiplexers": {"kitty": null}
	}`
	if err := os.WriteFile(path, []byte(override), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if r.Defaults.DelayAfterResetSeconds != 5 || r.Defaults.MaxAttempts != 8 {
		t.Errorf("defaults not merged: %+v", r.Defaults)
	}
	c := r.Harness("claude")
	if c.ResumePrompt != "keep going" || len(c.Patterns) == 0 {
		t.Errorf("claude not merged: prompt=%q patterns=%d", c.ResumePrompt, len(c.Patterns))
	}
	if m := r.Harness("aider").Classify("Error: quota gone", 10); m == nil {
		t.Error("new harness from override not used")
	}
	if _, ok := r.Multiplexers["kitty"]; ok {
		t.Error("null should remove a multiplexer")
	}
}

func TestBrokenOverrideFallsBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rules.json")
	os.WriteFile(path, []byte(`{"harnesses": {"claude": {"patterns": [{"kind":"usage_limit","regex":"(unclosed"}]}}}`), 0o600)
	r, err := Load(path)
	if err == nil {
		t.Fatal("expected a warning")
	}
	if r == nil || r.Harness("claude").Classify("You've hit your session limit", 5) == nil {
		t.Fatal("built-in rules should still work")
	}
}

func TestBlockingDialog(t *testing.T) {
	r := load(t)
	blocked := map[string]string{
		"codex update menu": `  Update available · 0.167.0 → 0.167.1
  › 1. Update now (runs ` + "`sh -c ...`" + `)
    2. Skip
    3. Skip until next version
  enter continue · esc skip`,
		"claude approval": ` Bash command
   rm -rf build
 Do you want to proceed?
 ❯ 1. Yes
   2. Yes, and don't ask again for rm commands
   3. No, and tell Claude what to do differently (esc)`,
		"claude trust": ` Do you trust the files in this folder?
 ❯ 1. Yes, proceed
   2. No, exit`,
		"codex approval": `  Allow command?
  $ git push --force
  › 1. Yes (y)
    2. No (n)`,
		"shell confirm": `Overwrite existing file? [y/N]`,
		"claude model picker": ` Select model
   Switch between Claude models. Applies to this session and future Claude Code sessions.

   1. Default (recommended)   Opus 5.5 · Most capable for complex work
   2. Sonnet                  Sonnet 5.5 · Best for everyday tasks
 ❯ 3. Haiku                   Haiku 5.5 · Fastest for quick answers

 Enter to confirm · Esc to exit`,
		"picker with only its footer showing": ` ❯ Dark mode
   Light mode
 ↑/↓ to navigate · Enter to select`,
	}
	for name, screen := range blocked {
		if r.BlockingDialog(screen) == "" {
			t.Errorf("%s: dialog not detected", name)
		}
	}
	idle := map[string]string{
		"claude idle after limit": `● I'll refactor the parser next.
  ⎿  You've hit your session limit · resets 10am (Australia/Sydney)
╭──────────────────────────────────────────────────────────────╮
│ ❯ Try "write a test for <filepath>"                            │
╰──────────────────────────────────────────────────────────────╯
  ⏵⏵ auto mode on (shift+tab to cycle)`,
		"codex idle after limit": `■ You've hit your usage limit. Try again at 5:53 PM.

› Ask Codex to do anything

  100% context left · ? for shortcuts`,
		// A prompt someone typed that starts with a number isn't a menu
		// (a "1." one is taken for one: menus show only their first option
		// while they draw).
		"claude prompt echo with a number": `❯ 3. fix the login bug

⏺ Fixed: the session cookie now outlives the redirect.

╭──────────────────────────────────────────────────────────────╮
│ >                                                              │
╰──────────────────────────────────────────────────────────────╯`,
		"codex prompt echo with a number": `› 2) rerun the tests

• All 42 tests pass.

› Ask Codex to do anything`,
	}
	for name, screen := range idle {
		if d := r.BlockingDialog(screen); d != "" {
			t.Errorf("%s: false dialog %q", name, d)
		}
	}
}

// A menu without numbers, or with the cursor off the first option, is only
// recognisable across lines; a reply that answers numbered questions with
// yes and no is not a menu.
func TestBlockingDialogAcrossLines(t *testing.T) {
	r := load(t)
	for name, screen := range map[string]string{
		"yes/no menu":        " Apply the patch?\n ❯ Yes\n   No",
		"cursor on option 2": "   1. Yes\n ❯ 2. No, keep it",
		"redrawn, wrapper":   "\n\n  › Yes, continue\n\n    No, stop\n",
		"cursor on option 3": "   1. Yes\n   2. Yes, always\n ❯ 3. No",
	} {
		if r.BlockingDialog(screen) == "" || r.BlockingDialogAnywhere(screen) == "" {
			t.Errorf("%s: menu not detected", name)
		}
	}
	reply := "Answers:\n1. Yes, the cache is per user.\n2. No, it is never shared.\n╭───╮\n│ > │\n╰───╯"
	if d := r.BlockingDialog(reply); d != "" {
		t.Errorf("a reply answering yes and no: false dialog %q", d)
	}
}

func TestTokenSafetyRuleGuards(t *testing.T) {
	r := load(t)
	// Claude and Codex must inherit common billing/auth/context-limit exclusions.
	for _, name := range []string{"claude", "codex"} {
		h := r.Harness(name)
		for _, msg := range []string{
			"Error: insufficient_quota",
			"billing_hard_limit_reached",
			"401 Unauthorized",
			"invalid api key",
			"maximum context length exceeded",
			"disk quota exceeded",
		} {
			if !h.NeverResume(msg) {
				t.Errorf("%s.NeverResume(%q) = false, want true", name, msg)
			}
		}
	}
	// Unknown stop_failure errors must not blindly retry as transient.
	for _, name := range []string{"claude", "grok", "muse"} {
		if k := r.Harness(name).StopFailureKinds["unknown"]; k != "" {
			t.Errorf("%s StopFailureKinds[unknown] = %q, want empty", name, k)
		}
	}
	// Regex inline flags/escapes must not make a bare ">" count as a strong UI marker.
	if r.Harness("kiro").HasStrongUIMarker("> ") {
		t.Errorf("kiro bare '>' prompt counted as strong UI marker")
	}
	// Gemini API per-minute 429 boilerplate ("check your plan and billing details")
	// and "billing period" phrases are rate limits, not billing lockouts.
	ag := r.Harness("antigravity")
	perMin429 := "Error 429, Message: You exceeded your current quota, please check your plan and billing details. Generate content input tokens per minute limit exceeded on Tier 1. Please retry in 10.4s. retryDelay:10s"
	if ag.NeverResume(perMin429) {
		t.Errorf("per-minute API 429 with retryDelay falsely flagged NeverResume")
	}
	if r.Harness("cursor").NeverResume("You've hit your usage limit for this billing period") {
		t.Errorf("billing period phrase falsely flagged NeverResume")
	}
	// Zero-limit billing error (no paid tier / limit: 0) must still flag NeverResume.
	zeroLimit := "Error 429, Message: You exceeded your current quota, please check your plan and billing details. limit: 0, retryDelay:10s"
	if !ag.NeverResume(zeroLimit) {
		t.Errorf("zero-limit billing error must flag NeverResume")
	}
	zeroJSON := `{"message":"You exceeded your current quota, please check your plan and billing details.","quotaValue":"0","retryDelay":"10s"}`
	if !ag.NeverResume(zeroJSON) {
		t.Errorf("JSON zero-quota billing error must flag NeverResume")
	}
	// JSON-quoted retryDelay with non-zero limit and spend-based billing history
	// rate limits must NOT be flagged NeverResume, nor should repo paths named "billing".
	jsonPerMin := `{"message":"You exceeded your current quota, please check your plan and billing details.","quotaValue":"2000000","retryDelay":"10.4s"}`
	if ag.NeverResume(jsonPerMin) {
		t.Errorf("JSON per-minute 429 with non-zero quotaValue falsely flagged NeverResume")
	}
	spendRate := "Error 429, Message: You exceeded your spend-based rate limit. Your spending rate has exceeded the allowed limit for your account's billing history and tier. Please reduce the rate of your requests or wait before retrying."
	if ag.NeverResume(spendRate) {
		t.Errorf("spend-based rate limit mentioning billing history falsely flagged NeverResume")
	}
	repoPath := "~/projects/billing\nYou've hit your usage limit · resets 5pm"
	if r.Harness("claude").NeverResume(repoPath) {
		t.Errorf("terminal path ~/projects/billing falsely flagged NeverResume")
	}
}

// Where the cursor is tells a sent message from the input box only for agents
// seen to keep it in the box.
func TestCursorAtInputIsPerAgent(t *testing.T) {
	r, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	for name, h := range r.Harnesses {
		if want := name == "claude" || name == "codex"; h.CursorAtInput != want {
			t.Errorf("%s: cursor_at_input = %t, want %t", name, h.CursorAtInput, want)
		}
	}
}

// The hint an agent shows in its empty input box isn't a draft.
func TestInputPlaceholders(t *testing.T) {
	r := load(t)
	for _, c := range []struct {
		harness, text string
		want          bool
	}{
		{"claude", `Try "write a test for <filepath>"`, true},
		{"claude", "Try harder next time", false},
		{"codex", "Ask Codex to do anything", true},
		{"codex", "Implement {feature}", true},
		{"codex", "Ask Codex to do anything and more", false},
		{"gemini", "Type your message or @path/to/file", true},
		{"grok", "Ask Codex to do anything", false},
	} {
		if got := r.Harness(c.harness).Placeholder(c.text); got != c.want {
			t.Errorf("%s %q: %v, want %v", c.harness, c.text, got, c.want)
		}
	}
}
