package main

// `continuum debug`: turn the detailed logs on and off, and say where the
// logs are. The daemon, running wrappers and hooks all follow the setting
// within seconds, so nothing needs restarting.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/logx"
	"github.com/continuum-dev/continuum/internal/wrapper"
)

const debugUsage = `usage: continuum debug [on|off]

  continuum debug        whether debug logging is on, and where the logs are
  continuum debug on     also log why: every event, check and delivery route
  continuum debug off    back to the normal log`

// logFiles are the records Continuum keeps, in the order a problem is
// usually read: what happened, then why.
func logFiles(p core.Paths) []struct{ Name, Path, What, Show string } {
	return []struct{ Name, Path, What, Show string }{
		{"history.jsonl", p.History, "every limit and resume, in plain words", "continuum history"},
		{"daemon.log", p.Log, "what the daemon did; with debug on, also why", "continuum logs"},
		{wrapper.LogName, filepath.Join(p.Home, wrapper.LogName), "each resume typed into a terminal; with debug on, what it was based on", "continuum logs --wrapper"},
		{"hooks.log", filepath.Join(p.Home, "hooks.log"), "one line per agent hook call, while debug is on", "continuum logs --hooks"},
		{"daemon.stderr.log", filepath.Join(p.Home, "daemon.stderr.log"), "anything the background daemon printed outside its log (a crash, say)", ""},
	}
}

func cmdDebug(args []string) error {
	p := core.GetPaths()
	cfg, err := core.LoadConfig(p.Config)
	if len(args) == 0 {
		state := "off (log level: " + logx.ParseLevel(cfg.LogLevel).String() + ")"
		if cfg.Debug() {
			state = "on"
			if !cfg.DebugConfigured() {
				state = "on for this shell (CONTINUUM_DEBUG or CONTINUUM_LOG_LEVEL is set)"
			}
		}
		if err != nil {
			state = fmt.Sprintf("unknown: %s is unreadable (%v)", tildePath(p.Config), err)
		}
		fmt.Printf("Debug logging: %s\n\n", state)
		for _, lf := range logFiles(p) {
			size := "none yet"
			if st, err := os.Stat(lf.Path); err == nil {
				size = humanBytes(st.Size())
			}
			fmt.Printf("  %-25s %s (%s): %s\n", lf.Show, lf.Name, size, lf.What)
		}
		fmt.Printf("\nIn %s. To look into a problem: `continuum debug on`, let it happen again,\n`continuum diagnose -o report.md`, then `continuum debug off`.\n", tildePath(p.Home))
		return nil
	}
	if len(args) != 1 {
		return errors.New(debugUsage)
	}
	if err != nil {
		return fmt.Errorf("%s is unreadable, not changing it: %w", tildePath(p.Config), err)
	}
	switch strings.ToLower(args[0]) {
	case "on", "yes", "true", "1":
		if cfg.DebugConfigured() {
			fmt.Println("Debug logging is already on.")
			return nil
		}
		if err := setConfigKey(p, "log_level", "debug"); err != nil {
			return err
		}
		if was := strings.TrimSpace(cfg.LogLevel); was != "" {
			fmt.Printf("(log_level was %q; `continuum debug off` goes back to the default, info.)\n", was)
		}
		fmt.Println("Debug logging is on. The daemon, open sessions and hooks pick it up within seconds;")
		fmt.Println("nothing needs restarting.")
		fmt.Println("  continuum logs -f            follow what the daemon does and why")
		fmt.Println("  continuum logs --wrapper     what was seen and typed in each terminal")
		fmt.Println("  continuum diagnose           one report with all of it, for a bug report")
		fmt.Println("Turn it off with `continuum debug off`. The logs rotate, so leaving it on is safe.")
		if !daemonRunning(p) {
			fmt.Println("(The daemon is not running: `continuum start`, or `continuum watch` to see it live.)")
		}
	case "off", "no", "false", "0":
		if !cfg.DebugConfigured() {
			fmt.Println("Debug logging is already off.")
		} else {
			if err := setConfigKey(p, "log_level", nil); err != nil {
				return err
			}
			fmt.Println("Debug logging is off. Continuum logs what it does, not every check behind it.")
		}
		if cfg.Debug() && !cfg.DebugConfigured() {
			fmt.Println("CONTINUUM_DEBUG or CONTINUUM_LOG_LEVEL is set in this shell and still turns it on for commands run here.")
		}
	default:
		return errors.New(debugUsage)
	}
	return nil
}
