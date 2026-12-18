package main

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/proc"
)

// With CONTINUUM_TEST_FAKE_DAEMON set, the test binary stands in for a
// daemon: it runs until it is asked to stop.
func TestMain(m *testing.M) {
	if os.Getenv("CONTINUUM_TEST_FAKE_DAEMON") != "" {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
		select {
		case <-sig:
		case <-time.After(time.Minute):
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeDaemon runs `continuum daemon` (the test binary, named continuum) for
// home; the channel closes when it has exited.
func fakeDaemon(t *testing.T, home string) (int, chan struct{}) {
	t.Helper()
	return fakeProcess(t, home, "daemon")
}

// fakeProcess runs `continuum ARGS...` (the test binary, named continuum,
// waiting to be stopped) for home.
func fakeProcess(t *testing.T, home string, args ...string) (int, chan struct{}) {
	t.Helper()
	cmd := &exec.Cmd{
		Path: os.Args[0],
		Args: append([]string{filepath.Join(t.TempDir(), "continuum")}, args...),
		Env:  append(os.Environ(), "CONTINUUM_TEST_FAKE_DAEMON=1", "CONTINUUM_HOME="+home),
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }() // reaped, so it doesn't linger as a zombie
	t.Cleanup(func() { cmd.Process.Kill(); <-done })
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got := proc.Args(cmd.Process.Pid); len(got) == len(args)+1 && strings.HasSuffix(got[0], "continuum") {
			return cmd.Process.Pid, done
		}
	}
	t.Fatal("fake continuum didn't start")
	return 0, nil
}

// `continuum stop` stops every daemon for this home, also one that runs
// without the lock (its folder was deleted and made again), and leaves
// another home's daemon alone.
func TestStopStopsEveryDaemonForThisHome(t *testing.T) {
	if runtime.GOOS == "windows" || !proc.EnvironSupported() {
		t.Skip("reads other processes' environment")
	}
	sandboxHome(t)
	p := core.GetPaths()
	p.Ensure()
	mine, mineDone := fakeDaemon(t, p.Home)
	other, otherDone := fakeDaemon(t, t.TempDir())

	found := otherDaemons(p, nil)
	if !containsInt(found, mine) || containsInt(found, other) {
		t.Fatalf("found %v; want %d and not %d", found, mine, other)
	}
	// It runs without the lock: stop finds it all the same.
	if !anyDaemon(p) {
		t.Fatal("anyDaemon missed a daemon without the lock")
	}
	// A daemon.pid naming a process that isn't a daemon (this test) is not
	// signalled.
	if !mayBeDaemon(mine) || mayBeDaemon(os.Getpid()) {
		t.Fatalf("mayBeDaemon: daemon %v, test binary %v", mayBeDaemon(mine), mayBeDaemon(os.Getpid()))
	}
	// The menu runs Watch in its own process; a wrapper is never a daemon.
	for _, c := range []struct {
		args []string
		want bool
	}{
		{nil, true},
		{[]string{"interactive"}, true},
		{[]string{"watch", "--debug"}, true},
		{[]string{"run", "--auto", "--", "claude"}, false},
		{[]string{"__pty-helper", "--", "claude"}, false},
	} {
		pid, done := fakeProcess(t, p.Home, c.args...)
		if got := mayBeDaemon(pid); got != c.want {
			t.Errorf("continuum %v: mayBeDaemon %v", c.args, got)
		}
		signalStop(pid)
		<-done
	}
	out := capture(t, func() {
		if err := cmdStop(); err != nil {
			t.Fatal(err)
		}
	})
	select {
	case <-mineDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("this home's daemon still runs:\n%s", out)
	}
	select {
	case <-otherDone:
		t.Fatal("stopped another home's daemon")
	default:
	}
	if !strings.Contains(out, "daemon stopped") || !stoppedByUser(p) {
		t.Fatalf("output:\n%s", out)
	}
}

func TestStopTellsAboutWrappedSessions(t *testing.T) {
	sandboxHome(t)
	p := core.GetPaths()
	p.Ensure()
	dir := filepath.Join(p.Wrappers, "w1")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(os.Getpid())), 0o600) // a live wrapper
	out := capture(t, func() {
		if err := cmdStop(); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "1 agent session run") || !strings.Contains(out, "type nothing into them until `continuum start`") {
		t.Fatalf("output:\n%s", out)
	}
}

func TestDaemonCommandAndHome(t *testing.T) {
	for path, want := range map[string]bool{
		"/Users/a/.continuum/bin/continuum": true, `C:\x\continuum.exe`: runtime.GOOS == "windows", "./continuum-darwin-arm64": true,
		"/tmp/continuum.test": false, "/usr/bin/continuumx": false, "/bin/sh": false,
	} {
		if continuumProgram(path) != want {
			t.Errorf("continuumProgram(%q) = %v", path, !want)
		}
	}
	for args, want := range map[string]bool{
		"daemon": true, "watch --takeover": true, "--debug watch": true, "run --auto -- claude": false, "__pty-helper -- claude": false, "": false,
	} {
		if daemonCommand(strings.Fields(args)) != want {
			t.Errorf("daemonCommand(%q) = %v", args, !want)
		}
	}
	if h := continuumHomeOf(map[string]string{"HOME": "/h"}); h != filepath.Join("/h", ".continuum") {
		t.Errorf("default home: %s", h)
	}
	if h := continuumHomeOf(map[string]string{"HOME": "/h", "CONTINUUM_HOME": "/x"}); h != "/x" {
		t.Errorf("CONTINUUM_HOME: %s", h)
	}
	if continuumHomeOf(nil) != "" {
		t.Error("unknown environment guessed")
	}
}

// Stopped means nothing of Continuum's types into a session: `continuum
// send` refuses (a dry run still shows the route).
func TestSendRefusedWhileStopped(t *testing.T) {
	sandboxHome(t)
	p := core.GetPaths()
	p.Ensure()
	os.WriteFile(stoppedPath(p), []byte(time.Now().Format(time.RFC3339)), 0o600)
	code, err := cmdSend([]string{"some-session", "hello"})
	if err == nil || code != 1 || !strings.Contains(err.Error(), "Continuum is stopped") {
		t.Fatalf("code %d, err %v", code, err)
	}
}

// A terminal opened before `continuum stop` or `continuum uninstall` still
// has the shell hook loaded: its agents then run directly, not under a
// wrapper that would sit idle beside them until they exit.
func TestShellHookRunsAgentsDirectlyOnceStoppedOrUninstalled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install would query the real Task Scheduler")
	}
	sandboxHome(t)
	p := core.GetPaths()
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	wraps := func() bool { return shellHookWraps("claude", []string{"claude"}) }
	stop := func() { os.WriteFile(p.Stopped(), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600) }
	uninstall := func(args ...string) string {
		var err error
		out := capture(t, func() { err = cmdUninstall(args) })
		if err != nil {
			t.Fatalf("uninstall %v: %v\n%s", args, err, out)
		}
		return out
	}
	install := func() {
		// Copy false: the binary stays outside the folder, as with --no-copy.
		capture(t, func() {
			if err := doInstall(installOptions{Standalone: true, NoSkill: true}); err != nil {
				t.Fatal(err)
			}
		})
	}
	if !wraps() {
		t.Fatal("running: the shell hook should wrap claude")
	}
	stop()
	if wraps() {
		t.Fatal("stopped: the shell hook still wraps claude")
	}
	os.Remove(p.Stopped())

	// Uninstalled by an older version: nothing left to remove, but the note
	// is still left, and said. A dry run leaves nothing.
	uninstall("--dry-run")
	if exists(p.Uninstalled()) {
		t.Fatal("uninstall --dry-run left the note")
	}
	if out := uninstall("--yes"); !exists(p.Uninstalled()) || !strings.Contains(out, "on their own") {
		t.Fatalf("uninstall left no note for terminals opened before, or didn't say so:\n%s", out)
	}
	if wraps() {
		t.Fatal("uninstalled: the shell hook still wraps claude")
	}

	// Installing takes the note away. Standalone, stopping is how a watch
	// ends, so the shell hook keeps wrapping.
	install()
	if exists(p.Uninstalled()) || !wraps() {
		t.Fatal("installed again: the shell hook should wrap claude")
	}
	stop()
	if !wraps() {
		t.Fatal("standalone and stopped: the shell hook should still wrap claude")
	}
	os.Remove(p.Stopped())

	// A real uninstall leaves the note.
	uninstall("--yes")
	if !exists(p.Uninstalled()) || wraps() {
		t.Fatal("after uninstall the shell hook still wraps claude")
	}

	// --purge keeps only the note while the binary those terminals call
	// lives on outside the folder, and still reports a clean removal.
	install()
	out := uninstall("--yes", "--purge")
	entries, _ := os.ReadDir(p.Home)
	if len(entries) != 1 || !exists(p.Uninstalled()) || wraps() {
		t.Fatalf("purge with the binary outside the folder: %d entries left, wraps=%v\n%s", len(entries), wraps(), out)
	}
	if !strings.Contains(out, "completely removed") {
		t.Fatalf("purge didn't report a clean removal:\n%s", out)
	}
}
