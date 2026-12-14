//go:build !windows

package wrapper

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/sends"
)

// fakeChatAgent is a chat agent in raw mode: an input box at the bottom, the
// working indicator "esc to interrupt" while a turn runs (argv[2] seconds),
// then a reply. It writes each prompt it gets to argv[1], and argv[1].ready
// once it waits for input.
const fakeChatAgent = `
import os, sys, tty, time
out, work = sys.argv[1], float(sys.argv[2])
quit_after = float(sys.argv[3]) if len(sys.argv) > 3 else -1
fd = sys.stdin.fileno()
tty.setraw(fd)
def w(s): os.write(1, s.encode())
def idle(): w("\r\n────────────────────\r\n❯ \r\n────────────────────\r\n  ? for shortcuts")
w("\033[2J\033[HFake agent\r\n")
idle()
open(out + ".ready", "w").close()
buf = b""
while True:
    c = os.read(fd, 1)
    if not c or c == b"\x04":
        break
    if c != b"\r":
        buf += c
        continue
    line, buf = buf.decode(), b""
    with open(out, "a") as f:
        f.write(line + "\n")
    w("\033[3A\r\033[J")
    w("❯ " + line + "\r\n\r\n")
    t, i = time.time(), 0
    while time.time() - t < work:
        if quit_after == -2 and time.time() - t > 0.6:
            sys.exit(1)  # dies half way through the turn
        w("\r\033[K✻ Working (esc to interrupt) %d" % i)
        i += 1
        time.sleep(0.1)
    w("\r\033[K⏺ Reply to: " + line + "\r\n  and a second line.")
    idle()
    if quit_after >= 0:
        time.sleep(quit_after)
        w("\r\n\r\nBye! Resume this session with: fake --resume 123\r\n")
        break
`

type chatHarness struct {
	t      *testing.T
	home   string
	inbox  string
	out    string
	inW    *os.File
	done   chan struct{}
	nextID int
}

func startChat(t *testing.T, work time.Duration, quitAfter ...time.Duration) *chatHarness {
	t.Helper()
	quit := -1.0
	if len(quitAfter) > 0 {
		quit = quitAfter[0].Seconds()
	}
	oldQuiet, oldSettle := sendQuiet, replySettle
	sendQuiet, replySettle = 300*time.Millisecond, 700*time.Millisecond
	t.Cleanup(func() { sendQuiet, replySettle = oldQuiet, oldSettle })
	c := &chatHarness{t: t, home: t.TempDir(), out: filepath.Join(t.TempDir(), "agent.out"), done: make(chan struct{})}
	t.Setenv("CONTINUUM_HOME", c.home)
	in, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	c.inW = inW
	devnull, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	go func() {
		defer close(c.done)
		defer devnull.Close()
		defer in.Close()
		_, _ = Run(Options{Harness: "generic", Argv: []string{"python3", "-c", fakeChatAgent, c.out, fmt.Sprint(work.Seconds()), fmt.Sprint(quit)}, Stdin: in, Stdout: devnull})
	}()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(c.out + ".ready"); err == nil {
			if m, _ := filepath.Glob(filepath.Join(c.home, "wrappers", "*", "inbox")); len(m) == 1 {
				c.inbox = m[0]
				break
			}
		}
	}
	if c.inbox == "" {
		t.Fatal("timed out waiting for the wrapper and the fake agent")
	}
	t.Cleanup(func() {
		_, _ = c.inW.Write([]byte{0x04})
		c.inW.Close()
		<-c.done
	})
	return c
}

// send drops a `continuum send` request and returns the outcome note
// (".busy", ".rejected", ...) or "" once the wrapper has handled it.
func (c *chatHarness) send(sendID, text string) (suffix, note string) {
	c.t.Helper()
	c.nextID++
	id := "q" + string(rune('0'+c.nextID))
	req, _ := json.Marshal(deliver.Request{ID: id, Text: text, Kind: deliver.KindSend, SendID: sendID, Head: sends.MakeProbe(text), Tail: sends.MakeTail(text)})
	path := filepath.Join(c.inbox, id+".json")
	if err := os.WriteFile(path, req, 0o600); err != nil {
		c.t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		_, pending := os.Stat(path)
		_, claimed := os.Stat(path + ".inflight")
		if os.IsNotExist(pending) && os.IsNotExist(claimed) {
			for _, s := range []string{".busy", ".rejected", ".unconfirmed"} {
				if data, err := os.ReadFile(filepath.Join(c.inbox, id+s)); err == nil {
					return s, string(data)
				}
			}
			return "", ""
		}
	}
	c.t.Fatal("the wrapper never handled the request")
	return "", ""
}

func corePaths() core.Paths { return core.GetPaths() }

func (c *chatHarness) reply(sendID string, within time.Duration) (sends.Reply, bool) {
	c.t.Helper()
	p := corePaths()
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if r, ok := sends.Replies(p, sendID)[sends.SourceScreen]; ok && r.Final {
			return r, true
		}
	}
	return sends.Reply{}, false
}

func (c *chatHarness) prompts() []string {
	data, _ := os.ReadFile(c.out)
	return strings.Fields(strings.ReplaceAll(string(data), " ", "_"))
}

// A message is typed into an idle agent, and its reply is read off the
// screen once the turn is over.
func TestSendTypesIntoAnIdleAgentAndReadsTheReply(t *testing.T) {
	c := startChat(t, 1500*time.Millisecond)
	time.Sleep(500 * time.Millisecond) // the screen settles
	id := sends.NewID()
	if suffix, note := c.send(id, "What is 2+2? Reply with one word."); suffix != "" {
		t.Fatalf("not typed: %s %s", suffix, note)
	}
	// While the turn runs there is no reply yet.
	time.Sleep(600 * time.Millisecond)
	if _, ok := sends.Replies(corePaths(), id)[sends.SourceScreen]; ok {
		t.Fatal("a reply was read while the agent was working")
	}
	r, ok := c.reply(id, 8*time.Second)
	if !ok {
		t.Fatal("no reply read off the screen")
	}
	if r.Text != "Reply to: What is 2+2? Reply with one word.\nand a second line." || r.Partial {
		t.Fatalf("reply = %+v", r)
	}
	if got := c.prompts(); len(got) != 1 || got[0] != "What_is_2+2?_Reply_with_one_word." {
		t.Fatalf("the agent got %q", got)
	}
}

// A message is never typed while the agent is working on a turn: the sender
// is told it is busy and tries again.
func TestSendWaitsWhileTheAgentIsWorking(t *testing.T) {
	c := startChat(t, 3*time.Second)
	time.Sleep(500 * time.Millisecond)
	first := sends.NewID()
	if suffix, note := c.send(first, "First question"); suffix != "" {
		t.Fatalf("first message not typed: %s %s", suffix, note)
	}
	time.Sleep(700 * time.Millisecond) // the turn is running
	second := sends.NewID()
	suffix, note := c.send(second, "Second question")
	if suffix != ".busy" || !strings.Contains(note, "working") && !strings.Contains(note, "changing") {
		t.Fatalf("typed into a busy agent: %q %q", suffix, note)
	}
	if got := c.prompts(); len(got) != 1 {
		t.Fatalf("the agent got %q", got)
	}
	if _, ok := c.reply(first, 8*time.Second); !ok {
		t.Fatal("no reply to the first message")
	}
	// Free again: the second one goes through, and the first reply stays.
	if suffix, note := c.send(second, "Second question"); suffix != "" {
		t.Fatalf("second message not typed once idle: %s %s", suffix, note)
	}
	r, ok := c.reply(second, 10*time.Second)
	if !ok || !strings.HasPrefix(r.Text, "Reply to: Second question") {
		t.Fatalf("second reply = %+v %v", r, ok)
	}
	if r1 := sends.Replies(corePaths(), first)[sends.SourceScreen]; !strings.HasPrefix(r1.Text, "Reply to: First question") {
		t.Fatalf("first reply changed: %+v", r1)
	}
}

// The agent answers, and the person quits it a moment later: the reply is
// what it showed, without what it printed on the way out.
func TestSendReplySurvivesTheAgentQuitting(t *testing.T) {
	for _, quit := range []time.Duration{2500 * time.Millisecond, 0} {
		c := startChat(t, time.Second, quit)
		time.Sleep(500 * time.Millisecond)
		id := sends.NewID()
		if suffix, note := c.send(id, "Quick question"); suffix != "" {
			t.Fatalf("not typed: %s %s", suffix, note)
		}
		r, ok := c.reply(id, 10*time.Second)
		if !ok || r.Error != "" || r.Text != "Reply to: Quick question\nand a second line." {
			t.Fatalf("quit after %s: reply = %+v %v", quit, r, ok)
		}
	}
}

// The agent quits half way through the turn: no reply, and the sender is
// told why.
func TestSendReplyWhenTheAgentQuitsMidTurn(t *testing.T) {
	c := startChat(t, 4*time.Second, -2*time.Second) // dies 0.6s into the turn
	time.Sleep(500 * time.Millisecond)
	id := sends.NewID()
	if suffix, note := c.send(id, "Long job"); suffix != "" {
		t.Fatalf("not typed: %s %s", suffix, note)
	}
	r, ok := c.reply(id, 5*time.Second)
	if !ok || r.Text != "" || !strings.Contains(r.Error, "exited before it finished") {
		t.Fatalf("reply = %+v %v", r, ok)
	}
}
