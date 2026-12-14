package hooks

import (
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/sends"
)

func waitingSend(t *testing.T, to sends.Party) (core.Paths, *sends.Send) {
	t.Helper()
	t.Setenv("CONTINUUM_HOME", t.TempDir())
	p := core.GetPaths()
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	s := &sends.Send{ID: sends.NewID(), To: to, SentAt: time.Now().Add(-time.Second), State: sends.StateSent}
	if err := sends.Save(p, s); err != nil {
		t.Fatal(err)
	}
	if err := sends.Watch(p, s); err != nil {
		t.Fatal(err)
	}
	return p, s
}

// The Stop hook of a session that was sent a message records its reply,
// whatever else the hook does with the event.
func TestStopHookRecordsTheReplyToAMessage(t *testing.T) {
	p, s := waitingSend(t, sends.Party{Harness: "claude", SessionID: "sess-1"})
	Handle("claude", strings.NewReader(`{"hook_event_name":"Stop","session_id":"sess-1","cwd":"/tmp","last_assistant_message":"Four."}`), nil)
	r, ok := sends.Replies(p, s.ID)[sends.SourceHook]
	if !ok || !r.Final || r.Text != "Four." {
		t.Fatalf("reply = %+v %v", r, ok)
	}
}

// A message to a closed session runs it in print mode, which Continuum's
// hook otherwise ignores: the reply is still recorded.
func TestPrintModeStopHookRecordsTheReply(t *testing.T) {
	p, s := waitingSend(t, sends.Party{Harness: "claude", SessionID: "sess-2"})
	Handle("claude", strings.NewReader(`{"hook_event_name":"Stop","session_id":"sess-2","cwd":"/tmp","last_assistant_message":"Done."}`),
		[]string{"CLAUDE_CODE_ENTRYPOINT=sdk-cli"})
	if r := sends.Replies(p, s.ID)[sends.SourceHook]; r.Text != "Done." {
		t.Fatalf("reply = %+v", r)
	}
}

func TestStopFailureHookRecordsTheError(t *testing.T) {
	p, s := waitingSend(t, sends.Party{Harness: "claude", SessionID: "sess-3"})
	Handle("claude", strings.NewReader(`{"hook_event_name":"StopFailure","session_id":"sess-3","cwd":"/tmp","error":"rate_limit","error_details":"You've hit your session limit · resets 4pm"}`), nil)
	r := sends.Replies(p, s.ID)[sends.SourceHook]
	if !r.Final || !strings.Contains(r.Error, "session limit") || r.Kind != core.KindUsageLimit {
		t.Fatalf("reply = %+v", r)
	}
}

func TestCursorHooksRecordTheReply(t *testing.T) {
	p, s := waitingSend(t, sends.Party{Harness: "cursor", SessionID: "conv-1"})
	Handle("cursor", strings.NewReader(`{"hook_event_name":"afterAgentResponse","conversation_id":"conv-1","text":"Four."}`), nil)
	if r := sends.Replies(p, s.ID)[sends.SourceHook]; r.Final || r.Text != "Four." {
		t.Fatalf("after the response: %+v", r)
	}
	Handle("cursor", strings.NewReader(`{"hook_event_name":"stop","conversation_id":"conv-1","status":"completed"}`), nil)
	if r := sends.Replies(p, s.ID)[sends.SourceHook]; !r.Final || r.Text != "Four." {
		t.Fatalf("after stop: %+v", r)
	}
}

// A hook in Continuum's wrapper, for an agent whose session id the message
// didn't know, is matched by the wrapper.
func TestWrapperStopHookRecordsTheReply(t *testing.T) {
	p, s := waitingSend(t, sends.Party{Harness: "grok", Wrapper: "w42"})
	Handle("grok", strings.NewReader(`{"hook_event_name":"Stop","session_id":"g-1","cwd":"/tmp","last_assistant_message":"Hi."}`), []string{"CONTINUUM_WRAPPER_ID=w42"})
	if r := sends.Replies(p, s.ID)[sends.SourceHook]; r.Text != "Hi." {
		t.Fatalf("reply = %+v", r)
	}
}

func TestPromptHookArmsTheMessage(t *testing.T) {
	p, s := waitingSend(t, sends.Party{Harness: "claude", SessionID: "sess-4"})
	s.ArmOnPrompt, s.Probe = true, sends.MakeProbe("What is 17 times 3?")
	sends.Watch(p, s)
	Handle("claude", strings.NewReader(`{"hook_event_name":"Stop","session_id":"sess-4","cwd":"/tmp","last_assistant_message":"earlier turn"}`), nil)
	Handle("claude", strings.NewReader(`{"hook_event_name":"UserPromptSubmit","session_id":"sess-4","cwd":"/tmp","prompt":"What is 17 times 3?"}`), nil)
	Handle("claude", strings.NewReader(`{"hook_event_name":"Stop","session_id":"sess-4","cwd":"/tmp","last_assistant_message":"51"}`), nil)
	if r := sends.Replies(p, s.ID)[sends.SourceHook]; r.Text != "51" {
		t.Fatalf("reply = %+v", r)
	}
}
