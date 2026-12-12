package wrapper

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/logx"
)

// LogName is the wrappers' shared log in Continuum's folder.
const LogName = "wrapper.log"

const logMaxBytes = 2 << 20

// wrapLog writes what this wrapper saw and did to wrapper.log, for
// troubleshooting: the daemon only learns the outcome of a resume, and the
// reasons live here. Every resume request is recorded; the rest (limits
// seen, start and exit, what a decision was based on) only while debug
// logging is on. It never quotes the screen: a decision is recorded as sizes
// and flags, a reason without the screen line it cites (see logNote), and a
// limit as the words the rule matched.
type wrapLog struct {
	path, config, prefix string

	mu      sync.Mutex
	checked time.Time
	debug   bool
}

func newWrapLog(p core.Paths, id, harness string) *wrapLog {
	short := id
	if len(short) > 8 {
		short = short[:8]
	}
	return &wrapLog{path: filepath.Join(p.Home, LogName), config: p.Config, prefix: fmt.Sprintf("[%s %s] ", short, harness)}
}

// debugOn re-reads the setting at most once a second, so `continuum debug on`
// reaches wrappers that are already running.
func (l *wrapLog) debugOn() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now(); now.Sub(l.checked) >= time.Second {
		l.checked = now
		cfg, _ := core.LoadConfig(l.config)
		l.debug = cfg.Debug()
	}
	return l.debug
}

func (l *wrapLog) infof(format string, args ...any) {
	if l == nil {
		return
	}
	logx.AppendLine(l.path, logMaxBytes, logx.Info, l.prefix+fmt.Sprintf(format, args...))
}

func (l *wrapLog) debugf(format string, args ...any) {
	if l == nil || !l.debugOn() {
		return
	}
	logx.AppendLine(l.path, logMaxBytes, logx.Debug, l.prefix+fmt.Sprintf(format, args...))
}

// logQuote shortens text for one log line.
func logQuote(s string) string {
	s = normalise(s)
	if r := []rune(s); len(r) > 80 {
		s = string(r[:79]) + "…"
	}
	return fmt.Sprintf("%q", s)
}

var quotedScreenLine = regexp.MustCompile(`\s*\("(?:[^"\\]|\\.)*"\)`)

// logNote is the reason a resume was declined, for the log. The daemon's copy
// of the reason quotes the screen line that looked like an open menu, and
// that line can be the input box with an unsent draft in it: the log says
// that a menu was seen, not what the line said.
func logNote(note string) string {
	return quotedScreenLine.ReplaceAllString(note, "")
}
