package main

import (
	"strings"
	"testing"

	"github.com/continuum-dev/continuum/internal/core"
)

func TestCmdBackgroundToggle(t *testing.T) {
	sandboxHome(t)
	p := core.GetPaths()
	show := func() string {
		return capture(t, func() {
			if err := cmdBackground(nil); err != nil {
				t.Fatal(err)
			}
		})
	}
	if out := show(); !strings.Contains(out, "off (built-in default)") {
		t.Fatalf("default output: %q", out)
	}
	if cfg, _ := core.LoadConfig(p.Config); cfg.BackgroundResumesAllowed() {
		t.Fatal("background resumes must be off by default")
	}

	if err := cmdBackground([]string{"on"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := core.LoadConfig(p.Config)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.BackgroundResumesAllowed() {
		t.Fatal("expected background_resumes=true after `continuum background on`")
	}
	if out := show(); !strings.Contains(out, "on (your setting)") {
		t.Fatalf("on output: %q", out)
	}

	if err := cmdBackground([]string{"off"}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = core.LoadConfig(p.Config)
	if cfg.BackgroundResumesAllowed() || cfg.BackgroundResumes == nil || *cfg.BackgroundResumes {
		t.Fatalf("expected explicit false after `continuum background off`, got %+v", cfg.BackgroundResumes)
	}
	if out := show(); !strings.Contains(out, "off (your setting)") {
		t.Fatalf("off output: %q", out)
	}

	if err := cmdBackground([]string{"default"}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = core.LoadConfig(p.Config)
	if cfg.BackgroundResumesAllowed() || cfg.BackgroundResumes != nil {
		t.Fatalf("expected key removed after `continuum background default`, got %+v", cfg.BackgroundResumes)
	}

	if err := cmdBackground([]string{"sometimes"}); err == nil || !strings.Contains(err.Error(), "usage: continuum background") {
		t.Fatalf("bad argument: %v", err)
	}
}
