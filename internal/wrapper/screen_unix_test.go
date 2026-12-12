//go:build !windows

package wrapper

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/continuum-dev/continuum/internal/core"
)

// The wrapper starts agents through its own program's __pty-helper; in
// tests that program is the test binary.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "__pty-helper" && os.Args[2] == "--" {
		os.Exit(Helper(os.Args[3:]))
	}
	os.Exit(m.Run())
}

// runFake runs a shell script under the wrapper and returns the events it
// reported. If send is set, it waits for the initial limit frame, then delay.
func runFake(t *testing.T, script, send string, delay time.Duration) []core.Event {
	home := t.TempDir()
	t.Setenv("CONTINUUM_HOME", home)
	in, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer inW.Close()
	out, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	defer outW.Close()
	done := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(out)
		if send != "" {
			rendered, err := reader.ReadString('M')
			if err != nil || !strings.HasSuffix(rendered, "4:00 PM") {
				done <- fmt.Errorf("initial limit frame missing: %q (%v)", rendered, err)
				return
			}
			time.Sleep(delay)
			if _, err := inW.Write([]byte(send)); err != nil {
				done <- err
				return
			}
		}
		_, err := io.Copy(io.Discard, reader)
		done <- err
	}()
	if _, err := Run(Options{Harness: "opencode", Argv: []string{"/bin/sh", "-c", script}, Stdin: in, Stdout: outW}); err != nil {
		t.Fatal(err)
	}
	outW.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var evs []core.Event
	files, _ := filepath.Glob(filepath.Join(home, "spool", "*.json"))
	for _, f := range files {
		var e core.Event
		data, _ := os.ReadFile(f)
		if json.Unmarshal(data, &e) == nil {
			evs = append(evs, e)
		}
	}
	return evs
}

const drawLimit = `printf '\033[?1049h\033[2J\033[5;6HError: You'\''ve reached your usage limit. Your limit resets at 4:00 PM.\033[40;1H'; `

// opencode draws by moving the cursor and redraws its title many times
// after an error: the message is only whole on the rendered screen.
func TestLimitDrawnByCursorIsDetected(t *testing.T) {
	script := drawLimit + `i=0; while [ $i -lt 30 ]; do printf '\033[1;3HNew session %d\n' $i; i=$((i+1)); done; sleep 3`
	evs := runFake(t, script, "", 0)
	found := false
	for _, e := range evs {
		if e.Kind == core.KindUsageLimit && e.ResetAt.Hour() == 16 {
			found = true
		}
	}
	if !found {
		t.Fatalf("limit not detected: %+v", evs)
	}
}

// A limit message still on screen when the user sends a new prompt is
// history, not a new stall.
func TestLimitOnScreenBeforeAPromptIsStale(t *testing.T) {
	script := drawLimit + `i=0; while [ $i -lt 20 ]; do printf '\033[1;3HNew session %d' $i; sleep 0.1; i=$((i+1)); done; sleep 3`
	evs := runFake(t, script, "carry on\r", 0)
	for _, e := range evs {
		if e.Kind == core.KindUsageLimit {
			t.Fatalf("old message reported again: %+v", e)
		}
	}
}

func TestFreshLines(t *testing.T) {
	stale := map[string]int{"Error: limit": 1}
	if got := freshLines("a\nError: limit\nb", stale); got != "a\nb" {
		t.Fatalf("old copy kept: %q", got)
	}
	// Hit again after a resume: the second copy is new.
	if got := freshLines("a\nError: limit\nresume\nError:  limit\nb", stale); got != "a\nresume\nError:  limit\nb" {
		t.Fatalf("new copy dropped: %q", got)
	}
	// The old copy scrolled away: forgotten, so a later copy counts.
	freshLines("x\ny", stale)
	if stale["Error: limit"] != 0 {
		t.Fatalf("stale count kept: %v", stale)
	}
	if got := freshLines("Error: limit", stale); got != "Error: limit" {
		t.Fatalf("new copy after scroll dropped: %q", got)
	}
}

// The same limit shown again after a new prompt is a new stall, even with
// the old message still on screen above it.
func TestSameLimitAgainAfterAPromptIsNew(t *testing.T) {
	script := drawLimit + `sleep 4; printf '\033[7;6HError: You'\''ve reached your usage limit. Your limit resets at 4:00 PM.\033[40;1H'; sleep 3`
	evs := runFake(t, script, "carry on\r", 3*time.Second)
	n := 0
	for _, e := range evs {
		if e.Kind == core.KindUsageLimit {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d limit reports, want 2 (the first, and the same one again after the prompt): %+v", n, evs)
	}
}

// Agents without screen detection keep the stream-only behaviour.
func TestScreenDetectionIsPerAgent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONTINUUM_HOME", home)
	in, inW, _ := os.Pipe()
	defer inW.Close()
	devnull, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer devnull.Close()
	script := drawLimit + `i=0; while [ $i -lt 30 ]; do printf '\033[1;3HNew session %d\n' $i; i=$((i+1)); done; sleep 3`
	if _, err := Run(Options{Harness: "aider", Argv: []string{"/bin/sh", "-c", script}, Stdin: in, Stdout: devnull}); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(home, "spool", "*.json"))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var ev core.Event
		if json.Unmarshal(data, &ev) == nil && ev.Kind != core.KindWrapperStart && ev.Kind != core.KindWrapperExit {
			t.Fatalf("aider reported from the rendered screen: %+v", ev)
		}
	}
}

// A menu a full-screen program draws by moving the cursor is open on the
// rendered screen: nothing is typed into it.
func TestMenuDrawnByCursorBlocksTyping(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONTINUUM_HOME", home)
	in, inW, _ := os.Pipe()
	defer inW.Close()
	devnull, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer devnull.Close()
	// The question and its options drawn cell by cell, bottom up, then a
	// title redrawn many times (the stream's tail holds only the title).
	script := `printf '\033[?1049h\033[2J\033[12;3HSkip\033[11;3HRun it\033[10;10Hwant to run this command\033[10;3HDo you'; ` +
		`i=0; while [ $i -lt 40 ]; do printf '\033[1;3HNew session %d\n' $i; i=$((i+1)); done; sleep 4`
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(Options{Harness: "opencode", Argv: []string{"/bin/sh", "-c", script}, Stdin: in, Stdout: devnull})
	}()
	var inbox string
	for i := 0; i < 50 && inbox == ""; i++ {
		time.Sleep(50 * time.Millisecond)
		m, _ := filepath.Glob(filepath.Join(home, "wrappers", "*", "inbox"))
		if len(m) == 1 {
			inbox = m[0]
		}
	}
	if inbox == "" {
		t.Fatal("no wrapper inbox")
	}
	time.Sleep(1500 * time.Millisecond)
	os.WriteFile(filepath.Join(inbox, "r1.json"), []byte(`{"id":"r1","text":"continue"}`), 0o600)
	for i := 0; i < 40; i++ {
		if _, err := os.Stat(filepath.Join(inbox, "r1.rejected")); err == nil {
			<-done
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	<-done
	t.Fatal("typed into an open menu")
}

// A non-screen-detection agent (like Antigravity CLI) must not re-report the
// same limit on a later redraw, but must report a new limit after Enter.
func TestWrapperDedupAcrossRedrawsAndResetOnEnter(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONTINUUM_HOME", home)
	in, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer inW.Close()
	devnull, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer devnull.Close()

	// 1. Print limit #1, settle (2.2s), redraw with different spinner (still same limit), settle (3.0s).
	// 2. Receive Enter once the redraw has had time to settle, then print same limit line again and settle.
	script := `printf '⣾\n⚠ Individual quota reached. Resets in 46m8s.\nError ID: e-1\n'; sleep 2.2; ` +
		`printf '⣯\n⚠ Individual quota reached. Resets in 46m8s.\nError ID: e-1\n'; sleep 3.5; ` +
		`printf '⚠ Individual quota reached. Resets in 46m8s.\nError ID: e-1\n'; sleep 2.2`
	go func() {
		// Wait for the first usage_limit event to be spooled, then let the
		// redraw at 2.2s also settle (1.5s + tick margin) before sending Enter.
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			files, _ := filepath.Glob(filepath.Join(home, "spool", "*.json"))
			for _, f := range files {
				if data, err := os.ReadFile(f); err == nil {
					var ev core.Event
					if json.Unmarshal(data, &ev) == nil && ev.Kind == core.KindUsageLimit {
						time.Sleep(3200 * time.Millisecond)
						_, _ = inW.Write([]byte("retry\r"))
						return
					}
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		_, _ = inW.Write([]byte("retry\r"))
	}()
	if _, err := Run(Options{Harness: "antigravity", Argv: []string{"/bin/sh", "-c", script}, Stdin: in, Stdout: devnull}); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(home, "spool", "*.json"))
	limits := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var ev core.Event
		if json.Unmarshal(data, &ev) == nil && ev.Kind == core.KindUsageLimit {
			limits++
		}
	}
	if limits != 2 {
		t.Fatalf("got %d usage_limit events, want 2 (1 initial, 0 for redraw, 1 after Enter)", limits)
	}
}

// fakeLineEditorScript is a tiny python3 raw-mode TUI that supports cursor
// movement (\x1b[D/\x1b[C), Ctrl+A/E/U/K, Backspace, Up-arrow recall, and
// Enter submission, recording submitted lines and final unsubmitted draft.
const fakeLineEditorScript = `
import os, sys, tty, termios, select, time

out_path = sys.argv[1]
recalled = sys.argv[2]
clear_delay = float(sys.argv[3])
draw_delay = float(sys.argv[4]) if len(sys.argv) > 4 else 0
fd = sys.stdin.fileno()
old = termios.tcgetattr(fd)
tty.setraw(fd)
buf = []
cur = 0
submitted = []
in_paste = False

sys.stdout.write("\x1b[?2004h")

def render():
    sys.stdout.write("\x1b[H\x1b[J> " + "".join(buf).replace("\n", "\r\n  "))
    sys.stdout.flush()

render()
with open(out_path + ".ready", "x"):
    pass
try:
    while True:
        r, _, _ = select.select([fd], [], [], 0.01 if clear_delay and not buf else 0.2)
        if not r:
            if clear_delay and not buf:
                # A TUI can keep redrawing its status even with an empty prompt.
                render()
            continue
        ch = os.read(fd, 4096)
        if not ch:
            break
        i = 0
        while i < len(ch):
            b = ch[i]
            if ch[i:i+6] == b"\x1b[200~":
                in_paste = True
                i += 6; continue
            if ch[i:i+6] == b"\x1b[201~":
                in_paste = False
                render()
                i += 6; continue
            if in_paste:
                buf.insert(cur, chr(b)); cur += 1; i += 1; continue
            if b == 0x1b:
                if ch[i:i+3] == b"\x1b[D":
                    if cur > 0: cur -= 1
                    i += 3; continue
                if ch[i:i+3] == b"\x1b[C":
                    if cur < len(buf): cur += 1
                    i += 3; continue
                if ch[i:i+3] == b"\x1b[A":
                    buf = list(recalled)
                    cur = len(buf)
                    render()
                    i += 3; continue
                i += 1; continue
            if b == 10:
                buf.insert(cur, "\n"); cur += 1; render()
                i += 1; continue
            if b == 13 and cur > 0 and buf[cur-1] == chr(92):
                buf.insert(cur, "\n"); cur += 1; render()
                i += 1; continue
            if b == 13:
                line = "".join(buf)
                submitted.append(line)
                buf = []
                cur = 0
                render()
                i += 1; continue
            if b == 1: # Ctrl+A
                cur = 0; i += 1; continue
            if b == 5: # Ctrl+E
                cur = len(buf); i += 1; continue
            if b == 21: # Ctrl+U
                buf = buf[cur:]; cur = 0; render(); i += 1; continue
            if b == 11: # Ctrl+K
                buf = buf[:cur]; render(); i += 1; continue
            if b in (127, 8):
                if cur > 0:
                    del buf[cur-1]; cur -= 1
                    if not buf and clear_delay:
                        time.sleep(clear_delay)
                    render()
                i += 1; continue
            if b == 4: # Ctrl+D exit sentinel
                raise EOFError()
            if b >= 32:
                buf.insert(cur, chr(b)); cur += 1
                if draw_delay and submitted: # the restore, not the user's typing
                    time.sleep(draw_delay)
                render()
            i += 1
except EOFError:
    pass
finally:
    termios.tcsetattr(fd, termios.TCSADRAIN, old)
    with open(out_path, "w") as f:
        for s in submitted:
            f.write("SUBMIT:" + s + "\n")
        f.write("DRAFT:" + "".join(buf) + "\n")
`

func runDraftScenario(t *testing.T, mode string, userInput []byte, recalled, duringDelivery string, clearDelay time.Duration) string {
	t.Helper()
	out, _ := runDraftScript(t, "antigravity", fakeLineEditorScript, []string{recalled, fmt.Sprint(clearDelay.Seconds())}, mode, userInput, duringDelivery)
	return out
}

// runDraftScript wraps a fake editor, types userInput into it and delivers a
// resume. It returns what the editor recorded and the note the wrapper left for
// the daemon, if the delivery did not go through.
func runDraftScript(t *testing.T, harness, script string, args []string, mode string, userInput []byte, duringDelivery string, then ...string) (recorded, note string) {
	t.Helper()
	oldClear, oldSubmit, oldRestore := draftClearDelay, draftSubmitDelay, draftRestoreDelay
	draftClearDelay, draftSubmitDelay, draftRestoreDelay = 40*time.Millisecond, 120*time.Millisecond, 120*time.Millisecond
	t.Cleanup(func() {
		draftClearDelay, draftSubmitDelay, draftRestoreDelay = oldClear, oldSubmit, oldRestore
	})

	home := t.TempDir()
	t.Setenv("CONTINUUM_HOME", home)
	outFile := filepath.Join(t.TempDir(), "editor.out")
	in, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer inW.Close()
	devnull, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer devnull.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = Run(Options{
			Harness: harness,
			Argv:    append([]string{"python3", "-c", script, outFile}, args...),
			Stdin:   in,
			Stdout:  devnull,
		})
	}()

	var inbox string
	// setraw flushes any input queued before it runs. The wrapper inbox can
	// already exist while Python is still starting on a busy runner.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(outFile + ".ready"); err == nil {
			if m, _ := filepath.Glob(filepath.Join(home, "wrappers", "*", "inbox")); len(m) == 1 {
				inbox = m[0]
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if inbox == "" {
		t.Fatal("timed out waiting for the wrapper inbox and raw-mode editor")
	}
	if _, err := inW.Write(userInput); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)

	// Each further input in then is typed once the delivery before it is
	// over, and followed by another delivery.
	for n, input := range append([]string{""}, then...) {
		if input != "" {
			if _, err := inW.WriteString(input); err != nil {
				t.Fatal(err)
			}
			time.Sleep(250 * time.Millisecond)
		}
		id := fmt.Sprintf("r%d", n+1)
		reqData, _ := json.Marshal(map[string]string{
			"id":         id,
			"text":       "Continue.",
			"draft_mode": mode,
		})
		reqPath := filepath.Join(inbox, id+".json")
		if err := os.WriteFile(reqPath, reqData, 0o600); err != nil {
			t.Fatal(err)
		}
		if duringDelivery != "" && n == 0 {
			for i := 0; i < 150; i++ {
				if _, err := os.Stat(reqPath + ".inflight"); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if _, err := inW.WriteString(duringDelivery); err != nil {
				t.Fatal(err)
			}
		}
		// Wait until the wrapper finishes delivering the claimed request.
		for i := 0; i < 60; i++ {
			_, pending := os.Stat(reqPath)
			_, claimed := os.Stat(reqPath + ".inflight")
			if os.IsNotExist(pending) && os.IsNotExist(claimed) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		for _, suffix := range []string{".rejected", ".unconfirmed"} {
			if data, err := os.ReadFile(filepath.Join(inbox, id+suffix)); err == nil {
				note += string(data)
			}
		}
	}
	_, _ = inW.Write([]byte{0x04}) // Ctrl+D exits fake editor
	<-done

	data, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read editor output: %v", err)
	}
	return string(data), note
}

func TestWrapperDraftRestoreMode(t *testing.T) {
	// Cursor sits right in the middle of "banked": "when click on bank|ed reset"
	input := append([]byte("when click on baned reset"), []byte("\x1b[D\x1b[D\x1b[D\x1b[D\x1b[D\x1b[D\x1b[D\x1b[Dk")...)
	got := runDraftScenario(t, core.DraftRestore, input, "", "", 0)
	want := "SUBMIT:Continue.\nDRAFT:when click on banked reset\n"
	if got != want {
		t.Fatalf("restore mode mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestWrapperDraftRestoreWaitsForSlowClear(t *testing.T) {
	got := runDraftScenario(t, core.DraftRestore, []byte("original draft"), "", "", 250*time.Millisecond)
	if want := "SUBMIT:Continue.\nDRAFT:original draft\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// An editor that draws each character as it takes it in has not shown the
// whole restored draft by the first look at the screen. (It is slow only
// after the resume: the draft itself must be on screen when the resume comes.)
func TestWrapperDraftRestoreWaitsForSlowDraw(t *testing.T) {
	got, note := runDraftScript(t, "antigravity", fakeLineEditorScript, []string{"", "0", "0.01"}, core.DraftRestore, []byte("original draft"), "")
	if want := "SUBMIT:Continue.\nDRAFT:original draft\n"; got != want || note != "" {
		t.Fatalf("got %q with note %q, want %q delivered", got, note, want)
	}
}

func TestWrapperDraftSubmitMode(t *testing.T) {
	input := append([]byte("when click on baned reset"), []byte("\x1b[D\x1b[D\x1b[D\x1b[D\x1b[D\x1b[D\x1b[D\x1b[Dk")...)
	got := runDraftScenario(t, core.DraftSubmit, input, "", "", 0)
	want := "SUBMIT:when click on banked reset\nSUBMIT:Continue.\nDRAFT:\n"
	if got != want {
		t.Fatalf("submit mode mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestWrapperDraftUncertainFallsBackToScreen(t *testing.T) {
	// User pressed Up arrow to recall a draft from agent history.
	got := runDraftScenario(t, core.DraftRestore, []byte("\x1b[A"), "recalled draft prompt", "", 0)
	want := "SUBMIT:Continue.\nDRAFT:recalled draft prompt\n"
	if got != want {
		t.Fatalf("screen fallback restore mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestWrapperMultilineDraftAndConcurrentTyping(t *testing.T) {
	got := runDraftScenario(t, core.DraftRestore, []byte("\x1b[200~first line\nsecond line\x1b[201~"), "", "!", 0)
	if want := "SUBMIT:Continue.\nDRAFT:first line\nsecond line!\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestWrapperSubmitStopsWhenEnterKeepsDraftOpen(t *testing.T) {
	got := runDraftScenario(t, core.DraftSubmit, []byte("draft\\"), "", "", 0)
	if want := "DRAFT:draft\\\n\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// fakeTranscriptScript is a python3 raw-mode TUI that echoes each sent message
// in its transcript behind the input box's marker, as Codex and Claude Code
// do, and draws its own input box without one: what the screen model is left
// with when the box was drawn while the model was the wrong size. argv[2]
// hides the terminal cursor when it is "hidden".
const fakeTranscriptScript = `
import os, sys, tty, termios

out_path = sys.argv[1]
fd = sys.stdin.fileno()
old = termios.tcgetattr(fd)
tty.setraw(fd)
buf = []
submitted = []

if sys.argv[2] == "hidden":
    sys.stdout.write("\x1b[?25l")

def render():
    out = "\x1b[H\x1b[J"
    for line in submitted:
        out += "\u203a " + line + "\r\n\r\n\u25a0 The request failed.\r\n\r\n"
    sys.stdout.write(out + "  " + "".join(buf))
    sys.stdout.flush()

render()
with open(out_path + ".ready", "x"):
    pass
try:
    while True:
        for b in os.read(fd, 4096):
            if b == 4: # Ctrl+D exit sentinel
                raise EOFError()
            if b == 13:
                if buf:
                    submitted.append("".join(buf))
                buf = []
            elif b in (127, 8):
                buf = buf[:-1]
            elif b >= 32:
                buf.append(chr(b))
            render()
except EOFError:
    pass
finally:
    termios.tcsetattr(fd, termios.TCSADRAIN, old)
    with open(out_path, "w") as f:
        for s in submitted:
            f.write("SUBMIT:" + s + "\n")
        f.write("DRAFT:" + "".join(buf) + "\n")
`

// A message the user already sent is on screen behind the same marker as the
// input box. With the box itself unrecognisable, it must not be taken for an
// unsent draft: clearing it cannot work, and the resume failed over an input
// box that was empty all along.
func TestWrapperSentMessageIsNotADraft(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"sent", "keep an eye on the site\r"},
		{"then Enter on the empty box", "keep an eye on the site\r\r"},
	} {
		got, note := runDraftScript(t, "codex", fakeTranscriptScript, []string{"shown"}, core.DraftRestore, []byte(tc.input), "")
		if want := "SUBMIT:keep an eye on the site\nSUBMIT:Continue.\nDRAFT:\n"; got != want || note != "" {
			t.Errorf("%s: got %q with note %q, want %q delivered", tc.name, got, note, want)
		}
	}
}

// The resume Continuum typed is a sent message too: once the user touches the
// keyboard, it is the one on screen behind the marker.
func TestWrapperDeliveredResumeIsNotADraft(t *testing.T) {
	got, note := runDraftScript(t, "codex", fakeTranscriptScript, []string{"shown"}, core.DraftRestore, []byte("keep an eye on the site\r"), "", "x\x7f")
	if want := "SUBMIT:keep an eye on the site\nSUBMIT:Continue.\nSUBMIT:Continue.\nDRAFT:\n"; got != want || note != "" {
		t.Fatalf("got %q with note %q, want %q delivered", got, note, want)
	}
}

// A real draft that repeats the last message is checked against the input
// box, not against that message in the transcript: with the box missing from
// the model, nothing is typed and the draft stays.
func TestWrapperDraftRepeatingTheSentMessageIsKept(t *testing.T) {
	got, note := runDraftScript(t, "codex", fakeTranscriptScript, []string{"shown"}, core.DraftRestore, []byte("continue\rcontinue"), "")
	if want := "SUBMIT:continue\nDRAFT:continue\n"; got != want || !strings.Contains(note, "could not verify the existing input against the prompt") {
		t.Fatalf("got %q with note %q, want %q and a refusal", got, note, want)
	}
}

// Text behind a prompt marker stays protected unless every sign agrees: no
// cursor to go by, no record of what was sent (Up was pressed before Enter),
// or an agent whose cursor is not known to stay in its input box.
func TestWrapperScreenDraftStaysProtected(t *testing.T) {
	for _, tc := range []struct{ name, harness, cursor, input, sent string }{
		{"hidden cursor", "codex", "hidden", "keep an eye on the site\r", "keep an eye on the site"},
		{"unknown sent text", "codex", "shown", "\x1b[Akeep\r", "[Akeep"},
		{"agent not known to keep its cursor in the box", "antigravity", "shown", "keep an eye on the site\r", "keep an eye on the site"},
	} {
		got, note := runDraftScript(t, tc.harness, fakeTranscriptScript, []string{tc.cursor}, core.DraftRestore, []byte(tc.input), "")
		if want := "SUBMIT:" + tc.sent + "\nDRAFT:\n"; got != want || !strings.Contains(note, "could not confirm that the existing input was cleared") {
			t.Errorf("%s: got %q with note %q, want %q and an unconfirmed clear", tc.name, got, note, want)
		}
	}
}

// After keys that let the agent change its input box, a sent message on screen
// says nothing about what the box holds: refuse without typing, so the daemon
// can use another route or retry.
func TestWrapperSentMessageIsNotReadAsAnUncertainDraft(t *testing.T) {
	got, note := runDraftScript(t, "codex", fakeTranscriptScript, []string{"shown"}, core.DraftRestore, []byte("keep an eye on the site\r\t"), "")
	if want := "SUBMIT:keep an eye on the site\nDRAFT:\n"; got != want || !strings.Contains(note, "could not read the existing input safely") {
		t.Fatalf("got %q with note %q, want %q and a refusal", got, note, want)
	}
}

// The agent's terminal follows the user's: the size reaches the agent through
// the same callback that resizes the screen model.
func TestWrapperResizesTheAgentWithTheTerminal(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	defer ptmx.Close()
	defer tty.Close()
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 100, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, ptmx) }()

	t.Setenv("CONTINUUM_HOME", t.TempDir())
	outFile := filepath.Join(t.TempDir(), "size.out")
	const script = `
import os, signal, sys

out_path = sys.argv[1]

def report(*_):
    size = os.get_terminal_size()
    with open(out_path + ".tmp", "w") as f:
        f.write("%d %d" % (size.columns, size.lines))
    os.replace(out_path + ".tmp", out_path)

signal.signal(signal.SIGWINCH, report)
report()
sys.stdin.read()
`
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = Run(Options{Harness: "antigravity", Argv: []string{"python3", "-c", script, outFile}, Stdin: tty, Stdout: tty})
	}()
	waitSize := func(want string) {
		t.Helper()
		var got []byte
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if got, _ = os.ReadFile(outFile); string(got) == want {
				return
			}
		}
		t.Fatalf("agent's terminal is %q, want %q", got, want)
	}
	waitSize("100 30")
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 216, Rows: 60}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatal(err)
	}
	waitSize("216 60")
	_, _ = ptmx.Write([]byte{0x04}) // end of input: the agent exits
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the wrapper did not exit")
	}
}

// The screen model follows the terminal too. The agent draws its input box
// ten rows above a footer on the last row: in a model left at the old, shorter
// size both land on its last row, the footer over the box, and the draft could
// not be checked against the screen.
func TestWrapperScreenModelFollowsTheTerminal(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	defer ptmx.Close()
	defer tty.Close()
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 60, Rows: 8}); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, ptmx) }()

	home := t.TempDir()
	t.Setenv("CONTINUUM_HOME", home)
	outFile := filepath.Join(t.TempDir(), "editor.out")
	const script = `
import os, signal, sys, tty, termios

out_path = sys.argv[1]
fd = sys.stdin.fileno()
old = termios.tcgetattr(fd)
tty.setraw(fd)
buf = []
submitted = []

def render(*_):
    rows = os.get_terminal_size().lines
    sys.stdout.write("\x1b[H\x1b[J\x1b[%d;1H> %s\x1b[%d;1Hrows %d" % (max(1, rows - 10), "".join(buf), rows, rows))
    sys.stdout.flush()
    with open(out_path + ".rows.tmp", "w") as f:
        f.write(str(rows))
    os.replace(out_path + ".rows.tmp", out_path + ".rows")

signal.signal(signal.SIGWINCH, render)
render()
try:
    while True:
        data = os.read(fd, 4096)
        i = 0
        while i < len(data):
            b = data[i]
            i += 1
            if b == 4: # Ctrl+D exit sentinel
                raise EOFError()
            if b == 0x1b: # an arrow key: the cursor is always at the end here
                i += 2
            elif b == 13:
                submitted.append("".join(buf))
                buf = []
            elif b in (127, 8):
                buf = buf[:-1]
            elif b >= 32:
                buf.append(chr(b))
        render()
except EOFError:
    pass
finally:
    termios.tcsetattr(fd, termios.TCSADRAIN, old)
    with open(out_path, "w") as f:
        for s in submitted:
            f.write("SUBMIT:" + s + "\n")
        f.write("DRAFT:" + "".join(buf) + "\n")
`
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = Run(Options{Harness: "antigravity", Argv: []string{"python3", "-c", script, outFile}, Stdin: tty, Stdout: tty})
	}()
	waitRows := func(want string) {
		t.Helper()
		var got []byte
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if got, _ = os.ReadFile(outFile + ".rows"); string(got) == want {
				return
			}
		}
		t.Fatalf("agent's terminal has %q rows, want %q", got, want)
	}
	waitRows("8")
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 100, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatal(err)
	}
	waitRows("30")
	if _, err := ptmx.WriteString("draft"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)

	inboxes, _ := filepath.Glob(filepath.Join(home, "wrappers", "*", "inbox"))
	if len(inboxes) != 1 {
		t.Fatalf("found %d wrapper inboxes, want 1", len(inboxes))
	}
	reqPath := filepath.Join(inboxes[0], "r1.json")
	if err := os.WriteFile(reqPath, []byte(`{"id":"r1","text":"Continue.","draft_mode":"restore"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		_, pending := os.Stat(reqPath)
		_, claimed := os.Stat(reqPath + ".inflight")
		if os.IsNotExist(pending) && os.IsNotExist(claimed) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	var note string
	for _, suffix := range []string{".rejected", ".unconfirmed"} {
		if data, err := os.ReadFile(filepath.Join(inboxes[0], "r1"+suffix)); err == nil {
			note = string(data)
		}
	}
	_, _ = ptmx.Write([]byte{0x04})
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the wrapper did not exit")
	}
	got, _ := os.ReadFile(outFile)
	if want := "SUBMIT:Continue.\nDRAFT:draft\n"; string(got) != want || note != "" {
		t.Fatalf("got %q with note %q, want %q delivered", got, note, want)
	}
}
