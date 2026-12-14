// Package sends records the messages `continuum send` types into agent
// sessions, and the replies to them. A reply is taken from whichever source
// can tell: the agent's Stop hook (the reply itself), its transcript (Claude
// Code, Codex), or its screen (any agent Continuum can see).
//
// Everything lives in ~/.continuum/sends, readable only by you, and is
// removed after a day.
package sends

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/continuum-dev/continuum/internal/core"
)

// Send states.
const (
	StateSending = "sending" // being typed (or waiting for the session to be free)
	StateSent    = "sent"
	StateFailed  = "failed"
)

// Reply sources, best first.
const (
	SourceHook       = "hook"
	SourceTranscript = "transcript"
	SourceScreen     = "screen"
)

// Keep is how long a send and its reply are kept.
const Keep = 24 * time.Hour

// Party is one end of a send: an agent session, by its id or, for an agent
// Continuum knows only by its terminal, by its wrapper.
type Party struct {
	Harness   string `json:"harness"`
	SessionID string `json:"session_id,omitempty"`
	Wrapper   string `json:"wrapper,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
}

// Key identifies the session for counting and matching.
func (p Party) Key() string {
	if p.SessionID != "" {
		return p.Harness + ":" + p.SessionID
	}
	return p.Harness + "@wrapper:" + p.Wrapper
}

// Short is the session's usual 8-character id, else its wrapper's.
func (p Party) Short() string {
	id := p.SessionID
	if id == "" {
		id = p.Wrapper
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// Send is one message typed into a session.
type Send struct {
	ID   string `json:"id"`
	To   Party  `json:"to"`
	Name string `json:"name,omitempty"` // the session's name, for display
	// From is the agent session that sent it; nil when a person did.
	From   *Party    `json:"from,omitempty"`
	SentAt time.Time `json:"sent_at"`
	State  string    `json:"state"`
	Via    string    `json:"via,omitempty"`
	Detail string    `json:"detail,omitempty"`
	Error  string    `json:"error,omitempty"`
	Chars  int       `json:"chars"`
	// Probe is the start of the message as typed, to find it in the
	// transcript and on the screen.
	Probe string `json:"probe,omitempty"`
	// Tail is the end of the message, to tell where its echo ends on the
	// screen.
	Tail string `json:"tail,omitempty"`
	// ArmOnPrompt: the agent's hooks report each prompt submitted, so only
	// a turn after the hook has shown this message is its reply.
	ArmOnPrompt bool `json:"arm_on_prompt,omitempty"`
	// TranscriptPath and TranscriptSize: the session's transcript and its
	// size just before the message was typed. The reply is after that.
	TranscriptPath string `json:"transcript_path,omitempty"`
	TranscriptSize int64  `json:"transcript_size,omitempty"`
	// Location: where it was typed (a multiplexer pane is read for the reply
	// by `--wait`).
	Location *core.Location `json:"location,omitempty"`
}

// Reply is what a session answered.
type Reply struct {
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
	Source string    `json:"source"`
	// Final: the turn ended. A reply that is not final is the latest known
	// so far.
	Final bool `json:"final"`
	// Error: the turn ended on an error (Kind says which, when known).
	Error string `json:"error,omitempty"`
	Kind  string `json:"kind,omitempty"`
	// Partial: read off the screen, and its start had scrolled away.
	Partial bool `json:"partial,omitempty"`
	// Waiting: what the session is waiting on before it can finish (a menu
	// or approval prompt), when known.
	Waiting string `json:"waiting,omitempty"`
}

// marker is the note a hook looks for: a send waiting for this session's reply.
type marker struct {
	ID        string    `json:"id"`
	Harness   string    `json:"harness"`
	SessionID string    `json:"session_id,omitempty"`
	Wrapper   string    `json:"wrapper,omitempty"`
	SentAt    time.Time `json:"sent_at"`
	// ArmOnPrompt: the agent's prompt hook reports each prompt, so a turn
	// is this message's only once that hook has shown the message (ArmedAt).
	ArmOnPrompt bool      `json:"arm_on_prompt,omitempty"`
	Probe       string    `json:"probe,omitempty"`
	ArmedAt     time.Time `json:"armed_at,omitzero"`
	// PromptAt: for an agent whose prompt hook doesn't say what the prompt
	// was, the first prompt submitted after the message (the message).
	PromptAt time.Time `json:"prompt_at,omitzero"`
}

// Dir is where sends are kept.
func Dir(p core.Paths) string { return filepath.Join(p.Home, "sends") }

func waitingDir(p core.Paths) string { return filepath.Join(Dir(p), "waiting") }

func metaPath(p core.Paths, id string) string { return filepath.Join(Dir(p), id+".json") }

func replyPath(p core.Paths, id, source string) string {
	return filepath.Join(Dir(p), id+"."+source+".reply.json")
}

// NewID returns a new send id.
func NewID() string { return core.NewID() }

// ValidID reports whether id looks like a send id (lowercase hex), so it is
// safe in a file name.
func ValidID(id string) bool {
	if len(id) < 4 || len(id) > 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Normalize collapses white space, as text is typed (on one line) and shown.
func Normalize(s string) string { return strings.Join(strings.Fields(s), " ") }

// MakeProbe is the start of a message, normalized, kept to find it again.
func MakeProbe(text string) string {
	s := Normalize(text)
	if utf8.RuneCountInString(s) > 80 {
		s = string([]rune(s)[:80])
	}
	return s
}

// MakeTail is the end of a message, normalized.
func MakeTail(text string) string {
	s := Normalize(text)
	if r := []rune(s); len(r) > 40 {
		s = string(r[len(r)-40:])
	}
	return s
}

// probeKey is the part of a probe that must appear where the message is
// shown: agents may wrap or cut long lines.
func probeKey(probe string) string {
	s := Normalize(probe)
	if r := []rune(s); len(r) > 32 {
		s = string(r[:32])
	}
	return s
}

// Mentions reports whether text shows the message the probe was made from.
func Mentions(text, probe string) bool {
	k := probeKey(probe)
	return k != "" && strings.Contains(Normalize(text), k)
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return core.WriteFileAtomic(path, append(data, '\n'), 0o600)
}

// Save writes s.
func Save(p core.Paths, s *Send) error {
	if !ValidID(s.ID) {
		return fmt.Errorf("invalid send id %q", s.ID)
	}
	if err := os.MkdirAll(Dir(p), 0o700); err != nil {
		return err
	}
	return writeJSON(metaPath(p, s.ID), s)
}

// Load reads the send with this exact id.
func Load(p core.Paths, id string) (*Send, error) {
	if !ValidID(id) {
		return nil, fmt.Errorf("no send %q", id)
	}
	data, err := os.ReadFile(metaPath(p, id))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no send %q (sends are kept for a day; see `continuum sent`)", id)
		}
		return nil, err
	}
	var s Send
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("send %s is unreadable: %w", id, err)
	}
	return &s, nil
}

// ErrAmbiguous: an id prefix names more than one send.
var ErrAmbiguous = errors.New("matches more than one send")

// Find returns the send whose id is or starts with prefix (4+ characters).
func Find(p core.Paths, prefix string) (*Send, error) {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	if !ValidID(prefix) {
		return nil, fmt.Errorf("%q is not a send id (see `continuum sent`)", prefix)
	}
	var hits []*Send
	for _, s := range List(p) {
		if s.ID == prefix {
			return s, nil
		}
		if strings.HasPrefix(s.ID, prefix) {
			hits = append(hits, s)
		}
	}
	switch len(hits) {
	case 0:
		return nil, fmt.Errorf("no send %q (sends are kept for a day; see `continuum sent`)", prefix)
	case 1:
		return hits[0], nil
	}
	return nil, fmt.Errorf("%q %w; give more of its id", prefix, ErrAmbiguous)
}

// List returns every kept send, newest first.
func List(p core.Paths) []*Send {
	entries, err := os.ReadDir(Dir(p))
	if err != nil {
		return nil
	}
	var out []*Send
	for _, e := range entries {
		name := e.Name()
		id, ok := strings.CutSuffix(name, ".json")
		if !ok || e.IsDir() || !ValidID(id) {
			continue
		}
		if s, err := Load(p, id); err == nil {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SentAt.After(out[j].SentAt) })
	return out
}

// Watch lets hooks record the reply to s.
func Watch(p core.Paths, s *Send) error {
	if err := os.MkdirAll(waitingDir(p), 0o700); err != nil {
		return err
	}
	return writeJSON(filepath.Join(waitingDir(p), s.ID+".json"), marker{
		ID: s.ID, Harness: s.To.Harness, SessionID: s.To.SessionID, Wrapper: s.To.Wrapper, SentAt: s.SentAt,
		ArmOnPrompt: s.ArmOnPrompt && s.Probe != "", Probe: s.Probe,
	})
}

// Reset forgets an attempt to send s that typed nothing: hooks stop
// recording for it, and what they recorded meanwhile (another turn's end)
// is dropped.
func Reset(p core.Paths, id string) {
	if !ValidID(id) {
		return
	}
	Unwatch(p, id)
	for _, src := range []string{SourceHook, SourceTranscript, SourceScreen} {
		_ = os.Remove(replyPath(p, id, src))
	}
}

// Unwatch stops hooks recording replies to send id.
func Unwatch(p core.Paths, id string) {
	if ValidID(id) {
		_ = os.Remove(filepath.Join(waitingDir(p), id+".json"))
	}
}

// WriteReply records a reply to send id from r.Source.
func WriteReply(p core.Paths, id string, r Reply) error {
	if !ValidID(id) {
		return fmt.Errorf("invalid send id %q", id)
	}
	switch r.Source {
	case SourceHook, SourceTranscript, SourceScreen:
	default:
		return fmt.Errorf("unknown reply source %q", r.Source)
	}
	if err := os.MkdirAll(Dir(p), 0o700); err != nil {
		return err
	}
	return writeJSON(replyPath(p, id, r.Source), r)
}

// Replies returns the replies recorded for send id, by source.
func Replies(p core.Paths, id string) map[string]Reply {
	out := map[string]Reply{}
	if !ValidID(id) {
		return out
	}
	for _, src := range []string{SourceHook, SourceTranscript, SourceScreen} {
		data, err := os.ReadFile(replyPath(p, id, src))
		if err != nil {
			continue
		}
		var r Reply
		if json.Unmarshal(data, &r) == nil {
			r.Source = src
			out[src] = r
		}
	}
	return out
}

// Prune removes sends, replies and waiting notes older than Keep.
func Prune(p core.Paths, now time.Time) {
	for _, dir := range []string{Dir(p), waitingDir(p)} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			info, err := e.Info()
			if err != nil || now.Sub(info.ModTime()) <= Keep {
				continue
			}
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// HookEvent is what an agent's hook reports at the end of a turn, for
// CaptureHook.
type HookEvent struct {
	Harness   string
	SessionID string
	Wrapper   string // CONTINUUM_WRAPPER_ID of the hook's agent, if any
	// Event is the hook's event name, lower case: stop, stopfailure,
	// afteragentresponse, or a prompt's: userpromptsubmit,
	// beforesubmitprompt.
	Event  string
	Prompt string // the prompt submitted, for a prompt's event
	Text   string // the reply (last_assistant_message, or Cursor's text)
	// Unattended: a print-mode or SDK run (the agent's entrypoint says so),
	// such as one started from the session's own shell.
	Unattended bool
	Error      string
	Kind       string // for stopfailure: usage_limit, transient, ...
	At         time.Time
}

// CaptureHook records the reply a hook reports for every send waiting on
// this session, and returns how many it updated. It is called on every hook
// and must stay fast: with nothing waiting it reads one empty folder.
func CaptureHook(p core.Paths, ev HookEvent) int {
	entries, err := os.ReadDir(waitingDir(p))
	if err != nil || len(entries) == 0 {
		return 0
	}
	final, prompt := false, false
	switch ev.Event {
	case "stop", "stopfailure":
		final = true
	case "afteragentresponse":
	case "userpromptsubmit", "beforesubmitprompt":
		prompt = true
	default:
		return 0
	}
	n := 0
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !ValidID(id) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(waitingDir(p), e.Name()))
		if err != nil {
			continue
		}
		var m marker
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		match := m.SessionID != "" && m.SessionID == ev.SessionID ||
			// Known only by its wrapper: not a print-mode run started from
			// the agent's own shell, which inherits the wrapper's id.
			m.SessionID == "" && m.Wrapper != "" && m.Wrapper == ev.Wrapper && !ev.Unattended
		// A turn that ended before the message was typed is an earlier one.
		if !match || m.Harness != "" && ev.Harness != "" && m.Harness != ev.Harness || ev.At.Before(m.SentAt) {
			continue
		}
		path := filepath.Join(waitingDir(p), e.Name())
		if prompt {
			text := strings.TrimSpace(ev.Prompt)
			ours := m.ArmOnPrompt && (text == "" || strings.Contains(Normalize(text), probeKey(m.Probe)))
			switch {
			case m.ArmOnPrompt && m.ArmedAt.IsZero() && ours:
				// The message itself, submitted: the turn from now on is its.
				m.ArmedAt = ev.At
			case m.ArmOnPrompt && m.ArmedAt.IsZero():
				continue // another prompt, before the message's own
			case !m.ArmOnPrompt && m.PromptAt.IsZero():
				// The agent doesn't say which prompt: the first one after the
				// message was typed is the message.
				m.PromptAt = ev.At
			default:
				// Another prompt after the message's own: its turn is over
				// (interrupted, or it never ended with a Stop). What the
				// transcript or screen shows of it is its reply.
				Unwatch(p, id)
				n++
				continue
			}
			if writeJSON(path, m) == nil {
				n++
			}
			continue
		}
		// Until then, a turn that ends is one that was running already.
		if m.ArmOnPrompt && m.ArmedAt.IsZero() {
			continue
		}
		r := Replies(p, id)[SourceHook]
		r.Source, r.At = SourceHook, ev.At
		if t := strings.TrimSpace(ev.Text); t != "" {
			r.Text = t
		}
		if ev.Event == "stopfailure" {
			r.Error, r.Kind = strings.TrimSpace(ev.Error), ev.Kind
			if r.Error == "" {
				r.Error = "the turn ended on an error"
			}
		}
		r.Final = final
		if WriteReply(p, id, r) == nil {
			n++
			if final {
				Unwatch(p, id)
			}
		}
	}
	return n
}

// transcriptLag: how long after a hook's report of a turn's end its
// transcript may still be behind.
const transcriptLag = 10 * time.Second

// Collect returns the best reply known for s, and whether its turn has
// ended. A hook's reply is the reply itself; the transcript's is next; the
// screen's is a reading of the screen, so when the agent's hooks will report
// the reply (hookExpected) it is used only once they have had time to.
func Collect(p core.Paths, s *Send, hookExpected bool, now time.Time) (Reply, bool) {
	got := Replies(p, s.ID)
	var tr Reply
	trOK := false
	transcript := func() (Reply, bool) {
		if !trOK && s.TranscriptPath != "" {
			tr, trOK = TranscriptReply(s.To.Harness, s.TranscriptPath, s.TranscriptSize, s.Probe)
		}
		return tr, trOK
	}
	if h, ok := got[SourceHook]; ok && h.Final && !s.ArmOnPrompt && s.TranscriptPath != "" {
		// Nothing tied the hook's turn to the message (Codex's hooks don't
		// say which prompt a turn answers), and a turn already running when
		// it was queued ends first. The transcript's turn starts with the
		// message: it wins, once it has caught up.
		if t, ok := transcript(); ok && t.Final {
			return t, true
		}
		if now.Sub(h.At) < transcriptLag {
			return h, false
		}
	}
	if h, ok := got[SourceHook]; ok && h.Final {
		if h.Text == "" && h.Error == "" {
			// The hook said the turn ended, not what it said.
			if t, ok := transcript(); ok && t.Text != "" {
				t.Final = true
				return t, true
			}
			if sc, ok := got[SourceScreen]; ok && sc.Text != "" {
				sc.Final = true
				return sc, true
			}
		}
		return h, true
	}
	if t, ok := transcript(); ok && t.Final {
		return t, true
	}
	if sc, ok := got[SourceScreen]; ok && sc.Final {
		if !hookExpected || now.Sub(sc.At) >= ScreenGrace {
			return sc, true
		}
	}
	// Not ended yet: the latest known.
	for _, r := range []Reply{got[SourceHook], tr, got[SourceScreen]} {
		if r.Source != "" && (r.Text != "" || r.Waiting != "") {
			r.Final = false
			return r, false
		}
	}
	return Reply{}, false
}

// ScreenGrace is how long a reply read off the screen waits for the agent's
// own hook to report the reply, when its hooks do.
const ScreenGrace = 20 * time.Second
