//go:build !windows && !darwin && !linux

package proc

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func infoUnix(pid int) (ppid int, name string, ok bool) {
	out, err := Run(2*time.Second, "", "ps", "-o", "ppid=", "-o", "comm=", "-p", strconv.Itoa(pid))
	if err != nil {
		return 0, "", false
	}
	fields := strings.Fields(strings.TrimSpace(out))
	if len(fields) < 2 {
		return 0, "", false
	}
	ppid, _ = strconv.Atoi(fields[0])
	name = strings.Join(fields[1:], " ")
	return ppid, filepath.Base(name), true
}

func listUnix() ([]Process, bool) { return nil, false }

func startTimeUnix(int) (time.Time, bool) { return time.Time{}, false }
