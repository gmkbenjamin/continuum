package proc

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestExtraDirsSkipsEmptyBase(t *testing.T) {
	dirs := extraDirs("")
	for _, d := range dirs {
		if !filepath.IsAbs(d) {
			t.Fatalf("extraDirs(\"\") produced non-absolute entry %q in %v", d, dirs)
		}
	}
	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", "")
		for _, d := range extraDirs("") {
			if d == `\Microsoft\WinGet\Links` || !filepath.IsAbs(d) {
				t.Fatalf("unexpected empty LOCALAPPDATA entry %q", d)
			}
		}
	}
}

func TestStartDetachedClosesParentFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix fd reuse check")
	}
	bin := "/bin/sh"
	if _, err := os.Stat(bin); err != nil {
		t.Skip("no /bin/sh")
	}
	probeFD := func() int {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		fd := int(f.Fd())
		_ = f.Close()
		return fd
	}
	base := probeFD()
	dir := t.TempDir()
	for i := 0; i < 20; i++ {
		logPath := filepath.Join(dir, "child.log")
		if _, err := StartDetached([]string{bin, "-c", "exit 0"}, dir, nil, logPath); err != nil {
			t.Fatalf("StartDetached %d: %v", i, err)
		}
	}
	if got := probeFD(); got > base+2 {
		t.Fatalf("parent leaked descriptors across StartDetached: base fd=%d, after 20 starts fd=%d", base, got)
	}
	for i := 0; i < 20; i++ {
		_, err := StartDetached([]string{filepath.Join(dir, "missing-binary")}, dir, nil, filepath.Join(dir, "fail.log"))
		if err == nil {
			t.Fatal("expected start failure")
		}
	}
	if got := probeFD(); got > base+2 {
		t.Fatalf("parent leaked descriptors on StartDetached failure: base fd=%d, after 20 failures fd=%d", base, got)
	}
}

func TestParentOfSelf(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("uses ps elsewhere")
	}
	if got := Parent(os.Getpid()); got != os.Getppid() {
		t.Fatalf("Parent(self) = %d, want %d", got, os.Getppid())
	}
	ppid, name, ok := Info(os.Getpid())
	if !ok || ppid != os.Getppid() || name == "" {
		t.Fatalf("Info(self) = (%d, %q, %v), want ppid=%d ok=true", ppid, name, ok, os.Getppid())
	}
}

func TestCachedHelpReusesAndInvalidatesOnBinaryChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-cli")
	countFile := filepath.Join(dir, "calls")
	writeScript := func(body string) {
		t.Helper()
		if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeScript("#!/bin/sh\necho x >> '" + countFile + "'\nprintf 'Commands:\\n  agents\\n'\n")

	out1 := CachedHelp(bin, time.Minute)
	out2 := CachedHelp(bin, time.Minute)
	if out1 != out2 || !HelpLists(out1, "agents") {
		t.Fatalf("unexpected cached help: %q vs %q", out1, out2)
	}
	raw, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if calls := len(strings.Fields(string(raw))); calls != 1 {
		t.Fatalf("expected CachedHelp to spawn binary once, got %d calls", calls)
	}

	// Updating the binary changes its size/mtime and invalidates the cache immediately.
	writeScript("#!/bin/sh\necho x >> '" + countFile + "'\nprintf 'Commands:\\n  sessions\\n'\n")
	// Ensure mtime differs even on coarse filesystems.
	future := time.Now().Add(5 * time.Second)
	_ = os.Chtimes(bin, future, future)
	out3 := CachedHelp(bin, time.Minute)
	if !HelpLists(out3, "sessions") || HelpLists(out3, "agents") {
		t.Fatalf("expected updated help after binary change, got %q", out3)
	}
	raw, _ = os.ReadFile(countFile)
	if calls := len(strings.Fields(string(raw))); calls != 2 {
		t.Fatalf("expected 2 total calls after binary update, got %d", calls)
	}
}

// Ancestry answers as Tree does for this process's own ancestors.
func TestAncestryMatchesTree(t *testing.T) {
	tree := Tree()
	if len(tree) == 0 {
		t.Skip("no process table here")
	}
	anc := Ancestry(os.Getpid())
	if len(anc) == 0 {
		t.Fatal("no ancestry")
	}
	// It follows the whole chain up, as the table does, as far as the
	// table's processes still exist.
	for pid := os.Getpid(); pid > 1; {
		want, ok := tree[pid]
		if !ok {
			break // exited since the table was read
		}
		if _, ok := anc[pid]; !ok {
			t.Fatalf("ancestry stops before pid %d (%s)", pid, want.Name)
		}
		pid = want.PPID
	}
	for pid, n := range anc {
		want, ok := tree[pid]
		if !ok {
			continue // started or exited in between
		}
		if n.PPID != want.PPID || n.Name != want.Name {
			t.Errorf("pid %d: ancestry %+v, tree %+v", pid, n, want)
		}
	}
}
