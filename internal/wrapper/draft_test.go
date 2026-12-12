package wrapper

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestDraftBufferEditingAndCursorInMiddle(t *testing.T) {
	var d draftBuffer
	// Type "when click on baned reset", move left 8, insert "k" -> cursor between "bank" and "ed".
	if d.Feed([]byte("when click on baned reset")) {
		t.Fatal("typing should not submit")
	}
	for range 8 { // move left past "ed reset" -> after "ban"
		d.Feed([]byte("\x1b[D"))
	}
	d.Feed([]byte("k"))
	if got, want := d.Text(), "when click on banked reset"; got != want {
		t.Fatalf("Text() = %q, want %q", got, want)
	}
	if d.Uncertain() {
		t.Fatal("normal typing/arrows should not mark uncertain")
	}

	// Focus events must not disturb the draft or mark uncertain.
	d.Feed([]byte("\x1b[O\x1b[I"))
	if d.Uncertain() || d.Text() != "when click on banked reset" {
		t.Fatalf("focus event corrupted draft: uncertain=%v text=%q", d.Uncertain(), d.Text())
	}

	// Ctrl+K kills to end of line; Ctrl+A + Ctrl+D deletes first char; Ctrl+W kills previous word.
	d.Feed([]byte("\x0b")) // kills "ed reset"
	if got := d.Text(); got != "when click on bank" {
		t.Fatalf("after Ctrl+K: %q", got)
	}
	d.Feed([]byte("\x17")) // kills "bank"
	if got := d.Text(); got != "when click on " {
		t.Fatalf("after Ctrl+W: %q", got)
	}
	d.Feed([]byte("\x15")) // Ctrl+U kills to start of line
	if got := d.Text(); got != "" {
		t.Fatalf("after Ctrl+U: %q", got)
	}
}

func TestDraftBufferBracketedPasteAndMultiline(t *testing.T) {
	var d draftBuffer
	// Bracketed paste split across reads with newlines must NOT submit.
	if d.Feed([]byte("\x1b[200~line one\r\nli")) {
		t.Fatal("paste chunk 1 should not submit")
	}
	if d.Feed([]byte("ne two\x1b[20")) {
		t.Fatal("paste chunk 2 should not submit")
	}
	if d.Feed([]byte("1~")) {
		t.Fatal("paste end should not submit")
	}
	if got, want := d.Text(), "line one\nline two"; got != want {
		t.Fatalf("pasted Text() = %q, want %q", got, want)
	}

	// Shift+Enter and Alt+Enter insert newlines without submitting.
	if d.Feed([]byte("\x1b[13;2u")) {
		t.Fatal("Shift+Enter should not submit")
	}
	d.Feed([]byte("line three"))
	if d.Feed([]byte("\x1b\r")) {
		t.Fatal("Alt+Enter should not submit")
	}
	d.Feed([]byte("line four"))
	want := "line one\nline two\nline three\nline four"
	if got := d.Text(); got != want {
		t.Fatalf("multiline Text() = %q, want %q", got, want)
	}

	// Plain Enter submits and resets.
	if !d.Feed([]byte("\r")) {
		t.Fatal("Enter should submit")
	}
	if d.Text() != "" || d.Uncertain() {
		t.Fatalf("after submit: text=%q uncertain=%v", d.Text(), d.Uncertain())
	}
}

func TestDraftBufferUncertainKeys(t *testing.T) {
	for _, seq := range [][]byte{[]byte("\x1b[A"), []byte("\x1b[B"), []byte("\t"), []byte{0x1b}} {
		var d draftBuffer
		d.Feed([]byte("hi"))
		d.Feed(seq)
		if !d.Uncertain() && len(d.pending) == 0 {
			t.Errorf("sequence %q should mark draft uncertain", seq)
		}
	}
}

func TestFormatDraftForWrite(t *testing.T) {
	for _, tc := range []struct {
		draft          string
		bracketedPaste bool
		want           string
	}{
		{"simple draft", false, "simple draft"},
		{"line 1\nline 2", true, "\x1b[200~line 1\nline 2\x1b[201~"},
		{"col 1\tcol 2", true, "\x1b[200~col 1\tcol 2\x1b[201~"},
		{"line 1\nline 2", false, ""},
		{"col 1\tcol 2", false, ""},
	} {
		if got := formatDraftForWrite(tc.draft, tc.bracketedPaste); !bytes.Equal(got, []byte(tc.want)) {
			t.Errorf("draft %q, bracketed paste %v: got %q, want %q", tc.draft, tc.bracketedPaste, got, tc.want)
		}
	}
}

func TestDraftBufferIgnoresTerminalReplies(t *testing.T) {
	var d draftBuffer
	d.Feed([]byte("draft"))
	for _, chunk := range []string{
		"\x1b", "]11;rgb:1e1e/1e1e/2e2e\x1b", "\\\x1b[1;2R\x1b[I",
		"\x1bP>|" + string(bytes.Repeat([]byte{'x'}, 100)), "\x1b\\",
	} {
		if d.Feed([]byte(chunk)) || d.userInput || d.Uncertain() || d.Text() != "draft" {
			t.Fatalf("reply %q disrupted draft tracking: %+v", chunk, d)
		}
	}
	d.Feed([]byte("!"))
	if d.Text() != "draft!" || !d.userInput {
		t.Fatalf("ordinary input after replies: %+v", d)
	}
}

func TestDraftBufferMultilineEnterAndSplitCRLF(t *testing.T) {
	var d draftBuffer
	for _, chunk := range []string{"\x1b[200~first\r", "\nsecond\x1b[201~", "\nthird", "\x1b[13;2:1ufourth"} {
		if d.Feed([]byte(chunk)) {
			t.Fatalf("Unexpected submit in %q", chunk)
		}
	}
	if d.Text() != "first\nsecond\nthird\nfourth" || d.Uncertain() {
		t.Fatalf("multiline draft: %+v", d)
	}
	if !d.Feed([]byte("\x1b[13;1:1u")) || d.Text() != "" {
		t.Fatalf("Kitty Enter did not submit: %+v", d)
	}
}

func TestDraftBufferRemembersWhatWasSent(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"typed", "fix teh\x7f\x7fhe bug\r", "fix the bug"},
		{"kitty enter", "hello\x1b[13u", "hello"},
		{"latest wins", "one\rtwo\r", "two"},
		{"recalled from history", "\x1b[A\r", ""},
		{"completed with tab", "@fi\t\r", ""},
		{"not sent yet", "one\rtwo", "one"},
		{"enter on an empty box", "one\r\r", "one"},
	} {
		var d draftBuffer
		d.Feed([]byte(tc.input))
		if d.sent != tc.want {
			t.Errorf("%s: sent = %q, want %q", tc.name, d.sent, tc.want)
		}
	}
}

// win32 returns the press and release of one key in win32-input-mode.
func win32(vk int, char rune, state int) string {
	return fmt.Sprintf("\x1b[%d;0;%d;1;%d;1_\x1b[%d;0;%d;0;%d;1_", vk, char, state, vk, char, state)
}

// win32Text types text on a US keyboard, Shift held for capitals.
func win32Text(text string) string {
	var b strings.Builder
	for _, r := range text {
		if r >= 'A' && r <= 'Z' {
			b.WriteString("\x1b[16;42;0;1;16;1_" + win32(int(r), r, 0x10) + "\x1b[16;42;0;0;0;1_")
		} else {
			b.WriteString(win32(0, r, 0))
		}
	}
	return b.String()
}

// A Windows console that hosts the agent's pseudoconsole reports every key as
// a win32-input-mode event, never as plain bytes.
func TestDraftBufferReadsWin32KeyEvents(t *testing.T) {
	const shift, leftCtrl, leftAlt, altGr = 0x10, 0x08, 0x02, 0x01 | 0x08
	enter, back, tab := win32(0x0D, '\r', 0), win32(0x08, '\b', 0), win32(0x09, '\t', 0)
	left, up, home, end, del := win32(0x25, 0, 0x100), win32(0x26, 0, 0x100), win32(0x24, 0, 0x100), win32(0x23, 0, 0x100), win32(0x2E, 0, 0x100)
	for _, tc := range []struct {
		name, input    string
		text, sent     string
		uncertain, sub bool
	}{
		{name: "typed and sent", input: win32Text("Keep an eye") + enter, sent: "Keep an eye", sub: true},
		{name: "typed, not sent", input: win32Text("draft"), text: "draft"},
		{name: "backspace and arrows", input: win32Text("helo") + left + win32Text("l") + end + win32Text("!") + back + home + del, text: "ello"},
		{name: "shift+enter is a newline", input: win32Text("a") + win32(0x0D, '\r', shift) + win32Text("b"), text: "a\nb"},
		{name: "repeat count", input: "\x1b[65;30;97;1;0;3_", text: "aaa"},
		{name: "defaults", input: "\x1b[;;97;1_", text: "a"},
		{name: "AltGr character", input: win32(0x51, '@', altGr), text: "@"},
		{name: "ctrl+a, ctrl+k", input: win32Text("abc") + win32(0x41, 1, leftCtrl) + win32(0x4B, 0x0b, leftCtrl), text: ""},
		{name: "ctrl+left, alt+f", input: win32Text("one two") + win32(0x25, 0, leftCtrl|0x100) + win32Text("x") + win32(0x46, 'f', leftAlt) + win32Text("y"), text: "one xtwoy"},
		{name: "ctrl+c", input: win32Text("abc") + win32(0x43, 3, leftCtrl), uncertain: true},
		{name: "up recalls history", input: up, uncertain: true},
		{name: "tab completes", input: win32Text("@fi") + tab, text: "@fi", uncertain: true},
		{name: "sent after tab", input: win32Text("@fi") + tab + enter, sub: true},
		{name: "ctrl+backspace", input: win32Text("ab") + win32(0x08, 0x7f, leftCtrl), text: "ab", uncertain: true},
		{name: "function key", input: win32(0x70, 0, 0), uncertain: true},
		{name: "shift+left", input: win32Text("ab") + win32(0x25, 0, shift|0x100), text: "ab", uncertain: true},
		{name: "shift+end", input: win32Text("ab") + win32(0x23, 0, shift|0x100), text: "ab", uncertain: true},
		{name: "ctrl+shift+right", input: win32Text("ab") + win32(0x27, 0, leftCtrl|shift|0x100), text: "ab", uncertain: true},
		{name: "half a surrogate pair", input: win32(0, 0xD83D, 0), uncertain: true},
		{name: "not a number", input: "\x1b[65;1:2;97;1;0;1_", uncertain: true},
		{name: "modifiers and releases alone", input: "\x1b[16;42;0;1;16;1_\x1b[16;42;0;0;0;1_\x1b[17;29;0;1;8;1_\x1b[17;29;0;0;0;1_\x1b[65;30;97;0;0;1_"},
	} {
		var d draftBuffer
		// Split the input across reads at every third byte.
		sub := false
		for i := 0; i < len(tc.input); i += 3 {
			sub = d.Feed([]byte(tc.input[i:min(i+3, len(tc.input))])) || sub
		}
		if d.Text() != tc.text || d.sent != tc.sent || d.Uncertain() != tc.uncertain || sub != tc.sub || len(d.pending) != 0 {
			t.Errorf("%s: text %q, sent %q, uncertain %t, submitted %t, pending %q; want %q, %q, %t, %t",
				tc.name, d.Text(), d.sent, d.Uncertain(), sub, d.pending, tc.text, tc.sent, tc.uncertain, tc.sub)
		}
	}

	var d draftBuffer
	d.Feed([]byte("\x1b[16;42;0;1;16;1_\x1b[16;42;0;0;0;1_"))
	if d.hadInput {
		t.Error("Shift by itself counted as input")
	}
	d.Feed([]byte(win32Text("a")))
	if !d.hadInput {
		t.Error("a typed character did not count as input")
	}

	// A read that ends inside the next key still counts the key before it.
	d = draftBuffer{}
	d.Feed([]byte("\x1b[65;30;97;1;0;1_\x1b[65;30"))
	if !d.hadInput || d.Text() != "a" {
		t.Errorf("read ending inside a key: hadInput %t, text %q", d.hadInput, d.Text())
	}
}
