// Package deliver sends the resume prompt to a stalled agent session. It tries,
// in order: the Continuum PTY wrapper the agent runs in, the multiplexer pane
// it runs in, and finally the agent's own CLI (claude --bg --resume, codex
// queue --resume, ...). None of these need the agent's window to be focused.
package deliver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/continuum-dev/continuum/internal/ansi"
	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/live"
	"github.com/continuum-dev/continuum/internal/mux"
	"github.com/continuum-dev/continuum/internal/opencode"
	"github.com/continuum-dev/continuum/internal/proc"
	"github.com/continuum-dev/continuum/internal/rules"
)

// Request is written into a wrapper's inbox.
type Request struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	At        string `json:"at"`
	DraftMode string `json:"draft_mode,omitempty"` // "restore" (default) or "submit"
	// Kind is KindSend for `continuum send`: the wrapper types only while the
	// agent is idle, and reads the reply off its screen for send SendID
	// (Head and Tail are the message's start and end, to find its echo).
	Kind   string `json:"kind,omitempty"`
	SendID string `json:"send_id,omitempty"`
	Head   string `json:"head,omitempty"`
	Tail   string `json:"tail,omitempty"`
}

// KindSend marks a message from `continuum send`, as opposed to a resume.
const KindSend = "send"

// SendOptions: the prompt is a message from `continuum send`, typed only
// into an idle session.
type SendOptions struct {
	ID         string // the send's id, for the reply
	Head, Tail string // the message's start and end
}

type Options struct {
	Rules      *rules.Rules
	Paths      core.Paths
	Config     core.Config
	Prompt     string
	DryRun     bool
	Strategies []string
	Log        func(format string, args ...any)
	// Live is what is known about whether the session is open right now. Nil
	// means unknown: then only the hook-recorded pid is used.
	Live *live.State
	// AgentRunning reports whether the agent is open anywhere (its CLI or its
	// desktop app). Nil: the process table and the agent's own list are asked.
	AgentRunning func(h *rules.Harness) (what string, running, checked bool)
	// Send: the prompt is a message from `continuum send`. Every route types
	// it only while the session is idle (ErrBusy otherwise).
	Send *SendOptions
	// OutliveCaller: the daemon delivers. The agent's own commands then run
	// in a session of their own, so that stopping the daemon doesn't reach
	// them or the session they leave running. Off for `continuum send`, where
	// Ctrl+C must still cancel the command it waits for.
	OutliveCaller bool
}

// ErrStillOpen means the session is open somewhere Continuum cannot type
// into, and every remaining route would have started a second copy.
var ErrStillOpen = errors.New("the session is (or may be) still open somewhere Continuum cannot type into, and Continuum never starts a second copy")

// Result describes a successful delivery.
type Result struct {
	Via    string
	Detail string
}

// ErrNoRoute means no strategy could reach the session.
var ErrNoRoute = errors.New("no delivery route reached the session")

// ErrQueued means the agent has the prompt and needs the session reopened.
var ErrQueued = errors.New("the prompt is queued in Codex and will run when you reopen the session")

var ErrCodexBusy = errors.New("the Codex thread already has an active turn")

// ErrBusy means the session is working on a turn. A message from
// `continuum send` is typed only into an idle session: try again shortly.
var ErrBusy = errors.New("the session is working on a turn")

// ErrInputInUse: a message from `continuum send` wasn't typed because the
// session's input box holds something (a draft, a menu or prompt Continuum
// may not recognise) or can't be found.
var ErrInputInUse = errors.New("its input box is in use")

// ErrAgentNotRunning means the agent is not open anywhere (no CLI in a
// terminal, no desktop app) and background resumes are off, so its own
// command was not run: nobody would see the session work.
var ErrAgentNotRunning = errors.New("background resumes are off")

// ErrUnconfirmed stops fallback delivery when a prompt may already have arrived.
var ErrUnconfirmed = errors.New("the resume could not be confirmed")

// ErrGone: no route can ever reach the session again. Its wrapper exited
// (a wrapper id is never reused) and nothing else knows it: no session id
// for the agent's own command, no pane. Retrying only waits for nothing.
var ErrGone = errors.New("the terminal it ran in is closed, and nothing else can reach it")

// errPermanent marks a route's error that retrying can't change.
var errPermanent = errors.New("permanent")

func (o Options) logf(format string, args ...any) {
	if o.Log != nil {
		o.Log(format, args...)
	}
}

// Deliver sends the resume prompt for job.
func Deliver(o Options, job *core.Job) (Result, error) {
	h := o.Rules.Harness(job.Harness)
	var errs []string
	stillOpen, notRunning := false, false
	permanent := true // every route that applied failed for good
	for _, s := range o.Strategies {
		var res Result
		var err error
		switch s {
		case "wrapper":
			res, err = viaWrapper(o, job)
		case "multiplexer":
			res, err = viaMultiplexer(o, h, job)
		case "terminal-app":
			res, err = viaTerminalApp(o, h, job)
		case "native", "headless":
			if !o.Config.HeadlessAllowed() {
				if h == nil || len(h.NativeCommands) == 0 {
					err = errSkip
				} else {
					err = errors.New("disabled by allow_headless=false")
				}
			} else {
				res, err = viaNative(o, h, job)
			}
			if job.Location != nil && job.Location.Kind == opencode.LocationKind {
				return res, err // preserve the server's busy and changed outcomes
			}
		default:
			err = fmt.Errorf("unknown strategy %q", s)
		}
		if err == nil {
			o.logf("route %s: delivered (%s)", s, res.Detail)
			return res, nil
		}
		if errors.Is(err, ErrQueued) || errors.Is(err, ErrUnconfirmed) || errors.Is(err, ErrCodexBusy) || errors.Is(err, ErrBusy) || errors.Is(err, ErrInputInUse) {
			return Result{}, err
		}
		if errors.Is(err, errSkip) {
			o.logf("route %s: not applicable", s)
		} else {
			o.logf("route %s: %v", s, err)
		}
		if errors.Is(err, ErrStillOpen) {
			stillOpen = true
		}
		if errors.Is(err, ErrAgentNotRunning) {
			notRunning = true
		}
		if !errors.Is(err, errSkip) {
			errs = append(errs, s+": "+err.Error())
			if !errors.Is(err, errPermanent) {
				permanent = false
			}
		}
	}
	if len(errs) == 0 {
		if job.Location == nil && (h == nil || len(h.NativeCommands) == 0) &&
			(o.Live == nil || !o.Live.Open) &&
			(o.Live != nil && o.Live.Checked || job.PID > 0 && !Procs.Alive(job.PID)) {
			return Result{}, fmt.Errorf("%w; %w", ErrNoRoute, ErrGone)
		}
		return Result{}, ErrNoRoute
	}
	if notRunning {
		return Result{}, fmt.Errorf("%w; %w (%s)", ErrNoRoute, ErrAgentNotRunning, strings.Join(errs, "; "))
	}
	if permanent && !stillOpen {
		return Result{}, fmt.Errorf("%w; %w (%s)", ErrNoRoute, ErrGone, strings.Join(errs, "; "))
	}
	if stillOpen {
		return Result{}, fmt.Errorf("%w; %w (%s)", ErrNoRoute, ErrStillOpen, strings.Join(errs, "; "))
	}
	return Result{}, fmt.Errorf("%w (%s)", ErrNoRoute, strings.Join(errs, "; "))
}

var errSkip = errors.New("not applicable")

// quiet wraps err so errors.Is finds it without its text in the message.
func quiet(err error) error { return quietErr{err} }

type quietErr struct{ err error }

func (quietErr) Error() string   { return "" }
func (q quietErr) Unwrap() error { return q.err }

// WrapperDir returns the directory of a wrapper instance.
func WrapperDir(p core.Paths, id string) string { return filepath.Join(p.Wrappers, id) }

// WrapperAlive reports whether the wrapper id still runs.
func WrapperAlive(p core.Paths, id string) bool {
	data, err := os.ReadFile(filepath.Join(WrapperDir(p, id), "pid"))
	if err != nil {
		return false
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return proc.Alive(pid)
}

// LocationFromEnv takes a route from a known agent process, preferring its
// wrapper over the surrounding multiplexer pane.
func LocationFromEnv(p core.Paths, r *rules.Rules, env map[string]string) *core.Location {
	if id := env["CONTINUUM_WRAPPER_ID"]; id != "" && WrapperAlive(p, id) {
		return &core.Location{Kind: "wrapper", Target: id}
	}
	return mux.LocateFromEnv(r, env)
}

func viaWrapper(o Options, job *core.Job) (Result, error) {
	if job.Location == nil || job.Location.Kind != "wrapper" {
		return Result{}, errSkip
	}
	id := job.Location.Target
	if !WrapperAlive(o.Paths, id) {
		return Result{}, fmt.Errorf("wrapper %s is no longer running%w", id, quiet(errPermanent))
	}
	if err := liveBusy(o); err != nil {
		return Result{}, err
	}
	if o.DryRun {
		return Result{Via: "wrapper", Detail: "dry run: would type into wrapper " + id}, nil
	}
	req := Request{ID: core.NewID(), Text: o.Prompt, At: time.Now().Format(time.RFC3339), DraftMode: o.Config.DraftMode()}
	if o.Send != nil {
		req.Kind, req.SendID, req.Head, req.Tail = KindSend, o.Send.ID, o.Send.Head, o.Send.Tail
		// A draft is set aside while the message is typed and put back
		// after: never sent for the person, whatever draft_handling says
		// for resumes.
		req.DraftMode = core.DraftRestore
	}
	data, _ := json.Marshal(req)
	inbox := filepath.Join(WrapperDir(o.Paths, id), "inbox")
	file := filepath.Join(inbox, req.ID+".json")
	if err := core.WriteFileAtomic(file, data, 0o600); err != nil {
		return Result{}, err
	}
	// The wrapper deletes the request after delivery, or leaves an error note.
	rejected := filepath.Join(inbox, req.ID+".rejected")
	unconfirmed := filepath.Join(inbox, req.ID+".unconfirmed")
	busy := filepath.Join(inbox, req.ID+".busy")
	claimed := file + ".inflight"
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(file); os.IsNotExist(err) {
			if _, err := os.Stat(claimed); !os.IsNotExist(err) {
				time.Sleep(200 * time.Millisecond)
				continue
			}
			if why, err := os.ReadFile(unconfirmed); err == nil {
				os.Remove(unconfirmed)
				return Result{}, fmt.Errorf("%w: wrapper %s: %s", ErrUnconfirmed, id, strings.TrimSpace(string(why)))
			}
			if why, err := os.ReadFile(busy); err == nil {
				os.Remove(busy)
				return Result{}, fmt.Errorf("%w: %s", ErrBusy, strings.TrimSpace(string(why)))
			}
			if why, err := os.ReadFile(rejected); err == nil {
				os.Remove(rejected)
				if o.Send != nil {
					// A menu or a draft it couldn't read safely: a message
					// waits for the person, as for a turn.
					return Result{}, fmt.Errorf("%w: %s", ErrInputInUse, strings.TrimSpace(string(why)))
				}
				return Result{}, fmt.Errorf("wrapper %s: %s", id, strings.TrimSpace(string(why)))
			}
			if _, err := os.Stat(inbox); os.IsNotExist(err) {
				return Result{}, fmt.Errorf("%w: wrapper %s exited during delivery", ErrUnconfirmed, id)
			}
			return Result{Via: "wrapper", Detail: "typed into continuum run " + id}, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := os.Remove(file); err != nil {
		return Result{}, fmt.Errorf("%w: wrapper %s did not acknowledge delivery before the timeout", ErrUnconfirmed, id)
	}
	return Result{}, fmt.Errorf("wrapper %s did not pick up the request", id)
}

func viaMultiplexer(o Options, h *rules.Harness, job *core.Job) (Result, error) {
	loc := job.Location
	if loc == nil || loc.Kind == "" || loc.Kind == "wrapper" || loc.Kind == opencode.LocationKind {
		return Result{}, errSkip
	}
	if _, ok := o.Rules.Multiplexers[loc.Kind]; !ok {
		return Result{}, fmt.Errorf("unknown multiplexer %s", loc.Kind)
	}
	if o.Live != nil && o.Live.Checked && !o.Live.Open && o.Live.Authoritative {
		return Result{}, fmt.Errorf("the session is closed (the agent says so); its old pane %s may now hold something else", loc.String())
	}
	if err := VerifyPane(o.Rules, h, job, loc); err != nil {
		var menu menuOpen
		if o.Send != nil && errors.As(err, &menu) {
			// A message waits for the person to close it, as for a turn.
			return Result{}, fmt.Errorf("%w: pane %s has a menu or prompt open (%q)", ErrInputInUse, menu.loc, menu.dialog)
		}
		return Result{}, err
	}
	if o.Send != nil {
		if err := liveBusy(o); err != nil {
			return Result{}, err
		}
		if err := paneIdle(o.Rules, h, loc); err != nil {
			return Result{}, err
		}
	}
	if o.DryRun {
		return Result{Via: loc.Kind, Detail: "dry run: would type into " + loc.String()}, nil
	}
	delay := time.Duration(o.Rules.Defaults.EnterDelayMS) * time.Millisecond
	if err := mux.Send(o.Rules, loc, o.Prompt, delay); err != nil {
		if errors.Is(err, mux.ErrUnconfirmed) {
			return Result{}, fmt.Errorf("%w: %v", ErrUnconfirmed, err)
		}
		return Result{}, err
	}
	return Result{Via: loc.Kind, Detail: "typed into " + loc.String()}, nil
}

// PaneSettle is how long a pane's screen must stay unchanged before a
// message from `continuum send` is typed into it. Tests shorten it.
var PaneSettle = 1200 * time.Millisecond

// paneIdle checks that the agent in pane loc is not working on a turn: no
// working indicator shows, and its screen stays still for a moment.
func paneIdle(r *rules.Rules, h *rules.Harness, loc *core.Location) error {
	before, err := mux.Capture(r, loc)
	if err != nil {
		return fmt.Errorf("pane %s is unavailable: %w", loc.String(), err)
	}
	if why := r.Busy(h, before); why != "" {
		return fmt.Errorf("%w (%q)", ErrBusy, why)
	}
	time.Sleep(PaneSettle)
	after, err := mux.Capture(r, loc)
	if err != nil {
		return fmt.Errorf("pane %s is unavailable: %w", loc.String(), err)
	}
	if why := r.Busy(h, after); why != "" {
		return fmt.Errorf("%w (%q)", ErrBusy, why)
	}
	if after != before {
		return fmt.Errorf("%w (its screen is still changing)", ErrBusy)
	}
	if dialog := r.BlockingDialog(after); dialog != "" {
		return fmt.Errorf("%w: pane %s has a menu or prompt open (%q)", ErrInputInUse, loc.String(), dialog)
	}
	// A pane has no way to clear and restore what someone left in the input
	// box: the message would be added to it. Its text has no colours either,
	// so an agent's hint for an empty box must be known (input_placeholders).
	text, found := ansi.InputText(strings.Split(strings.ReplaceAll(after, "\r\n", "\n"), "\n"))
	switch {
	case !found:
		return fmt.Errorf("%w: Continuum can't find the agent's input box in pane %s", ErrInputInUse, loc.String())
	case text != "" && !h.Placeholder(text):
		return fmt.Errorf("%w: the input box in pane %s isn't empty (%q: a draft, or a menu)", ErrInputInUse, loc.String(), clipText(text, 60))
	}
	return nil
}

func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// liveIdleKnown: the agent's own list says how the session is doing, and
// would say if it were working.
func liveIdleKnown(o Options, h *rules.Harness) bool {
	return o.Live != nil && o.Live.Checked && o.Live.Session != nil && o.Live.Session.Status != "" &&
		h != nil && h.LiveSessions != nil && len(h.LiveSessions.BusyStates) > 0
}

// liveBusy: the agent's own list says the session is working.
func liveBusy(o Options) error {
	if o.Send != nil && o.Live != nil && o.Live.Busy {
		return fmt.Errorf("%w (the agent reports it busy)", ErrBusy)
	}
	return nil
}

// Procs is how delivery inspects processes. Tests replace it.
var Procs = struct {
	List      func() ([]proc.Process, error)
	Environ   func(pid int) map[string]string
	Supported func() bool
	Alive     func(pid int) bool
	Info      func(pid int) (ppid int, name string, ok bool)
	State     func(pid int) string
	StartTime func(pid int) (time.Time, bool)
}{proc.List, proc.Environ, proc.EnvironSupported, proc.Alive, proc.Info, proc.State, proc.StartTime}

type paneVerdict int

const (
	paneUnknown paneVerdict = iota // processes can't be checked here: fall back to the screen
	paneOwned                      // the session's own agent process runs there
	paneOther                      // an agent runs there, but it is a different session
	paneEmpty                      // no agent runs there any more
)

// menuOpen: a menu or approval prompt shows in a pane.
type menuOpen struct{ loc, dialog string }

func (e menuOpen) Error() string {
	return fmt.Sprintf("pane %s has a menu or prompt open (%q); not typing into it", e.loc, e.dialog)
}

// VerifyPane makes sure the pane still runs this session's agent, in the
// foreground and waiting for input, before anything is typed: a prompt must
// never land in a shell, an editor or a different session, and Enter must
// never land in a menu or approval prompt.
func VerifyPane(r *rules.Rules, h *rules.Harness, job *core.Job, loc *core.Location) error {
	text, err := mux.Capture(r, loc)
	if err != nil {
		return fmt.Errorf("pane %s is unavailable: %w", loc.String(), err)
	}
	if dialog := r.BlockingDialog(text); dialog != "" {
		return menuOpen{loc: loc.String(), dialog: dialog}
	}
	pid, verdict := paneAgent(r, h, job, loc)
	switch verdict {
	case paneOwned:
		st := Procs.State(pid)
		if st != "" && strings.ContainsAny(st[:1], "TtZ") {
			return fmt.Errorf("pane %s: %s is suspended (Ctrl+Z) or stopped; not typing into what is in front of it", loc.String(), h.DisplayName)
		}
		if st != "" && !strings.Contains(st, "+") {
			return fmt.Errorf("pane %s: %s is not in the foreground of its terminal (another program is); not typing into it", loc.String(), h.DisplayName)
		}
		if job != nil && job.PID <= 0 {
			job.PID = pid
		}
		return nil
	case paneOther:
		return fmt.Errorf("pane %s now runs a different %s session; not typing this session's message into it", loc.String(), h.DisplayName)
	case paneEmpty:
		return fmt.Errorf("pane %s no longer runs %s", loc.String(), h.DisplayName)
	}
	// Processes can't be matched to panes here (Windows, or the process list
	// failed): rely on the pane's foreground program and the screen.
	if name, ok := mux.ProcessName(r, loc); ok && name != "" {
		if h.IsHarnessProcess(name) {
			return nil
		}
		if !r.IsInterpreter(name) {
			return fmt.Errorf("pane %s runs %s, not %s", loc.String(), name, h.DisplayName)
		}
	}
	if h.HasStrongUIMarker(strings.Join(rules.TailLines(text, 15), "\n")) {
		return nil
	}
	return fmt.Errorf("pane %s no longer shows %s", loc.String(), h.DisplayName)
}

// paneAgent finds the agent process running in pane loc, from the pane
// variable every process in it inherits (TMUX_PANE, REX_BLOCK, ...).
func paneAgent(r *rules.Rules, h *rules.Harness, job *core.Job, loc *core.Location) (int, paneVerdict) {
	m, ok := r.Multiplexers[loc.Kind]
	if !ok || m.EnvTarget == "" || !Procs.Supported() {
		return 0, paneUnknown
	}
	list, err := Procs.List()
	if err != nil || len(list) == 0 {
		return 0, paneUnknown
	}
	lines := make(map[int]string, len(list))
	for _, p := range list {
		lines[p.PID] = p.Line
	}
	byLine := func(pid int) bool {
		line := lines[pid]
		f := strings.Fields(line)
		return len(f) > 0 && h.IsHarnessProcess(f[0]) || line != "" && h.MatchesCommandLine(line)
	}
	isAgent := func(pid int) bool { // the line, else the process name (one ps call)
		if byLine(pid) {
			return true
		}
		_, name, ok := Procs.Info(pid)
		return ok && h.IsHarnessProcess(name)
	}
	inPane := func(pid int) bool { return mux.InPane(r, Procs.Environ(pid), loc) }
	recorded := 0
	if job != nil {
		recorded = job.PID
	}
	if recorded > 0 && Procs.Alive(recorded) && isAgent(recorded) && inPane(recorded) {
		return recorded, paneOwned
	}
	found := map[int]bool{}
	var order []int
	unreadable := 0
	for _, p := range list {
		if p.PID == os.Getpid() || len(p.Args) == 0 || !byLine(p.PID) {
			continue
		}
		env := Procs.Environ(p.PID)
		if len(env) == 0 {
			// macOS hides the environment of its own programs (/bin/bash,
			// /usr/bin/python3): this one can't be placed in a pane.
			unreadable++
			continue
		}
		if mux.InPane(r, env, loc) {
			found[p.PID] = true
			order = append(order, p.PID)
		}
	}
	// The agent itself, not its helper processes (which share its pane).
	var top []int
	for _, pid := range order {
		if ppid, _, ok := Procs.Info(pid); !ok || !found[ppid] {
			top = append(top, pid)
		}
	}
	if len(top) == 0 {
		if unreadable > 0 {
			return 0, paneUnknown // it may be one of those: check the screen
		}
		return 0, paneEmpty
	}
	if recorded > 0 {
		// The session's own process has gone; whatever runs there now is a
		// session the user started since.
		return top[0], paneOther
	}
	// No process recorded: it can only be this session if it was already
	// running when the session stalled.
	for _, pid := range top {
		if job == nil || job.LimitAt.IsZero() {
			return pid, paneOwned
		}
		if t, ok := Procs.StartTime(pid); ok && t.After(job.LimitAt.Add(time.Minute)) {
			continue
		}
		return pid, paneOwned
	}
	return top[0], paneOther
}

// Supported reports whether bin offers everything cmd needs.
func Supported(bin string, cmd rules.NativeCommand) (bool, string) {
	top := proc.CurrentHelp(bin)
	for _, tok := range cmd.RequiresHelp {
		if !proc.HelpLists(top, tok) {
			return false, fmt.Sprintf("%s --help has no %q", filepath.Base(bin), tok)
		}
	}
	for sub, toks := range cmd.RequiresSubcommandHelp {
		if !proc.HelpLists(top, sub) {
			return false, fmt.Sprintf("%s --help has no %q", filepath.Base(bin), sub)
		}
		txt := proc.CurrentHelp(bin, sub)
		for _, tok := range toks {
			if !proc.HelpLists(txt, tok) {
				return false, fmt.Sprintf("%s %s --help has no %q", filepath.Base(bin), sub, tok)
			}
		}
	}
	return true, ""
}

// Binary resolves the agent's executable.
//
// An agent turned off with `continuum agents` has none: nothing of
// Continuum's runs its program, not even for --help or its session list.
// Installed answers whether it is installed.
func Binary(c core.Config, h *rules.Harness) (string, error) {
	if h != nil && !c.HarnessEnabled(h.Name) {
		return "", ErrTurnedOff
	}
	return Installed(c, h)
}

// ErrTurnedOff: the agent is turned off with `continuum agents`.
var ErrTurnedOff = errors.New("turned off in Continuum (`continuum agents`)")

// Installed finds the agent's program on PATH, without running it, even for
// an agent that is turned off: only to say whether it is installed here.
func Installed(c core.Config, h *rules.Harness) (string, error) {
	name := h.Binary
	if v, ok := c.Binaries[h.Name]; ok && v != "" {
		name = v
	}
	if name == "" {
		return "", errors.New("no binary configured")
	}
	return proc.LookPath(name)
}

// sessionStopped reports whether the session is known to be closed, so that
// continuing it under its own id cannot create a second copy.
func sessionStopped(o Options, job *core.Job) (bool, string) {
	if o.Live != nil && o.Live.Checked {
		if o.Live.Open {
			where := "open"
			if o.Live.DesktopApp != "" {
				where = "open in " + o.Live.DesktopApp
			} else if s := o.Live.Session; s != nil && s.PID > 0 {
				where = fmt.Sprintf("open in process %d", s.PID)
			}
			return false, "the session is still " + where
		}
		return true, ""
	}
	if job.PID > 0 {
		if proc.Alive(job.PID) {
			return false, fmt.Sprintf("the session's process %d is still running", job.PID)
		}
		return true, ""
	}
	return false, "cannot tell whether the session is still open"
}

// backgroundBlocked holds a resume that would run through the agent's own
// command while the agent is not open anywhere: with background resumes off
// (the default), a session only continues where someone can see it work.
// A resume the user asked for (resume-now) always goes ahead.
func backgroundBlocked(o Options, h *rules.Harness, job *core.Job) error {
	if h == nil || o.Config.BackgroundResumesAllowed() || job != nil && job.BackgroundOK {
		return nil
	}
	if o.Live != nil && o.Live.Checked && o.Live.Open {
		return nil // the session itself is open somewhere: the agent is running
	}
	ask := o.AgentRunning
	if ask == nil {
		ask = func(h *rules.Harness) (string, bool, bool) { return SystemAgentRunning(o.Config, h) }
	}
	what, running, checked := ask(h)
	if !checked {
		o.logf("could not tell whether %s is open; not holding the resume for it", h.DisplayName)
		return nil
	}
	if running {
		o.logf("%s is open (%s): its own command may continue the session", h.DisplayName, what)
		return nil
	}
	return fmt.Errorf("%s is not open in a terminal or its desktop app, and %w", h.DisplayName, ErrAgentNotRunning)
}

// SystemAgentRunning asks this computer whether the agent is open anywhere:
// its CLI in a terminal or its desktop app. Tests replace it.
var SystemAgentRunning = func(c core.Config, h *rules.Harness) (what string, running, checked bool) {
	f := live.Default()
	f.Procs, f.Alive = Procs.List, Procs.Alive
	bin, _ := Binary(c, h)
	return f.AgentRunning(h, live.Query{Bin: bin, Homes: c.Homes()})
}

func viaNative(o Options, h *rules.Harness, job *core.Job) (Result, error) {
	drv := nativeDriverFor(h.Name)
	if res, handled, err := drv.PreCommand(o, job); handled {
		return res, err
	}
	if len(h.NativeCommands) == 0 {
		return Result{}, errSkip
	}
	if job.SessionID == "" {
		return Result{}, fmt.Errorf("session id unknown%w", quiet(errPermanent))
	}
	bin, err := Binary(o.Config, h)
	if err != nil {
		return Result{}, err
	}
	stopped, openWhy := sessionStopped(o, job)
	background := o.Live != nil && o.Live.Open && o.Live.Background
	var reasons []string
	blockedByOpen := false
	for _, nc := range h.NativeCommands {
		switch nc.UsedWhen() {
		case "stopped":
			// A command that delivers through the desktop app's own backend
			// reaches the session the app holds: that is not a copy.
			viaApp := nc.ReachesDesktop && o.Live != nil && o.Live.DesktopApp != ""
			if !o.Config.ClosedSessionsTracked() && !viaApp {
				reasons = append(reasons, nc.Name+": disabled by track_closed_sessions=false")
				continue
			}
			if !stopped && !viaApp && !o.Config.CopiesAllowed() {
				reasons = append(reasons, nc.Name+": "+openWhy)
				blockedByOpen = true
				continue
			}
		case "background":
			if !background {
				continue
			}
			if err := liveBusy(o); err != nil {
				return Result{}, err
			}
		}
		if ok, why := Supported(bin, nc); !ok {
			reasons = append(reasons, nc.Name+": "+why)
			continue
		}
		if nc.UsedWhen() == "stopped" {
			// The session is closed: this command would run it unattended.
			if err := backgroundBlocked(o, h, job); err != nil {
				return Result{}, err
			}
			// Open in a desktop app, it may be in the middle of a turn.
			if err := liveBusy(o); err != nil {
				return Result{}, err
			}
		}
		short := ""
		if o.Live != nil && o.Live.Session != nil {
			short = o.Live.Session.ShortID
		}
		if short == "" {
			short = job.SessionID
		}
		vars := map[string]string{"bin": bin, "session": job.SessionID, "short_id": short, "prompt": o.Prompt, "cwd": job.Cwd}
		argv := make([]string, 0, len(nc.Args))
		for _, a := range nc.Args {
			v := a
			for k, val := range vars {
				v = strings.ReplaceAll(v, "{"+k+"}", val)
			}
			argv = append(argv, v)
		}
		dir := job.Cwd
		if dir != "" {
			if st, err := os.Stat(dir); err != nil || !st.IsDir() {
				dir = ""
			}
		}
		if o.DryRun {
			return Result{Via: nc.Name, Detail: "dry run: would run " + strings.Join(argv, " ")}, nil
		}
		env := CleanEnv(os.Environ())
		if nc.PTY {
			if err := typeViaPTY(o.Rules, h, argv, dir, env, o.Prompt); err != nil {
				if errors.Is(err, ErrUnconfirmed) {
					return Result{}, err
				}
				reasons = append(reasons, nc.Name+": "+err.Error())
				continue
			}
			return Result{Via: nc.Name, Detail: "typed into the open session through " + strings.Join(argv[:min(2, len(argv))], " ")}, nil
		}
		logDir := o.Paths.Home
		if logDir == "" {
			logDir = core.GetPaths().Home
		}
		logPath := filepath.Join(logDir, "native-"+nc.Name+".log")
		if nc.Detach {
			if detail, handled, err := drv.StartDetached(nc, argv, dir, env, logDir, job); handled {
				return Result{Via: nc.Name, Detail: detail}, err
			}
			pid, err := proc.StartDetached(argv, dir, env, logPath)
			if err != nil {
				reasons = append(reasons, nc.Name+": "+err.Error())
				continue
			}
			return Result{Via: nc.Name, Detail: fmt.Sprintf("started %s (pid %d), output in %s", filepath.Base(bin), pid, logPath)}, nil
		}
		out, err := runIn(dir, env, 90*time.Second, argv, o.OutliveCaller)
		if nc.QueuedWarning != "" && strings.Contains(out, nc.QueuedWarning) {
			return Result{}, ErrQueued
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrUnconfirmed) {
				return Result{}, fmt.Errorf("%w: %s: %v", ErrUnconfirmed, nc.Name, err)
			}
			reasons = append(reasons, nc.Name+": "+err.Error())
			continue
		}
		return Result{Via: nc.Name, Detail: strings.TrimSpace(firstLine(out))}, nil
	}
	if len(reasons) == 0 {
		return Result{}, errSkip
	}
	err = errors.New(strings.Join(reasons, "; "))
	if blockedByOpen {
		err = fmt.Errorf("%w: %v", ErrStillOpen, err)
	}
	return Result{}, err
}

func viaOpenCode(o Options, job *core.Job) (Result, error) {
	client, err := opencode.New(o.Config.OpenCodeServer)
	if err != nil || job.Location.Socket != client.Endpoint() || job.Location.Target != job.SessionID {
		return Result{}, fmt.Errorf("%w: configured OpenCode server or target changed", opencode.ErrChanged)
	}
	if err := backgroundBlocked(o, o.Rules.Harness(job.Harness), job); err != nil {
		return Result{}, err
	}
	if o.DryRun {
		return Result{Via: opencode.LocationKind, Detail: "dry run: would send to the OpenCode session"}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Resume(ctx, job.SessionID, job.Location.Extra["failed_message"], job.Cwd, o.Prompt); err != nil {
		return Result{}, err
	}
	return Result{Via: opencode.LocationKind, Detail: "OpenCode accepted the prompt for the existing session"}, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	if len(s) > 200 {
		return s[:200]
	}
	return s
}

// CleanEnv drops variables that tie a process to the terminal or agent it was
// started from, so a resumed agent does not think it is nested in another.
func CleanEnv(environ []string) []string {
	drop := []string{"CLAUDECODE=", "CLAUDE_CODE_", "CLAUDE_PID=", "CLAUDE_EFFORT=", "CLAUDE_PLUGIN", "CODEX_COMPANION", "CODEX_THREAD", "CODEX_SANDBOX",
		"ANTIGRAVITY_",
		"TMUX=", "TMUX_PANE=", "STY=", "WINDOW=", "ZELLIJ", "HERDR_", "REX_BLOCK=", "REX_SESSION=", "WEZTERM_PANE=", "KITTY_WINDOW_ID=", "CONTINUUM_WRAPPER_ID="}
	keep := []string{"CLAUDE_CONFIG_DIR=", "CLAUDE_CODE_USE_BEDROCK=", "CLAUDE_CODE_USE_VERTEX=", "CLAUDE_CODE_OAUTH_TOKEN="}
	var out []string
outer:
	for _, kv := range environ {
		for _, k := range keep {
			if strings.HasPrefix(kv, k) {
				out = append(out, kv)
				continue outer
			}
		}
		for _, d := range drop {
			if strings.HasPrefix(kv, d) {
				continue outer
			}
		}
		if strings.HasPrefix(kv, "PATH=") {
			kv = "PATH=" + proc.AugmentedPATH()
		}
		out = append(out, kv)
	}
	return out
}
