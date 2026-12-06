package proc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/continuum-dev/continuum/internal/ansi"
)

type helpCacheEntry struct {
	fp      string
	out     string
	fetched time.Time
}

var (
	helpCacheMu sync.Mutex
	helpCache   = map[string]helpCacheEntry{}
)

func helpBinaryFingerprint(bin string) string {
	path := bin
	if !strings.ContainsAny(path, `/\`) {
		if resolved, err := LookPath(bin); err == nil {
			path = resolved
		}
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	st, err := os.Stat(real)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s|%d|%d", real, st.Size(), st.ModTime().UnixNano())
}

// CurrentHelp reads fresh help, since a launcher can outlive the CLI behind
// it. Callers must verify a subcommand in the top-level help before passing it.
func CurrentHelp(bin string, sub ...string) string {
	out, _ := runHelp(bin, sub...)
	return out
}

// CachedHelp returns bin's --help output, reusing a recent result while the
// executable's resolved path, size, and mtime are unchanged and within ttl.
// This avoids repeatedly spawning heavy agent CLIs on polling paths.
func CachedHelp(bin string, ttl time.Duration, sub ...string) string {
	fp := helpBinaryFingerprint(bin)
	if fp == "" || ttl <= 0 {
		return CurrentHelp(bin, sub...)
	}
	key := bin + "\x00" + strings.Join(sub, "\x00")
	now := time.Now()
	helpCacheMu.Lock()
	if ent, ok := helpCache[key]; ok && ent.fp == fp && now.Sub(ent.fetched) < ttl {
		helpCacheMu.Unlock()
		return ent.out
	}
	helpCacheMu.Unlock()

	out, ok := runHelp(bin, sub...)
	if ok {
		helpCacheMu.Lock()
		helpCache[key] = helpCacheEntry{fp: fp, out: out, fetched: time.Now()}
		helpCacheMu.Unlock()
	}
	return out
}

func runHelp(bin string, sub ...string) (string, bool) {
	argv := append([]string{bin}, sub...)
	argv = append(argv, "--help")
	out, err := run(20*time.Second, "", append(os.Environ(), "MUSE_NO_AUTO_UPDATE=1"), argv...)
	if err != nil {
		return "", false
	}
	return ansi.Strip(out), true
}

// HelpLists matches a command row or option declaration. Agent CLIs can
// interpret an unknown command as a prompt, so a mention in prose is insufficient.
func HelpLists(help, name string) bool {
	commands := false
	rowIndent := -1
	for line := range strings.SplitSeq(help, "\n") {
		row := strings.TrimSpace(line)
		if row == "" {
			continue
		}
		if line == strings.TrimLeft(line, " \t") {
			switch strings.ToLower(row) {
			case "commands:", "available commands:", "subcommands:":
				commands = true
				rowIndent = -1
			default:
				commands = false
			}
			continue
		}
		fields := strings.Fields(row)
		if commands {
			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			if rowIndent == -1 {
				rowIndent = indent
			}
			if indent == rowIndent && fields[0] == name {
				return true
			}
		} else if strings.HasPrefix(name, "-") {
			for _, f := range fields {
				if !strings.HasPrefix(f, "-") {
					break
				}
				option, _, _ := strings.Cut(strings.TrimRight(f, ","), "=")
				if option == name {
					return true
				}
			}
		}
	}
	return false
}
