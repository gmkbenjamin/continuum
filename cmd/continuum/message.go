package main

// `continuum message`: view and change what Continuum types to continue a
// session: a default, per agent, per folder and per session.

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/messages"
	"github.com/continuum-dev/continuum/internal/rules"
	"github.com/continuum-dev/continuum/internal/scope"
)

func cmdMessage(args []string) error {
	sub := "show"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "show", "list", "ls":
		return showMessages()
	case "set":
		return setMessage(args)
	case "reset", "clear", "unset", "rm":
		return resetMessage(args)
	case "preview", "test":
		return previewMessage(args)
	case "random", "randomise", "randomize":
		return randomMessages(args)
	}
	return fmt.Errorf("unknown `continuum message %s` (show, set, reset, preview, random; see `continuum message -h`)", sub)
}

const randomUsage = `usage: continuum message random [on | off | add "TEXT" | remove "TEXT"|NUMBER | reset]

Where no message of yours applies, type a phrase picked at random instead of
"continue", so a resume reads like something a person typed.
  continuum message random                  show the setting and the phrases
  continuum message random on               pick one at random each time
  continuum message random off              type "continue" (the default)
  continuum message random add "TEXT"       add a phrase of yours (and turn it on);
                                            once you add one, only yours are used
  continuum message random remove "TEXT"    remove one of yours (or its number)
  continuum message random reset            forget yours: use the built-in phrases`

// randomMessages shows or changes the random phrases in messages.json.
func randomMessages(args []string) error {
	p := core.GetPaths()
	if len(args) == 0 {
		m, err := messages.Load(p)
		if err != nil {
			return fmt.Errorf("%s is unreadable: %v", tildePath(messages.Path(p)), err)
		}
		printRandom(m)
		return nil
	}
	verb, rest := strings.ToLower(args[0]), args[1:]
	var text string
	switch verb {
	case "on", "off", "reset", "default":
		if len(rest) > 0 {
			return errors.New(randomUsage)
		}
	case "add", "remove", "rm":
		t, err := messages.Clean(strings.Join(rest, " "))
		if err != nil {
			return fmt.Errorf("%v\n\n%s", err, randomUsage)
		}
		text = t
	default:
		return errors.New(randomUsage)
	}
	var note string
	var after *messages.Messages
	err := messages.Update(p, func(m *messages.Messages) (bool, error) {
		switch verb {
		case "on":
			m.Random = true
		case "off":
			m.Random = false
		case "reset", "default":
			m.RandomPhrases = nil
		case "add":
			for _, x := range m.RandomPhrases {
				if x == text {
					return false, fmt.Errorf("%q is already one of your phrases", text)
				}
			}
			m.RandomPhrases = append(m.RandomPhrases, text)
			m.Random = true
		case "remove", "rm":
			i := -1
			for k, x := range m.RandomPhrases {
				if x == text {
					i = k
				}
			}
			if n, err := strconv.Atoi(text); err == nil && i < 0 && n >= 1 && n <= len(m.RandomPhrases) {
				i = n - 1
			}
			if i < 0 {
				return false, fmt.Errorf("%q isn't one of your phrases (`continuum message random` lists them)", text)
			}
			m.RandomPhrases = append(m.RandomPhrases[:i], m.RandomPhrases[i+1:]...)
			if len(m.RandomPhrases) == 0 {
				note = "That was the last of yours: the built-in phrases are used again."
			}
		}
		after = m
		return true, nil
	})
	if err != nil {
		return err
	}
	printRandom(after)
	if note != "" {
		fmt.Println(note)
	}
	return nil
}

// printRandom says whether random phrases are on, and lists them.
func printRandom(m *messages.Messages) {
	whose := "built-in"
	if len(m.RandomPhrases) > 0 {
		whose = "yours"
	}
	if m.Random {
		fmt.Printf("Random phrases: on. Where no message of yours applies, one of these (%s) is typed, picked at random:\n", whose)
	} else {
		fmt.Printf("Random phrases: off: \"%s\" is typed where no message of yours applies. With `continuum message random on`, one of these (%s):\n", messages.BuiltIn, whose)
	}
	for i, ph := range m.Pool() {
		if whose == "yours" {
			fmt.Printf("  %d. %s\n", i+1, ph)
		} else {
			fmt.Printf("  • %s\n", ph)
		}
	}
	if m.Random && m.Default.Text != "" {
		fmt.Printf("Your default message %q still comes first; `continuum message reset` removes it.\n", clip(m.Default.Text, 60))
	}
	fmt.Println("Add your own with `continuum message random add \"…\"`; {agent} and {folder} work in them too.")
}

type msgTarget struct{ agent, session, folder *string }

// resolveTarget turns --agent/--session/--folder into what to change.
// It returns the agent name for an agent target, or a scope entry.
func (t msgTarget) resolve(r *rules.Rules) (string, *scope.Entry, error) {
	n := 0
	for _, v := range []*string{t.agent, t.session, t.folder} {
		if *v != "" {
			n++
		}
	}
	if n > 1 {
		return "", nil, errors.New("use only one of --agent, --session and --folder")
	}
	switch {
	case *t.agent != "":
		if _, ok := r.Harnesses[*t.agent]; !ok {
			return "", nil, fmt.Errorf("unknown agent %q (one of: %s)", *t.agent, strings.Join(r.HarnessNames(), ", "))
		}
		return *t.agent, nil, nil
	case *t.session != "":
		e, err := resolveEntry(*t.session, knownSessions())
		if err != nil {
			return "", nil, err
		}
		return "", &e, nil
	case *t.folder != "":
		f := *t.folder
		if !isDirArg(f) {
			f = "./" + f
		}
		e, err := resolveEntry(f, nil)
		if err != nil {
			return "", nil, err
		}
		return "", &e, nil
	}
	return "", nil, nil // the default
}

func setMessage(args []string) error {
	fs := newFlagSet("message")
	agent := fs.String("agent", "", "Set it for one `AGENT` (claude, codex, gemini, ...).")
	session := fs.String("session", "", "Set it for one session: its `ID` or name (see `continuum sessions`).")
	folder := fs.String("folder", "", "Set it for every session in `FOLDER` and below.")
	outage := fs.Bool("outage", false, "Set the message used after a temporary API error, instead of the usage-limit one.")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	// Options go before the message: `set "Carry on." --agent codex` would
	// otherwise set the default message to "Carry on. --agent codex".
	for _, a := range fs.Args() {
		if name := strings.SplitN(strings.TrimLeft(a, "-"), "=", 2)[0]; strings.HasPrefix(a, "-") && fs.Lookup(name) != nil {
			return fmt.Errorf("put %s before the message: continuum message set [--agent A | --session ID | --folder F] [--outage] \"TEXT\"", a)
		}
	}
	text, err := messages.Clean(strings.Join(fs.Args(), " "))
	if err != nil {
		return fmt.Errorf("%v: usage: continuum message set [--agent A | --session ID | --folder F] [--outage] \"TEXT\"", err)
	}
	p := core.GetPaths()
	r, _ := rules.Cached(p.Rules)
	agentName, entry, err := msgTarget{agent, session, folder}.resolve(r)
	if err != nil {
		return err
	}
	pair := messages.Pair{Text: text}
	if *outage {
		pair = messages.Pair{Outage: text}
	}
	what := "usage-limit message"
	if *outage {
		what = "outage message"
	}
	var out string
	if err := messages.Update(p, func(m *messages.Messages) (bool, error) {
		switch {
		case agentName != "":
			old := m.Agents[agentName]
			if *outage {
				old.Outage = text
			} else {
				old.Text = text
			}
			m.Agents[agentName] = old
			out = fmt.Sprintf("%s %s set.", r.Harness(agentName).DisplayName, what)
		case entry != nil:
			m.Set(*entry, pair)
			out = fmt.Sprintf("%s set for %s.", strings.ToUpper(what[:1])+what[1:], entry.String())
		default:
			if *outage {
				m.Default.Outage = text
			} else {
				m.Default.Text = text
			}
			out = fmt.Sprintf("Default %s set.", what)
		}
		return true, nil
	}); err != nil {
		return fmt.Errorf("%s is unreadable: %v", messages.Path(p), err)
	}
	fmt.Println(out)
	return nil
}

func resetMessage(args []string) error {
	fs := newFlagSet("message")
	agent := fs.String("agent", "", "Reset the message for one `AGENT`.")
	session := fs.String("session", "", "Reset the message for one session (`ID` or name).")
	folder := fs.String("folder", "", "Reset the message for `FOLDER`.")
	outage := fs.Bool("outage", false, "Reset only the outage message.")
	all := fs.Bool("all", false, "Reset every message you set, back to the built-in ones.")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	p := core.GetPaths()
	r, _ := rules.Cached(p.Rules)
	if *all {
		before, _ := messages.Load(p)
		if err := messages.ResetAll(p); err != nil {
			return err
		}
		fmt.Println("All messages reset to the built-in ones.")
		if before != nil && (before.Random || len(before.RandomPhrases) > 0) {
			fmt.Println("Random phrases are off, and your phrases removed: \"continue\" is typed.")
		}
		return nil
	}
	var agentName string
	var entries []scope.Entry
	if *session != "" && *agent == "" && *folder == "" {
		es, err := resolveSessionTargets(*session, knownSessions())
		if err != nil {
			return err
		}
		entries = es
	} else {
		var entry *scope.Entry
		var err error
		agentName, entry, err = msgTarget{agent, session, folder}.resolve(r)
		if err != nil {
			return err
		}
		if entry != nil {
			entries = []scope.Entry{*entry}
		}
	}
	var out string
	loaded := false
	err := messages.Update(p, func(m *messages.Messages) (bool, error) {
		loaded = true
		switch {
		case agentName != "":
			old := m.Agents[agentName]
			if *outage {
				old.Outage = ""
			} else {
				old = messages.Pair{}
			}
			if old.Text == "" && old.Outage == "" {
				delete(m.Agents, agentName)
			} else {
				m.Agents[agentName] = old
			}
			out = fmt.Sprintf("%s message reset.", r.Harness(agentName).DisplayName)
		case len(entries) > 0:
			cleared := false
			for _, e := range entries {
				if m.Clear(e, *outage) {
					cleared = true
				}
			}
			if !cleared {
				return false, fmt.Errorf("no message is set for %s", entries[0].String())
			}
			out = fmt.Sprintf("Message reset for %s.", entries[0].String())
		default:
			if *outage {
				m.Default.Outage = ""
			} else {
				m.Default = messages.Pair{}
			}
			out = "Default message reset to the built-in one."
		}
		return true, nil
	})
	if err != nil {
		if !loaded {
			// Saving now when unreadable would replace every message in the file with nothing.
			return fmt.Errorf("%s is unreadable, so nothing was changed (fix it, or start over with `continuum message reset --all`): %v", messages.Path(p), err)
		}
		return err
	}
	fmt.Println(out)
	return nil
}

func previewMessage(args []string) error {
	fs := newFlagSet("message")
	outage := fs.Bool("outage", false, "Show the message used after a temporary API error.")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: continuum message preview [--outage] ID|NAME")
	}
	p := core.GetPaths()
	cfg, _ := core.LoadConfig(p.Config)
	r, _ := rules.Cached(p.Rules)
	m, _ := messages.Load(p)
	sessions := knownSessions()
	e, err := resolveEntry(fs.Arg(0), sessions)
	if err != nil {
		return err
	}
	j := &core.Job{Harness: e.Harness, SessionID: e.Session, Cwd: e.Dir}
	for _, s := range sessions {
		if s.ID == e.Session {
			j.Cwd = s.Cwd
		}
	}
	c := m.Resolve(j, *outage, cfg, r)
	if strings.HasPrefix(c.Source, "random") {
		fmt.Printf("%s would get a phrase picked at random each time (from %s), such as:\n\n  %s\n", e.String(), c.Source, c.Text)
		return nil
	}
	fmt.Printf("%s would get (from %s):\n\n  %s\n", e.String(), c.Source, c.Text)
	return nil
}

func clip(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

func showMessages() error {
	p := core.GetPaths()
	cfg, _ := core.LoadConfig(p.Config)
	r, _ := rules.Cached(p.Rules)
	m, err := messages.Load(p)
	if err != nil {
		fmt.Printf("warning: %s is unreadable (%v); the built-in messages are used\n\n", tildePath(messages.Path(p)), err)
	}
	q := func(s string) string {
		if s == "" {
			return "(not set)"
		}
		return `"` + clip(s, 72) + `"`
	}
	fmt.Println("Resume messages. The most specific one is used:")
	fmt.Println("session › folder › agent › default › random › built-in.")
	fmt.Println()
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintf(tw, "  built-in\t%s\n", q(r.Defaults.ResumePrompt))
	random := "off (`continuum message random on` picks a phrase at random instead of the built-in one)"
	if m.Random {
		whose := fmt.Sprintf("%d built-in phrases", len(messages.Phrases))
		if len(m.RandomPhrases) > 0 {
			whose = plural(len(m.RandomPhrases), "phrase of yours", "phrases of yours")
		}
		random = "on: one of " + whose + ", picked at random (`continuum message random`)"
	}
	fmt.Fprintf(tw, "  random\t%s\n", random)
	fmt.Fprintf(tw, "  default\t%s\n", q(m.Default.Text))
	if m.Default.Outage != "" {
		fmt.Fprintf(tw, "  default (outage)\t%s\n", q(m.Default.Outage))
	}
	agents := make([]string, 0, len(m.Agents))
	for a := range m.Agents {
		agents = append(agents, a)
	}
	for a := range cfg.ResumePrompts {
		if !strings.HasSuffix(a, "_transient") {
			if _, ok := m.Agents[a]; !ok {
				agents = append(agents, a)
			}
		}
	}
	sort.Strings(agents)
	for _, a := range agents {
		pr := m.Agents[a]
		if pr.Text == "" && cfg.ResumePrompts[a] != "" {
			pr.Text = cfg.ResumePrompts[a]
		}
		if pr.Text != "" {
			fmt.Fprintf(tw, "  agent %s\t%s\n", a, q(pr.Text))
		}
		if pr.Outage != "" {
			fmt.Fprintf(tw, "  agent %s (outage)\t%s\n", a, q(pr.Outage))
		}
	}
	for _, rule := range m.Rules {
		if rule.Text != "" {
			fmt.Fprintf(tw, "  %s\t%s\n", rule.Entry.String(), q(rule.Text))
		}
		if rule.Outage != "" {
			fmt.Fprintf(tw, "  %s (outage)\t%s\n", rule.Entry.String(), q(rule.Outage))
		}
	}
	tw.Flush()

	if sessions := knownSessions(); len(sessions) > 0 {
		fmt.Println("\nOpen and recent sessions would get:")
		tw = tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		for _, s := range sessions {
			c := m.Resolve(&core.Job{Harness: s.Harness, SessionID: s.ID, Cwd: s.Cwd}, false, cfg, r)
			label := s.Name
			if label == "" {
				label = tildePath(s.Cwd)
			}
			fmt.Fprintf(tw, "  %s %s\t%s\t%s\n", s.Harness, shortID(s.ID), label, c.Source)
		}
		tw.Flush()
	}
	fmt.Println("\nChange with `continuum message set [--agent|--session|--folder] \"…\"`.")
	fmt.Println("Placeholders: {agent}, {folder}. Messages are typed as one line.")
	return nil
}
