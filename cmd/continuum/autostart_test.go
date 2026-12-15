package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/daemon"
	"github.com/continuum-dev/continuum/internal/rules"
	"github.com/continuum-dev/continuum/internal/service"
	"github.com/continuum-dev/continuum/internal/store"
)

// fakeService stands in for launchd/systemd and the daemon: tests never
// touch the real ones.
type fakeService struct {
	loginItem, started, stopped int
	onStop                      func()
}

func stubService(t *testing.T) *fakeService {
	f := &fakeService{}
	oi, ou, on, os_, ost := serviceInstall, serviceUninstall, serviceInstalled, startDaemon, stopRunning
	t.Cleanup(func() {
		serviceInstall, serviceUninstall, serviceInstalled, startDaemon, stopRunning = oi, ou, on, os_, ost
	})
	serviceInstall = func(bin string, p core.Paths, start bool) (service.Plan, error) {
		f.loginItem = 1
		return service.Plan{File: "/fake/LaunchAgents/dev.continuum.daemon.plist"}, nil
	}
	serviceUninstall = func(p core.Paths) error { f.loginItem = 0; return nil }
	serviceInstalled = func(p core.Paths) bool { return f.loginItem == 1 }
	startDaemon = func(string) error { f.started++; return nil }
	stopRunning = func(p core.Paths) bool {
		f.stopped++
		if f.onStop != nil {
			f.onStop()
		}
		return true
	}
	return f
}

func writeInstall(t *testing.T, rec daemon.Install) core.Paths {
	p := core.GetPaths()
	p.Ensure()
	if err := saveInstall(p, &rec); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDisableThenEnable(t *testing.T) {
	sandboxHome(t)
	f := stubService(t)
	f.loginItem = 1
	p := writeInstall(t, daemon.Install{Bin: "/x/continuum", Service: true, Version: core.Version})

	out := capture(t, func() {
		if err := cmdDisable(nil); err != nil {
			t.Fatal(err)
		}
	})
	cfg, _ := core.LoadConfig(p.Config)
	rec, _ := daemon.LoadInstall(p)
	if cfg.AutostartEnabled() || f.loginItem != 0 || !rec.NoAutostart || !strings.Contains(out, "Auto-start is off") {
		t.Fatalf("disable: autostart=%v login=%d rec=%+v\n%s", cfg.AutostartEnabled(), f.loginItem, rec, out)
	}
	if !strings.Contains(autostartState(p, cfg), "off") {
		t.Fatalf("state: %s", autostartState(p, cfg))
	}
	// update keeps it off: no login item planned.
	upd := installOptionsFromRecord(rec)
	if upd.Service || !upd.NoAutostart {
		t.Fatalf("update would turn auto-start back on: %+v", upd)
	}

	os.WriteFile(stoppedPath(p), []byte("x"), 0o600)
	out = capture(t, func() {
		if err := cmdEnable(nil); err != nil {
			t.Fatal(err)
		}
	})
	cfg, _ = core.LoadConfig(p.Config)
	rec, _ = daemon.LoadInstall(p)
	if !cfg.AutostartEnabled() || f.loginItem != 1 || rec.NoAutostart || !rec.Service || f.started != 1 || stoppedByUser(p) {
		t.Fatalf("enable: autostart=%v login=%d rec=%+v started=%d\n%s", cfg.AutostartEnabled(), f.loginItem, rec, f.started, out)
	}
	if !strings.Contains(autostartState(p, cfg), "at login") {
		t.Fatalf("state: %s", autostartState(p, cfg))
	}
}

// Standalone mode has nothing to disable; enable switches it to background.
func TestAutostartFromStandalone(t *testing.T) {
	sandboxHome(t)
	f := stubService(t)
	p := writeInstall(t, daemon.Install{Bin: "/x/continuum", Standalone: true, Version: core.Version})
	setConfigKey(p, "autostart_daemon", false)
	out := capture(t, func() { cmdDisable(nil) })
	if !strings.Contains(out, "standalone") {
		t.Fatalf("disable in standalone:\n%s", out)
	}
	capture(t, func() { cmdEnable(nil) })
	rec, _ := daemon.LoadInstall(p)
	cfg, _ := core.LoadConfig(p.Config)
	if rec.Standalone || !cfg.AutostartEnabled() || f.loginItem != 1 {
		t.Fatalf("enable from standalone: %+v autostart=%v", rec, cfg.AutostartEnabled())
	}
}

func TestEnableNeedsAnInstall(t *testing.T) {
	sandboxHome(t)
	stubService(t)
	if err := cmdEnable(nil); err == nil {
		t.Fatal("enabled without an install")
	}
}

func TestInteractiveAutostart(t *testing.T) {
	sandboxHome(t)
	f := stubService(t)
	f.loginItem = 1
	p := writeInstall(t, daemon.Install{Bin: "/x/continuum", Service: true, Version: core.Version})
	out := runScript(t, "8\n2\n\nq\n") // daemon menu → turn auto-start off
	if cfg, _ := core.LoadConfig(p.Config); cfg.AutostartEnabled() || f.loginItem != 0 {
		t.Fatalf("not disabled:\n%s", out)
	}
	if !strings.Contains(out, "auto-start off") {
		t.Fatalf("menu doesn't show it:\n%s", out)
	}
	runScript(t, "8\n2\n\nq\n") // and back on
	if cfg, _ := core.LoadConfig(p.Config); !cfg.AutostartEnabled() || f.loginItem != 1 {
		t.Fatal("not enabled again")
	}
}

// Removing the login item stops the daemon it started (launchd, systemd and
// Task Scheduler stop their job), and launchd kills it a few seconds later
// even halfway through a resume. disable stops it gracefully before the
// login item goes; --keep-running starts it again.
func TestDisableKeepRunningSurvivesTheLoginItem(t *testing.T) {
	sandboxHome(t)
	f := stubService(t)
	f.loginItem = 1
	p := writeInstall(t, daemon.Install{Bin: "/x/continuum", Service: true, Version: core.Version})
	lock, err := store.Lock(p.Lock) // the running daemon
	if err != nil {
		t.Fatal(err)
	}
	f.onStop = func() { lock.Close() }
	serviceUninstall = func(core.Paths) error {
		if daemonRunning(p) {
			t.Error("the login item was removed while the daemon still ran: it would be killed mid-resume")
		}
		f.loginItem = 0
		return nil
	}
	out := capture(t, func() {
		if err := cmdDisable([]string{"--keep-running"}); err != nil {
			t.Fatal(err)
		}
	})
	if f.started != 1 || f.stopped != 1 || !strings.Contains(out, "still running") {
		t.Fatalf("started=%d stopped=%d\n%s", f.started, f.stopped, out)
	}
}

// enable restarts the daemon through the login item: it stops the running
// one gracefully first, rather than leave launchd to kill it mid-resume.
func TestEnableStopsTheDaemonBeforeTheLoginItem(t *testing.T) {
	sandboxHome(t)
	f := stubService(t)
	p := writeInstall(t, daemon.Install{Bin: "/x/continuum", Version: core.Version, NoAutostart: true})
	lock, err := store.Lock(p.Lock) // the running daemon
	if err != nil {
		t.Fatal(err)
	}
	f.onStop = func() { lock.Close() }
	serviceInstall = func(bin string, p core.Paths, start bool) (service.Plan, error) {
		if start && daemonRunning(p) {
			t.Error("the login item restarted a daemon that was still running: launchd would kill it mid-resume")
		}
		f.loginItem = 1
		return service.Plan{File: "/fake/LaunchAgents/dev.continuum.daemon.plist"}, nil
	}
	capture(t, func() {
		if err := cmdEnable(nil); err != nil {
			t.Fatal(err)
		}
	})
	if f.stopped != 1 {
		t.Fatalf("stopped=%d, want the running daemon stopped once", f.stopped)
	}
}

// The systemd user unit's daemon is started by the user's service manager,
// not pid 1: that start (at login) must count, so `continuum stop` lasts only
// until the next login there too. A shell in a terminal systemd started is
// not the service.
func TestLaunchedBySystemdUserUnit(t *testing.T) {
	if os.Getppid() == 1 {
		t.Skip("the test's parent is pid 1")
	}
	t.Setenv("XPC_SERVICE_NAME", "")
	t.Setenv("INVOCATION_ID", "0123456789abcdef")
	t.Setenv("MANAGERPID", strconv.Itoa(os.Getppid()))
	if !launchedByService() {
		t.Error("started by the systemd user manager: not recognised")
	}
	t.Setenv("MANAGERPID", strconv.Itoa(os.Getppid()+100000))
	if launchedByService() {
		t.Error("a process whose parent isn't the service manager counted as the service")
	}
}

// `daemonRunning` takes the lock for an instant; a daemon starting right
// then must not give up as if another one ran.
func TestDaemonLockOutlastsAProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.lock")
	probe, err := store.Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(100 * time.Millisecond); probe.Close() }()
	f, err := takeLock(path)
	if err != nil {
		t.Fatalf("gave up while a probe held the lock: %v", err)
	}
	f.Close()
}

// Without a login item, nothing starts the daemon at the next login: status
// must not say it does.
func TestStatusAfterStopWithoutALoginItem(t *testing.T) {
	sandboxHome(t)
	stubService(t) // no login item
	p := writeInstall(t, daemon.Install{Bin: "/x/continuum", Version: core.Version})
	os.WriteFile(stoppedPath(p), []byte("x"), 0o600)
	out := capture(t, func() { cmdStatus(nil) })
	if !strings.Contains(out, "stopped by you") || strings.Contains(out, "next login") {
		t.Fatalf("status:\n%s", out)
	}
}

// With auto-start off, update starts no daemon that isn't running, and its
// plan must not say it will.
func TestUpdatePlanWithAutostartOff(t *testing.T) {
	sandboxHome(t)
	p := core.GetPaths()
	cfg, _ := core.LoadConfig(p.Config)
	r, _ := rules.Load("")
	o := installOptionsFromRecord(&daemon.Install{Bin: "/x/continuum", Version: core.Version, Copy: true, Shell: true, NoAutostart: true})
	for _, it := range installPlanItems(o, p, cfg, r) {
		if it.What == "background daemon" && it.Action == "start" {
			t.Fatalf("the plan says it will start the daemon: %+v", it)
		}
		if it.What == "login item" && it.Action != "remove" {
			t.Fatalf("the plan adds a login item: %+v", it)
		}
	}
}

// `continuum update` leaves a daemon you stopped stopped; it starts one that
// wasn't stopped by you.
func TestUpdateKeepsAStoppedDaemonStopped(t *testing.T) {
	sandboxHome(t)
	f := stubService(t)
	p := writeInstall(t, daemon.Install{Bin: "/x/continuum", Version: core.Version})
	setConfigKey(p, "scan_panes", false)
	os.WriteFile(stoppedPath(p), []byte("x"), 0o600)
	o := installOptions{Update: true}
	capture(t, func() {
		if err := doInstall(o); err != nil {
			t.Fatal(err)
		}
	})
	if f.started != 0 {
		t.Fatal("update started a daemon you had stopped")
	}
	r, _ := rules.Load("")
	items := installPlanItems(o, p, core.Config{}, r)
	for _, it := range items {
		if it.What == "background daemon" && it.Action != "none" {
			t.Fatalf("plan says %s for a stopped daemon", it.Action)
		}
	}
	os.Remove(stoppedPath(p))
	capture(t, func() { doInstall(o) })
	if f.started != 1 {
		t.Fatalf("update didn't start the daemon (started %d)", f.started)
	}
}

func TestUpdateReportsDaemonStartFailureAndUsesInstalledCopy(t *testing.T) {
	sandboxHome(t)
	stubService(t)
	p := writeInstall(t, daemon.Install{Version: "earlier", Copy: true, NoSkill: true})
	want := installBinPath(installOptions{Copy: true}, p)
	startErr := errors.New("daemon launch failed")
	startDaemon = func(bin string) error {
		if bin != want {
			t.Fatalf("started %s, want installed binary %s", bin, want)
		}
		return startErr
	}
	if err := cmdUpdate([]string{"--yes"}); !errors.Is(err, startErr) {
		t.Fatalf("update returned %v", err)
	}
}

func TestServiceUpdateRequiresRunningDaemon(t *testing.T) {
	sandboxHome(t)
	stubService(t) // registration succeeds without starting a process
	p := writeInstall(t, daemon.Install{Version: "earlier", Service: true, NoSkill: true})
	if err := cmdUpdate([]string{"--yes"}); err == nil || !strings.Contains(err.Error(), p.Log) {
		t.Fatalf("update without a running daemon: %v", err)
	}
	if err := os.WriteFile(stoppedPath(p), []byte("stopped"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdUpdate([]string{"--yes"}); err != nil {
		t.Fatalf("update of a deliberately stopped service: %v", err)
	}
}

func TestUpdateChecksSettingsBeforeChangingInstall(t *testing.T) {
	sandboxHome(t)
	p := writeInstall(t, daemon.Install{Version: "earlier", Copy: true})
	for _, broken := range []string{"{", "null"} {
		if err := os.WriteFile(p.Config, []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := cmdUpdate([]string{"--yes"}); err == nil || !strings.Contains(err.Error(), p.Config) {
			t.Fatalf("invalid config: %v", err)
		}
	}
	if _, err := os.Stat(installBinPath(installOptions{Copy: true}, p)); !os.IsNotExist(err) {
		t.Fatalf("unexpected install destination: %v", err)
	}
	if rec, ok := daemon.LoadInstall(p); !ok || rec.Version != "earlier" {
		t.Fatalf("install record changed: %+v", rec)
	}
}

func TestUpdateReportsDaemonStillStopping(t *testing.T) {
	sandboxHome(t)
	f := stubService(t)
	p := writeInstall(t, daemon.Install{Version: "earlier", NoSkill: true})
	lock, err := store.Lock(p.Lock)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := cmdUpdate([]string{"--yes"}); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("update returned %v", err)
	}
	if f.stopped != 1 || f.started != 0 {
		t.Fatalf("stopped %d, started %d", f.stopped, f.started)
	}
}

// systemd applies the unit's KillMode as the daemon stops: update writes the
// new login item before it stops the old daemon, so an older unit can't end
// the sessions that daemon resumed in the background.
func TestUpdateReplacesTheLoginItemBeforeStopping(t *testing.T) {
	sandboxHome(t)
	f := stubService(t)
	f.loginItem = 1
	p := writeInstall(t, daemon.Install{Version: "earlier", Service: true, NoSkill: true})
	lock, err := store.Lock(p.Lock) // the old daemon
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	f.onStop = func() { order = append(order, "stop"); lock.Close() }
	serviceInstall = func(bin string, p core.Paths, start bool) (service.Plan, error) {
		order = append(order, fmt.Sprintf("login item, start=%v", start))
		f.loginItem = 1
		if start { // the login item starts the new daemon
			os.WriteFile(p.PID, []byte(strconv.Itoa(os.Getpid())), 0o600)
			if l, err := store.Lock(p.Lock); err == nil {
				t.Cleanup(func() { l.Close() })
			}
		}
		return service.Plan{File: "/fake/LaunchAgents/dev.continuum.daemon.plist"}, nil
	}
	capture(t, func() {
		if err := cmdUpdate([]string{"--yes"}); err != nil {
			t.Fatal(err)
		}
	})
	want := []string{"login item, start=false", "stop", "login item, start=true"}
	if strings.Join(order, " → ") != strings.Join(want, " → ") {
		t.Fatalf("update did %v, want %v", order, want)
	}
}
