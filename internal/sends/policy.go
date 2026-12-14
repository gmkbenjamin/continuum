package sends

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/scope"
	"github.com/continuum-dev/continuum/internal/store"
)

// Policy says which sessions accept messages from other agents. A person can
// always send; an agent only to a session the policy allows. Off by default.
type Policy struct {
	// All: every session accepts messages from agents.
	All bool `json:"all,omitempty"`
	// Allow: only these sessions, folders or wrappers do.
	Allow []scope.Entry `json:"allow,omitempty"`
}

// PolicyPath is ~/.continuum/agent-messages.json.
func PolicyPath(p core.Paths) string { return filepath.Join(p.Home, "agent-messages.json") }

// LoadPolicy reads the policy; a missing file means off.
func LoadPolicy(p core.Paths) (Policy, error) {
	var pol Policy
	data, err := os.ReadFile(PolicyPath(p))
	if err != nil {
		if os.IsNotExist(err) {
			return pol, nil
		}
		return pol, err
	}
	if err := json.Unmarshal(data, &pol); err != nil {
		return Policy{}, fmt.Errorf("%s is not valid JSON: %w", PolicyPath(p), err)
	}
	return pol, nil
}

// UpdatePolicy changes the policy under a lock.
func UpdatePolicy(p core.Paths, fn func(*Policy) error) (Policy, error) {
	var out Policy
	err := store.WithLock(PolicyPath(p)+".lock", 5*time.Second, func() error {
		pol, err := LoadPolicy(p)
		if err != nil {
			return err
		}
		if err := fn(&pol); err != nil {
			return err
		}
		out = pol
		if !pol.All && len(pol.Allow) == 0 {
			if err := os.Remove(PolicyPath(p)); err != nil && !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		return writeJSON(PolicyPath(p), pol)
	})
	return out, err
}

// On reports whether any session accepts messages from agents.
func (pol Policy) On() bool { return pol.All || len(pol.Allow) > 0 }

// Allows reports whether the session j accepts messages from agents.
func (pol Policy) Allows(j *core.Job) bool {
	if pol.All {
		return true
	}
	for _, e := range pol.Allow {
		if e.Matches(j) {
			return true
		}
	}
	return false
}

// Limits on messages between agents, so two of them can't keep each other
// busy: a person can always send.
const (
	// PairLimit messages between the same two sessions (either way) in
	// PairWindow.
	PairLimit  = 10
	PairWindow = 30 * time.Minute
	// ReceiverLimit messages from agents to one session in ReceiverWindow.
	ReceiverLimit  = 30
	ReceiverWindow = time.Hour
)

// LimitReached says why an agent may not send from to to now, or "".
func LimitReached(list []*Send, from, to Party, now time.Time) string {
	pair, recv := 0, 0
	for _, s := range list {
		if s.From == nil || s.State == StateFailed {
			continue
		}
		age := now.Sub(s.SentAt)
		fk, tk := s.From.Key(), s.To.Key()
		if age <= PairWindow && (fk == from.Key() && tk == to.Key() || fk == to.Key() && tk == from.Key()) {
			pair++
		}
		if age <= ReceiverWindow && tk == to.Key() {
			recv++
		}
	}
	switch {
	case pair >= PairLimit:
		return fmt.Sprintf("these two sessions have sent each other %d messages in the last %d minutes. To stop agents keeping each other busy, Continuum holds agent messages between them for now; a person can still use `continuum send`", pair, int(PairWindow.Minutes()))
	case recv >= ReceiverLimit:
		return fmt.Sprintf("that session has had %d messages from agents in the last hour. To stop agents keeping it busy, Continuum holds agent messages to it for now; a person can still use `continuum send`", recv)
	}
	return ""
}
