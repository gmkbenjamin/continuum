//go:build linux

package proc

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Parent returns pid's parent from /proc, without starting a program. 0 if
// unknown.
func Parent(pid int) int {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	// pid (comm) state ppid ...; comm may contain spaces and parentheses.
	s := string(data)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return n
}

// Name returns pid's command name, as ps's comm column gives it, from /proc.
// "" if unknown.
func Name(pid int) string {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// infoUnix returns pid's parent pid and command name from /proc without spawning ps.
func infoUnix(pid int) (ppid int, name string, ok bool) {
	if pid <= 0 {
		return 0, "", false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, "", false
	}
	s := string(data)
	open := strings.IndexByte(s, '(')
	closeIdx := strings.LastIndexByte(s, ')')
	if open < 0 || closeIdx <= open {
		return 0, "", false
	}
	f := strings.Fields(s[closeIdx+1:])
	if len(f) < 2 {
		return 0, "", false
	}
	ppid, err = strconv.Atoi(f[1])
	if err != nil {
		return 0, "", false
	}
	name = Name(pid)
	if name == "" {
		name = s[open+1 : closeIdx]
	}
	return ppid, name, true
}

// listUnix reads all processes from /proc without spawning ps.
func listUnix() ([]Process, bool) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	ps := make([]Process, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		data, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil || len(data) == 0 {
			continue
		}
		var args []string
		for _, part := range strings.Split(strings.TrimRight(string(data), "\x00"), "\x00") {
			if part != "" {
				args = append(args, part)
			}
		}
		if len(args) == 0 {
			continue
		}
		ps = append(ps, Process{PID: pid, Args: args, Line: strings.Join(args, " ")})
	}
	return ps, true
}

func startTimeUnix(int) (time.Time, bool) { return time.Time{}, false }
