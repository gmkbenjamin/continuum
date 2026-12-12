package rules

import "testing"

func TestBankedResetHint(t *testing.T) {
	r, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		agent, screen, want string
	}{
		{"claude", "You've hit your weekly limit · resets Thu 6pm\n/limit-reset to use your banked reset · 1 left · use by Oct 22\n", "/limit-reset to use your banked reset · 1 left · use by Oct 22"},
		{"claude", "  You've hit your limit\n  /limit-reset · 2 resets held · first expires Oct 22  \n", "/limit-reset · 2 resets held · first expires Oct 22"},
		// The weekly 5-hour refill is not a banked reset.
		{"claude", "/limit-reset to reset your 5-hour limit now · uses weekly limit · 1/week", ""},
		// What the user typed is never the agent's notice.
		{"claude", "❯ what does /limit-reset to use your banked reset mean?", ""},
		{"claude", "You've hit your weekly limit · resets Thu 6pm", ""},
		{"claude", "│ > tell me about /limit-reset to use your banked reset            │", ""},
		// Nor is the agent's reply, which may be about them.
		{"claude", "⏺ You can run /limit-reset to use your banked reset when you hit the limit", ""},
		{"claude", "  you can run /limit-reset to use your banked reset · 1 left", ""},
		// The notice on the limit's own line.
		{"claude", "You've hit your weekly limit · /limit-reset to use your banked reset · 1 left · use by Oct 22", "/limit-reset to use your banked reset · 1 left · use by Oct 22"},
		{"antigravity", "Gemini 3 Pro quota reached   1 banked reset available (expires Dec 20)", "1 banked reset available (expires Dec 20)"},
		{"antigravity", "  1. Use banked reset & retry  (uses 1 of 2)\n  2. Wait until quota resets", "Use banked reset & retry (uses 1 of 2)"},
		{"antigravity", "0 banked resets remaining", ""},
		{"antigravity", "Gemini 3 Pro quota reached   0 banked resets available", ""},
		{"antigravity", "You can pick Use banked reset & retry from the menu", ""},
		// No patterns for this agent: nothing is read off its screen.
		{"codex", "/limit-reset to use your banked reset · 1 left", ""},
	} {
		if got := r.Harness(c.agent).BankedResetHint(c.screen); got != c.want {
			t.Errorf("%s %q: got %q, want %q", c.agent, c.screen, got, c.want)
		}
	}
	var none *Harness
	if none.BankedResetHint("1 banked reset available") != "" {
		t.Error("nil harness")
	}
	for _, name := range []string{"claude", "codex", "antigravity"} {
		if r.Harness(name).BankedResetHow == "" {
			t.Errorf("%s: banked_reset_how is empty", name)
		}
	}
}
