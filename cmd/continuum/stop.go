package main

// Stopping Continuum: every daemon for this home (the background one, or
// `continuum watch`, and any that lost its lock file), each finishing the
// resume it is typing first. Agents are never stopped: neither those a daemon
// resumed in the background nor those running in Continuum's wrapper, which
// is their terminal and stays until they exit; the wrappers type nothing
// until `continuum start`.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/proc"
	"github.com/continuum-dev/continuum/internal/service"
)

func cmdStop() error {
	p := core.GetPaths()
	if err := p.Ensure(); err == nil {
		// Keeps hooks from starting it again, and wrappers from typing,
		// until `continuum start` or the next login.
		_ = os.WriteFile(stoppedPath(p), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
	}
	n, ok := stopDaemons(p, func(s string) { fmt.Println(s) })
	if !ok {
		return errors.New("the daemon hasn't stopped yet: it stops as soon as it has finished what it is doing")
	}
	switch n {
	case 0:
		fmt.Println("continuum daemon is not running (it won't be started again until `continuum start`)")
	case 1:
		fmt.Println("continuum daemon stopped; `continuum start` starts it again")
	default:
		fmt.Printf("%d Continuum daemons stopped (one had lost its lock file, as when ~/.continuum is deleted while it runs); `continuum start` starts one again\n", n)
	}
	if n > 0 && service.Installed(p) {
		fmt.Println("(it also starts again at your next login; `continuum disable` stops that)")
	}
	if w := liveWrappers(p); w > 0 {
		fmt.Printf("%s in Continuum's wrapper (`continuum run`). They keep running as they are, and\n", plural(w, "agent session runs", "agent sessions run"))
		fmt.Println("their wrappers type nothing into them until `continuum start`. A wrapper is its session's")
		fmt.Println("terminal: it ends when the agent does, never before.")
	}
	if !standaloneInstall(p) {
		fmt.Println("Until `continuum start`, agents you start run on their own, without Continuum's wrapper.")
	}
	if n > 0 {
		if service.StopsOnlyDaemon(p) {
			fmt.Println("Your agent sessions keep running, including those it resumed in the background.")
		}
		fmt.Println("Limits that reset meanwhile are caught up when it runs again.")
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// stopDaemon stops every daemon for this home (see stopDaemons): false if one
// is still finishing a resume.
func stopDaemon(p core.Paths) bool {
	_, ok := stopDaemons(p, func(s string) { fmt.Println(s) })
	return ok
}

// stopDaemons asks every Continuum daemon for this home to stop and waits
// until they have. Each finishes what it is doing first, so a resume is never
// cut off halfway: that takes a moment while one types into a session. It
// returns how many it asked, and false if one is still at work after
// daemonExitWait.
func stopDaemons(p core.Paths, say func(string)) (int, bool) {
	held := lockHolder(p)
	others := otherDaemons(p, held)
	pids := append(held, others...)
	if len(pids) == 0 {
		return 0, !daemonRunning(p)
	}
	for _, pid := range pids {
		signalStop(pid)
	}
	start, told := time.Now(), false
	for {
		// The one holding the lock is done when it lets the lock go: the
		// menu, whose Watch it was, goes on running. The others are done
		// when they have exited.
		alive := daemonRunning(p)
		for _, pid := range others {
			alive = alive || proc.Alive(pid)
		}
		if !alive {
			return len(pids), true
		}
		waited := time.Since(start)
		if waited >= daemonExitWait {
			return len(pids), false
		}
		if waited >= 3*time.Second && !told {
			told = true
			say("Waiting for the daemon to finish what it is doing (it never stops a resume halfway)...")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// daemonExitWait covers the longest step a daemon finishes before it stops:
// one resume can check that the agent is closed (20 s), wait for one of its
// commands (90 s), then confirm another (10 s).
var daemonExitWait = 3 * time.Minute

func signalStop(pid int) {
	pr, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	if runtime.GOOS == "windows" {
		_ = pr.Kill()
		return
	}
	_ = pr.Signal(syscall.SIGTERM)
}

// daemonPIDs lists the Continuum daemons running for this home: the one in
// daemon.pid, which holds the lock, and any other `continuum daemon` or
// `continuum watch` whose home is this one. Only one can hold the lock; one
// started before ~/.continuum was deleted and made again holds the old,
// deleted lock file, and would otherwise run on unseen.
func daemonPIDs(p core.Paths) []int {
	held := lockHolder(p)
	return append(held, otherDaemons(p, held)...)
}

// lockHolder is the daemon in daemon.pid, while it holds the lock.
func lockHolder(p core.Paths) []int {
	if data, err := os.ReadFile(p.PID); err == nil {
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(data))); pid > 0 && pid != os.Getpid() && proc.Alive(pid) && daemonRunning(p) && mayBeDaemon(pid) {
			return []int{pid}
		}
	}
	return nil
}

// mayBeDaemon: pid runs a Continuum daemon, as far as its command line
// shows: `continuum daemon`, `continuum watch`, or the menu (`continuum`,
// `continuum interactive`), whose Watch runs the daemon in that process. A
// stale daemon.pid can name a process that took the number since: an
// agent, or Continuum's wrapper (`continuum run`), its terminal, whose end
// would end the agent too. Where the command line can't be read, the lock
// being held is taken as enough.
func mayBeDaemon(pid int) bool {
	args := proc.Args(pid)
	if len(args) == 0 {
		return true
	}
	if !continuumProgram(args[0]) {
		return false
	}
	for _, a := range args[1:] {
		if strings.HasPrefix(a, "-") {
			continue
		}
		switch a {
		case "daemon", "watch", "interactive", "menu", "i":
			return true
		}
		return false // run, __pty-helper, hook, ...: not a daemon
	}
	return true // the menu
}

// anyDaemon: a Continuum daemon runs for this home, whether it holds the
// lock or lost it.
func anyDaemon(p core.Paths) bool { return daemonRunning(p) || len(daemonPIDs(p)) > 0 }

// otherDaemons finds daemons for this home from the process list: those
// whose command is a Continuum program running `daemon` or `watch`, and
// whose environment names this home. Where the environment of another
// process can't be read, it finds none rather than guess.
func otherDaemons(p core.Paths, skip []int) []int {
	if !proc.EnvironSupported() {
		return nil
	}
	list, err := proc.List()
	if err != nil {
		return nil
	}
	self := os.Getpid()
	want := filepath.Clean(p.Home)
	var out []int
	for _, pr := range list {
		if pr.PID == self || containsInt(skip, pr.PID) || !strings.Contains(pr.Line, "continuum") {
			continue
		}
		args := proc.Args(pr.PID)
		if len(args) < 2 || !continuumProgram(args[0]) || !daemonCommand(args[1:]) {
			continue
		}
		if home := continuumHomeOf(proc.Environ(pr.PID)); home == "" || filepath.Clean(home) != want {
			continue
		}
		out = append(out, pr.PID)
	}
	return out
}

// continuumProgram: a Continuum binary (continuum, continuum.exe, or a
// downloaded continuum-darwin-arm64), not a test binary or another tool.
func continuumProgram(path string) bool {
	base := strings.TrimSuffix(filepath.Base(path), ".exe")
	return base == "continuum" || strings.HasPrefix(base, "continuum-")
}

// daemonCommand: the arguments run the daemon (`daemon`, `watch`).
func daemonCommand(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a == "daemon" || a == "watch"
	}
	return false
}

// continuumHomeOf is the Continuum folder a process with environment env
// uses ("" if env is unknown).
func continuumHomeOf(env map[string]string) string {
	if len(env) == 0 {
		return ""
	}
	if h := env["CONTINUUM_HOME"]; h != "" {
		return h
	}
	home := env["HOME"]
	if runtime.GOOS == "windows" && env["USERPROFILE"] != "" {
		home = env["USERPROFILE"]
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".continuum")
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// liveWrappers counts the agent sessions running in Continuum's wrapper.
func liveWrappers(p core.Paths) int {
	entries, err := os.ReadDir(p.Wrappers)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() && deliver.WrapperAlive(p, e.Name()) {
			n++
		}
	}
	return n
}
