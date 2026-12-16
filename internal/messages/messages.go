// Package messages decides what Continuum types to continue a session. The
// most specific message wins:
//
//  1. a message for that session (by id, or one started with
//     CONTINUUM_MESSAGE / `continuum run --message`)
//  2. a message for the folder the session runs in (the deepest folder wins)
//  3. a message for the agent (claude, codex, ...)
//  4. the agent's prompt in config.json's resume_prompts (older settings)
//  5. your default message
//  6. with `continuum message random on`, a phrase picked at random (from
//     the ones you added, else the built-in ones)
//  7. the built-in message: "continue"
//
// Each level can have a separate message for API outages (temporary errors),
// used instead of the usage-limit one when the stall was an outage.
//
// Messages are stored in ~/.continuum/messages.json.
package messages

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/rules"
	"github.com/continuum-dev/continuum/internal/scope"
	"github.com/continuum-dev/continuum/internal/store"
)

// BuiltIn is typed when no message of yours applies and random phrases are
// off: what a person would type (the rules' resume_prompt, which a rules.json
// can change per agent, says the same for usage limits).
const BuiltIn = "continue"

// BuiltInOutage is typed after a temporary API error.
const BuiltInOutage = BuiltIn

// Phrases are typed at random with `continuum message random on`, where no
// message of yours applies: the kinds of things a person types, so that a
// resume doesn't read like a tool's.
var Phrases = []string{
	"continue",
	"carry on",
	"keep going",
	"go on",
	"please continue",
	"ok, continue",
	"continue where you left off",
	"pick up where you left off",
	"carry on with what you were doing",
	"let's keep going",
	"you can continue now",
	"go ahead and continue",
}

// MaxLen bounds a message (it is typed into the agent's input box).
const MaxLen = 4000

// Pair is a usage-limit message and an optional outage message.
type Pair struct {
	Text   string `json:"text,omitempty"`
	Outage string `json:"outage,omitempty"`
}

// Rule is a message for a session, a wrapper or a folder.
type Rule struct {
	scope.Entry
	Pair
}

type Messages struct {
	Default Pair            `json:"default,omitempty"`
	Agents  map[string]Pair `json:"agents,omitempty"`
	Rules   []Rule          `json:"sessions,omitempty"`
	// Random: where no message of yours applies, type a phrase picked at
	// random (from RandomPhrases, else the built-in Phrases) instead of the
	// built-in "continue". Applies to usage limits and API errors alike.
	Random        bool     `json:"random,omitempty"`
	RandomPhrases []string `json:"random_phrases,omitempty"`
}

// Pool is what random phrases are picked from: yours, else the built-in ones.
func (m *Messages) Pool() []string {
	var out []string
	for _, p := range m.RandomPhrases {
		if t, err := Clean(p); err == nil {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return Phrases
	}
	return out
}

var (
	pickMu   sync.Mutex
	lastPick string
	// randIntN is replaced in tests.
	randIntN = rand.IntN
)

// randomPhrase picks from the pool, not the same phrase twice in a row.
func (m *Messages) randomPhrase() string {
	pool := m.Pool()
	if len(pool) == 1 {
		return pool[0]
	}
	pickMu.Lock()
	defer pickMu.Unlock()
	i := randIntN(len(pool))
	if pool[i] == lastPick {
		i = (i + 1 + randIntN(len(pool)-1)) % len(pool)
	}
	lastPick = pool[i]
	return lastPick
}

func Path(p core.Paths) string { return filepath.Join(p.Home, "messages.json") }

func Load(p core.Paths) (*Messages, error) {
	m := &Messages{Agents: map[string]Pair{}}
	data, err := os.ReadFile(Path(p))
	if err != nil {
		if os.IsNotExist(err) {
			return m, nil
		}
		return m, err
	}
	if err := json.Unmarshal(data, m); err != nil {
		return &Messages{Agents: map[string]Pair{}}, err
	}
	if m.Agents == nil {
		m.Agents = map[string]Pair{}
	}
	return m, nil
}

func (m *Messages) Save(p core.Paths) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return core.WriteFileAtomic(Path(p), append(data, '\n'), 0o600)
}

// Update atomically loads, updates, and saves messages.json under an
// exclusive file lock. If fn reports changed == false, Save is skipped.
func Update(p core.Paths, fn func(*Messages) (bool, error)) error {
	return store.WithLock(Path(p)+".lock", 5*time.Second, func() error {
		m, err := Load(p)
		if err != nil {
			return err
		}
		changed, err := fn(m)
		if err != nil || !changed {
			return err
		}
		return m.Save(p)
	})
}

// ResetAll replaces messages.json with an empty configuration under the file
// lock, recovering even when the existing file is unreadable.
func ResetAll(p core.Paths) error {
	return store.WithLock(Path(p)+".lock", 5*time.Second, func() error {
		m := &Messages{Agents: map[string]Pair{}}
		return m.Save(p)
	})
}

// Clean makes a message safe to type: one line (a line break would send it
// early), no tabs, trimmed, bounded.
func Clean(s string) (string, error) {
	// Control characters would be typed as keys (Ctrl+U clears the line,
	// Escape or Ctrl+C interrupts, an escape sequence is Shift+Tab or an
	// arrow), and bidi controls hide what the text says: none is ever
	// meant as part of a message.
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		case unicode.IsControl(r), r == utf8.RuneError,
			r >= '\u200e' && r <= '\u200f', r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069':
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "", errors.New("the message is empty")
	}
	if utf8.RuneCountInString(s) > MaxLen {
		return "", fmt.Errorf("the message is too long (%d characters at most)", MaxLen)
	}
	return s, nil
}

// Choice is the message picked for a session, and where it came from.
type Choice struct {
	Text   string
	Source string // "session", "folder ~/x", "agent claude", "default", "built-in"
}

// Resolve picks the message for job j. outage selects the outage message.
// cfg.ResumePrompts (older config) still applies at the agent level.
func (m *Messages) Resolve(j *core.Job, outage bool, cfg core.Config, r *rules.Rules) Choice {
	pick := func(p Pair) string {
		if outage {
			return p.Outage
		}
		return p.Text
	}
	c := Choice{}
	// 1-2: session, wrapper and folder rules; the most specific wins.
	best, bestScore := "", 0
	for _, rule := range m.Rules {
		text := pick(rule.Pair)
		if text == "" || !rule.Matches(j) {
			continue
		}
		score := 1000 // a session or wrapper
		src := "session"
		if rule.Dir != "" {
			score = len(filepath.Clean(rule.Dir)) // deeper folder, higher score
			src = "folder " + rule.Dir
		}
		if score > bestScore {
			best, bestScore, c.Source = text, score, src
		}
	}
	if best != "" {
		c.Text = best
	} else if p, ok := m.Agents[j.Harness]; ok && pick(p) != "" {
		c.Text, c.Source = pick(p), "agent "+j.Harness
	} else if key := j.Harness + map[bool]string{true: "_transient", false: ""}[outage]; cfg.ResumePrompts[key] != "" {
		c.Text, c.Source = cfg.ResumePrompts[key], "agent "+j.Harness+" (config.json)"
	} else if t := pick(m.Default); t != "" {
		c.Text, c.Source = t, "default"
	} else if m.Random {
		c.Text, c.Source = m.randomPhrase(), "random"
		if len(m.RandomPhrases) > 0 {
			c.Source = "random (yours)"
		}
	} else if outage {
		c.Text, c.Source = BuiltInOutage, "built-in"
	} else {
		c.Text, c.Source = r.Harness(j.Harness).Prompt(r.Defaults), "built-in"
	}
	// Every message is typed as one line, wherever it came from (an older
	// config.json, a hand-edited messages.json, a folder name in {folder}).
	if t, err := Clean(fill(c.Text, j, r)); err == nil {
		c.Text = t
	} else if outage {
		c.Text, c.Source = BuiltInOutage, "built-in"
	} else {
		c.Text, c.Source = r.Harness(j.Harness).Prompt(r.Defaults), "built-in"
	}
	return c
}

// fill replaces {agent} and {folder}.
func fill(s string, j *core.Job, r *rules.Rules) string {
	name := j.Harness
	if h := r.Harness(j.Harness); h != nil && h.DisplayName != "" {
		name = h.DisplayName
	}
	folder := filepath.Base(j.Cwd)
	if j.Cwd == "" || folder == "." || folder == "/" {
		folder = "this project"
	}
	return strings.NewReplacer("{agent}", name, "{folder}", folder).Replace(s)
}

// Set adds or replaces the message for an entry (a session, folder or
// wrapper). An empty pair removes it.
func (m *Messages) Set(e scope.Entry, p Pair) {
	for i := range m.Rules {
		if scope.Same(m.Rules[i].Entry, e) {
			if p.Text == "" && p.Outage == "" {
				m.Rules = append(m.Rules[:i], m.Rules[i+1:]...)
			} else {
				m.Rules[i].Pair = merge(m.Rules[i].Pair, p)
			}
			return
		}
	}
	if p.Text != "" || p.Outage != "" {
		m.Rules = append(m.Rules, Rule{Entry: e, Pair: p})
	}
}

// Clear removes the message (or only the outage one) for an entry. A session
// id may be shortened to its first 4 or more characters.
func (m *Messages) Clear(e scope.Entry, outageOnly bool) bool {
	cleared := false
	var kept []Rule
	for _, r := range m.Rules {
		harnessOK := e.Harness == "" || r.Harness == "" || r.Harness == e.Harness
		if scope.Same(r.Entry, e) || (len(e.Session) >= 4 && r.Session != "" && strings.HasPrefix(r.Session, e.Session) && harnessOK) {
			cleared = true
			if outageOnly {
				r.Outage = ""
				if r.Text != "" {
					kept = append(kept, r)
				}
			}
			continue
		}
		kept = append(kept, r)
	}
	m.Rules = kept
	return cleared
}

func merge(old, p Pair) Pair {
	if p.Text != "" {
		old.Text = p.Text
	}
	if p.Outage != "" {
		old.Outage = p.Outage
	}
	return old
}

// PruneWrappers drops messages for `continuum run` sessions that ended.
func (m *Messages) PruneWrappers(alive func(id string) bool) bool {
	var keep []Rule
	changed := false
	for _, r := range m.Rules {
		if r.Wrapper != "" && !alive(r.Wrapper) {
			changed = true
			continue
		}
		keep = append(keep, r)
	}
	m.Rules = keep
	return changed
}
