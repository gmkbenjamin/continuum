// Package live finds out whether an agent session is still open right now,
// where, and whether it is busy. Continuum uses this to keep its promise of
// never starting a second copy of a session: commands that would launch the
// agent again are only used once the original is no longer open.
//
// Sources, all described in the rules so an agent update is a data change:
//   - a command that lists open sessions as JSON (claude agents --json),
//   - a registry directory with one JSON file per running process,
//   - a process scan (agents without either, such as Codex).
package live

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/continuum-dev/continuum/internal/proc"
	"github.com/continuum-dev/continuum/internal/rules"
)

// Session is one open session.
type Session struct {
	SessionID  string `json:"session_id"`
	ShortID    string `json:"short_id,omitempty"`
	PID        int    `json:"pid,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	Kind       string `json:"kind,omitempty"`   // interactive, background, ...
	Status     string `json:"status,omitempty"` // busy, idle, blocked, ...
	Tmux       string `json:"tmux,omitempty"`
	Entrypoint string `json:"entrypoint,omitempty"`
	Name       string `json:"name,omitempty"`
	WaitingFor string `json:"waiting_for,omitempty"` // e.g. "dialog open"
	Version    string `json:"version,omitempty"`
	// StatusSince is when Status last changed, when the source says.
	StatusSince time.Time `json:"status_since,omitempty"`
	// StartedAt: when the process started, when the source says.
	StartedAt time.Time `json:"started_at,omitzero"`
}

// Dormant reports whether a listed background session has stopped running.
func (s Session) Dormant(backgroundKinds []string) bool {
	return s.PID <= 0 && contains(backgroundKinds, s.Kind)
}

// State is what is known about one session.
type State struct {
	// Checked: at least one source answered, so Open is a real answer.
	Checked bool `json:"checked"`
	// Open: the session runs somewhere right now.
	Open bool `json:"open"`
	// Background: it runs in the agent's own background service.
	Background bool `json:"background,omitempty"`
	// Busy: the agent reports it is working.
	Busy bool `json:"busy,omitempty"`
	// Dormant: a background session the agent knows of but whose process is
	// not running. Continuing it under its own id does not start a copy, and
	// attaching to it would restart it behind a confirmation menu.
	Dormant bool `json:"dormant,omitempty"`
	// MovedOn: the process the session ran in now holds a different session
	// (the user cleared or switched conversations).
	MovedOn bool     `json:"moved_on,omitempty"`
	Session *Session `json:"session,omitempty"`
	Source  string   `json:"source,omitempty"`
	// ProcessMatch means the process names the session explicitly. A process
	// found by directory alone can block a native resume but can't route input.
	ProcessMatch bool `json:"process_match,omitempty"`
	// DesktopApp names the desktop app that holds (or may hold) the session.
	DesktopApp string `json:"desktop_app,omitempty"`
	// OnlyDesktop: open only in the sense that the desktop app may hold it;
	// no process of the agent is known to.
	OnlyDesktop bool `json:"only_desktop,omitempty"`
	// Authoritative: the answer comes from the agent's own list of open
	// sessions, so "not open" really means closed.
	Authoritative bool `json:"authoritative,omitempty"`
	// Listed: Session is an entry of the agent's own list (command or
	// registry) for this session, naming its process: not a process-scan
	// guess or a "the recorded process is alive" stand-in.
	Listed bool `json:"listed,omitempty"`
}

// Query identifies the session to look up.
type Query struct {
	SessionID string
	Cwd       string
	PID       int    // pid recorded by a hook, if any
	Bin       string // the agent's executable
	Homes     map[string]string
	// Entrypoint is where the session was started (cli, claude-desktop, ...).
	Entrypoint string
	// TrustRegistry lists desktop apps whose sessions the agent's own session
	// list is known to include (learned for the app's current version). For
	// those, "not listed" means closed; for others, a running app may hold it.
	TrustRegistry map[string]bool
}

// Finder looks sessions up. Its functions can be replaced in tests.
type Finder struct {
	Run     func(timeout time.Duration, argv ...string) (string, error)
	Procs   func() ([]proc.Process, error)
	Args    func(pid int) []string
	Cwd     func(pid int) string
	Alive   func(pid int) bool
	HelpOK  func(bin string, tokens []string) bool
	Timeout time.Duration

	cache *finderCache
}

type cachedList struct {
	sessions []Session
	ok       bool
}

type finderCache struct {
	mu           sync.Mutex
	procsDone    bool
	procs        []proc.Process
	procsErr     error
	cwd          map[int]string
	args         map[int][]string
	alive        map[int]bool
	helpOK       map[string]bool
	command      map[string]cachedList
	registryDir  map[string]cachedList
	registryFile map[string]cachedList
}

// Cached returns a Finder sharing f's callbacks that memoizes expensive
// lookups (process list, working directories, args, external session commands,
// and registry reads) for the lifetime of a single resolution pass.
func (f *Finder) Cached() *Finder {
	if f == nil {
		return nil
	}
	if f.cache != nil {
		return f
	}
	c := &finderCache{
		cwd:          map[int]string{},
		args:         map[int][]string{},
		alive:        map[int]bool{},
		helpOK:       map[string]bool{},
		command:      map[string]cachedList{},
		registryDir:  map[string]cachedList{},
		registryFile: map[string]cachedList{},
	}
	cp := *f
	cp.cache = c
	if orig := f.Procs; orig != nil {
		cp.Procs = func() ([]proc.Process, error) {
			c.mu.Lock()
			if c.procsDone {
				ps, err := c.procs, c.procsErr
				c.mu.Unlock()
				return ps, err
			}
			c.mu.Unlock()
			ps, err := orig()
			c.mu.Lock()
			c.procs, c.procsErr, c.procsDone = ps, err, true
			c.mu.Unlock()
			return ps, err
		}
	}
	if orig := f.Cwd; orig != nil {
		cp.Cwd = func(pid int) string {
			c.mu.Lock()
			if v, ok := c.cwd[pid]; ok {
				c.mu.Unlock()
				return v
			}
			c.mu.Unlock()
			v := orig(pid)
			c.mu.Lock()
			c.cwd[pid] = v
			c.mu.Unlock()
			return v
		}
	}
	if orig := f.Args; orig != nil {
		cp.Args = func(pid int) []string {
			c.mu.Lock()
			if v, ok := c.args[pid]; ok {
				c.mu.Unlock()
				return v
			}
			c.mu.Unlock()
			v := orig(pid)
			c.mu.Lock()
			c.args[pid] = v
			c.mu.Unlock()
			return v
		}
	}
	if orig := f.Alive; orig != nil {
		cp.Alive = func(pid int) bool {
			c.mu.Lock()
			if v, ok := c.alive[pid]; ok {
				c.mu.Unlock()
				return v
			}
			c.mu.Unlock()
			v := orig(pid)
			c.mu.Lock()
			c.alive[pid] = v
			c.mu.Unlock()
			return v
		}
	}
	if orig := f.HelpOK; orig != nil {
		cp.HelpOK = func(bin string, tokens []string) bool {
			key := bin + "\x00" + strings.Join(tokens, "\x00")
			c.mu.Lock()
			if v, ok := c.helpOK[key]; ok {
				c.mu.Unlock()
				return v
			}
			c.mu.Unlock()
			v := orig(bin, tokens)
			c.mu.Lock()
			c.helpOK[key] = v
			c.mu.Unlock()
			return v
		}
	}
	return &cp
}

const helpCacheTTL = 5 * time.Minute

// Default uses the real system.
func Default() *Finder {
	return &Finder{
		Run:   func(t time.Duration, argv ...string) (string, error) { return proc.Run(t, "", argv...) },
		Procs: proc.List,
		Args:  proc.Args,
		Cwd:   proc.Cwd,
		Alive: proc.Alive,
		HelpOK: func(bin string, tokens []string) bool {
			out := proc.CachedHelp(bin, helpCacheTTL)
			for _, t := range tokens {
				if !proc.HelpLists(out, t) {
					return false
				}
			}
			return true
		},
		Timeout: 20 * time.Second,
	}
}

// List returns the open sessions the command and registry sources know of
// (process scans only answer for a given session, so they are not listed).
func (f *Finder) List(h *rules.Harness, q Query) ([]Session, bool) {
	ls := h.LiveSessions
	if ls == nil {
		return nil, false
	}
	var all []Session
	ok := false
	if list, good := f.fromCommand(ls, q); good {
		all, ok = list, true
	}
	if ls.RegistryDir != "" {
		if list, good := f.fromRegistry(expand(ls.RegistryDir, q)); good {
			all, ok = mergeSessions(all, list), true
		}
	}
	if ls.RegistryFile != "" {
		if list, good := f.fromRegistryFile(expand(ls.RegistryFile, q)); good {
			all, ok = mergeSessions(all, list), true
		}
	}
	return all, ok
}

// Lookup reports on q's session for harness h.
func (f *Finder) Lookup(h *rules.Harness, q Query) State {
	st := State{}
	ls := h.LiveSessions
	var all []Session
	var matchedPID int
	listed := 0 // entries before this come from the agent's own list or registry
	if ls != nil {
		if list, ok := f.fromCommand(ls, q); ok {
			st.Checked, st.Source = true, "command"
			all = append(all, list...)
		}
		if ls.RegistryDir != "" {
			if list, ok := f.fromRegistry(expand(ls.RegistryDir, q)); ok {
				if !st.Checked {
					st.Source = "registry"
				}
				st.Checked = true
				all = mergeSessions(all, list)
			}
		}
		if ls.RegistryFile != "" {
			if list, ok := f.fromRegistryFile(expand(ls.RegistryFile, q)); ok {
				if !st.Checked {
					st.Source = "registry"
				}
				st.Checked = true
				all = mergeSessions(all, list)
			}
		}
		listed = len(all)
		if ls.ScanProcesses && q.SessionID != "" {
			if s, match, checked := f.fromProcesses(h, q); checked {
				if !st.Checked {
					st.Source = "processes"
				}
				st.Checked = true
				if s.PID > 0 {
					all = append(all, s)
					if match {
						matchedPID = s.PID
					}
				}
			}
		}
	}
	for i := range all {
		s := &all[i]
		if q.SessionID != "" && s.SessionID == q.SessionID {
			// The same conversation can be open in two processes (resumed
			// again in another pane). The one the hooks last heard from is
			// the one that holds it now; the other is an out-of-date copy.
			// Only the agent's own list can name that process: the process
			// scan's entry is a guess (it may fall back to any agent in the
			// folder), so it never displaces a listed one.
			if st.Session != nil {
				openCopy := ls != nil && st.Session.Dormant(ls.BackgroundKinds) && !s.Dormant(ls.BackgroundKinds)
				recorded := q.PID > 0 && s.PID == q.PID && st.Session.PID != q.PID
				if i >= listed || (!openCopy && !recorded) {
					continue
				}
			}
			st.Open = true
			st.Session = s
			st.ProcessMatch = matchedPID != 0 && st.Source == "processes"
			st.Listed = i < listed
		}
	}
	if st.Session == nil && q.PID > 0 {
		// The recorded process now holds another session: the user moved on.
		for i := range all {
			if all[i].PID == q.PID && all[i].SessionID != "" && all[i].SessionID != q.SessionID {
				st.MovedOn = true
			}
		}
		if !st.MovedOn && st.Source != "command" && f.Alive != nil && f.Alive(q.PID) {
			// No registry entry but the agent's process is alive: still open.
			st.Open = true
			st.Session = &Session{SessionID: q.SessionID, PID: q.PID, Cwd: q.Cwd}
			if !st.Checked {
				st.Checked, st.Source = true, "pid"
			}
		} else if !st.Checked && f.Alive != nil {
			st.Checked, st.Source = true, "pid"
		}
	}
	f.applyDesktop(h, q, &st)
	st.Authoritative = st.Source == "command" || st.Source == "registry"
	if st.Session != nil && ls != nil {
		st.Busy = contains(ls.BusyStates, st.Session.Status)
		st.Background = contains(ls.BackgroundKinds, st.Session.Kind)
		if st.Session.Dormant(ls.BackgroundKinds) {
			st.Open, st.Dormant, st.Busy = false, true, false
		}
	}
	return st
}

func (f *Finder) fromCommand(ls *rules.LiveSessions, q Query) ([]Session, bool) {
	if len(ls.Command) == 0 || q.Bin == "" || len(ls.RequiresHelp) > 0 && (f.HelpOK == nil || !f.HelpOK(q.Bin, ls.RequiresHelp)) {
		return nil, false
	}
	argv := make([]string, len(ls.Command))
	for i, a := range ls.Command {
		argv[i] = expand(a, q)
	}
	var cacheKey string
	if f.cache != nil {
		cacheKey = strings.Join(argv, "\x00")
		f.cache.mu.Lock()
		if hit, ok := f.cache.command[cacheKey]; ok {
			f.cache.mu.Unlock()
			return append([]Session(nil), hit.sessions...), hit.ok
		}
		f.cache.mu.Unlock()
	}
	out, err := f.Run(f.Timeout, argv...)
	if err != nil {
		if f.cache != nil {
			f.cache.mu.Lock()
			f.cache.command[cacheKey] = cachedList{}
			f.cache.mu.Unlock()
		}
		return nil, false
	}
	out = strings.TrimSpace(out)
	// Tolerate banner lines before the JSON.
	for out != "" && out[0] != '[' && out[0] != '{' {
		i := strings.IndexByte(out, '\n')
		if i < 0 {
			if f.cache != nil {
				f.cache.mu.Lock()
				f.cache.command[cacheKey] = cachedList{}
				f.cache.mu.Unlock()
			}
			return nil, false
		}
		out = strings.TrimSpace(out[i+1:])
	}
	var raw []map[string]any
	if strings.HasPrefix(out, "{") {
		// {"sessions": [...]}, as `muse sessions --json` prints
		var wrapped struct {
			Sessions *[]map[string]any `json:"sessions"`
		}
		if json.Unmarshal([]byte(out), &wrapped) != nil || wrapped.Sessions == nil {
			if f.cache != nil {
				f.cache.mu.Lock()
				f.cache.command[cacheKey] = cachedList{}
				f.cache.mu.Unlock()
			}
			return nil, false
		}
		raw = *wrapped.Sessions
	} else if json.Unmarshal([]byte(out), &raw) != nil {
		if f.cache != nil {
			f.cache.mu.Lock()
			f.cache.command[cacheKey] = cachedList{}
			f.cache.mu.Unlock()
		}
		return nil, false
	}
	list := make([]Session, 0, len(raw))
	for _, m := range raw {
		list = append(list, fromMap(m))
	}
	if f.cache != nil {
		f.cache.mu.Lock()
		f.cache.command[cacheKey] = cachedList{sessions: append([]Session(nil), list...), ok: true}
		f.cache.mu.Unlock()
	}
	return list, true
}

func (f *Finder) fromRegistry(dir string) ([]Session, bool) {
	if f.cache != nil {
		f.cache.mu.Lock()
		if hit, ok := f.cache.registryDir[dir]; ok {
			f.cache.mu.Unlock()
			return append([]Session(nil), hit.sessions...), hit.ok
		}
		f.cache.mu.Unlock()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if f.cache != nil {
			f.cache.mu.Lock()
			f.cache.registryDir[dir] = cachedList{}
			f.cache.mu.Unlock()
		}
		return nil, false
	}
	var list []Session
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var m map[string]any
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		s := fromMap(m)
		if s.PID <= 0 || (f.Alive != nil && !f.Alive(s.PID)) {
			continue // a stale file left by a crashed process
		}
		list = append(list, s)
	}
	if f.cache != nil {
		f.cache.mu.Lock()
		f.cache.registryDir[dir] = cachedList{sessions: append([]Session(nil), list...), ok: true}
		f.cache.mu.Unlock()
	}
	return list, true
}

// fromRegistryFile reads a JSON array of open sessions. A missing file means
// no session is open; an unreadable one means nothing is known.
func (f *Finder) fromRegistryFile(path string) ([]Session, bool) {
	if f.cache != nil {
		f.cache.mu.Lock()
		if hit, ok := f.cache.registryFile[path]; ok {
			f.cache.mu.Unlock()
			return append([]Session(nil), hit.sessions...), hit.ok
		}
		f.cache.mu.Unlock()
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if f.cache != nil {
			f.cache.mu.Lock()
			f.cache.registryFile[path] = cachedList{ok: true}
			f.cache.mu.Unlock()
		}
		return nil, true
	}
	if err != nil {
		if f.cache != nil {
			f.cache.mu.Lock()
			f.cache.registryFile[path] = cachedList{}
			f.cache.mu.Unlock()
		}
		return nil, false
	}
	var rows []map[string]any
	if json.Unmarshal(data, &rows) != nil {
		var wrapped struct {
			Sessions []map[string]any `json:"sessions"`
		}
		if json.Unmarshal(data, &wrapped) != nil {
			if f.cache != nil {
				f.cache.mu.Lock()
				f.cache.registryFile[path] = cachedList{}
				f.cache.mu.Unlock()
			}
			return nil, false
		}
		rows = wrapped.Sessions
	}
	var list []Session
	for _, m := range rows {
		s := fromMap(m)
		if s.SessionID == "" || s.PID <= 0 || (f.Alive != nil && !f.Alive(s.PID)) {
			continue // a stale row left by a crashed process
		}
		if s.Kind == "" {
			s.Kind = "interactive"
		}
		list = append(list, s)
	}
	if f.cache != nil {
		f.cache.mu.Lock()
		f.cache.registryFile[path] = cachedList{sessions: append([]Session(nil), list...), ok: true}
		f.cache.mu.Unlock()
	}
	return list, true
}

// fromProcesses finds an agent process that may hold the session. The second
// result distinguishes an explicit resume from a working-directory guess.
func (f *Finder) fromProcesses(h *rules.Harness, q Query) (Session, bool, bool) {
	if f.Procs == nil {
		return Session{}, false, false
	}
	ps, err := f.Procs()
	if err != nil {
		return Session{}, false, false
	}
	self := os.Getpid()
	var matched Session
	ambiguous := false
	var possible Session
	var inDir []proc.Process
	for _, p := range ps {
		if p.PID == self || !isAgentProcess(h, p) {
			continue
		}
		if strings.Contains(p.Line, q.SessionID) {
			s := Session{SessionID: q.SessionID, PID: p.PID, Cwd: q.Cwd, Kind: "interactive"}
			args := p.Args
			if f.Args != nil {
				args = f.Args(p.PID)
			}
			if explicitResumeArg(h.Name, args, q.SessionID) {
				ambiguous = matched.PID > 0
				matched = s
			}
			if possible.PID == 0 {
				possible = s
			}
		}
		inDir = append(inDir, p)
	}
	if matched.PID > 0 {
		return matched, !ambiguous, true
	}
	if possible.PID > 0 {
		return possible, false, true
	}
	if q.Cwd != "" && f.Cwd != nil {
		want := filepath.Clean(q.Cwd)
		unknown := 0
		for _, p := range inDir {
			c := f.Cwd(p.PID)
			if c != "" && filepath.Clean(c) == want {
				return Session{SessionID: q.SessionID, PID: p.PID, Cwd: c, Kind: "interactive"}, false, true
			}
			if c == "" && unknown == 0 && runtime.GOOS == "windows" {
				unknown = p.PID
			}
		}
		if unknown > 0 {
			// Windows doesn't say which folder a process runs in: it may hold
			// the session, so it counts as open. Never a copy.
			return Session{SessionID: q.SessionID, PID: unknown, Cwd: q.Cwd, Kind: "interactive"}, false, true
		}
	} else if len(inDir) > 0 && f.Cwd == nil {
		return Session{SessionID: q.SessionID, PID: inDir[0].PID, Cwd: q.Cwd, Kind: "interactive"}, false, true
	}
	return Session{}, false, true
}

// explicitResumeArg recognizes an explicit CLI resume invocation for id.
// An id elsewhere in argv may be part of a prompt.
func explicitResumeArg(harness string, args []string, id string) bool {
	if id == "" || len(args) < 2 {
		return false
	}
	if harness == "codex" {
		return resumesSession(args, id)
	}
	for i := 1; i < len(args); i++ {
		if (args[i] == "--resume" || args[i] == "-r") && i+1 < len(args) && args[i+1] == id {
			return true
		}
		if v, ok := strings.CutPrefix(args[i], "--resume="); ok && v == id {
			return true
		}
	}
	return false
}

// resumesSession recognizes an explicit `codex resume SESSION_ID`, including
// the npm launcher. An id elsewhere in argv may be part of a prompt.
func resumesSession(args []string, id string) bool {
	if len(args) > 1 && filepath.Base(args[1]) == "codex.js" {
		args = args[1:]
	}
	return len(args) >= 3 && args[1] == "resume" && id != "" && args[2] == id
}

// CodexAppServer reports whether args belong to Codex's backend rather than
// an interactive client. A shared backend can run hooks for many clients.
func CodexAppServer(args []string) bool {
	return len(args) >= 2 && args[1] == "app-server"
}

func isAgentProcess(h *rules.Harness, p proc.Process) bool {
	if len(p.Args) == 0 {
		return false
	}
	named := false
	for i, a := range p.Args {
		if i > 1 {
			break // the program, or the script an interpreter runs
		}
		base := filepath.Base(a)
		base = strings.TrimSuffix(strings.TrimSuffix(base, ".exe"), ".js")
		if h.IsHarnessProcess(base) {
			named = true
		}
	}
	if !named && !h.MatchesCommandLine(p.Line) {
		return false
	}
	if h.LiveSessions == nil {
		return true
	}
	for _, a := range p.Args[1:] {
		for _, x := range h.LiveSessions.ProcessExcludeArgs {
			if a == x || filepath.Base(a) == x {
				return false
			}
		}
	}
	for _, x := range h.LiveSessions.ProcessExcludeArgs {
		if filepath.Base(p.Args[0]) == x {
			return false
		}
	}
	return true
}

// AgentRunning reports whether the agent is open for its user right now: its
// CLI in a terminal, or its desktop app. Helpers and unattended runs (an app
// server, exec or print mode, the agent's own background service) don't
// count: nobody is looking at those. what names what was found. checked is
// false when nothing could be inspected, so running is not an answer.
func (f *Finder) AgentRunning(h *rules.Harness, q Query) (what string, running, checked bool) {
	if h == nil {
		return "", false, false
	}
	var procs []proc.Process
	procsOK := false
	if f.Procs != nil {
		if ps, err := f.Procs(); err == nil {
			procs, procsOK = ps, true
		}
	}
	if procsOK {
		for i := range h.DesktopApps {
			for _, p := range procs {
				// Where the app and the CLI share a program name
				// (codex.exe), a helper of the CLI is not the app.
				if h.DesktopApps[i].MatchesProcess(p.Line) && !unattendedProcess(h, p) {
					return h.DesktopApps[i].Name, true, true
				}
			}
		}
		for _, p := range procs {
			if h.MatchesOpenApp(p.Line) {
				return h.DisplayName + " app (pid " + strconv.Itoa(p.PID) + ")", true, true
			}
		}
	}
	// The agent's own list of open sessions names real, attended sessions.
	ls := h.LiveSessions
	listed := false
	if ls != nil {
		if list, ok := f.List(h, q); ok {
			listed = true
			for _, s := range list {
				if s.PID <= 0 || contains(ls.BackgroundKinds, s.Kind) || h.IgnoredEntrypoint(s.Entrypoint) {
					continue
				}
				if f.Alive != nil && !f.Alive(s.PID) {
					continue
				}
				return h.DisplayName + " (pid " + strconv.Itoa(s.PID) + ")", true, true
			}
		}
	}
	if listed && !ls.ScanProcesses {
		return "", false, true
	}
	if !procsOK {
		return "", false, listed
	}
	self := os.Getpid()
	for _, p := range procs {
		if p.PID == self || appBundleProcess(p) {
			continue
		}
		if _, ok := agentProgram(h, p); ok && !unattendedProcess(h, p) {
			return h.DisplayName + " (pid " + strconv.Itoa(p.PID) + ")", true, true
		}
	}
	return "", false, true
}

// agentProgram: p runs the agent's program, or a script of its name under an
// interpreter. first is the index of its first argument.
func agentProgram(h *rules.Harness, p proc.Process) (first int, ok bool) {
	for i, a := range p.Args {
		if i > 1 {
			break // the program, or the script an interpreter runs
		}
		base := filepath.Base(strings.ReplaceAll(a, `\`, "/"))
		base = strings.TrimSuffix(strings.TrimSuffix(base, ".exe"), ".js")
		if h.IsHarnessProcess(base) {
			return i + 1, true
		}
	}
	if len(p.Args) > 0 && h.MatchesCommandLine(p.Line) {
		return 1, true
	}
	return 0, false
}

// unattendedProcess: p is the agent's program running something nobody is
// looking at: a helper program, subcommand or flag its rules list
// (codex-linux-sandbox, app-server, exec, --print). A subcommand is looked
// for where one can stand, before the first plain word, since the words
// after that are a prompt ("codex fix the debug build"). A word that follows
// a flag may be that flag's value, so the word after it is checked too.
func unattendedProcess(h *rules.Harness, p proc.Process) bool {
	first, ok := agentProgram(h, p)
	if !ok {
		return false
	}
	prog := strings.ToLower(filepath.Base(strings.ReplaceAll(p.Args[first-1], `\`, "/")))
	prog = strings.TrimSuffix(strings.TrimSuffix(prog, ".exe"), ".js")
	if h.LiveSessions == nil {
		return false
	}
	ex := append(append([]string(nil), h.LiveSessions.ProcessExcludeArgs...), h.LiveSessions.UnattendedArgs...)
	if contains(ex, prog) {
		return true
	}
	words, afterFlag := true, false
	for _, a := range p.Args[first:] {
		if strings.HasPrefix(a, "-") {
			name, _, _ := strings.Cut(a, "=")
			if contains(ex, a) || contains(ex, name) {
				return true
			}
			afterFlag = true
			continue
		}
		if words {
			if contains(ex, a) {
				return true
			}
			words = afterFlag
		}
		afterFlag = false
	}
	return false
}

// appBundleProcess: the program is a macOS app's own executable
// (/Applications/Grok Bot.app/Contents/MacOS/Grok Bot), not a CLI. An app
// named like an agent is not that agent's CLI; the desktop apps an agent
// does have are named in its rules.
func appBundleProcess(p proc.Process) bool {
	if i := strings.Index(p.Line, ".app/Contents/MacOS/"); i >= 0 && !strings.Contains(p.Line[:i], " -") {
		return true
	}
	// A helper inside a bundle whose name has a space in it. The process
	// list splits its path there, so its first word ("/Applications/Grok")
	// is not a program's name.
	if len(p.Args) == 0 || !strings.HasPrefix(p.Args[0], "/") || strings.Contains(p.Args[0], ".app/") {
		return false
	}
	for _, a := range p.Args[1:] {
		if strings.HasPrefix(a, "-") || strings.HasPrefix(a, "/") {
			return false
		}
		if strings.Contains(a, ".app/Contents/") {
			return true
		}
	}
	return false
}

func fromMap(m map[string]any) Session {
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	num := func(keys ...string) int {
		for _, k := range keys {
			switch v := m[k].(type) {
			case float64:
				return int(v)
			case string:
				if n, err := strconv.Atoi(v); err == nil {
					return n
				}
			}
		}
		return 0
	}
	s := Session{
		SessionID:  str("sessionId", "session_id", "thread_id", "threadId"),
		PID:        num("pid"),
		Cwd:        str("cwd", "directory"),
		Kind:       str("kind"),
		Status:     str("status", "state"),
		Tmux:       str("tmux"),
		Entrypoint: str("entrypoint", "openedBy"),
		Name:       str("name"),
		WaitingFor: str("waitingFor", "waiting_for"),
		Version:    str("version"),
	}
	epoch := func(keys ...string) time.Time {
		for _, k := range keys {
			if v, ok := m[k].(float64); ok && v > 0 {
				if v > 1e12 {
					return time.UnixMilli(int64(v))
				}
				return time.Unix(int64(v), 0)
			}
		}
		return time.Time{}
	}
	s.StatusSince = epoch("statusUpdatedAt", "status_updated_at", "stateUpdatedAt")
	s.StartedAt = epoch("startedAt", "started_at")
	if id := str("id", "short_id", "shortId"); id != "" && id != s.SessionID {
		s.ShortID = id
	}
	if s.SessionID == "" {
		s.SessionID = str("id")
	}
	return s
}

// mergeSessions adds registry entries the command did not list, and fills in
// fields (tmux pane, entrypoint) the command left out.
func mergeSessions(a, b []Session) []Session {
	for _, s := range b {
		found := false
		for i := range a {
			// Two processes can hold the same session: merge only an entry
			// for the same process (or one that doesn't say which).
			if a[i].SessionID == s.SessionID && (a[i].PID == 0 || s.PID == 0 || a[i].PID == s.PID) {
				found = true
				if a[i].Tmux == "" {
					a[i].Tmux = s.Tmux
				}
				if a[i].Entrypoint == "" {
					a[i].Entrypoint = s.Entrypoint
				}
				if a[i].PID == 0 {
					a[i].PID = s.PID
				}
				if a[i].StartedAt.IsZero() {
					a[i].StartedAt = s.StartedAt
				}
				if a[i].Kind == "" {
					a[i].Kind = s.Kind
				}
				if s.Status != "" && !s.StatusSince.IsZero() {
					// The registry is what the process itself writes, with a
					// timestamp: prefer it.
					a[i].Status, a[i].StatusSince = s.Status, s.StatusSince
				} else if a[i].Status == "" {
					a[i].Status = s.Status
				}
				if s.PID == 0 {
					break // says no process: fill in one entry, not every copy
				}
			}
		}
		if !found {
			a = append(a, s)
		}
	}
	return a
}

func expand(s string, q Query) string {
	s = strings.ReplaceAll(s, "{bin}", q.Bin)
	for k, v := range q.Homes {
		s = strings.ReplaceAll(s, "{"+k+"}", v)
	}
	return s
}

// ActiveSince: the process did something at or after t, by the agent's own
// report: its status changed since (or, when the agent gives no time, it is
// working right now). A copy of a
// conversation that did is the one in use, not an out-of-date one.
func ActiveSince(s *Session, busyStates []string, t time.Time) bool {
	if s == nil {
		return false
	}
	if s.StatusSince.IsZero() {
		// No time given: working now (or running a command for its turn)
		// is all there is to go on.
		return contains(busyStates, s.Status) || strings.EqualFold(s.Status, "shell")
	}
	// Working since before t is a turn stuck from back then, not use since.
	return !s.StatusSince.Before(t)
}

func contains(list []string, v string) bool {
	if v == "" {
		return false
	}
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

// TmuxPane extracts the pane id (%N) from a tmux location such as
// "main:@3.%12".
func TmuxPane(s string) string {
	if i := strings.LastIndex(s, "%"); i >= 0 {
		return s[i:]
	}
	return ""
}

// applyDesktop accounts for desktop apps, which run sessions without a
// terminal. A session from a desktop app that no source shows as open is
// still treated as open while the app runs, unless the agent's own session
// list is known to include that app's sessions.
func (f *Finder) applyDesktop(h *rules.Harness, q Query, st *State) {
	if len(h.DesktopApps) == 0 {
		return
	}
	if st.Open && st.Session != nil {
		for _, a := range h.DesktopApps {
			if a.IsEntrypoint(st.Session.Entrypoint) {
				st.DesktopApp = a.Name
			}
		}
		return
	}
	if st.Open || q.SessionID == "" {
		return
	}
	var procs []proc.Process
	listed := false
	for _, a := range h.DesktopApps {
		fromApp := a.IsEntrypoint(q.Entrypoint) || (q.Entrypoint == "" && a.GuardUnknown)
		if !fromApp {
			continue
		}
		if q.TrustRegistry[a.Name] && st.Checked && (st.Source == "command" || st.Source == "registry") {
			continue // the agent's own list covers this app: not listed = closed
		}
		if !listed && f.Procs != nil {
			procs, _ = f.Procs()
			listed = true
		}
		for _, p := range procs {
			if a.MatchesProcess(p.Line) {
				st.Open, st.OnlyDesktop, st.Checked, st.DesktopApp = true, true, true, a.Name
				st.Session = &Session{SessionID: q.SessionID, Cwd: q.Cwd, Entrypoint: q.Entrypoint, Kind: "desktop"}
				if st.Source == "" {
					st.Source = "desktop"
				} else {
					st.Source += "+desktop"
				}
				return
			}
		}
	}
}

// DesktopEntries returns the registry entries started from a desktop app, so
// the daemon can learn that the agent's own session list covers it.
func (f *Finder) DesktopEntries(h *rules.Harness, q Query, app *rules.DesktopApp) []Session {
	if h.LiveSessions == nil || h.LiveSessions.RegistryDir == "" {
		return nil
	}
	list, _ := f.fromRegistry(expand(h.LiveSessions.RegistryDir, q))
	var out []Session
	for _, s := range list {
		if app.IsEntrypoint(s.Entrypoint) {
			out = append(out, s)
		}
	}
	return out
}
