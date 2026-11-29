package deliver

import (
	"context"
	"os"
	"os/exec"

	"github.com/continuum-dev/continuum/internal/proc"
)

// AgentCommand prepares a background agent command, including npm batch shims.
func AgentCommand(ctx context.Context, bin string, args ...string) (*exec.Cmd, error) {
	if !isBatchFile(bin) {
		return proc.CommandContext(ctx, bin, args...), nil
	}
	shell := os.Getenv("ComSpec")
	if shell == "" {
		shell = "cmd.exe"
	}
	shell, err := exec.LookPath(shell)
	if err != nil {
		return nil, err
	}
	line, err := buildWinCmdLine(bin, append([]string{bin}, args...), shell)
	if err != nil {
		return nil, err
	}
	cmd := proc.CommandContext(ctx, shell)
	cmd.SysProcAttr.CmdLine = line
	return cmd, nil
}
