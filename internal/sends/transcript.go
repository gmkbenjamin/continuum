package sends

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"
)

// maxTranscriptRead bounds how much of a transcript is read after the send.
const maxTranscriptRead = 64 << 20

// TranscriptReply reads the reply to a message from the session's transcript
// (Claude Code and Codex write one), starting at offset, where the transcript
// ended just before the message was typed. ok is false when the transcript
// shows no turn for it yet, or the agent writes none Continuum reads.
func TranscriptReply(harness, path string, offset int64, probe string) (Reply, bool) {
	f, err := os.Open(path)
	if err != nil {
		return Reply{}, false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() < offset {
		offset = 0 // rewritten (compacted): read it again
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return Reply{}, false
	}
	sc := bufio.NewScanner(io.LimitReader(f, maxTranscriptRead))
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var r Reply
	var ok bool
	switch harness {
	case "claude":
		r, ok = claudeReply(sc, probe)
	case "codex":
		r, ok = codexReply(sc)
	default:
		return Reply{}, false
	}
	if ok {
		r.Source = SourceTranscript
	}
	return r, ok
}

type claudeEntry struct {
	Type              string `json:"type"`
	Subtype           string `json:"subtype"`
	Timestamp         string `json:"timestamp"`
	IsMeta            bool   `json:"isMeta"`
	IsSidechain       bool   `json:"isSidechain"`
	IsAPIErrorMessage bool   `json:"isApiErrorMessage"`
	Message           *struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// claudeText returns the text of a message's content (a string, or text
// blocks), and whether it carries tool results (part of a turn, not a
// prompt).
func claudeText(raw json.RawMessage) (text string, toolResult bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, false
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return "", false
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if t := strings.TrimSpace(b.Text); t != "" {
				parts = append(parts, t)
			}
		case "tool_result":
			toolResult = true
		}
	}
	return strings.Join(parts, "\n\n"), toolResult
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// claudeReply: the turn starts at the prompt showing the message; its reply
// is the last text the assistant wrote before Claude Code marks the turn's
// end (stop_hook_summary or turn_duration).
func claudeReply(sc *bufio.Scanner, probe string) (Reply, bool) {
	started := false
	var r Reply
	for sc.Scan() {
		var e claudeEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.IsSidechain {
			continue
		}
		at := parseTime(e.Timestamp)
		switch {
		case e.Type == "user" && !e.IsMeta && e.Message != nil:
			text, tool := claudeText(e.Message.Content)
			if tool || strings.TrimSpace(text) == "" {
				continue
			}
			if !started {
				if probe == "" || Mentions(text, probe) {
					started = true
				}
				continue
			}
			// Someone sent another prompt: the reply to this one is done.
			r.Final = true
			return r, true
		case !started:
		case e.Type == "assistant" && e.Message != nil:
			text, _ := claudeText(e.Message.Content)
			if text == "" {
				continue
			}
			if e.IsAPIErrorMessage {
				r.Error = text
			} else {
				r.Text, r.Error = text, ""
			}
			r.At = at
		case e.Type == "system" && (e.Subtype == "stop_hook_summary" || e.Subtype == "turn_duration"):
			r.Final = true
			if !at.IsZero() {
				r.At = at
			}
			return r, true
		}
	}
	return r, started && (r.Text != "" || r.Error != "")
}

type codexEntry struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type             string          `json:"type"`
		TurnID           string          `json:"turn_id"`
		Message          string          `json:"message"`
		LastAgentMessage *string         `json:"last_agent_message"`
		Error            json.RawMessage `json:"error"`
		Reason           string          `json:"reason"`
	} `json:"payload"`
}

func codexError(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &m) == nil {
		return m.Message
	}
	return ""
}

// codexReply: the first turn Codex starts after the message was typed (it
// was idle then) is its turn; task_complete carries the reply.
func codexReply(sc *bufio.Scanner) (Reply, bool) {
	turn := ""
	started := false
	var r Reply
	for sc.Scan() {
		var e codexEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Type != "event_msg" {
			continue
		}
		p := e.Payload
		at := parseTime(e.Timestamp)
		switch p.Type {
		case "task_started":
			if !started {
				started, turn = true, p.TurnID
			}
		case "agent_message":
			if started && strings.TrimSpace(p.Message) != "" {
				r.Text, r.At = strings.TrimSpace(p.Message), at
			}
		case "error", "stream_error":
			if started && p.Message != "" {
				r.Error = p.Message
			}
		case "turn_aborted":
			if started && (turn == "" || p.TurnID == "" || p.TurnID == turn) {
				r.Final, r.At = true, at
				if r.Error == "" {
					r.Error = "the turn was interrupted"
					if p.Reason != "" {
						r.Error += " (" + p.Reason + ")"
					}
				}
				return r, true
			}
		case "task_complete":
			if !started || turn != "" && p.TurnID != "" && p.TurnID != turn {
				continue
			}
			if p.LastAgentMessage != nil && strings.TrimSpace(*p.LastAgentMessage) != "" {
				r.Text = strings.TrimSpace(*p.LastAgentMessage)
				r.Error = ""
			}
			if msg := codexError(p.Error); msg != "" {
				r.Error = msg
			}
			r.Final, r.At = true, at
			return r, true
		}
	}
	return r, started && (r.Text != "" || r.Error != "")
}
