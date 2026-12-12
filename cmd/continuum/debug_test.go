package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/continuum-dev/continuum/internal/core"
)

func TestDebugOnAndOffKeepOtherSettings(t *testing.T) {
	sandboxHome(t)
	t.Setenv("CONTINUUM_DEBUG", "")
	t.Setenv("CONTINUUM_LOG_LEVEL", "")
	p := core.GetPaths()
	os.MkdirAll(p.Home, 0o700)
	os.WriteFile(p.Config, []byte(`{"notify": false}`), 0o600)
	level := func() string {
		cfg, err := core.LoadConfig(p.Config)
		if err != nil || cfg.Notify == nil || *cfg.Notify {
			t.Fatalf("settings lost: %+v %v", cfg, err)
		}
		return cfg.LogLevel
	}
	out := capture(t, func() { cmdDebug(nil) })
	if !strings.Contains(out, "Debug logging: off (log level: info)") || !strings.Contains(out, "continuum logs --wrapper") || !strings.Contains(out, "wrapper.log (none yet)") {
		t.Fatalf("status:\n%s", out)
	}
	if out := capture(t, func() { cmdDebug([]string{"on"}) }); level() != "debug" || !strings.Contains(out, "Debug logging is on.") {
		t.Fatalf("on: %q\n%s", level(), out)
	}
	if out := capture(t, func() { cmdDebug([]string{"on"}) }); !strings.Contains(out, "already on") {
		t.Fatalf("on twice:\n%s", out)
	}
	if out := capture(t, func() { cmdDebug(nil) }); !strings.Contains(out, "Debug logging: on\n") {
		t.Fatalf("status when on:\n%s", out)
	}
	if out := capture(t, func() { cmdDebug([]string{"off"}) }); level() != "" || !strings.Contains(out, "Debug logging is off.") {
		t.Fatalf("off: %q\n%s", level(), out)
	}
	// A level the user chose is not debug, and `off` leaves it alone.
	os.WriteFile(p.Config, []byte(`{"notify": false, "log_level": "warn"}`), 0o600)
	if out := capture(t, func() { cmdDebug([]string{"off"}) }); level() != "warn" || !strings.Contains(out, "already off") {
		t.Fatalf("off with warn: %q\n%s", level(), out)
	}
	// Turning debug on over it says what `off` will go back to.
	if out := capture(t, func() { cmdDebug([]string{"on"}) }); level() != "debug" || !strings.Contains(out, `log_level was "warn"`) {
		t.Fatalf("on over warn: %q\n%s", level(), out)
	}
	// Every spelling the logger takes as debug counts as on.
	for _, spelled := range []string{"DEBUG", "verbose", " trace "} {
		os.WriteFile(p.Config, []byte(`{"notify": false, "log_level": "`+spelled+`"}`), 0o600)
		if out := capture(t, func() { cmdDebug(nil) }); !strings.Contains(out, "Debug logging: on\n") {
			t.Fatalf("%q not shown as on:\n%s", spelled, out)
		}
		if out := capture(t, func() { cmdDebug([]string{"off"}) }); level() != "" || !strings.Contains(out, "Debug logging is off.") {
			t.Fatalf("off over %q: %q\n%s", spelled, level(), out)
		}
	}
	if err := cmdDebug([]string{"maybe"}); err == nil {
		t.Fatal("bad argument accepted")
	}
	// A settings file that can't be read is never rewritten.
	os.WriteFile(p.Config, []byte(`{broken`), 0o600)
	if err := cmdDebug([]string{"on"}); err == nil {
		t.Fatal("rewrote an unreadable config")
	}
	if data, _ := os.ReadFile(p.Config); string(data) != `{broken` {
		t.Fatalf("config changed: %s", data)
	}
	if out := capture(t, func() { cmdDebug(nil) }); !strings.Contains(out, "Debug logging: unknown:") || !strings.Contains(out, "unreadable") {
		t.Fatalf("status with an unreadable config:\n%s", out)
	}
}

func TestLogsShowsTheWrapperLogAndFilters(t *testing.T) {
	sandboxHome(t)
	p := core.GetPaths()
	os.MkdirAll(p.Home, 0o700)
	os.WriteFile(p.Log, []byte("2026-12-12 15:00:00.000 INFO  ⏸  Codex · colab · 01a26162 · usage limit\n2026-12-12 15:00:01.000 WARN  odd\n2026-12-12 15:01:55.000 INFO  ▶  Codex · colab · 01a26162 · resumed via wrapper\n"), 0o600)
	os.WriteFile(filepath.Join(p.Home, "wrapper.log"), []byte("2026-12-12 15:01:55.000 INFO  [8bef1898 codex] resume r1: typed the resume message (9 chars)\n"), 0o600)
	if out := capture(t, func() { cmdLogs([]string{"--grep", "01A26162", "-n", "1"}) }); strings.Contains(out, "odd") || strings.Contains(out, "usage limit") || !strings.Contains(out, "resumed via wrapper") {
		t.Errorf("--grep:\n%s", out)
	}
	if out := capture(t, func() { cmdLogs([]string{"--wrapper"}) }); !strings.Contains(out, "[8bef1898 codex] resume r1") {
		t.Errorf("--wrapper:\n%s", out)
	}
	if err := cmdLogs([]string{"--hooks"}); err == nil || !strings.Contains(err.Error(), "continuum debug on") {
		t.Errorf("--hooks without a log: %v", err)
	}
	if err := cmdLogs([]string{"--hooks", "--wrapper"}); err == nil {
		t.Error("two logs at once accepted")
	}
}
