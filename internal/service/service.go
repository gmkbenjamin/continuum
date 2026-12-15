// Package service registers the Continuum daemon to start at login:
// a launchd agent on macOS, a systemd user unit on Linux and a scheduled task
// on Windows.
package service

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/proc"
)

const (
	label    = "dev.continuum.daemon"
	unitName = "continuum.service"
	taskName = "Continuum"
)

// Plan describes what Install will do, for --dry-run and for tests.
type Plan struct {
	File    string
	Content string
	// Commands register the login item; Start (re)starts the daemon through
	// it now. Registering alone leaves a stopped daemon stopped until login.
	Commands [][]string
	Start    [][]string
}

func xmlEsc(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

// MakePlan builds the service definition for this OS.
//
// Stopping the daemon must never end a session. A closed session is resumed
// with the agent's own command (`codex exec resume`, `claude --bg --resume`,
// ...), and the agent then works on as a child of the daemon. By default
// launchd kills what is left in the job's process group when the daemon
// exits, and systemd everything in the unit's cgroup, even processes in a
// session of their own. AbandonProcessGroup and KillMode=process limit a stop
// to the daemon itself.
func MakePlan(bin string, p core.Paths) (Plan, error) {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		file := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
		content := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + label + `</string>
  <key>ProgramArguments</key>
  <array><string>` + xmlEsc(bin) + `</string><string>daemon</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>ProcessType</key><string>Standard</string>
  <key>AbandonProcessGroup</key><true/>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key><string>` + xmlEsc(proc.AugmentedPATH()) + `</string>
    <key>CONTINUUM_HOME</key><string>` + xmlEsc(p.Home) + `</string>
  </dict>
  <key>StandardOutPath</key><string>` + xmlEsc(filepath.Join(p.Home, "daemon.stderr.log")) + `</string>
  <key>StandardErrorPath</key><string>` + xmlEsc(filepath.Join(p.Home, "daemon.stderr.log")) + `</string>
</dict>
</plist>
`
		uid := strconv.Itoa(os.Getuid())
		// launchd reads the file at the next login by itself; loading it now
		// (bootstrap) also starts it, as RunAtLoad says.
		return Plan{File: file, Content: content, Start: [][]string{
			{"launchctl", "bootout", "gui/" + uid + "/" + label},
			{"launchctl", "bootstrap", "gui/" + uid, file},
		}}, nil
	case "linux", "freebsd":
		dir := os.Getenv("XDG_CONFIG_HOME")
		if dir == "" {
			dir = filepath.Join(home, ".config")
		}
		file := filepath.Join(dir, "systemd", "user", unitName)
		content := fmt.Sprintf(`[Unit]
Description=Continuum - keeps AI coding agents working through usage limits

[Service]
ExecStart=%s daemon
Restart=on-failure
RestartSec=10
KillMode=process
Environment=%s
Environment=%s

[Install]
WantedBy=default.target
`, systemdQuote(bin), systemdEnv("PATH", proc.AugmentedPATH()), systemdEnv("CONTINUUM_HOME", p.Home))
		return Plan{File: file, Content: content, Commands: [][]string{
			{"systemctl", "--user", "daemon-reload"},
			{"systemctl", "--user", "enable", unitName},
		}, Start: [][]string{
			{"systemctl", "--user", "restart", unitName}, // picks up a new binary
		}}, nil
	case "windows":
		tr := `"` + bin + `" daemon`
		return Plan{Commands: [][]string{
			{"schtasks", "/Create", "/F", "/TN", taskName, "/SC", "ONLOGON", "/RL", "LIMITED", "/TR", tr},
		}, Start: [][]string{
			{"schtasks", "/End", "/TN", taskName}, // stops an older daemon; may fail if none runs
			{"schtasks", "/Run", "/TN", taskName},
		}}, nil
	}
	return Plan{}, fmt.Errorf("automatic start is not supported on %s; run `continuum daemon` from your login scripts", runtime.GOOS)
}

func systemdQuote(s string) string {
	s = strings.ReplaceAll(s, "%", "%%") // systemd expands %-specifiers
	if strings.ContainsAny(s, " \t\"'\\") {
		return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
	}
	return s
}

// Install writes and registers the service. start also starts the daemon
// through it now; without it, a daemon you stopped stays stopped until your
// next login.
func Install(bin string, p core.Paths, start bool) (Plan, error) {
	plan, err := MakePlan(bin, p)
	if err != nil {
		return plan, err
	}
	if plan.File != "" {
		if err := os.MkdirAll(filepath.Dir(plan.File), 0o755); err != nil {
			return plan, err
		}
		if err := core.WriteFileAtomic(plan.File, []byte(plan.Content), 0o644); err != nil {
			return plan, err
		}
	}
	for _, c := range plan.Commands {
		if _, err := proc.Run(30*time.Second, "", c...); err != nil {
			return plan, fmt.Errorf("%s: %w", strings.Join(c, " "), err)
		}
	}
	if !start {
		return plan, nil
	}
	for i, c := range plan.Start {
		_, err := proc.Run(30*time.Second, "", c...)
		// The first command stops a previous copy, and fails if none runs.
		if err != nil && i > 0 {
			return plan, fmt.Errorf("%s: %w", strings.Join(c, " "), err)
		}
		if err != nil && i == 0 && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
			return plan, fmt.Errorf("%s: %w", strings.Join(c, " "), err)
		}
	}
	return plan, nil
}

// Uninstall stops and removes the service.
func Uninstall(p core.Paths) error {
	plan, err := MakePlan("continuum", p)
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		_, _ = proc.Run(30*time.Second, "", "launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+label)
	case "windows":
		_, _ = proc.Run(30*time.Second, "", "schtasks", "/End", "/TN", taskName)
		_, _ = proc.Run(30*time.Second, "", "schtasks", "/Delete", "/F", "/TN", taskName)
	default:
		_, _ = proc.Run(30*time.Second, "", "systemctl", "--user", "disable", "--now", unitName)
	}
	if plan.File != "" {
		if err := os.Remove(plan.File); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// Installed reports whether the service definition exists.
func Installed(p core.Paths) bool {
	plan, err := MakePlan("continuum", p)
	if err != nil {
		return false
	}
	if plan.File != "" {
		// The login item of this Continuum (the same CONTINUUM_HOME), not
		// one another Continuum folder installed.
		data, err := os.ReadFile(plan.File)
		return err == nil && strings.Contains(string(data), p.Home)
	}
	_, err = proc.Run(10*time.Second, "", "schtasks", "/Query", "/TN", taskName)
	return err == nil
}

// StopsOnlyDaemon reports whether stopping the daemon leaves the processes
// it started running (see MakePlan). False for a login item written by a
// version before 0.23.1, whose stop could end a session resumed in the
// background; true when there is no login item, or on Windows.
func StopsOnlyDaemon(p core.Paths) bool {
	plan, err := MakePlan("continuum", p)
	if err != nil || plan.File == "" {
		return true
	}
	data, err := os.ReadFile(plan.File)
	if err != nil || !strings.Contains(string(data), p.Home) {
		return true // no login item of this Continuum
	}
	for _, key := range []string{"<key>AbandonProcessGroup</key><true/>", "\nKillMode=process\n"} {
		if strings.Contains(plan.Content, key) {
			return strings.Contains(string(data), key)
		}
	}
	return true
}

// systemdEnv quotes one Environment= assignment: the whole of it in double
// quotes, with %, \ and " escaped, so paths with spaces or % survive.
func systemdEnv(name, value string) string {
	v := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(name + "=" + value)
	return `"` + v + `"`
}
