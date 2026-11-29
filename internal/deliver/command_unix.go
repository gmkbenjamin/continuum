//go:build !windows

package deliver

import (
	"context"
	"os/exec"

	"github.com/continuum-dev/continuum/internal/proc"
)

// AgentCommand prepares a background agent command with piped I/O.
func AgentCommand(ctx context.Context, bin string, args ...string) (*exec.Cmd, error) {
	return proc.CommandContext(ctx, bin, args...), nil
}
