//go:build windows

package wrapper

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"unicode/utf16"
)

func TestWindowsWrapperRunsBatchInConPTY(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONTINUUM_HOME", dir)
	batch := filepath.Join(dir, "fake agent.cmd")
	if err := os.WriteFile(batch, []byte("@echo off\r\necho wrapped agent\r\nexit /b 7\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	code, err := Run(Options{Harness: "generic", Argv: []string{batch}, Stdin: in, Stdout: out})
	if code != 7 || err != nil {
		t.Fatalf("batch in ConPTY exited with %d (%v)", code, err)
	}
}

func decodeEnvBlock(b []uint16) []string {
	var out []string
	start := 0
	for i, c := range b {
		if c != 0 {
			continue
		}
		if i == start {
			break
		}
		out = append(out, string(utf16.Decode(b[start:i])))
		start = i + 1
	}
	return out
}

func TestMakeEnvBlockDeduplicatesAndSortsCaseInsensitively(t *testing.T) {
	block := makeEnvBlock([]string{
		"Path=C:\\first",
		"ZED=1",
		"=C:=C:\\work",
		"alpha=first",
		"ALPHA=second",
		"path=C:\\last",
		"badentry",
		"WITHNUL=a\x00b",
	})
	got := decodeEnvBlock(block)
	want := []string{
		"=C:=C:\\work",
		"ALPHA=second",
		"path=C:\\last",
		"ZED=1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if empty := makeEnvBlock(nil); !reflect.DeepEqual(empty, []uint16{0, 0}) {
		t.Fatalf("empty env block = %v, want double NUL [0 0]", empty)
	}
}
