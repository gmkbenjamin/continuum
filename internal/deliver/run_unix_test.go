//go:build !windows

package deliver

import (
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// pgid runs a shell through runIn and returns its pid and process group.
func pgid(t *testing.T, own bool) (pid, group string) {
	t.Helper()
	out, err := runIn("", nil, 10*time.Second, []string{"/bin/sh", "-c", `echo $$ $(ps -o pgid= -p $$)`}, own)
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		t.Fatalf("unexpected output %q", out)
	}
	return f[0], f[1]
}

// An agent's own command the daemon runs (`claude --bg --resume`, `codex
// queue`) has a process group of its own, so stopping the daemon (Ctrl+C in
// `continuum watch`, launchd ending its job) reaches neither it nor the
// session it leaves running.
func TestDaemonRunsAgentCommandInOwnProcessGroup(t *testing.T) {
	pid, group := pgid(t, true)
	if group != pid {
		t.Fatalf("the command runs in process group %s, not its own (pid %s)", group, pid)
	}
	if group == strconv.Itoa(syscall.Getpgrp()) {
		t.Fatal("the command shares the daemon's process group")
	}
}

// `continuum send` waits for the command in the foreground: it stays in the
// caller's process group, so Ctrl+C there still cancels it.
func TestSendKeepsAgentCommandInCallersGroup(t *testing.T) {
	if _, group := pgid(t, false); group != strconv.Itoa(syscall.Getpgrp()) {
		t.Fatalf("the command left the caller's process group (%s, caller %d): Ctrl+C would no longer cancel it", group, syscall.Getpgrp())
	}
}
