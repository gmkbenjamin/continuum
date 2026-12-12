//go:build !windows

package wrapper

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// The screen model is resized through this callback, in step with the agent's
// terminal: it must report the new size on the signal, not on a later poll.
func TestWatchResizeReportsTheNewSize(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	defer ptmx.Close()
	defer tty.Close()
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 205, Rows: 50}); err != nil {
		t.Fatal(err)
	}
	type size struct{ cols, rows int }
	got := make(chan size, 4)
	defer watchResize(tty, func(c, r int) { got <- size{c, r} })()

	for _, want := range []size{{216, 60}, {120, 40}} {
		if err := pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(want.cols), Rows: uint16(want.rows)}); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
			t.Fatal(err)
		}
		// The terminal running the tests can be resized too: that reports
		// the pty's size once more, possibly the previous one.
		for timeout := time.After(5 * time.Second); ; {
			var s size
			select {
			case s = <-got:
			case <-timeout:
				t.Fatalf("no resize reported for %v", want)
			}
			if s == want {
				break
			}
		}
	}
}

func TestUnixPTYCloseAfterWaitSkipsReapedPID(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	cmd := exec.Command("/bin/sh", "-c", "exit 7")
	if err := cmd.Start(); err != nil {
		_ = w.Close()
		t.Fatal(err)
	}
	u := &unixPTY{f: w, cmd: cmd}
	code, err := u.Wait()
	if err != nil || code != 7 {
		t.Fatalf("Wait() = (%d, %v), want (7, nil)", code, err)
	}
	u.mu.Lock()
	reaped := u.reaped
	u.mu.Unlock()
	if !reaped {
		t.Fatal("expected reaped=true after child exited")
	}

	called := false
	u.signalChild(func(*os.Process) { called = true })
	if called {
		t.Fatal("signalChild ran on already-reaped PID")
	}
	u.Signal(syscall.SIGTERM)
	if err := u.Close(); err != nil {
		t.Fatalf("Close() after Wait(): %v", err)
	}
}
