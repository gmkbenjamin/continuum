package sources

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/resettime"
	"github.com/continuum-dev/continuum/internal/rules"
)

// antigravityRetryAttemptRe matches intermediate in-flight SDK retry logs
// written to transcript.jsonl while Antigravity CLI is still retrying a turn
// internally (e.g. "API error (attempt 1): Error 429, ... Please retry in 10s").
var antigravityRetryAttemptRe = regexp.MustCompile(`(?im)^\s*api\s+error\s+\(attempt\s+\d+\):`)

// antigravityLine is the subset of an Antigravity CLI transcript.jsonl entry
// Continuum reads. Unknown fields are ignored.
type antigravityLine struct {
	StepIndex    int             `json:"step_index"`
	Source       string          `json:"source"`
	Type         string          `json:"type"`
	Status       string          `json:"status"`
	CreatedAt    string          `json:"created_at"`
	Model        string          `json:"model"`
	Content      json.RawMessage `json:"content"`
	Error        json.RawMessage `json:"error"`
	ErrorMessage string          `json:"error_message"`
	UserMessage  string          `json:"user_message"`
	Message      string          `json:"message"`
}

// AntigravityState carries per-transcript context between scans.
type AntigravityState struct {
	RequestAt time.Time `json:"request_at,omitzero"`
	Model     string    `json:"model,omitempty"`
	// Subagent: true when this transcript belongs to an Antigravity subagent
	// spawned by another conversation rather than an interactive user session.
	Subagent bool `json:"subagent,omitempty"`
	// CheckedHeader: true once step 0 of the transcript has been inspected.
	CheckedHeader bool `json:"checked_header,omitempty"`
}

// Keep reports whether there is anything to carry to the next scan.
func (st *AntigravityState) Keep() bool {
	return !st.RequestAt.IsZero() || st.Model != "" || st.Subagent || st.CheckedHeader
}

// isAntigravitySubagentStep reports whether step 0 is an inter-agent dispatch
// system message rather than a user prompt.
func isAntigravitySubagentStep(al antigravityLine, content string) bool {
	if al.StepIndex != 0 {
		return false
	}
	if !strings.EqualFold(al.Type, "SYSTEM_MESSAGE") || !strings.EqualFold(al.Source, "SYSTEM") {
		return false
	}
	return strings.Contains(content, "[Message]") && strings.Contains(content, "sender=")
}

type subagentCacheEntry struct {
	size     int64
	modNano  int64
	subagent bool
}

var (
	subagentCacheMu sync.Mutex
	subagentCache   = map[string]subagentCacheEntry{}
)

// IsAntigravitySubagent inspects the first line of an Antigravity CLI
// transcript file and reports whether it is a subagent conversation.
func IsAntigravitySubagent(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	size, modNano := st.Size(), st.ModTime().UnixNano()
	subagentCacheMu.Lock()
	if ent, ok := subagentCache[path]; ok && ent.size == size && ent.modNano == modNano {
		subagentCacheMu.Unlock()
		return ent.subagent
	}
	subagentCacheMu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4*1024), 4*1024*1024)
	sub := false
	if sc.Scan() {
		var al antigravityLine
		if json.Unmarshal(sc.Bytes(), &al) == nil {
			sub = isAntigravitySubagentStep(al, ContentText(al.Content))
		}
	}
	subagentCacheMu.Lock()
	if len(subagentCache) >= 4096 {
		clear(subagentCache)
	}
	subagentCache[path] = subagentCacheEntry{size: size, modNano: modNano, subagent: sub}
	subagentCacheMu.Unlock()
	return sub
}

// antigravitySessionID extracts the conversation id from
// .../brain/<conversation-id>/.system_generated/logs/transcript.jsonl.
func antigravitySessionID(path string) string {
	dir := filepath.Dir(filepath.Clean(path))
	if filepath.Base(dir) == "logs" {
		parent := filepath.Dir(dir)
		if filepath.Base(parent) == ".system_generated" {
			if id := filepath.Base(filepath.Dir(parent)); id != "" && id != "." && id != string(filepath.Separator) {
				return id
			}
		}
	}
	return strings.TrimSuffix(filepath.Base(path), ".jsonl")
}

// ParseAntigravity turns Antigravity transcript lines into events on their own.
func ParseAntigravity(r *rules.Rules, path string, lines []Line, local *time.Location) []core.Event {
	return ParseAntigravityState(r, path, lines, &AntigravityState{}, local)
}

// ParseAntigravityState turns new Antigravity transcript lines into events; st
// carries request timing and the active model between scans.
func ParseAntigravityState(r *rules.Rules, path string, lines []Line, st *AntigravityState, local *time.Location) []core.Event {
	if st == nil {
		st = &AntigravityState{}
	}
	if st.Subagent {
		return nil
	}
	if !st.CheckedHeader {
		// Inspect step 0 either from the incoming lines or the start of path
		// (when tailing mid-file).
		if len(lines) > 0 {
			var first antigravityLine
			if json.Unmarshal(lines[0].Data, &first) == nil && first.StepIndex == 0 {
				st.CheckedHeader = true
				if isAntigravitySubagentStep(first, ContentText(first.Content)) {
					st.Subagent = true
					return nil
				}
			}
		}
		if !st.CheckedHeader && path != "" {
			if _, err := os.Stat(path); err == nil {
				st.CheckedHeader = true
				if IsAntigravitySubagent(path) {
					st.Subagent = true
					return nil
				}
			}
		}
	}
	h := r.Harness("antigravity")
	sid := antigravitySessionID(path)
	var events []core.Event
	var lastActivity, answered *core.Event
	flushAnswered := func() {
		if answered != nil {
			events = append(events, *answered)
			answered = nil
		}
	}

	for _, ln := range lines {
		var al antigravityLine
		if json.Unmarshal(ln.Data, &al) != nil {
			continue
		}
		at := parseTime(al.CreatedAt)
		if at.IsZero() {
			continue
		}
		if al.Model != "" {
			st.Model = al.Model
		}
		base := core.Event{
			Harness: "antigravity", SessionID: sid, TranscriptPath: path,
			At: at, Source: "transcript", TranscriptSize: ln.EndPos,
		}
		content := ContentText(al.Content)
		errCode, errDetail := antigravityErrorParts(al.Error)
		isErr := strings.EqualFold(al.Type, "ERROR_MESSAGE") ||
			strings.EqualFold(al.Type, "ERROR") ||
			(strings.EqualFold(al.Type, "PLANNER_RESPONSE") && (strings.EqualFold(al.Status, "ERROR") ||
				strings.EqualFold(al.Status, "FAILED") ||
				errCode != "" || errDetail != "" || al.ErrorMessage != ""))

		switch {
		case isErr:
			errMeta := joinUniqueNonEmpty(errCode, errDetail, al.ErrorMessage, al.UserMessage, al.Message)
			text := errMeta
			if text == "" {
				text = content
			}
			if text == "" {
				continue
			}
			if strings.EqualFold(al.Type, "ERROR_MESSAGE") && antigravityRetryAttemptRe.MatchString(text) {
				// Intermediate SDK retry within an active turn; not a stalled turn.
				continue
			}
			ev := base
			ev.Message = text
			ev.Model = st.Model
			switch {
			case h.NeverResume(text):
				ev.Kind = core.KindNeverResume
			default:
				if m := h.Classify(text, 8); m != nil {
					ev.Kind = m.Kind
				} else if errCode != "" {
					if k, ok := h.StopFailureKinds[strings.ToLower(errCode)]; ok {
						ev.Kind = k
					}
				}
			}
			if ev.Kind == "" {
				continue
			}
			if ev.Kind == core.KindUsageLimit {
				if t, ok := resettime.Parse(text, at, local); ok {
					ev.ResetAt = t
				}
			}
			st.RequestAt = time.Time{}
			flushAnswered()
			events = append(events, ev)
			lastActivity = nil

		case strings.EqualFold(al.Type, "USER_INPUT"):
			if lastActivity != nil && !lastActivity.TurnStart {
				flushAnswered()
				events = append(events, *lastActivity)
			}
			st.RequestAt = at
			ev := base
			ev.Kind = core.KindActivity
			ev.TurnStart = true
			lastActivity = &ev

		case strings.EqualFold(al.Type, "PLANNER_RESPONSE") && strings.EqualFold(al.Status, "DONE"):
			model := al.Model
			if model == "" {
				model = st.Model
			}
			if content != "" && h.Classify(content, strings.Count(content, "\n")+1) != nil {
				flushAnswered()
				ev := base
				ev.Kind = core.KindReply
				ev.Message = content
				ev.Model = model
				events = append(events, ev)
			} else if !st.RequestAt.IsZero() {
				ev := base
				ev.Kind = core.KindActivity
				ev.RequestAt = st.RequestAt
				ev.Model = model
				answered = &ev
			} else {
				ev := base
				ev.Kind = core.KindActivity
				ev.Model = model
				lastActivity = &ev
			}
			st.RequestAt = time.Time{}
		}
	}

	if answered != nil {
		if lastActivity != nil && !lastActivity.At.After(answered.At) {
			lastActivity = answered
		} else {
			events = append(events, *answered)
		}
	}
	if lastActivity != nil {
		events = append(events, *lastActivity)
	}
	return events
}

func antigravityErrorParts(raw json.RawMessage) (code, msg string) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s), ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		return extractErrorMap(m)
	}
	return "", ""
}

func extractErrorMap(m map[string]any) (code, msg string) {
	// Unwrap Google REST nested {"error": {"code": 429, "message": "...", "status": "..."}}.
	if inner, ok := m["error"].(map[string]any); ok {
		code, msg = extractErrorMap(inner)
	}
	if code == "" {
		for _, k := range []string{"status", "code", "type", "error"} {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				code = strings.TrimSpace(v)
				break
			}
		}
	}
	var parts []string
	if msg != "" {
		parts = append(parts, msg)
	}
	for _, k := range []string{"userErrorMessage", "message", "details"} {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			parts = append(parts, strings.TrimSpace(v))
		}
	}
	return code, joinUniqueNonEmpty(parts...)
}

func joinUniqueNonEmpty(parts ...string) string {
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return strings.Join(out, "\n")
}
