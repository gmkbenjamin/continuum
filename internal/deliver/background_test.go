//go:build !windows

package deliver

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/rules"
)

func agentClosed(*rules.Harness) (string, bool, bool) { return "", false, true }

// A closed session is not continued through the agent's own command while
// the agent is not open anywhere, unless background resumes are on or the
// user asked for this resume.
func TestBackgroundResumesAreOffByDefault(t *testing.T) {
	t.Setenv("CONTINUUM_HOME", t.TempDir())
	r, _ := rules.Load("")
	dir := t.TempDir()
	claude, calls := fakeAgent(t, dir, "claude", "--bg --resume --print")
	job := func() *core.Job { return &core.Job{Harness: "claude", SessionID: "sess-1", Cwd: dir} }
	base := Options{
		Rules: r, Paths: core.Paths{Home: dir, Wrappers: filepath.Join(dir, "wrappers")},
		Config: core.Config{Binaries: map[string]string{"claude": claude}}, Prompt: "continue",
		Strategies: []string{"wrapper", "multiplexer", "native"}, Live: closed, AgentRunning: agentClosed,
	}

	_, err := Deliver(base, job())
	if !errors.Is(err, ErrAgentNotRunning) || !errors.Is(err, ErrNoRoute) || errors.Is(err, ErrGone) {
		t.Fatalf("closed agent, default settings: want ErrAgentNotRunning (not gone), got %v", err)
	}
	if !strings.Contains(err.Error(), "Claude Code is not open") {
		t.Fatalf("the reason should name the agent: %v", err)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Fatal("claude must not be run while it is not open and background resumes are off")
	}

	on := true
	o := base
	o.Config.BackgroundResumes = &on
	if res, err := Deliver(o, job()); err != nil || res.Via != "claude-bg-resume" {
		t.Fatalf("background_resumes=true: want claude-bg-resume, got %+v, %v", res, err)
	}

	asked := job()
	asked.BackgroundOK = true
	if res, err := Deliver(base, asked); err != nil || res.Via != "claude-bg-resume" {
		t.Fatalf("resume-now: want claude-bg-resume, got %+v, %v", res, err)
	}

	o = base
	o.AgentRunning = func(*rules.Harness) (string, bool, bool) { return "Claude Code (pid 7)", true, true }
	if res, err := Deliver(o, job()); err != nil || res.Via != "claude-bg-resume" {
		t.Fatalf("agent open elsewhere: want claude-bg-resume, got %+v, %v", res, err)
	}

	// Nothing could be inspected: the resume is not held for a guess.
	o = base
	o.AgentRunning = func(*rules.Harness) (string, bool, bool) { return "", false, false }
	if res, err := Deliver(o, job()); err != nil || res.Via != "claude-bg-resume" {
		t.Fatalf("unknown: want claude-bg-resume, got %+v, %v", res, err)
	}

	// A dry run reports the hold too, rather than a resume that won't happen.
	o = base
	o.DryRun = true
	if _, err := Deliver(o, job()); !errors.Is(err, ErrAgentNotRunning) {
		t.Fatalf("dry run: want ErrAgentNotRunning, got %v", err)
	}
}

// An agent with no command of its own to continue a closed session is still
// reported gone: there is nothing to wait for.
func TestBackgroundHoldNeedsANativeRoute(t *testing.T) {
	r, _ := rules.Load("")
	dir := t.TempDir()
	o := Options{
		Rules: r, Paths: core.Paths{Home: dir, Wrappers: filepath.Join(dir, "wrappers")},
		Prompt: "continue", Strategies: []string{"wrapper", "multiplexer", "native"},
		Live: closed, AgentRunning: agentClosed,
	}
	_, err := Deliver(o, &core.Job{Harness: "gemini", SessionID: "sess-1", Cwd: dir})
	if errors.Is(err, ErrAgentNotRunning) || !errors.Is(err, ErrGone) {
		t.Fatalf("no native route: want ErrGone without a hold, got %v", err)
	}
}
