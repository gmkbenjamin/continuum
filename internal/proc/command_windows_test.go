package proc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunAndStartDetachedBatch(t *testing.T) {
	dir := t.TempDir()
	batch := filepath.Join(dir, "fake agent.cmd")
	if err := os.WriteFile(batch, []byte("@echo off\r\necho received %~1\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := Run(5*time.Second, "", batch, "--help")
	if err != nil || strings.TrimSpace(out) != "received --help" {
		t.Fatalf("Run: %q (%v)", out, err)
	}
	log := filepath.Join(dir, "agent.log")
	if _, err := StartDetached([]string{batch, "resume"}, dir, nil, log); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(log); err == nil && strings.TrimSpace(string(data)) == "received resume" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("detached batch did not write its output")
}
