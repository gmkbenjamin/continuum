package sends

import (
	"regexp"
	"strings"

	"github.com/continuum-dev/continuum/internal/ansi"
)

// turnFooter is the line agents show under a finished turn: "✻ Baked for
// 1s · done 6:41 PM" (Claude Code), "Worked for 12s • 18:46" or "─ Worked
// for 12s ───" (Codex).
var turnFooter = regexp.MustCompile(`^\s*(?:[✻✽✶✳✢*·]\s+\S+ed for \d|─*\s*Worked for \d)`)

// turnEnd is turnFooter as only an agent draws it (its own glyph, a
// duration): the reply ends there, whatever the screen shows below it (a
// hint such as "ctrl+y to paste deleted text", far below an input box
// that may not be found).
var turnEnd = regexp.MustCompile(`^\s*(?:[✻✽✶✳✢]\s+\S+ed for \d+(?:\.\d+)?[hms]\b|─*\s*Worked for \d+[hms]\b)`)

// nextPrompt: row is the echo of a prompt sent after the message, as Claude
// Code ("❯ text") and Codex ("› text") show one. Not ">", which also starts
// a quotation in a reply.
func nextPrompt(row string) bool {
	t := strings.TrimLeft(row, " ")
	if len(row)-len(t) > 2 {
		return false
	}
	for _, m := range []string{"❯ ", "› "} {
		if rest, ok := strings.CutPrefix(t, m); ok && strings.TrimSpace(rest) != "" {
			return true
		}
	}
	return false
}

// echoMarks are what agents show before a prompt the user sent.
const echoMarks = "❯›>»│┃▏▎▌"

// replyBullets are what agents put before their answer ("⏺ Done.").
var replyBullets = []string{"⏺", "●", "•", "✦", "◆", "▸", "⎿"}

// ScreenReply cuts the reply to a message out of an agent's screen (its rows,
// as the wrapper's screen model or a multiplexer's capture gives them): the
// rows after the message's echo, above the agent's input box. head and tail
// are the message's start and end (MakeProbe, MakeTail). partial: the echo
// had scrolled away, so the start of the reply may be missing. ok is false
// when nothing on the screen reads as a reply.
func ScreenReply(screen, head, tail string) (text string, partial, ok bool) {
	lines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r\u00a0")
	}
	end := len(lines)
	if row := ansi.PromptRow(lines); row >= 0 {
		end = row
		// The input box's top border or rule, and blank rows above it.
		for end > 0 && (ansi.IsRuleLine(lines[end-1]) || strings.TrimSpace(lines[end-1]) == "") {
			end--
		}
	}
	headKey := compact(head)
	if r := []rune(headKey); len(r) > 24 {
		headKey = string(r[:24])
	}
	start := -1
	if headKey != "" {
		// The echo is the row that starts with the message (after the
		// agent's prompt marker); a reply may quote the message too.
		for y := end - 1; y >= 0 && start < 0; y-- {
			if strings.HasPrefix(strings.TrimLeft(compact(lines[y]), echoMarks), headKey) {
				start = y
			}
		}
		for y := end - 1; y >= 0 && start < 0; y-- {
			if strings.Contains(compact(lines[y]), headKey) {
				start = y
			}
		}
	}
	if start < 0 {
		partial = true
		start = 0
	} else {
		// The echo ends on the row that completes the message's end: the
		// message may wrap onto many rows.
		tailKey := compact(tail)
		if r := []rune(tailKey); len(r) > 24 {
			tailKey = string(r[len(r)-24:])
		}
		echoEnd := start
		if tailKey != "" {
			acc := ""
			for y := start; y < end && y < start+200; y++ {
				acc += compact(lines[y])
				if strings.Contains(acc, tailKey) {
					echoEnd = y
					break
				}
			}
		}
		start = echoEnd + 1
	}
	// The turn's footer, or a prompt sent after the message (someone typed
	// in the session) and its answer, are not part of the reply.
	if !partial {
		for y := start; y < end; y++ {
			if nextPrompt(lines[y]) || turnEnd.MatchString(lines[y]) {
				end = y
				break
			}
		}
	}
	body := lines[start:max(start, end)]
	// Blank rows and borders around it.
	for len(body) > 0 && (strings.TrimSpace(body[0]) == "" || ansi.IsRuleLine(body[0])) {
		body = body[1:]
	}
	// ... and below it, the agent's note of how long the turn took.
	for len(body) > 0 {
		l := body[len(body)-1]
		if strings.TrimSpace(l) != "" && !ansi.IsRuleLine(l) && !turnFooter.MatchString(l) {
			break
		}
		body = body[:len(body)-1]
	}
	if len(body) == 0 {
		return "", partial, false
	}
	out := make([]string, len(body))
	copy(out, body)
	// The agent's marker before its answer.
	first := strings.TrimLeft(out[0], " ")
	for _, b := range replyBullets {
		if rest, found := strings.CutPrefix(first, b); found {
			pad := len(out[0]) - len(first)
			out[0] = strings.Repeat(" ", pad) + strings.Repeat(" ", len([]rune(b))) + rest
			break
		}
	}
	return strings.TrimSpace(dedent(out)), partial, true
}

// compact is s without white space: wrapped rows join up again.
func compact(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\u00a0' {
			return -1
		}
		return r
	}, s)
}

// dedent removes the indentation every non-blank line shares.
func dedent(lines []string) string {
	common := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		n := len(l) - len(strings.TrimLeft(l, " "))
		if common < 0 || n < common {
			common = n
		}
	}
	if common <= 0 {
		return strings.Join(lines, "\n")
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		if len(l) >= common && strings.TrimSpace(l[:common]) == "" {
			out[i] = l[common:]
		} else {
			out[i] = strings.TrimLeft(l, " ")
		}
	}
	return strings.Join(out, "\n")
}
