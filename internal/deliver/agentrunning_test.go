package deliver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/live"
	"github.com/continuum-dev/continuum/internal/proc"
	"github.com/continuum-dev/continuum/internal/rules"
)

// Tests never read this computer's processes: unless a test says otherwise,
// the agent counts as open.
func init() {
	SystemAgentRunning = func(core.Config, *rules.Harness) (string, bool, bool) { return "test", true, true }
}

func TestAgentRunning(t *testing.T) {
	r, _ := rules.Load("")
	codex, claude := r.Harness("codex"), r.Harness("claude")
	ps := func(lines ...string) func() ([]proc.Process, error) {
		return func() ([]proc.Process, error) {
			var out []proc.Process
			for i, l := range lines {
				out = append(out, proc.Process{PID: 1000 + i, Line: l, Args: strings.Fields(l)})
			}
			return out, nil
		}
	}
	finder := func(lines ...string) *live.Finder {
		return &live.Finder{Procs: ps(lines...), Alive: func(int) bool { return true }}
	}
	for _, c := range []struct {
		name    string
		h       *rules.Harness
		lines   []string
		running bool
	}{
		{"codex CLI", codex, []string{"codex"}, true},
		{"codex resume", codex, []string{"/opt/homebrew/bin/codex resume 0199"}, true},
		{"codex desktop app", codex, []string{"/Applications/ChatGPT.app/Contents/MacOS/ChatGPT"}, true},
		{"only the app server", codex, []string{"/Users/u/.codex/packages/app-server-daemon/releases/0.1/bin/codex app-server --listen unix:// --managed-daemon"}, false},
		{"only codex exec", codex, []string{"codex exec --json resume 0199 continue"}, false},
		{"only codex queue", codex, []string{"codex queue --thread 0199 --message continue --resume"}, false},
		{"nothing of codex", codex, []string{"/bin/zsh", "vim notes.txt"}, false},
		{"claude print mode", claude, []string{"claude --print --resume abc continue"}, false},
		{"claude background launch", claude, []string{"claude --bg --resume abc continue"}, false},
		{"claude CLI", claude, []string{"claude --resume abc"}, true},
		// Another app that happens to be named like the agent is not its CLI.
		{"an unrelated app", r.Harness("grok"), []string{"/Applications/Grok Bot.app/Contents/MacOS/Grok Bot"}, false},
		{"an unrelated app's helper", r.Harness("grok"), []string{"/Applications/Grok Bot.app/Contents/Frameworks/Electron Framework.framework/Helpers/chrome_crashpad_handler --no-rate-limit"}, false},
		{"a CLI shipped inside an app", claude, []string{"/Applications/Conductor.app/Contents/Resources/bin/claude --resume abc"}, true},
		{"a script inside an app, under node", codex, []string{"/usr/local/bin/node /Applications/Some.app/Contents/Resources/codex.js"}, true},
		{"grok CLI", r.Harness("grok"), []string{"/Users/u/.grok/bin/grok"}, true},
		{"codex under node", codex, []string{"node /opt/homebrew/lib/node_modules/@openai/codex/bin/codex.js"}, true},
		{"claude desktop app", claude, []string{"/Applications/Claude.app/Contents/MacOS/Claude"}, true},
		// Windows: the CLI and the app are both codex.exe; a helper is not the app.
		{"windows app server", codex, []string{`C:\Users\u\.codex\packages\app-server-daemon\bin\codex.exe app-server --listen unix:// --managed-daemon`}, false},
		{"windows codex exec", codex, []string{`C:\Users\u\AppData\Roaming\npm\codex.exe exec --json resume 0199 continue`}, false},
		{"windows codex", codex, []string{`C:\Users\u\AppData\Local\Programs\Codex\Codex.exe`}, true},
		// A one-shot run is not the agent open for its user.
		{"grok one-shot", r.Harness("grok"), []string{"/Users/u/.grok/bin/grok --resume abc --single continue"}, false},
		{"codex sandbox helper", codex, []string{"codex-linux-sandbox --sandbox-policy-cwd /w -- bash -lc ls"}, false},
		// Words of a prompt are not subcommands, and a folder is not one either.
		{"prompt naming a subcommand", codex, []string{"codex please debug the login page"}, true},
		{"folder named like a subcommand", codex, []string{"codex -C /Users/u/src/cloud"}, true},
		{"subcommand after a flag's value", codex, []string{"codex -m gpt-5 exec --json resume 0199 continue"}, false},
		{"flag after the prompt", claude, []string{"claude fix the tests --print"}, false},
		{"opencode server alone", r.Harness("opencode"), []string{"opencode serve --port 4096"}, false},
		{"opencode desktop app", r.Harness("opencode"), []string{"/Applications/OpenCode.app/Contents/MacOS/OpenCode", "opencode serve --port 4096"}, true},
		{"opencode TUI", r.Harness("opencode"), []string{"opencode"}, true},
	} {
		what, running, checked := finder(c.lines...).AgentRunning(c.h, live.Query{Homes: map[string]string{"claude_home": t.TempDir()}})
		if !checked || running != c.running {
			t.Errorf("%s: running=%v checked=%v (%q), want running=%v", c.name, running, checked, what, c.running)
		}
	}

	// The process table can't be read and the agent keeps no list: unknown.
	f := &live.Finder{Procs: func() ([]proc.Process, error) { return nil, os.ErrPermission }}
	if _, running, checked := f.AgentRunning(codex, live.Query{}); running || checked {
		t.Errorf("unreadable process table: running=%v checked=%v, want unknown", running, checked)
	}
}

// Claude's own session list decides: an attended session counts, a
// background or print-mode one does not, whatever processes are around.
func TestAgentRunningFromClaudesSessionList(t *testing.T) {
	r, _ := rules.Load("")
	claude := r.Harness("claude")
	home := t.TempDir()
	sessions := filepath.Join(home, "sessions")
	os.MkdirAll(sessions, 0o700)
	write := func(pid, kind, entrypoint string) {
		os.WriteFile(filepath.Join(sessions, pid+".json"), []byte(`{"pid": `+pid+`, "sessionId": "s-`+pid+`", "cwd": "/work", "kind": "`+kind+`", "entrypoint": "`+entrypoint+`"}`), 0o600)
	}
	f := &live.Finder{
		Procs: func() ([]proc.Process, error) {
			return []proc.Process{{PID: 41, Line: "claude --bg --resume x y", Args: []string{"claude", "--bg", "--resume", "x", "y"}}}, nil
		},
		Alive: func(pid int) bool { return pid != 44 },
	}
	q := live.Query{Homes: map[string]string{"claude_home": home}}

	write("41", "background", "cli")
	write("42", "interactive", "sdk-ts")
	write("44", "interactive", "cli") // its process has exited
	if what, running, checked := f.AgentRunning(claude, q); running || !checked {
		t.Fatalf("only unattended sessions: running=%v checked=%v (%q)", running, checked, what)
	}
	write("43", "interactive", "cli")
	if what, running, _ := f.AgentRunning(claude, q); !running || !strings.Contains(what, "43") {
		t.Fatalf("an interactive session is open: running=%v (%q)", running, what)
	}
}
