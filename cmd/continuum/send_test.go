package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/daemon"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/live"
	"github.com/continuum-dev/continuum/internal/mux"
	"github.com/continuum-dev/continuum/internal/rules"
	"github.com/continuum-dev/continuum/internal/scope"
	"github.com/continuum-dev/continuum/internal/sends"
	"github.com/continuum-dev/continuum/internal/store"
)

const (
	claudeID = "c1aude00-0000-4000-8000-000000000001"
	codexID  = "019a0000-0000-7000-8000-00000000c0de"
)

func sendSnap() daemon.Snapshot {
	return daemon.Snapshot{
		Sessions: []daemon.SnapshotSession{
			{Harness: "claude", ID: claudeID, Short: "c1aude00", Name: "api-refactor", Cwd: "/w/api", Open: true,
				Location: &core.Location{Kind: "tmux", Target: "%3"}},
			{Harness: "claude", ID: "c1aude00-0000-4000-8000-000000000002", Short: "c1aude00", Name: "api-refactor", Cwd: "/w/api"},
			{Harness: "codex", ID: codexID, Short: "019a0000", Cwd: "/w/web", Open: true},
			{Harness: "claude", ID: "c1aude00-0000-4000-8000-00000000000c", Name: "wrapped", Cwd: "/w/x", Open: true,
				Location: &core.Location{Kind: "wrapper", Target: "w-claude"}},
		},
		Wrappers: []daemon.SnapshotWrapper{
			{ID: "w-claude", Harness: "claude", Cwd: "/w/x", ActiveSessionID: "c1aude00-0000-4000-8000-00000000000c"},
			{ID: "w-gemini1", Harness: "gemini", Cwd: "/w/gem"},
		},
	}
}

func TestResolveSendTarget(t *testing.T) {
	sandboxHome(t)
	snap := sendSnap()
	for arg, want := range map[string]string{
		"api-refactor":                         claudeID, // the open one of two with that name
		"c1aude00-0000-4000-8000-000000000002": "c1aude00-0000-4000-8000-000000000002",
		"codex:019a":                           codexID,
		"019a0000":                             codexID,
		"wrapped":                              "c1aude00-0000-4000-8000-00000000000c",
		"wrapper:w-claude":                     "c1aude00-0000-4000-8000-00000000000c",
		"wrapper:w-gemini1":                    "",
		"w-gemini1":                            "",
	} {
		got, err := resolveSendTarget(arg, snap)
		if err != nil || got.id != want {
			t.Errorf("%s: got %+v, %v; want %s", arg, got, err, want)
		}
	}
	if got, _ := resolveSendTarget("wrapper:w-gemini1", snap); got.wrapper != "w-gemini1" || got.location == nil || got.location.Kind != "wrapper" {
		t.Errorf("a wrapper's target: %+v", got)
	}
	if got, _ := resolveSendTarget("wrapped", snap); got.wrapper != "w-claude" {
		t.Errorf("a wrapped session keeps its wrapper: %+v", got)
	}
	// A name is given whole: never the session a typo or a start matches.
	for _, arg := range []string{"this", "nope", "claude:019a0000", "wrapper:none", "api-ref", "wrapp", "wrapper:w-"} {
		if _, err := resolveSendTarget(arg, snap); err == nil {
			t.Errorf("%s: no error", arg)
		}
	}
	two := snap
	two.Sessions = append(append([]daemon.SnapshotSession(nil), snap.Sessions...), daemon.SnapshotSession{Harness: "codex", ID: "019a0000-0000-7000-8000-000000000bbb", Open: true})
	if _, err := resolveSendTarget("019a", two); !errors.Is(err, scope.ErrAmbiguous) || !strings.Contains(err.Error(), "codex:019a0000-0000-7000-8000-000000000bbb") {
		t.Errorf("two open matches: %v", err)
	}
}

func TestResolveSendTargetByFolder(t *testing.T) {
	sandboxHome(t)
	dir := t.TempDir()
	snap := daemon.Snapshot{Sessions: []daemon.SnapshotSession{
		{Harness: "codex", ID: codexID, Cwd: dir, Open: true},
		{Harness: "claude", ID: claudeID, Cwd: dir}, // closed
	}}
	if got, err := resolveSendTarget(dir, snap); err != nil || got.id != codexID {
		t.Fatalf("one open session in the folder: %+v %v", got, err)
	}
	snap.Sessions[1].Open = true
	if _, err := resolveSendTarget(dir, snap); err == nil {
		t.Fatal("two open sessions in the folder: no error")
	}
	if _, err := resolveSendTarget(t.TempDir(), snap); err == nil {
		t.Fatal("an empty folder: no error")
	}
}

func TestParseFlagsAnywhere(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	wait := fs.Bool("wait", false, "")
	timeout := fs.Duration("timeout", 0, "")
	pos, err := parseFlagsAnywhere(fs, []string{"abc", "--wait", "hello", "--timeout", "3s", "there", "--", "--not-a-flag"})
	if err != nil || !*wait || *timeout != 3*time.Second || strings.Join(pos, "|") != "abc|hello|there|--not-a-flag" {
		t.Fatalf("pos=%q wait=%v timeout=%v err=%v", pos, *wait, *timeout, err)
	}
}

type sentCall struct {
	prompt string
	job    *core.Job
}

// fakeSend makes send see snap, come from from (nil: a person) and deliver
// with fn, and records what it types.
func fakeSend(t *testing.T, from *sends.Party, fn func(n int) (deliver.Result, error)) *[]sentCall {
	t.Helper()
	sandboxHome(t)
	var calls []sentCall
	os1, os2, od, ol, op, orp := sendSnapshot, sendSender, sendDeliver, sendLiveState, sendPoll, replyPoll
	t.Cleanup(func() {
		sendSnapshot, sendSender, sendDeliver, sendLiveState, sendPoll, replyPoll = os1, os2, od, ol, op, orp
	})
	sendSnapshot = sendSnap
	sendSender = func() (*sends.Party, error) { return from, nil }
	sendLiveState = func(core.Paths, core.Config, *rules.Rules, *core.Job) *live.State { return nil }
	sendPoll, replyPoll = 10*time.Millisecond, 10*time.Millisecond
	sendDeliver = func(o deliver.Options, j *core.Job) (deliver.Result, error) {
		calls = append(calls, sentCall{o.Prompt, j})
		if o.Send == nil || o.Send.ID == "" {
			t.Error("a message delivered without its send id")
		}
		return fn(len(calls))
	}
	return &calls
}

func ok(int) (deliver.Result, error) {
	return deliver.Result{Via: "tmux", Detail: "typed into tmux pane %3"}, nil
}

func TestSendFromAPerson(t *testing.T) {
	calls := fakeSend(t, nil, ok)
	var code int
	var err error
	out := capture(t, func() { code, err = cmdSend([]string{"api-refactor", "Run", "the", "tests.\nThen", "report."}) })
	if err != nil || code != 0 || len(*calls) != 1 {
		t.Fatalf("code=%d err=%v calls=%d", code, err, len(*calls))
	}
	if c := (*calls)[0]; c.prompt != "Run the tests. Then report." || c.job.SessionID != claudeID || c.job.Kind != "send" || !c.job.BackgroundOK {
		t.Fatalf("typed %q into %+v", c.prompt, c.job)
	}
	if !strings.Contains(out, "Sent to Claude Code") || !strings.Contains(out, "continuum sent ") {
		t.Fatalf("output: %s", out)
	}
	p := core.GetPaths()
	list := sends.List(p)
	if len(list) != 1 || list[0].State != sends.StateSent || list[0].From != nil || list[0].Via != "tmux" {
		t.Fatalf("recorded: %+v", list)
	}
	data, _ := os.ReadFile(p.History)
	if !strings.Contains(string(data), `"action":"sent"`) || strings.Contains(string(data), "Run the tests") {
		t.Fatalf("history (must not hold the text): %s", data)
	}
}

func TestSendFromAnAgentNeedsTheUsersPermission(t *testing.T) {
	from := &sends.Party{Harness: "codex", SessionID: codexID, Cwd: "/w/web"}
	calls := fakeSend(t, from, ok)
	_, err := cmdSend([]string{"api-refactor", "hello"})
	if err == nil || !strings.Contains(err.Error(), "agent-send on") || len(*calls) != 0 {
		t.Fatalf("an agent sent without permission: %v (%d typed)", err, len(*calls))
	}
	// Only a person can allow it; an agent can't allow itself.
	capture(t, func() { err = cmdAgentSend([]string{"on"}) })
	if err == nil || !strings.Contains(err.Error(), "only a person") {
		t.Fatalf("an agent turned agent messages on: %v", err)
	}
	asPerson := func(f func()) {
		sendSender = func() (*sends.Party, error) { return nil, nil }
		defer func() { sendSender = func() (*sends.Party, error) { return from, nil } }()
		f()
	}
	// Allowed for one session only.
	asPerson(func() { capture(t, func() { err = cmdAgentSend([]string{"on", "codex:019a0000"}) }) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cmdSend([]string{"api-refactor", "hello"}); err == nil || len(*calls) != 0 {
		t.Fatalf("sent to a session that isn't allowed: %v", err)
	}
	asPerson(func() { capture(t, func() { err = cmdAgentSend([]string{"on"}) }) })
	out := capture(t, func() { _, err = cmdSend([]string{"api-refactor", "hello"}) })
	if err != nil || len(*calls) != 1 {
		t.Fatalf("not sent once allowed: %v\n%s", err, out)
	}
	if p := (*calls)[0].prompt; p != "[Message from Codex session 019a0000 in web, sent with Continuum. Your reply goes back to it.] hello" {
		t.Fatalf("typed %q", p)
	}
	// An agent's message never wakes a closed session in the background.
	if (*calls)[0].job.BackgroundOK {
		t.Fatal("an agent's message may resume a session in the background")
	}
	// Itself.
	if _, err := cmdSend([]string{"019a0000", "hi me"}); err == nil || !strings.Contains(err.Error(), "itself") {
		t.Fatalf("sent to itself: %v", err)
	}
	// Two sessions can't keep each other busy.
	for i := 1; i < sends.PairLimit; i++ {
		capture(t, func() { _, err = cmdSend([]string{"api-refactor", "again"}) })
		if err != nil {
			t.Fatalf("message %d: %v", i+1, err)
		}
	}
	if _, err := cmdSend([]string{"api-refactor", "one too many"}); err == nil || len(*calls) != sends.PairLimit {
		t.Fatalf("over the limit: %v (%d typed)", err, len(*calls))
	}
	// An agent may turn it off.
	capture(t, func() { err = cmdAgentSend([]string{"off"}) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cmdSend([]string{"wrapped", "hello"}); err == nil {
		t.Fatal("sent once turned off")
	}
}

// A command an agent started detached from its own process still carries
// the variables the agent gives the commands it runs.
func TestAgentFromEnv(t *testing.T) {
	sandboxHome(t)
	for _, c := range []struct {
		env     map[string]string
		harness string
	}{
		{map[string]string{"CLAUDE_CODE_SESSION_ID": claudeID}, "claude"},
		{map[string]string{"GROK_SESSION_ID": "g-1"}, "grok"},
		{map[string]string{"CLAUDECODE": "1"}, "claude"},
		{map[string]string{"CONTINUUM_WRAPPER_ID": "0123456789abcdef"}, ""}, // no such wrapper running
		{map[string]string{"HOME": "/home/me"}, ""},
	} {
		got := agentFromEnv(c.env)
		if c.harness == "" && got != nil || c.harness != "" && (got == nil || got.Harness != c.harness) {
			t.Errorf("%v: got %+v", c.env, got)
		}
	}
}

// Reaching the agent without a confirmation, or a message queued in Codex
// for later, is a send: it isn't reported as failed and sent again.
func TestSendQueuedOrUnconfirmedIsSent(t *testing.T) {
	for _, e := range []error{
		fmt.Errorf("%w: the session isn't open; it runs when it is reopened", deliver.ErrQueued),
		fmt.Errorf("%w: wrapper w1: the screen didn't change", deliver.ErrUnconfirmed),
	} {
		calls := fakeSend(t, nil, func(int) (deliver.Result, error) { return deliver.Result{Via: "codex-queue"}, e })
		var err error
		out := capture(t, func() { _, err = cmdSend([]string{"api-refactor", "hi"}) })
		if err != nil || len(*calls) != 1 {
			t.Fatalf("%v: err=%v calls=%d", e, err, len(*calls))
		}
		list := sends.List(core.GetPaths())
		if len(list) != 1 || list[0].State != sends.StateSent {
			t.Fatalf("%v: recorded %+v\n%s", e, list, out)
		}
	}
}

// A draft or a menu in the input box: the message waits, as for a turn.
func TestSendWaitsForTheInputBox(t *testing.T) {
	inUse := fmt.Errorf("%w: the input box in pane %%3 isn't empty (\"half a sentence\": a draft, or a menu)", deliver.ErrInputInUse)
	calls := fakeSend(t, nil, func(n int) (deliver.Result, error) {
		if n < 2 {
			return deliver.Result{}, inUse
		}
		return ok(n)
	})
	var err error
	capture(t, func() { _, err = cmdSend([]string{"api-refactor", "hi"}) })
	if err != nil || len(*calls) != 2 {
		t.Fatalf("err=%v calls=%d", err, len(*calls))
	}
	fakeSend(t, nil, func(int) (deliver.Result, error) { return deliver.Result{}, inUse })
	capture(t, func() { _, err = cmdSend([]string{"--timeout", "50ms", "api-refactor", "hi"}) })
	if err == nil || !strings.Contains(err.Error(), "isn't empty") || !strings.Contains(err.Error(), "half a sentence") {
		t.Fatalf("in use past the timeout: %v", err)
	}
}

// The session this command runs in, known only by its wrapper id.
func TestSendRefusesItsOwnWrapper(t *testing.T) {
	fakeSend(t, nil, ok)
	t.Setenv("CONTINUUM_WRAPPER_ID", "w-gemini1")
	if _, err := cmdSend([]string{"wrapper:w-gemini1", "hi"}); err == nil || !strings.Contains(err.Error(), "itself") {
		t.Fatalf("sent to its own wrapper: %v", err)
	}
}

func TestSendWaitsWhileTheSessionIsBusy(t *testing.T) {
	calls := fakeSend(t, nil, func(n int) (deliver.Result, error) {
		if n < 3 {
			return deliver.Result{}, deliver.ErrBusy
		}
		return ok(n)
	})
	var err error
	capture(t, func() { _, err = cmdSend([]string{"api-refactor", "hi"}) })
	if err != nil || len(*calls) != 3 {
		t.Fatalf("err=%v calls=%d", err, len(*calls))
	}

	calls = fakeSend(t, nil, func(int) (deliver.Result, error) { return deliver.Result{}, deliver.ErrBusy })
	capture(t, func() { _, err = cmdSend([]string{"--timeout", "50ms", "api-refactor", "hi"}) })
	if err == nil || !strings.Contains(err.Error(), "still working") {
		t.Fatalf("busy past the timeout: %v", err)
	}
	if list := sends.List(core.GetPaths()); len(list) != 1 || list[0].State != sends.StateFailed {
		t.Fatalf("recorded: %+v", list)
	}
}

func TestSendRefusesASessionWaitingToResume(t *testing.T) {
	calls := fakeSend(t, nil, ok)
	p := core.GetPaths()
	p.Ensure()
	store.SaveJSON(p.Jobs, map[string]*core.Job{"claude:" + claudeID: {Key: "claude:" + claudeID, Harness: "claude", SessionID: claudeID,
		State: core.StatePending, Kind: core.KindUsageLimit, DueAt: time.Now().Add(time.Hour)}})
	if _, err := cmdSend([]string{"api-refactor", "hi"}); err == nil || !strings.Contains(err.Error(), "usage limit") || len(*calls) != 0 {
		t.Fatalf("err=%v calls=%d", err, len(*calls))
	}
}

func TestSendWaitPrintsTheReply(t *testing.T) {
	p := core.Paths{}
	fakeSend(t, nil, func(int) (deliver.Result, error) {
		// The agent's Stop hook reports the turn's end.
		for _, s := range sends.List(p) {
			go func(id string) {
				time.Sleep(50 * time.Millisecond)
				sends.WriteReply(p, id, sends.Reply{Text: "Four.", At: time.Now(), Source: sends.SourceHook, Final: true})
			}(s.ID)
		}
		return ok(0)
	})
	p = core.GetPaths()
	var code int
	var err error
	out := capture(t, func() { code, err = cmdSend([]string{"api-refactor", "--wait", "--timeout", "5s", "What is 2+2?"}) })
	if err != nil || code != 0 || strings.TrimSpace(out) != "Four." {
		t.Fatalf("code=%d err=%v out=%q", code, err, out)
	}
	id := sends.List(p)[0].ID
	out = capture(t, func() { code, err = cmdSent([]string{id[:6]}) })
	if err != nil || code != 0 || strings.TrimSpace(out) != "Four." {
		t.Fatalf("sent: code=%d err=%v out=%q", code, err, out)
	}
	out = capture(t, func() { code, err = cmdSent(nil) })
	if err != nil || !strings.Contains(out, id[:8]) || !strings.Contains(out, "api-refactor") {
		t.Fatalf("list: %v %s", err, out)
	}
}

func TestSendWaitWithoutAReply(t *testing.T) {
	fakeSend(t, nil, ok)
	var code int
	var err error
	capture(t, func() { code, err = cmdSend([]string{"api-refactor", "--wait", "--timeout", "100ms", "hi"}) })
	if code != exitNoReply {
		t.Fatalf("code=%d err=%v", code, err)
	}
}

func TestSendDryRunTypesNothing(t *testing.T) {
	calls := fakeSend(t, nil, func(int) (deliver.Result, error) { return deliver.Result{Detail: "would type into tmux pane %3"}, nil })
	var err error
	out := capture(t, func() { _, err = cmdSend([]string{"--dry-run", "api-refactor", "hi"}) })
	if err != nil || !strings.Contains(out, "Dry run") || len(sends.List(core.GetPaths())) != 0 {
		t.Fatalf("err=%v out=%s", err, out)
	}
	_ = calls
}

// The turn that keeps a session busy ends while the message waits: its end
// isn't the message's reply.
func TestSendWaitIgnoresTheTurnItWaitedFor(t *testing.T) {
	p := core.Paths{}
	fakeSend(t, nil, func(n int) (deliver.Result, error) {
		id := sends.List(p)[0].ID
		if n == 1 {
			sends.WriteReply(p, id, sends.Reply{Text: "a story", At: time.Now(), Source: sends.SourceHook, Final: true})
			return deliver.Result{}, deliver.ErrBusy
		}
		go func() {
			time.Sleep(50 * time.Millisecond)
			sends.WriteReply(p, id, sends.Reply{Text: "second", At: time.Now(), Source: sends.SourceHook, Final: true})
		}()
		return ok(n)
	})
	p = core.GetPaths()
	var code int
	var err error
	out := capture(t, func() { code, err = cmdSend([]string{"api-refactor", "--wait", "--timeout", "5s", "reply: second"}) })
	if err != nil || code != 0 || strings.TrimSpace(out) != "second" {
		t.Fatalf("code=%d err=%v out=%q", code, err, out)
	}
}

// A session that was quit is no longer listed, but named by its id it can
// still be sent a message: the agent's own resume command continues it.
func TestResolveSendTargetEndedSession(t *testing.T) {
	sandboxHome(t)
	p := core.GetPaths()
	p.Ensure()
	ended := "e2d00000-0000-4000-8000-000000000001"
	store.SaveJSON(p.Sessions, map[string]*store.Session{
		"claude:" + ended: {Harness: "claude", SessionID: ended, Cwd: "/w/old", Ended: true, LastSeen: time.Now()},
	})
	for _, arg := range []string{ended, "e2d00000", "claude:e2d00000-0000"} {
		got, err := resolveSendTarget(arg, sendSnap())
		if err != nil || got.id != ended || got.open || got.location != nil {
			t.Errorf("%s: %+v %v", arg, got, err)
		}
	}
	for _, arg := range []string{"e2d0", "codex:e2d00000"} {
		if got, err := resolveSendTarget(arg, sendSnap()); err == nil {
			t.Errorf("%s: found %+v", arg, got)
		}
	}
}

// An agent whose hooks and transcript don't give its reply: with --wait,
// the reply is read off its pane once it has finished the turn.
func TestSendWaitReadsTheReplyOffThePane(t *testing.T) {
	fakeSend(t, nil, ok)
	old := paneReplySettle
	paneReplySettle = 30 * time.Millisecond
	t.Cleanup(func() { paneReplySettle = old })
	msg := "What is 6 times 7? Reply with just the number."
	box := "\n────────────────\n❯ \n────────────────\n  ? for shortcuts\n"
	screens := []string{
		"❯ " + msg + "\n\n✻ Thinking… (esc to interrupt)" + box,
		"❯ " + msg + "\n\n⏺ 4" + box, // still being written
		"❯ " + msg + "\n\n⏺ 42\n\n✻ Baked for 1s · done 6:41 PM" + box,
	}
	n := 0
	prev := mux.Runner
	mux.Runner = func(d time.Duration, name string, argv ...string) (string, error) {
		if strings.Contains(strings.Join(argv, " "), "capture-pane") {
			sc := screens[min(n/3, len(screens)-1)]
			n++
			return sc, nil
		}
		return prev(d, name, argv...)
	}
	t.Cleanup(func() { mux.Runner = prev })
	var code int
	var err error
	out := capture(t, func() { code, err = cmdSend([]string{"api-refactor", "--wait", "--timeout", "5s", msg}) })
	if err != nil || code != 0 || strings.TrimSpace(out) != "42" {
		t.Fatalf("code=%d err=%v out=%q", code, err, out)
	}
	rep := sends.Replies(core.GetPaths(), sends.List(core.GetPaths())[0].ID)[sends.SourceScreen]
	if !rep.Final || rep.Partial {
		t.Fatalf("screen reply: %+v", rep)
	}
}
