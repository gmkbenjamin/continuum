//go:build !windows

package wrapper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/continuum-dev/continuum/internal/core"
)

// Every resume request leaves a line in wrapper.log saying what happened to
// it. With debug logging on, the log also says what the decision was based
// on, and when the agent started and exited; never what was typed.
func TestWrapperLogRecordsEachResume(t *testing.T) {
	t.Setenv("CONTINUUM_DEBUG", "")
	t.Setenv("CONTINUUM_LOG_LEVEL", "")
	readLog := func() string {
		data, _ := os.ReadFile(filepath.Join(os.Getenv("CONTINUUM_HOME"), LogName))
		return string(data)
	}
	got, note := runDraftScript(t, "antigravity", fakeLineEditorScript, []string{"", "0"}, core.DraftRestore, []byte("my secret draft"), "")
	if note != "" || !strings.Contains(got, "SUBMIT:Continue.") {
		t.Fatalf("delivery: %q %q", got, note)
	}
	log := readLog()
	if !strings.Contains(log, " INFO  [") || !strings.Contains(log, " antigravity] resume r1: typed the resume message (9 chars)") {
		t.Fatalf("wrapper.log:\n%s", log)
	}
	if strings.Contains(log, "DEBUG") || strings.Contains(log, "secret") {
		t.Fatalf("wrapper.log says too much without debug:\n%s", log)
	}

	t.Setenv("CONTINUUM_DEBUG", "1")
	if _, note := runDraftScript(t, "antigravity", fakeLineEditorScript, []string{"", "0"}, core.DraftRestore, []byte("my secret draft"), ""); note != "" {
		t.Fatalf("delivery with debug on: %q", note)
	}
	log = readLog()
	if strings.Contains(log, os.Getenv("CONTINUUM_HOME")) || strings.Contains(log, string(filepath.Separator)+"wrapper"+string(filepath.Separator)) {
		t.Errorf("wrapper.log names a full path:\n%s", log)
	}
	for _, want := range []string{
		"DEBUG [", " antigravity] started python3 in wrapper (pid ", "resume r1: typed the resume message",
		"resume r1: based on: typed draft 15 chars (typed since the last send: true, uncertain: false, mid-paste: false); input box on screen: true, showing 15 chars;",
		"draft handling: restore", "python3 exited with code 0 after ",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in wrapper.log:\n%s", want, log)
		}
	}
	if strings.Contains(log, "secret") {
		t.Fatalf("wrapper.log contains the draft:\n%s", log)
	}
}

// A draft that reads like a menu ("...allow...?") stops the resume, and the
// reason the daemon gets quotes that line. The log must not: it says a menu
// was seen, not what the line said.
func TestWrapperLogNeverQuotesTheScreen(t *testing.T) {
	t.Setenv("CONTINUUM_DEBUG", "1")
	_, note := runDraftScript(t, "antigravity", fakeLineEditorScript, []string{"", "0"}, core.DraftRestore, []byte("please allow the deploy with key sk-live-REVIEWSECRET? thanks"), "")
	data, _ := os.ReadFile(filepath.Join(os.Getenv("CONTINUUM_HOME"), LogName))
	log := string(data)
	if note == "" {
		t.Skip("this draft no longer reads as a menu; logNote is covered below")
	}
	if strings.Contains(log, "REVIEWSECRET") || strings.Contains(log, "please allow") {
		t.Fatalf("wrapper.log quotes the input box:\n%s", log)
	}
	if !strings.Contains(log, "resume r1: declined, nothing typed: a menu or prompt is open; not typing into it") {
		t.Fatalf("wrapper.log:\n%s", log)
	}
}

func TestLogNote(t *testing.T) {
	for in, want := range map[string]string{
		`a menu or prompt is open ("> allow \"x\" (y/n)?"); not typing into it`:                   "a menu or prompt is open; not typing into it",
		`a menu or prompt opened while clearing the draft ("Do you want to proceed?")`:            "a menu or prompt opened while clearing the draft",
		`the draft was submitted and a menu or prompt opened ("1. Yes"); draft saved to /x/y.txt`: "the draft was submitted and a menu or prompt opened; draft saved to /x/y.txt",
		"could not confirm that the existing input was cleared":                                   "could not confirm that the existing input was cleared",
	} {
		if got := logNote(in); got != want {
			t.Errorf("logNote(%q) = %q, want %q", in, got, want)
		}
	}
}

// A request the wrapper declines is logged with the reason the daemon gets.
func TestWrapperLogRecordsADeclinedResume(t *testing.T) {
	l := newWrapLog(core.Paths{Home: t.TempDir(), Config: filepath.Join(t.TempDir(), "config.json")}, "8bef1898cbe0b41c", "codex")
	l.infof("resume %s: declined, nothing typed: %s", "r1", "a menu or prompt is open (\"Allow?\"); not typing into it")
	l.debugf("not written: debug is off")
	data, _ := os.ReadFile(l.path)
	if got := string(data); !strings.Contains(got, `INFO  [8bef1898 codex] resume r1: declined, nothing typed: a menu or prompt is open ("Allow?"); not typing into it`) || strings.Contains(got, "not written") {
		t.Fatalf("wrapper.log:\n%s", got)
	}
	var none *wrapLog
	none.infof("no panic")
	none.debugf("no panic")
}

// With debug logging on, a limit the wrapper reports is in its log, with
// where it was read and the reset time it took from it.
func TestWrapperLogRecordsALimitItSaw(t *testing.T) {
	t.Setenv("CONTINUUM_DEBUG", "1")
	script := drawLimit + `i=0; while [ $i -lt 30 ]; do printf '\033[1;3HNew session %d\n' $i; i=$((i+1)); done; sleep 3`
	runFake(t, script, "", 0)
	data, _ := os.ReadFile(filepath.Join(os.Getenv("CONTINUUM_HOME"), LogName))
	log := string(data)
	if !strings.Contains(log, " opencode] saw usage limit in the rendered screen: ") || !strings.Contains(log, " 16:00); reported") {
		t.Fatalf("wrapper.log:\n%s", log)
	}
}
