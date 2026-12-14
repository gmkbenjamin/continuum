package main

// `continuum history`: what Continuum did, in plain words, for people.
// history.jsonl stays the exact record (for scripts, and `--json` prints it);
// daemon.log explains decisions, for troubleshooting.

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/rules"
	"github.com/continuum-dev/continuum/internal/store"
)

// histEntry is one line of history.jsonl.
type histEntry struct {
	Time                               time.Time
	Action, Key, Harness, Session, Cwd string
	Kind, Source, Reason, Error, Via   string
	Due, ResetAt, WasDue, Next         time.Time
	ResetKnown, HasMessage             bool
	Attempt                            int
	From                               string
	// Sender: the agent session that sent a message (`continuum send`);
	// empty when a person did.
	Sender string
	raw    string
}

func parseHistLine(line string) (histEntry, bool) {
	var m map[string]any
	if json.Unmarshal([]byte(line), &m) != nil {
		return histEntry{}, false
	}
	str := func(k string) string { s, _ := m[k].(string); return s }
	at := func(k string) time.Time { t, _ := time.Parse(time.RFC3339, str(k)); return t }
	e := histEntry{
		Time: at("time"), Action: str("action"), Key: str("key"), Harness: str("harness"),
		Session: str("session"), Cwd: str("cwd"), Kind: str("kind"), Source: str("source"),
		Reason: str("reason"), Error: str("error"), Via: str("via"), From: str("from"), Sender: str("sender"),
		Due: at("due"), ResetAt: at("reset_at"), WasDue: at("was_due"), Next: at("next"),
		HasMessage: str("message") != "", raw: line,
	}
	if e.Time.IsZero() || e.Action == "" {
		return histEntry{}, false
	}
	// Older entries have no reset_known: a reset time means it was known.
	if known, ok := m["reset_known"].(bool); ok {
		e.ResetKnown = known
	} else {
		e.ResetKnown = !e.ResetAt.IsZero()
	}
	if n, ok := m["attempt"].(float64); ok {
		e.Attempt = int(n)
	}
	return e, true
}

// loadHistory reads the previous history file, then the current one.
func loadHistory(p core.Paths) []histEntry {
	var out []histEntry
	for _, path := range []string{p.History + ".1", p.History} {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
		for sc.Scan() {
			if e, ok := parseHistLine(sc.Text()); ok {
				out = append(out, e)
			}
		}
		f.Close()
	}
	return out
}

// fillFolders names the folder for entries written before history recorded
// it, from the resumes and sessions Continuum still knows.
func fillFolders(p core.Paths, list []histEntry) {
	jobs, _ := store.LoadJobs(p.Jobs)
	sessions := map[string]*store.Session{}
	_ = store.LoadJSON(p.Sessions, &sessions)
	for i := range list {
		e := &list[i]
		if e.Cwd != "" {
			continue
		}
		if j := jobs[e.Key]; j != nil && j.Cwd != "" {
			e.Cwd = j.Cwd
		} else if s := sessions[store.SessionKey(e.Harness, e.Session)]; s != nil && e.Session != "" {
			e.Cwd = s.Cwd
		}
	}
}

// matches reports whether the entry belongs to the session, wrapper or
// folder the user named.
func (e histEntry) matches(sel string) bool {
	if sel == "" {
		return true
	}
	if e.Key == sel || e.Session == sel {
		return true
	}
	// Ids are hexadecimal: any case finds them.
	id, session := strings.ToLower(sel), strings.ToLower(e.Session)
	if len(id) >= 4 && session != "" && strings.HasPrefix(session, id) {
		return true
	}
	if agent, rest, ok := strings.Cut(id, ":"); ok && e.Harness == agent && len(rest) >= 4 && session != "" && strings.HasPrefix(session, rest) {
		return true
	}
	// A terminal with no conversation id, as its key (agent@wrapper:ID), its
	// location (wrapper:ID) or the start of the ID.
	if _, loc, ok := strings.Cut(e.Key, "@"); ok && e.Session == "" {
		named := sel
		if agent, after, ok := strings.Cut(sel, "@"); ok && !strings.Contains(agent, ":") {
			if agent != e.Harness {
				return false
			}
			named = after
		}
		_, target, _ := strings.Cut(loc, ":")
		if _, after, ok := strings.Cut(named, ":"); ok && strings.HasPrefix(loc, named) {
			named = after
		}
		if loc == named || (len(named) >= 4 && strings.HasPrefix(target, named)) {
			return true
		}
	}
	if e.Cwd != "" {
		if isDirArg(sel) {
			abs, err := filepath.Abs(expandTilde(sel))
			return err == nil && sameFolder(e.Cwd, abs)
		}
		return strings.EqualFold(filepath.Base(e.Cwd), sel)
	}
	return false
}

// sameFolder compares two paths, also through symlinks (/tmp and
// /private/tmp on macOS).
func sameFolder(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

func expandTilde(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[1:])
		}
	}
	return path
}

// A stop reported again this long after the last report is news again.
const histRepeatWindow = 6 * time.Hour

// collapseHistory drops repeats: an agent reports the same limit again every
// time its screen redraws or another of its sources sees it, and each report
// plans the same resume or stops for the same reason.
func collapseHistory(list []histEntry) []histEntry {
	last := map[string]int{}       // key -> index in out of its latest entry
	seen := map[string]time.Time{} // key -> when that entry was last repeated
	out := make([]histEntry, 0, len(list))
	for _, e := range list {
		if i, ok := last[e.Key]; ok && e.Key != "" && out[i].Action == e.Action {
			prev, repeat := out[i], false
			switch e.Action {
			case "scheduled":
				gap := e.Due.Sub(prev.Due)
				repeat = prev.Kind == e.Kind && gap > -2*time.Minute && gap < 2*time.Minute
			case "needs_user", "waiting_open", "waiting_agent", "ignored", "skipped":
				repeat = prev.Reason == e.Reason && prev.Error == e.Error && e.Time.Sub(seen[e.Key]) < histRepeatWindow
			}
			if repeat {
				seen[e.Key] = e.Time
				continue
			}
		}
		last[e.Key], seen[e.Key] = len(out), e.Time
		out = append(out, e)
	}
	return out
}

var sinceUnits = regexp.MustCompile(`^(\d+)\s*([dw])$`)

// parseSince reads "2h", "3d", "1w", "today", "yesterday", or a date.
func parseSince(s string, now time.Time) (time.Time, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch s {
	case "today":
		return midnight, nil
	case "yesterday":
		return midnight.AddDate(0, 0, -1), nil
	}
	if m := sinceUnits.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		if m[2] == "w" {
			n *= 7
		}
		return now.AddDate(0, 0, -n), nil
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	for _, layout := range []string{"2006-01-02", "2006-01-02 15:04", "2006-01-02t15:04"} {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("--since %q: use a time span (90m, 12h, 3d, 1w), today, yesterday, or a date (2026-12-01)", s)
}

func cmdHistory(args []string) error {
	fs := newFlagSet("history")
	n := fs.Int("n", 30, "Show the latest `EVENTS` only. Without it: the latest 30, or with --since everything since then.")
	all := fs.Bool("all", false, "Show everything on record, not only the latest events.")
	since := fs.String("since", "", "Only events since `WHEN`: a time span (90m, 12h, 3d, 1w), today, yesterday, or a date (2026-12-01).")
	agent := fs.String("agent", "", "Only this `AGENT`'s sessions: claude, codex, ...")
	asJSON := fs.Bool("json", false, "Print the records as they are stored, one JSON object per line, repeats included (for scripts). The same options choose which.")
	// Options may follow the session: `continuum history api-server -n 100`.
	var named []string
	for rest := args; ; {
		if err := parseFlags(fs, rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		named, rest = append(named, fs.Arg(0)), fs.Args()[1:]
	}
	if len(named) > 1 {
		return fmt.Errorf("usage: continuum history [options] [SESSION|FOLDER|this]")
	}
	sel := ""
	if len(named) == 1 {
		sel = named[0]
	}
	// -n given: that many. Otherwise the latest 30, unless --all or --since
	// asked for a whole stretch.
	limit, nGiven := *n, false
	fs.Visit(func(f *flag.Flag) { nGiven = nGiven || f.Name == "n" })
	switch {
	case nGiven && *all:
		return fmt.Errorf("-n and --all ask for different things; use one")
	case nGiven && limit < 1:
		return fmt.Errorf("-n %d: give a number of events, or --all for everything", limit)
	case !nGiven && (*all || *since != ""):
		limit = 0
	}
	p := core.GetPaths()
	now := time.Now()
	var from time.Time
	if *since != "" {
		t, err := parseSince(*since, now)
		if err != nil {
			return err
		}
		from = t
	}
	list := loadHistory(p)
	fillFolders(p, list)
	var this *here
	if isThis(sel) {
		h, err := thisSession()
		if err != nil {
			return err
		}
		this = &h
	}
	var keep []histEntry
	for _, e := range list {
		switch {
		case !from.IsZero() && e.Time.Before(from):
		case *agent != "" && !strings.EqualFold(e.Harness, *agent):
		case this != nil:
			if (this.ID != "" && e.Session == this.ID && e.Harness == this.Harness) ||
				(this.Wrapper != "" && strings.HasSuffix(e.Key, "@wrapper:"+this.Wrapper)) {
				keep = append(keep, e)
			}
		case e.matches(sel):
			keep = append(keep, e)
		}
	}
	if *asJSON {
		if limit > 0 && len(keep) > limit {
			keep = keep[len(keep)-limit:]
		}
		for _, e := range keep {
			fmt.Println(e.raw)
		}
		return nil
	}
	r, _ := rules.Cached(p.Rules)
	return printHistory(os.Stdout, collapseHistory(keep), historyView{
		Now: now, Limit: limit, Rules: r, Filtered: sel != "" || *agent != "" || *since != "",
	})
}

type historyView struct {
	Now      time.Time
	Limit    int // 0: everything
	Filtered bool
	Rules    *rules.Rules
}

func printHistory(w io.Writer, list []histEntry, v historyView) error {
	if len(list) == 0 {
		if v.Filtered {
			fmt.Fprintln(w, "Nothing on record for that. `continuum history --all` shows everything.")
		} else {
			fmt.Fprintln(w, "Nothing yet. Each limit Continuum sees, and what it did about it, is listed here.")
		}
		return nil
	}
	total := len(list)
	if v.Limit > 0 && total > v.Limit {
		list = list[total-v.Limit:]
	}
	// Two sessions started in the same moment share their first 8
	// characters: those are shown with more of the id.
	full := map[string]string{}
	long := map[string]bool{}
	for _, e := range list {
		if short := shortID(e.Session); e.Session != "" {
			if id, ok := full[short]; ok && id != e.Session {
				long[short] = true
			}
			full[short] = e.Session
		}
	}
	who := make([]string, len(list))
	width := 0
	for i, e := range list {
		who[i] = histWho(e, v.Rules, long[shortID(e.Session)])
		if n := utf8.RuneCountInString(who[i]); n > width {
			width = n
		}
	}
	width = min(width, 46)
	day := ""
	for i, e := range list {
		t := e.Time.In(v.Now.Location())
		if d := t.Format("2006-01-02"); d != day {
			if day != "" {
				fmt.Fprintln(w)
			}
			day = d
			fmt.Fprintln(w, histDay(t, v.Now))
		}
		pad := max(width-utf8.RuneCountInString(who[i]), 0)
		fmt.Fprintf(w, "  %s  %s%s  %s\n", t.Format("15:04"), who[i], strings.Repeat(" ", pad), histText(e, v.Now.Location()))
	}
	if len(list) < total {
		fmt.Fprintf(w, "\nThe latest %d of %d events. `continuum history --all` shows them all, `--since 3d` the\nlast three days, and `continuum history NAME` one session or folder.\n", len(list), total)
	}
	return nil
}

func histDay(t, now time.Time) string {
	layout := "Monday 2 January"
	if t.Year() != now.Year() {
		layout += " 2006"
	}
	s := t.Format(layout)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, now.Location()); {
	case day.Equal(today):
		return "Today, " + s
	case day.Equal(today.AddDate(0, 0, -1)):
		return "Yesterday, " + s
	}
	return s
}

// histWho names the session: agent · folder · short id.
func histWho(e histEntry, r *rules.Rules, longID bool) string {
	name := e.Harness
	if r != nil {
		if h := r.Harness(e.Harness); h != nil && h.DisplayName != "" {
			name = h.DisplayName
		}
	}
	parts := []string{name}
	if dir := filepath.Base(e.Cwd); e.Cwd != "" && dir != "." && dir != string(filepath.Separator) {
		parts = append(parts, dir)
	}
	if id := []rune(e.Session); longID && len(id) > 13 {
		parts = append(parts, string(id[:13]))
	} else if e.Session != "" {
		parts = append(parts, shortID(e.Session))
	} else if _, loc, ok := strings.Cut(e.Key, "@"); ok {
		// No conversation id yet: the terminal it runs in.
		kind, target, _ := strings.Cut(loc, ":")
		parts = append(parts, strings.TrimSpace(kind+" "+shortID(target)))
	}
	return strings.Join(parts, " · ")
}

// histClock writes a time mentioned in an entry, relative to the entry's own.
func histClock(t, ref time.Time) string {
	t = t.In(ref.Location())
	gap := t.Sub(ref)
	switch {
	case t.Year() == ref.Year() && t.YearDay() == ref.YearDay():
		return t.Format("15:04")
	case gap > -6*24*time.Hour && gap < 6*24*time.Hour:
		return t.Format("Mon 15:04")
	}
	return t.Format("Mon 2 Jan 15:04")
}

// histText says what happened, in a sentence.
func histText(e histEntry, loc *time.Location) string {
	ref := e.Time.In(loc)
	why := histReason(firstNonEmpty(e.Reason, e.Error))
	because := func(prefix string) string {
		if why == "" {
			return prefix
		}
		return prefix + ": " + why
	}
	switch e.Action {
	case "scheduled":
		what := "stalled"
		switch e.Kind {
		case core.KindUsageLimit:
			what = "hit its usage limit"
		case core.KindTransient:
			what = "stopped on a temporary API error"
		}
		if e.Source == "chosen" {
			what = "chosen while it waits"
		}
		plan := "resume planned"
		switch {
		case e.Due.IsZero():
		case e.Kind == core.KindTransient:
			plan = "retry planned for " + histClock(e.Due, ref)
		case !e.ResetKnown:
			plan = "no reset time given, try planned for " + histClock(e.Due, ref)
		case !e.ResetAt.IsZero() && e.Due.Sub(e.ResetAt) > 2*time.Minute:
			plan = "resets " + histClock(e.ResetAt, ref) + ", resume planned for " + histClock(e.Due, ref)
		default:
			plan = "resume planned for " + histClock(e.Due, ref) + ", when it resets"
		}
		if e.Attempt > 1 {
			plan += fmt.Sprintf(" (attempt %d)", e.Attempt)
		}
		return "⏸ " + what + " · " + plan
	case "lifted":
		s := because("⏩ limit back early")
		if !e.Due.IsZero() {
			s += " · resume moved up to " + histClock(e.Due, ref)
			if !e.WasDue.IsZero() {
				s += " from " + histClock(e.WasDue, ref)
			}
		}
		return s
	case "delivered":
		switch e.Via {
		case "":
			return "▶ resumed"
		case "wrapper":
			return "▶ resumed · typed into its terminal"
		}
		return "▶ resumed · through " + e.Via
	case "skipped":
		return because("· not resumed")
	case "ignored":
		return because("· not resuming")
	case "needs_user":
		if why == "" && e.HasMessage {
			why = "billing, credits, a spend cap or sign-in; Continuum will not resume it"
		}
		return because("✋ needs you")
	case "retry":
		s := because("↻ could not resume")
		if !e.Next.IsZero() {
			s += " · next try planned for " + histClock(e.Next, ref)
		}
		return s
	case "banked_available":
		if why == "" {
			return "💡 weekly limit · a banked reset is available · use it and Continuum resumes right after"
		}
		return "💡 weekly limit · a banked reset is available (" + why + ") · use it and Continuum resumes right after"
	case "waiting_agent":
		if why == "" {
			why = "its agent is not open, and background resumes are off"
		}
		return "… held · " + why + " · it continues once you open it (or `continuum resume-now`)"
	case "waiting_open":
		if strings.Contains(why, "out-of-date copy") {
			return "… waiting · " + why + "; Continuum won't type into it"
		}
		return "… waiting · it is open somewhere Continuum can't type, and Continuum never starts a second copy"
	case "failed":
		return because("✕ gave up")
	case "resume_failed":
		return because("✕ the resumed turn failed")
	case "cancelled":
		return "· cancelled by you"
	case "resume-now":
		return "▶ resume requested now, without waiting for the reset"
	case "adopted":
		if e.From != "" {
			return "· now known as this conversation (was " + histReason(e.From) + ")"
		}
		return "· now known as this conversation"
	case "recover":
		return "↻ retrying a resume an older Continuum marked as done"
	case "sent", "send_failed":
		who := "you"
		if e.Sender != "" {
			who = e.Sender
		}
		if e.Action == "send_failed" {
			return because("✕ message from " + who + " not typed")
		}
		switch e.Via {
		case "":
			return "✉ message from " + who
		case "wrapper":
			return "✉ message from " + who + " · typed into its terminal"
		}
		return "✉ message from " + who + " · through " + e.Via
	}
	return because("· " + strings.ReplaceAll(e.Action, "_", " "))
}

func firstNonEmpty(list ...string) string {
	for _, s := range list {
		if s != "" {
			return s
		}
	}
	return ""
}

var histLongID = regexp.MustCompile(`\b([0-9a-fA-F]{8})(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\b`)

// histReason tidies a recorded reason for reading: one line, the home folder
// as ~, session ids at their usual 8 characters, and not endless.
func histReason(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		s = strings.ReplaceAll(s, home, "~")
	}
	s = histLongID.ReplaceAllString(s, "$1")
	if r := []rune(s); len(r) > 220 {
		s = string(r[:219]) + "…"
	}
	return s
}
