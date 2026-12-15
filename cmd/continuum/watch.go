package main

// The daemon, run either in the background (`continuum daemon`, started at
// login or by hooks) or in the foreground with readable output
// (`continuum watch`, the standalone mode).

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/daemon"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/logx"
	"github.com/continuum-dev/continuum/internal/proc"
	"github.com/continuum-dev/continuum/internal/rules"
	"github.com/continuum-dev/continuum/internal/scope"
	"github.com/continuum-dev/continuum/internal/store"
	"github.com/continuum-dev/continuum/internal/wrapper"
	"golang.org/x/term"
)

type daemonOptions struct {
	Once, Debug, Watch bool
}

func runDaemon(o daemonOptions) error {
	p := core.GetPaths()
	if err := p.Ensure(); err != nil {
		return err
	}
	cfg, _ := core.LoadConfig(p.Config)
	lock, err := takeLock(p.Lock)
	if err != nil {
		if errors.Is(err, store.ErrLocked) {
			if o.Watch {
				return fmt.Errorf("Continuum is already running in the background. Follow it with `continuum logs -f`, or stop it and watch here with `continuum watch --takeover`")
			}
			fmt.Println("continuum daemon is already running")
			return nil
		}
		return err
	}
	defer lock.Close()
	if launchedByService() || o.Watch || term.IsTerminal(int(os.Stdin.Fd())) {
		// Started at login, or by you (`continuum watch`, or `continuum
		// daemon` in a terminal): `continuum stop` lasted until now, and its
		// wrappers would otherwise go on typing nothing.
		_ = os.Remove(stoppedPath(p))
	}
	exportAgentHomes(cfg)
	_ = os.WriteFile(p.BinRecord, []byte(self()), 0o600)

	level := daemon.LogLevel(cfg)
	if o.Debug {
		level = logx.Debug
	}
	var sinks []logx.Sink
	if lf, err := logx.OpenFile(p.Log, 5<<20); err == nil {
		defer lf.Close()
		sinks = append(sinks, logx.Sink{W: lf, Level: level})
	}
	tty := term.IsTerminal(int(os.Stdout.Fd()))
	if o.Watch || tty {
		sinks = append(sinks, logx.Sink{W: os.Stdout, Level: level, Human: true, Color: tty})
	}

	logger := logx.New(sinks...)
	d, err := daemon.New(p)
	if err != nil {
		logger.Errorf("daemon startup: %v", err)
		return err
	}
	if err := core.WriteFileAtomic(p.PID, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return err
	}
	defer os.Remove(p.PID)
	d.Log = logger
	// `continuum debug on|off` applies while the daemon runs, unless this
	// run asked for debug itself.
	d.LogLevelFollowsConfig = !o.Debug
	d.Compat = daemon.LoadCompat(p)
	d.PublishSnapshot = true
	if o.Once {
		d.Tick()
		return nil
	}
	if o.Watch {
		printWatchHeader(p, cfg, level)
	}
	warnCapabilities(d)
	stop, done := make(chan struct{}), make(chan struct{})
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	// Give Ctrl+C back afterwards (the interactive menu runs watch, then
	// carries on).
	defer signal.Stop(sig)
	defer close(done)
	go func() {
		select {
		case <-sig:
			close(stop)
		case <-done:
			return
		}
		if !o.Watch {
			return
		}
		// A resume under way is finished first, never cut off halfway; an
		// agent's command may take a while to answer. Say so, and let a
		// second Ctrl+C quit at once.
		select {
		case <-done:
			return
		case <-time.After(time.Second):
			fmt.Println("\nStopping once the current step is done (a resume is never cut off halfway). Ctrl+C again quits now.")
		}
		select {
		case <-done:
		case <-sig:
			os.Exit(130)
		}
	}()
	d.Run(stop)
	if o.Watch {
		fmt.Printf("\nStopped. Limits that reset while Continuum isn't running are caught up the next\ntime it runs (up to %d hours back).\n", int(cfg.CatchUp().Hours()))
	}
	return nil
}

// exportAgentHomes passes the agents' folders set in config.json to the
// agents' own commands the daemon runs (session lists, resume commands): a
// daemon started at login doesn't have the variables your shell sets, and
// those commands would otherwise look in the default folders. A default
// folder is left implicit (Claude Code reads some files elsewhere when
// CLAUDE_CONFIG_DIR is set, even to ~/.claude).
func exportAgentHomes(cfg core.Config) {
	home, _ := os.UserHomeDir()
	for _, a := range []struct{ env, dir, def string }{
		{"CLAUDE_CONFIG_DIR", cfg.ClaudeHome, ".claude"},
		{"CODEX_HOME", cfg.CodexHome, ".codex"},
		{"GROK_HOME", cfg.GrokHome, ".grok"},
	} {
		if a.dir != "" && filepath.Clean(a.dir) != filepath.Join(home, a.def) {
			_ = os.Setenv(a.env, a.dir)
		}
	}
}

// takeLock takes the daemon lock. `status`, hooks and `start` test whether a
// daemon runs by taking the lock for an instant; a daemon starting in that
// instant would wrongly see another one and exit, so it tries again for a
// moment first.
func takeLock(path string) (*os.File, error) {
	f, err := store.Lock(path)
	for i := 0; i < 10 && errors.Is(err, store.ErrLocked); i++ {
		time.Sleep(50 * time.Millisecond)
		f, err = store.Lock(path)
	}
	return f, err
}

func printWatchHeader(p core.Paths, cfg core.Config, level logx.Level) {
	sc, _ := scope.Load(p)
	var agents []string
	for _, a := range shellHookAgents() {
		if r := rulesOrNil(p); r != nil {
			agents = append(agents, r.Harness(a.Harness).DisplayName)
		}
	}
	scopeText := "every session"
	if sc.Mode == scope.ModeChosen {
		scopeText = fmt.Sprintf("chosen sessions only (%d)", len(sc.Chosen))
	}
	awake := "off"
	if h := cfg.KeepAwake(); h > 0 {
		awake = fmt.Sprintf("on (when a resume is within %dh)", int(h.Hours()))
	}
	fmt.Printf("Continuum %s · watching in this terminal. Press Ctrl+C to stop.\n", core.Version)
	if len(agents) > 0 {
		fmt.Printf("  agents:      %s\n", strings.Join(agents, ", "))
	}
	fmt.Printf("  scope:       %s\n", scopeText)
	fmt.Printf("  keep-awake:  %s\n", awake)
	fmt.Printf("  log:         %s (level: %s)\n", tildePath(p.Log), level)
	if cfg.DryRun {
		fmt.Println("  dry run:     on (nothing is typed or run)")
	}
	fmt.Println()
}

func cmdWatch(args []string) error {
	fs := newFlagSet("watch")
	debug := fs.Bool("debug", false, "Also show why: every event, check and delivery route.")
	takeover := fs.Bool("takeover", false, "If Continuum is already running in the background, stop it and watch here instead.")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	p := core.GetPaths()
	if *takeover && anyDaemon(p) {
		if !stopDaemon(p) {
			return errors.New("the background daemon hasn't stopped yet: it is finishing a resume. Try again in a minute")
		}
		fmt.Println("Stopped the background daemon; watching here instead.")
		fmt.Println()
	}
	return runDaemon(daemonOptions{Watch: true, Debug: *debug})
}

func cmdLogs(args []string) error {
	fs := newFlagSet("logs")
	follow := fs.Bool("f", false, "Keep printing new lines as they are written (Ctrl+C to stop).")
	n := fs.Int("n", 40, "How many of the last `LINES` to show.")
	hooksLog := fs.Bool("hooks", false, "Show hooks.log (one line per agent hook call, written when debug logging is on) instead of daemon.log.")
	wrapperLog := fs.Bool("wrapper", false, "Show wrapper.log (each resume typed into a terminal by `continuum run`; with debug logging on, also the limits it saw and what each decision was based on) instead of daemon.log.")
	grep := fs.String("grep", "", "Only lines containing `TEXT`, ignoring case: a session's short id, a folder, \"warn\".")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *hooksLog && *wrapperLog {
		return errors.New("choose one of --hooks and --wrapper")
	}
	p := core.GetPaths()
	path := p.Log
	switch {
	case *hooksLog:
		path = filepath.Join(p.Home, "hooks.log")
	case *wrapperLog:
		path = filepath.Join(p.Home, wrapper.LogName)
	}
	f, err := os.Open(path)
	if err != nil {
		hint := ""
		if *hooksLog {
			hint = " (it is written while debug logging is on: `continuum debug on`)"
		}
		return fmt.Errorf("no log yet at %s%s", tildePath(path), hint)
	}
	defer f.Close()
	want := strings.ToLower(*grep)
	match := func(line string) bool {
		return want == "" || strings.Contains(strings.ToLower(line), want)
	}
	for _, l := range tailLines(f, *n, match) {
		fmt.Println(l)
	}
	if !*follow {
		return nil
	}
	off, _ := f.Seek(0, io.SeekEnd)
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadString('\n')
		if err == nil {
			if match(line) {
				fmt.Print(line)
			}
			off += int64(len(line))
			continue
		}
		time.Sleep(300 * time.Millisecond)
		// The log rotated: start again at the top of the new file.
		if st, serr := os.Stat(path); serr == nil && st.Size() < off {
			f.Close()
			if f, err = os.Open(path); err != nil {
				return err
			}
			r, off = bufio.NewReader(f), 0
		}
	}
}

// tailLines returns the last n lines that match (nil: every line).
func tailLines(r io.Reader, n int, match func(string) bool) []string {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var ring []string
	for sc.Scan() {
		if match != nil && !match(sc.Text()) {
			continue
		}
		ring = append(ring, sc.Text())
		if len(ring) > n {
			ring = ring[1:]
		}
	}
	return ring
}

// ensureDaemon starts the background daemon from hooks and `continuum run`,
// unless the user chose standalone mode (autostart_daemon: false).
func ensureDaemon() {
	defer func() { _ = recover() }()
	p := core.GetPaths()
	cfg, _ := core.LoadConfig(p.Config)
	if !cfg.AutostartEnabled() || stoppedByUser(p) || daemonRunning(p) {
		return
	}
	_, _ = proc.StartDetached([]string{self(), "daemon"}, p.Home, deliver.CleanEnv(os.Environ()), p.Home+"/daemon.stderr.log")
}

func rulesOrNil(p core.Paths) *rules.Rules {
	r, _ := rules.Cached(p.Rules)
	return r
}

// `continuum stop` leaves a note so that hooks don't start the daemon again
// straight away. `continuum start`, and the start at the next login, remove it.
func stoppedPath(p core.Paths) string { return p.Stopped() }

func stoppedByUser(p core.Paths) bool {
	_, stopped := core.StoppedSince(p)
	return stopped
}

// launchedByService: started by launchd or systemd (at login), not by hand.
// A systemd user unit's parent is the user's service manager ($MANAGERPID),
// not pid 1. A terminal systemd started passes these variables on too, but
// there the parent is a shell.
func launchedByService() bool {
	if strings.Contains(os.Getenv("XPC_SERVICE_NAME"), "continuum") {
		return true
	}
	if os.Getenv("INVOCATION_ID") == "" {
		return false
	}
	ppid := os.Getppid()
	return ppid == 1 || os.Getenv("MANAGERPID") == strconv.Itoa(ppid)
}
