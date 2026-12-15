package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/continuum-dev/continuum/internal/core"
)

func TestPlan(t *testing.T) {
	t.Setenv("CONTINUUM_HOME", t.TempDir())
	p := core.GetPaths()
	bin := "/Users/me/My Tools/continuum"
	plan, err := MakePlan(bin, p)
	if err != nil {
		t.Skip(err)
	}
	switch runtime.GOOS {
	case "darwin":
		if !strings.Contains(plan.Content, "<string>/Users/me/My Tools/continuum</string>") {
			t.Fatalf("binary missing:\n%s", plan.Content)
		}
		f := filepath.Join(t.TempDir(), "x.plist")
		os.WriteFile(f, []byte(plan.Content), 0o644)
		if out, err := exec.Command("plutil", "-lint", f).CombinedOutput(); err != nil {
			t.Fatalf("invalid plist: %s", out)
		}
	case "linux":
		if !strings.Contains(plan.Content, `ExecStart="/Users/me/My Tools/continuum" daemon`) {
			t.Fatalf("unit:\n%s", plan.Content)
		}
	}
}

// Stopping the daemon (`continuum stop`, update, disable, uninstall) must
// leave the sessions it resumed running: the service manager may stop only
// the daemon itself, not the agents it started.
func TestStopLeavesSessionsRunning(t *testing.T) {
	t.Setenv("CONTINUUM_HOME", t.TempDir())
	plan, err := MakePlan("/usr/local/bin/continuum", core.GetPaths())
	if err != nil {
		t.Skip(err)
	}
	want := map[string]string{
		"darwin":  "<key>AbandonProcessGroup</key><true/>",
		"linux":   "\nKillMode=process\n",
		"freebsd": "\nKillMode=process\n",
	}[runtime.GOOS]
	if want != "" && !strings.Contains(plan.Content, want) {
		t.Fatalf("the login item lets a stop kill the daemon's child processes; want %q in:\n%s", want, plan.Content)
	}
}

// A login item written before stops left sessions running is reported, so
// `continuum stop` and `doctor` can say that `update` replaces it.
func TestStopsOnlyDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("CONTINUUM_HOME", filepath.Join(home, ".continuum"))
	p := core.GetPaths()
	plan, err := MakePlan("/usr/local/bin/continuum", p)
	if err != nil || plan.File == "" {
		t.Skip("no login item file on", runtime.GOOS)
	}
	if !StopsOnlyDaemon(p) {
		t.Fatal("no login item: nothing to replace")
	}
	if err := os.MkdirAll(filepath.Dir(plan.File), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(plan.File, []byte(plan.Content), 0o644)
	if !StopsOnlyDaemon(p) {
		t.Fatal("the current login item was reported as old")
	}
	old := strings.NewReplacer("  <key>AbandonProcessGroup</key><true/>\n", "", "KillMode=process\n", "").Replace(plan.Content)
	if old == plan.Content {
		t.Fatal("test didn't remove the setting")
	}
	os.WriteFile(plan.File, []byte(old), 0o644)
	if StopsOnlyDaemon(p) {
		t.Fatal("a login item that lets a stop end sessions was not reported")
	}
	// Another Continuum's login item (a different CONTINUUM_HOME) isn't ours.
	t.Setenv("CONTINUUM_HOME", filepath.Join(home, "other"))
	if !StopsOnlyDaemon(core.GetPaths()) {
		t.Fatal("another Continuum's login item was reported")
	}
}
