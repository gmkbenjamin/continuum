package wrapper

import (
	"os"
	"testing"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
)

// After `continuum stop`, a wrapper types nothing asked after the stop; a
// request from before it is typed (the daemon is finishing it).
func TestAfterStop(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONTINUUM_HOME", home)
	p := core.GetPaths()
	now := time.Now().Truncate(time.Second)
	if afterStop(p, now.Format(time.RFC3339)) {
		t.Fatal("declined while running")
	}
	os.WriteFile(p.Stopped(), []byte(now.Format(time.RFC3339)+"\n"), 0o600)
	if afterStop(p, now.Add(-time.Second).Format(time.RFC3339)) || afterStop(p, now.Format(time.RFC3339)) {
		t.Fatal("a request from before the stop was declined")
	}
	if !afterStop(p, now.Add(time.Second).Format(time.RFC3339)) || !afterStop(p, "garbled") {
		t.Fatal("a request from after the stop would be typed")
	}
}
