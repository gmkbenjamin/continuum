package sends

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/scope"
)

func paths(t *testing.T) core.Paths {
	t.Helper()
	t.Setenv("CONTINUUM_HOME", t.TempDir())
	p := core.GetPaths()
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	return p
}

func newSend(t *testing.T, p core.Paths, to Party, sentAt time.Time) *Send {
	t.Helper()
	s := &Send{ID: NewID(), To: to, SentAt: sentAt, State: StateSent, Probe: MakeProbe("What is 2+2? Reply with one word."), Tail: MakeTail("What is 2+2? Reply with one word.")}
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	if err := Watch(p, s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSaveLoadFindList(t *testing.T) {
	p := paths(t)
	now := time.Now()
	a := newSend(t, p, Party{Harness: "claude", SessionID: "s1"}, now.Add(-time.Minute))
	b := newSend(t, p, Party{Harness: "codex", SessionID: "s2"}, now)
	list := List(p)
	if len(list) != 2 || list[0].ID != b.ID || list[1].ID != a.ID {
		t.Fatalf("List = %v, want newest first", list)
	}
	got, err := Find(p, a.ID[:6])
	if err != nil || got.ID != a.ID {
		t.Fatalf("Find(prefix) = %v, %v", got, err)
	}
	if _, err := Find(p, "zz"); err == nil {
		t.Fatal("Find accepted a non-hex id")
	}
	if _, err := Find(p, "../etc"); err == nil {
		t.Fatal("Find accepted a path")
	}
	if _, err := Load(p, "0123456789abcdef"); err == nil {
		t.Fatal("Load found a send that doesn't exist")
	}
}

func TestPruneDropsOldFiles(t *testing.T) {
	p := paths(t)
	s := newSend(t, p, Party{Harness: "claude", SessionID: "s1"}, time.Now())
	old := time.Now().Add(-Keep - time.Hour)
	for _, f := range []string{metaPath(p, s.ID), filepath.Join(waitingDir(p), s.ID+".json")} {
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatal(err)
		}
	}
	keep := newSend(t, p, Party{Harness: "claude", SessionID: "s2"}, time.Now())
	Prune(p, time.Now())
	if _, err := Load(p, s.ID); err == nil {
		t.Fatal("old send kept")
	}
	if _, err := os.Stat(filepath.Join(waitingDir(p), s.ID+".json")); !os.IsNotExist(err) {
		t.Fatal("old waiting note kept")
	}
	if _, err := Load(p, keep.ID); err != nil {
		t.Fatalf("recent send pruned: %v", err)
	}
}

func TestCaptureHookStop(t *testing.T) {
	p := paths(t)
	sent := time.Now()
	s := newSend(t, p, Party{Harness: "claude", SessionID: "abc"}, sent)
	other := newSend(t, p, Party{Harness: "claude", SessionID: "other"}, sent)

	// A turn that ended before the message was typed is an earlier one.
	if n := CaptureHook(p, HookEvent{Harness: "claude", SessionID: "abc", Event: "stop", Text: "old", At: sent.Add(-time.Minute)}); n != 0 {
		t.Fatalf("an earlier turn's stop was recorded (%d)", n)
	}
	CaptureHook(p, HookEvent{Harness: "claude", SessionID: "abc", Event: "userpromptsubmit", At: sent.Add(time.Second)})
	if _, ok := Replies(p, s.ID)[SourceHook]; ok {
		t.Fatal("a prompt-submit hook was recorded as a reply")
	}
	if n := CaptureHook(p, HookEvent{Harness: "codex", SessionID: "abc", Event: "stop", Text: "other agent", At: sent.Add(2 * time.Second)}); n != 0 {
		t.Fatal("another agent's session with the same id was recorded")
	}
	if n := CaptureHook(p, HookEvent{Harness: "claude", SessionID: "abc", Event: "stop", Text: "  Four.  ", At: sent.Add(5 * time.Second)}); n != 1 {
		t.Fatalf("CaptureHook = %d, want 1", n)
	}
	r := Replies(p, s.ID)[SourceHook]
	if !r.Final || r.Text != "Four." || r.Source != SourceHook {
		t.Fatalf("reply = %+v", r)
	}
	if _, err := os.Stat(filepath.Join(waitingDir(p), s.ID+".json")); !os.IsNotExist(err) {
		t.Fatal("waiting note kept after the final reply")
	}
	if len(Replies(p, other.ID)) != 0 {
		t.Fatal("another session's send got the reply")
	}
	// Nothing waits any more: the next stop changes nothing.
	if n := CaptureHook(p, HookEvent{Harness: "claude", SessionID: "abc", Event: "stop", Text: "later", At: sent.Add(time.Hour)}); n != 0 {
		t.Fatal("a later turn overwrote the reply")
	}
}

func TestCaptureHookCursorAndFailure(t *testing.T) {
	p := paths(t)
	sent := time.Now()
	s := newSend(t, p, Party{Harness: "cursor", SessionID: "c1"}, sent)
	CaptureHook(p, HookEvent{Harness: "cursor", SessionID: "c1", Event: "afteragentresponse", Text: "Working on it", At: sent.Add(time.Second)})
	if r := Replies(p, s.ID)[SourceHook]; r.Final || r.Text != "Working on it" {
		t.Fatalf("after afterAgentResponse: %+v", r)
	}
	// Cursor's stop has no text: the reply so far is the reply.
	CaptureHook(p, HookEvent{Harness: "cursor", SessionID: "c1", Event: "stop", At: sent.Add(2 * time.Second)})
	if r := Replies(p, s.ID)[SourceHook]; !r.Final || r.Text != "Working on it" {
		t.Fatalf("after stop: %+v", r)
	}

	f := newSend(t, p, Party{Harness: "claude", SessionID: "f1"}, sent)
	CaptureHook(p, HookEvent{Harness: "claude", SessionID: "f1", Event: "stopfailure", Error: "You've hit your limit", Kind: core.KindUsageLimit, At: sent.Add(time.Second)})
	if r := Replies(p, f.ID)[SourceHook]; !r.Final || r.Error != "You've hit your limit" || r.Kind != core.KindUsageLimit {
		t.Fatalf("stopfailure: %+v", r)
	}
}

func TestCaptureHookByWrapper(t *testing.T) {
	p := paths(t)
	sent := time.Now()
	s := newSend(t, p, Party{Harness: "gemini", Wrapper: "w123"}, sent)
	if n := CaptureHook(p, HookEvent{Harness: "gemini", SessionID: "x", Wrapper: "w999", Event: "stop", Text: "no", At: sent.Add(time.Second)}); n != 0 {
		t.Fatal("another wrapper's hook was recorded")
	}
	if n := CaptureHook(p, HookEvent{Harness: "gemini", SessionID: "x", Wrapper: "w123", Event: "stop", Text: "yes", At: sent.Add(time.Second)}); n != 1 {
		t.Fatal("the wrapper's own hook wasn't recorded")
	}
	if r := Replies(p, s.ID)[SourceHook]; r.Text != "yes" {
		t.Fatalf("reply = %+v", r)
	}
}

func writeLines(t *testing.T, path string, lines ...any) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		data, _ := json.Marshal(l)
		f.Write(append(data, '\n'))
	}
}

type obj = map[string]any

func claudeUser(text string) obj {
	return obj{"type": "user", "timestamp": "2026-12-14T10:00:00Z", "message": obj{"role": "user", "content": text}}
}

func claudeAssistant(blocks ...obj) obj {
	b := make([]any, len(blocks))
	for i := range blocks {
		b[i] = blocks[i]
	}
	return obj{"type": "assistant", "timestamp": "2026-12-14T10:00:05Z", "message": obj{"role": "assistant", "content": b}}
}

func TestClaudeTranscriptReply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	msg := "What is 2+2? Reply with one word."
	writeLines(t, path, claudeUser("an earlier prompt"), claudeAssistant(obj{"type": "text", "text": "earlier answer"}),
		obj{"type": "system", "subtype": "stop_hook_summary"})
	st, _ := os.Stat(path)
	offset := st.Size()
	if _, ok := TranscriptReply("claude", path, offset, MakeProbe(msg)); ok {
		t.Fatal("a reply before the message was typed")
	}
	writeLines(t, path, claudeUser(msg),
		claudeAssistant(obj{"type": "text", "text": "Let me check."}, obj{"type": "tool_use", "name": "Bash"}),
		obj{"type": "user", "message": obj{"role": "user", "content": []any{obj{"type": "tool_result", "content": "4"}}}},
		obj{"type": "assistant", "isSidechain": true, "message": obj{"role": "assistant", "content": []any{obj{"type": "text", "text": "subagent"}}}},
		claudeAssistant(obj{"type": "text", "text": "Four."}))
	r, ok := TranscriptReply("claude", path, offset, MakeProbe(msg))
	if !ok || r.Final || r.Text != "Four." {
		t.Fatalf("before the turn's end: %+v %v", r, ok)
	}
	writeLines(t, path, obj{"type": "system", "subtype": "turn_duration", "timestamp": "2026-12-14T10:00:09Z"})
	r, ok = TranscriptReply("claude", path, offset, MakeProbe(msg))
	if !ok || !r.Final || r.Text != "Four." || r.Source != SourceTranscript {
		t.Fatalf("after the turn's end: %+v %v", r, ok)
	}
	// A transcript rewritten shorter is read from the start.
	if r, ok := TranscriptReply("claude", path, st.Size()*100, MakeProbe(msg)); !ok || r.Text != "Four." {
		t.Fatalf("offset past the end: %+v %v", r, ok)
	}
}

func TestClaudeTranscriptAPIError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	writeLines(t, path, claudeUser("hello there"),
		obj{"type": "assistant", "isApiErrorMessage": true, "message": obj{"role": "assistant", "content": []any{obj{"type": "text", "text": "API Error: 500"}}}},
		obj{"type": "system", "subtype": "stop_hook_summary"})
	r, ok := TranscriptReply("claude", path, 0, MakeProbe("hello there"))
	if !ok || !r.Final || r.Error != "API Error: 500" {
		t.Fatalf("%+v %v", r, ok)
	}
}

func codexEvent(typ string, extra obj) obj {
	payload := obj{"type": typ}
	for k, v := range extra {
		payload[k] = v
	}
	return obj{"timestamp": "2026-12-14T10:00:00.000Z", "type": "event_msg", "payload": payload}
}

func TestCodexTranscriptReply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	writeLines(t, path, codexEvent("task_started", obj{"turn_id": "t0"}), codexEvent("task_complete", obj{"turn_id": "t0", "last_agent_message": "old"}))
	st, _ := os.Stat(path)
	writeLines(t, path, codexEvent("task_started", obj{"turn_id": "t1"}), codexEvent("agent_message", obj{"message": "Thinking"}))
	r, ok := TranscriptReply("codex", path, st.Size(), "")
	if !ok || r.Final || r.Text != "Thinking" {
		t.Fatalf("mid-turn: %+v %v", r, ok)
	}
	writeLines(t, path, codexEvent("task_complete", obj{"turn_id": "t1", "last_agent_message": "Four."}))
	r, ok = TranscriptReply("codex", path, st.Size(), "")
	if !ok || !r.Final || r.Text != "Four." {
		t.Fatalf("complete: %+v %v", r, ok)
	}

	path2 := filepath.Join(t.TempDir(), "rollout2.jsonl")
	writeLines(t, path2, codexEvent("task_started", obj{"turn_id": "t1"}),
		codexEvent("task_complete", obj{"turn_id": "t1", "last_agent_message": nil, "error": obj{"message": "You've hit your usage limit."}}))
	r, ok = TranscriptReply("codex", path2, 0, "")
	if !ok || !r.Final || r.Error != "You've hit your usage limit." {
		t.Fatalf("error: %+v %v", r, ok)
	}

	path3 := filepath.Join(t.TempDir(), "rollout3.jsonl")
	writeLines(t, path3, codexEvent("task_started", obj{"turn_id": "t1"}), codexEvent("turn_aborted", obj{"turn_id": "t1", "reason": "interrupted"}))
	if r, ok = TranscriptReply("codex", path3, 0, ""); !ok || !r.Final || !strings.Contains(r.Error, "interrupted") {
		t.Fatalf("aborted: %+v %v", r, ok)
	}
	if _, ok := TranscriptReply("gemini", path3, 0, ""); ok {
		t.Fatal("a transcript read for an agent whose transcript isn't known")
	}
}

func TestScreenReplyClaude(t *testing.T) {
	msg := "What is 2+2? Reply with one word."
	screen := strings.Join([]string{
		"╭───────────────────────────────────────────╮",
		"│ ✻ Welcome to Claude Code!                 │",
		"╰───────────────────────────────────────────╯",
		"",
		"> an earlier prompt",
		"",
		"⏺ An earlier answer.",
		"",
		"❯ What is 2+2? Reply with one word.",
		"",
		"⏺ Four. That is the whole",
		"  answer to: What is 2+2? Reply with one word.",
		"",
		"✻ Baked for 1s · done 6:41 PM",
		"",
		"────────────────────────────────────────────",
		"❯ ",
		"────────────────────────────────────────────",
		"  ? for shortcuts",
	}, "\n")
	text, partial, ok := ScreenReply(screen, MakeProbe(msg), MakeTail(msg))
	if !ok || partial || text != "Four. That is the whole\nanswer to: What is 2+2? Reply with one word." {
		t.Fatalf("got %q partial=%v ok=%v", text, partial, ok)
	}
}

func TestScreenReplyCodexAndWrappedEcho(t *testing.T) {
	msg := "Please look at the failing integration test in the payments service and tell me in one sentence what it checks."
	screen := strings.Join([]string{
		"• Earlier work.",
		"",
		"› Please look at the failing integration test in the payments",
		"  service and tell me in one sentence what it checks.",
		"",
		"• It checks that a refund is rejected once the order has",
		"  shipped.",
		"",
		"  Worked for 12s • 18:46",
		"",
		"› Ask Codex to do anything",
		"",
		"  ⏎ send   ⌃J newline   ⌃T transcript   ⌃C quit",
	}, "\n")
	text, partial, ok := ScreenReply(screen, MakeProbe(msg), MakeTail(msg))
	if !ok || partial || text != "It checks that a refund is rejected once the order has\nshipped." {
		t.Fatalf("got %q partial=%v ok=%v", text, partial, ok)
	}
}

func TestScreenReplyNotYetAndScrolledOff(t *testing.T) {
	msg := "What is 2+2? Reply with one word."
	waiting := strings.Join([]string{"❯ What is 2+2? Reply with one word.", "", "────────", "❯ ", "────────"}, "\n")
	if text, _, ok := ScreenReply(waiting, MakeProbe(msg), MakeTail(msg)); ok {
		t.Fatalf("a reply before the agent answered: %q", text)
	}
	scrolled := strings.Join([]string{"  line 40 of a long answer", "  line 41", "", "────────", "❯ ", "────────"}, "\n")
	text, partial, ok := ScreenReply(scrolled, MakeProbe(msg), MakeTail(msg))
	if !ok || !partial || text != "line 40 of a long answer\nline 41" {
		t.Fatalf("got %q partial=%v ok=%v", text, partial, ok)
	}
}

func TestCollectPrefersHookThenTranscriptThenScreen(t *testing.T) {
	p := paths(t)
	now := time.Now()
	s := newSend(t, p, Party{Harness: "claude", SessionID: "abc"}, now)
	if _, final := Collect(p, s, true, now); final {
		t.Fatal("final with nothing recorded")
	}
	WriteReply(p, s.ID, Reply{Text: "from screen", At: now, Source: SourceScreen, Final: true})
	if r, final := Collect(p, s, true, now.Add(time.Second)); final || r.Text != "from screen" {
		t.Fatalf("the screen's reply was used before the hook had time to report: %+v %v", r, final)
	}
	if r, final := Collect(p, s, true, now.Add(ScreenGrace)); !final || r.Source != SourceScreen {
		t.Fatalf("the screen's reply wasn't used after the grace: %+v %v", r, final)
	}
	if r, final := Collect(p, s, false, now.Add(time.Second)); !final || r.Source != SourceScreen {
		t.Fatalf("without hooks the screen's reply is the reply: %+v %v", r, final)
	}

	// The transcript outranks the screen.
	path := filepath.Join(t.TempDir(), "s.jsonl")
	writeLines(t, path, claudeUser("What is 2+2? Reply with one word."), claudeAssistant(obj{"type": "text", "text": "Four (transcript)."}),
		obj{"type": "system", "subtype": "stop_hook_summary"})
	s.TranscriptPath = path
	if r, final := Collect(p, s, true, now); !final || r.Text != "Four (transcript)." {
		t.Fatalf("transcript: %+v %v", r, final)
	}
	// A hook that ended the turn without saying what: the transcript's text.
	WriteReply(p, s.ID, Reply{At: now, Source: SourceHook, Final: true})
	if r, final := Collect(p, s, true, now); !final || r.Text != "Four (transcript)." {
		t.Fatalf("empty hook reply: %+v %v", r, final)
	}
	// Unarmed (nothing tied the hook's turn to the message): the transcript,
	// whose turn starts with the message, wins.
	WriteReply(p, s.ID, Reply{Text: "Four (hook).", At: now, Source: SourceHook, Final: true})
	if r, final := Collect(p, s, true, now); !final || r.Text != "Four (transcript)." {
		t.Fatalf("unarmed hook and transcript: %+v %v", r, final)
	}
	// The prompt hook showed the message: the hook's reply is the reply.
	s.ArmOnPrompt = true
	if r, final := Collect(p, s, true, now); !final || r.Text != "Four (hook)." || r.Source != SourceHook {
		t.Fatalf("armed hook: %+v %v", r, final)
	}
	// Unarmed, with a transcript that hasn't caught up: wait a little for it,
	// then take the hook's.
	s.ArmOnPrompt, s.TranscriptPath = false, filepath.Join(t.TempDir(), "none.jsonl")
	if _, final := Collect(p, s, true, now.Add(time.Second)); final {
		t.Fatal("didn't wait for the transcript")
	}
	if r, final := Collect(p, s, true, now.Add(transcriptLag+time.Second)); !final || r.Text != "Four (hook)." {
		t.Fatalf("transcript never caught up: %+v %v", r, final)
	}
}

// An agent whose prompt hook doesn't say what the prompt was: the first
// prompt after the message is its own; a second one means its turn is over.
func TestUnarmedMarkerEndsAtTheNextPrompt(t *testing.T) {
	p := paths(t)
	sent := time.Now()
	s := newSend(t, p, Party{Harness: "grok", SessionID: "g1"}, sent)
	CaptureHook(p, HookEvent{Harness: "grok", SessionID: "g1", Event: "userpromptsubmit", At: sent.Add(time.Second)})
	CaptureHook(p, HookEvent{Harness: "grok", SessionID: "g1", Event: "userpromptsubmit", At: sent.Add(5 * time.Second)})
	CaptureHook(p, HookEvent{Harness: "grok", SessionID: "g1", Event: "stop", Text: "a later turn", At: sent.Add(9 * time.Second)})
	if _, ok := Replies(p, s.ID)[SourceHook]; ok {
		t.Fatal("a later turn was recorded as the reply")
	}
	// Armed, then another prompt (the message's turn was interrupted).
	c := &Send{ID: NewID(), To: Party{Harness: "claude", SessionID: "c1"}, SentAt: sent, State: StateSent, Probe: MakeProbe("hello there"), ArmOnPrompt: true}
	Save(p, c)
	Watch(p, c)
	CaptureHook(p, HookEvent{Harness: "claude", SessionID: "c1", Event: "userpromptsubmit", Prompt: "hello there", At: sent.Add(time.Second)})
	CaptureHook(p, HookEvent{Harness: "claude", SessionID: "c1", Event: "userpromptsubmit", Prompt: "something else", At: sent.Add(4 * time.Second)})
	CaptureHook(p, HookEvent{Harness: "claude", SessionID: "c1", Event: "stop", Text: "answer to something else", At: sent.Add(8 * time.Second)})
	if _, ok := Replies(p, c.ID)[SourceHook]; ok {
		t.Fatal("the next prompt's turn was recorded as the reply")
	}
	// A print-mode run from the wrapper's shell isn't the wrapped agent.
	w := newSend(t, p, Party{Harness: "claude", Wrapper: "w9"}, sent)
	CaptureHook(p, HookEvent{Harness: "claude", SessionID: "x", Wrapper: "w9", Event: "stop", Text: "nested", Unattended: true, At: sent.Add(time.Second)})
	if _, ok := Replies(p, w.ID)[SourceHook]; ok {
		t.Fatal("a nested print-mode run was recorded")
	}
}

func TestPolicy(t *testing.T) {
	p := paths(t)
	pol, err := LoadPolicy(p)
	if err != nil || pol.On() {
		t.Fatalf("default policy: %+v %v", pol, err)
	}
	dir := t.TempDir()
	pol, err = UpdatePolicy(p, func(pol *Policy) error {
		pol.Allow, _ = scope.Add(pol.Allow, scope.Entry{Harness: "codex", Session: "0123456789"})
		pol.Allow, _ = scope.Add(pol.Allow, scope.Entry{Dir: dir})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !pol.Allows(&core.Job{Harness: "codex", SessionID: "0123456789"}) ||
		!pol.Allows(&core.Job{Harness: "claude", SessionID: "x", Cwd: filepath.Join(dir, "sub")}) ||
		pol.Allows(&core.Job{Harness: "claude", SessionID: "y", Cwd: t.TempDir()}) {
		t.Fatalf("Allows wrong for %+v", pol)
	}
	if _, err := UpdatePolicy(p, func(pol *Policy) error { pol.All, pol.Allow = false, nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(PolicyPath(p)); !os.IsNotExist(err) {
		t.Fatal("turning everything off left the file")
	}
}

func TestLimitReached(t *testing.T) {
	now := time.Now()
	a := Party{Harness: "claude", SessionID: "a"}
	b := Party{Harness: "codex", SessionID: "b"}
	c := Party{Harness: "codex", SessionID: "c"}
	var list []*Send
	for i := 0; i < PairLimit-1; i++ {
		from, to := a, b
		if i%2 == 1 {
			from, to = b, a // either way counts
		}
		list = append(list, &Send{From: &from, To: to, SentAt: now.Add(-time.Minute), State: StateSent})
	}
	// A person's messages and failed sends don't count.
	list = append(list, &Send{To: b, SentAt: now, State: StateSent}, &Send{From: &a, To: b, SentAt: now, State: StateFailed})
	if why := LimitReached(list, a, b, now); why != "" {
		t.Fatalf("limit reached early: %s", why)
	}
	list = append(list, &Send{From: &a, To: b, SentAt: now, State: StateSent})
	if why := LimitReached(list, a, b, now); why == "" {
		t.Fatal("pair limit not reached")
	}
	if why := LimitReached(list, a, b, now.Add(PairWindow+time.Minute)); why != "" {
		t.Fatalf("old messages still count: %s", why)
	}
	if why := LimitReached(list, c, a, now); why != "" {
		t.Fatalf("another pair is limited: %s", why)
	}
}

// An agent whose prompt hook reports each prompt: a turn is the message's
// only after that hook has shown the message. Before, a turn that ends is
// the one that was running when it was sent.
func TestCaptureHookArmsOnThePrompt(t *testing.T) {
	p := paths(t)
	sent := time.Now()
	msg := "Now reply with only the word: second"
	s := &Send{ID: NewID(), To: Party{Harness: "claude", SessionID: "abc"}, SentAt: sent, State: StateSent, Probe: MakeProbe(msg), ArmOnPrompt: true}
	Save(p, s)
	Watch(p, s)
	CaptureHook(p, HookEvent{Harness: "claude", SessionID: "abc", Event: "stop", Text: "a story", At: sent.Add(time.Second)})
	if _, ok := Replies(p, s.ID)[SourceHook]; ok {
		t.Fatal("the turn running before the message was recorded as its reply")
	}
	CaptureHook(p, HookEvent{Harness: "claude", SessionID: "abc", Event: "userpromptsubmit", Prompt: "something the user typed", At: sent.Add(2 * time.Second)})
	CaptureHook(p, HookEvent{Harness: "claude", SessionID: "abc", Event: "stop", Text: "their answer", At: sent.Add(3 * time.Second)})
	if _, ok := Replies(p, s.ID)[SourceHook]; ok {
		t.Fatal("another prompt's turn was recorded as its reply")
	}
	if n := CaptureHook(p, HookEvent{Harness: "claude", SessionID: "abc", Event: "userpromptsubmit", Prompt: msg, At: sent.Add(4 * time.Second)}); n != 1 {
		t.Fatal("the message's own prompt didn't arm it")
	}
	CaptureHook(p, HookEvent{Harness: "claude", SessionID: "abc", Event: "stop", Text: "second", At: sent.Add(5 * time.Second)})
	if r := Replies(p, s.ID)[SourceHook]; !r.Final || r.Text != "second" {
		t.Fatalf("reply = %+v", r)
	}
}

func TestResetDropsWhatAnAttemptRecorded(t *testing.T) {
	p := paths(t)
	s := newSend(t, p, Party{Harness: "claude", SessionID: "abc"}, time.Now())
	WriteReply(p, s.ID, Reply{Text: "x", Source: SourceHook, Final: true})
	WriteReply(p, s.ID, Reply{Text: "x", Source: SourceScreen, Final: true})
	Reset(p, s.ID)
	if len(Replies(p, s.ID)) != 0 {
		t.Fatal("replies kept")
	}
	if n := CaptureHook(p, HookEvent{Harness: "claude", SessionID: "abc", Event: "stop", Text: "y", At: time.Now()}); n != 0 {
		t.Fatal("still watched")
	}
	if _, err := Load(p, s.ID); err != nil {
		t.Fatal("the send itself was dropped")
	}
}

// Someone sent another prompt after the message: the reply ends where it
// starts.
func TestScreenReplyStopsAtTheNextPrompt(t *testing.T) {
	msg := "What is 2+2? Reply with one word."
	screen := strings.Join([]string{
		"❯ What is 2+2? Reply with one word.",
		"",
		"⏺ Four.",
		"  > a quoted line stays",
		"",
		"❯ and now something else",
		"",
		"⏺ Something else.",
		"",
		"────────",
		"❯ ",
		"────────",
	}, "\n")
	text, partial, ok := ScreenReply(screen, MakeProbe(msg), MakeTail(msg))
	if !ok || partial || text != "Four.\n> a quoted line stays" {
		t.Fatalf("got %q partial=%v ok=%v", text, partial, ok)
	}
}

// Seen in Claude Code 2.1.346 in the wrapper: a hint drawn at the bottom of
// the screen, far below the input box, once the reply was written.
func TestScreenReplyEndsAtTheTurnFooter(t *testing.T) {
	msg := "Reply with just the word: kiwi"
	screen := "❯ Reply with just the word: kiwi\n\n⏺ kiwi\n\n✻ Churned for 1s · done 8:15 PM\n" +
		strings.Repeat("\n", 33) + strings.Repeat(" ", 150) + "ctrl+y to paste deleted text"
	text, partial, ok := ScreenReply(screen, MakeProbe(msg), MakeTail(msg))
	if !ok || partial || text != "kiwi" {
		t.Fatalf("got %q partial=%v ok=%v", text, partial, ok)
	}
	// A reply line that only looks like a footer stays.
	screen = "› Summarise\n\n• * Finished for the day: the parser.\n  Worked for hours on it.\n\n─ Worked for 12s ──────\n\n› Ask Codex to do anything"
	text, _, ok = ScreenReply(screen, MakeProbe("Summarise"), MakeTail("Summarise"))
	if !ok || text != "* Finished for the day: the parser.\nWorked for hours on it." {
		t.Fatalf("got %q ok=%v", text, ok)
	}
}
