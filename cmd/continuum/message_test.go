package main

import (
	"strings"
	"testing"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/messages"
)

func TestMessageRandom(t *testing.T) {
	sandboxHome(t)
	p := core.GetPaths()
	load := func() *messages.Messages { m, _ := messages.Load(p); return m }

	if out := capture(t, func() { randomMessages(nil) }); !strings.Contains(out, `Random phrases: off: "continue" is typed`) || !strings.Contains(out, "carry on") {
		t.Fatalf("show:\n%s", out)
	}
	capture(t, func() {
		if err := randomMessages([]string{"on"}); err != nil {
			t.Fatal(err)
		}
	})
	if m := load(); !m.Random || len(m.RandomPhrases) != 0 {
		t.Fatalf("on: %+v", m)
	}
	capture(t, func() { randomMessages([]string{"off"}) })
	out := capture(t, func() {
		if err := randomMessages([]string{"add", "ok,  back   to it"}); err != nil {
			t.Fatal(err)
		}
		if err := randomMessages([]string{"add", "onwards"}); err != nil {
			t.Fatal(err)
		}
	})
	if m := load(); !m.Random || strings.Join(m.RandomPhrases, "|") != "ok, back to it|onwards" {
		t.Fatalf("add (turns it on): %+v", m)
	}
	if !strings.Contains(out, "1. ok, back to it") {
		t.Fatalf("add output:\n%s", out)
	}
	if err := randomMessages([]string{"add", "onwards"}); err == nil {
		t.Fatal("a duplicate was added")
	}
	capture(t, func() {
		if err := randomMessages([]string{"remove", "1"}); err != nil {
			t.Fatal(err)
		}
	})
	out = capture(t, func() { randomMessages([]string{"remove", "onwards"}) })
	if m := load(); len(m.RandomPhrases) != 0 || !strings.Contains(out, "built-in phrases are used again") {
		t.Fatalf("remove: %+v\n%s", m, out)
	}
	if err := randomMessages([]string{"remove", "nope"}); err == nil {
		t.Fatal("removed a phrase that isn't there")
	}
	if err := randomMessages([]string{"sideways"}); err == nil {
		t.Fatal("unknown verb accepted")
	}
	// A default message of yours masks random phrases: say so.
	capture(t, func() { setMessage([]string{"keep at it"}) })
	if out := capture(t, func() { randomMessages([]string{"on"}) }); !strings.Contains(out, `"keep at it" still comes first`) {
		t.Fatalf("masked:\n%s", out)
	}
	// Resetting every message says random phrases went too.
	if out := capture(t, func() { resetMessage([]string{"--all"}) }); !strings.Contains(out, "Random phrases are off") {
		t.Fatalf("reset --all:\n%s", out)
	}
	if m := load(); m.Random {
		t.Fatal("reset --all left random phrases on")
	}
}
