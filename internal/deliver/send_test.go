package deliver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"

	"github.com/continuum-dev/continuum/internal/live"
	"github.com/continuum-dev/continuum/internal/mux"
	"github.com/continuum-dev/continuum/internal/rules"
)

func sendDeliver(t *testing.T, st *live.State) (Result, error) {
	t.Helper()
	old := PaneSettle
	PaneSettle = 10 * time.Millisecond
	t.Cleanup(func() { PaneSettle = old })
	r, _ := rules.Load("")
	o := Options{Rules: r, Prompt: "What is 2+2?", Strategies: []string{"multiplexer"}, Live: st, Send: &SendOptions{ID: "abcd1234"}}
	j := paneJob(100)
	j.Kind = KindSend
	return Deliver(o, j)
}

// A message is typed into an agent's pane only while it waits for a prompt.
func TestSendTypesOnlyIntoAnIdlePane(t *testing.T) {
	agent := fakeProc{pid: 100, name: "claude", pane: "%3", state: "S+"}
	sent := fakePane(t, claudeIdle, "claude", agent)
	if res, err := sendDeliver(t, nil); err != nil || res.Via != "tmux" || len(*sent) == 0 {
		t.Fatalf("idle pane: res=%+v err=%v sent=%q", res, err, *sent)
	}

	working := "⏺ Reading files…\n\n✻ Cogitating… (12s · esc to interrupt)\n" + claudeIdle
	sent = fakePane(t, working, "claude", agent)
	if _, err := sendDeliver(t, nil); !errors.Is(err, ErrBusy) || len(*sent) != 0 {
		t.Fatalf("working pane: err=%v sent=%q", err, *sent)
	}

	// The screen still changing (a reply being written) is busy too.
	sent = fakePane(t, claudeIdle, "claude", agent)
	n := 0
	prev := mux.Runner
	mux.Runner = func(d time.Duration, name string, argv ...string) (string, error) {
		if strings.Contains(strings.Join(argv, " "), "capture-pane") {
			n++
			return strings.Repeat("token ", n) + "\n" + claudeIdle, nil
		}
		return prev(d, name, argv...)
	}
	if _, err := sendDeliver(t, nil); !errors.Is(err, ErrBusy) || len(*sent) != 0 {
		t.Fatalf("changing pane: err=%v sent=%q", err, *sent)
	}
}

// Whatever is in the input box would run together with the message: a
// draft the person is writing, or a menu typed over the box. The agent's
// own placeholder ("Try ...", "Ask Codex to do anything") is empty.
func TestSendLeavesADraftAlone(t *testing.T) {
	agent := fakeProc{pid: 100, name: "claude", pane: "%3", state: "S+"}
	draft := strings.Replace(claudeIdle, "│ >        │", "│ > half a │", 1)
	if draft == claudeIdle {
		t.Fatal("the test's idle screen changed: update the draft")
	}
	sent := fakePane(t, draft, "claude", agent)
	if _, err := sendDeliver(t, nil); !errors.Is(err, ErrInputInUse) || !strings.Contains(err.Error(), "half a") || len(*sent) != 0 {
		t.Fatalf("draft: err=%v sent=%q", err, *sent)
	}
	hint := strings.Replace(claudeIdle, "│ >        │", "│ > Try \"write a test\" │", 1)
	sent = fakePane(t, hint, "claude", agent)
	if _, err := sendDeliver(t, nil); err != nil || len(*sent) == 0 {
		t.Fatalf("placeholder: err=%v sent=%q", err, *sent)
	}
	menu := "Select model\n ❯ 3. Haiku   Fastest\n   4. Opus\n Enter to confirm · Esc to exit\n"
	sent = fakePane(t, menu, "claude", agent)
	if _, err := sendDeliver(t, nil); !errors.Is(err, ErrInputInUse) || len(*sent) != 0 {
		t.Fatalf("menu: err=%v sent=%q", err, *sent)
	}
}

// A resume ignores the working indicator (the limit already ended the turn);
// a message waits for it.
func TestResumeIsNotHeldByTheBusyCheck(t *testing.T) {
	working := "✻ Cogitating… (12s · esc to interrupt)\n" + claudeIdle
	sent := fakePane(t, working, "claude", fakeProc{pid: 100, name: "claude", pane: "%3", state: "S+"})
	if _, err := paneDeliver(t, paneJob(100), nil); err != nil || len(*sent) == 0 {
		t.Fatalf("resume: err=%v sent=%q", err, *sent)
	}
}

func TestBusyPatterns(t *testing.T) {
	r, err := rules.Load("")
	if err != nil {
		t.Fatal(err)
	}
	for screen, want := range map[string]bool{
		"✻ Cogitating… (12s · ↑ 1.2k tokens · esc to interrupt)\n> ":                         true,
		"• Working (3s • Esc to interrupt)\n› ":                                              true,
		"  ⠋ Thinking (esc to cancel, 4s)\n> ":                                               true,
		"Generating… ctrl+c to stop\n":                                                       true,
		"> \n  ? for shortcuts\n":                                                            false,
		"Press esc to interrupt at any time.\n" + strings.Repeat("output line\n", 10) + "> ": false, // far above the prompt
	} {
		if got := r.Busy(r.Harness("claude"), screen) != ""; got != want {
			t.Errorf("Busy(%q) = %v, want %v", screen, got, want)
		}
	}
}

// fakeWrapper is a running wrapper's inbox: handle gets each request and
// returns the note to leave for it ("" when typed, or ".rejected:why").
func fakeWrapper(t *testing.T, p core.Paths, id string, handle func(Request) string) {
	t.Helper()
	inbox := filepath.Join(WrapperDir(p, id), "inbox")
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(WrapperDir(p, id), "pid"), []byte(fmt.Sprint(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			files, _ := filepath.Glob(filepath.Join(inbox, "*.json"))
			for _, f := range files {
				data, err := os.ReadFile(f)
				var req Request
				if err != nil || json.Unmarshal(data, &req) != nil {
					continue
				}
				note := handle(req)
				if suffix, why, ok := strings.Cut(note, ":"); ok {
					_ = os.WriteFile(filepath.Join(inbox, req.ID+suffix), []byte(why), 0o600)
				}
				_ = os.Remove(f)
			}
		}
	}()
}

// In the wrapper, a message never sends the person's draft for them, and a
// menu holds the message as for a turn.
func TestSendThroughTheWrapper(t *testing.T) {
	r, _ := rules.Load("")
	dir := t.TempDir()
	p := core.Paths{Wrappers: filepath.Join(dir, "wrappers")}
	reqs := make(chan Request, 4)
	var menu atomic.Bool
	fakeWrapper(t, p, "w1", func(req Request) string {
		reqs <- req
		if menu.Load() {
			return `.rejected:a menu or prompt is open ("❯ 3. Haiku"); not typing into it`
		}
		return ""
	})
	o := Options{Rules: r, Paths: p, Config: core.Config{DraftHandling: core.DraftSubmit}, Prompt: "hello",
		Strategies: []string{"wrapper"}, Send: &SendOptions{ID: "s1", Head: "hello", Tail: "hello"}}
	j := &core.Job{Harness: "claude", Kind: "send", Location: &core.Location{Kind: "wrapper", Target: "w1"}}
	if res, err := Deliver(o, j); err != nil || res.Via != "wrapper" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if got := <-reqs; got.Kind != KindSend || got.SendID != "s1" || got.DraftMode != core.DraftRestore {
		t.Fatalf("request %+v", got)
	}
	menu.Store(true)
	if _, err := Deliver(o, j); !errors.Is(err, ErrInputInUse) || !strings.Contains(err.Error(), "Haiku") {
		t.Fatalf("menu: %v", err)
	}
}
