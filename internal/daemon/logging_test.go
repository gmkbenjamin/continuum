package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/logx"
)

// `continuum debug on` reaches a daemon that is already running: the level
// follows config.json at the next tick, and goes back with it.
func TestLogLevelFollowsConfigWhileRunning(t *testing.T) {
	t.Setenv("CONTINUUM_DEBUG", "")
	t.Setenv("CONTINUUM_LOG_LEVEL", "")
	h := setup(t)
	var log bytes.Buffer
	h.d.Log = logx.New(logx.Sink{W: &log, Level: logx.Info})
	h.d.LogLevelFollowsConfig = true
	h.advance(time.Second)
	if h.d.Log.Enabled(logx.Debug) {
		t.Fatal("debug on before it was asked for")
	}
	setLevel := func(level string) {
		t.Helper()
		data, _ := os.ReadFile(h.d.Paths.Config)
		var raw map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatal(err)
		}
		delete(raw, "log_level")
		if level != "" {
			raw["log_level"] = level
		}
		data, _ = json.Marshal(raw)
		if err := os.WriteFile(h.d.Paths.Config, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	setLevel("debug")
	h.advance(time.Second)
	if !h.d.Log.Enabled(logx.Debug) || !strings.Contains(log.String(), "log level is now debug") {
		t.Fatalf("debug not picked up:\n%s", log.String())
	}
	setLevel("")
	h.advance(time.Second)
	if h.d.Log.Enabled(logx.Debug) || !strings.Contains(log.String(), "log level is now info") {
		t.Fatalf("debug not turned off:\n%s", log.String())
	}

	// A level fixed on the command line (`watch --debug`) stays.
	h.d.Log = logx.New(logx.Sink{W: &log, Level: logx.Debug})
	h.d.LogLevelFollowsConfig = false
	setLevel("warn")
	h.advance(time.Second)
	if !h.d.Log.Enabled(logx.Debug) {
		t.Fatal("a fixed level followed the config")
	}
}

// The level the daemon starts at and the level it follows are the same
// rule: debug wins wherever it is asked for.
func TestLogLevelRule(t *testing.T) {
	for _, c := range []struct {
		config, envLevel, envDebug string
		want                       logx.Level
	}{
		{"", "", "", logx.Info},
		{"warn", "", "", logx.Warn},
		{"DEBUG", "", "", logx.Debug},
		{"debug", "warn", "", logx.Debug},
		{"warn", "debug", "", logx.Debug},
		{"", "error", "", logx.Error},
		{"error", "", "1", logx.Debug},
	} {
		t.Setenv("CONTINUUM_LOG_LEVEL", c.envLevel)
		t.Setenv("CONTINUUM_DEBUG", c.envDebug)
		if got := LogLevel(core.Config{LogLevel: c.config}); got != c.want {
			t.Errorf("config %q, CONTINUUM_LOG_LEVEL %q, CONTINUUM_DEBUG %q: %s, want %s", c.config, c.envLevel, c.envDebug, got, c.want)
		}
	}
}

// History names the folder and says why a resume stopped, so
// `continuum history` reads without looking anything up.
func TestHistoryRecordsFolderAndReason(t *testing.T) {
	h := setup(t)
	j := &core.Job{Key: "claude:s1", Harness: "claude", SessionID: "s1", Cwd: "/work/app", State: core.StatePending}
	h.d.history("scheduled", j, map[string]any{"kind": core.KindUsageLimit})
	markJobNeedsUser(j, "stopped after 5 attempts", false, h.now)
	h.d.history("needs_user", j, nil)
	h.d.history("needs_user", j, map[string]any{"error": "the resume could not be confirmed"})
	data, err := os.ReadFile(h.d.Paths.History)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 {
		t.Fatalf("history:\n%s", data)
	}
	var first, second, third map[string]any
	json.Unmarshal([]byte(lines[0]), &first)
	json.Unmarshal([]byte(lines[1]), &second)
	json.Unmarshal([]byte(lines[2]), &third)
	if first["cwd"] != "/work/app" || first["reason"] != nil {
		t.Errorf("scheduled: %v", first)
	}
	if second["reason"] != "stopped after 5 attempts" || second["cwd"] != "/work/app" {
		t.Errorf("needs_user: %v", second)
	}
	if third["reason"] != nil || third["error"] != "the resume could not be confirmed" {
		t.Errorf("needs_user with its own error: %v", third)
	}
}
