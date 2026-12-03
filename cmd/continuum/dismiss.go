package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/daemon"
	"github.com/continuum-dev/continuum/internal/store"
)

const dismissUsage = `usage: continuum dismiss ID|closed

Remove closed sessions from the status list. Their waiting resumes are dropped.
  continuum dismiss 01a224c5   one closed session (id, or the first 4+ characters)
  continuum dismiss closed     every closed session in status

Open sessions stay. To track only open sessions from now on:
  continuum closed off`

// cmdDismiss drops closed sessions from `continuum status`.
func cmdDismiss(args []string) error {
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
		return errors.New(dismissUsage)
	}
	sel := args[0]
	if sel != "closed" && len(sel) < 4 && !strings.Contains(sel, ":") {
		return errors.New(dismissUsage)
	}
	var closed []sessionRow
	var openHit bool
	for _, r := range sessionRows(0, true) {
		if r.ID == "" || r.Copy || !sessionRowMatches(r, sel) {
			continue
		}
		if r.Open {
			openHit = true
			continue
		}
		closed = append(closed, r)
	}
	if sel != "closed" && len(closed) > 1 {
		return fmt.Errorf("%q matches more than one closed session; give more of the id", sel)
	}
	if sel != "closed" && openHit && len(closed) > 0 {
		return fmt.Errorf("%q matches an open session too; give more of the id", sel)
	}
	if len(closed) == 0 {
		if openHit {
			return fmt.Errorf("%s is open; status keeps open sessions", sel)
		}
		fmt.Println("No closed session to remove from status.")
		return nil
	}
	fmt.Println("Removing closed sessions from status:")
	for _, r := range closed {
		id := r.ID
		if len(id) > 8 {
			id = id[:8]
		}
		fmt.Printf("  %s  %s  %s\n", r.Agent, id, filepath.Base(r.Folder))
	}
	p := core.GetPaths()
	if err := p.Ensure(); err != nil {
		return err
	}
	if daemonRunning(p) {
		if err := core.SpoolEvent(p, core.Event{Kind: "control", Message: "dismiss " + sel, Source: "cli"}); err != nil {
			return err
		}
		fmt.Printf("asked Continuum to remove %d closed session(s) from status\n", len(closed))
		return nil
	}
	d, err := daemon.New(p)
	if err != nil {
		return err
	}
	n := d.Dismiss(sel)
	if err := store.SaveJSON(p.Jobs, d.Jobs); err != nil {
		return err
	}
	fmt.Printf("removed %d closed session(s) from status\n", n)
	return nil
}

func sessionRowMatches(r sessionRow, sel string) bool {
	if sel == "closed" {
		return !r.Open
	}
	if r.ID != "" && (r.ID == sel || len(sel) >= 4 && strings.HasPrefix(r.ID, sel)) {
		return true
	}
	if i := strings.IndexByte(sel, ':'); i > 0 {
		prefix := sel[i+1:]
		return r.harness == sel[:i] && r.ID != "" && len(prefix) >= 4 && strings.HasPrefix(r.ID, prefix)
	}
	return false
}
