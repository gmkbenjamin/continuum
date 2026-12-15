package main

// `continuum send`: type a message into an agent session now (not only when a
// limit resets) and, if asked, wait for its reply. `continuum sent` shows what
// was sent and what came back. `continuum agent-send` says which sessions
// accept messages from other agents (a person can always send).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/daemon"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/hooks"
	"github.com/continuum-dev/continuum/internal/live"
	"github.com/continuum-dev/continuum/internal/messages"
	"github.com/continuum-dev/continuum/internal/mux"
	"github.com/continuum-dev/continuum/internal/opencode"
	"github.com/continuum-dev/continuum/internal/proc"
	"github.com/continuum-dev/continuum/internal/rules"
	"github.com/continuum-dev/continuum/internal/scope"
	"github.com/continuum-dev/continuum/internal/sends"
	"github.com/continuum-dev/continuum/internal/store"
)

// exitNoReply: the message was sent, but no reply came in time.
const exitNoReply = 3

// What send uses that tests replace.
var (
	sendSnapshot = currentSnapshot
	sendSender   = func() (*sends.Party, error) {
		h, err := thisSession()
		if err == nil && h.Harness != "" {
			// An agent, even when Continuum can't tell which of its sessions.
			return &sends.Party{Harness: h.Harness, SessionID: h.ID, Wrapper: h.Wrapper, Cwd: h.Cwd}, nil
		}
		// Not under an agent's process: a command started detached from it
		// still has the variables agents give the commands they run.
		return agentFromEnv(thisEnv()), nil
	}
	sendDeliver   = deliver.Deliver
	sendLiveState = daemon.LiveState
	sendPoll      = 2 * time.Second
	replyPoll     = time.Second
	// paneReplySettle: how long a pane must stay still before its reply is
	// read off it.
	paneReplySettle = 2500 * time.Millisecond
	sendAncestry    = proc.Ancestry
)

// agentFromEnv is the agent env says a command was started by, or nil: a
// session variable (Claude Code's CLAUDE_CODE_SESSION_ID, Grok Build's,
// ...), Claude Code's CLAUDECODE, or Continuum's wrapper of a running agent.
// Telling agents from people is a guard against mistakes and loops, not a
// security boundary: an agent can always clear its environment.
func agentFromEnv(env map[string]string) *sends.Party {
	p := core.GetPaths()
	r, _ := rules.Cached(p.Rules)
	if r != nil {
		names := make([]string, 0, len(r.Harnesses))
		for n := range r.Harnesses {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			for _, v := range r.Harnesses[n].SessionEnv {
				if id := env[v]; id != "" {
					return &sends.Party{Harness: n, SessionID: id}
				}
			}
		}
	}
	if w := env["CONTINUUM_WRAPPER_ID"]; w != "" && deliver.WrapperAlive(p, w) {
		if h, cwd := wrapperMeta(p, w); h != "" {
			return &sends.Party{Harness: h, Wrapper: w, Cwd: cwd}
		}
	}
	if env["CLAUDECODE"] == "1" {
		return &sends.Party{Harness: "claude"}
	}
	return nil
}

// sendTarget is the session a message goes to.
type sendTarget struct {
	harness, id, wrapper, cwd, name, entrypoint string
	pid                                         int
	location                                    *core.Location
	open                                        bool
}

func (t sendTarget) party() sends.Party {
	return sends.Party{Harness: t.harness, SessionID: t.id, Wrapper: t.wrapper, Cwd: t.cwd}
}

func (t sendTarget) job(now time.Time) *core.Job {
	j := &core.Job{
		Key: "send:" + t.party().Key(), Harness: t.harness, SessionID: t.id, Cwd: t.cwd,
		Location: t.location, PID: t.pid, Entrypoint: t.entrypoint, Kind: "send",
		// A process running there already now is this session (a pane is
		// checked against when its process started).
		LimitAt: now, CreatedAt: now, UpdatedAt: now,
		// You asked for it: it may run the agent's own command while the
		// agent isn't open anywhere, as resume-now does.
		BackgroundOK: true,
	}
	if j.Location == nil && t.wrapper != "" {
		j.Location = &core.Location{Kind: "wrapper", Target: t.wrapper}
	}
	return j
}

// parseFlagsAnywhere parses options given before, between or after the
// arguments ("--" ends options), and returns the arguments.
func parseFlagsAnywhere(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, rest = args[:i], args[i+1:]
	}
	var pos []string
	for {
		if err := parseFlags(fs, args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
	return append(pos, rest...), nil
}

func cmdSend(args []string) (int, error) {
	fs := newFlagSet("send")
	wait := fs.Bool("wait", false, "Wait for the reply and print it.")
	timeout := fs.Duration("timeout", 10*time.Minute, "How long to wait for the session to be free and, with --wait, for its reply.")
	asJSON := fs.Bool("json", false, "Print the result as JSON.")
	dry := fs.Bool("dry-run", false, "Show how the message would be typed, without typing it.")
	pos, err := parseFlagsAnywhere(fs, args)
	if err != nil {
		return 0, err
	}
	if len(pos) < 2 {
		return 0, errors.New("usage: continuum send [options] SESSION TEXT (or - to read the text from standard input; see `continuum send -h`)")
	}
	raw := strings.Join(pos[1:], " ")
	if len(pos) == 2 && pos[1] == "-" {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
		if err != nil {
			return 0, err
		}
		raw = string(data)
	}
	text, err := messages.Clean(raw)
	if err != nil {
		return 0, err
	}
	if *timeout <= 0 {
		return 0, errors.New("--timeout must be more than 0")
	}

	p := core.GetPaths()
	if err := p.Ensure(); err != nil {
		return 0, err
	}
	if stoppedByUser(p) && !*dry {
		// Stopped means nothing of Continuum's types into a session.
		return 1, errors.New("Continuum is stopped: it types nothing into any session until `continuum start`")
	}
	cfg, _ := core.LoadConfig(p.Config)
	r, err := rules.Cached(p.Rules)
	if r == nil {
		return 0, fmt.Errorf("rules: %v", err)
	}
	sends.Prune(p, time.Now())

	target, err := resolveSendTarget(pos[0], sendSnapshot())
	if err != nil {
		return 0, err
	}
	from, err := sendSender()
	if err != nil {
		return 0, err
	}
	to := target.party()
	if !cfg.HarnessEnabled(target.harness) {
		// Turned off: Continuum neither types into it nor runs its command.
		return 1, fmt.Errorf("%s is turned off in Continuum (`continuum agents on %s`): nothing is typed into its sessions or run for them", sendLabel(r, to, target.name), target.harness)
	}
	if isSelf(from, target) {
		return 0, errors.New("that is this session itself; name another session (see `continuum sessions`)")
	}
	if j := pendingResume(p, target); j != nil {
		return 0, fmt.Errorf("%s is waiting for %s (%s), and a message now would stop the same way. Send it once it has resumed, or run `continuum resume-now %s` first",
			sendLabel(r, to, target.name), waitingFor(j), describeDue(j), shortKey(j))
	}

	typed := text
	if from != nil {
		typed = fromAgentNote(r, *from) + " " + text
		if n := len([]rune(typed)); n > messages.MaxLen {
			return 0, fmt.Errorf("the message is too long with the note saying which session sent it (%d characters, %d at most)", n, messages.MaxLen)
		}
	}
	now := time.Now()
	s := &sends.Send{
		ID: sends.NewID(), To: to, Name: target.name, From: from, SentAt: now, State: sends.StateSending,
		Chars: len([]rune(typed)), Probe: sends.MakeProbe(typed), Tail: sends.MakeTail(typed),
		TranscriptPath: transcriptFor(p, cfg, target.harness, target.id),
		ArmOnPrompt:    promptHooked(cfg, target.harness),
	}
	j := target.job(now)
	// A person asked for it: like resume-now, it may continue a closed
	// session with the agent's own command while the agent isn't open
	// anywhere. An agent's message doesn't wake a session nobody watches
	// (unless background resumes are on).
	j.BackgroundOK = from == nil
	opts := deliver.Options{
		Rules: r, Paths: p, Config: cfg, Prompt: typed, DryRun: *dry || cfg.DryRun,
		Strategies: cfg.StrategyOrder(), Send: &deliver.SendOptions{ID: s.ID, Head: s.Probe, Tail: s.Tail},
	}
	if from != nil {
		// Counted and recorded together, so agents sending at once can't
		// all slip under the limit.
		err := store.WithLock(filepath.Join(sends.Dir(p), "limits.lock"), 10*time.Second, func() error {
			if err := agentMayMessage(p, target, *from, now); err != nil || opts.DryRun {
				return err
			}
			return sends.Save(p, s) // counts from now on
		})
		if err != nil {
			return 0, err
		}
	}
	deadline := now.Add(*timeout)
	label := sendLabel(r, to, target.name)
	var res deliver.Result
	announced := false
	for {
		st := refreshRoute(p, cfg, r, j)
		if st != nil && st.MovedOn {
			err = errors.New("its window has moved on to another conversation; Continuum won't type into that one")
			break
		}
		opts.Live = st
		// One message at a time into a session: two typed at once would run
		// together into one prompt. The lock is held until the agent has had
		// a moment to show it took the message.
		lerr := store.WithLock(sendLockPath(p, to), max(time.Until(deadline), time.Second), func() error {
			// Turns that end before it is typed aren't its reply, nor is what
			// hooks recorded during an earlier attempt.
			s.SentAt, s.Location = time.Now(), j.Location
			s.TranscriptSize = fileSize(s.TranscriptPath)
			if !opts.DryRun {
				sends.Reset(p, s.ID)
				if err := sends.Save(p, s); err != nil {
					return err
				}
				if err := sends.Watch(p, s); err != nil {
					return err
				}
			}
			res, err = sendDeliver(opts, j)
			if err != nil && !opts.DryRun && !delivered(err) {
				sends.Reset(p, s.ID)
			}
			if err == nil && !opts.DryRun {
				time.Sleep(sendSettle)
			}
			return nil
		})
		if lerr != nil {
			err = lerr
			break
		}
		if err == nil || !sessionBusy(err) || opts.DryRun || !time.Now().Before(deadline) {
			break
		}
		if !announced && !*asJSON {
			fmt.Fprintf(os.Stderr, "%s; waiting until it is free (up to %s)…\n", waitReason(label, err), roundDur(time.Until(deadline)))
			announced = true
		}
		time.Sleep(sendPoll)
	}
	if opts.DryRun {
		switch {
		case err != nil && sessionBusy(err):
			fmt.Printf("Dry run: %s, so Continuum would wait until it is free (up to %s).\n", waitReason(label, err), roundDur(*timeout))
			return 0, nil
		case err != nil:
			return 0, sendError(err, label, *timeout)
		}
		fmt.Printf("Dry run: %s (%d characters to %s).\n", strings.TrimPrefix(res.Detail, "dry run: "), s.Chars, label)
		return 0, nil
	}
	if err != nil && !delivered(err) {
		s.State, s.Error = sends.StateFailed, err.Error()
		_ = sends.Save(p, s)
		sends.Reset(p, s.ID)
		recordSend(p, r, s, "send_failed", map[string]any{"error": err.Error()})
		if *asJSON {
			_ = printSendJSON(s, nil)
			return 1, sendError(err, label, *timeout)
		}
		return 0, sendError(err, label, *timeout)
	}
	s.State, s.Via, s.Detail = sends.StateSent, res.Via, res.Detail
	how := describeVia(res)
	switch {
	case errors.Is(err, deliver.ErrQueued):
		s.Via, s.Detail = "queued", err.Error()
		how = "queued in Codex; it runs when the session is reopened"
	case err != nil: // unconfirmed
		s.Via, s.Detail = "unconfirmed", err.Error()
		how = "typed, but Continuum couldn't confirm that it arrived (" + errReason(err) + "); check the session before sending it again"
	}
	// Its screen is read for the reply only where the message was typed.
	if loc := s.Location; loc == nil || res.Via != loc.Kind {
		s.Location = nil
	}
	_ = sends.Save(p, s)
	recordSend(p, r, s, "sent", map[string]any{"via": s.Via})

	if !*wait {
		if *asJSON {
			return 0, printSendJSON(s, nil)
		}
		fmt.Printf("Sent to %s: %s.\n", label, how)
		fmt.Printf("Send %s · its reply: `continuum sent %s` (add --wait to wait for it).\n", s.ID[:8], s.ID[:8])
		return 0, nil
	}
	if !*asJSON {
		fmt.Fprintf(os.Stderr, "Sent to %s: %s. Waiting for its reply…\n", label, how)
	}
	rep, final := awaitReply(p, cfg, r, s, deadline, true)
	return showReply(r, s, rep, final, *asJSON, true)
}

// sendSettle: how long after typing a message the session stays locked, so
// the next message sees the agent at work.
var sendSettle = time.Second

// sendLockPath is the lock taken while a message is typed into a session.
func sendLockPath(p core.Paths, to sends.Party) string {
	sum := sha256.Sum256([]byte(to.Key()))
	return filepath.Join(sends.Dir(p), "locks", hex.EncodeToString(sum[:8])+".lock")
}

// delivered: the message reached the agent, or may have: queued in Codex
// to run when the session is reopened, or typed without a confirmation.
func delivered(err error) bool {
	return errors.Is(err, deliver.ErrQueued) || errors.Is(err, deliver.ErrUnconfirmed)
}

// isSelf: the session the message would go to is the one sending it (its
// key or wrapper, or an agent process this command runs under).
func isSelf(from *sends.Party, t sendTarget) bool {
	to := t.party()
	if from != nil && (from.SessionID != "" && from.Key() == to.Key() || from.Wrapper != "" && from.Wrapper == to.Wrapper) {
		return true
	}
	if w := os.Getenv("CONTINUUM_WRAPPER_ID"); w != "" && w == t.wrapper {
		return true
	}
	if t.pid > 0 {
		if _, under := sendAncestry(os.Getpid())[t.pid]; under {
			return true
		}
	}
	return false
}

// waitReason says why a message waits.
func waitReason(label string, err error) string {
	if errors.Is(err, deliver.ErrInputInUse) {
		return label + ": " + errReason(err)
	}
	return label + " is working on a turn"
}

// errReason is err's text after the sentinel it wraps.
func errReason(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, ": "); i >= 0 {
		return msg[i+2:]
	}
	return msg
}

// sessionBusy: the session is working on a turn, so the message waits.
func sessionBusy(err error) bool {
	return errors.Is(err, deliver.ErrBusy) || errors.Is(err, deliver.ErrCodexBusy) || errors.Is(err, opencode.ErrBusy) ||
		errors.Is(err, deliver.ErrInputInUse)
}

func sendError(err error, label string, timeout time.Duration) error {
	switch {
	case errors.Is(err, deliver.ErrInputInUse):
		return fmt.Errorf("nothing was typed into %s: after %s, %s. Send it once the draft is sent or the menu closed, or give a longer --timeout", label, roundDur(timeout), errReason(err))
	case sessionBusy(err):
		return fmt.Errorf("%s was still working on a turn after %s; nothing was typed. Try again later, or give a longer --timeout", label, roundDur(timeout))
	case errors.Is(err, deliver.ErrStillOpen):
		return fmt.Errorf("%s is open somewhere Continuum can't type into (a desktop app, or a terminal started before Continuum was installed), and Continuum never starts a second copy of a session. Nothing was typed: %v", label, err)
	case errors.Is(err, deliver.ErrNoRoute):
		return fmt.Errorf("Continuum can't reach %s, so nothing was typed: %v", label, err)
	}
	return fmt.Errorf("nothing was typed into %s: %v", label, err)
}

// refreshRoute looks the session up again before each attempt: where it
// runs now, and whether it is open, busy or moved on.
func refreshRoute(p core.Paths, cfg core.Config, r *rules.Rules, j *core.Job) *live.State {
	if j.Location != nil && j.Location.Kind == "wrapper" && !deliver.WrapperAlive(p, j.Location.Target) {
		j.Location = nil
	}
	st := sendLiveState(p, cfg, r, j)
	if st != nil && st.Session != nil {
		s := st.Session
		if s.PID > 0 && st.ProcessMatch {
			j.PID = s.PID
			if j.Location == nil {
				j.Location = deliver.LocationFromEnv(p, r, proc.Environ(s.PID))
			}
		}
		if pane := live.TmuxPane(s.Tmux); pane != "" && (j.Location == nil || j.Location.Kind != "wrapper") {
			sock := ""
			if s.PID > 0 {
				if loc := mux.LocateFromEnv(r, proc.Environ(s.PID)); loc != nil && loc.Kind == "tmux" && loc.Target == pane {
					sock = loc.Socket
				}
			}
			if sock == "" && j.Location != nil && j.Location.Kind == "tmux" {
				sock = j.Location.Socket
			}
			j.Location = &core.Location{Kind: "tmux", Target: pane, Socket: sock}
		}
	}
	if j.Location == nil && j.PID > 0 && proc.Alive(j.PID) {
		j.Location = deliver.LocationFromEnv(p, r, proc.Environ(j.PID))
	}
	return st
}

// resolveSendTarget finds the session arg names: a session id (or its first
// 4+ characters), its name, harness:id, a wrapper id from `continuum
// sessions`, or a folder with one open session in it.
func resolveSendTarget(arg string, snap daemon.Snapshot) (sendTarget, error) {
	if isThis(arg) {
		return sendTarget{}, errors.New("`this` is the session the command runs in; name the session to send to (see `continuum sessions`)")
	}
	known := knownSessionsFromSnapshot(snap)
	fromKnown := func(s knownSession) sendTarget {
		t := sendTarget{harness: s.Harness, id: s.ID, cwd: s.Cwd, name: s.Name, entrypoint: s.Entrypoint, pid: s.PID, location: s.Location, open: s.Open}
		if s.Location != nil && s.Location.Kind == "wrapper" {
			t.wrapper = s.Location.Target
		}
		return t
	}
	// Wrappers no listed session accounts for (agents Continuum knows only
	// by their terminal).
	covered := map[string]bool{}
	for _, s := range known {
		if s.Location != nil && s.Location.Kind == "wrapper" && s.Open {
			covered[s.Location.Target] = true
		}
	}
	fromWrapper := func(w daemon.SnapshotWrapper) sendTarget {
		return sendTarget{harness: w.Harness, wrapper: w.ID, cwd: w.Cwd, pid: w.PID, open: true,
			location: &core.Location{Kind: "wrapper", Target: w.ID}}
	}
	if isDirArg(arg) {
		e, err := resolveEntry(arg, nil)
		if err != nil {
			return sendTarget{}, err
		}
		var hits []sendTarget
		for _, s := range known {
			if s.Open && e.Matches(&core.Job{Harness: s.Harness, Cwd: s.Cwd}) {
				hits = append(hits, fromKnown(s))
			}
		}
		for _, w := range snap.Wrappers {
			if !covered[w.ID] && e.Matches(&core.Job{Harness: w.Harness, Cwd: w.Cwd}) {
				hits = append(hits, fromWrapper(w))
			}
		}
		switch len(hits) {
		case 1:
			return hits[0], nil
		case 0:
			return sendTarget{}, fmt.Errorf("no open session in %s (see `continuum sessions`)", e.Dir)
		}
		return sendTarget{}, ambiguousTargets(arg, hits)
	}
	harness := ""
	if i := strings.IndexByte(arg, ':'); i > 0 {
		harness, arg = arg[:i], arg[i+1:]
	}
	wrapperArg := ""
	if harness == "wrapper" {
		harness, wrapperArg = "", arg
		var prefixed []sendTarget
		for _, w := range snap.Wrappers {
			switch {
			case w.ID == arg:
				return wrapperTarget(w, known, fromKnown, fromWrapper), nil
			case len(arg) >= 4 && strings.HasPrefix(w.ID, arg):
				prefixed = append(prefixed, wrapperTarget(w, known, fromKnown, fromWrapper))
			}
		}
		switch len(prefixed) {
		case 1:
			return prefixed[0], nil
		case 0:
			return sendTarget{}, fmt.Errorf("no running wrapper %q (see `continuum sessions`)", arg)
		}
		return sendTarget{}, ambiguousTargets("wrapper:"+arg, prefixed)
	}
	// A name must be given whole (any case): a message never goes to the
	// session a typo happens to start. Ids may be shortened to 4+ characters.
	var named, exact, partial []sendTarget
	for _, s := range known {
		if harness != "" && s.Harness != harness {
			continue
		}
		switch {
		case s.ID == arg || s.Short == arg:
			exact = append(exact, fromKnown(s))
		case s.Name != "" && strings.EqualFold(s.Name, arg):
			named = append(named, fromKnown(s))
		case len(arg) >= 4 && strings.HasPrefix(s.ID, arg):
			partial = append(partial, fromKnown(s))
		}
	}
	if len(named) > 1 {
		// An open session over closed ones with the same name.
		var open []sendTarget
		for _, h := range named {
			if h.open {
				open = append(open, h)
			}
		}
		if len(open) == 1 {
			named = open
		}
	}
	exact = append(exact, named...)
	for _, w := range snap.Wrappers {
		if harness != "" && w.Harness != harness || covered[w.ID] {
			continue
		}
		if w.ID == arg {
			exact = append(exact, wrapperTarget(w, known, fromKnown, fromWrapper))
		} else if len(arg) >= 4 && strings.HasPrefix(w.ID, arg) {
			partial = append(partial, wrapperTarget(w, known, fromKnown, fromWrapper))
		}
	}
	hits := partial
	if len(exact) > 0 {
		hits = exact
	}
	if len(hits) == 0 && wrapperArg == "" {
		hits = endedSessions(harness, arg)
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return sendTarget{}, fmt.Errorf("%w %q (see `continuum sessions`)", errSessionNotFound, arg)
	}
	return sendTarget{}, ambiguousTargets(arg, hits)
}

// endedSessions are the sessions Continuum recorded that id (or its first
// 8+ characters) names, though they are no longer listed: quit, or not
// seen for days. The agent's own resume command continues them.
func endedSessions(harness, id string) []sendTarget {
	if len(id) < 8 {
		return nil
	}
	recorded := map[string]*store.Session{}
	_ = store.LoadJSON(core.GetPaths().Sessions, &recorded)
	var exact, prefix []sendTarget
	for _, st := range recorded {
		if st == nil || st.SessionID == "" || harness != "" && st.Harness != harness {
			continue
		}
		t := sendTarget{harness: st.Harness, id: st.SessionID, cwd: st.Cwd, entrypoint: st.Entrypoint}
		if st.SessionID == id {
			exact = append(exact, t)
		} else if strings.HasPrefix(st.SessionID, id) {
			prefix = append(prefix, t)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return prefix
}

// wrapperTarget is the session a wrapper holds, when Continuum knows it.
func wrapperTarget(w daemon.SnapshotWrapper, known []knownSession, fromKnown func(knownSession) sendTarget, fromWrapper func(daemon.SnapshotWrapper) sendTarget) sendTarget {
	if w.ActiveSessionID != "" {
		for _, s := range known {
			if s.Harness == w.Harness && s.ID == w.ActiveSessionID {
				t := fromKnown(s)
				t.wrapper, t.location, t.open = w.ID, &core.Location{Kind: "wrapper", Target: w.ID}, true
				return t
			}
		}
	}
	return fromWrapper(w)
}

func ambiguousTargets(arg string, hits []sendTarget) error {
	shorts := map[string]int{}
	for _, h := range hits {
		shorts[shortID(h.id)]++
	}
	var names []string
	for _, h := range hits {
		id := h.id
		if id == "" {
			id = "wrapper:" + h.wrapper
		} else if shorts[shortID(id)] == 1 {
			id = shortID(id) // otherwise the whole id tells them apart
		}
		n := h.harness + ":" + id
		if h.name != "" {
			n += " " + h.name
		} else if h.cwd != "" {
			n += " in " + filepath.Base(h.cwd)
		}
		names = append(names, n)
	}
	return fmt.Errorf("%q %w: %s (name one by its id)", arg, scope.ErrAmbiguous, strings.Join(names, ", "))
}

// agentMayMessage: messages from agents are allowed to this session, and
// these two sessions haven't been messaging each other too much.
func agentMayMessage(p core.Paths, t sendTarget, from sends.Party, now time.Time) error {
	pol, err := sends.LoadPolicy(p)
	if err != nil {
		return err
	}
	if !pol.Allows(t.job(now)) {
		if !pol.On() {
			return errors.New("messages from agents are off. Only the user can turn them on, with `continuum agent-send on` (every session) or `continuum agent-send on SESSION|FOLDER`; ask them")
		}
		return errors.New("that session doesn't accept messages from agents. The user can allow it with `continuum agent-send on SESSION|FOLDER`; ask them")
	}
	if why := sends.LimitReached(sends.List(p), from, t.party(), now); why != "" {
		return errors.New(why)
	}
	return nil
}

// pendingResume is a resume Continuum has planned for the session: it
// stopped on a limit or an error, and a message would stop the same way.
func pendingResume(p core.Paths, t sendTarget) *core.Job {
	jobs, _ := store.LoadJobs(p.Jobs)
	for _, j := range jobs {
		if j.State != core.StatePending || j.Harness != t.harness {
			continue
		}
		if t.id != "" && j.SessionID == t.id ||
			t.id == "" && t.wrapper != "" && j.Location != nil && j.Location.Kind == "wrapper" && j.Location.Target == t.wrapper {
			return j
		}
	}
	return nil
}

func waitingFor(j *core.Job) string {
	if j.Kind == core.KindTransient {
		return "a temporary API error to pass"
	}
	return "its usage limit to reset"
}

// fromAgentNote starts a message from another agent: who sent it, and how
// its reply gets back.
func fromAgentNote(r *rules.Rules, from sends.Party) string {
	who := agentName(r, from.Harness) + " session"
	if sh := from.Short(); sh != "" && from.SessionID != "" {
		who += " " + sh
	}
	if from.Cwd != "" {
		who += " in " + filepath.Base(from.Cwd)
	}
	// Whether or not it waits, the sender reads the reply with `continuum
	// sent`: the receiver needn't send one (which it may not be allowed to).
	return "[Message from " + who + ", sent with Continuum. Your reply goes back to it.]"
}

func agentName(r *rules.Rules, harness string) string {
	if r != nil {
		if h := r.Harness(harness); h != nil && h.DisplayName != "" && (harness == "generic" || r.Harnesses[harness] != nil) {
			return h.DisplayName
		}
	}
	return harness
}

// sendLabel names a session the way history does: agent · folder · id.
func sendLabel(r *rules.Rules, pt sends.Party, name string) string {
	parts := []string{agentName(r, pt.Harness)}
	if name != "" {
		parts = append(parts, name)
	} else if pt.Cwd != "" {
		parts = append(parts, filepath.Base(pt.Cwd))
	}
	if pt.SessionID != "" {
		parts = append(parts, pt.Short())
	} else if pt.Wrapper != "" {
		parts = append(parts, "wrapper "+pt.Short())
	}
	return strings.Join(parts, " · ")
}

func describeVia(res deliver.Result) string {
	switch res.Via {
	case "wrapper":
		return "typed into its terminal"
	case "codex-app-server":
		return "started a turn through the Codex app server"
	case opencode.LocationKind:
		return "queued through the OpenCode server"
	case "":
		return res.Detail
	}
	if strings.HasPrefix(res.Detail, "typed into ") {
		// A pane: its multiplexer and pane, not the socket's path.
		target, _, _ := strings.Cut(strings.TrimPrefix(res.Detail, "typed into "), "@")
		if kind, pane, ok := strings.Cut(target, ":"); ok && kind == res.Via {
			return "typed into its " + kind + " pane " + pane
		}
		return "typed into " + target
	}
	switch {
	case strings.HasSuffix(res.Via, "-resume"):
		return "it wasn't open, so Continuum resumed it with the agent's own command (" + res.Via + ")"
	case strings.HasSuffix(res.Via, "-attach"):
		return "typed into the session running in the background (" + res.Via + ")"
	case res.Via == "codex-queue":
		return "queued in the open Codex session (the Codex app or a terminal)"
	}
	return "through " + res.Via + " (" + res.Detail + ")"
}

var plainID = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// transcriptFor is the session's transcript, for its reply: from Continuum's
// records, else where the agent keeps it.
func transcriptFor(p core.Paths, cfg core.Config, harness, id string) string {
	if id == "" {
		return ""
	}
	sessions := map[string]*store.Session{}
	_ = store.LoadJSON(p.Sessions, &sessions)
	if s := sessions[store.SessionKey(harness, id)]; s != nil && s.TranscriptPath != "" {
		return s.TranscriptPath
	}
	if !plainID.MatchString(id) {
		return ""
	}
	var pattern string
	switch harness {
	case "claude":
		pattern = filepath.Join(cfg.ClaudeDir(), "projects", "*", id+".jsonl")
	case "codex":
		pattern = filepath.Join(cfg.CodexDir(), "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl")
	default:
		return ""
	}
	if m, _ := filepath.Glob(pattern); len(m) == 1 {
		return m[0]
	}
	return ""
}

func fileSize(path string) int64 {
	if path == "" {
		return 0
	}
	if st, err := os.Stat(path); err == nil {
		return st.Size()
	}
	return 0
}

func roundDur(d time.Duration) string {
	switch {
	case d >= time.Hour:
		return d.Round(time.Minute).String()
	case d >= time.Minute:
		return d.Round(time.Second).String()
	}
	return d.Round(time.Second).String()
}

// recordSend notes the send in history.jsonl, without its text.
func recordSend(p core.Paths, r *rules.Rules, s *sends.Send, action string, extra map[string]any) {
	e := map[string]any{"action": action, "key": s.To.Key(), "harness": s.To.Harness, "session": s.To.SessionID, "send": s.ID}
	if s.To.SessionID == "" && s.To.Wrapper != "" {
		e["key"] = s.To.Harness + "@wrapper:" + s.To.Wrapper
	}
	if s.To.Cwd != "" {
		e["cwd"] = s.To.Cwd
	}
	if s.From != nil {
		e["sender"] = strings.TrimSpace(agentName(r, s.From.Harness) + " session " + s.From.Short())
	}
	for k, v := range extra {
		e[k] = v
	}
	store.AppendHistory(p.History, e)
}

// repliesByHook: the agent's own hook reports its reply (and Continuum's
// hooks are installed for it).
func repliesByHook(cfg core.Config, harness string) bool {
	for _, t := range hooks.Targets(cfg) {
		if t.Harness != harness {
			continue
		}
		if !slices.ContainsFunc(t.Events, func(e string) bool { return strings.EqualFold(e, "stop") }) {
			return false
		}
		ok, _ := hooks.Installed(t)
		return ok
	}
	return false
}

// promptHooked: Continuum's hooks for the agent report each prompt with its
// text, so a reply is recorded only for the turn that message started.
// Claude Code's UserPromptSubmit and Cursor's beforeSubmitPrompt send it as
// "prompt".
func promptHooked(cfg core.Config, harness string) bool {
	if harness != "claude" && harness != "cursor" {
		return false
	}
	for _, t := range hooks.Targets(cfg) {
		if t.Harness != harness {
			continue
		}
		if !slices.ContainsFunc(t.Events, func(e string) bool {
			return strings.EqualFold(e, "UserPromptSubmit") || strings.EqualFold(e, "beforeSubmitPrompt")
		}) {
			return false
		}
		ok, _ := hooks.Installed(t)
		return ok
	}
	return false
}

// awaitReply waits until the reply to s is known or deadline passes. A
// message typed into a multiplexer pane is read off the pane meanwhile.
func awaitReply(p core.Paths, cfg core.Config, r *rules.Rules, s *sends.Send, deadline time.Time, original bool) (sends.Reply, bool) {
	hook := repliesByHook(cfg, s.To.Harness)
	var pane *paneReader
	if loc := s.Location; loc != nil && loc.Kind != "wrapper" && r.Multiplexers[loc.Kind] != nil {
		pane = &paneReader{original: original}
	}
	for {
		if rep, final := sends.Collect(p, s, hook, time.Now()); final {
			sends.Unwatch(p, s.ID)
			return rep, true
		}
		if pane != nil {
			pane.poll(p, cfg, r, s)
		}
		if !time.Now().Before(deadline) {
			return sends.Collect(p, s, hook, time.Now())
		}
		time.Sleep(replyPoll)
	}
}

// paneReader reads a reply off a multiplexer pane once its turn is over.
type paneReader struct {
	// original: this is the command that typed the message, so the pane
	// has been watched since. Read later (`continuum sent`), a screen
	// without the message on it may show another turn.
	original  bool
	last      string
	changedAt time.Time
	sawBusy   bool
	waiting   string
	done      bool
	fails     int
	polls     int
	closedAt  time.Time
}

func (w *paneReader) poll(p core.Paths, cfg core.Config, r *rules.Rules, s *sends.Send) {
	if w.done {
		return
	}
	now := time.Now()
	gone := func(why string) {
		_ = sends.WriteReply(p, s.ID, sends.Reply{At: now, Source: sends.SourceScreen, Final: true, Error: why})
		w.done = true
	}
	text, err := mux.Capture(r, s.Location)
	if err != nil {
		if w.fails++; w.fails >= 5 {
			gone("its pane is gone: " + err.Error())
		}
		return
	}
	w.fails = 0
	// The agent says the session closed: its reply, if any, had time to be
	// recorded by its hook or transcript.
	if w.polls++; w.polls%5 == 1 && s.To.SessionID != "" {
		j := &core.Job{Harness: s.To.Harness, SessionID: s.To.SessionID, Cwd: s.To.Cwd}
		if st := sendLiveState(p, cfg, r, j); st != nil && st.Checked && !st.Open {
			if w.closedAt.IsZero() {
				w.closedAt = now
			} else if now.Sub(w.closedAt) > 10*time.Second {
				gone(agentName(r, s.To.Harness) + " closed the session before it finished")
				return
			}
		} else {
			w.closedAt = time.Time{}
		}
	}
	if text != w.last || w.changedAt.IsZero() {
		w.last, w.changedAt = text, now
	}
	h := r.Harness(s.To.Harness)
	if r.Busy(h, text) != "" {
		w.sawBusy = true
		return
	}
	if now.Sub(w.changedAt) < paneReplySettle {
		return
	}
	if d := r.BlockingDialog(text); d != "" {
		if d != w.waiting {
			w.waiting = d
			_ = sends.WriteReply(p, s.ID, sends.Reply{At: now, Source: sends.SourceScreen, Waiting: d})
		}
		return
	}
	reply, partial, ok := sends.ScreenReply(text, s.Probe, s.Tail)
	if !ok || partial && (!w.original || !w.sawBusy) {
		return
	}
	_ = sends.WriteReply(p, s.ID, sends.Reply{Text: reply, At: now, Source: sends.SourceScreen, Final: true, Partial: partial})
	w.done = true
}

var replySources = map[string]string{
	sends.SourceHook:       "its Stop hook",
	sends.SourceTranscript: "its transcript",
	sends.SourceScreen:     "its screen",
}

// showReply prints a reply: its text on standard output, what it is on
// standard error. The exit code says whether there was one.
func showReply(r *rules.Rules, s *sends.Send, rep sends.Reply, final, asJSON, waited bool) (int, error) {
	label := sendLabel(r, s.To, s.Name)
	if asJSON {
		var rp *sends.Reply
		if final || rep.Text != "" || rep.Waiting != "" {
			rp = &rep
		}
		if err := printSendJSON(s, rp); err != nil {
			return 0, err
		}
		switch {
		case !final:
			return exitNoReply, nil
		case rep.Error != "":
			return 1, nil
		}
		return 0, nil
	}
	if s.State == sends.StateFailed {
		return 1, fmt.Errorf("the message to %s wasn't typed: %s", label, s.Error)
	}
	if !final {
		msg := "No reply from " + label + " yet"
		if waited {
			msg += " (it may still be working)"
		}
		if rep.Waiting != "" {
			msg += "; it is waiting on a menu or approval prompt: " + rep.Waiting
		}
		fmt.Fprintf(os.Stderr, "%s. `continuum sent %s --wait` keeps waiting.\n", msg, s.ID[:8])
		return exitNoReply, nil
	}
	if rep.Text == "" && rep.Error != "" {
		fmt.Fprintf(os.Stderr, "No reply from %s: %s.\n", label, strings.TrimSuffix(rep.Error, "."))
		return 1, nil
	}
	if rep.Text != "" {
		fmt.Println(rep.Text)
	}
	note := "Reply from " + label + ", read from " + replySources[rep.Source]
	if rep.Partial {
		note += " (its start had scrolled off the screen)"
	}
	fmt.Fprintln(os.Stderr, "— "+note+".")
	if rep.Error != "" {
		fmt.Fprintln(os.Stderr, "The turn ended on an error: "+rep.Error)
		return 1, nil
	}
	return 0, nil
}

type sendJSON struct {
	ID     string       `json:"id"`
	To     sends.Party  `json:"to"`
	Name   string       `json:"name,omitempty"`
	From   *sends.Party `json:"from"`
	State  string       `json:"state"`
	Via    string       `json:"via,omitempty"`
	Detail string       `json:"detail,omitempty"`
	Error  string       `json:"error,omitempty"`
	SentAt time.Time    `json:"sent_at"`
	Reply  *sends.Reply `json:"reply"`
}

func printSendJSON(s *sends.Send, rep *sends.Reply) error {
	out := sendJSON{ID: s.ID, To: s.To, Name: s.Name, From: s.From, State: s.State, Via: s.Via, Detail: s.Detail, Error: s.Error, SentAt: s.SentAt, Reply: rep}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

// cmdSent lists recent sends, or shows (and with --wait, waits for) one's
// reply.
func cmdSent(args []string) (int, error) {
	fs := newFlagSet("sent")
	wait := fs.Bool("wait", false, "Wait for the reply if it hasn't come yet.")
	timeout := fs.Duration("timeout", 10*time.Minute, "How long --wait waits.")
	asJSON := fs.Bool("json", false, "Print as JSON.")
	pos, err := parseFlagsAnywhere(fs, args)
	if err != nil {
		return 0, err
	}
	p := core.GetPaths()
	cfg, _ := core.LoadConfig(p.Config)
	r, _ := rules.Cached(p.Rules)
	sends.Prune(p, time.Now())
	if len(pos) == 0 {
		return 0, listSends(p, cfg, r, *asJSON)
	}
	if len(pos) > 1 {
		return 0, errors.New("usage: continuum sent [ID] [--wait] [--json]")
	}
	s, err := sends.Find(p, pos[0])
	if err != nil {
		return 0, err
	}
	if s.State != sends.StateSent {
		if *asJSON {
			return 1, printSendJSON(s, nil)
		}
		if s.State == sends.StateFailed {
			return 1, fmt.Errorf("the message to %s wasn't typed: %s", sendLabel(r, s.To, s.Name), s.Error)
		}
		return 1, fmt.Errorf("the message to %s is still being sent", sendLabel(r, s.To, s.Name))
	}
	deadline := time.Now()
	if *wait {
		deadline = deadline.Add(*timeout)
	} else if _, final := sends.Collect(p, s, repliesByHook(cfg, s.To.Harness), deadline); !final && s.Location != nil && r.Multiplexers[s.Location.Kind] != nil {
		// A reply that only shows on its pane: look long enough to see the
		// screen is still.
		deadline = deadline.Add(paneReplySettle + 2*replyPoll)
	}
	rep, final := awaitReply(p, cfg, r, s, deadline, false)
	return showReply(r, s, rep, final, *asJSON, *wait)
}

func listSends(p core.Paths, cfg core.Config, r *rules.Rules, asJSON bool) error {
	list := sends.List(p)
	now := time.Now()
	if asJSON {
		out := make([]sendJSON, 0, len(list))
		for _, s := range list {
			row := sendJSON{ID: s.ID, To: s.To, Name: s.Name, From: s.From, State: s.State, Via: s.Via, Detail: s.Detail, Error: s.Error, SentAt: s.SentAt}
			if s.State == sends.StateSent {
				if rep, final := sends.Collect(p, s, repliesByHook(cfg, s.To.Harness), now); final || rep.Text != "" {
					row.Reply = &rep
				}
			}
			out = append(out, row)
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	}
	if len(list) == 0 {
		fmt.Println("Nothing sent in the last day. Send a message with `continuum send SESSION \"TEXT\"`.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SENT\tTO\tFROM\tREPLY\tID")
	for _, s := range list {
		from := "you"
		if s.From != nil {
			from = agentName(r, s.From.Harness)
			if sh := s.From.Short(); sh != "" {
				from += " " + sh
			}
		}
		state := ""
		switch s.State {
		case sends.StateFailed:
			state = "not sent: " + clip(s.Error, 50)
		case sends.StateSending:
			state = "being sent"
		default:
			rep, final := sends.Collect(p, s, repliesByHook(cfg, s.To.Harness), now)
			if final {
				sends.Unwatch(p, s.ID)
			}
			switch {
			case final && rep.Error != "":
				state = "ended on an error " + ago(rep.At)
			case final:
				state = "replied " + ago(rep.At)
			case rep.Waiting != "":
				state = "waiting on a menu or approval prompt"
			default:
				state = "no reply yet"
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", ago(s.SentAt), sendLabel(r, s.To, s.Name), from, state, s.ID[:8])
	}
	_ = w.Flush()
	fmt.Println("\n`continuum sent ID` prints a reply (--wait waits for it).")
	return nil
}

const agentSendUsage = `usage: continuum agent-send [on|off] [SESSION|FOLDER ...]

Which sessions accept messages from other agents (` + "`continuum send`" + ` run by an agent).
A person can always send.
  continuum agent-send                  show the setting
  continuum agent-send on               every session accepts them
  continuum agent-send on SESSION|DIR   only these sessions (or every session in a folder)
  continuum agent-send off              none does (the default)
  continuum agent-send off SESSION|DIR  stop allowing one of them`

// cmdAgentSend shows or changes which sessions accept messages from
// other agents.
func cmdAgentSend(args []string) error {
	p := core.GetPaths()
	if len(args) == 0 {
		pol, err := sends.LoadPolicy(p)
		if err != nil {
			return err
		}
		switch {
		case pol.All:
			fmt.Println("Messages from agents: on for every session. An agent can send any session a message with `continuum send`.")
		case len(pol.Allow) > 0:
			fmt.Println("Messages from agents: on for these sessions only:")
			for _, e := range pol.Allow {
				fmt.Println("  " + e.String())
			}
		default:
			fmt.Println("Messages from agents: off (the default). Agents can't send sessions messages with `continuum send`; you can.")
		}
		fmt.Printf("Agents may send the same two sessions %d messages in %d minutes, and one session %d in an hour, so they can't keep each other busy.\n",
			sends.PairLimit, int(sends.PairWindow.Minutes()), sends.ReceiverLimit)
		fmt.Println("Change with `continuum agent-send on|off [SESSION|FOLDER]`.")
		return nil
	}
	on := false
	switch strings.ToLower(args[0]) {
	case "on", "true", "yes", "allow":
		on = true
	case "off", "false", "no", "deny", "default", "reset":
	default:
		return errors.New(agentSendUsage)
	}
	if on {
		// The point is that agents can't message each other unless a person
		// decided they may: an agent can turn it off, never on.
		if from, _ := sendSender(); from != nil {
			return errors.New("only a person can let agents send messages: ask the user to run `continuum agent-send on` in their own terminal")
		}
	}
	targets := args[1:]
	if len(targets) == 0 {
		_, err := sends.UpdatePolicy(p, func(pol *sends.Policy) error {
			pol.All, pol.Allow = on, nil
			return nil
		})
		if err != nil {
			return err
		}
		if on {
			fmt.Println("Messages from agents: on for every session.")
		} else {
			fmt.Println("Messages from agents: off. Only you can send sessions messages.")
		}
		return nil
	}
	known := knownSessions()
	var entries []scope.Entry
	for _, a := range targets {
		e, err := resolveEntry(a, known)
		if err != nil {
			return err
		}
		entries = append(entries, e)
	}
	pol, err := sends.UpdatePolicy(p, func(pol *sends.Policy) error {
		for _, e := range entries {
			if on {
				pol.Allow, _ = scope.Add(pol.Allow, e)
			} else {
				pol.Allow, _ = scope.Remove(pol.Allow, e, false)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, e := range entries {
		if on {
			fmt.Println("Accepts messages from agents: " + e.String())
		} else {
			fmt.Println("No longer accepts messages from agents: " + e.String())
		}
	}
	if pol.All {
		fmt.Println("(Every session accepts them anyway: `continuum agent-send off` turns that off.)")
	}
	return nil
}
